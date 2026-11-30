package knowledge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func confirmedAmountDocument(t *testing.T, body string) (*SQLiteStore, OntologyPublishDocument, string) {
	t.Helper()
	store := importAmountOntology(t, body)
	metricID, termID, _, columnID := confirmAmountMetric(t, store)
	if termID != "" {
		if err := store.ConfirmOntologyTerm(context.Background(), OntologyReadOptions{}, termID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_metrics
		(id, dataset_id, name, normalized_name, grain_json, expr_json, status, origin, created_at, updated_at)
		SELECT 'konm_suggested_extra', dataset_id, '未确认草稿', '未确认草稿', grain_json, expr_json, 'suggested', 'local', created_at, updated_at
		FROM kb_ontology_metrics WHERE id = ?`, metricID); err != nil {
		t.Fatal(err)
	}
	doc, err := store.BuildPublishedOntology(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Published() || doc.Revision < 1 {
		t.Fatalf("document = %#v", doc)
	}
	return store, doc, columnID
}

func TestOntologyRebindLogOmitsDocumentFragment(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "金额\n10\n")
	store := ontologyTestStore(t)
	importCSVFile(t, store, path)
	if err := store.EnsurePublishedOntologyBaseline(ctx); err != nil {
		t.Fatal(err)
	}
	const leak = "龘"
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_published_baselines
		(owner_key, asset_kind, asset_id, document_json, revision, updated_at)
		VALUES (?, 'share', 'asset-leak', ?, 1, '2026-11-30T00:00:00Z')`, store.ontologyPublishOwnerKey(), `{"revision":`+leak+`}`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	store.rebindPublishedOntologyAfterSpreadsheetCommit(ctx, []string{spreadsheetSourceID(t, store.db)})
	logged := buf.String()
	if strings.Contains(logged, leak) || !strings.Contains(logged, "reason=baseline_document") {
		t.Fatalf("log = %s", logged)
	}
}

func importAmountBody(t *testing.T, store *SQLiteStore, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sales.csv")
	writeTestFile(t, path, body)
	importCSVFile(t, store, path)
}

func countOntologyRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOntologyPublishDocumentOmitsSuggestedCellsAndColumnIDs(t *testing.T) {
	_, doc, columnID := confirmedAmountDocument(t, "金额\n10\n10\n")
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "未确认草稿") || strings.Contains(text, `"column_id"`) || strings.Contains(text, columnID) || strings.Contains(text, `"cells"`) {
		t.Fatalf("published document leaked draft, cells, or a column id: %s", text)
	}
	if !strings.Contains(text, "销售额") || !strings.Contains(text, OntologyPackageFormat) {
		t.Fatalf("document = %s", text)
	}
	if len(doc.Metrics) != 1 || doc.Metrics[0].Name != "销售额" || doc.Metrics[0].Expr.Col == nil || doc.Metrics[0].Expr.Col.ColumnKey == "" {
		t.Fatalf("metrics = %#v", doc.Metrics)
	}
	if doc.Metrics[0].Expr.Col.ColumnKey == columnID {
		t.Fatal("published leaf used the publisher column id")
	}
}

func TestOntologyPublishBothArrivalOrdersReturnTwenty(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, publisherColumnID := confirmedAmountDocument(t, body)
	ctx := context.Background()

	first := ontologyTestStore(t)
	ResetOntologyRebindPersonalSteps()
	if _, err := first.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-doc-first"); err != nil {
		t.Fatal(err)
	}
	if OntologyRebindPersonalSteps() != 1 {
		t.Fatalf("steps = %d", OntologyRebindPersonalSteps())
	}
	if n := countOntologyRows(t, first.db, `SELECT COUNT(*) FROM kb_ontology_metrics`); n != 0 {
		t.Fatalf("metrics before the spreadsheet = %d", n)
	}
	early := askOntology(t, first, "销售额多少", SearchOptions{})
	if early.Code != "cells_not_in_store" || early.Value != nil || !early.DoNotFallBack {
		t.Fatalf("before spreadsheet %#v", early)
	}
	importAmountBody(t, first, body)
	var subscriberColumnID string
	if err := first.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '金额'`).Scan(&subscriberColumnID); err != nil {
		t.Fatal(err)
	}
	if subscriberColumnID == "" || subscriberColumnID == publisherColumnID {
		t.Fatalf("column ids publisher=%s subscriber=%s", publisherColumnID, subscriberColumnID)
	}
	got := askOntology(t, first, "销售额多少", SearchOptions{})
	if got.Code != "ok" || got.Value == nil || *got.Value != 20 {
		t.Fatalf("document first %#v", got)
	}

	second := ontologyTestStore(t)
	importAmountBody(t, second, body)
	if err := second.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '金额'`).Scan(&subscriberColumnID); err != nil {
		t.Fatal(err)
	}
	if subscriberColumnID == publisherColumnID {
		t.Fatal("spreadsheet-first column id matched the publisher")
	}
	if _, err := second.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-sheet-first"); err != nil {
		t.Fatal(err)
	}
	got = askOntology(t, second, "销售额多少", SearchOptions{})
	if got.Code != "ok" || got.Value == nil || *got.Value != 20 {
		t.Fatalf("spreadsheet first %#v", got)
	}
	var suggested int
	if err := second.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_metrics WHERE name = '销售额' AND status = 'confirmed' AND origin = 'synced'`).Scan(&suggested); err != nil || suggested != 1 {
		t.Fatalf("synced confirmed = %d err=%v", suggested, err)
	}
}

func TestOntologyPublishOlderRevisionDoesNotReplace(t *testing.T) {
	_, doc, _ := confirmedAmountDocument(t, "金额\n10\n10\n")
	doc.Revision = 2
	doc.PublisherUserID = "kept"
	store := ontologyTestStore(t)
	ctx := context.Background()
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-old"); err != nil {
		t.Fatal(err)
	}
	older := doc
	older.Revision = 1
	older.PublisherUserID = "replaced"
	ResetOntologyRebindPersonalSteps()
	result, err := store.RebindPublishedOntology(ctx, older, OntologyAssetKindShare, "share-old")
	if err != nil {
		t.Fatal(err)
	}
	if result.Steps != 0 || OntologyRebindPersonalSteps() != 0 {
		t.Fatalf("steps result=%d counter=%d", result.Steps, OntologyRebindPersonalSteps())
	}
	var raw string
	var rev int64
	if err := store.db.QueryRow(`SELECT document_json, revision FROM kb_ontology_published_baselines WHERE asset_id = 'share-old'`).Scan(&raw, &rev); err != nil {
		t.Fatal(err)
	}
	if rev != 2 || !strings.Contains(raw, "kept") || strings.Contains(raw, "replaced") {
		t.Fatalf("rev=%d json=%s", rev, raw)
	}
}

func TestOntologyPublishEqualRevisionKeepsStoredDocumentAndRebinds(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	doc.PublisherUserID = "kept-publisher"
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	ctx := context.Background()
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-equal"); err != nil {
		t.Fatal(err)
	}
	again := doc
	again.PublisherUserID = "replaced-publisher"
	if len(again.Terms) > 0 {
		again.Terms[0].Description = "replaced-description"
	}
	ResetOntologyRebindPersonalSteps()
	result, err := store.RebindPublishedOntology(ctx, again, OntologyAssetKindShare, "share-equal")
	if err != nil {
		t.Fatal(err)
	}
	if result.Steps != 1 || OntologyRebindPersonalSteps() != 1 {
		t.Fatalf("steps result=%d counter=%d", result.Steps, OntologyRebindPersonalSteps())
	}
	var raw string
	if err := store.db.QueryRow(`SELECT document_json FROM kb_ontology_published_baselines WHERE asset_id = 'share-equal'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "kept-publisher") || strings.Contains(raw, "replaced-publisher") || strings.Contains(raw, "replaced-description") {
		t.Fatalf("stored document changed: %s", raw)
	}
	got := askOntology(t, store, "销售额多少", SearchOptions{})
	if got.Code != "ok" || got.Value == nil || *got.Value != 20 {
		t.Fatalf("%#v", got)
	}
}

