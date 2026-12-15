package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

const ontologyAskCosineMin = 0.82

// ontologyBindingRowMissing means the metric names a term, but that term has
// no binding row for the leaf column. It is not a stored broken flag.
const ontologyBindingRowMissing = -1

var ontologyAskTimeout = 3 * time.Second

var ontologyAskStopwords = []string{
	"以及", "请问", "帮我", "一下", "查询", "统计", "合计", "总共", "平均",
	"how many", "how much", "please",
	"的", "了", "是", "有", "多少", "几", "什么", "吗", "呢", "啊", "和", "与", "及",
	"the", "a", "an", "of", "is", "are", "what", "how", "many", "much",
}

var ontologyAskPhrases = []string{
	"这个字段", "是什么", "what is",
	"解释", "含义", "定义", "条款", "介绍", "说明", "字段", "请",
	"explain", "define", "meaning",
}

// OntologyMatch is one confirmed or nearby term or metric.
type OntologyMatch struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	DatasetID string `json:"dataset_id,omitempty"`
}

// OntologyCoverage is the fixed check_answerable result. It does not execute SQL.
type OntologyCoverage struct {
	Kind          string          `json:"kind"`
	Covered       bool            `json:"covered"`
	Coverage      float64         `json:"coverage"`
	Code          string          `json:"code"`
	Matched       []OntologyMatch `json:"matched,omitempty"`
	Missing       []string        `json:"missing,omitempty"`
	Nearest       []OntologyMatch `json:"nearest,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	DoNotFallBack bool            `json:"do_not_fall_back"`
}

// OntologyCitation names the sheet the aggregate read.
type OntologyCitation struct {
	SourceTitle string `json:"source_title,omitempty"`
	SheetName   string `json:"sheet_name,omitempty"`
	DatasetID   string `json:"dataset_id,omitempty"`
}

// OntologySteps names the terms, joins, and metric used to build one answer.
type OntologySteps struct {
	TermIDs   []string `json:"term_ids,omitempty"`
	JoinIDs   []string `json:"join_ids,omitempty"`
	MetricIDs []string `json:"metric_ids,omitempty"`
}

// OntologyAnswer is one unfiltered aggregate, or a refusal code. Rows stays empty in v1.
type OntologyAnswer struct {
	OK            bool               `json:"ok"`
	Kind          string             `json:"kind,omitempty"`
	Covered       bool               `json:"covered"`
	Coverage      float64            `json:"coverage"`
	Code          string             `json:"code"`
	Value         *float64           `json:"value,omitempty"`
	Rows          []any              `json:"rows"`
	SQL           string             `json:"sql,omitempty"`
	Steps         OntologySteps      `json:"steps"`
	Citations     []OntologyCitation `json:"citations,omitempty"`
	Missing       []string           `json:"missing,omitempty"`
	Nearest       []OntologyMatch    `json:"nearest,omitempty"`
	Reason        string             `json:"reason,omitempty"`
	DoNotFallBack bool               `json:"do_not_fall_back"`
}

type ontologyAskMetric struct {
	ID, Name, DatasetID, TermID, Sheet, SourceTitle, ExprJSON, GrainJSON string
	Broken                                                               bool
	Confirmed                                                            bool
	Synonyms                                                             []string
	Expr                                                                 OntologyExpr
	ExprOK                                                               bool
	GroupBy                                                              []string
}

type ontologyAskTerm struct {
	ID, Name, DatasetID, ColumnID, Status string
	Synonyms                              []string
	Embedding                             []byte
	Numeric                               bool
}

type ontologyAskHit struct {
	Kind      string
	ID        string
	Name      string
	DatasetID string
	TermID    string
	Text      string
	Start     int
	End       int
}

type ontologyAskPlan struct {
	Coverage OntologyCoverage
	Metric   *ontologyAskMetric
	Terms    []ontologyAskTerm
	columns  map[string]ontologyLeafColumn
}

// OntologyCheckAnswerable classifies a question. It never runs aggregate SQL.
func (s *SQLiteStore) OntologyCheckAnswerable(ctx context.Context, opts SearchOptions) (OntologyCoverage, error) {
	plan, err := s.planOntologyAsk(ctx, opts)
	if err != nil {
		return OntologyCoverage{}, err
	}
	return plan.Coverage, nil
}

// OntologyAsk answers one confirmed metric with one unfiltered aggregate.
func (s *SQLiteStore) OntologyAsk(ctx context.Context, opts SearchOptions) (OntologyAnswer, error) {
	started := time.Now()
	if s.ontologyEnterpriseBaselinePresent(ctx) {
		answer := ontologyAnswerFromCoverage(ontologyRefuse("cells_not_in_store", "measure", nil, nil, nil))
		s.logOntologyAsk(started, answer.Code, "")
		return answer, nil
	}
	plan, err := s.planOntologyAsk(ctx, opts)
	if err != nil {
		return OntologyAnswer{}, err
	}
	answer := ontologyAnswerFromCoverage(plan.Coverage)
	metricID := ""
	if plan.Metric != nil {
		metricID = plan.Metric.ID
		answer.Steps.MetricIDs = []string{plan.Metric.ID}
		if plan.Metric.TermID != "" {
			answer.Steps.TermIDs = []string{plan.Metric.TermID}
		}
		if plan.Metric.Sheet != "" || plan.Metric.SourceTitle != "" {
			answer.Citations = []OntologyCitation{{
				SourceTitle: plan.Metric.SourceTitle,
				SheetName:   plan.Metric.Sheet,
				DatasetID:   plan.Metric.DatasetID,
			}}
		}
	}
	if plan.Coverage.Covered && plan.Metric != nil {
		value, sqlText, joins, code := s.executeOntologyMetric(ctx, opts, plan.Metric, plan.columns)
		if code != "" {
			answer.OK = false
			answer.Covered = false
			answer.Coverage = 0
			answer.Code = code
			answer.SQL = ""
			answer.Value = nil
			answer.DoNotFallBack = true
			answer.Reason = code
		} else {
			answer.OK = true
			answer.Covered = true
			answer.Coverage = 1
			answer.Code = "ok"
			answer.SQL = sqlText
			answer.Value = &value
			answer.Steps.JoinIDs = joins
			answer.DoNotFallBack = false
			answer.Reason = ""
		}
	}
	answer = s.upgradeUncoveredOntologyBaseline(ctx, opts, strings.TrimSpace(opts.Query), answer)
	s.logOntologyAsk(started, answer.Code, metricID)
	return answer, nil
}

func (s *SQLiteStore) logOntologyAsk(started time.Time, code, metricID string) {
	if s != nil && s.DataOntologyEnabled() {
		log.Printf("[data-ontology] ask code=%s metric=%s ms=%d", code, metricID, time.Since(started).Milliseconds())
	}
}

func ontologyAnswerFromCoverage(cov OntologyCoverage) OntologyAnswer {
	return OntologyAnswer{
		Kind: cov.Kind, Covered: cov.Covered, Code: cov.Code, Rows: []any{},
		Steps: OntologySteps{}, Missing: cov.Missing, Nearest: cov.Nearest,
		Reason: cov.Reason, DoNotFallBack: cov.DoNotFallBack, Coverage: cov.Coverage,
	}
}

func (s *SQLiteStore) planOntologyAsk(ctx context.Context, opts SearchOptions) (ontologyAskPlan, error) {
	if s == nil || s.db == nil {
		return ontologyAskPlan{}, fmt.Errorf("knowledge store is nil")
	}
	if !s.DataOntologyEnabled() {
		return ontologyAskPlan{Coverage: ontologyNotMeasure(nil, nil)}, nil
	}
	ok, err := tableExists(ctx, s.db, "kb_ontology_metrics")
	if err != nil || !ok {
		return ontologyAskPlan{Coverage: ontologyNotMeasure(nil, nil)}, err
	}
	question := strings.TrimSpace(opts.Query)
	if question == "" {
		return ontologyAskPlan{Coverage: ontologyNotMeasure(nil, nil)}, nil
	}
	metrics, err := s.loadOntologyAskMetrics(ctx, opts)
	if err != nil {
		return ontologyAskPlan{}, err
	}
	terms, err := s.loadOntologyAskTerms(ctx, opts)
	if err != nil {
		return ontologyAskPlan{}, err
	}
	hits := ontologyMatchAskHits(question, metrics, terms)
	if len(hits) == 0 && s.HasEmbedder() {
		hits = s.embedOntologyAskHits(ctx, question, metrics, terms)
	}
	nearest := ontologyNearestSuggested(question, metrics, terms)
	plan := ontologyDecideAsk(question, hits, nearest, metrics)
	// Coverage reads live leaves before it says the question is answerable.
	// A disabled column, a broken binding, or an empty cell set refuses here,
	// including when the stored metric latch is still 0. Ask reuses the lookup.
	if plan.Coverage.Covered && plan.Metric != nil {
		leaves := ontologyAggregateLeaves(plan.Metric.Expr)
		columns, code := s.prepareOntologyMetricColumns(ctx, opts, plan.Metric, leaves)
		if code == "" && len(leaves) == 0 {
			code = "metric_sql_invalid"
		}
		if code != "" {
			matched := plan.Coverage.Matched
			plan.Coverage = ontologyRefuse(code, "measure", matched, nil, nil)
		} else {
			plan.columns = columns
		}
	}
	return plan, nil
}

func ontologyNotMeasure(nearest []OntologyMatch, missing []string) OntologyCoverage {
	return OntologyCoverage{
		Kind: "not_measure", Code: "not_measure", Coverage: 0,
		Nearest: nearest, Missing: missing, Reason: "not_measure", DoNotFallBack: false,
	}
}

func ontologyRefuse(code, kind string, matched, nearest []OntologyMatch, missing []string) OntologyCoverage {
	if kind == "" {
		kind = "measure"
	}
	return OntologyCoverage{
		Kind: kind, Code: code, Coverage: 0, Matched: matched, Nearest: nearest,
		Missing: missing, Reason: code, DoNotFallBack: true,
	}
}

type ontologyAskNeedle struct {
	Text string
	Hit  ontologyAskHit
}

func ontologyMatchAskHits(question string, metrics []ontologyAskMetric, terms []ontologyAskTerm) []ontologyAskHit {
	runes := []rune(strings.ToLower(question))
	var needles []ontologyAskNeedle
	for i := range metrics {
		if metrics[i].ID == "" || !metricConfirmed(metrics[i]) {
			continue
		}
		needles = append(needles, ontologyNeedles(metrics[i].Name, metrics[i].Synonyms, ontologyAskHit{
			Kind: "metric", ID: metrics[i].ID, Name: metrics[i].Name, DatasetID: metrics[i].DatasetID, TermID: metrics[i].TermID,
		})...)
	}
	for i := range terms {
		if terms[i].Status != SourceLinkStatusConfirmed || !terms[i].Numeric {
			continue
		}
		needles = append(needles, ontologyNeedles(terms[i].Name, terms[i].Synonyms, ontologyAskHit{
			Kind: "term", ID: terms[i].ID, Name: terms[i].Name, DatasetID: terms[i].DatasetID,
		})...)
	}
	normalized := normalizeSpreadsheetColumnName(question)
	var found []ontologyAskHit
	for _, needle := range needles {
		text := []rune(strings.ToLower(strings.TrimSpace(needle.Text)))
		if len(text) < 2 {
			continue
		}
		for _, span := range runeIndexAll(runes, text) {
			hit := needle.Hit
			hit.Text = needle.Text
			hit.Start, hit.End = span[0], span[1]
			found = append(found, hit)
		}
		key := normalizeSpreadsheetColumnName(needle.Text)
		if len([]rune(key)) >= 2 && strings.Contains(normalized, key) {
			for _, span := range ontologyLooseSpans(runes, needle.Text) {
				hit := needle.Hit
				hit.Text = needle.Text
				hit.Start, hit.End = span[0], span[1]
				found = append(found, hit)
			}
		}
	}
	found = append(found, ontologyLatinWordHits(question, needles)...)
	return ontologyKeepLongestHits(found)
}

func ontologyNeedles(name string, synonyms []string, hit ontologyAskHit) []ontologyAskNeedle {
	var out []ontologyAskNeedle
	seen := map[string]struct{}{}
	for _, text := range append([]string{name}, synonyms...) {
		text = strings.TrimSpace(text)
		if len([]rune(text)) < 2 {
			continue
		}
		if _, ok := seen[strings.ToLower(text)]; ok {
			continue
		}
		seen[strings.ToLower(text)] = struct{}{}
		out = append(out, ontologyAskNeedle{Text: text, Hit: hit})
	}
	return out
}

func ontologyLatinWordHits(question string, needles []ontologyAskNeedle) []ontologyAskHit {
	raw := []rune(strings.ToLower(question))
	var hits []ontologyAskHit
	start := -1
	flush := func(end int) {
		if start < 0 || end-start < 2 {
			start = -1
			return
		}
		token := string(raw[start:end])
		if ontologyHanOrDigit(token) {
			start = -1
			return
		}
		key := normalizeSpreadsheetColumnName(token)
		for _, needle := range needles {
			if normalizeSpreadsheetColumnName(needle.Text) == key {
				hit := needle.Hit
				hit.Start, hit.End = start, end
				hits = append(hits, hit)
				break
			}
		}
		start = -1
	}
	for i, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(raw))
	return hits
}

func ontologyHanOrDigit(token string) bool {
	for _, r := range token {
		if unicode.Is(unicode.Han, r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func ontologyKeepLongestHits(hits []ontologyAskHit) []ontologyAskHit {
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && ontologyHitPreferred(hits[j], hits[j-1]); j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	var kept []ontologyAskHit
	for _, hit := range hits {
		if ontologyHitCovered(hit, kept) {
			continue
		}
		kept = append(kept, hit)
	}
	return kept
}

// ontologyHitCovered drops a shorter overlapping fragment. Two confirmed
// metrics that share the same span stay, so the question is ambiguous
// instead of summing whichever row the query returned first.
func ontologyHitCovered(hit ontologyAskHit, kept []ontologyAskHit) bool {
	hitLen := hit.End - hit.Start
	for _, prior := range kept {
		if hit.Start == 0 && hit.End == 0 {
			if prior.Start == 0 && prior.End == 0 && prior.Kind == hit.Kind && prior.ID == hit.ID && prior.Text == hit.Text {
				return true
			}
			continue
		}
		if prior.Start == 0 && prior.End == 0 {
			continue
		}
		if hit.Start >= prior.End || hit.End <= prior.Start {
			continue
		}
		if hitLen < prior.End-prior.Start {
			return true
		}
		if prior.Kind == hit.Kind && prior.ID == hit.ID && hit.Start >= prior.Start && hit.End <= prior.End {
			return true
		}
	}
	return false
}

func ontologyHitPreferred(a, b ontologyAskHit) bool {
	la, lb := a.End-a.Start, b.End-b.Start
	if la != lb {
		return la > lb
	}
	if a.Kind != b.Kind {
		return a.Kind == "metric"
	}
	return a.Start < b.Start
}

func (s *SQLiteStore) embedOntologyAskHits(ctx context.Context, question string, metrics []ontologyAskMetric, terms []ontologyAskTerm) []ontologyAskHit {
	emb := s.currentEmbedder()
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	vector, err := embedding.EmbedAs(emb, question, embedding.RoleQuery)
	if err != nil || len(vector) == 0 {
		return nil
	}
	queryNorm, ok := embeddingVectorNorm(vector, 0)
	if !ok {
		return nil
	}
	type scored struct {
		hit   ontologyAskHit
		score float64
	}
	var ranked []scored
	for i := range terms {
		term := terms[i]
		if term.Status != SourceLinkStatusConfirmed || len(term.Embedding) == 0 {
			continue
		}
		termVec, termNorm, valid := bytesToFloat32SliceWithNorm(term.Embedding, len(vector))
		if !valid {
			continue
		}
		score := cosineSimilarityPrecomputed(vector, queryNorm, termVec, termNorm)
		if score < ontologyAskCosineMin {
			continue
		}
		if metric, ok := metricForTerm(metrics, term); ok {
			ranked = append(ranked, scored{hit: ontologyAskHit{
				Kind: "metric", ID: metric.ID, Name: metric.Name, DatasetID: metric.DatasetID, TermID: metric.TermID,
			}, score: score})
			continue
		}
		if term.Numeric {
			ranked = append(ranked, scored{hit: ontologyAskHit{
				Kind: "term", ID: term.ID, Name: term.Name, DatasetID: term.DatasetID,
			}, score: score})
		}
	}
	for i := 1; i < len(ranked); i++ {
		for j := i; j > 0 && ranked[j].score > ranked[j-1].score; j-- {
			ranked[j], ranked[j-1] = ranked[j-1], ranked[j]
		}
	}
	if len(ranked) > 8 {
		ranked = ranked[:8]
	}
	out := make([]ontologyAskHit, 0, len(ranked))
	seen := map[string]struct{}{}
	for _, item := range ranked {
		key := item.hit.Kind + "\n" + item.hit.ID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item.hit)
	}
	return out
}

func metricForTerm(metrics []ontologyAskMetric, term ontologyAskTerm) (ontologyAskMetric, bool) {
	for _, metric := range metrics {
		if !metricConfirmed(metric) {
			continue
		}
		if metric.TermID == term.ID || (metric.DatasetID == term.DatasetID && metric.Name == term.Name) {
			return metric, true
		}
	}
	return ontologyAskMetric{}, false
}

func metricConfirmed(metric ontologyAskMetric) bool {
	return metric.Confirmed
}

func ontologyNearestSuggested(question string, metrics []ontologyAskMetric, terms []ontologyAskTerm) []OntologyMatch {
	runes := []rune(strings.ToLower(question))
	var out []OntologyMatch
	seen := map[string]struct{}{}
	add := func(kind, id, name, dataset, text string) {
		if len([]rune(strings.TrimSpace(text))) < 2 {
			return
		}
		if len(runeIndexAll(runes, []rune(strings.ToLower(text)))) == 0 && !strings.Contains(normalizeSpreadsheetColumnName(question), normalizeSpreadsheetColumnName(text)) {
			return
		}
		key := kind + "\n" + id
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, OntologyMatch{Kind: kind, ID: id, Name: name, DatasetID: dataset})
	}
	for _, metric := range metrics {
		if metricConfirmedStatus(metric) {
			continue
		}
		add("metric", metric.ID, metric.Name, metric.DatasetID, metric.Name)
	}
	for _, term := range terms {
		if term.Status == SourceLinkStatusConfirmed || !term.Numeric {
			continue
		}
		add("term", term.ID, term.Name, term.DatasetID, term.Name)
		for _, synonym := range term.Synonyms {
			add("term", term.ID, term.Name, term.DatasetID, synonym)
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func metricConfirmedStatus(metric ontologyAskMetric) bool {
	return metric.Confirmed
}

func ontologyDecideAsk(question string, hits []ontologyAskHit, nearest []OntologyMatch, metrics []ontologyAskMetric) ontologyAskPlan {
	byMetric := map[string]ontologyAskMetric{}
	for _, metric := range metrics {
		byMetric[metric.ID] = metric
	}
	var metricHits []ontologyAskHit
	var termHits []ontologyAskHit
	seenM := map[string]struct{}{}
	seenT := map[string]struct{}{}
	for _, hit := range hits {
		if hit.Kind == "metric" {
			if _, ok := seenM[hit.ID]; ok {
				continue
			}
			seenM[hit.ID] = struct{}{}
			metricHits = append(metricHits, hit)
			continue
		}
		if _, ok := seenT[hit.ID]; ok {
			continue
		}
		seenT[hit.ID] = struct{}{}
		termHits = append(termHits, hit)
	}
	matched := ontologyHitsToMatches(append(append([]ontologyAskHit{}, metricHits...), termHits...))
	if len(metricHits) == 0 && len(termHits) == 0 {
		return ontologyAskPlan{Coverage: ontologyNotMeasure(nearest, nil)}
	}
	// Coverage removes the selected metric's spans, including every synonym
	// span. Another confirmed term stays in the residual so the question is
	// not answered with that metric alone. With no metric, term spans are
	// removed and a bare term question can be metric_not_confirmed.
	residual, explanation := ontologyAskResidual(question, ontologyMetricResidualHits(hits, metricHits))
	missing := ontologyMissing(residual)
	if explanation {
		cov := ontologyNotMeasure(nil, nil)
		cov.Matched = matched
		return ontologyAskPlan{Coverage: cov}
	}
	if len(metricHits) > 1 {
		return ontologyAskPlan{Coverage: ontologyRefuse("metric_ambiguous", "measure", ontologyHitsToMatches(metricHits), nil, missing)}
	}
	if len(metricHits) == 0 {
		if residual == "" {
			return ontologyAskPlan{Coverage: ontologyRefuse("metric_not_confirmed", "measure", nil, ontologyHitsToMatches(termHits), nil)}
		}
		return ontologyAskPlan{Coverage: ontologyRefuse("filter_unsupported", "measure", matched, nil, missing)}
	}
	metric := byMetric[metricHits[0].ID]
	plan := ontologyAskPlan{Metric: &metric}
	if residual != "" {
		plan.Coverage = ontologyRefuse("filter_unsupported", "measure", ontologyHitsToMatches(metricHits), nil, missing)
		return plan
	}
	if len(metric.GroupBy) > 0 {
		plan.Coverage = ontologyRefuse("group_by_unsupported", "measure", ontologyHitsToMatches(metricHits), nil, nil)
		return plan
	}
	if !metric.ExprOK {
		plan.Coverage = ontologyRefuse("metric_sql_invalid", "measure", ontologyHitsToMatches(metricHits), nil, nil)
		return plan
	}
	plan.Coverage = OntologyCoverage{
		Kind: "measure", Covered: true, Coverage: 1, Code: "ok",
		Matched: ontologyHitsToMatches(metricHits), DoNotFallBack: false,
	}
	return plan
}

func ontologyMetricResidualHits(hits, metricHits []ontologyAskHit) []ontologyAskHit {
	if len(metricHits) == 0 {
		return hits
	}
	ids := make(map[string]struct{}, len(metricHits))
	for _, hit := range metricHits {
		ids[hit.ID] = struct{}{}
	}
	blank := make([]ontologyAskHit, 0, len(hits))
	for _, hit := range hits {
		if hit.Kind != "metric" {
			continue
		}
		if _, ok := ids[hit.ID]; !ok {
			continue
		}
		blank = append(blank, hit)
	}
	return blank
}

func ontologyHitsToMatches(hits []ontologyAskHit) []OntologyMatch {
	out := make([]OntologyMatch, 0, len(hits))
	for _, hit := range hits {
		out = append(out, OntologyMatch{Kind: hit.Kind, ID: hit.ID, Name: hit.Name, DatasetID: hit.DatasetID})
	}
	return out
}

func ontologyMissing(residual string) []string {
	residual = strings.TrimSpace(residual)
	if residual == "" {
		return nil
	}
	return []string{residual}
}

func ontologyAskResidual(question string, hits []ontologyAskHit) (string, bool) {
	runes := []rune(strings.ToLower(question))
	for _, hit := range hits {
		if hit.End > hit.Start && hit.Start >= 0 && hit.End <= len(runes) {
			for i := hit.Start; i < hit.End; i++ {
				runes[i] = ' '
			}
			continue
		}
		// A normalized match has no raw span. Blank the same letters across
		// separators so "sales-amount" does not stay behind as a filter.
		blankOntologyLooseHit(runes, hit.Text)
	}
	hadPhrase := ontologyRunesHavePhrase(runes, ontologyAskPhrases)
	blankOntologyPhrases(runes, ontologyAskPhrases)
	blankOntologyStopwords(runes, ontologyAskStopwords)
	residual := strings.TrimSpace(strings.Join(strings.Fields(string(runes)), " "))
	if ontologyResidualEmpty(residual) {
		return "", hadPhrase
	}
	return residual, false
}

func blankOntologyLooseHit(runes []rune, needle string) {
	for _, span := range ontologyLooseSpans(runes, needle) {
		for i := span[0]; i < span[1]; i++ {
			runes[i] = ' '
		}
	}
}

func ontologyLooseSpans(runes []rune, needle string) [][2]int {
	key := ontologyLooseKey(needle)
	if len(key) < 2 {
		return nil
	}
	var spans [][2]int
	for start := 0; start < len(runes); start++ {
		end := ontologyLooseMatch(runes, start, key)
		if end <= start {
			continue
		}
		spans = append(spans, [2]int{start, end})
		start = end - 1
	}
	return spans
}

func ontologyLooseKey(needle string) []rune {
	var key []rune
	for _, r := range strings.ToLower(needle) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			key = append(key, r)
		}
	}
	return key
}

func ontologyLooseMatch(runes []rune, start int, key []rune) int {
	if start >= len(runes) || len(key) == 0 {
		return -1
	}
	first := unicode.ToLower(runes[start])
	if first != key[0] || (!unicode.IsLetter(first) && !unicode.IsDigit(first)) {
		return -1
	}
	ki := 1
	last := start + 1
	for i := start + 1; i < len(runes) && ki < len(key); i++ {
		r := unicode.ToLower(runes[i])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		if r != key[ki] {
			return -1
		}
		ki++
		last = i + 1
	}
	if ki != len(key) {
		return -1
	}
	return last
}

func ontologyRunesHavePhrase(runes []rune, phrases []string) bool {
	for _, phrase := range phrases {
		needle := []rune(strings.ToLower(phrase))
		if len(needle) == 0 {
			continue
		}
		if len(runeIndexAll(runes, needle)) > 0 {
			return true
		}
	}
	return false
}

func blankOntologyPhrases(runes []rune, phrases []string) {
	ordered := append([]string(nil), phrases...)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && len([]rune(ordered[j])) > len([]rune(ordered[j-1])); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	for _, phrase := range ordered {
		needle := []rune(strings.ToLower(phrase))
		if len(needle) == 0 {
			continue
		}
		for _, span := range runeIndexAll(runes, needle) {
			for i := span[0]; i < span[1]; i++ {
				runes[i] = ' '
			}
		}
	}
}

func blankOntologyStopwords(runes []rune, words []string) {
	ordered := append([]string(nil), words...)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && len([]rune(ordered[j])) > len([]rune(ordered[j-1])); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	for _, word := range ordered {
		needle := []rune(strings.ToLower(word))
		if len(needle) == 0 {
			continue
		}
		latin := ontologyASCIIWord(word)
		from := 0
		for from <= len(runes)-len(needle) {
			span := runeIndexFrom(runes, needle, from)
			if span[0] < 0 {
				break
			}
			if !latin || ontologyWordBounded(runes, span[0], span[1]) {
				for i := span[0]; i < span[1]; i++ {
					runes[i] = ' '
				}
			}
			from = span[0] + 1
		}
	}
}

func ontologyASCIIWord(word string) bool {
	if strings.TrimSpace(word) == "" {
		return false
	}
	for _, r := range word {
		if r == ' ' {
			continue
		}
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

func ontologyWordBounded(runes []rune, start, end int) bool {
	if start > 0 && ontologyLatinLetter(runes[start-1]) {
		return false
	}
	if end < len(runes) && ontologyLatinLetter(runes[end]) {
		return false
	}
	return true
}

func ontologyLatinLetter(r rune) bool {
	return r >= 'a' && r <= 'z'
}

func ontologyResidualEmpty(text string) bool {
	var han, latin, digit int
	flush := func() bool {
		if han >= 2 || latin >= 3 || digit >= 2 {
			return false
		}
		han, latin, digit = 0, 0, 0
		return true
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			if latin > 0 || digit > 0 {
				if !flush() {
					return false
				}
			}
			han++
		case r >= 'a' && r <= 'z':
			if han > 0 || digit > 0 {
				if !flush() {
					return false
				}
			}
			latin++
		case unicode.IsDigit(r):
			if han > 0 || latin > 0 {
				if !flush() {
					return false
				}
			}
			digit++
		default:
			if !flush() {
				return false
			}
		}
	}
	return flush()
}

func runeIndexAll(hay, needle []rune) [][2]int {
	var out [][2]int
	from := 0
	for from <= len(hay)-len(needle) {
		span := runeIndexFrom(hay, needle, from)
		if span[0] < 0 {
			break
		}
		out = append(out, span)
		from = span[0] + 1
	}
	return out
}

func runeIndexFrom(hay, needle []rune, from int) [2]int {
	if len(needle) == 0 || from < 0 {
		return [2]int{-1, -1}
	}
	for i := from; i+len(needle) <= len(hay); i++ {
		match := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return [2]int{i, i + len(needle)}
		}
	}
	return [2]int{-1, -1}
}

func (s *SQLiteStore) loadOntologyAskMetrics(ctx context.Context, opts SearchOptions) ([]ontologyAskMetric, error) {
	where, args := ontologyAskWhere(opts)
	rows, err := s.db.QueryContext(ctx, `SELECT m.id, m.name, m.dataset_id, COALESCE(m.term_id, ''), m.expr_json, m.grain_json, m.status, m.broken,
			COALESCE(t.sheet_name, ''), COALESCE(s.title, ''), COALESCE(term.synonyms_json, '[]')
		FROM kb_ontology_metrics m
		JOIN kb_tables t ON t.id = m.dataset_id
		JOIN knowledge_sources s ON s.id = t.source_id
		LEFT JOIN kb_ontology_terms term ON term.id = m.term_id
		WHERE `+strings.Join(where, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ontologyAskMetric
	for rows.Next() {
		var metric ontologyAskMetric
		var status, synonyms string
		var broken int
		if err := rows.Scan(&metric.ID, &metric.Name, &metric.DatasetID, &metric.TermID, &metric.ExprJSON, &metric.GrainJSON, &status, &broken, &metric.Sheet, &metric.SourceTitle, &synonyms); err != nil {
			return nil, err
		}
		metric.Broken = broken != 0
		metric.Synonyms = decodeOntologySynonyms(synonyms)
		metric.Confirmed = status == SourceLinkStatusConfirmed
		if err := json.Unmarshal([]byte(metric.ExprJSON), &metric.Expr); err == nil && ontologyExprAllowed(metric.Expr) {
			metric.ExprOK = true
		}
		var grain struct {
			GroupBy []string `json:"group_by"`
		}
		_ = json.Unmarshal([]byte(metric.GrainJSON), &grain)
		metric.GroupBy = grain.GroupBy
		out = append(out, metric)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) loadOntologyAskTerms(ctx context.Context, opts SearchOptions) ([]ontologyAskTerm, error) {
	where, args := ontologyAskWhere(opts)
	rows, err := s.db.QueryContext(ctx, `SELECT term.id, term.name, term.status, term.synonyms_json, term.embedding,
			b.dataset_id, b.column_id, c.value_type, COALESCE(c.status, 'active')
		FROM kb_ontology_terms term
		JOIN kb_ontology_term_bindings b ON b.term_id = term.id
		JOIN kb_columns c ON c.id = b.column_id
		JOIN kb_tables t ON t.id = b.dataset_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE `+strings.Join(where, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ontologyAskTerm
	for rows.Next() {
		var term ontologyAskTerm
		var synonyms, valueType, columnStatus string
		var blob []byte
		if err := rows.Scan(&term.ID, &term.Name, &term.Status, &synonyms, &blob, &term.DatasetID, &term.ColumnID, &valueType, &columnStatus); err != nil {
			return nil, err
		}
		term.Synonyms = decodeOntologySynonyms(synonyms)
		term.Embedding = blob
		// Measure hits use only an active number column. A disabled binding
		// stays in the row so a confirmed metric can still match by name or
		// embedding; it is not itself a numeric term.
		term.Numeric = valueType == tableValueTypeNumber && columnStatus == spreadsheetStatusActive
		out = append(out, term)
	}
	return out, rows.Err()
}

func ontologyAskWhere(opts SearchOptions) ([]string, []any) {
	return ontologySourceWhere(OntologyReadOptions{
		OwnerID: opts.OwnerID, OwnerLineage: opts.OwnerLineage, IncludeEmptyOwner: opts.IncludeEmptyOwner,
		UseMembership: opts.UseMembership, TenantID: opts.TenantID, ProjectPath: opts.ProjectPath,
		SearchScope: opts.SearchScope, SourceID: opts.SourceID,
	})
}

type ontologyLeafColumn struct {
	DatasetID string
	ColumnID  string
	ValueType string
	Status    string
	Cells     int
	Broken    bool
	Visible   bool
}

func (s *SQLiteStore) executeOntologyMetric(ctx context.Context, opts SearchOptions, metric *ontologyAskMetric, prepared map[string]ontologyLeafColumn) (float64, string, []string, string) {
	if metric == nil || !metric.ExprOK {
		return 0, "", nil, "metric_sql_invalid"
	}
	leaves := ontologyAggregateLeaves(metric.Expr)
	if len(leaves) == 0 {
		return 0, "", nil, "metric_sql_invalid"
	}
	columns := prepared
	if columns == nil {
		var code string
		columns, code = s.prepareOntologyMetricColumns(ctx, opts, metric, leaves)
		if code != "" {
			return 0, "", nil, code
		}
	}
	datasets := map[string]struct{}{}
	for _, column := range columns {
		datasets[column.DatasetID] = struct{}{}
	}
	if len(datasets) > 1 {
		if len(leaves) != 1 || leaves[0].Op != "sum" {
			return 0, "", nil, "metric_sql_invalid"
		}
		return s.executeOntologyJoinedSum(ctx, leaves[0], columns[leaves[0].Col.ColumnID])
	}
	return s.executeOntologySameDataset(ctx, metric.Expr, leaves)
}

func ontologyAggregateLeaves(expr OntologyExpr) []OntologyExpr {
	switch expr.Op {
	case "sum", "avg", "min", "max", "count":
		if expr.Col == nil {
			return nil
		}
		return []OntologyExpr{expr}
	case "add", "sub", "mul", "div":
		var out []OntologyExpr
		for _, arg := range expr.Args {
			out = append(out, ontologyAggregateLeaves(arg)...)
		}
		return out
	default:
		return nil
	}
}

func (s *SQLiteStore) prepareOntologyMetricColumns(ctx context.Context, opts SearchOptions, metric *ontologyAskMetric, leaves []OntologyExpr) (map[string]ontologyLeafColumn, string) {
	okLeaves := make([]OntologyExpr, 0, len(leaves))
	okColumns := make([]ontologyLeafColumn, 0, len(leaves))
	okBindings := make([]int, 0, len(leaves))
	hard := ""
	for _, leaf := range leaves {
		column, bindingBroken, code := s.lookupOntologyLeafColumn(ctx, opts, metric, leaf)
		if code != "" {
			if hard == "" {
				hard = code
			}
			continue
		}
		okLeaves = append(okLeaves, leaf)
		okColumns = append(okColumns, column)
		okBindings = append(okBindings, bindingBroken)
	}
	if ontologyLeavesDisabled(okColumns) {
		return nil, "metric_column_disabled"
	}
	if hard != "" {
		return nil, hard
	}
	if code := ontologyMetricLeafRefusal(metric, okLeaves, okColumns, okBindings); code != "" {
		return nil, code
	}
	columns := make(map[string]ontologyLeafColumn, len(okColumns))
	for _, column := range okColumns {
		columns[column.ColumnID] = column
	}
	return columns, ""
}

func ontologyLeavesDisabled(columns []ontologyLeafColumn) bool {
	for _, column := range columns {
		if column.Status == spreadsheetStatusDisabled {
			return true
		}
	}
	return false
}

func ontologyMetricLeafRefusal(metric *ontologyAskMetric, leaves []OntologyExpr, columns []ontologyLeafColumn, bindings []int) string {
	if len(leaves) != len(columns) || len(columns) != len(bindings) {
		return "metric_sql_invalid"
	}
	for i, column := range columns {
		if leaves[i].Op != "count" && column.ValueType != tableValueTypeNumber {
			return "metric_sql_invalid"
		}
	}
	for i, column := range columns {
		if bindings[i] == ontologyBindingRowMissing {
			return "metric_sql_invalid"
		}
		if (metric != nil && metric.Broken) || bindings[i] != 0 || column.Cells == 0 {
			return "cells_not_in_store"
		}
	}
	return ""
}

func (s *SQLiteStore) lookupOntologyLeafColumn(ctx context.Context, opts SearchOptions, metric *ontologyAskMetric, leaf OntologyExpr) (ontologyLeafColumn, int, string) {
	if leaf.Col == nil {
		return ontologyLeafColumn{}, 0, "metric_sql_invalid"
	}
	where, args := ontologyAskWhere(opts)
	args = append([]any{leaf.Col.ColumnID, leaf.Col.DatasetID}, args...)
	var column ontologyLeafColumn
	err := s.db.QueryRowContext(ctx, `SELECT c.table_id, c.id, c.value_type, COALESCE(c.status, 'active'),
			(SELECT COUNT(*) FROM kb_cells k WHERE k.table_id = c.table_id AND k.column_id = c.id)
		FROM kb_columns c
		JOIN kb_tables t ON t.id = c.table_id
		JOIN knowledge_sources s ON s.id = t.source_id
		WHERE c.id = ? AND c.table_id = ? AND `+strings.Join(where, " AND "), args...).Scan(&column.DatasetID, &column.ColumnID, &column.ValueType, &column.Status, &column.Cells)
	if err != nil {
		return ontologyLeafColumn{}, 0, "metric_sql_invalid"
	}
	column.Visible = true
	var bindingBroken int
	if metric != nil && metric.TermID != "" {
		// The leaf has to be one of this term's bindings. A missing row is an
		// invalid expression. broken=1 is reported separately. Formula metrics
		// have no term id and do not take this path.
		err = s.db.QueryRowContext(ctx, `SELECT broken FROM kb_ontology_term_bindings
			WHERE term_id = ? AND dataset_id = ? AND column_id = ?`,
			metric.TermID, column.DatasetID, column.ColumnID).Scan(&bindingBroken)
		if errors.Is(err, sql.ErrNoRows) {
			return column, ontologyBindingRowMissing, ""
		}
		if err != nil {
			return ontologyLeafColumn{}, 0, "metric_sql_invalid"
		}
	}
	return column, bindingBroken, ""
}

func (s *SQLiteStore) executeOntologySameDataset(ctx context.Context, expr OntologyExpr, leaves []OntologyExpr) (float64, string, []string, string) {
	if len(leaves) == 1 && len(expr.Args) == 0 {
		sqlText, args := ontologySimpleAggregateSQL(leaves[0])
		value, code := s.queryOntologyScalar(ctx, sqlText, args)
		return value, sqlText, nil, code
	}
	sqlText, args := ontologyLeafAggregateSQL(leaves)
	values, code := s.queryOntologyLeafValues(ctx, sqlText, args, leaves)
	if code != "" {
		return 0, "", nil, code
	}
	value, code := ontologyEvalExpr(expr, values)
	if code != "" {
		return 0, "", nil, code
	}
	return value, sqlText, nil, ""
}

func ontologySimpleAggregateSQL(leaf OntologyExpr) (string, []any) {
	switch leaf.Op {
	case "count":
		return `SELECT COUNT(*) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ?`, []any{leaf.Col.DatasetID, leaf.Col.ColumnID}
	case "avg":
		return `SELECT AVG(c.number_value) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ? AND c.number_value IS NOT NULL`, []any{leaf.Col.DatasetID, leaf.Col.ColumnID}
	case "min":
		return `SELECT MIN(c.number_value) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ? AND c.number_value IS NOT NULL`, []any{leaf.Col.DatasetID, leaf.Col.ColumnID}
	case "max":
		return `SELECT MAX(c.number_value) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ? AND c.number_value IS NOT NULL`, []any{leaf.Col.DatasetID, leaf.Col.ColumnID}
	default:
		return `SELECT SUM(c.number_value) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ? AND c.number_value IS NOT NULL`, []any{leaf.Col.DatasetID, leaf.Col.ColumnID}
	}
}

func ontologyLeafAggregateSQL(leaves []OntologyExpr) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, len(leaves)+1+len(leaves))
	b.WriteString("SELECT ")
	ids := make([]string, 0, len(leaves))
	seen := map[string]struct{}{}
	datasetID := ""
	for i, leaf := range leaves {
		if i > 0 {
			b.WriteString(", ")
		}
		fn := "SUM"
		switch leaf.Op {
		case "avg":
			fn = "AVG"
		case "min":
			fn = "MIN"
		case "max":
			fn = "MAX"
		case "count":
			fn = "COUNT"
		}
		if leaf.Op == "count" {
			fmt.Fprintf(&b, "COUNT(CASE WHEN c.column_id = ? THEN 1 END)")
		} else {
			fmt.Fprintf(&b, "%s(CASE WHEN c.column_id = ? THEN c.number_value END)", fn)
		}
		args = append(args, leaf.Col.ColumnID)
		datasetID = leaf.Col.DatasetID
		if _, ok := seen[leaf.Col.ColumnID]; !ok {
			seen[leaf.Col.ColumnID] = struct{}{}
			ids = append(ids, leaf.Col.ColumnID)
		}
	}
	b.WriteString(" FROM kb_cells c WHERE c.table_id = ? AND c.column_id IN (")
	args = append(args, datasetID)
	for i, id := range ids {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("?")
		args = append(args, id)
	}
	b.WriteString(") AND c.number_value IS NOT NULL")
	return b.String(), args
}

func (s *SQLiteStore) executeOntologyJoinedSum(ctx context.Context, leaf OntologyExpr, column ontologyLeafColumn) (float64, string, []string, string) {
	var joinID, leftDataset, leftColumn, rightDataset, rightColumn string
	err := s.db.QueryRowContext(ctx, `SELECT id, left_dataset_id, left_column_id, right_dataset_id, right_column_id
		FROM kb_ontology_joins
		WHERE status = ? AND broken = 0
		  AND ((left_dataset_id = ? AND right_dataset_id = ?) OR (left_dataset_id = ? AND right_dataset_id = ?))
		LIMIT 1`, SourceLinkStatusConfirmed, column.DatasetID, leaf.Col.DatasetID, leaf.Col.DatasetID, column.DatasetID).Scan(&joinID, &leftDataset, &leftColumn, &rightDataset, &rightColumn)
	if err != nil {
		return 0, "", nil, "join_not_confirmed"
	}
	keyOnMeasure, otherDataset, otherColumn := leftColumn, rightDataset, rightColumn
	if column.DatasetID == rightDataset {
		keyOnMeasure, otherDataset, otherColumn = rightColumn, leftDataset, leftColumn
	}
	sqlText := `SELECT SUM(m.number_value)
FROM kb_cells m
JOIN kb_cells jl ON jl.row_id = m.row_id AND jl.table_id = m.table_id AND jl.column_id = ?
JOIN kb_cells jr ON jr.table_id = ? AND jr.column_id = ? AND jr.normalized_value = jl.normalized_value
WHERE m.table_id = ? AND m.column_id = ? AND m.number_value IS NOT NULL`
	value, code := s.queryOntologyScalar(ctx, sqlText, []any{keyOnMeasure, otherDataset, otherColumn, column.DatasetID, column.ColumnID})
	if code != "" {
		return 0, "", nil, code
	}
	return value, sqlText, []string{joinID}, ""
}

func (s *SQLiteStore) queryOntologyScalar(ctx context.Context, sqlText string, args []any) (float64, string) {
	qctx, cancel := context.WithTimeout(ctx, ontologyAskTimeout)
	defer cancel()
	var value sql.NullFloat64
	if err := s.db.QueryRowContext(qctx, sqlText, args...).Scan(&value); err != nil || !value.Valid {
		return 0, "metric_sql_invalid"
	}
	return value.Float64, ""
}

func (s *SQLiteStore) queryOntologyLeafValues(ctx context.Context, sqlText string, args []any, leaves []OntologyExpr) (map[string]float64, string) {
	qctx, cancel := context.WithTimeout(ctx, ontologyAskTimeout)
	defer cancel()
	holders := make([]sql.NullFloat64, len(leaves))
	ptrs := make([]any, len(leaves))
	for i := range holders {
		ptrs[i] = &holders[i]
	}
	if err := s.db.QueryRowContext(qctx, sqlText, args...).Scan(ptrs...); err != nil {
		return nil, "metric_sql_invalid"
	}
	values := map[string]float64{}
	for i, leaf := range leaves {
		if !holders[i].Valid {
			return nil, "metric_sql_invalid"
		}
		values[leaf.Col.ColumnID+"\n"+leaf.Op] = holders[i].Float64
	}
	return values, ""
}

func ontologyEvalExpr(expr OntologyExpr, values map[string]float64) (float64, string) {
	switch expr.Op {
	case "sum", "avg", "min", "max", "count":
		if expr.Col == nil {
			return 0, "metric_sql_invalid"
		}
		value, ok := values[expr.Col.ColumnID+"\n"+expr.Op]
		if !ok {
			return 0, "metric_sql_invalid"
		}
		return value, ""
	case "add", "sub", "mul", "div":
		if len(expr.Args) < 2 {
			return 0, "metric_sql_invalid"
		}
		acc, code := ontologyEvalExpr(expr.Args[0], values)
		if code != "" {
			return 0, code
		}
		for _, arg := range expr.Args[1:] {
			next, code := ontologyEvalExpr(arg, values)
			if code != "" {
				return 0, code
			}
			switch expr.Op {
			case "add":
				acc += next
			case "sub":
				acc -= next
			case "mul":
				acc *= next
			case "div":
				if next == 0 {
					return 0, "metric_sql_invalid"
				}
				acc /= next
			}
		}
		return acc, ""
	default:
		return 0, "metric_sql_invalid"
	}
}
