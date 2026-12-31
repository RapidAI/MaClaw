package agentservice

import (
	"encoding/json"
	"strings"
)

// Host verification facts are runtime-produced evidence, not the model's
// narrative. They travel through run/message metadata as JSON because the
// run metadata contract is intentionally transport-neutral string pairs.
const (
	VerificationFactsKey                = "verification_facts"
	VerificationEvidenceClassKey        = "verification_evidence_class"
	TaskOutcomeEvidenceKey              = "task_outcome_evidence"
	RequiredEffectsKey                  = "required_effects"
	CommitmentVerificationEvidenceKey   = "commitment_verification_evidence"
	CommitmentUnverifiedReasonKey       = "commitment_unverified_reason"
	CommitmentVerificationDowngradedKey = "commitment_verification_downgraded_from"

	VerificationEvidenceHostObserved     = "host_observed"
	VerificationEvidenceHostInferred     = "host_inferred"
	VerificationEvidenceResponseDelivery = "response_delivery"
	VerificationEvidenceUnscoped         = "unscoped_host_evidence"
	VerificationEvidenceNone             = "none"
)

// VerificationFact is one bounded host fact. Summary must already be safe to
// show to the owner; args, tokens, cookies and page contents must never be put
// here. Kind is machine-readable so later verifiers can distinguish a direct
// measurement from an inference based on successful steps.
type VerificationFact struct {
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	Summary string `json:"summary"`
}

// CommitmentVerificationInput is the evidence assessment committed with the
// terminal run projection. Evidence may be non-empty even when it is weaker
// than a direct measurement; EvidenceClass preserves that distinction instead
// of flattening every receipt into the same level of proof.
type CommitmentVerificationInput struct {
	Evidence         string
	EvidenceClass    string
	Facts            []string
	UnverifiedReason string
	AcceptanceScope  string
	Criteria         []CriterionCoverage
}

// CriterionCoverage is the per-criterion acceptance decision. Coverage is one
// of direct (a same-kind host-measured fact exists), inferred (only indirect
// step evidence exists), none (no evidence at all) or not_external (the
// criterion is satisfied by delivering the response itself).
type CriterionCoverage struct {
	Criterion string `json:"criterion"`
	// ExpectedKind is the first strict measurement kind, kept for older
	// diagnostic consumers. ExpectedKinds is the complete list of effect kinds
	// the criterion requires; MissingKinds names the ones no direct fact
	// covered. A criterion may carry several strict effects at once, for
	// example “发布并付款” needs both publish_confirmed and payment_confirmed.
	ExpectedKind  string   `json:"expected_kind,omitempty"`
	ExpectedKinds []string `json:"expected_kinds,omitempty"`
	MissingKinds  []string `json:"missing_kinds,omitempty"`
	Coverage      string   `json:"coverage"`
}

func MarshalVerificationFacts(facts []VerificationFact) string {
	clean := make([]VerificationFact, 0, len(facts))
	for _, fact := range facts {
		fact.Kind = strings.TrimSpace(fact.Kind)
		fact.Source = strings.TrimSpace(fact.Source)
		fact.Summary = strings.TrimSpace(fact.Summary)
		if fact.Kind == "" || fact.Summary == "" {
			continue
		}
		if fact.Source == "" {
			fact.Source = "host"
		}
		clean = append(clean, fact)
		if len(clean) >= 12 {
			break
		}
	}
	if len(clean) == 0 {
		return ""
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(raw)
}

func parseVerificationFacts(raw string) []VerificationFact {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var facts []VerificationFact
	if err := json.Unmarshal([]byte(raw), &facts); err == nil {
		out := make([]VerificationFact, 0, len(facts))
		for _, fact := range facts {
			fact.Kind = strings.TrimSpace(fact.Kind)
			fact.Source = strings.TrimSpace(fact.Source)
			fact.Summary = strings.TrimSpace(fact.Summary)
			if fact.Kind != "" && fact.Summary != "" {
				out = append(out, fact)
			}
		}
		return out
	}
	var lines []string
	if err := json.Unmarshal([]byte(raw), &lines); err == nil {
		out := make([]VerificationFact, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" {
				out = append(out, VerificationFact{Kind: "host_fact", Source: "host", Summary: line})
			}
		}
		return out
	}
	return nil
}

// negativeVerificationFactKind marks a host measurement that contradicts
// completion: a probe ran and the effect was NOT there. Negative evidence is
// stronger than missing evidence — it is positive knowledge the claimed
// effect did not happen, so it must actively block completion rather than
// merely withhold verification.
func negativeVerificationFactKind(kind string) bool {
	return strings.HasSuffix(strings.TrimSpace(kind), "_failed")
}