func TestOntologyPublishDisabledColumnBindsBroken(t *testing.T) {
	body := "金额,备注\n10,a\n10,b\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE raw_header = '金额'`, spreadsheetStatusDisabled); err != nil {
		t.Fatal(err)
	}
	var amountID, noteID string
	if err := store.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '金额'`).Scan(&amountID); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '备注'`).Scan(&noteID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RebindPublishedOntology(context.Background(), doc, OntologyAssetKindShare, "share-disabled"); err != nil {
		t.Fatal(err)
	}
	var boundID string
	var broken int
	if err := store.db.QueryRow(`SELECT c.id, b.broken FROM kb_ontology_term_bindings b
		JOIN kb_columns c ON c.id = b.column_id
		WHERE b.origin = 'synced' AND c.raw_header = '金额'`).Scan(&boundID, &broken); err != nil {
		t.Fatal(err)
	}
	if boundID != amountID || boundID == noteID || broken != 1 {
		t.Fatalf("bound=%s amount=%s note=%s broken=%d", boundID, amountID, noteID, broken)
	}
	var metricBroken int
	if err := store.db.QueryRow(`SELECT broken FROM kb_ontology_metrics WHERE origin = 'synced' AND name = '销售额'`).Scan(&metricBroken); err != nil || metricBroken != 1 {
		t.Fatalf("metric broken=%d err=%v", metricBroken, err)
	}
	got := askOntology(t, store, "销售额多少", SearchOptions{})
	if got.Code != "cells_not_in_store" || got.Value != nil || !got.DoNotFallBack {
		t.Fatalf("%#v", got)
	}
}

