package knowledge

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"path/filepath"
	"strings"
	"testing"
)

type spreadsheetColumnIdentity struct {
	id      string
	tableID string
	index   int
	name    string
	key     string
	raw     string
	status  string
}

type spreadsheetTableIdentity struct {
	id        string
	sheetName string
	sheetKey  string
	status    string
}

func loadSpreadsheetTables(t *testing.T, db *sql.DB, sourceID string) []spreadsheetTableIdentity {
	t.Helper()
	rows, err := db.Query(`SELECT id, sheet_name, COALESCE(sheet_key, ''), COALESCE(status, '') FROM kb_tables WHERE source_id = ? ORDER BY sheet_name, id`, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make([]spreadsheetTableIdentity, 0)
	for rows.Next() {
		var row spreadsheetTableIdentity
		if err := rows.Scan(&row.id, &row.sheetName, &row.sheetKey, &row.status); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func loadSpreadsheetColumns(t *testing.T, db *sql.DB, sourceID string) []spreadsheetColumnIdentity {
	t.Helper()
	rows, err := db.Query(`SELECT c.id, c.table_id, c.column_index, c.column_name, COALESCE(c.column_key, ''), COALESCE(c.raw_header, ''), COALESCE(c.status, '')
		FROM kb_columns c JOIN kb_tables t ON t.id = c.table_id
		WHERE t.source_id = ? ORDER BY c.column_index, c.id`, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make([]spreadsheetColumnIdentity, 0)
	for rows.Next() {
		var row spreadsheetColumnIdentity
		if err := rows.Scan(&row.id, &row.tableID, &row.index, &row.name, &row.key, &row.raw, &row.status); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func spreadsheetSourceID(t *testing.T, db *sql.DB) string {
	t.Helper()
	var id string
	if err := db.QueryRow(`SELECT id FROM knowledge_sources ORDER BY created_at LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func importCSVFile(t *testing.T, store *SQLiteStore, path string) DirectoryImportResult {
	t.Helper()
	res, err := store.ImportFiles(context.Background(), DirectoryImportRequest{
		RootPath:     filepath.Dir(path),
		IncludeExts:  []string{".csv"},
		DistillMode:  DistillModeRules,
		MaxFileBytes: 1 << 20,
	}, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if res.ImportedFiles != 1 || res.FailedFiles != 0 {
		t.Fatalf("import %s = imported %d failed %d status %s", path, res.ImportedFiles, res.FailedFiles, res.Status)
	}
	return res
}

func importCSVDirectory(t *testing.T, store *SQLiteStore, root string) DirectoryImportResult {
	t.Helper()
	res, err := store.ImportDirectory(context.Background(), DirectoryImportRequest{
		RootPath:     root,
		IncludeExts:  []string{".csv"},
		DistillMode:  DistillModeRules,
		MaxFileBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ImportedFiles != 1 || res.FailedFiles != 0 {
		t.Fatalf("directory import = imported %d failed %d status %s", res.ImportedFiles, res.FailedFiles, res.Status)
	}
	return res
}

func assertSameActiveIdentity(t *testing.T, beforeTables []spreadsheetTableIdentity, beforeCols, afterCols []spreadsheetColumnIdentity) {
	t.Helper()
	if len(beforeTables) != 1 || beforeTables[0].sheetKey == "" {
		t.Fatalf("tables = %#v", beforeTables)
	}
	beforeIDs := map[string]spreadsheetColumnIdentity{}
	for _, col := range beforeCols {
		if col.status != spreadsheetStatusActive {
			continue
		}
		beforeIDs[col.raw] = col
	}
	seen := map[string]bool{}
	for _, col := range afterCols {
		if col.status != spreadsheetStatusActive {
			continue
		}
		prev, ok := beforeIDs[col.raw]
		if !ok {
			t.Fatalf("new active column raw %q id %s", col.raw, col.id)
		}
		seen[col.raw] = true
		if col.id != prev.id || col.key != prev.key || col.tableID != prev.tableID {
			t.Fatalf("column identity changed for raw %q: before %#v after %#v", col.raw, prev, col)
		}
	}
	for raw := range beforeIDs {
		if !seen[raw] {
			t.Fatalf("active column %q disappeared", raw)
		}
	}
}

func TestSpreadsheetIdentityRefreshKeepsIDsViaImportFiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "姓名,金额\n张三,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	beforeTables := loadSpreadsheetTables(t, store.db, sourceID)
	beforeCols := loadSpreadsheetColumns(t, store.db, sourceID)
	var beforeRow, beforeCell string
	if err := store.db.QueryRowContext(ctx, `SELECT id FROM kb_rows WHERE source_id = ?`, sourceID).Scan(&beforeRow); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT id FROM kb_cells WHERE table_id = ? LIMIT 1`, beforeTables[0].id).Scan(&beforeCell); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, path, "姓名,金额\n张三,99\n")
	importCSVFile(t, store, path)
	afterTables := loadSpreadsheetTables(t, store.db, sourceID)
	afterCols := loadSpreadsheetColumns(t, store.db, sourceID)
	if len(afterTables) != 1 || afterTables[0].id != beforeTables[0].id || afterTables[0].sheetKey != beforeTables[0].sheetKey || afterTables[0].status != spreadsheetStatusActive {
		t.Fatalf("table identity = %#v, want %#v", afterTables, beforeTables)
	}
	assertSameActiveIdentity(t, beforeTables, beforeCols, afterCols)
	var rowText, rowID string
	if err := store.db.QueryRowContext(ctx, `SELECT id, row_text FROM kb_rows WHERE source_id = ?`, sourceID).Scan(&rowID, &rowText); err != nil {
		t.Fatal(err)
	}
	if rowID == beforeRow || !strings.Contains(rowText, "99") {
		t.Fatalf("row was not rewritten: id %s text %q (old %s)", rowID, rowText, beforeRow)
	}
	var survived int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_cells WHERE id = ?`, beforeCell).Scan(&survived); err != nil {
		t.Fatal(err)
	}
	if survived != 0 {
		t.Fatalf("old cell %s survived refresh", beforeCell)
	}
	var amount string
	if err := store.db.QueryRowContext(ctx, `SELECT normalized_value FROM kb_cells WHERE table_id = ? AND normalized_column_name = ?`, afterTables[0].id, "金额").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	if amount != "99" {
		t.Fatalf("amount cell = %q", amount)
	}
}

func TestSpreadsheetIdentityRefreshKeepsIDsViaImportDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sales.csv")
	writeTestFile(t, path, "姓名,金额\n张三,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	importCSVDirectory(t, store, dir)
	sourceID := spreadsheetSourceID(t, store.db)
	beforeTables := loadSpreadsheetTables(t, store.db, sourceID)
	beforeCols := loadSpreadsheetColumns(t, store.db, sourceID)
	writeTestFile(t, path, "姓名,金额\n张三,42\n")
	importCSVDirectory(t, store, dir)
	afterTables := loadSpreadsheetTables(t, store.db, sourceID)
	afterCols := loadSpreadsheetColumns(t, store.db, sourceID)
	if len(afterTables) != 1 || afterTables[0].id != beforeTables[0].id || afterTables[0].sheetKey != beforeTables[0].sheetKey {
		t.Fatalf("directory refresh table = %#v want %#v", afterTables, beforeTables)
	}
	assertSameActiveIdentity(t, beforeTables, beforeCols, afterCols)
	var amount string
	if err := store.db.QueryRow(`SELECT normalized_value FROM kb_cells WHERE normalized_column_name = ?`, "金额").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	if amount != "42" {
		t.Fatalf("amount = %q", amount)
	}
}

func TestSpreadsheetIdentityHeaderSwapFollowsRawHeader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap.csv")
	writeTestFile(t, path, "销售-1,销售_1\n1,2\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	before := loadSpreadsheetColumns(t, store.db, sourceID)
	byRaw := map[string]spreadsheetColumnIdentity{}
	for _, col := range before {
		byRaw[col.raw] = col
	}
	left, right := byRaw["销售-1"], byRaw["销售_1"]
	if left.name != "销售-1" || left.key != "销售_1" || right.raw != "销售_1" || right.name != "销售_1 2" || right.key != "销售_1_2" {
		t.Fatalf("first import columns = %#v", before)
	}
	writeTestFile(t, path, "销售_1,销售-1\n8,9\n")
	importCSVFile(t, store, path)
	after := loadSpreadsheetColumns(t, store.db, sourceID)
	if len(after) != 2 {
		t.Fatalf("columns after swap = %#v", after)
	}
	got := map[string]spreadsheetColumnIdentity{}
	for _, col := range after {
		got[col.raw] = col
	}
	if got["销售-1"].id != left.id || got["销售-1"].key != "销售_1" || got["销售-1"].name != "销售-1 2" {
		t.Fatalf("销售-1 identity = %#v", got["销售-1"])
	}
	if got["销售_1"].id != right.id || got["销售_1"].key != "销售_1_2" || got["销售_1"].name != "销售_1" {
		t.Fatalf("销售_1 identity = %#v", got["销售_1"])
	}
	var value string
	if err := store.db.QueryRow(`SELECT normalized_value FROM kb_cells WHERE column_id = ?`, right.id).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "8" {
		t.Fatalf("swapped raw 销售_1 value = %q, want 8", value)
	}
}

func TestSpreadsheetIdentityRemovedColumnStaysDisabled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "drop.csv")
	writeTestFile(t, path, "姓名,部门,金额\n张三,法务,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	before := loadSpreadsheetColumns(t, store.db, sourceID)
	var dropped spreadsheetColumnIdentity
	for _, col := range before {
		if col.raw == "部门" {
			dropped = col
		}
	}
	if dropped.id == "" {
		t.Fatalf("missing 部门 in %#v", before)
	}
	writeTestFile(t, path, "姓名,金额\n张三,11\n")
	importCSVFile(t, store, path)
	after := loadSpreadsheetColumns(t, store.db, sourceID)
	var found spreadsheetColumnIdentity
	for _, col := range after {
		if col.id == dropped.id {
			found = col
		}
		if col.raw == "部门" && col.id != dropped.id {
			t.Fatalf("部门 was retargeted to %#v", col)
		}
	}
	if found.status != spreadsheetStatusDisabled || found.key != dropped.key || found.raw != "部门" {
		t.Fatalf("disabled column = %#v", found)
	}
	var cells int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_cells WHERE column_id = ?`, dropped.id).Scan(&cells); err != nil {
		t.Fatal(err)
	}
	if cells != 0 {
		t.Fatalf("disabled column still has %d cells", cells)
	}
	for _, col := range before {
		if col.raw == "部门" {
			continue
		}
		kept := false
		for _, next := range after {
			if next.id == col.id && next.status == spreadsheetStatusActive && next.key == col.key {
				kept = true
			}
		}
		if !kept {
			t.Fatalf("column %s was not kept: %#v", col.raw, after)
		}
	}
}

func TestSpreadsheetIdentityFileRefreshKeepsIDs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "refresh.csv")
	writeTestFile(t, path, "姓名,金额\n张三,10\n")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	importCSVFile(t, store, path)
	sourceID := spreadsheetSourceID(t, store.db)
	beforeTables := loadSpreadsheetTables(t, store.db, sourceID)
	beforeCols := loadSpreadsheetColumns(t, store.db, sourceID)
	source, err := store.GetSource(ctx, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	nextPath := filepath.Join(dir, "refresh-next.csv")
	writeTestFile(t, nextPath, "姓名,金额\n张三,77\n")
	if _, err := store.replaceSourceDerivedRowsWithSpreadsheet(ctx, source, nil, false, "refresh", nextPath); err != nil {
		t.Fatal(err)
	}
	afterTables := loadSpreadsheetTables(t, store.db, sourceID)
	afterCols := loadSpreadsheetColumns(t, store.db, sourceID)
	if afterTables[0].id != beforeTables[0].id || afterTables[0].sheetKey != beforeTables[0].sheetKey {
		t.Fatalf("file refresh table %#v want %#v", afterTables, beforeTables)
	}
	assertSameActiveIdentity(t, beforeTables, beforeCols, afterCols)
	var amount string
	if err := store.db.QueryRow(`SELECT normalized_value FROM kb_cells WHERE column_id = ?`, beforeCols[1].id).Scan(&amount); err != nil {
		t.Fatal(err)
	}
	if amount != "77" {
		t.Fatalf("refreshed amount = %q", amount)
	}
}

func TestSpreadsheetIdentityMarkdownReplaceAndDeleteSourceClearRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	md := filepath.Join(dir, "note.md")
	writeTestFile(t, md, "第一版正文，刷新后不应留下。")
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	res, err := store.ImportFiles(ctx, DirectoryImportRequest{
		RootPath: dir, IncludeExts: []string{".md"}, DistillMode: DistillModeRules, MaxFileBytes: 1 << 20,
	}, []string{md})
	if err != nil || res.ImportedFiles != 1 {
		t.Fatalf("markdown import %#v %v", res, err)
	}
	writeTestFile(t, md, "第二版正文，只保留这一段。")
	res, err = store.ImportFiles(ctx, DirectoryImportRequest{
		RootPath: dir, IncludeExts: []string{".md"}, DistillMode: DistillModeRules, MaxFileBytes: 1 << 20,
	}, []string{md})
	if err != nil || res.ImportedFiles != 1 {
		t.Fatalf("markdown replace %#v %v", res, err)
	}
	var oldText int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM document_nodes WHERE text LIKE '%第一版正文%'`).Scan(&oldText); err != nil {
		t.Fatal(err)
	}
	if oldText != 0 {
		t.Fatalf("markdown replace left %d old nodes", oldText)
	}
	var tables int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_tables`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("markdown replace left %d tables", tables)
	}

	csvPath := filepath.Join(dir, "gone.csv")
	writeTestFile(t, csvPath, "姓名,金额\n张三,10\n")
	importCSVFile(t, store, csvPath)
	sourceID := ""
	if err := store.db.QueryRow(`SELECT id FROM knowledge_sources WHERE kind = ?`, SourceKindCSV).Scan(&sourceID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSource(ctx, sourceID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"kb_tables", "kb_columns", "kb_rows", "kb_cells", "knowledge_sources"} {
		var n int
		q := `SELECT COUNT(*) FROM ` + table
		if table != "knowledge_sources" {
			// markdown source remains; spreadsheet rows must be gone
		}
		if table == "knowledge_sources" {
			if err := store.db.QueryRow(`SELECT COUNT(*) FROM knowledge_sources WHERE id = ?`, sourceID).Scan(&n); err != nil {
				t.Fatal(err)
			}
		} else if err := store.db.QueryRow(q + ` WHERE 1=1`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if table == "knowledge_sources" && n != 0 {
			t.Fatalf("deleted source still present")
		}
		if table != "knowledge_sources" && n != 0 {
			t.Fatalf("%s still has %d rows after DeleteSource", table, n)
		}
	}
}

func TestSpreadsheetIdentityBackfillDoesNotRewriteCells(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := formatTime(parseTime("2026-11-30T00:00:00Z"))
	if _, err := store.db.ExecContext(ctx, `INSERT INTO knowledge_sources
		(id, kind, uri, canonical_uri, title, fetched_at, content_hash, status, created_at, updated_at)
		VALUES ('src_backfill', 'csv', 'mem://backfill', 'mem://backfill', 'backfill', ?, 'h', 'parsed', ?, ?)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	// Same created_at. The lexicographically later sheet has the smaller id,
	// so an id sort would freeze the suffix the other way. sheet_key stays
	// NULL so the unique index does not treat the two blanks as one key.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_tables
		(id, source_id, sheet_name, row_count, column_count, created_at, updated_at)
		VALUES ('ktbl_1_a', 'src_backfill', '销售_1', 1, 1, ?, ?),
		       ('ktbl_9_b', 'src_backfill', '销售-1', 1, 1, ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_columns
		(id, table_id, column_index, column_name, normalized_name, value_type, created_at, updated_at)
		VALUES ('kcol_backfill', 'ktbl_9_b', 1, '销售_1 2', '销售_1_2', 'number', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_rows
		(id, table_id, source_id, row_index, row_text, created_at, updated_at)
		VALUES ('krow_backfill', 'ktbl_9_b', 'src_backfill', 2, 'keep', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO kb_cells
		(id, row_id, table_id, column_id, column_name, normalized_column_name, raw_value, normalized_value, value_type, created_at, updated_at)
		VALUES ('kcell_backfill', 'krow_backfill', 'ktbl_9_b', 'kcol_backfill', '销售_1 2', 'old_norm', '3', '3', 'number', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	var beforeCells int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_cells`).Scan(&beforeCells); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)
	if err := ensureSpreadsheetIdentitySchema(ctx, store.db); err != nil {
		t.Fatal(err)
	}
	log.SetOutput(prev)
	if !strings.Contains(logs.String(), "cannot recover workbook order") || !strings.Contains(logs.String(), "src_backfill") {
		t.Fatalf("backfill log = %q", logs.String())
	}
	tables := loadSpreadsheetTables(t, store.db, "src_backfill")
	keys := map[string]string{}
	for _, table := range tables {
		keys[table.sheetName] = table.sheetKey
	}
	if keys["销售-1"] != "销售_1" || keys["销售_1"] != "销售_1_2" {
		t.Fatalf("sheet keys followed id order: %#v", keys)
	}
	var columnKey, rawHeader, cellNorm string
	var cells int
	if err := store.db.QueryRow(`SELECT column_key, raw_header FROM kb_columns WHERE id = 'kcol_backfill'`).Scan(&columnKey, &rawHeader); err != nil {
		t.Fatal(err)
	}
	if columnKey != "销售_1_2" || rawHeader != "销售_1 2" {
		t.Fatalf("column backfill key=%q raw=%q", columnKey, rawHeader)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*), normalized_column_name FROM kb_cells WHERE id = 'kcell_backfill'`).Scan(&cells, &cellNorm); err != nil {
		t.Fatal(err)
	}
	if cells != 1 || cellNorm != "old_norm" || beforeCells != 1 {
		t.Fatalf("cells rewritten: count %d before %d norm %q", cells, beforeCells, cellNorm)
	}
}

func TestSpreadsheetIdentityDuplicateRawHeaderTieBreak(t *testing.T) {
	t.Run("same order keeps both ids", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "dup.csv")
		writeTestFile(t, path, "金额,金额\n10,20\n")
		store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		importCSVFile(t, store, path)
		sourceID := spreadsheetSourceID(t, store.db)
		before := activeColumnsByIndex(t, loadSpreadsheetColumns(t, store.db, sourceID))
		if len(before) != 2 || before[0].raw != "金额" || before[1].raw != "金额" || before[0].id == before[1].id {
			t.Fatalf("first import = %#v", before)
		}
		if before[0].key == before[1].key || before[0].name == before[1].name {
			t.Fatalf("duplicate headers did not freeze distinct keys: %#v", before)
		}
		writeTestFile(t, path, "金额,金额\n30,40\n")
		importCSVFile(t, store, path)
		after := activeColumnsByIndex(t, loadSpreadsheetColumns(t, store.db, sourceID))
		if len(after) != 2 || after[0].id != before[0].id || after[1].id != before[1].id {
			t.Fatalf("tie-break changed ids: before %#v after %#v", before, after)
		}
		if after[0].key != before[0].key || after[1].key != before[1].key || after[0].raw != "金额" || after[1].raw != "金额" {
			t.Fatalf("frozen identity changed: %#v", after)
		}
		if cellValue(t, store.db, before[0].id) != "30" || cellValue(t, store.db, before[1].id) != "40" {
			t.Fatalf("values did not stay on the indexed columns: %q %q", cellValue(t, store.db, before[0].id), cellValue(t, store.db, before[1].id))
		}
	})

	t.Run("missing index allocates a new id", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "dup.csv")
		writeTestFile(t, path, "金额,金额\n10,20\n")
		store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		importCSVFile(t, store, path)
		sourceID := spreadsheetSourceID(t, store.db)
		before := activeColumnsByIndex(t, loadSpreadsheetColumns(t, store.db, sourceID))
		if len(before) != 2 {
			t.Fatalf("first import = %#v", before)
		}
		writeTestFile(t, path, "备注,说明,金额\n1,2,77\n")
		importCSVFile(t, store, path)
		after := loadSpreadsheetColumns(t, store.db, sourceID)
		oldByID := map[string]spreadsheetColumnIdentity{}
		var fresh []spreadsheetColumnIdentity
		for _, col := range after {
			if col.id == before[0].id || col.id == before[1].id {
				oldByID[col.id] = col
				continue
			}
			if col.status == spreadsheetStatusActive {
				fresh = append(fresh, col)
			}
		}
		if len(oldByID) != 2 || len(fresh) != 3 {
			t.Fatalf("old %#v fresh %#v all %#v", oldByID, fresh, after)
		}
		for _, prev := range before {
			got := oldByID[prev.id]
			if got.status != spreadsheetStatusDisabled || got.key != prev.key || got.raw != prev.raw {
				t.Fatalf("unmatched column = %#v", got)
			}
			var cells int
			if err := store.db.QueryRow(`SELECT COUNT(*) FROM kb_cells WHERE column_id = ?`, prev.id).Scan(&cells); err != nil {
				t.Fatal(err)
			}
			if cells != 0 {
				t.Fatalf("disabled column %s still has %d cells", prev.id, cells)
			}
		}
		var amount spreadsheetColumnIdentity
		for _, col := range fresh {
			if col.raw == "金额" {
				amount = col
			}
			if col.id == before[0].id || col.id == before[1].id || col.key == before[0].key || col.key == before[1].key {
				t.Fatalf("new column reused an old identity: %#v", col)
			}
		}
		if amount.id == "" || cellValue(t, store.db, amount.id) != "77" {
			t.Fatalf("new amount column = %#v", amount)
		}
	})

	t.Run("unique header ignores index", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "unique.csv")
		writeTestFile(t, path, "姓名,金额\n甲,10\n")
		store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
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
		if _, err := store.db.Exec(`UPDATE kb_columns SET column_index = 9 WHERE id = ?`, amount.id); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, "姓名,金额\n甲,55\n")
		importCSVFile(t, store, path)
		var got spreadsheetColumnIdentity
		for _, col := range loadSpreadsheetColumns(t, store.db, sourceID) {
			if col.raw == "金额" && col.status == spreadsheetStatusActive {
				got = col
			}
		}
		if got.id != amount.id || got.key != amount.key || got.index != 2 || cellValue(t, store.db, amount.id) != "55" {
			t.Fatalf("unique header was reallocated: before %#v after %#v", amount, got)
		}
	})

	t.Run("shared index allocates a new id", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "dup.csv")
		writeTestFile(t, path, "金额,金额\n10,20\n")
		store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		importCSVFile(t, store, path)
		sourceID := spreadsheetSourceID(t, store.db)
		before := activeColumnsByIndex(t, loadSpreadsheetColumns(t, store.db, sourceID))
		if len(before) != 2 {
			t.Fatalf("first import = %#v", before)
		}
		if _, err := store.db.Exec(`UPDATE kb_columns SET column_index = 1 WHERE table_id = ?`, before[0].tableID); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, "金额\n77\n")
		importCSVFile(t, store, path)
		after := loadSpreadsheetColumns(t, store.db, sourceID)
		var active spreadsheetColumnIdentity
		disabled := 0
		for _, col := range after {
			if col.id == before[0].id || col.id == before[1].id {
				if col.status != spreadsheetStatusDisabled || col.key == "" {
					t.Fatalf("ambiguous old column = %#v", col)
				}
				disabled++
				continue
			}
			if col.status == spreadsheetStatusActive {
				active = col
			}
		}
		if disabled != 2 || active.id == "" || active.raw != "金额" || active.key == before[0].key || active.key == before[1].key {
			t.Fatalf("shared index reused a column: disabled %d active %#v all %#v", disabled, active, after)
		}
		if cellValue(t, store.db, active.id) != "77" {
			t.Fatalf("new column value = %q", cellValue(t, store.db, active.id))
		}
	})
}

func activeColumnsByIndex(t *testing.T, cols []spreadsheetColumnIdentity) []spreadsheetColumnIdentity {
	t.Helper()
	out := make([]spreadsheetColumnIdentity, 0, len(cols))
	for _, col := range cols {
		if col.status == spreadsheetStatusActive {
			out = append(out, col)
		}
	}
	return out
}

func cellValue(t *testing.T, db *sql.DB, columnID string) string {
	t.Helper()
	var value string
	if err := db.QueryRow(`SELECT normalized_value FROM kb_cells WHERE column_id = ?`, columnID).Scan(&value); err != nil {
		t.Fatalf("cell %s: %v", columnID, err)
	}
	return value
}

func TestSpreadsheetIdentityCollidingSheetNamesGetDistinctKeys(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	source := Source{ID: "src_sheets", Kind: SourceKindCSV, URI: "mem://sheets", Title: "sheets", Status: StatusParsed}
	prepared := &spreadsheetPreparedImport{sheets: []spreadsheetPreparedSheet{
		{sheetName: "销售-1", headers: []string{"金额"}, rawHeaders: []string{"金额"}, columnKeys: []string{"金额"}, normalizedNames: []string{"金额"}, valueTypes: []string{"number"}},
		{sheetName: "销售_1", headers: []string{"金额"}, rawHeaders: []string{"金额"}, columnKeys: []string{"金额"}, normalizedNames: []string{"金额"}, valueTypes: []string{"number"}},
	}}
	if _, err := writePreparedSpreadsheet(ctx, tx, source, prepared, nil); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tables := loadSpreadsheetTables(t, store.db, source.ID)
	if len(tables) != 2 || tables[0].sheetKey == tables[1].sheetKey || tables[0].sheetKey == "" {
		t.Fatalf("sheet keys = %#v", tables)
	}
}
