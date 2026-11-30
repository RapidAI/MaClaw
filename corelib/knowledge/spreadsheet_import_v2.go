package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	excelread "github.com/RapidAI/CodeClaw/corelib/excel"
)

const (
	tableValueTypeString = "string"
	tableValueTypeNumber = "number"
	tableValueTypeBool   = "bool"
	tableValueTypeDate   = "date"
	tableValueTypeMixed  = "mixed"
	tableValueTypeEmpty  = "empty"
)

type normalizedTableCell struct {
	RawValue        string
	NormalizedValue string
	ValueType       string
	NumberValue     *float64
	DateValue       string
	BoolValue       *bool
}

// SpreadsheetRowProgressFunc reports row-level progress during spreadsheet import.
// totalRows is the total data rows across all sheets, processedRows is how many have been inserted so far.
type SpreadsheetRowProgressFunc func(processedRows, totalRows int)

// spreadsheetPreparedRow holds pre-computed data for a single row, produced in parallel.
type spreadsheetPreparedRow struct {
	rowIdx         int
	rowID          string
	rowText        string
	primaryKeyText string
	rowJSON        string
	ftsRowText     string // pre-tokenized for FTS (expensive CJK segmentation)
	ftsPKText      string // pre-tokenized primary key for FTS
	cells          []spreadsheetPreparedCell
	// Pre-computed card/fact FTS data (avoids segmentTextForFTS calls in SQL phase)
	ftsTitle   string // segmentTextForFTS(title)
	ftsSubject string // segmentTextForFTS(subject) — same for all facts in this row
}

// spreadsheetPreparedCell holds pre-computed cell data.
type spreadsheetPreparedCell struct {
	cellID          string
	colIdx          int
	rawValue        string
	normalizedValue string
	valueType       string
	numberValue     *float64
	dateValue       string
	boolValue       *bool
	ftsObject       string // segmentTextForFTS(cleanFactPart(normalizedValue))
}

// spreadsheetImportSnapshot is a narrow test seam for the direct structured
// importer. Production always uses the private snapshot helper below.
var spreadsheetImportSnapshot = snapshotSpreadsheetImportInput

func importSpreadsheetSourceV2(ctx context.Context, tx *sql.Tx, source Source, filePath string, kind string) (Source, error) {
	return importSpreadsheetSourceV2WithProgress(ctx, tx, source, filePath, kind, nil)
}

func importSpreadsheetSourceV2WithProgress(ctx context.Context, tx *sql.Tx, source Source, filePath string, kind string, onRowProgress SpreadsheetRowProgressFunc) (Source, error) {
	prepared, err := prepareSpreadsheetImport(ctx, filePath, kind, source)
	if err != nil {
		return source, err
	}
	return writePreparedSpreadsheet(ctx, tx, source, prepared, onRowProgress)
}

// spreadsheetPreparedSheet is the workbook data and per-row text for one sheet.
// Building it reads the file and segments text; it does not touch SQLite.
type spreadsheetPreparedSheet struct {
	sheetName        string
	tableTitle       string
	headerRow        int
	tableRowCount    int
	headers          []string
	rawHeaders       []string
	columnKeys       []string
	columnIDs        []string
	tableID          string
	sheetKey         string
	valueTypes       []string
	schemaJSON       string
	normalizedNames  []string
	ftsPredicates    []string
	primaryKeyColIdx int
	rows             []spreadsheetPreparedRow
}

// spreadsheetPreparedImport is a spreadsheet ready to insert. Nil means the
// kind is not a spreadsheet.
type spreadsheetPreparedImport struct {
	sheets        []spreadsheetPreparedSheet
	totalDataRows int
}

