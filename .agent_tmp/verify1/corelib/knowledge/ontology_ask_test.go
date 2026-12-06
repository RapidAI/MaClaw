package knowledge

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func importAmountOntology(t *testing.T, body string) *SQLiteStore {
	t.Helper()
	restoreOntologyCompileHooks(t)
	store := ontologyTestStore(t)
	path := filepath.Join(t.TempDir(), "sales.csv")
	writeTestFile(t, path, body)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			if raw == "金额" {
				return "销售额", "金额合计", []string{"营收"}
			}
			return raw, "", nil
		}), nil
	}
	importCSVFile(t, store, path)
	return store
}

func ontologyAmountIDs(t *testing.T, store *SQLiteStore) (metricID, termID, datasetID, columnID string) {
	t.Helper()
	if err := store.db.QueryRow(`SELECT m.id, COALESCE(m.term_id, ''), m.dataset_id,
			(SELECT c.id FROM kb_columns c WHERE c.table_id = m.dataset_id AND c.raw_header = '金额')
		FROM kb_ontology_metrics m WHERE m.name = '销售额'`).Scan(&metricID, &termID, &datasetID, &columnID); err != nil {
		t.Fatal(err)
	}
	if metricID == "" || termID == "" || datasetID == "" || columnID == "" {
		t.Fatalf("ids metric=%s term=%s dataset=%s column=%s", metricID, termID, datasetID, columnID)
	}
	return
}