// negativeFactPositiveKinds maps publish_failed to publish_confirmed and
// install_failed to install_verified, so a contradiction can be matched
// against the effect it refutes regardless of the positive kind's suffix.
func negativeFactPositiveKinds(kind string) []string {
	base := strings.TrimSuffix(strings.TrimSpace(kind), "_failed")
	return []string{base + "_confirmed", base + "_verified"}
}

func directVerificationFactKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "publish_confirmed", "payment_confirmed", "measurement", "longjob_metric", "artifact_verified", "command_verified", "host_observed",
		"download_verified", "install_verified", "deploy_verified", "delete_verified", "submit_verified", "upload_verified", "message_sent_confirmed":
		return true
	default:
		return false
	}
}

func clipVerificationEvidence(v string, maxRunes int) string {
	v = strings.TrimSpace(v)
	if maxRunes <= 0 {
		maxRunes = 500
	}
	if r := []rune(v); len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return v
}

func verificationFactLines(facts []VerificationFact) []string {
	out := make([]string, 0, len(facts))
	for _, fact := range facts {
		line := strings.TrimSpace(fact.Kind + ": " + fact.Summary)
		if line == ": " || line == "" {
			continue
		}
		out = append(out, clipVerificationEvidence(line, 180))
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func summarizeVerificationFacts(facts []VerificationFact) string {
	return clipVerificationEvidence(strings.Join(verificationFactLines(facts), "；"), 500)
}

func verificationFactsAllInferred(facts []VerificationFact) bool {
	if len(facts) == 0 {
		return false
	}
	for _, fact := range facts {
		if directVerificationFactKind(fact.Kind) {
			return false
		}
	}
	return true
}

func strongHostOutcomeEvidence(evidence string) bool {
	evidence = strings.TrimSpace(evidence)
	if evidence == "" {
		return false
	}
	lower := strings.ToLower(evidence)
	return strings.HasPrefix(lower, "verified post:") ||
		strings.Contains(lower, "verified by measurement") ||
		strings.Contains(evidence, "已测得 ") ||
		strings.Contains(lower, "confirmed by host") ||
		strings.Contains(lower, "host verified")
}

var commitmentExternalActionTokens = []string{
	"发布", "发表", "发到", "发给", "发送给", "发送到", "发邮件", "发信", "发短信", "寄出", "寄给",
	"下载", "安装", "部署", "支付", "付款", "下单", "购买", "删除", "提交", "上传",
	"publish", "post", "email", "download", "install", "deploy", "pay", "payment", "order", "purchase", "delete", "submit", "upload",
}

// commitmentMetadataTopicSuffixes are status/statistics/process noun heads
// that never act as the direct object of an external mutation (“发布状态”,
// “删除进度”, “下载次数”, “payment status”).
var commitmentMetadataTopicSuffixes = []string{
	"情况", "状态", "时间", "日期", "次数", "统计", "详情", "明细", "进度", "方式", "流程", "步骤", "规范", "架构", "量",
	"status", "stats", "count", "date", "time",
}

// commitmentHistoryTopicSuffixes are history/record noun heads (“发布记录”,
// “提交历史”, “购买记录”, “release history”). Deletions (“删除记录”, “删除历史”)
// are excluded because a record or history can itself be deleted.
var commitmentHistoryTopicSuffixes = []string{
	"记录", "历史",
	"history", "record", "records",
}

// commitmentLogTopicSuffixes are log noun heads (“发布日志”, “提交日志”,
// “部署日志”). Delete/download/upload are excluded because logs are commonly
// deleted, downloaded, or uploaded directly (“删除日志”, “下载日志”, “上传日志”).
var commitmentLogTopicSuffixes = []string{
	"日志",
	"log", "logs",
}

// commitmentLocationTopicSuffixes are link/path/directory noun heads (“下载链接”,
// “安装目录”, “下载地址”, “download link”). Deletions (“删除目录”) are excluded.
var commitmentLocationTopicSuffixes = []string{
	"链接", "地址", "路径", "目录",
	"link", "url",
}

// commitmentDocumentTopicSuffixes marks the token occurrence as the topic of a
// document being authored rather than the act itself (“写一篇安装指南”,
// “部署文档”). Verbs that directly publish, submit, download, upload, or
// delete a document (“发布文章”, “发布指南”, “提交报告”, “下载文档”) are NOT
// suppressed by this list.
var commitmentDocumentTopicSuffixes = []string{
	"指南", "教程", "文档", "文章", "报告", "分析", "攻略", "说明", "简介", "论文", "模板", "稿",
	"draft", "guide", "tutorial",
}

// commitmentPastRecordPrefixes marks a token occurrence as a noun phrase
// referring to existing/past items (“最近提交”, “历史发布”, “recent commits”)
// rather than an imperative command to perform an external action.
var commitmentPastRecordPrefixes = []string{
	"最近", "近期", "最新", "历史", "以往", "过往", "之前", "以前", "上次", "历次", "已有", "现有",
	"recent", "latest", "past", "previous", "last",
}

// commitmentReadOnlyVerbs introduce an inspection sub-clause whose objects are
// read rather than mutated (“查看该仓库的提交与发布记录”, “检查下载和安装情况”).
// When an imperative chaining marker (“并”, “然后”, “后”, “and”, “then”, …)
// appears between the read-only verb and the action token, the token still
// counts as a real external action (“查看价格后下单购买”, “check and publish”).
var commitmentReadOnlyVerbs = []string{
	"查看", "查询", "检查", "看看", "看下", "看一下", "查下", "查一下",
	"了解", "统计", "汇总", "盘点", "梳理", "浏览", "阅读", "检索", "搜索", "列出",
	"look up", "lookup", "check", "view", "inspect", "read", "browse", "list", "search", "summarize", "review",
}

var commitmentActionChainTriggers = []string{
	"然后", "接着", "之后", "顺便", "帮我", "随后", "进而", "同时", "并且", "并", "再", "请", "后",
	"and then", "then", "also", "and",
}

// commitmentReadOnlyCompoundReplacer neutralizes common noun compounds
// containing “后”, “并”, or “请” so read-only phrases like “查看后台的发布记录”
// or “查看合并提交” stay read-only.
var commitmentReadOnlyCompoundReplacer = strings.NewReplacer(
	"最后", "  ",
	"后台", "  ",
	"售后", "  ",
	"后续", "  ",
	"背后", "  ",
	"合并", "  ",
	"申请", "  ",
)

func asciiTokenText(token string) bool {
	for i := 0; i < len(token); i++ {
		if token[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

// tokenOccurrenceIsolated keeps ASCII tokens from matching inside unrelated
// words: “pay” inside “payload” or “order” inside “reorder” is not a payment
// or an order. CJK tokens need no boundaries because each character carries
// its own meaning.
func tokenOccurrenceIsolated(lower, token string, pos int) bool {
	if !asciiTokenText(token) {
		return true
	}
	if pos > 0 && asciiWordByte(lower[pos-1]) {
		return false
	}
	end := pos + len(token)
	if end < len(lower) && asciiWordByte(lower[end]) {
		return false
	}
	return true
}

func matchesTopicSuffixList(rest, trimmedASCII, token string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if asciiTokenText(suffix) {
			candidate := rest
			if asciiTokenText(token) {
				candidate = trimmedASCII
			}
			if strings.HasPrefix(candidate, suffix) {
				if len(candidate) == len(suffix) || !asciiWordByte(candidate[len(suffix)]) {
					return true
				}
			}
			continue
		}
		if strings.HasPrefix(rest, suffix) {
			return true
		}
	}
	return false
}

func tokenOccurrenceIsDocumentTopic(lower, token string, pos int) bool {
	rest := lower[pos+len(token):]
	if rest == "" {
		return false
	}
	trimmedASCII := strings.TrimLeft(rest, " -_")
	if matchesTopicSuffixList(rest, trimmedASCII, token, commitmentMetadataTopicSuffixes) {
		return true
	}
	switch token {
	case "删除", "delete":
		// Records, histories, logs, directories, and documents can all be
		// directly deleted, so only non-deletable metadata suffixes suppress.
		return false
	case "上传", "upload":
		return matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLocationTopicSuffixes)
	case "下载", "download":
		return matchesTopicSuffixList(rest, trimmedASCII, token, commitmentHistoryTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLocationTopicSuffixes)
	case "发布", "发表", "publish", "post", "提交", "submit":
		return matchesTopicSuffixList(rest, trimmedASCII, token, commitmentHistoryTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLogTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLocationTopicSuffixes)
	default:
		return matchesTopicSuffixList(rest, trimmedASCII, token, commitmentHistoryTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLogTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentLocationTopicSuffixes) ||
			matchesTopicSuffixList(rest, trimmedASCII, token, commitmentDocumentTopicSuffixes)
	}
}

func tokenOccurrenceHasPastRecordPrefix(lower, token string, pos int) bool {
	prefix := strings.TrimRight(lower[:pos], " \t")
	if prefix == "" {
		return false
	}
	// Strip an optional possessive particle “的” (“最近的提交”, “历史的发布”).
	prefixNoDe := strings.TrimSuffix(prefix, "的")
	for _, marker := range commitmentPastRecordPrefixes {
		if asciiTokenText(marker) {
			if !asciiTokenText(token) {
				continue
			}
			if strings.HasSuffix(prefix, marker) {
				start := len(prefix) - len(marker)
				if start == 0 || !asciiWordByte(prefix[start-1]) {
					return true
				}
			}
			continue
		}
		if strings.HasSuffix(prefix, marker) || strings.HasSuffix(prefixNoDe, marker) {
			return true
		}
	}
	return false
}

func subClauseStartBefore(lower string, pos int) int {
	subStart := 0
	for _, sep := range []string{"，", ",", "；", ";", "。", "\n", "！", "!", "？", "?"} {
		if idx := strings.LastIndex(lower[:pos], sep); idx >= 0 {
			if next := idx + len(sep); next > subStart {
				subStart = next
			}
		}
	}
	return subStart
}

func betweenContainsActionChain(between string) bool {
	if strings.TrimSpace(between) == "" {
		return false
	}
	sanitized := commitmentReadOnlyCompoundReplacer.Replace(between)
	for _, trigger := range commitmentActionChainTriggers {
		if asciiTokenText(trigger) {
			start := 0
			for {
				idx := strings.Index(sanitized[start:], trigger)
				if idx < 0 {
					break
				}
				p := start + idx
				if tokenOccurrenceIsolated(sanitized, trigger, p) {
					return true
				}
				start = p + len(trigger)
			}
			continue
		}
		if strings.Contains(sanitized, trigger) {
			return true
		}
	}
	return false
}

func tokenOccurrenceInReadOnlyInspection(lower string, pos int) bool {
	subStart := subClauseStartBefore(lower, pos)
	before := lower[subStart:pos]
	if strings.TrimSpace(before) == "" {
		return false
	}
	verbEnd := -1
	for _, verb := range commitmentReadOnlyVerbs {
		if asciiTokenText(verb) {
			start := 0
			for {
				idx := strings.Index(before[start:], verb)
				if idx < 0 {
					break
				}
				p := start + idx
				if tokenOccurrenceIsolated(before, verb, p) {
					if end := p + len(verb); end > verbEnd {
						verbEnd = end
					}
				}
				start = p + len(verb)
			}
			continue
		}
		if idx := strings.LastIndex(before, verb); idx >= 0 {
			if end := idx + len(verb); end > verbEnd {
				verbEnd = end
			}
		}
	}
	if verbEnd < 0 {
		return false
	}
	return !betweenContainsActionChain(before[verbEnd:])
}

func tokenOccurrenceIsExternalAction(lower, token string, pos int) bool {
	// “发给我/发送给我” is ordinary response delivery, not an external
	// send. The same words with another recipient remain external.
	if (token == "发给" || token == "发送给") && strings.HasPrefix(lower[pos+len(token):], "我") {
		return false
	}
	if !tokenOccurrenceIsolated(lower, token, pos) {
		return false
	}
	if tokenOccurrenceIsDocumentTopic(lower, token, pos) ||
		tokenOccurrenceHasPastRecordPrefix(lower, token, pos) ||
		tokenOccurrenceInReadOnlyInspection(lower, pos) ||
		tokenOccurrenceNegated(lower, token, pos) {
		return false
	}
	return true
}

var commitmentNegationTokens = []string{"不要", "别", "不得", "禁止", "无需", "不准", "不能", "do not", "don't", "never"}

func tokenOccurrenceNegated(lower, token string, pos int) bool {
	for _, neg := range commitmentNegationTokens {
		searchStart := pos - 48
		if searchStart < 0 {
			searchStart = 0
		}
		prefix := lower[searchStart:pos]
		if strings.Contains(prefix, neg) {
			return true
		}
	}
	return false
}

func commitmentClauseRequiresExternalAction(clause string) bool {
	lower := strings.ToLower(strings.TrimSpace(clause))
	if lower == "" {
		return false
	}
	for _, token := range commitmentExternalActionTokens {
		token = strings.ToLower(token)
		start := 0
		for {
			idx := strings.Index(lower[start:], token)
			if idx < 0 {
				break
			}
			pos := start + idx
			if tokenOccurrenceIsExternalAction(lower, token, pos) {
				return true
			}
			start = pos + len(token)
		}
	}
	return false
}

// parseRequiredEffects decodes a language-independent declaration of external
// effects required by a run (e.g. `["publish_confirmed"]`, `"publish_confirmed"`,
// or `"none"` / `"[]"` for a read-only run). When declared is true, callers
// must NOT fall back to keyword scanning of natural-language request text.
func parseRequiredEffects(raw string) ([]criterionEffect, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	strictByKind := map[string]bool{}
	for _, group := range criterionEffectGroups {
		strictByKind[group.kind] = group.strict
	}
	lower := strings.ToLower(raw)
	if lower == "none" || lower == "[]" {
		return nil, true
	}
	var names []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &names); err != nil {
			return nil, false
		}
		if len(names) == 0 {
			return nil, true
		}
	} else {
		names = strings.Split(raw, ",")
	}
	seen := map[string]bool{}
	var out []criterionEffect
	hasNone := false
	for _, name := range names {
		kind := strings.ToLower(strings.TrimSpace(name))
		if kind == "" {
			continue
		}
		if kind == "none" {
			hasNone = true
			continue
		}
		strict, ok := strictByKind[kind]
		if !ok || seen[kind] {
			continue
		}
		seen[kind] = true
		out = append(out, criterionEffect{Kind: kind, Strict: strict})
	}
	if len(out) > 0 {
		return out, true
	}
	if hasNone {
		return nil, true
	}
	return nil, false
}

// runRequiredEffects reads the structured required_effects metadata declared
// on the run (when present), falling back to the in-process model-declared
// deliverable contract effects for the active run without mutating run.Metadata.
func runRequiredEffects(run *Run) ([]criterionEffect, bool) {
	if run == nil {
		return nil, false
	}
	raw := ""
	if run.Metadata != nil {
		raw = strings.TrimSpace(run.Metadata[RequiredEffectsKey])
	}
	if raw == "" && strings.TrimSpace(run.ID) != "" {
		raw = lookupDesktopRunRequiredEffects(run.ID)
	}
	return parseRequiredEffects(raw)
}

// commitmentRequiresExternalEvidenceForRun prefers structured required_effects
// metadata on the run over the legacy keyword heuristic.
func commitmentRequiresExternalEvidenceForRun(c Commitment, run *Run) bool {
	if effects, declared := runRequiredEffects(run); declared {
		return len(effects) > 0
	}
	return commitmentRequiresExternalEvidence(c)
}

// assessDeclaredEffectsCoverage evaluates coverage strictly from declared
// effect kinds and observed facts, with no natural-language keyword matching.
func assessDeclaredEffectsCoverage(effects []criterionEffect, facts []VerificationFact) []CriterionCoverage {
	if len(effects) == 0 {
		return nil
	}
	directKinds := map[string]bool{}
	hasInferred := false
	hasDirect := false
	for _, fact := range facts {
		if directVerificationFactKind(fact.Kind) {
			hasDirect = true
			directKinds[fact.Kind] = true
		} else {
			hasInferred = true
		}
	}
	hasGenericMeasurement := false
	for kind := range directKinds {
		if genericMeasurementFactKinds[kind] {
			hasGenericMeasurement = true
			break
		}
	}
	out := make([]CriterionCoverage, 0, len(effects))
	for _, effect := range effects {
		cov := CriterionCoverage{
			Criterion:     effect.Kind,
			ExpectedKinds: []string{effect.Kind},
		}
		if effect.Strict {
			cov.ExpectedKind = effect.Kind
		}
		contradicted := false
		for _, fact := range facts {
			if !negativeVerificationFactKind(fact.Kind) {
				continue
			}
			for _, positive := range negativeFactPositiveKinds(fact.Kind) {
				if effect.Kind == positive {
					contradicted = true
					break
				}
			}
			if contradicted {
				break
			}
		}
		switch {
		case contradicted:
			cov.Coverage = "contradicted"
			cov.MissingKinds = []string{effect.Kind}
		case directKinds[effect.Kind]:
			cov.Coverage = "direct"
		case !effect.Strict && hasGenericMeasurement:
			cov.Coverage = "direct"
		case hasInferred || hasDirect:
			cov.Coverage = "inferred"
			cov.MissingKinds = []string{effect.Kind}
		default:
			cov.Coverage = "none"
			cov.MissingKinds = []string{effect.Kind}
		}
		out = append(out, cov)
	}
	return out
}

// commitmentRequiresExternalEvidence is deliberately narrow. A pure answer is
// verified by durable response delivery, while a request that names an
// external effect needs runtime evidence. Negated constraints such as
// “不要发布” are requirements too, but they do not by themselves prove that an
// external publish had to happen.
func commitmentRequiresExternalEvidence(c Commitment) bool {
	text := strings.TrimSpace(c.OriginalRequest + "\n" + c.CurrentSpec)
	for _, clause := range splitCommitmentRequirementClauses(text) {
		if commitmentClauseRequiresExternalAction(clause) {
			return true
		}
	}
	return false
}

func metadataVerificationFacts(run *Run) []VerificationFact {
	if run == nil || run.Metadata == nil {
		return nil
	}
	facts := parseVerificationFacts(run.Metadata[VerificationFactsKey])
	out := facts[:0]
	for _, fact := range facts {
		if fact.Source == "verification_probe" && negativeVerificationFactKind(fact.Kind) && probeObserverMissing(fact.Summary) {
			continue
		}
		out = append(out, fact)
	}
	return out
}

func assessCommitmentVerification(run *Run, c Commitment, externalRequired bool) CommitmentVerificationInput {
	if run == nil {
		return CommitmentVerificationInput{EvidenceClass: VerificationEvidenceNone, UnverifiedReason: "run missing for commitment verification"}
	}
	// A host-measured outcome line outranks inference-only step facts. Some
	// desktop goals are directly measured without producing a publish/payment/
	// metric artifact, so the strong outcome evidence must not be hidden by the
	// fallback desktop_steps_succeeded fact.
	if run.Metadata != nil {
		if evidence := strings.TrimSpace(run.Metadata[TaskOutcomeEvidenceKey]); strongHostOutcomeEvidence(evidence) {
			return CommitmentVerificationInput{
				Evidence:      clipVerificationEvidence(evidence, 500),
				EvidenceClass: VerificationEvidenceHostObserved,
				Facts:         []string{clipVerificationEvidence(evidence, 180)},
			}
		}
	}
	facts := metadataVerificationFacts(run)
	if len(facts) > 0 {
		class := VerificationEvidenceHostObserved
		if verificationFactsAllInferred(facts) {
			class = VerificationEvidenceHostInferred
		}
		return CommitmentVerificationInput{
			Evidence:      summarizeVerificationFacts(facts),
			EvidenceClass: class,
			Facts:         verificationFactLines(facts),
		}
	}
	if !externalRequired && strings.TrimSpace(run.AssistantMessageID) != "" {
		evidence := "assistant response persisted: " + strings.TrimSpace(run.AssistantMessageID)
		return CommitmentVerificationInput{
			Evidence:      evidence,
			EvidenceClass: VerificationEvidenceResponseDelivery,
			Facts:         []string{evidence},
		}
	}
	reason := "completion claim has no host verification facts; model or executor narrative is not acceptance evidence"
	if externalRequired {
		reason = "external-effect completion claim has no host verification facts; model or executor narrative is not acceptance evidence"
	}
	return CommitmentVerificationInput{EvidenceClass: VerificationEvidenceNone, UnverifiedReason: reason}
}

func verificationEvidenceAccepted(class string) bool {
	switch strings.TrimSpace(class) {
	case VerificationEvidenceHostObserved, VerificationEvidenceHostInferred, VerificationEvidenceResponseDelivery:
		return true
	default:
		return false
	}
}

func cleanVerificationFactLines(facts []string) []string {
	out := make([]string, 0, len(facts))
	for _, fact := range facts {
		fact = clipVerificationEvidence(fact, 180)
		if fact != "" {
			out = append(out, fact)
		}
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// strictTokenPresent reports whether the token occurs as a real action
// requirement: isolated, not negated, and not the topic of a document being
// authored.
func strictTokenPresent(lower, token string) bool {
	start := 0
	for {
		idx := strings.Index(lower[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		if tokenOccurrenceIsExternalAction(lower, token, pos) {
			return true
		}
		start = pos + len(token)
	}
}

// criterionEffect is one external effect a criterion requires. Kind is the
// direct measurement fact that alone satisfies a strict effect; non-strict
// effects accept inference-grade coverage but are still kind-reconciled when
// a direct fact exists, so an unrelated measurement no longer launderers an
// effect it never observed.
type criterionEffect struct {
	Kind   string
	Strict bool
}

// criterionEffectGroups maps action tokens to the effect they perform. Every
// token here is also in commitmentExternalActionTokens; the send tokens keep
// the “发给我” response-delivery exclusion through effectTokenPresent.
var criterionEffectGroups = []struct {
	kind   string
	strict bool
	tokens []string
}{
	{"publish_confirmed", true, []string{"发布", "发表", "publish", "post"}},
	{"payment_confirmed", true, []string{"支付", "付款", "下单", "购买", "pay", "payment", "order", "purchase"}},
	{"download_verified", false, []string{"下载", "download"}},
	{"install_verified", false, []string{"安装", "install"}},
	{"deploy_verified", false, []string{"部署", "deploy"}},
	{"delete_verified", false, []string{"删除", "delete"}},
	{"submit_verified", false, []string{"提交", "submit"}},
	{"upload_verified", false, []string{"上传", "upload"}},
	{"message_sent_confirmed", false, []string{"发到", "发给", "发送给", "发送到", "发邮件", "发信", "发短信", "寄出", "寄给", "email"}},
}

// effectTokenPresent is strictTokenPresent plus the response-delivery
// exclusion: “发给我/发送给我” is the assistant answering, not an external
// send, exactly as commitmentClauseRequiresExternalAction treats it.
func effectTokenPresent(lower, token string) bool {
	start := 0
	for {
		idx := strings.Index(lower[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		if tokenOccurrenceIsExternalAction(lower, token, pos) {
			return true
		}
		start = pos + len(token)
	}
}

// criterionExternalEffects lists every external effect a criterion requires,
// in deterministic order. A single criterion may require several effects —
// including several strict ones — and coverage must satisfy all of them.
func criterionExternalEffects(criterion string) []criterionEffect {
	lower := strings.ToLower(criterion)
	var out []criterionEffect
	for _, group := range criterionEffectGroups {
		for _, token := range group.tokens {
			if effectTokenPresent(lower, token) {
				out = append(out, criterionEffect{Kind: group.kind, Strict: group.strict})
				break
			}
		}
	}
	return out
}

// genericMeasurementFactKinds are direct measurements of the run outcome that
// are not attributed to one effect kind. They honestly cover non-strict
// effects because the host did measure the outcome; they never satisfy a
// strict publish/payment effect, which requires its own kind.
var genericMeasurementFactKinds = map[string]bool{
	"measurement": true, "host_observed": true, "longjob_metric": true,
	// artifact_verified and command_verified are deliberately absent: an
	// artifact proves only the file it wrote, and a command's exit code proves
	// only that the command ran. Both are scoped evidence, never generic
	// outcome coverage — see the writing-criterion path match below.
}

func criterionIsUserRequirement(criterion string) bool {
	return strings.HasPrefix(criterion, "用户要求：") || strings.HasPrefix(criterion, "用户补充要求：")
}

// assessAcceptanceCriteriaCoverage decides, for every user acceptance
// criterion, which grade of evidence covers it. The function never invents
// coverage: a criterion whose effect cannot be kind-matched is at best
// inferred, and a strict publish/payment criterion is only ever satisfied by
// the same-kind direct measurement.
func assessAcceptanceCriteriaCoverage(criteriaJSON string, facts []VerificationFact) []CriterionCoverage {
	criteria := []string{}
	if err := json.Unmarshal([]byte(jsonOr(criteriaJSON, "[]")), &criteria); err != nil || len(criteria) == 0 {
		return nil
	}
	hasDirect := false
	hasInferred := false
	directKinds := map[string]bool{}
	for _, fact := range facts {
		if directVerificationFactKind(fact.Kind) {
			hasDirect = true
			directKinds[fact.Kind] = true
		} else {
			hasInferred = true
		}
	}
	out := make([]CriterionCoverage, 0, len(criteria))
	for _, criterion := range criteria {
		criterion = strings.TrimSpace(criterion)
		if criterion == "" || !criterionIsUserRequirement(criterion) {
			continue
		}
		cov := CriterionCoverage{Criterion: clipVerificationEvidence(criterion, 180)}
		body := strings.TrimPrefix(strings.TrimPrefix(criterion, "用户补充要求："), "用户要求：")
		effects := criterionExternalEffects(body)
		for _, effect := range effects {
			cov.ExpectedKinds = append(cov.ExpectedKinds, effect.Kind)
			if effect.Strict && cov.ExpectedKind == "" {
				cov.ExpectedKind = effect.Kind
			}
		}
		if len(effects) == 0 && !commitmentClauseRequiresExternalAction(body) {
			// A writing/deliverable criterion that names the artifact path is
			// directly covered when the host measured exactly that file being
			// written. The match is deliberately path-based: writing any file
			// must not cover a criterion about a different deliverable.
			cov.Coverage = "not_external"
			for _, fact := range facts {
				if fact.Kind != "artifact_verified" {
					continue
				}
				if artifactFactMatchesCriterion(fact.Summary, body) {
					cov.Coverage = "direct"
					cov.ExpectedKinds = []string{"artifact_verified"}
					break
				}
			}
			out = append(out, cov)
			continue
		}
		// Kind-level reconciliation: a strict effect is only covered by its
		// same-kind direct measurement; a non-strict effect is directly covered
		// by its own kind or by a generic host measurement of the outcome, but
		// never by a specific measurement of a different effect.
		hasGenericMeasurement := false
		for kind := range directKinds {
			if genericMeasurementFactKinds[kind] {
				hasGenericMeasurement = true
				break
			}
		}
		uncovered := false
		for _, effect := range effects {
			if directKinds[effect.Kind] {
				continue
			}
			if !effect.Strict && hasGenericMeasurement {
				continue
			}
			uncovered = true
			cov.MissingKinds = append(cov.MissingKinds, effect.Kind)
		}
		// A probe that measured the absence of the effect contradicts
		// completion outright: even a non-strict criterion must not pass when
		// the host knows the effect did not happen.
		contradicted := false
		for _, fact := range facts {
			if !negativeVerificationFactKind(fact.Kind) {
				continue
			}
			positives := negativeFactPositiveKinds(fact.Kind)
			for _, effect := range effects {
				for _, positive := range positives {
					if effect.Kind == positive {
						contradicted = true
						break
					}
				}
				if contradicted {
					break
				}
			}
			if contradicted {
				break
			}
		}
		switch {
		case contradicted:
			cov.Coverage = "contradicted"
		case !uncovered && len(effects) > 0:
			cov.Coverage = "direct"
		case !uncovered && hasDirect:
			cov.Coverage = "direct"
		case hasInferred || hasDirect:
			cov.Coverage = "inferred"
		default:
			cov.Coverage = "none"
		}
		out = append(out, cov)
	}
	return out
}

// artifactFactMatchesCriterion reports whether the write_file measurement
// line names the same artifact the criterion asks for. The match key is the
// file basename with or without directory noise: “把报告写入 summary.md” is
// covered by the host line 已写入 /tmp/work/summary.md（120 字节）, while an
// unrelated file write does not cover it.
func artifactFactMatchesCriterion(factSummary, criterion string) bool {
	path := strings.TrimSpace(strings.TrimPrefix(factSummary, "已写入 "))
	if idx := strings.Index(path, "（"); idx >= 0 {
		path = strings.TrimSpace(path[:idx])
	}
	if path == "" {
		return false
	}
	base := path
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	if len(base) < 3 {
		return false
	}
	return strings.Contains(criterion, base) || strings.Contains(criterion, path)
}

func acceptanceScopeFromCoverage(coverage []CriterionCoverage, class string) string {
	if class == VerificationEvidenceResponseDelivery {
		return "response_delivery_only"
	}
	if class == VerificationEvidenceNone {
		return "unverified"
	}
	if len(coverage) == 0 {
		return "not_criterion_specific"
	}
	scope := "criterion_direct"
	for _, cov := range coverage {
		switch cov.Coverage {
		case "none", "contradicted":
			return "criterion_uncovered"
		case "inferred":
			scope = "criterion_inferred"
		}
	}
	return scope
}

// contradictedCriterionGap names the first criterion contradicted by a
// negative probe measurement. It blocks completion for any effect class:
// positive knowledge of absence must not be overruled even by inference or
// generic measurements.
func contradictedCriterionGap(coverage []CriterionCoverage) *CriterionCoverage {
	for i := range coverage {
		if coverage[i].Coverage == "contradicted" {
			return &coverage[i]
		}
	}
	return nil
}

// strictCriterionGap names the first strict criterion that lacks its direct
// measurement. Inference-grade evidence is deliberately not accepted for
// publish/payment: those effects are exactly the irreversible ones the user
// cannot afford to take on the model's word.
func strictCriterionGap(coverage []CriterionCoverage) *CriterionCoverage {
	strictKinds := map[string]bool{}
	for _, group := range criterionEffectGroups {
		if group.strict {
			strictKinds[group.kind] = true
		}
	}
	for i := range coverage {
		for _, missing := range coverage[i].MissingKinds {
			if strictKinds[missing] {
				return &coverage[i]
			}
		}
	}
	return nil
}

func commitmentVerificationJSON(source string, input CommitmentVerificationInput, checkedAt int64) string {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "run_receipt"
	}
	class := strings.TrimSpace(input.EvidenceClass)
	if class == "" {
		class = VerificationEvidenceNone
		if strings.TrimSpace(input.Evidence) != "" {
			class = VerificationEvidenceUnscoped
		}
	}
	acceptanceScope := strings.TrimSpace(input.AcceptanceScope)
	if acceptanceScope == "" {
		acceptanceScope = "not_criterion_specific"
		if class == VerificationEvidenceResponseDelivery {
			acceptanceScope = "response_delivery_only"
		} else if class == VerificationEvidenceNone {
			acceptanceScope = "unverified"
		}
	}
	payload := map[string]any{
		"source":            source,
		"evidence":          strings.TrimSpace(input.Evidence),
		"evidence_class":    class,
		"acceptance_scope":  acceptanceScope,
		"facts":             cleanVerificationFactLines(input.Facts),
		"unverified_reason": strings.TrimSpace(input.UnverifiedReason),
		"checked_at":        checkedAt,
	}
	if len(input.Criteria) > 0 {
		payload["criteria"] = input.Criteria
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"source":"run_receipt","evidence":"","evidence_class":"none","facts":[],"unverified_reason":"verification encoding failed","checked_at":0}`
	}
	return string(raw)
}