func TestOntologyPublishOverlaySurvivesSecondRebind(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	ctx := context.Background()
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-overlay"); err != nil {
		t.Fatal(err)
	}
	termID, baselineName, baselineDescription, edited := syncedSalesTerm(t, store.db)
	if baselineName != "销售额" || edited != 0 {
		t.Fatalf("synced term name=%s edited=%d", baselineName, edited)
	}
	if err := store.UpdateOntologyTerm(ctx, OntologyReadOptions{}, OntologyTermEdit{
		TermID: termID, Description: "local-note",
	}); err != nil {
		t.Fatal(err)
	}
	name, description, edited := reloadSyncedSalesTerm(t, store.db, termID)
	if name != baselineName || description != baselineDescription || edited != 0 {
		t.Fatalf("baseline changed name=%s description=%q edited=%d", name, description, edited)
	}
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-overlay"); err != nil {
		t.Fatal(err)
	}
	var note string
	if err := store.db.QueryRow(`SELECT value_text FROM kb_ontology_overlays WHERE asset_id = 'share-overlay' AND field_name = 'description'`).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if note != "local-note" {
		t.Fatalf("overlay = %q", note)
	}
	got := askOntology(t, store, "销售额多少", SearchOptions{})
	if got.Code != "ok" || got.Value == nil || *got.Value != 20 {
		t.Fatalf("%#v", got)
	}
}

