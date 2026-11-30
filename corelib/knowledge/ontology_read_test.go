package knowledge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataOntologySchemaStaysAbsentWhileSwitchIsOff(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.DataOntologyEnabled() {
		t.Fatal("new store enabled ontology")
	}
	if err := ensureDataOntologySchema(ctx, store.db, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kb_ontology_terms", "kb_ontology_term_bindings", "kb_ontology_joins", "kb_ontology_metrics", "kb_ontology_compiles", "kb_ontology_suppressions", "kb_ontology_terms_fts", "kb_ontology_published_baselines"} {
		ok, err := tableExists(ctx, store.db, name)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Fatalf("%s was created while the switch is off", name)
		}
	}
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	ok, err := tableExists(ctx, store.db, "kb_ontology_terms")
	if err != nil || !ok {
		t.Fatalf("terms table exists=%v err=%v", ok, err)
	}
	baseline, err := tableExists(ctx, store.db, "kb_ontology_published_baselines")
	if err != nil || baseline {
		t.Fatalf("baseline table exists=%v err=%v", baseline, err)
	}
	if err := store.SetDataOntologyEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	ok, err = tableExists(ctx, store.db, "kb_ontology_terms")
	if err != nil || !ok {
		t.Fatalf("turning the switch off dropped the working tables: exists=%v err=%v", ok, err)
	}
}

func TestOntologyReadHidesOtherUsersAndMarksDisabledBindings(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "姓名,部门,金额\n张三,法务,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	store.SetDesktopOwnerStamp(desktopMembershipUser)
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	cols := loadSpreadsheetColumns(t, store.db, sourceID)
	var amount, dept spreadsheetColumnIdentity
	for _, col := range cols {
		if col.raw == "金额" {
			amount = col
		}
		if col.raw == "部门" {
			dept = col
		}
	}
	if amount.id == "" || dept.id == "" {
		t.Fatalf("columns = %#v", cols)
	}
	now := formatTime(parseTime("2026-11-30T00:00:00Z"))
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_terms
		(id, owner_key, tenant_id, family_key, name, normalized_name, synonyms_json, description, status, origin, edited, created_at, updated_at)
		VALUES ('kont_amount', ?, '', 'fam', '销售额', '销售额', '["营收"]', '金额合计', 'suggested', 'header_fallback', 0, ?, ?)`,
		desktopMembershipUser, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_term_bindings
		(term_id, dataset_id, column_id, source_id, broken) VALUES ('kont_amount', ?, ?, ?, 0)`,
		amount.tableID, dept.id, sourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_ontology_metrics
		(id, term_id, dataset_id, name, normalized_name, grain_json, expr_json, status, created_at, updated_at)
		VALUES ('konm_amount', 'kont_amount', ?, '销售额', '销售额', '{"group_by":[]}', '{}', 'confirmed', ?, ?)`,
		amount.tableID, now, now); err != nil {
		t.Fatal(err)
	}
	owner := OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true}
	ready, err := store.OntologyReadiness(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !ready.Enabled || ready.DatasetCount < 1 || ready.ConfirmedMetrics != 1 {
		t.Fatalf("readiness = %#v", ready)
	}
	other, err := store.OntologyGetTerm(ctx, OntologyReadOptions{OwnerID: "alice", UseMembership: true, TermID: "kont_amount"})
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Terms) != 0 {
		t.Fatalf("other user saw %#v", other.Terms)
	}
	found, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Query: "销售额"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Terms) != 1 || found.Terms[0].ID != "kont_amount" || len(found.Terms[0].Synonyms) != 1 {
		t.Fatalf("search = %#v", found.Terms)
	}
	writeTestFile(t, path, "姓名,金额\n张三,11\n")
	importCSVFile(t, store, path)
	got, err := store.OntologyGetTerm(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, TermID: "kont_amount"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Terms) != 1 || len(got.Terms[0].Bindings) != 1 {
		t.Fatalf("term after disable = %#v", got.Terms)
	}
	binding := got.Terms[0].Bindings[0]
	if binding.ColumnID != dept.id || !binding.Broken {
		t.Fatalf("binding was retargeted or not broken: %#v", binding)
	}
	var stored int
	if err := store.db.QueryRow(`SELECT broken FROM kb_ontology_term_bindings WHERE column_id = ?`, dept.id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("stored broken = %d", stored)
	}
}

func TestOntologyListDatasetsShowsLatestCompile(t *testing.T) {
	store := ontologyTestStore(t)
	importAmountBody(t, store, "金额\n10\n10\n")
	var datasetID, sourceID string
	if err := store.db.QueryRow(`SELECT id, source_id FROM kb_tables`).Scan(&datasetID, &sourceID); err != nil {
		t.Fatal(err)
	}
	const started = "2026-11-30T00:00:00Z"
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_compiles (id, source_id, dataset_id, generation, status, error, started_at) VALUES
		('c1', ?, ?, 1, 'failed', 'old', ?),
		('c2', ?, ?, 2, 'draft_failed', 'join_probe_not_attempted', ?)`,
		sourceID, datasetID, started, sourceID, datasetID, started); err != nil {
		t.Fatal(err)
	}
	rows, err := store.OntologyListDatasets(context.Background(), OntologyReadOptions{SourceID: sourceID})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].CompileStatus != "draft_failed" || rows[0].CompileError != "join_probe_not_attempted" {
		t.Fatalf("datasets = %+v", rows)
	}

	plain, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	importAmountBody(t, plain, "金额\n10\n10\n")
	listed, err := plain.OntologyListDatasets(context.Background(), OntologyReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].CompileStatus != "" || listed[0].CompileError != "" {
		t.Fatalf("switch-off datasets = %+v", listed)
	}
	ok, err := tableExists(context.Background(), plain.db, "kb_ontology_compiles")
	if err != nil || ok {
		t.Fatalf("compile table created=%v err=%v", ok, err)
	}
}