func confirmAmountMetric(t *testing.T, store *SQLiteStore) (metricID, termID, datasetID, columnID string) {
	t.Helper()
	metricID, termID, datasetID, columnID = ontologyAmountIDs(t, store)
	if err := store.ConfirmOntologyMetric(context.Background(), OntologyReadOptions{}, metricID); err != nil {
		t.Fatal(err)
	}
	var status, state string
	if err := store.db.QueryRow(`SELECT status FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT ontology_state FROM kb_tables WHERE id = ?`, datasetID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if status != SourceLinkStatusConfirmed || state != "confirmed" {
		t.Fatalf("status=%s state=%s", status, state)
	}
	return
}

func askOntology(t *testing.T, store *SQLiteStore, question string, opts SearchOptions) OntologyAnswer {
	t.Helper()
	opts.Query = question
	answer, err := store.OntologyAsk(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func TestOntologyAskSuggestedExplanationDoesNotBlock(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	answer := askOntology(t, store, "请解释销售额", SearchOptions{})
	if answer.Code != "not_measure" || answer.DoNotFallBack || answer.Value != nil || answer.SQL != "" || len(answer.Nearest) == 0 {
		t.Fatalf("%#v", answer)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "请解释销售额"})
	if err != nil || checked.Code != "not_measure" || checked.DoNotFallBack {
		t.Fatalf("%#v %v", checked, err)
	}
}

func TestOntologyAskConfirmedTotalSkipsEmbed(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, _, datasetID, _ := confirmAmountMetric(t, store)
	emb := &countingEmbedder{}
	store.embedderMu.Lock()
	store.embedder = emb
	store.embedderMu.Unlock()
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "ok" || !answer.OK || !answer.Covered || answer.DoNotFallBack || answer.Value == nil || *answer.Value != 20 {
		t.Fatalf("%#v", answer)
	}
	if answer.SQL == "" || !strings.Contains(answer.SQL, "SUM(c.number_value)") || strings.Contains(answer.SQL, "GROUP BY") || strings.Contains(answer.SQL, "10") {
		t.Fatalf("sql=%s", answer.SQL)
	}
	if answer.Rows == nil || len(answer.Rows) != 0 {
		t.Fatalf("rows=%#v", answer.Rows)
	}
	if len(answer.Steps.MetricIDs) != 1 || answer.Steps.MetricIDs[0] != metricID {
		t.Fatalf("steps=%#v", answer.Steps)
	}
	if len(answer.Citations) != 1 || answer.Citations[0].DatasetID != datasetID {
		t.Fatalf("citations=%#v", answer.Citations)
	}
	if emb.calls != 0 {
		t.Fatalf("exact hit embedded %d times", emb.calls)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || !checked.Covered || checked.Code != "ok" || emb.calls != 0 {
		t.Fatalf("check=%#v calls=%d err=%v", checked, emb.calls, err)
	}
}

func TestOntologyAskExplanationAndFilter(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	confirmAmountMetric(t, store)
	for _, question := range []string{"销售额是什么", "请解释销售额这个字段"} {
		answer := askOntology(t, store, question, SearchOptions{})
		if answer.Code != "not_measure" || answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil {
			t.Fatalf("%s %#v", question, answer)
		}
	}
	filtered := askOntology(t, store, "法务的销售额", SearchOptions{})
	if filtered.Code != "filter_unsupported" || !filtered.DoNotFallBack || filtered.SQL != "" || filtered.Value != nil || filtered.Kind != "measure" {
		t.Fatalf("%#v", filtered)
	}
}

func TestOntologyAskNormalizedNameStillTotals(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, termID, _, _ := confirmAmountMetric(t, store)
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET name = ? WHERE id = ?`, "sales amount", metricID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_terms SET synonyms_json = ? WHERE id = ?`, `["q1 sales"]`, termID); err != nil {
		t.Fatal(err)
	}
	total := askOntology(t, store, "sales-amount", SearchOptions{})
	if total.Code != "ok" || total.Value == nil || *total.Value != 20 || total.SQL == "" {
		t.Fatalf("total %#v", total)
	}
	both := askOntology(t, store, "sales-amount q1-sales", SearchOptions{})
	if both.Code != "ok" || both.Value == nil || *both.Value != 20 || both.SQL == "" {
		t.Fatalf("both %#v", both)
	}
	spaced := askOntology(t, store, "sales amount", SearchOptions{})
	if spaced.Code != "ok" || spaced.Value == nil || *spaced.Value != 20 {
		t.Fatalf("spaced %#v", spaced)
	}
	filtered := askOntology(t, store, "sales-amount by region", SearchOptions{})
	if filtered.Code != "filter_unsupported" || !filtered.DoNotFallBack || filtered.SQL != "" || filtered.Value != nil {
		t.Fatalf("filtered %#v", filtered)
	}
	explain := askOntology(t, store, "what is sales-amount", SearchOptions{})
	if explain.Code != "not_measure" || explain.DoNotFallBack || explain.SQL != "" || explain.Value != nil {
		t.Fatalf("explain %#v", explain)
	}
}

func TestOntologyAskSameNameMetricsStayAmbiguous(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, _, datasetID, _ := confirmAmountMetric(t, store)
	var grain, expr string
	if err := store.db.QueryRow(`SELECT grain_json, expr_json FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&grain, &expr); err != nil {
		t.Fatal(err)
	}
	otherID := NewID("konm")
	now := formatTime(time.Now().UTC())
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_metrics
		(id, dataset_id, name, normalized_name, grain_json, expr_json, status, edited, broken, broken_reason, created_at, updated_at)
		VALUES (?, ?, '销售额', '销售额', ?, ?, 'suggested', 0, 0, '', ?, ?)`, otherID, datasetID, grain, expr, now, now); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmOntologyMetric(context.Background(), OntologyReadOptions{}, otherID); err != nil {
		t.Fatal(err)
	}
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "metric_ambiguous" || !answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil {
		t.Fatalf("%#v", answer)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || checked.Code != "metric_ambiguous" || !checked.DoNotFallBack || checked.Covered {
		t.Fatalf("check=%#v err=%v", checked, err)
	}
	ids := map[string]bool{}
	for _, match := range checked.Matched {
		ids[match.ID] = true
	}
	if !ids[metricID] || !ids[otherID] || len(checked.Matched) != 2 {
		t.Fatalf("matched=%#v", checked.Matched)
	}
}

func TestOntologyAskLongerNameBeatsOverlappingMetric(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	longID, _, datasetID, _ := confirmAmountMetric(t, store)
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET name = ?, normalized_name = ? WHERE id = ?`, "sales amount", "sales_amount", longID); err != nil {
		t.Fatal(err)
	}
	var grain, expr string
	if err := store.db.QueryRow(`SELECT grain_json, expr_json FROM kb_ontology_metrics WHERE id = ?`, longID).Scan(&grain, &expr); err != nil {
		t.Fatal(err)
	}
	shortID := NewID("konm")
	now := formatTime(time.Now().UTC())
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_metrics
		(id, dataset_id, name, normalized_name, grain_json, expr_json, status, edited, broken, broken_reason, created_at, updated_at)
		VALUES (?, ?, 'sales', 'sales', ?, ?, 'suggested', 0, 0, '', ?, ?)`, shortID, datasetID, grain, expr, now, now); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmOntologyMetric(context.Background(), OntologyReadOptions{}, shortID); err != nil {
		t.Fatal(err)
	}
	total := askOntology(t, store, "sales-amount", SearchOptions{})
	if total.Code != "ok" || total.Value == nil || *total.Value != 20 || total.SQL == "" || len(total.Steps.MetricIDs) != 1 || total.Steps.MetricIDs[0] != longID {
		t.Fatalf("total %#v", total)
	}
	shortOnly := askOntology(t, store, "sales", SearchOptions{})
	if shortOnly.Code != "ok" || shortOnly.Value == nil || *shortOnly.Value != 20 || len(shortOnly.Steps.MetricIDs) != 1 || shortOnly.Steps.MetricIDs[0] != shortID {
		t.Fatalf("short %#v", shortOnly)
	}
	filtered := askOntology(t, store, "sales-amount by region", SearchOptions{})
	if filtered.Code != "filter_unsupported" || !filtered.DoNotFallBack || filtered.SQL != "" || filtered.Value != nil {
		t.Fatalf("filtered %#v", filtered)
	}
}

func TestOntologyAskExtraConfirmedTermStaysResidual(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	_, _, datasetID, columnID := confirmAmountMetric(t, store)
	var sourceID string
	if err := store.db.QueryRow(`SELECT source_id FROM kb_tables WHERE id = ?`, datasetID).Scan(&sourceID); err != nil {
		t.Fatal(err)
	}
	now := formatTime(time.Now().UTC())
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_terms
		(id, owner_key, tenant_id, family_key, name, normalized_name, synonyms_json, description, status, origin, edited, created_at, updated_at)
		VALUES ('kont_tax', '', '', 'fam', '税额', '税额', '[]', '', 'confirmed', 'local', 0, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_term_bindings
		(term_id, dataset_id, column_id, source_id, broken) VALUES ('kont_tax', ?, ?, ?, 0)`,
		datasetID, columnID, sourceID); err != nil {
		t.Fatal(err)
	}
	extra := askOntology(t, store, "销售额和税额", SearchOptions{})
	if extra.Code != "filter_unsupported" || !extra.DoNotFallBack || extra.SQL != "" || extra.Value != nil {
		t.Fatalf("extra %#v", extra)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额和税额"})
	if err != nil || checked.Code != "filter_unsupported" || !checked.DoNotFallBack || checked.Covered {
		t.Fatalf("check=%#v err=%v", checked, err)
	}
	bare := askOntology(t, store, "销售额多少", SearchOptions{})
	if bare.Code != "ok" || bare.Value == nil || *bare.Value != 20 {
		t.Fatalf("bare %#v", bare)
	}
	synonym := askOntology(t, store, "营收销售额多少", SearchOptions{})
	if synonym.Code != "ok" || synonym.Value == nil || *synonym.Value != 20 || synonym.SQL == "" {
		t.Fatalf("synonym %#v", synonym)
	}
	termOnly := askOntology(t, store, "税额多少", SearchOptions{})
	if termOnly.Code != "metric_not_confirmed" || !termOnly.DoNotFallBack || termOnly.SQL != "" || termOnly.Value != nil {
		t.Fatalf("term %#v", termOnly)
	}
}

func TestOntologyAskRefusesGroupDisabledAndIllegal(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, _, datasetID, columnID := confirmAmountMetric(t, store)
	var expr, grain string
	if err := store.db.QueryRow(`SELECT expr_json, grain_json FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&expr, &grain); err != nil {
		t.Fatal(err)
	}
	badID := NewID("konm")
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_metrics
		(id, dataset_id, name, normalized_name, grain_json, expr_json, status, edited, broken, broken_reason, created_at, updated_at)
		VALUES (?, ?, '坏指标', '坏指标', ?, '{"op":"drop"}', 'suggested', 0, 0, '', ?, ?)`,
		badID, datasetID, grain, formatTime(time.Now().UTC()), formatTime(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmOntologyMetric(context.Background(), OntologyReadOptions{}, badID); err == nil {
		t.Fatal("confirmed an illegal metric")
	}
	var badStatus string
	if err := store.db.QueryRow(`SELECT status FROM kb_ontology_metrics WHERE id = ?`, badID).Scan(&badStatus); err != nil || badStatus != SourceLinkStatusSuggested {
		t.Fatalf("bad status=%s err=%v", badStatus, err)
	}

	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET grain_json = ? WHERE id = ?`, `{"group_by":["x"]}`, metricID); err != nil {
		t.Fatal(err)
	}
	grouped := askOntology(t, store, "销售额多少", SearchOptions{})
	if grouped.Code != "group_by_unsupported" || !grouped.DoNotFallBack || grouped.SQL != "" || grouped.Value != nil {
		t.Fatalf("%#v", grouped)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET grain_json = ? WHERE id = ?`, grain, metricID); err != nil {
		t.Fatal(err)
	}

	if _, err := store.db.Exec(`UPDATE kb_columns SET status = 'disabled' WHERE id = ?`, columnID); err != nil {
		t.Fatal(err)
	}
	disabled := askOntology(t, store, "销售额多少", SearchOptions{})
	if disabled.Code != "metric_column_disabled" || !disabled.DoNotFallBack || disabled.SQL != "" || disabled.Value != nil {
		t.Fatalf("%#v", disabled)
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = 'active' WHERE id = ?`, columnID); err != nil {
		t.Fatal(err)
	}

	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET expr_json = ? WHERE id = ?`, `{"op":"drop"}`, metricID); err != nil {
		t.Fatal(err)
	}
	illegal := askOntology(t, store, "销售额多少", SearchOptions{})
	if illegal.Code != "metric_sql_invalid" || !illegal.DoNotFallBack || illegal.SQL != "" || illegal.Value != nil {
		t.Fatalf("%#v", illegal)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET expr_json = ? WHERE id = ?`, expr, metricID); err != nil {
		t.Fatal(err)
	}
	restored := askOntology(t, store, "销售额多少", SearchOptions{})
	if restored.Code != "ok" || restored.Value == nil || *restored.Value != 20 {
		t.Fatalf("%#v", restored)
	}
}