func TestOntologyPublishSubscriberEditStaysOnOverlay(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	ctx := context.Background()
	const assetID = "share-subscriber-edit"
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, assetID); err != nil {
		t.Fatal(err)
	}
	termID, baselineName, baselineDescription, edited := syncedSalesTerm(t, store.db)
	if baselineName != "销售额" || edited != 0 {
		t.Fatalf("synced term name=%s edited=%d", baselineName, edited)
	}
	emb := &countingEmbedder{}
	store.embedderMu.Lock()
	store.embedder = emb
	store.embedderMu.Unlock()
	if err := store.UpdateOntologyTerm(ctx, OntologyReadOptions{}, OntologyTermEdit{
		TermID: termID, Name: "本地销售额", Description: "人改的说明", Synonyms: []string{"营收"},
	}); err != nil {
		t.Fatal(err)
	}
	if emb.calls != 0 {
		t.Fatalf("synced edit embedded %d times", emb.calls)
	}
	name, description, edited := reloadSyncedSalesTerm(t, store.db, termID)
	if name != "销售额" || description != baselineDescription || edited != 0 {
		t.Fatalf("baseline changed name=%s description=%q edited=%d", name, description, edited)
	}
	var overlayOwner, overlayKind, logical, overlayName, overlayDescription string
	if err := store.db.QueryRow(`SELECT owner_key, asset_kind, logical_key, value_text FROM kb_ontology_overlays WHERE asset_id = ? AND field_name = 'name'`, assetID).Scan(&overlayOwner, &overlayKind, &logical, &overlayName); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT value_text FROM kb_ontology_overlays WHERE asset_id = ? AND field_name = 'description'`, assetID).Scan(&overlayDescription); err != nil {
		t.Fatal(err)
	}
	var family, normalized, baseOwner, baseKind string
	if err := store.db.QueryRow(`SELECT family_key, normalized_name FROM kb_ontology_terms WHERE id = ?`, termID).Scan(&family, &normalized); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT owner_key, asset_kind FROM kb_ontology_published_baselines WHERE asset_id = ?`, assetID).Scan(&baseOwner, &baseKind); err != nil {
		t.Fatal(err)
	}
	if overlayName != "本地销售额" || overlayDescription != "人改的说明" || logical != family+"\n"+normalized || overlayOwner != baseOwner || overlayKind != baseKind || overlayKind != OntologyAssetKindShare {
		t.Fatalf("overlay owner=%q kind=%q logical=%q name=%q description=%q baseline owner=%q kind=%q family=%q normalized=%q", overlayOwner, overlayKind, logical, overlayName, overlayDescription, baseOwner, baseKind, family, normalized)
	}
	assertOntologyTwenty(t, store)
	suppressions := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_suppressions`)
	if err := store.RejectOntologyTerm(ctx, OntologyReadOptions{}, termID); err != nil {
		t.Fatal(err)
	}
	if n := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_terms WHERE id = ?`, termID); n != 1 {
		t.Fatalf("synced term rows after reject = %d", n)
	}
	if n := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_suppressions`); n != suppressions {
		t.Fatalf("suppressions %d -> %d", suppressions, n)
	}
	var rejected string
	if err := store.db.QueryRow(`SELECT value_text FROM kb_ontology_overlays WHERE asset_id = ? AND field_name = 'rejected' AND logical_key = ?`, assetID, logical).Scan(&rejected); err != nil || rejected != "1" {
		t.Fatalf("rejected overlay=%q err=%v", rejected, err)
	}
	name, description, edited = reloadSyncedSalesTerm(t, store.db, termID)
	if name != "销售额" || description != baselineDescription || edited != 0 {
		t.Fatalf("reject changed the baseline name=%s description=%q edited=%d", name, description, edited)
	}
	assertOntologyTwenty(t, store)
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, assetID); err != nil {
		t.Fatal(err)
	}
	if n := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_terms WHERE id = ?`, termID); n != 0 {
		t.Fatalf("rebind kept the old term id, rows=%d", n)
	}
	if note := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_overlays WHERE asset_id = ? AND field_name = 'description' AND value_text = '人改的说明'`, assetID); note != 1 {
		t.Fatalf("overlay rows after second rebind = %d", note)
	}
	rebound := syncedOverlayTerm(t, store)
	if rebound.ID == termID || rebound.Name != "销售额" || rebound.Description != baselineDescription || !rebound.LocalOverlay || rebound.OverlayDescription != "人改的说明" || !rebound.OverlayRejected || rebound.OverlayName != "本地销售额" {
		t.Fatalf("rebound list = %#v baseline description=%q", rebound, baselineDescription)
	}
	assertOntologyTwenty(t, store)
	if err := store.DiscardOntologyOverlay(ctx, OntologyReadOptions{}, rebound.ID); err != nil {
		t.Fatal(err)
	}
	if n := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_overlays WHERE asset_id = ?`, assetID); n != 0 {
		t.Fatalf("overlay rows after discard = %d", n)
	}
	cleared := syncedOverlayTerm(t, store)
	if cleared.LocalOverlay || cleared.OverlayDescription != "" || cleared.OverlayRejected || cleared.Description != baselineDescription {
		t.Fatalf("discarded list = %#v", cleared)
	}
	assertOntologyTwenty(t, store)
}