func TestOntologyReadTermsFTS(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "姓名,部门,金额\n张三,法务,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	store.SetDesktopOwnerStamp(desktopMembershipUser)
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	var amount spreadsheetColumnIdentity
	for _, col := range loadSpreadsheetColumns(t, store.db, sourceID) {
		if col.raw == "金额" {
			amount = col
		}
	}
	if amount.id == "" {
		t.Fatal("amount column missing")
	}
	owner := OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true}
	insertOntologySearchTerm(t, store, "kont_gap", "营收", "金额合计", `["季度营收口径"]`, "2026-11-30T00:00:00Z", amount, sourceID)
	insertOntologySearchTerm(t, store, "kont_exact", "销售额", "已确认口径", "[]", "2026-11-30T00:00:00Z", amount, sourceID)
	insertOntologySearchTerm(t, store, "kont_later", "其他", "销售额补充", "[]", "2026-11-30T01:00:00Z", amount, sourceID)
	writeOntologyTermFTS(t, store, "kont_gap", "营收", "金额合计", `["季度营收口径"]`)
	writeOntologyTermFTS(t, store, "kont_later", "其他", "销售额补充", "[]")

	const spaced = "金额 合计"
	var likeHits int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_ontology_terms
		WHERE normalized_name = ? OR name LIKE ? OR description LIKE ? OR synonyms_json LIKE ?`,
		normalizeSpreadsheetColumnName(spaced), "%"+spaced+"%", "%"+spaced+"%", "%"+spaced+"%").Scan(&likeHits); err != nil {
		t.Fatal(err)
	}
	if likeHits != 0 {
		t.Fatalf("LIKE matched %q %d times", spaced, likeHits)
	}
	gap, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Query: spaced})
	if err != nil {
		t.Fatal(err)
	}
	if len(gap.Terms) != 1 || gap.Terms[0].ID != "kont_gap" || len(gap.Terms[0].Bindings) != 1 {
		t.Fatalf("spaced search = %#v", gap.Terms)
	}
	hidden, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: "alice", UseMembership: true, Query: spaced})
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Terms) != 0 {
		t.Fatalf("other user saw %#v", hidden.Terms)
	}

	ranked, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Query: "销售额"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ranked.Terms) < 2 || ranked.Terms[0].ID != "kont_exact" || ranked.Terms[1].ID != "kont_later" {
		t.Fatalf("exact name did not outrank the newer FTS hit: %#v", ranked.Terms)
	}

	bad, err := store.ontologySearchFTSTermIDs(ctx, owner, "OR", 8)
	if err != nil || len(bad) != 0 {
		t.Fatalf("bad MATCH ids=%v err=%v", bad, err)
	}
	still, err := store.OntologySearchTerms(ctx, OntologyReadOptions{OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Query: "销售额"})
	if err != nil || len(still.Terms) < 1 || still.Terms[0].ID != "kont_exact" {
		t.Fatalf("search after bad MATCH = %#v err=%v", still.Terms, err)
	}

	hits, err := store.Search(ctx, SearchOptions{Query: spaced, OwnerID: desktopMembershipUser, UseMembership: true, OwnerLineage: true, Retrieval: "fts"})
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range hits {
		blob := hit.Snippet + hit.Claim + hit.Summary + hit.CardTitle + hit.NodeTitle + hit.Subject + hit.Object
		if strings.Contains(blob, "金额合计") || strings.Contains(blob, "季度营收口径") {
			t.Fatalf("Search fused an ontology term: %#v", hit)
		}
	}
}

func TestOntologyListLabelsProbeZeroJoin(t *testing.T) {
	restoreOntologyCompileHooks(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		return "", errOntologyModelUnavailable
	}
	dir := t.TempDir()
	customers := filepath.Join(dir, "customers.csv")
	orders := filepath.Join(dir, "orders.csv")
	writeTestFile(t, customers, "客户编号,姓名\n1,甲\n")
	writeTestFile(t, orders, "订单编号,客户编号\n9,8\n")
	store := ontologyTestStore(t)
	importCSVFile(t, store, customers)
	importCSVFile(t, store, orders)

	type col struct{ id, dataset string }
	lookup := func(header, file string) col {
		t.Helper()
		var found col
		err := store.db.QueryRow(`SELECT c.id, c.table_id FROM kb_columns c
			JOIN kb_tables t ON t.id = c.table_id
			JOIN knowledge_sources s ON s.id = t.source_id
			WHERE c.raw_header = ? AND s.uri LIKE ?`, header, "%"+file).Scan(&found.id, &found.dataset)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	custKey := lookup("客户编号", "customers.csv")
	custName := lookup("姓名", "customers.csv")
	orderKey := lookup("客户编号", "orders.csv")
	orderNo := lookup("订单编号", "orders.csv")
	now := formatTime(parseTime("2026-11-30T00:00:00Z"))
	insert := func(id string, left, right col, broken int) {
		t.Helper()
		if _, err := store.db.Exec(`INSERT INTO kb_ontology_joins
			(id, left_dataset_id, left_column_id, right_dataset_id, right_column_id, status, broken, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'confirmed', ?, ?, ?)`,
			id, left.dataset, left.id, right.dataset, right.id, broken, now, now); err != nil {
			t.Fatal(err)
		}
	}
	insert("konj_probe", custKey, orderKey, 1)
	insert("konj_disabled", custName, orderNo, 1)
	insert("konj_live_disabled", custName, orderKey, 0)
	insert("konj_healthy", custKey, orderNo, 0)
	insert("konj_blank_status", custKey, orderNo, 1)
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = ? WHERE id = ?`, spreadsheetStatusDisabled, custName.id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE kb_columns SET status = '' WHERE id = ?`, orderNo.id); err != nil {
		t.Fatal(err)
	}

	catalog, err := store.OntologyList(context.Background(), OntologyReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]OntologyJoin{}
	for _, join := range catalog.Joins {
		got[join.ID] = join
	}
	if len(got) != 5 {
		t.Fatalf("joins = %+v", got)
	}
	if probe := got["konj_probe"]; !probe.Broken || probe.BrokenReason != ontologyJoinBrokenProbeZero {
		t.Fatalf("probe-zero join = %+v", probe)
	}
	if disabled := got["konj_disabled"]; !disabled.Broken || disabled.BrokenReason != "" {
		t.Fatalf("disabled join = %+v", disabled)
	}
	if liveDisabled := got["konj_live_disabled"]; !liveDisabled.Broken || liveDisabled.BrokenReason != "" {
		t.Fatalf("stored-healthy disabled column = %+v", liveDisabled)
	}
	if healthy := got["konj_healthy"]; healthy.Broken || healthy.BrokenReason != "" {
		t.Fatalf("healthy join = %+v", healthy)
	}
	if blank := got["konj_blank_status"]; !blank.Broken || blank.BrokenReason != "" {
		t.Fatalf("non-active status join = %+v", blank)
	}
}

func insertOntologySearchTerm(t *testing.T, store *SQLiteStore, id, name, description, synonyms, updated string, column spreadsheetColumnIdentity, sourceID string) {
	t.Helper()
	updated = formatTime(parseTime(updated))
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO kb_ontology_terms
		(id, owner_key, tenant_id, family_key, name, normalized_name, synonyms_json, description, status, origin, edited, created_at, updated_at)
		VALUES (?, ?, '', 'fam', ?, ?, ?, ?, 'suggested', 'header_fallback', 0, ?, ?)`,
		id, desktopMembershipUser, name, normalizeSpreadsheetColumnName(name), synonyms, description, updated, updated); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO kb_ontology_term_bindings
		(term_id, dataset_id, column_id, source_id, broken) VALUES (?, ?, ?, ?, 0)`,
		id, column.tableID, column.id, sourceID); err != nil {
		t.Fatal(err)
	}
}

func writeOntologyTermFTS(t *testing.T, store *SQLiteStore, id, name, description, synonymsJSON string) {
	t.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	replaceOntologyTermFTSTx(context.Background(), tx, id, name, description, synonymsJSON)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_terms_fts WHERE term_id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("fts rows for %s = %d", id, n)
	}
}