func TestOntologyAskDisabledColumnKeepsSpecificCode(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, _, _, columnID := confirmAmountMetric(t, store)
	var expr string
	if err := store.db.QueryRow(`SELECT expr_json FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&expr); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET broken = 1, broken_reason = 'column_disabled' WHERE id = ?`, metricID); err != nil {
		t.Fatal(err)
	}
	bound, err := store.db.Exec(`UPDATE kb_ontology_term_bindings SET broken = 1 WHERE column_id = ?`, columnID)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := bound.RowsAffected(); n == 0 {
		t.Fatal("no binding latched")
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusDisabled, columnID); err != nil {
		t.Fatal(err)
	}
	disabled := askOntology(t, store, "销售额多少", SearchOptions{})
	if disabled.Code != "metric_column_disabled" || !disabled.DoNotFallBack || disabled.SQL != "" || disabled.Value != nil {
		t.Fatalf("%#v", disabled)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || checked.Code != "metric_column_disabled" || !checked.DoNotFallBack || checked.Covered {
		t.Fatalf("check=%#v err=%v", checked, err)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET expr_json = ? WHERE id = ?`, `{"op":"drop"}`, metricID); err != nil {
		t.Fatal(err)
	}
	illegal := askOntology(t, store, "销售额多少", SearchOptions{})
	if illegal.Code != "metric_sql_invalid" || !illegal.DoNotFallBack || illegal.SQL != "" || illegal.Value != nil {
		t.Fatalf("%#v", illegal)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET expr_json = ? WHERE id = ?`, expr, metricID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusActive, columnID); err != nil {
		t.Fatal(err)
	}
	latched := askOntology(t, store, "销售额多少", SearchOptions{})
	if latched.Code != "cells_not_in_store" || !latched.DoNotFallBack || latched.SQL != "" || latched.Value != nil {
		t.Fatalf("%#v", latched)
	}
	latchedCheck, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || latchedCheck.Code != "cells_not_in_store" || !latchedCheck.DoNotFallBack || latchedCheck.Covered {
		t.Fatalf("latched check=%#v err=%v", latchedCheck, err)
	}
}

func TestOntologyAskCheckMatchesLiveLeaves(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	_, _, _, columnID := confirmAmountMetric(t, store)
	assertRefusal := func(code string) {
		t.Helper()
		answer := askOntology(t, store, "销售额多少", SearchOptions{})
		if answer.Code != code || !answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil {
			t.Fatalf("%s %#v", code, answer)
		}
		checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
		if err != nil || checked.Code != code || !checked.DoNotFallBack || checked.Covered {
			t.Fatalf("%s check=%#v err=%v", code, checked, err)
		}
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusDisabled, columnID); err != nil {
		t.Fatal(err)
	}
	assertRefusal("metric_column_disabled")
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusActive, columnID); err != nil {
		t.Fatal(err)
	}
	bound, err := store.db.Exec(`UPDATE kb_ontology_term_bindings SET broken = 1 WHERE column_id = ?`, columnID)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := bound.RowsAffected(); n == 0 {
		t.Fatal("no binding latched")
	}
	assertRefusal("cells_not_in_store")
	if _, err := store.db.Exec(`UPDATE kb_ontology_term_bindings SET broken = 0 WHERE column_id = ?`, columnID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`DELETE FROM kb_cells WHERE column_id = ?`, columnID); err != nil {
		t.Fatal(err)
	}
	assertRefusal("cells_not_in_store")
}