func syncedSalesTerm(t *testing.T, db *sql.DB) (id, name, description string, edited int) {
	t.Helper()
	err := db.QueryRow(`SELECT id, name, description, edited FROM kb_ontology_terms WHERE origin = 'synced' AND name = '销售额'`).Scan(&id, &name, &description, &edited)
	if err != nil {
		t.Fatal(err)
	}
	return id, name, description, edited
}

func reloadSyncedSalesTerm(t *testing.T, db *sql.DB, id string) (name, description string, edited int) {
	t.Helper()
	err := db.QueryRow(`SELECT name, description, edited FROM kb_ontology_terms WHERE id = ?`, id).Scan(&name, &description, &edited)
	if err != nil {
		t.Fatal(err)
	}
	return name, description, edited
}

func syncedOverlayTerm(t *testing.T, store *SQLiteStore) OntologyTerm {
	t.Helper()
	listed, err := store.OntologyList(context.Background(), OntologyReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range listed.Terms {
		if term.Origin == ontologyOriginSynced && term.Name == "销售额" {
			return term
		}
	}
	t.Fatalf("synced 销售额 missing from %#v", listed.Terms)
	return OntologyTerm{}
}

func assertOntologyTwenty(t *testing.T, store *SQLiteStore) {
	t.Helper()
	got := askOntology(t, store, "销售额多少", SearchOptions{})
	if got.Code != "ok" || got.Value == nil || *got.Value != 20 {
		t.Fatalf("%#v", got)
	}
}

func TestOntologyPublishDeleteSourceLeavesBaseline(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	ctx := context.Background()
	if _, err := store.RebindPublishedOntology(ctx, doc, OntologyAssetKindShare, "share-delete"); err != nil {
		t.Fatal(err)
	}
	sourceID := spreadsheetSourceID(t, store.db)
	if err := store.DeleteSource(ctx, sourceID); err != nil {
		t.Fatal(err)
	}
	if n := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_ontology_published_baselines WHERE asset_id = 'share-delete'`); n != 1 {
		t.Fatalf("baseline rows = %d", n)
	}
}

func TestOntologyPublishEnterpriseFileDoesNotIncrementSteps(t *testing.T) {
	_, doc, _ := confirmedAmountDocument(t, "金额\n10\n10\n")
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "enterprise_knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ResetOntologyRebindPersonalSteps()
	result, err := store.RebindPublishedOntology(context.Background(), doc, OntologyAssetKindLibrary, "lib-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Steps != 0 || OntologyRebindPersonalSteps() != 0 {
		t.Fatalf("steps result=%d counter=%d", result.Steps, OntologyRebindPersonalSteps())
	}
	working, err := store.HasOntologyWorkingTables(context.Background())
	if err != nil || working {
		t.Fatalf("working tables exists=%v err=%v", working, err)
	}
	if err := store.SetDataOntologyEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	before := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_cells`)
	got := askOntology(t, store, "销售额多少", SearchOptions{})
	after := countOntologyRows(t, store.db, `SELECT COUNT(*) FROM kb_cells`)
	if got.Code != "cells_not_in_store" || got.Value != nil || !got.DoNotFallBack || before != 0 || after != 0 {
		t.Fatalf("answer=%#v cells %d→%d", got, before, after)
	}
	if OntologyRebindPersonalSteps() != 0 {
		t.Fatalf("ask incremented steps to %d", OntologyRebindPersonalSteps())
	}
}