// prepareSpreadsheetImport snapshots and reads the workbook, then precomputes
// row text, before any SQL. Callers that already hold a write transaction must
// not use this while that transaction is open.
func prepareSpreadsheetImport(ctx context.Context, filePath, kind string, source Source) (*spreadsheetPreparedImport, error) {
	if !isSpreadsheetKind(kind) {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Direct callers (schema repair and focused maintenance paths) do not
	// necessarily come through the import-owned snapshot used by the normal
	// pipeline. Bind every invocation to a private verified copy; otherwise the
	// preflight below can approve version A while ReadAllSheets reopens a
	// replacement at the same pathname. An import-owned snapshot simply gains a
	// short-lived child copy, keeping the direct API safe without expanding its
	// caller contract.
	inputPath, cleanup, snapshotErr := spreadsheetImportSnapshot(filePath, kind)
	if snapshotErr != nil {
		return nil, sanitizeOfficeReadKnowledgeError(snapshotErr)
	}
	defer cleanup()
	// This importer is also called by schema migration and other direct paths
	// that do not first create document nodes. Reapply the shared input boundary
	// before it opens and retains every sheet, so those paths cannot bypass the
	// directory scanner or ParseDocumentNodes.
	if err := preflightKnowledgeParserInput(inputPath, kind); err != nil {
		return nil, err
	}
	results, err := excelread.ReadAllSheets(inputPath)
	if err != nil {
		return nil, err
	}

	prepared := &spreadsheetPreparedImport{
		sheets: make([]spreadsheetPreparedSheet, 0, len(results)),
	}
	for _, result := range results {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if result == nil || len(result.Rows) == 0 {
			continue
		}
		headerRow := detectSpreadsheetHeaderRow(result.Rows)
		headers := spreadsheetHeaders(result.Rows, headerRow, result.ColCount)
		rawHeaders := spreadsheetRawHeaders(result.Rows, headerRow, len(headers))
		columnKeys := freezeColumnKeys(rawHeaders, headers)
		valueTypes := inferSpreadsheetColumnTypes(result.Rows, headerRow, len(headers))
		normalizedNames := make([]string, len(headers))
		ftsPredicates := make([]string, len(headers))
		for i, header := range headers {
			normalizedNames[i] = columnKeys[i]
			if normalizedNames[i] == "" {
				normalizedNames[i] = normalizeSpreadsheetColumnName(header)
			}
			ftsPredicates[i] = segmentTextForFTS(cleanFactPart(header))
		}
		dataRowIndices := make([]int, 0, len(result.Rows)-headerRow-1)
		for rowIdx := headerRow + 1; rowIdx < len(result.Rows); rowIdx++ {
			if !spreadsheetRowEmpty(result.Rows[rowIdx]) {
				dataRowIndices = append(dataRowIndices, rowIdx)
			}
		}
		sheet := spreadsheetPreparedSheet{
			sheetName:        result.SheetName,
			tableTitle:       fallbackText(result.SheetName, source.Title),
			headerRow:        headerRow,
			tableRowCount:    maxInt(0, len(result.Rows)-headerRow-1),
			headers:          headers,
			rawHeaders:       rawHeaders,
			columnKeys:       columnKeys,
			valueTypes:       valueTypes,
			schemaJSON:       spreadsheetSchemaJSON(headers, valueTypes),
			normalizedNames:  normalizedNames,
			ftsPredicates:    ftsPredicates,
			primaryKeyColIdx: findPrimaryKeyColumnIdx(headers, normalizedNames),
		}
		const prepBatchSize = 200
		for batchStart := 0; batchStart < len(dataRowIndices); batchStart += prepBatchSize {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			batchEnd := batchStart + prepBatchSize
			if batchEnd > len(dataRowIndices) {
				batchEnd = len(dataRowIndices)
			}
			batchIndices := dataRowIndices[batchStart:batchEnd]
			batchRows := make([]spreadsheetPreparedRow, len(batchIndices))
			workers := runtime.NumCPU()
			if workers > 8 {
				workers = 8
			}
			if workers > len(batchIndices) {
				workers = len(batchIndices)
			}
			var wg sync.WaitGroup
			chunkSize := (len(batchIndices) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				wStart := w * chunkSize
				wEnd := wStart + chunkSize
				if wEnd > len(batchIndices) {
					wEnd = len(batchIndices)
				}
				if wStart >= wEnd {
					break
				}
				wg.Add(1)
				go func(start, end int) {
					defer wg.Done()
					for i := start; i < end; i++ {
						rowIdx := batchIndices[i]
						row := result.Rows[rowIdx]
						rowText := buildSpreadsheetRowText(headers, row)
						primaryKeyText := buildSpreadsheetPrimaryKeyFast(headers, row, sheet.primaryKeyColIdx)
						cells := make([]spreadsheetPreparedCell, 0, len(headers))
						for colIdx := 0; colIdx < len(headers); colIdx++ {
							cell := cellAt(row, colIdx)
							normalized := normalizeSpreadsheetCell(cell, valueTypes[colIdx])
							if normalized.ValueType == tableValueTypeEmpty {
								continue
							}
							ftsObj := ""
							if obj := cleanFactPart(normalized.NormalizedValue); obj != "" {
								ftsObj = segmentTextForFTS(obj)
							}
							cells = append(cells, spreadsheetPreparedCell{
								cellID:          NewID("kcell"),
								colIdx:          colIdx,
								rawValue:        normalized.RawValue,
								normalizedValue: normalized.NormalizedValue,
								valueType:       normalized.ValueType,
								numberValue:     normalized.NumberValue,
								dateValue:       normalized.DateValue,
								boolValue:       normalized.BoolValue,
								ftsObject:       ftsObj,
							})
						}
						subject := cleanFactPart(primaryKeyText)
						if subject == "" {
							for _, pc := range cells {
								colName := normalizedNames[pc.colIdx]
								if strings.Contains(colName, "name") || strings.Contains(colName, "姓名") || strings.Contains(colName, "title") || strings.Contains(colName, "标题") || strings.Contains(colName, "id") || strings.Contains(colName, "编号") {
									if v := cleanFactPart(pc.normalizedValue); v != "" {
										subject = v
										break
									}
								}
							}
						}
						if subject == "" && source.Title != "" && (rowIdx+1) > 0 {
							subject = fmt.Sprintf("%s row %d", source.Title, rowIdx+1)
						}
						if subject == "" {
							subject = source.ID
						}
						title := tableRowCardTitle(source, KnowledgeTableRow{RowIndex: rowIdx + 1}, subject)
						batchRows[i] = spreadsheetPreparedRow{
							rowIdx:         rowIdx,
							rowID:          NewID("krow"),
							rowText:        rowText,
							primaryKeyText: primaryKeyText,
							rowJSON:        spreadsheetRowJSON(headers, row),
							ftsRowText:     segmentTextForFTS(rowText),
							ftsPKText:      segmentTextForFTS(primaryKeyText),
							cells:          cells,
							ftsTitle:       segmentTextForFTS(title),
							ftsSubject:     segmentTextForFTS(subject),
						}
					}
				}(wStart, wEnd)
			}
			wg.Wait()
			sheet.rows = append(sheet.rows, batchRows...)
		}
		prepared.totalDataRows += len(sheet.rows)
		prepared.sheets = append(prepared.sheets, sheet)
	}
	return prepared, nil
}

// writePreparedSpreadsheet inserts one prepared workbook. It only runs SQL, so
// the caller's transaction is not held across the workbook read.
func writePreparedSpreadsheet(ctx context.Context, tx *sql.Tx, source Source, prepared *spreadsheetPreparedImport, onRowProgress SpreadsheetRowProgressFunc) (Source, error) {
	if prepared == nil {
		return source, nil
	}
	if err := ensureKnowledgeSourceRow(ctx, tx, source); err != nil {
		return source, err
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	rowCount := 0
	processedDataRows := 0
	// Freeze sheet keys once per workbook. Two names that normalize to the
	// same base (销售-1 and 销售_1) must not share idx_kb_tables_source_sheet_key.
	// A key already stored on the sheet stays; only a missing key takes a suffix.
	usedSheetKeys := map[string]struct{}{}
	for i := range prepared.sheets {
		if key := prepared.sheets[i].sheetKey; key != "" {
			usedSheetKeys[key] = struct{}{}
		}
	}
	for i := range prepared.sheets {
		if prepared.sheets[i].sheetKey != "" {
			continue
		}
		base := normalizeSpreadsheetColumnName(prepared.sheets[i].sheetName)
		if base == "" {
			base = "sheet"
		}
		prepared.sheets[i].sheetKey = takeIdentityKey(base, usedSheetKeys)
	}
	for _, sheet := range prepared.sheets {
		if err := ctx.Err(); err != nil {
			return source, err
		}
		tableID := sheet.tableID
		sheetKey := sheet.sheetKey
		if tableID == "" {
			tableID = NewID("ktbl")
			if _, err := tx.ExecContext(ctx, `INSERT INTO kb_tables
				(id, source_id, sheet_name, table_title, header_row_index, row_count, column_count, schema_json, created_at, updated_at, sheet_key, status, ontology_state)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', 'data_ready')`,
				tableID, source.ID, sheet.sheetName, sheet.tableTitle, sheet.headerRow+1, sheet.tableRowCount, len(sheet.headers), sheet.schemaJSON, nowStr, nowStr, sheetKey); err != nil {
				return source, fmt.Errorf("knowledge sqlite insert kb table: %w", err)
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE kb_tables
			SET sheet_name = ?, table_title = ?, header_row_index = ?, row_count = ?, column_count = ?, schema_json = ?, updated_at = ?, sheet_key = ?, status = 'active'
			WHERE id = ?`,
			sheet.sheetName, sheet.tableTitle, sheet.headerRow+1, sheet.tableRowCount, len(sheet.headers), sheet.schemaJSON, nowStr, sheetKey, tableID); err != nil {
			return source, fmt.Errorf("knowledge sqlite update kb table: %w", err)
		}
		columnIDs := make([]string, len(sheet.headers))
		for i, header := range sheet.headers {
			columnID := ""
			if i < len(sheet.columnIDs) {
				columnID = sheet.columnIDs[i]
			}
			normalizedName := ""
			if i < len(sheet.columnKeys) && sheet.columnKeys[i] != "" {
				normalizedName = sheet.columnKeys[i]
			} else if i < len(sheet.normalizedNames) {
				normalizedName = sheet.normalizedNames[i]
			}
			rawHeader := ""
			if i < len(sheet.rawHeaders) {
				rawHeader = sheet.rawHeaders[i]
			}
			if columnID == "" {
				columnID = NewID("kcol")
				if _, err := tx.ExecContext(ctx, `INSERT INTO kb_columns
					(id, table_id, column_index, column_name, normalized_name, value_type, aliases_json, stats_json, created_at, updated_at, column_key, raw_header, status)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active')`,
					columnID, tableID, i+1, header, normalizedName, sheet.valueTypes[i], "[]", "{}", nowStr, nowStr, normalizedName, rawHeader); err != nil {
					return source, fmt.Errorf("knowledge sqlite insert kb column: %w", err)
				}
			} else if _, err := tx.ExecContext(ctx, `UPDATE kb_columns
				SET column_index = ?, column_name = ?, value_type = ?, updated_at = ?, status = 'active'
				WHERE id = ?`,
				i+1, header, sheet.valueTypes[i], nowStr, columnID); err != nil {
				return source, fmt.Errorf("knowledge sqlite update kb column: %w", err)
			}
			columnIDs[i] = columnID
		}
		if len(sheet.rows) == 0 {
			continue
		}
		stmtRow, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO kb_rows
			(id, table_id, source_id, row_index, primary_key_text, row_text, row_json, embedding, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`)
		if err != nil {
			return source, fmt.Errorf("knowledge sqlite prepare kb_rows: %w", err)
		}
		stmtRowFTSIns, err := tx.PrepareContext(ctx, `INSERT INTO kb_rows_fts(row_id, primary_key_text, row_text) VALUES (?, ?, ?)`)
		if err != nil {
			stmtRow.Close()
			return source, fmt.Errorf("knowledge sqlite prepare kb_rows_fts ins: %w", err)
		}
		stmtCell, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO kb_cells
			(id, row_id, table_id, column_id, column_name, normalized_column_name, raw_value, normalized_value,
			 value_type, number_value, date_value, bool_value, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			stmtRow.Close()
			stmtRowFTSIns.Close()
			return source, fmt.Errorf("knowledge sqlite prepare kb_cells: %w", err)
		}
		closeAllStmts := func() {
			stmtRow.Close()
			stmtRowFTSIns.Close()
			stmtCell.Close()
		}
		const prepBatchSize = 200
		for batchStart := 0; batchStart < len(sheet.rows); batchStart += prepBatchSize {
			if ctx.Err() != nil {
				closeAllStmts()
				return source, ctx.Err()
			}
			batchEnd := batchStart + prepBatchSize
			if batchEnd > len(sheet.rows) {
				batchEnd = len(sheet.rows)
			}
			for _, pr := range sheet.rows[batchStart:batchEnd] {
				if ctx.Err() != nil {
					closeAllStmts()
					return source, ctx.Err()
				}
				if _, err := stmtRow.ExecContext(ctx, pr.rowID, tableID, source.ID, pr.rowIdx+1,
					pr.primaryKeyText, pr.rowText, pr.rowJSON, nowStr, nowStr); err != nil {
					closeAllStmts()
					return source, fmt.Errorf("knowledge sqlite insert kb row: %w", err)
				}
				_, _ = stmtRowFTSIns.ExecContext(ctx, pr.rowID, pr.ftsPKText, pr.ftsRowText)
				for _, pc := range pr.cells {
					var boolValue interface{}
					if pc.boolValue != nil {
						if *pc.boolValue {
							boolValue = 1
						} else {
							boolValue = 0
						}
					}
					var numberValue interface{}
					if pc.numberValue != nil {
						numberValue = *pc.numberValue
					}
					normalizedName := ""
					header := ""
					if pc.colIdx < len(sheet.columnKeys) && sheet.columnKeys[pc.colIdx] != "" {
						normalizedName = sheet.columnKeys[pc.colIdx]
					} else if pc.colIdx < len(sheet.normalizedNames) {
						normalizedName = sheet.normalizedNames[pc.colIdx]
					}
					if pc.colIdx < len(sheet.headers) {
						header = sheet.headers[pc.colIdx]
					}
					if _, err := stmtCell.ExecContext(ctx, pc.cellID, pr.rowID, tableID, columnIDs[pc.colIdx],
						header, normalizedName, pc.rawValue, pc.normalizedValue,
						pc.valueType, numberValue, pc.dateValue, boolValue, nowStr, nowStr); err != nil {
						closeAllStmts()
						return source, fmt.Errorf("knowledge sqlite insert kb cell: %w", err)
					}
				}
				rowCount++
				processedDataRows++
			}
			if onRowProgress != nil && prepared.totalDataRows > 0 {
				onRowProgress(processedDataRows, prepared.totalDataRows)
			}
		}
		closeAllStmts()
	}
	source.NodeCount = rowCount
	return source, nil
}

func snapshotSpreadsheetImportInput(filePath, kind string) (snapshot string, cleanup func(), err error) {
	if strings.EqualFold(kind, SourceKindCSV) {
		return agent.SnapshotCSVInput(filePath)
	}
	return agent.SnapshotOfficeReadInput(filePath, kind)
}

// ensureKnowledgeSourceRow inserts the body parent when this transaction has
// not written it yet. An existing row is left unchanged, including its owner.
func ensureKnowledgeSourceRow(ctx context.Context, tx *sql.Tx, source Source) error {
	source = normalizeSource(source)
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO knowledge_sources
		(id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		 owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		source.ID, source.Kind, source.URI, source.CanonicalURI, source.Title, source.Author, source.SiteName,
		formatTime(source.PublishedAt), formatTime(source.FetchedAt), source.ContentHash, source.OwnerID, source.TenantID,
		source.ProjectPath, source.TopicHint, source.SourceTrust, source.BatchID, source.RelativePath, source.Status,
		source.ErrorMessage, formatTime(source.CreatedAt), formatTime(source.UpdatedAt))
	if err != nil {
		return fmt.Errorf("knowledge sqlite ensure knowledge source: %w", err)
	}
	return nil
}

func insertKBSource(ctx context.Context, tx *sql.Tx, source Source) error {
	source = normalizeSource(source)
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO kb_sources
		(id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		 owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		source.ID, source.Kind, source.URI, source.CanonicalURI, source.Title, source.Author, source.SiteName,
		formatTime(source.PublishedAt), formatTime(source.FetchedAt), source.ContentHash, source.OwnerID, source.TenantID,
		source.ProjectPath, source.TopicHint, source.SourceTrust, source.BatchID, source.RelativePath, source.Status,
		source.ErrorMessage, formatTime(source.CreatedAt), formatTime(source.UpdatedAt))
	if err != nil {
		return fmt.Errorf("knowledge sqlite insert kb source: %w", err)
	}
	return nil
}

func isSpreadsheetKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case SourceKindXLSX, SourceKindXLS, SourceKindCSV:
		return true
	default:
		return false
	}
}

func detectSpreadsheetHeaderRow(rows [][]excelread.CellValue) int {
	bestIndex := 0
	bestScore := -1
	limit := minInt(len(rows), 10)
	for i := 0; i < limit; i++ {
		score := 0
		seen := map[string]struct{}{}
		for _, cell := range rows[i] {
			text := strings.TrimSpace(fmt.Sprint(cell.Value))
			if text == "" || cell.Value == nil {
				continue
			}
			if _, err := strconv.ParseFloat(text, 64); err == nil {
				score--
				continue
			}
			key := strings.ToLower(text)
			if _, ok := seen[key]; !ok {
				score += 2
				seen[key] = struct{}{}
			}
		}
		if score > bestScore {
			bestScore = score
			bestIndex = i
		}
	}
	return bestIndex
}

func spreadsheetRawHeaders(rows [][]excelread.CellValue, headerRow int, colCount int) []string {
	headers := make([]string, colCount)
	for i := range headers {
		if headerRow >= 0 && headerRow < len(rows) && i < len(rows[headerRow]) && rows[headerRow][i].Value != nil {
			headers[i] = strings.TrimSpace(fmt.Sprint(rows[headerRow][i].Value))
		}
	}
	return headers
}

func spreadsheetHeaders(rows [][]excelread.CellValue, headerRow int, colCount int) []string {
	if headerRow >= 0 && headerRow < len(rows) && len(rows[headerRow]) > colCount {
		colCount = len(rows[headerRow])
	}
	headers := make([]string, colCount)
	seen := map[string]int{}
	for i := range headers {
		raw := ""
		if headerRow >= 0 && headerRow < len(rows) && i < len(rows[headerRow]) && rows[headerRow][i].Value != nil {
			raw = strings.TrimSpace(fmt.Sprint(rows[headerRow][i].Value))
		}
		headers[i] = normalizeSpreadsheetHeader(raw, i, seen)
	}
	return headers
}

func normalizeSpreadsheetHeader(raw string, index int, seen map[string]int) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		name = fmt.Sprintf("Column %d", index+1)
	}
	base := name
	key := normalizeSpreadsheetColumnName(base)
	seen[key]++
	if seen[key] > 1 {
		name = fmt.Sprintf("%s %d", base, seen[key])
	}
	return name
}

func normalizeSpreadsheetColumnName(name string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func inferSpreadsheetColumnTypes(rows [][]excelread.CellValue, headerRow int, colCount int) []string {
	types := make([]string, colCount)
	for col := 0; col < colCount; col++ {
		counts := map[string]int{}
		for rowIdx := headerRow + 1; rowIdx < len(rows); rowIdx++ {
			cell := cellAt(rows[rowIdx], col)
			typ := inferSpreadsheetCellType(cell)
			if typ != tableValueTypeEmpty {
				counts[typ]++
			}
		}
		types[col] = dominantSpreadsheetType(counts)
	}
	return types
}

func inferSpreadsheetCellType(cell excelread.CellValue) string {
	if cell.Value == nil {
		return tableValueTypeEmpty
	}
	switch cell.Type {
	case excelread.CellTypeNumber:
		return tableValueTypeNumber
	case excelread.CellTypeBool:
		return tableValueTypeBool
	}
	text := strings.TrimSpace(fmt.Sprint(cell.Value))
	if text == "" {
		return tableValueTypeEmpty
	}
	if looksLikeSpreadsheetTextCode(text) {
		return tableValueTypeString
	}
	if _, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", ""), 64); err == nil {
		return tableValueTypeNumber
	}
	if _, ok := parseSpreadsheetBool(text); ok {
		return tableValueTypeBool
	}
	if normalizedDate(text) != "" {
		return tableValueTypeDate
	}
	return tableValueTypeString
}

func looksLikeSpreadsheetTextCode(value string) bool {
	value = strings.ReplaceAll(strings.TrimSpace(value), ",", "")
	if len(value) < 2 || value[0] != '0' {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func dominantSpreadsheetType(counts map[string]int) string {
	if len(counts) == 0 {
		return tableValueTypeString
	}
	bestType := tableValueTypeString
	bestCount := 0
	total := 0
	for typ, count := range counts {
		total += count
		if count > bestCount {
			bestType = typ
			bestCount = count
		}
	}
	if bestCount*2 <= total {
		return tableValueTypeMixed
	}
	return bestType
}

func buildSpreadsheetRowText(headers []string, row []excelread.CellValue) string {
	parts := make([]string, 0, len(headers))
	for i, header := range headers {
		text := spreadsheetCellText(cellAt(row, i))
		if text != "" {
			parts = append(parts, header+": "+text)
		}
	}
	return strings.Join(parts, " | ")
}

func buildSpreadsheetPrimaryKey(headers []string, row []excelread.CellValue) string {
	preferred := []string{"name", "姓名", "title", "标题", "id", "编号", "code", "编码", "客户", "项目", "案件"}
	for _, needle := range preferred {
		for i, header := range headers {
			if strings.Contains(normalizeSpreadsheetColumnName(header), needle) {
				if text := spreadsheetCellText(cellAt(row, i)); text != "" {
					return text
				}
			}
		}
	}
	values := make([]string, 0, 2)
	for i := range headers {
		if text := spreadsheetCellText(cellAt(row, i)); text != "" {
			values = append(values, text)
			if len(values) == 2 {
				break
			}
		}
	}
	return strings.Join(values, " ")
}

// findPrimaryKeyColumnIdx pre-computes the primary key column index for a sheet.
// Returns -1 if no preferred column is found (fallback to first 2 non-empty cells).
func findPrimaryKeyColumnIdx(headers []string, normalizedColNames []string) int {
	preferred := []string{"name", "姓名", "title", "标题", "id", "编号", "code", "编码", "客户", "项目", "案件"}
	for _, needle := range preferred {
		for i, norm := range normalizedColNames {
			if strings.Contains(norm, needle) {
				_ = headers[i] // bounds check elision
				return i
			}
		}
	}
	return -1
}

// buildSpreadsheetPrimaryKeyFast uses pre-computed primaryKeyColIdx to avoid
// calling normalizeSpreadsheetColumnName per row.
func buildSpreadsheetPrimaryKeyFast(headers []string, row []excelread.CellValue, pkColIdx int) string {
	if pkColIdx >= 0 {
		if text := spreadsheetCellText(cellAt(row, pkColIdx)); text != "" {
			return text
		}
	}
	// Fallback: first 2 non-empty cells
	values := make([]string, 0, 2)
	for i := range headers {
		if text := spreadsheetCellText(cellAt(row, i)); text != "" {
			values = append(values, text)
			if len(values) == 2 {
				break
			}
		}
	}
	return strings.Join(values, " ")
}

func spreadsheetRowJSON(headers []string, row []excelread.CellValue) string {
	values := make(map[string]string, len(headers))
	for i, header := range headers {
		values[header] = spreadsheetCellText(cellAt(row, i))
	}
	data, _ := json.Marshal(values)
	return string(data)
}

func spreadsheetSchemaJSON(headers []string, valueTypes []string) string {
	columns := make([]map[string]interface{}, 0, len(headers))
	for i, header := range headers {
		columns = append(columns, map[string]interface{}{
			"index":           i + 1,
			"name":            header,
			"normalized_name": normalizeSpreadsheetColumnName(header),
			"value_type":      valueTypes[i],
		})
	}
	data, _ := json.Marshal(map[string]interface{}{"columns": columns})
	return string(data)
}

func normalizeSpreadsheetCell(cell excelread.CellValue, inferredType string) normalizedTableCell {
	raw := spreadsheetCellText(cell)
	if raw == "" {
		return normalizedTableCell{ValueType: tableValueTypeEmpty}
	}
	typ := inferredType
	if typ == "" || typ == tableValueTypeMixed {
		typ = inferSpreadsheetCellType(cell)
	}
	normalized := normalizedTableCell{RawValue: raw, NormalizedValue: strings.TrimSpace(raw), ValueType: typ}
	if typ == tableValueTypeNumber {
		if parsed, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64); err == nil {
			normalized.NumberValue = &parsed
			normalized.NormalizedValue = strconv.FormatFloat(parsed, 'f', -1, 64)
		}
	}
	if typ == tableValueTypeBool {
		if parsed, ok := parseSpreadsheetBool(raw); ok {
			normalized.BoolValue = &parsed
			normalized.NormalizedValue = strconv.FormatBool(parsed)
		}
	}
	if typ == tableValueTypeDate {
		if date := normalizedDate(raw); date != "" {
			normalized.DateValue = date
			normalized.NormalizedValue = date
		}
	}
	return normalized
}

func spreadsheetRowEmpty(row []excelread.CellValue) bool {
	for _, cell := range row {
		if spreadsheetCellText(cell) != "" {
			return false
		}
	}
	return true
}

func spreadsheetCellText(cell excelread.CellValue) string {
	if cell.Value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(cell.Value))
}

func cellAt(row []excelread.CellValue, index int) excelread.CellValue {
	if index < 0 || index >= len(row) {
		return excelread.CellValue{Type: excelread.CellTypeEmpty}
	}
	return row[index]
}

func parseSpreadsheetBool(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "y", "1", "是", "对", "启用":
		return true, true
	case "false", "no", "n", "0", "否", "错", "停用":
		return false, true
	default:
		return false, false
	}
}

func normalizedDate(value string) string {
	value = strings.TrimSpace(value)
	formats := []string{"2006-01-02", "2006/01/02", "2006.01.02", "2006-1-2", "2006/1/2", "2006.1.2", time.RFC3339, time.RFC3339Nano}
	for _, layout := range formats {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return ""
}

// buildCellFTSPredicates maps each prepared cell to its pre-computed FTS predicate
// from the sheet-level ftsPredicates array (indexed by column).
func buildCellFTSPredicates(cells []spreadsheetPreparedCell, sheetFTSPredicates []string) []string {
	preds := make([]string, len(cells))
	for i, pc := range cells {
		if pc.colIdx < len(sheetFTSPredicates) {
			preds[i] = sheetFTSPredicates[pc.colIdx]
		}
	}
	return preds
}

// buildCellFTSObjects extracts pre-computed FTS object tokens from prepared cells.
func buildCellFTSObjects(cells []spreadsheetPreparedCell) []string {
	objs := make([]string, len(cells))
	for i, pc := range cells {
		objs[i] = pc.ftsObject
	}
	return objs
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
