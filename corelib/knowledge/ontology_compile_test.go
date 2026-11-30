package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func restoreOntologyCompileHooks(t *testing.T) {
	t.Helper()
	complete := ontologyCompileComplete
	probe := ontologyProbeJoin
	t.Cleanup(func() {
		ontologyCompileComplete = complete
		ontologyProbeJoin = probe
	})
}

func ontologyTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SetDataOntologyEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	return store
}

func ontologyReply(columns [][2]string, describe func(raw string) (string, string, []string)) string {
	terms := make([]ontologyModelTerm, 0, len(columns))
	for _, column := range columns {
		name, desc, synonyms := describe(column[0])
		if name == "" {
			name = column[0]
		}
		terms = append(terms, ontologyModelTerm{Column: column[1], Name: name, Description: desc, Synonyms: synonyms})
	}
	body, _ := json.Marshal(terms)
	return string(body)
}

func readOntologyColumns(db *sql.DB) ([][2]string, error) {
	rows, err := db.Query(`SELECT COALESCE(raw_header, ''), COALESCE(column_key, '') FROM kb_columns`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var raw, key string
		if err := rows.Scan(&raw, &key); err != nil {
			return nil, err
		}
		out = append(out, [2]string{raw, key})
	}
	return out, rows.Err()
}

func assertNoConfirmedOntologyMetrics(t *testing.T, db *sql.DB) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_metrics WHERE status = 'confirmed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("compile confirmed %d metrics", n)
	}
}