func TestOntologyPublishNewStoreCreatesNeitherUntilUpsert(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	baseline, err := store.HasPublishedOntologyBaseline(ctx)
	if err != nil || baseline {
		t.Fatalf("baseline exists=%v err=%v", baseline, err)
	}
	working, err := store.HasOntologyWorkingTables(ctx)
	if err != nil || working {
		t.Fatalf("working exists=%v err=%v", working, err)
	}
	doc := OntologyPublishDocument{Format: OntologyPackageFormat, Revision: 1, PublisherUserID: "pub",
		Metrics: []OntologyPublishMetric{{Name: "销售额", SourceContentHash: "abc", SheetKey: "sheet"}}}
	if err := store.UpsertPublishedOntologyBaseline(ctx, doc, OntologyAssetKindLibrary, "lib", 1); err != nil {
		t.Fatal(err)
	}
	baseline, err = store.HasPublishedOntologyBaseline(ctx)
	if err != nil || !baseline {
		t.Fatalf("baseline after upsert exists=%v err=%v", baseline, err)
	}
	working, err = store.HasOntologyWorkingTables(ctx)
	if err != nil || working {
		t.Fatalf("working after upsert exists=%v err=%v", working, err)
	}
}

func TestOntologyPublishSwitchOnDoesNotCreateBaseline(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if store.DataOntologyEnabled() {
		t.Fatal("new store enabled ontology")
	}
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	working, err := store.HasOntologyWorkingTables(ctx)
	if err != nil || !working {
		t.Fatalf("working exists=%v err=%v", working, err)
	}
	baseline, err := store.HasPublishedOntologyBaseline(ctx)
	if err != nil || baseline {
		t.Fatalf("baseline exists=%v err=%v", baseline, err)
	}
	if err := store.SetDataOntologyEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	working, err = store.HasOntologyWorkingTables(ctx)
	if err != nil || !working {
		t.Fatalf("switch off dropped working tables exists=%v err=%v", working, err)
	}
}

func TestOntologyPublishOtherOwnerDoesNotSeeTwenty(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	importAmountBody(t, store, body)
	if _, err := store.RebindPublishedOntology(context.Background(), doc, OntologyAssetKindShare, "share-owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE knowledge_sources SET owner_id = 'owner-a'`); err != nil {
		t.Fatal(err)
	}
	hidden := askOntology(t, store, "销售额多少", SearchOptions{OwnerID: "other"})
	if hidden.Code != "not_measure" || hidden.Value != nil || hidden.DoNotFallBack {
		t.Fatalf("other owner %#v", hidden)
	}
	catalog, err := store.OntologyList(context.Background(), OntologyReadOptions{OwnerID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range catalog.Terms {
		if term.Name == "销售额" {
			t.Fatalf("other owner listed the term %#v", term)
		}
	}
	seen := askOntology(t, store, "销售额多少", SearchOptions{OwnerID: "owner-a"})
	if seen.Code != "ok" || seen.Value == nil || *seen.Value != 20 {
		t.Fatalf("owner-a %#v", seen)
	}
}

func TestOntologyPublishExplanationStaysNotMeasure(t *testing.T) {
	body := "金额\n10\n10\n"
	_, doc, _ := confirmedAmountDocument(t, body)
	store := ontologyTestStore(t)
	if _, err := store.RebindPublishedOntology(context.Background(), doc, OntologyAssetKindShare, "share-explain"); err != nil {
		t.Fatal(err)
	}
	explain := askOntology(t, store, "请解释销售额", SearchOptions{})
	if explain.Code != "not_measure" || explain.Value != nil || explain.DoNotFallBack {
		t.Fatalf("baseline explanation %#v", explain)
	}
	importAmountBody(t, store, body)
	explain = askOntology(t, store, "请解释销售额", SearchOptions{})
	if explain.Code != "not_measure" || explain.Value != nil || explain.DoNotFallBack {
		t.Fatalf("bound explanation %#v", explain)
	}
	number := askOntology(t, store, "销售额多少", SearchOptions{})
	if number.Code != "ok" || number.Value == nil || *number.Value != 20 {
		t.Fatalf("number %#v", number)
	}
}