func TestOntologyAskDisabledColumnTermIsNotMeasure(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, termID, _, columnID := ontologyAmountIDs(t, store)
	if err := store.ConfirmOntologyTerm(context.Background(), OntologyReadOptions{}, termID); err != nil {
		t.Fatal(err)
	}
	var metricStatus string
	if err := store.db.QueryRow(`SELECT status FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&metricStatus); err != nil {
		t.Fatal(err)
	}
	if metricStatus == SourceLinkStatusConfirmed {
		t.Fatal("confirming a term confirmed its metric")
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusDisabled, columnID); err != nil {
		t.Fatal(err)
	}
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "not_measure" || answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil || answer.Kind != "not_measure" {
		t.Fatalf("%#v", answer)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || checked.Code != "not_measure" || checked.DoNotFallBack || checked.Covered {
		t.Fatalf("check=%#v err=%v", checked, err)
	}
	foundMetric := false
	for _, item := range answer.Nearest {
		if item.ID == termID {
			t.Fatalf("disabled column still counted as a measure term: %#v", answer.Nearest)
		}
		if item.Kind == "metric" && item.ID == metricID {
			foundMetric = true
		}
	}
	if !foundMetric {
		t.Fatalf("nearest=%#v", answer.Nearest)
	}
}

func TestOntologyAskMissingTermBindingDoesNotSum(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, termID, _, _ := confirmAmountMetric(t, store)
	if err := store.RejectOntologyTerm(context.Background(), OntologyReadOptions{}, termID); err != nil {
		t.Fatal(err)
	}
	var status, storedTerm string
	if err := store.db.QueryRow(`SELECT status, COALESCE(term_id, '') FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&status, &storedTerm); err != nil {
		t.Fatal(err)
	}
	if status != SourceLinkStatusConfirmed || storedTerm == "" {
		t.Fatalf("metric status=%s term=%s", status, storedTerm)
	}
	var bindings int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_term_bindings WHERE term_id = ?`, storedTerm).Scan(&bindings); err != nil {
		t.Fatal(err)
	}
	if bindings != 0 {
		t.Fatalf("bindings=%d", bindings)
	}
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "metric_sql_invalid" || !answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil {
		t.Fatalf("%#v", answer)
	}
	checked, err := store.OntologyCheckAnswerable(context.Background(), SearchOptions{Query: "销售额多少"})
	if err != nil || checked.Code != "metric_sql_invalid" || !checked.DoNotFallBack || checked.Covered {
		t.Fatalf("check=%#v err=%v", checked, err)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_metrics SET term_id = NULL WHERE id = ?`, metricID); err != nil {
		t.Fatal(err)
	}
	total := askOntology(t, store, "销售额多少", SearchOptions{})
	if total.Code != "ok" || total.Value == nil || *total.Value != 20 || total.SQL == "" {
		t.Fatalf("%#v", total)
	}
}