func TestOntologyCompileModelRunsAfterCommit(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "金额\n10\n10\n")
	store := ontologyTestStore(t)
	var calls atomic.Int32
	var sawCell bool
	var lockErr error
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		calls.Add(1)
		probe, err := sql.Open("sqlite", store.dbPath)
		if err != nil {
			lockErr = err
			return "[]", nil
		}
		defer probe.Close()
		probe.SetMaxOpenConns(1)
		_, _ = probe.Exec(`PRAGMA busy_timeout=2000`)
		if _, err = probe.Exec(`BEGIN IMMEDIATE`); err != nil {
			lockErr = err
			return "[]", nil
		}
		var n int
		if err = probe.QueryRow(`SELECT COUNT(*) FROM kb_cells WHERE normalized_value = '10' OR number_value = 10`).Scan(&n); err != nil {
			lockErr = err
			_, _ = probe.Exec(`ROLLBACK`)
			return "[]", nil
		}
		sawCell = n > 0
		columns, err := readOntologyColumns(probe)
		if err != nil {
			lockErr = err
			_, _ = probe.Exec(`ROLLBACK`)
			return "[]", nil
		}
		if _, err = probe.Exec(`COMMIT`); err != nil {
			lockErr = err
			return "[]", nil
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			if raw == "金额" {
				return "销售额", "金额合计", []string{"营收"}
			}
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, path)
	if calls.Load() == 0 || lockErr != nil || !sawCell {
		t.Fatalf("calls=%d lock=%v sawCell=%v", calls.Load(), lockErr, sawCell)
	}
	var name, status, state string
	if err := store.db.QueryRow(`SELECT t.name, t.status, tb.ontology_state
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_tables tb ON tb.id = b.dataset_id
		WHERE t.name = '销售额'`).Scan(&name, &status, &state); err != nil {
		t.Fatal(err)
	}
	if status != SourceLinkStatusSuggested || state != "draft_ready" {
		t.Fatalf("term status=%s state=%s", status, state)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileKeepsConfirmedDescription(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "备注,金额\n甲,10\n甲,10\n")
	store := ontologyTestStore(t)
	installDescribingModel(t, store)
	importCSVFile(t, store, path)
	var amountTerm string
	if err := store.db.QueryRow(`SELECT t.id FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_columns c ON c.id = b.column_id
		WHERE c.raw_header = '金额'`).Scan(&amountTerm); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE kb_ontology_terms SET status = 'confirmed', description = '人写的说明', origin = 'human' WHERE id = ?`, amountTerm); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, "备注,金额\n甲,11\n乙,10\n")
	importCSVFile(t, store, path)
	var amountDesc, amountStatus, noteDesc, noteStatus string
	if err := store.db.QueryRow(`SELECT t.description, t.status FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_columns c ON c.id = b.column_id WHERE c.raw_header = '金额'`).Scan(&amountDesc, &amountStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT t.description, t.status FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_columns c ON c.id = b.column_id WHERE c.raw_header = '备注'`).Scan(&noteDesc, &noteStatus); err != nil {
		t.Fatal(err)
	}
	if amountDesc != "人写的说明" || amountStatus != SourceLinkStatusConfirmed {
		t.Fatalf("confirmed term = %s %s", amountDesc, amountStatus)
	}
	if noteDesc != "备注-v2" || noteStatus != SourceLinkStatusSuggested {
		t.Fatalf("suggested term = %s %s", noteDesc, noteStatus)
	}
	var terms int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_terms`).Scan(&terms); err != nil || terms != 2 {
		t.Fatalf("terms=%d err=%v", terms, err)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func installDescribingModel(t *testing.T, store *SQLiteStore) {
	t.Helper()
	var generation atomic.Int32
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		round := generation.Add(1)
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, raw + "-v" + itoa(int(round)), nil
		}), nil
	}
}

// itoa: use the package-level helper from image_import.go — a local
// redeclaration would break the test build.

func TestOntologyCompileZeroRowJoinIsAbsent(t *testing.T) {
	restoreOntologyCompileHooks(t)
	if !strings.Contains(ontologyJoinProbeSQL, "table_id") || !strings.Contains(ontologyJoinProbeSQL, "column_id") || !strings.Contains(ontologyJoinProbeSQL, "normalized_column_name") {
		t.Fatal(ontologyJoinProbeSQL)
	}
	dir := t.TempDir()
	customers := filepath.Join(dir, "customers.csv")
	orders := filepath.Join(dir, "orders.csv")
	writeTestFile(t, customers, "客户编号,姓名\n1,甲\n")
	writeTestFile(t, orders, "订单编号,客户编号\n9,8\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, customers)
	importCSVFile(t, store, orders)
	var joins int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_joins`).Scan(&joins); err != nil {
		t.Fatal(err)
	}
	if joins != 0 {
		t.Fatalf("zero-row probe stored %d joins", joins)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileJoinTimeoutLeavesExistingJoin(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	orders := filepath.Join(dir, "orders.csv")
	writeTestFile(t, filepath.Join(dir, "customers.csv"), "客户编号,姓名\n1,甲\n")
	writeTestFile(t, orders, "订单编号,客户编号\n9,8\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, filepath.Join(dir, "customers.csv"))
	importCSVFile(t, store, orders)
	var leftID, leftDS, rightID, rightDS string
	if err := store.db.QueryRow(`SELECT c.id, c.table_id FROM kb_columns c JOIN kb_tables t ON t.id = c.table_id JOIN knowledge_sources s ON s.id = t.source_id
		WHERE c.raw_header = '客户编号' AND s.uri LIKE '%customers.csv'`).Scan(&leftID, &leftDS); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT c.id, c.table_id FROM kb_columns c JOIN kb_tables t ON t.id = c.table_id JOIN knowledge_sources s ON s.id = t.source_id
		WHERE c.raw_header = '客户编号' AND s.uri LIKE '%orders.csv'`).Scan(&rightID, &rightDS); err != nil {
		t.Fatal(err)
	}
	now := formatTime(parseTime("2026-11-30T00:00:00Z"))
	if _, err := store.db.Exec(`INSERT INTO kb_ontology_joins
		(id, left_dataset_id, left_column_id, right_dataset_id, right_column_id, status, broken, created_at, updated_at)
		VALUES ('konj_existing', ?, ?, ?, ?, 'confirmed', 0, ?, ?)`, leftDS, leftID, rightDS, rightID, now, now); err != nil {
		t.Fatal(err)
	}
	ontologyProbeJoin = func(ctx context.Context, db *sql.DB, left, right ontologyJoinSide) (int, error) {
		return 0, context.DeadlineExceeded
	}
	writeTestFile(t, orders, "订单编号,客户编号\n9,7\n")
	importCSVFile(t, store, orders)
	var joins, broken int
	if err := store.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(broken), 0) FROM kb_ontology_joins`).Scan(&joins, &broken); err != nil {
		t.Fatal(err)
	}
	if joins != 1 || broken != 0 {
		t.Fatalf("joins=%d brokenSum=%d", joins, broken)
	}
	var compileErr, state string
	if err := store.db.QueryRow(`SELECT error, (SELECT ontology_state FROM kb_tables WHERE id = kb_ontology_compiles.dataset_id)
		FROM kb_ontology_compiles WHERE dataset_id = ? ORDER BY started_at DESC LIMIT 1`, rightDS).Scan(&compileErr, &state); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compileErr, "join_probe_not_attempted") || state != "draft_ready" {
		t.Fatalf("compile error=%q state=%s", compileErr, state)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileNullsAndSuggestedMetric(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "编号,金额\n1,10\n2,\n3,10\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, path)
	var statsText string
	var rowCount, cellCount int
	var amountID, codeID string
	if err := store.db.QueryRow(`SELECT c.id, c.stats_json, t.row_count FROM kb_columns c JOIN kb_tables t ON t.id = c.table_id WHERE c.raw_header = '金额'`).Scan(&amountID, &statsText, &rowCount); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '编号'`).Scan(&codeID); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_cells WHERE column_id = ?`, amountID).Scan(&cellCount); err != nil {
		t.Fatal(err)
	}
	var stats ontologyStatsDocument
	if err := json.Unmarshal([]byte(statsText), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.N != cellCount || stats.Nulls != rowCount-cellCount || stats.Nulls != 1 || rowCount != 3 {
		t.Fatalf("stats=%+v rowCount=%d cells=%d", stats, rowCount, cellCount)
	}
	var expr, status string
	if err := store.db.QueryRow(`SELECT expr_json, status FROM kb_ontology_metrics WHERE instr(expr_json, ?) > 0`, amountID).Scan(&expr, &status); err != nil {
		t.Fatal(err)
	}
	var parsed OntologyExpr
	if err := json.Unmarshal([]byte(expr), &parsed); err != nil {
		t.Fatal(err)
	}
	if status != SourceLinkStatusSuggested || parsed.Op != "sum" || parsed.Col == nil || parsed.Col.ColumnID != amountID || strings.Contains(expr, "SELECT") {
		t.Fatalf("metric status=%s expr=%s", status, expr)
	}
	var codeMetrics int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_metrics WHERE instr(expr_json, ?) > 0`, codeID).Scan(&codeMetrics); err != nil || codeMetrics != 0 {
		t.Fatalf("key column metrics=%d err=%v", codeMetrics, err)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileSkipsDocumentsAndSwitchOff(t *testing.T) {
	restoreOntologyCompileHooks(t)
	var calls atomic.Int32
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		calls.Add(1)
		return "[]", nil
	}
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "note.md"), "# 笔记\n\n这不是表格。\n")
	store := ontologyTestStore(t)
	if _, err := store.ImportDirectory(context.Background(), DirectoryImportRequest{
		RootPath: dir, IncludeExts: []string{".md"}, DistillMode: DistillModeRules, MaxFileBytes: 1 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	var compiles int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_compiles`).Scan(&compiles); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || compiles != 0 {
		t.Fatalf("document calls=%d compiles=%d", calls.Load(), compiles)
	}
	offDir := t.TempDir()
	offPath := filepath.Join(offDir, "sales.csv")
	writeTestFile(t, offPath, "金额\n10\n")
	off, err := NewSQLiteStore(filepath.Join(offDir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer off.Close()
	importCSVFile(t, off, offPath)
	if calls.Load() != 0 {
		t.Fatalf("switch off called the model %d times", calls.Load())
	}
}

func TestOntologyCompileHeaderFallbackOnModelFailure(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "金额\n10\n10\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		return "not-json", nil
	}
	importCSVFile(t, store, path)
	var name, origin, description, state, status string
	if err := store.db.QueryRow(`SELECT t.name, t.origin, t.description, tb.ontology_state, c.status
		FROM kb_ontology_terms t
		JOIN kb_ontology_term_bindings b ON b.term_id = t.id
		JOIN kb_tables tb ON tb.id = b.dataset_id
		JOIN kb_ontology_compiles c ON c.dataset_id = tb.id
		ORDER BY c.started_at DESC LIMIT 1`).Scan(&name, &origin, &description, &state, &status); err != nil {
		t.Fatal(err)
	}
	if name != "金额" || origin != "header_fallback" || description != "" || state != "draft_failed" || status != "failed" {
		t.Fatalf("fallback name=%s origin=%s desc=%q state=%s status=%s", name, origin, description, state, status)
	}
	writeTestFile(t, path, "金额\n11\n10\n")
	importCSVFile(t, store, path)
	var terms int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_terms`).Scan(&terms); err != nil || terms != 1 {
		t.Fatalf("terms=%d err=%v", terms, err)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileStaleGenerationWritesNothing(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "备注,金额\n甲,10\n甲,10\n")
	store := ontologyTestStore(t)
	installDescribingModel(t, store)
	importCSVFile(t, store, path)
	entered := make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		if calls.Add(1) == 1 {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return "", ctx.Err()
		}
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "second", nil
		}), nil
	}
	sourceID := spreadsheetSourceID(t, store.db)
	done := make(chan struct{})
	go func() {
		store.compileImportedSpreadsheets(context.Background(), []string{sourceID})
		close(done)
	}()
	<-entered
	var inflight int
	if err := store.db.QueryRow(`SELECT MAX(generation) FROM kb_ontology_compiles`).Scan(&inflight); err != nil {
		t.Fatal(err)
	}
	store.compileImportedSpreadsheets(context.Background(), []string{sourceID})
	<-done
	var status string
	var finished sql.NullString
	if err := store.db.QueryRow(`SELECT status, finished_at FROM kb_ontology_compiles WHERE generation = ?`, inflight).Scan(&status, &finished); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || finished.Valid {
		t.Fatalf("stale generation %d status=%s finished=%v", inflight, status, finished.String)
	}
	var ready int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_compiles WHERE generation > ? AND status = 'ready'`, inflight).Scan(&ready); err != nil || ready == 0 {
		t.Fatalf("ready=%d err=%v", ready, err)
	}
	var staleDesc int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_ontology_terms WHERE description <> 'second'`).Scan(&staleDesc); err != nil || staleDesc != 0 {
		t.Fatalf("descriptions not replaced by the current generation: %d err=%v", staleDesc, err)
	}
}

func TestOntologyCompileDisabledColumnKeepsMetricExpr(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "编号,金额\n1,10\n1,10\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, path)
	var amountID, codeID, expr string
	if err := store.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '金额'`).Scan(&amountID); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT id FROM kb_columns WHERE raw_header = '编号'`).Scan(&codeID); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT expr_json FROM kb_ontology_metrics WHERE instr(expr_json, ?) > 0`, amountID).Scan(&expr); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, "编号\n4\n5\n")
	importCSVFile(t, store, path)
	var got string
	var broken int
	if err := store.db.QueryRow(`SELECT expr_json, broken FROM kb_ontology_metrics WHERE instr(expr_json, ?) > 0`, amountID).Scan(&got, &broken); err != nil {
		t.Fatal(err)
	}
	if got != expr || broken != 1 || strings.Contains(got, codeID) {
		t.Fatalf("expr changed or retargeted: broken=%d expr=%s", broken, got)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}

