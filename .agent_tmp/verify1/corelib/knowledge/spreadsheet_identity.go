package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	spreadsheetStatusActive   = "active"
	spreadsheetStatusDisabled = "disabled"
)

func deleteSpreadsheetValueRows(ctx context.Context, tx *sql.Tx, sourceID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_cells WHERE table_id IN (SELECT id FROM kb_tables WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_rows WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	return nil
}

func freezeColumnKeys(rawHeaders, displayHeaders []string) []string {
	keys := make([]string, len(displayHeaders))
	used := map[string]struct{}{}
	for i := range displayHeaders {
		raw := ""
		if i < len(rawHeaders) {
			raw = rawHeaders[i]
		}
		base := normalizeSpreadsheetColumnName(raw)
		if base == "" {
			base = normalizeSpreadsheetColumnName(displayHeaders[i])
		}
		if base == "" {
			base = "column"
		}
		keys[i] = takeIdentityKey(base, used)
	}
	return keys
}

func takeIdentityKey(base string, used map[string]struct{}) string {
	if _, ok := used[base]; !ok {
		used[base] = struct{}{}
		return base
	}
	for n := 2; ; n++ {
		key := fmt.Sprintf("%s_%d", base, n)
		if _, ok := used[key]; !ok {
			used[key] = struct{}{}
			return key
		}
	}
}

type storedSheet struct {
	id        string
	sheetName string
	sheetKey  string
	createdAt string
}

type storedColumn struct {
	id          string
	columnIndex int
	columnKey   string
	rawHeader   string
	status      string
}

// alignSpreadsheetIdentity drops row and cell values for a spreadsheet source
// and reuses kb_tables / kb_columns ids for headers that are still present.
// prepared is updated in place with the surviving ids and frozen keys.
func alignSpreadsheetIdentity(ctx context.Context, tx *sql.Tx, sourceID string, prepared *spreadsheetPreparedImport) error {
	if prepared == nil {
		return nil
	}
	if err := deleteSourceDerivedValues(ctx, tx, sourceID); err != nil {
		return err
	}
	tables, err := loadStoredSheets(ctx, tx, sourceID)
	if err != nil {
		return err
	}
	usedSheet := map[string]bool{}
	occupiedSheetKeys := map[string]struct{}{}
	for _, table := range tables {
		if table.sheetKey != "" {
			occupiedSheetKeys[table.sheetKey] = struct{}{}
		}
	}
	now := formatTime(time.Now().UTC())
	matched := map[string]bool{}
	for i := range prepared.sheets {
		sheet := &prepared.sheets[i]
		var found *storedSheet
		for ti := range tables {
			table := &tables[ti]
			if usedSheet[table.id] {
				continue
			}
			if table.sheetName == sheet.sheetName {
				found = table
				break
			}
		}
		if found == nil {
			base := normalizeSpreadsheetColumnName(sheet.sheetName)
			if base == "" {
				base = "sheet"
			}
			sheet.sheetKey = takeIdentityKey(base, occupiedSheetKeys)
			sheet.tableID = ""
			if err := assignNewColumnKeys(sheet, nil); err != nil {
				return err
			}
			continue
		}
		usedSheet[found.id] = true
		matched[found.id] = true
		sheet.tableID = found.id
		sheet.sheetKey = found.sheetKey
		if sheet.sheetKey == "" {
			base := normalizeSpreadsheetColumnName(sheet.sheetName)
			if base == "" {
				base = "sheet"
			}
			sheet.sheetKey = takeIdentityKey(base, occupiedSheetKeys)
		}
		columns, err := loadStoredColumns(ctx, tx, found.id)
		if err != nil {
			return err
		}
		if err := alignSheetColumns(ctx, tx, sheet, columns, now); err != nil {
			return err
		}
	}
	for _, table := range tables {
		if matched[table.id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE kb_tables SET status = ?, updated_at = ? WHERE id = ?`, spreadsheetStatusDisabled, now, table.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE kb_columns SET status = ?, updated_at = ? WHERE table_id = ?`, spreadsheetStatusDisabled, now, table.id); err != nil {
			return err
		}
	}
	return markDisabledColumnBindingsBroken(ctx, tx, sourceID)
}

// markDisabledColumnBindingsBroken flags ontology rows that still point at a
// disabled column. The ontology tables are optional; a store that has not
// created them leaves this as a no-op. Bindings are not retargeted.
func markDisabledColumnBindingsBroken(ctx context.Context, tx *sql.Tx, sourceID string) error {
	var bindings int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'kb_ontology_term_bindings'`).Scan(&bindings); err != nil || bindings == 0 {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.id FROM kb_columns c
		JOIN kb_tables t ON t.id = c.table_id
		WHERE t.source_id = ? AND c.status = ?`, sourceID, spreadsheetStatusDisabled)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_term_bindings SET broken = 1 WHERE column_id = ?`, id); err != nil {
			return err
		}
	}
	var metrics int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'kb_ontology_metrics'`).Scan(&metrics); err != nil || metrics == 0 {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_metrics SET broken = 1, broken_reason = 'column_disabled' WHERE instr(expr_json, ?) > 0`, id); err != nil {
			return err
		}
	}
	var joins int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'kb_ontology_joins'`).Scan(&joins); err != nil || joins == 0 {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE kb_ontology_joins SET broken = 1, updated_at = ? WHERE left_column_id = ? OR right_column_id = ?`, formatTime(time.Now().UTC()), id, id); err != nil {
			return err
		}
	}
	return nil
}

func assignNewColumnKeys(sheet *spreadsheetPreparedSheet, existing []storedColumn) error {
	used := map[string]struct{}{}
	for _, column := range existing {
		if column.columnKey != "" {
			used[column.columnKey] = struct{}{}
		}
	}
	if len(sheet.columnKeys) != len(sheet.headers) {
		sheet.columnKeys = freezeColumnKeys(sheet.rawHeaders, sheet.headers)
	}
	sheet.columnIDs = make([]string, len(sheet.headers))
	for i := range sheet.headers {
		raw := ""
		if i < len(sheet.rawHeaders) {
			raw = sheet.rawHeaders[i]
		}
		base := normalizeSpreadsheetColumnName(raw)
		if base == "" && i < len(sheet.headers) {
			base = normalizeSpreadsheetColumnName(sheet.headers[i])
		}
		if base == "" {
			base = "column"
		}
		sheet.columnKeys[i] = takeIdentityKey(base, used)
		if i < len(sheet.normalizedNames) {
			sheet.normalizedNames[i] = sheet.columnKeys[i]
		}
	}
	return nil
}

func alignSheetColumns(ctx context.Context, tx *sql.Tx, sheet *spreadsheetPreparedSheet, columns []storedColumn, now string) error {
	used := map[string]bool{}
	occupied := map[string]struct{}{}
	for _, column := range columns {
		if column.columnKey != "" {
			occupied[column.columnKey] = struct{}{}
		}
	}
	if len(sheet.columnKeys) != len(sheet.headers) {
		sheet.columnKeys = make([]string, len(sheet.headers))
	}
	sheet.columnIDs = make([]string, len(sheet.headers))
	for i := range sheet.headers {
		raw := ""
		if i < len(sheet.rawHeaders) {
			raw = sheet.rawHeaders[i]
		}
		candidates := make([]storedColumn, 0, 2)
		for _, column := range columns {
			if used[column.id] {
				continue
			}
			if column.rawHeader == raw {
				candidates = append(candidates, column)
			}
		}
		var chosen *storedColumn
		if len(candidates) == 1 {
			chosen = &candidates[0]
		} else if len(candidates) > 1 {
			indexHits := make([]storedColumn, 0, 1)
			for _, column := range candidates {
				if column.columnIndex == i+1 {
					indexHits = append(indexHits, column)
				}
			}
			if len(indexHits) == 1 {
				chosen = &indexHits[0]
			}
		}
		if chosen == nil {
			base := normalizeSpreadsheetColumnName(raw)
			if base == "" {
				base = normalizeSpreadsheetColumnName(sheet.headers[i])
			}
			if base == "" {
				base = "column"
			}
			sheet.columnKeys[i] = takeIdentityKey(base, occupied)
			sheet.columnIDs[i] = ""
			if i < len(sheet.normalizedNames) {
				sheet.normalizedNames[i] = sheet.columnKeys[i]
			}
			continue
		}
		used[chosen.id] = true
		sheet.columnIDs[i] = chosen.id
		sheet.columnKeys[i] = chosen.columnKey
		if sheet.columnKeys[i] == "" {
			sheet.columnKeys[i] = takeIdentityKey(normalizeSpreadsheetColumnName(raw), occupied)
		} else {
			occupied[sheet.columnKeys[i]] = struct{}{}
		}
		if i < len(sheet.normalizedNames) {
			sheet.normalizedNames[i] = sheet.columnKeys[i]
		}
	}
	for _, column := range columns {
		if used[column.id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE kb_columns SET status = ?, updated_at = ? WHERE id = ?`, spreadsheetStatusDisabled, now, column.id); err != nil {
			return err
		}
	}
	return nil
}