func TestOntologyAskTermWithoutConfirmedMetric(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	_, termID, _, _ := ontologyAmountIDs(t, store)
	if err := store.ConfirmOntologyTerm(context.Background(), OntologyReadOptions{}, termID); err != nil {
		t.Fatal(err)
	}
	var metricStatus string
	if err := store.db.QueryRow(`SELECT status FROM kb_ontology_metrics WHERE term_id = ?`, termID).Scan(&metricStatus); err != nil {
		t.Fatal(err)
	}
	if metricStatus == SourceLinkStatusConfirmed {
		t.Fatal("confirming a term confirmed its metric")
	}
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "metric_not_confirmed" || !answer.DoNotFallBack || answer.SQL != "" || answer.Value != nil || answer.Kind != "measure" {
		t.Fatalf("%#v", answer)
	}
	if len(answer.Nearest) == 0 || answer.Nearest[0].ID != termID {
		t.Fatalf("nearest=%#v", answer.Nearest)
	}
}

func TestOntologyAskAmbiguousAndMembership(t *testing.T) {
	store := importAmountOntology(t, "金额\n10\n10\n")
	metricID, _, datasetID, _ := confirmAmountMetric(t, store)
	var grain, expr string
	if err := store.db.QueryRow(`SELECT grain_json, expr_json FROM kb_ontology_metrics WHERE id = ?`, metricID).Scan(&grain, &expr); err != nil {
		t.Fatal(err)
	}
	otherID := NewID("konm")
	now := formatTime(time.Now().UTC())
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_metrics
		(id, dataset_id, name, normalized_name, grain_json, expr_json, status, edited, broken, broken_reason, created_at, updated_at)
		VALUES (?, ?, '回款', '回款', ?, ?, 'suggested', 0, 0, '', ?, ?)`, otherID, datasetID, grain, expr, now, now); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmOntologyMetric(context.Background(), OntologyReadOptions{}, otherID); err != nil {
		t.Fatal(err)
	}
	ambiguous := askOntology(t, store, "销售额和回款", SearchOptions{})
	if ambiguous.Code != "metric_ambiguous" || !ambiguous.DoNotFallBack || ambiguous.SQL != "" || ambiguous.Value != nil {
		t.Fatalf("%#v", ambiguous)
	}

	hidden := askOntology(t, store, "销售额多少", SearchOptions{OwnerID: "other-person", UseMembership: true})
	if hidden.Code != "not_measure" || hidden.DoNotFallBack || hidden.Value != nil {
		t.Fatalf("hidden %#v", hidden)
	}
	terms, err := store.OntologySearchTerms(context.Background(), OntologyReadOptions{Query: "销售额", OwnerID: "other-person", UseMembership: true})
	if err != nil || len(terms.Terms) != 0 {
		t.Fatalf("terms=%#v err=%v", terms, err)
	}
	if err := store.SetDataOntologyEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	off := askOntology(t, store, "销售额多少", SearchOptions{})
	if off.Code != "not_measure" || off.Value != nil || off.SQL != "" {
		t.Fatalf("switch off %#v", off)
	}
	if err := store.SetDataOntologyEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	seen := askOntology(t, store, "销售额多少", SearchOptions{})
	if seen.Code == "not_measure" {
		t.Fatalf("unstamped owner lost the metric: %#v", seen)
	}
}

func TestOntologyAskRejectSuppressesAndEditSticks(t *testing.T) {
	restoreOntologyCompileHooks(t)
	store := ontologyTestStore(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "金额\n10\n10\n")
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			if raw == "金额" {
				return "销售额", "金额合计", []string{"营收"}
			}
			return raw, "", nil
		}), nil
	}
	importCSVFile(t, store, path)
	metricID, termID, datasetID, _ := ontologyAmountIDs(t, store)
	if err := store.ConfirmOntologyTerm(context.Background(), OntologyReadOptions{}, termID); err != nil {
		t.Fatal(err)
	}
	emb := &countingEmbedder{}
	store.embedderMu.Lock()
	store.embedder = emb
	store.embedderMu.Unlock()
	if err := store.UpdateOntologyTerm(context.Background(), OntologyReadOptions{}, OntologyTermEdit{
		TermID: termID, Name: "销售额", Description: "人改的说明", Synonyms: []string{"营收"},
	}); err != nil {
		t.Fatal(err)
	}
	if emb.calls != 1 {
		t.Fatalf("edit embedded %d times", emb.calls)
	}
	var edited int
	var description string
	if err := store.db.QueryRow(`SELECT edited, description FROM kb_ontology_terms WHERE id = ?`, termID).Scan(&edited, &description); err != nil {
		t.Fatal(err)
	}
	if edited != 1 || description != "人改的说明" {
		t.Fatalf("edited=%d description=%s", edited, description)
	}
	listed, err := store.OntologyList(context.Background(), OntologyReadOptions{DatasetID: datasetID})
	if err != nil || len(listed.Metrics) != 1 || listed.Metrics[0].ID != metricID {
		t.Fatalf("list=%#v err=%v", listed, err)
	}
	datasets, err := store.OntologyListDatasets(context.Background(), OntologyReadOptions{SourceID: listed.Terms[0].Bindings[0].SourceID})
	if err != nil || len(datasets) != 1 || datasets[0].ID != datasetID || datasets[0].RowCount != 2 {
		t.Fatalf("datasets=%#v err=%v", datasets, err)
	}
	if err := store.RejectOntologyMetric(context.Background(), OntologyReadOptions{}, metricID); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, "金额\n12\n12\n")
	importCSVFile(t, store, path)
	var metrics int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_metrics`).Scan(&metrics); err != nil || metrics != 0 {
		t.Fatalf("metrics=%d err=%v", metrics, err)
	}
	if err := store.db.QueryRow(`SELECT description FROM kb_ontology_terms WHERE id = ?`, termID).Scan(&description); err != nil || description != "人改的说明" {
		t.Fatalf("description=%s err=%v", description, err)
	}
	answer := askOntology(t, store, "销售额多少", SearchOptions{})
	if answer.Code != "metric_not_confirmed" || !answer.DoNotFallBack || answer.Value != nil {
		t.Fatalf("%#v", answer)
	}
}

func TestOntologyAskToolDefsAreTheOnlySchema(t *testing.T) {
	defs := DataOntologyToolDefs()
	if len(defs) != 5 {
		t.Fatalf("defs=%d", len(defs))
	}
	body, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, name := range []string{
		"data_ontology_readiness",
		"data_ontology_search_terms",
		"data_ontology_get_term",
		"data_ontology_check_answerable",
		"data_ontology_ask",
	} {
		if strings.Count(text, `"`+name+`"`) != 1 {
			t.Fatalf("name %s count in %s", name, text)
		}
	}
	if !strings.Contains(text, "do_not_fall_back=true") || !strings.Contains(text, "knowledge_search") || !strings.Contains(text, "not_measure") {
		t.Fatal(text)
	}
	if strings.Contains(text, "哪些") || strings.Contains(text, "怎么") {
		t.Fatal(text)
	}
}