func TestOntologyCompileFormulaMetric(t *testing.T) {
	restoreOntologyCompileHooks(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "金额,税额\n10,3\n10,3\n")
	store := ontologyTestStore(t)
	ontologyCompileComplete = func(ctx context.Context, system, user string) (string, error) {
		columns, err := readOntologyColumns(store.db)
		if err != nil {
			return "", err
		}
		return ontologyReply(columns, func(raw string) (string, string, []string) {
			return raw, "说明", nil
		}), nil
	}
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	if _, err := store.db.Exec(`INSERT INTO document_nodes (id, source_id, type, text) VALUES ('node_formula', ?, 'paragraph', '利润 = 金额 - 税额')`, sourceID); err != nil {
		t.Fatal(err)
	}
	store.compileImportedSpreadsheets(context.Background(), []string{sourceID})
	var expr, status string
	if err := store.db.QueryRow(`SELECT expr_json, status FROM kb_ontology_metrics WHERE name = '利润'`).Scan(&expr, &status); err != nil {
		t.Fatal(err)
	}
	var parsed OntologyExpr
	if err := json.Unmarshal([]byte(expr), &parsed); err != nil {
		t.Fatal(err)
	}
	if status != SourceLinkStatusSuggested || parsed.Op != "sub" || len(parsed.Args) != 2 || parsed.Args[0].Op != "sum" || parsed.Args[1].Op != "sum" || strings.Contains(expr, "SELECT") {
		t.Fatalf("formula metric status=%s expr=%s", status, expr)
	}
	assertNoConfirmedOntologyMetrics(t, store.db)
}