func loadStoredSheets(ctx context.Context, tx *sql.Tx, sourceID string) ([]storedSheet, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, sheet_name, COALESCE(sheet_key, ''), created_at FROM kb_tables WHERE source_id = ?`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]storedSheet, 0)
	for rows.Next() {
		var sheet storedSheet
		if err := rows.Scan(&sheet.id, &sheet.sheetName, &sheet.sheetKey, &sheet.createdAt); err != nil {
			return nil, err
		}
		out = append(out, sheet)
	}
	return out, rows.Err()
}

func loadStoredColumns(ctx context.Context, tx *sql.Tx, tableID string) ([]storedColumn, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, column_index, COALESCE(column_key, ''), COALESCE(raw_header, ''), COALESCE(status, 'active') FROM kb_columns WHERE table_id = ?`, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]storedColumn, 0)
	for rows.Next() {
		var column storedColumn
		if err := rows.Scan(&column.id, &column.columnIndex, &column.columnKey, &column.rawHeader, &column.status); err != nil {
			return nil, err
		}
		out = append(out, column)
	}
	return out, rows.Err()
}

func ensureSpreadsheetIdentitySchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	exists, err := tableExists(ctx, db, "kb_tables")
	if err != nil || !exists {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_tables", "sheet_key", `ALTER TABLE kb_tables ADD COLUMN sheet_key TEXT`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_tables", "status", `ALTER TABLE kb_tables ADD COLUMN status TEXT NOT NULL DEFAULT 'active'`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_tables", "ontology_state", `ALTER TABLE kb_tables ADD COLUMN ontology_state TEXT NOT NULL DEFAULT 'data_ready'`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_columns", "column_key", `ALTER TABLE kb_columns ADD COLUMN column_key TEXT`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_columns", "raw_header", `ALTER TABLE kb_columns ADD COLUMN raw_header TEXT`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, db, "kb_columns", "status", `ALTER TABLE kb_columns ADD COLUMN status TEXT NOT NULL DEFAULT 'active'`); err != nil {
		return err
	}
	if err := backfillSpreadsheetIdentity(ctx, db); err != nil {
		return err
	}
	// CREATE INDEX takes the schema write lock even when the index already
	// exists. Probe first so a plain open does not block behind an import
	// transaction the way the sibling maintenance steps avoid writes.
	if ok, err := indexExists(ctx, db, "idx_kb_tables_source_sheet_key"); err != nil {
		return err
	} else if !ok {
		if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_kb_tables_source_sheet_key ON kb_tables(source_id, sheet_key)`); err != nil {
			return fmt.Errorf("knowledge spreadsheet sheet key index: %w", err)
		}
	}
	if ok, err := indexExists(ctx, db, "idx_kb_columns_table_column_key"); err != nil {
		return err
	} else if !ok {
		if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_kb_columns_table_column_key ON kb_columns(table_id, column_key)`); err != nil {
			return fmt.Errorf("knowledge spreadsheet column key index: %w", err)
		}
	}
	return nil
}

func indexExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&count); err != nil {
		return false, fmt.Errorf("knowledge sqlite inspect index %q: %w", name, err)
	}
	return count > 0, nil
}

func addColumnIfMissing(ctx context.Context, db *sql.DB, table, column, stmt string) error {
	ok, err := tableColumnExists(ctx, db, table, column)
	if err != nil || ok {
		return err
	}
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("knowledge add %s.%s: %w", table, column, err)
	}
	return nil
}

func tableColumnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('`+table+`')`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func backfillSpreadsheetIdentity(ctx context.Context, db *sql.DB) error {
	type sheetRow struct {
		id, sourceID, sheetName, createdAt string
	}
	rows, err := db.QueryContext(ctx, `SELECT id, source_id, sheet_name, created_at FROM kb_tables WHERE sheet_key IS NULL OR sheet_key = ''`)
	if err != nil {
		return err
	}
	pending := make([]sheetRow, 0)
	for rows.Next() {
		var row sheetRow
		if err := rows.Scan(&row.id, &row.sourceID, &row.sheetName, &row.createdAt); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	bySource := map[string][]sheetRow{}
	for _, row := range pending {
		bySource[row.sourceID] = append(bySource[row.sourceID], row)
	}
	for sourceID, group := range bySource {
		occupied := map[string]struct{}{}
		existing, err := db.QueryContext(ctx, `SELECT sheet_key FROM kb_tables WHERE source_id = ? AND sheet_key IS NOT NULL AND sheet_key != ''`, sourceID)
		if err != nil {
			return err
		}
		for existing.Next() {
			var key string
			if err := existing.Scan(&key); err != nil {
				existing.Close()
				return err
			}
			occupied[key] = struct{}{}
		}
		existing.Close()
		sort.SliceStable(group, func(i, j int) bool {
			ti, tj := parseTime(group[i].createdAt), parseTime(group[j].createdAt)
			if !ti.Equal(tj) && !ti.IsZero() && !tj.IsZero() {
				return ti.Before(tj)
			}
			if group[i].createdAt == group[j].createdAt {
				return group[i].sheetName < group[j].sheetName
			}
			ni, iok := idNanos(group[i].id)
			nj, jok := idNanos(group[j].id)
			if iok && jok && ni != nj {
				return ni < nj
			}
			return group[i].sheetName < group[j].sheetName
		})
		sameStamp := len(group) > 1
		for i := 1; i < len(group); i++ {
			if group[i].createdAt != group[0].createdAt {
				sameStamp = false
				break
			}
		}
		if sameStamp && len(group) > 1 {
			log.Printf("[knowledge-spreadsheet] sheet order for source %s cannot recover workbook order; freezing sheet_key by sheet_name", sourceID)
		}
		for _, row := range group {
			base := normalizeSpreadsheetColumnName(row.sheetName)
			if base == "" {
				base = "sheet"
			}
			key := takeIdentityKey(base, occupied)
			if _, err := db.ExecContext(ctx, `UPDATE kb_tables SET sheet_key = ? WHERE id = ?`, key, row.id); err != nil {
				return err
			}
		}
	}
	colRows, err := db.QueryContext(ctx, `SELECT id, table_id, column_index, column_name, normalized_name FROM kb_columns WHERE column_key IS NULL OR column_key = '' OR raw_header IS NULL ORDER BY table_id, column_index, created_at, id`)
	if err != nil {
		return err
	}
	type colRow struct {
		id, tableID, name, normalized string
		index                         int
	}
	cols := make([]colRow, 0)
	for colRows.Next() {
		var row colRow
		if err := colRows.Scan(&row.id, &row.tableID, &row.index, &row.name, &row.normalized); err != nil {
			colRows.Close()
			return err
		}
		cols = append(cols, row)
	}
	if err := colRows.Err(); err != nil {
		colRows.Close()
		return err
	}
	colRows.Close()
	usedByTable := map[string]map[string]struct{}{}
	for _, row := range cols {
		used := usedByTable[row.tableID]
		if used == nil {
			used = map[string]struct{}{}
			usedByTable[row.tableID] = used
			have, err := db.QueryContext(ctx, `SELECT column_key FROM kb_columns WHERE table_id = ? AND column_key IS NOT NULL AND column_key != ''`, row.tableID)
			if err != nil {
				return err
			}
			for have.Next() {
				var key string
				if err := have.Scan(&key); err != nil {
					have.Close()
					return err
				}
				used[key] = struct{}{}
			}
			have.Close()
		}
		key := row.normalized
		if key == "" {
			key = normalizeSpreadsheetColumnName(row.name)
		}
		if key == "" {
			key = "column"
		}
		if _, ok := used[key]; ok {
			key = takeIdentityKey(key, used)
		} else {
			used[key] = struct{}{}
		}
		if _, err := db.ExecContext(ctx, `UPDATE kb_columns SET column_key = ?, raw_header = COALESCE(raw_header, ?) WHERE id = ?`, key, row.name, row.id); err != nil {
			return err
		}
	}
	return nil
}

func idNanos(id string) (int64, bool) {
	parts := strings.Split(id, "_")
	if len(parts) < 2 {
		return 0, false
	}
	n, err := strconv.ParseInt(parts[len(parts)-2], 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
