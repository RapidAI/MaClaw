package guiapp

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// Companion reading state used to live in the WebView localStorage: the PDF
// highlights and the composer's typed-question history. That origin is shared
// with chat transcripts and can be cleared with site data, so the state now
// lives beside the rest of the app data in SQLite.
//
// Storage is normalized into relational tables:
//   - companion_doc_items + companion_doc_item_fields (indexed by doc_key, kind, page)
//   - companion_input_history (one row per entry, ordered by position)
// instead of a single reader_state(kind, key, value TEXT) JSON blob table,
// enabling per-document and per-page on-demand SQL retrieval without loading
// every document's annotations and translations into memory.

const (
	companionReaderPDFMarksKind        = "pdf_marks"
	companionReaderPDFTranslationsKind = "pdf_translations"
	companionReaderPDFDrawingsKind     = "pdf_drawings"
	companionReaderPDFBookmarksKind    = "pdf_bookmarks"
	companionReaderChatMarksKind       = "chat_marks"
	companionReaderChatAnnotationsKind = "chat_annotations"
	companionReaderDiscussionNotesKind = "discussion_notes"
	companionReaderInputHistoryKind    = "input_history"
	// One document can hold many long translations (200 × 12k characters), so
	// the 1MB bound the old localStorage era used is too small for Chinese text.
	companionReaderValueMaxBytes = 8 << 20
	companionReaderKeyMaxBytes   = 4096
	companionReaderEntryMax      = 100
	companionReaderEntryRunesMax = 12_000
)

const companionReaderRelationalSchema = `
CREATE TABLE IF NOT EXISTS companion_reader_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS companion_doc_items (
	kind TEXT NOT NULL,
	doc_key TEXT NOT NULL,
	position INTEGER NOT NULL,
	signature TEXT NOT NULL DEFAULT '',
	item_id TEXT NOT NULL DEFAULT '',
	page INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (kind, doc_key, position)
);
CREATE INDEX IF NOT EXISTS idx_companion_doc_items_doc ON companion_doc_items(doc_key, kind);
CREATE INDEX IF NOT EXISTS idx_companion_doc_items_page ON companion_doc_items(kind, doc_key, page);
CREATE TABLE IF NOT EXISTS companion_doc_item_fields (
	kind TEXT NOT NULL,
	doc_key TEXT NOT NULL,
	item_position INTEGER NOT NULL,
	field_path TEXT NOT NULL,
	value_type TEXT NOT NULL,
	value_text TEXT,
	value_number REAL,
	value_bool INTEGER,
	PRIMARY KEY (kind, doc_key, item_position, field_path)
);
DROP INDEX IF EXISTS idx_companion_doc_item_fields_doc;
CREATE TABLE IF NOT EXISTS companion_input_history (
	position INTEGER PRIMARY KEY,
	text TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT ''
);
`

var (
	companionReaderStateMu           sync.Mutex
	companionReaderStateDB           *sql.DB
	companionReaderStateDBPathCached string
	companionReaderPathRe            = regexp.MustCompile(`^[a-zA-Z]:/`)
	companionReaderStateNow          = func() string { return time.Now().UTC().Format(time.RFC3339) }
)

func (a *App) companionReaderStateDBPath() string {
	return filepath.Join(a.GetDataDir(), "companion_reader_state.db")
}

func closeCompanionReaderStateDBLocked() {
	if companionReaderStateDB != nil {
		_ = companionReaderStateDB.Close()
		companionReaderStateDB = nil
		companionReaderStateDBPathCached = ""
	}
}

func closeCompanionReaderStateDB() {
	companionReaderStateMu.Lock()
	closeCompanionReaderStateDBLocked()
	companionReaderStateMu.Unlock()
}

func acquireCompanionReaderStateDBLocked(path string) (*sql.DB, func(), error) {
	if testing.Testing() {
		db, err := openCompanionReaderStateDB(path)
		if err != nil {
			return nil, nil, err
		}
		return db, func() { _ = db.Close() }, nil
	}
	if companionReaderStateDB != nil && companionReaderStateDBPathCached == path {
		return companionReaderStateDB, func() {}, nil
	}
	closeCompanionReaderStateDBLocked()
	db, err := openCompanionReaderStateDB(path)
	if err != nil {
		return nil, nil, err
	}
	companionReaderStateDB = db
	companionReaderStateDBPathCached = path
	return db, func() {}, nil
}

func openCompanionReaderStateDB(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("companion reader state database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create companion reader state directory: %w", err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open companion reader state database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	}
	if _, err := db.Exec(companionReaderRelationalSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create companion reader state tables: %w", err)
	}
	if err := ensureCompanionDocItemSignatureColumn(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure companion doc item signature column: %w", err)
	}
	if err := migrateLegacyCompanionReaderState(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate legacy companion reader state: %w", err)
	}
	return db, nil
}

func ensureCompanionDocItemSignatureColumn(db *sql.DB) error {
	var hasSignature int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('companion_doc_items') WHERE name='signature'`).Scan(&hasSignature); err != nil {
		return err
	}
	if hasSignature > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE companion_doc_items ADD COLUMN signature TEXT NOT NULL DEFAULT ''`)
	return err
}

func migrateLegacyCompanionReaderState(db *sql.DB) error {
	exists, err := sqliteTableExists(db, "reader_state")
	if err != nil || !exists {
		return err
	}
	type legacyRow struct {
		kind, key, value, updatedAt string
	}
	var legacyRows []legacyRow
	rows, err := db.Query(`SELECT kind, key, value, updated_at FROM reader_state`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r legacyRow
		if scanErr := rows.Scan(&r.kind, &r.key, &r.value, &r.updatedAt); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		legacyRows = append(legacyRows, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, r := range legacyRows {
		updatedAt := r.updatedAt
		if strings.TrimSpace(updatedAt) == "" {
			updatedAt = companionReaderStateNow()
		}
		if r.kind == companionReaderInputHistoryKind {
			var rawEntries []json.RawMessage
			if json.Unmarshal([]byte(r.value), &rawEntries) != nil {
				continue
			}
			entries := make([]string, 0, len(rawEntries))
			for _, raw := range rawEntries {
				var text string
				if json.Unmarshal(raw, &text) == nil {
					entries = append(entries, text)
				}
			}
			entries = companionReaderNormalizeHistory(entries)
			if len(entries) > 0 {
				var existingCount int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM companion_input_history`).Scan(&existingCount); err != nil {
					return err
				}
				if existingCount == 0 {
					if err := replaceCompanionInputHistoryTx(tx, entries, updatedAt); err != nil {
						return err
					}
				}
			}
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal([]byte(r.value), &list) != nil {
			// Skip corrupt legacy rows gracefully instead of failing the whole DB.
			continue
		}
		if len(list) == 0 {
			continue
		}
		var existingCount int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM companion_doc_items WHERE kind = ? AND doc_key = ?`, r.kind, r.key).Scan(&existingCount); err != nil {
			return err
		}
		if existingCount == 0 {
			if err := replaceCompanionDocItemsTx(tx, r.kind, r.key, list, updatedAt); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DROP TABLE IF EXISTS reader_state`); err != nil {
		return err
	}
	return tx.Commit()
}

// companionReaderPathKey matches the reader's key: forward slashes, and drive
// letters or UNC paths lowercased so a Windows path compares consistently.
func companionReaderPathKey(path string) string {
	key := strings.ReplaceAll(strings.TrimSpace(path), `\`, "/")
	if companionReaderPathRe.MatchString(key) || strings.HasPrefix(key, "//") {
		key = strings.ToLower(key)
	}
	return key
}

// companionReaderNormalizeHistory keeps the same shape the composer kept in
// localStorage: trimmed non-blank lines, newest last, at most 100.
func companionReaderNormalizeHistory(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		text := strings.TrimSpace(entry)
		if text == "" || len([]rune(text)) > companionReaderEntryRunesMax {
			continue
		}
		out = append(out, text)
	}
	if len(out) > companionReaderEntryMax {
		out = out[len(out)-companionReaderEntryMax:]
	}
	return out
}

func extractCompanionItemMetadata(raw json.RawMessage) (itemID string, page int, fields []sqliteValueField, ok bool) {
	var decoded interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", 0, nil, false
	}
	if obj, isMap := decoded.(map[string]interface{}); isMap {
		if v, exists := obj["id"].(string); exists {
			itemID = v
		}
		if v, exists := obj["page"].(float64); exists {
			page = int(v)
		} else if v, exists := obj["pageNumber"].(float64); exists {
			page = int(v)
		}
		flattened, err := flattenSQLiteValueFields(obj)
		if err != nil {
			return "", 0, nil, false
		}
		return itemID, page, flattened, true
	}
	flattened, err := flattenSQLiteValueFields(map[string]interface{}{"_scalar": decoded})
	if err != nil {
		return "", 0, nil, false
	}
	return "", 0, flattened, true
}

func replaceCompanionDocItemsTx(tx *sql.Tx, kind, docKey string, items []json.RawMessage, updatedAt string) error {
	existingRows, err := tx.Query(`SELECT position, signature FROM companion_doc_items WHERE kind = ? AND doc_key = ?`, kind, docKey)
	if err != nil {
		return fmt.Errorf("read companion doc item signatures: %w", err)
	}
	existing := make(map[int]string)
	maxExistingPos := -1
	for existingRows.Next() {
		var p int
		var sig string
		if scanErr := existingRows.Scan(&p, &sig); scanErr != nil {
			_ = existingRows.Close()
			return fmt.Errorf("scan companion doc item signature: %w", scanErr)
		}
		existing[p] = sig
		if p > maxExistingPos {
			maxExistingPos = p
		}
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("iterate companion doc item signatures: %w", err)
	}
	_ = existingRows.Close()

	var itemStmt, delFieldStmt, fieldStmt *sql.Stmt
	defer func() {
		if itemStmt != nil {
			_ = itemStmt.Close()
		}
		if delFieldStmt != nil {
			_ = delFieldStmt.Close()
		}
		if fieldStmt != nil {
			_ = fieldStmt.Close()
		}
	}()

	pos := 0
	for _, raw := range items {
		sig := fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(raw)))
		storedSig, existed := existing[pos]
		if existed && storedSig != "" && storedSig == sig {
			pos++
			continue
		}
		itemID, page, fields, ok := extractCompanionItemMetadata(raw)
		if !ok {
			continue
		}
		if itemStmt == nil {
			itemStmt, err = tx.Prepare(`INSERT INTO companion_doc_items (kind, doc_key, position, signature, item_id, page, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (kind, doc_key, position) DO UPDATE SET
					signature = excluded.signature,
					item_id = excluded.item_id,
					page = excluded.page,
					updated_at = excluded.updated_at`)
			if err != nil {
				return fmt.Errorf("prepare companion doc item upsert: %w", err)
			}
		}
		if _, err := itemStmt.Exec(kind, docKey, pos, sig, itemID, page, updatedAt); err != nil {
			return fmt.Errorf("upsert companion doc item: %w", err)
		}
		if existed {
			if delFieldStmt == nil {
				delFieldStmt, err = tx.Prepare(`DELETE FROM companion_doc_item_fields WHERE kind = ? AND doc_key = ? AND item_position = ?`)
				if err != nil {
					return fmt.Errorf("prepare companion doc item field delete: %w", err)
				}
			}
			if _, err := delFieldStmt.Exec(kind, docKey, pos); err != nil {
				return fmt.Errorf("clear companion doc item fields: %w", err)
			}
		}
		for _, f := range fields {
			if f.Path == "" {
				continue
			}
			if fieldStmt == nil {
				fieldStmt, err = tx.Prepare(`INSERT INTO companion_doc_item_fields (kind, doc_key, item_position, field_path, value_type, value_text, value_number, value_bool)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
				if err != nil {
					return fmt.Errorf("prepare companion doc item field insert: %w", err)
				}
			}
			var textArg, numArg, boolArg any
			switch f.Kind {
			case "s":
				textArg = f.Text
			case "n":
				numArg = f.Number
			case "b":
				if f.Bool {
					boolArg = 1
				} else {
					boolArg = 0
				}
			}
			if _, err := fieldStmt.Exec(kind, docKey, pos, f.Path, f.Kind, textArg, numArg, boolArg); err != nil {
				return fmt.Errorf("insert companion doc item field: %w", err)
			}
		}
		pos++
	}
	if maxExistingPos >= pos {
		if _, err := tx.Exec(`DELETE FROM companion_doc_items WHERE kind = ? AND doc_key = ? AND position >= ?`, kind, docKey, pos); err != nil {
			return fmt.Errorf("trim companion doc items: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM companion_doc_item_fields WHERE kind = ? AND doc_key = ? AND item_position >= ?`, kind, docKey, pos); err != nil {
			return fmt.Errorf("trim companion doc item fields: %w", err)
		}
	}
	return nil
}

func replaceCompanionInputHistoryTx(tx *sql.Tx, entries []string, updatedAt string) error {
	existingRows, err := tx.Query(`SELECT position, text FROM companion_input_history ORDER BY position ASC`)
	if err != nil {
		return fmt.Errorf("read companion input history: %w", err)
	}
	existing := make(map[int]string)
	maxExistingPos := -1
	for existingRows.Next() {
		var p int
		var text string
		if scanErr := existingRows.Scan(&p, &text); scanErr != nil {
			_ = existingRows.Close()
			return fmt.Errorf("scan companion input history: %w", scanErr)
		}
		existing[p] = text
		if p > maxExistingPos {
			maxExistingPos = p
		}
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("iterate companion input history: %w", err)
	}
	_ = existingRows.Close()

	var stmt *sql.Stmt
	defer func() {
		if stmt != nil {
			_ = stmt.Close()
		}
	}()
	for pos, entry := range entries {
		if prev, ok := existing[pos]; ok && prev == entry {
			continue
		}
		if stmt == nil {
			stmt, err = tx.Prepare(`INSERT INTO companion_input_history (position, text, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (position) DO UPDATE SET text = excluded.text, updated_at = excluded.updated_at`)
			if err != nil {
				return fmt.Errorf("prepare companion input history upsert: %w", err)
			}
		}
		if _, err := stmt.Exec(pos, entry, updatedAt); err != nil {
			return fmt.Errorf("upsert companion input history: %w", err)
		}
	}
	if maxExistingPos >= len(entries) {
		if _, err := tx.Exec(`DELETE FROM companion_input_history WHERE position >= ?`, len(entries)); err != nil {
			return fmt.Errorf("trim companion input history: %w", err)
		}
	}
	return nil
}

func streamCompanionDocItems(fieldRows *sql.Rows, positions []int) (json.RawMessage, bool, error) {
	if len(positions) == 0 {
		return nil, false, nil
	}
	indexByPos := make(map[int]int, len(positions))
	for i, pos := range positions {
		indexByPos[pos] = i
	}
	type decodedCompanionItemSlot struct {
		raw  json.RawMessage
		skip bool
	}
	slots := make([]decodedCompanionItemSlot, len(positions))
	flushPos := func(pos int, fields []sqliteValueField) {
		if len(fields) == 0 {
			return
		}
		idx, ok := indexByPos[pos]
		if !ok {
			return
		}
		obj, err := unflattenSQLiteValueFields(fields)
		if err != nil {
			// Skip corrupt item rows gracefully.
			slots[idx].skip = true
			return
		}
		if len(obj) == 1 {
			if scalar, isScalar := obj["_scalar"]; isScalar {
				if encoded, mErr := json.Marshal(scalar); mErr == nil {
					slots[idx].raw = json.RawMessage(encoded)
				} else {
					slots[idx].skip = true
				}
				return
			}
		}
		if encoded, mErr := json.Marshal(obj); mErr == nil {
			slots[idx].raw = json.RawMessage(encoded)
		} else {
			slots[idx].skip = true
		}
	}
	var currentPos int
	var currentFields []sqliteValueField
	for fieldRows.Next() {
		var pos int
		var f sqliteValueField
		var textVal sql.NullString
		var numVal sql.NullFloat64
		var boolVal sql.NullInt64
		if scanErr := fieldRows.Scan(&pos, &f.Path, &f.Kind, &textVal, &numVal, &boolVal); scanErr != nil {
			return nil, false, scanErr
		}
		if len(currentFields) > 0 && pos != currentPos {
			flushPos(currentPos, currentFields)
			currentFields = currentFields[:0]
		}
		if _, wanted := indexByPos[pos]; !wanted {
			continue
		}
		currentPos = pos
		if textVal.Valid {
			f.Text = textVal.String
		}
		if numVal.Valid {
			f.Number = numVal.Float64
		}
		if boolVal.Valid {
			f.Bool = boolVal.Int64 != 0
		}
		currentFields = append(currentFields, f)
	}
	if err := fieldRows.Err(); err != nil {
		return nil, false, err
	}
	flushPos(currentPos, currentFields)

	out := make([]json.RawMessage, 0, len(positions))
	for _, slot := range slots {
		if slot.skip {
			continue
		}
		if slot.raw == nil {
			out = append(out, json.RawMessage(`{}`))
			continue
		}
		out = append(out, slot.raw)
	}
	if len(out) == 0 {
		return nil, false, nil
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, false, nil
	}
	return json.RawMessage(encoded), true, nil
}

func readCompanionDocItemsJSON(db *sql.DB, kind, docKey string) (json.RawMessage, bool, error) {
	posRows, err := db.Query(`SELECT position FROM companion_doc_items WHERE kind = ? AND doc_key = ? ORDER BY position ASC`, kind, docKey)
	if err != nil {
		return nil, false, err
	}
	var positions []int
	for posRows.Next() {
		var pos int
		if scanErr := posRows.Scan(&pos); scanErr != nil {
			_ = posRows.Close()
			return nil, false, scanErr
		}
		positions = append(positions, pos)
	}
	_ = posRows.Close()
	if err := posRows.Err(); err != nil {
		return nil, false, err
	}
	if len(positions) == 0 {
		return nil, false, nil
	}

	fieldRows, err := db.Query(`SELECT item_position, field_path, value_type, value_text, value_number, value_bool
		FROM companion_doc_item_fields
		WHERE kind = ? AND doc_key = ?
		ORDER BY item_position ASC, field_path ASC`, kind, docKey)
	if err != nil {
		return nil, false, err
	}
	defer fieldRows.Close()
	return streamCompanionDocItems(fieldRows, positions)
}

func readCompanionInputHistory(db *sql.DB) ([]string, error) {
	rows, err := db.Query(`SELECT text FROM companion_input_history ORDER BY position ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []string{}
	for rows.Next() {
		var text string
		if scanErr := rows.Scan(&text); scanErr != nil {
			return nil, scanErr
		}
		entries = append(entries, text)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return companionReaderNormalizeHistory(entries), nil
}

// companionDocumentStatePayload holds on-demand state for a single document.
type companionDocumentStatePayload struct {
	PDFMarks        json.RawMessage `json:"pdf_marks,omitempty"`
	PDFTranslations json.RawMessage `json:"pdf_translations,omitempty"`
	PDFDrawings     json.RawMessage `json:"pdf_drawings,omitempty"`
	PDFBookmarks    json.RawMessage `json:"pdf_bookmarks,omitempty"`
	ChatMarks       json.RawMessage `json:"chat_marks,omitempty"`
	ChatAnnotations json.RawMessage `json:"chat_annotations,omitempty"`
}

// LoadCompanionDocumentState queries SQLite on demand for a single document
// (WHERE doc_key = ?), avoiding loading every document's annotations and
// translations into memory.
func (a *App) LoadCompanionDocumentState(path string) (string, error) {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return "{}", nil
	}
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return "", err
	}
	defer release()

	var doc companionDocumentStatePayload
	for _, entry := range []struct {
		kind string
		dst  *json.RawMessage
	}{
		{companionReaderPDFMarksKind, &doc.PDFMarks},
		{companionReaderPDFTranslationsKind, &doc.PDFTranslations},
		{companionReaderPDFDrawingsKind, &doc.PDFDrawings},
		{companionReaderPDFBookmarksKind, &doc.PDFBookmarks},
		{companionReaderChatMarksKind, &doc.ChatMarks},
		{companionReaderChatAnnotationsKind, &doc.ChatAnnotations},
	} {
		raw, ok, err := readCompanionDocItemsJSON(db, entry.kind, key)
		if err != nil {
			return "", fmt.Errorf("read companion document %s: %w", entry.kind, err)
		}
		if ok {
			*entry.dst = raw
		}
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("encode companion document state: %w", err)
	}
	return string(body), nil
}

// LoadCompanionDocumentPageItems queries items of a given kind for a single
// document and page using the (kind, doc_key, page) SQLite index.
func (a *App) LoadCompanionDocumentPageItems(kind, path string, page int) (string, error) {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes || strings.TrimSpace(kind) == "" {
		return "[]", nil
	}
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return "", err
	}
	defer release()

	posRows, err := db.Query(`SELECT position FROM companion_doc_items WHERE kind = ? AND doc_key = ? AND page = ? ORDER BY position ASC`, kind, key, page)
	if err != nil {
		return "", fmt.Errorf("read companion page items: %w", err)
	}
	var positions []int
	for posRows.Next() {
		var pos int
		if scanErr := posRows.Scan(&pos); scanErr != nil {
			_ = posRows.Close()
			return "", scanErr
		}
		positions = append(positions, pos)
	}
	_ = posRows.Close()
	if err := posRows.Err(); err != nil {
		return "", err
	}
	if len(positions) == 0 {
		return "[]", nil
	}

	fieldRows, err := db.Query(`SELECT f.item_position, f.field_path, f.value_type, f.value_text, f.value_number, f.value_bool
		FROM companion_doc_item_fields f
		INNER JOIN companion_doc_items i
			ON i.kind = f.kind AND i.doc_key = f.doc_key AND i.position = f.item_position
		WHERE i.kind = ? AND i.doc_key = ? AND i.page = ?
		ORDER BY f.item_position ASC, f.field_path ASC`, kind, key, page)
	if err != nil {
		return "", fmt.Errorf("read companion page item fields: %w", err)
	}
	defer fieldRows.Close()
	raw, ok, err := streamCompanionDocItems(fieldRows, positions)
	if err != nil {
		return "", err
	}
	if !ok {
		return "[]", nil
	}
	return string(raw), nil
}

// LoadCompanionInputHistory queries only the composer input history table.
func (a *App) LoadCompanionInputHistory() (string, error) {
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return "", err
	}
	defer release()
	entries, err := readCompanionInputHistory(db)
	if err != nil {
		return "", fmt.Errorf("read companion input history: %w", err)
	}
	body, err := json.Marshal(entries)
	if err != nil {
		return "", fmt.Errorf("encode companion input history: %w", err)
	}
	return string(body), nil
}

// LoadCompanionReaderState imports any unstored legacy WebView documents and
// returns stored reader state reconstructed from normalized relational tables.
// New callers should prefer LoadCompanionDocumentState(path) +
// LoadCompanionInputHistory() for on-demand retrieval.
func (a *App) LoadCompanionReaderState(legacyPDFMarksJSON, legacyPDFTranslationsJSON, legacyInputHistoryJSON string) (string, error) {
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return "", err
	}
	defer release()
	if err := importCompanionReaderState(db, legacyPDFMarksJSON, legacyPDFTranslationsJSON, legacyInputHistoryJSON); err != nil {
		if !testing.Testing() {
			closeCompanionReaderStateDBLocked()
		}
		return "", err
	}
	payload, err := readCompanionReaderState(db)
	if err != nil {
		if !testing.Testing() {
			closeCompanionReaderStateDBLocked()
		}
		return "", err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode companion reader state: %w", err)
	}
	return string(body), nil
}

type companionReaderStatePayload struct {
	PDFMarks        map[string]json.RawMessage `json:"pdf_marks"`
	PDFTranslations map[string]json.RawMessage `json:"pdf_translations"`
	PDFDrawings     map[string]json.RawMessage `json:"pdf_drawings"`
	PDFBookmarks    map[string]json.RawMessage `json:"pdf_bookmarks"`
	ChatMarks       map[string]json.RawMessage `json:"chat_marks"`
	ChatAnnotations map[string]json.RawMessage `json:"chat_annotations"`
	InputHistory    []string                   `json:"input_history"`
}

func readCompanionReaderState(db *sql.DB) (companionReaderStatePayload, error) {
	payload := companionReaderStatePayload{
		PDFMarks:        map[string]json.RawMessage{},
		PDFTranslations: map[string]json.RawMessage{},
		PDFDrawings:     map[string]json.RawMessage{},
		PDFBookmarks:    map[string]json.RawMessage{},
		ChatMarks:       map[string]json.RawMessage{},
		ChatAnnotations: map[string]json.RawMessage{},
		InputHistory:    []string{},
	}

	type kindDocKey struct {
		kind   string
		docKey string
	}
	var pairs []kindDocKey
	rows, err := db.Query(`SELECT DISTINCT kind, doc_key FROM companion_doc_items ORDER BY kind ASC, doc_key ASC`)
	if err != nil {
		return payload, fmt.Errorf("read companion reader state keys: %w", err)
	}
	for rows.Next() {
		var p kindDocKey
		if scanErr := rows.Scan(&p.kind, &p.docKey); scanErr != nil {
			_ = rows.Close()
			return payload, fmt.Errorf("scan companion reader state keys: %w", scanErr)
		}
		pairs = append(pairs, p)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return payload, err
	}

	for _, p := range pairs {
		var target map[string]json.RawMessage
		switch p.kind {
		case companionReaderPDFMarksKind:
			target = payload.PDFMarks
		case companionReaderPDFTranslationsKind:
			target = payload.PDFTranslations
		case companionReaderPDFDrawingsKind:
			target = payload.PDFDrawings
		case companionReaderPDFBookmarksKind:
			target = payload.PDFBookmarks
		case companionReaderChatMarksKind:
			target = payload.ChatMarks
		case companionReaderChatAnnotationsKind:
			target = payload.ChatAnnotations
		default:
			continue
		}
		raw, ok, err := readCompanionDocItemsJSON(db, p.kind, p.docKey)
		if err != nil {
			return payload, fmt.Errorf("read companion reader state %s/%s: %w", p.kind, p.docKey, err)
		}
		if ok {
			target[p.docKey] = raw
		}
	}

	history, err := readCompanionInputHistory(db)
	if err != nil {
		return payload, fmt.Errorf("read companion input history: %w", err)
	}
	payload.InputHistory = history
	return payload, nil
}

func importCompanionReaderState(db *sql.DB, legacyPDFMarksJSON, legacyPDFTranslationsJSON, legacyInputHistoryJSON string) error {
	legacyPDFMarksJSON = strings.TrimSpace(legacyPDFMarksJSON)
	legacyPDFTranslationsJSON = strings.TrimSpace(legacyPDFTranslationsJSON)
	legacyInputHistoryJSON = strings.TrimSpace(legacyInputHistoryJSON)
	if legacyPDFMarksJSON == "" && legacyPDFTranslationsJSON == "" && legacyInputHistoryJSON == "" {
		return nil
	}
	if len(legacyPDFMarksJSON) > companionReaderValueMaxBytes ||
		len(legacyPDFTranslationsJSON) > companionReaderValueMaxBytes ||
		len(legacyInputHistoryJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion reader state import exceeds %d bytes", companionReaderValueMaxBytes)
	}
	now := companionReaderStateNow()
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin companion reader state import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if legacyPDFMarksJSON != "" {
		var doc map[string]json.RawMessage
		if json.Unmarshal([]byte(legacyPDFMarksJSON), &doc) != nil {
			return fmt.Errorf("companion pdf marks import must be a JSON object")
		}
		for path, rawMarks := range doc {
			key := companionReaderPathKey(path)
			if key == "" || len(key) > companionReaderKeyMaxBytes {
				continue
			}
			var marks []json.RawMessage
			if json.Unmarshal(rawMarks, &marks) != nil || len(marks) == 0 {
				continue
			}
			var existing int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM companion_doc_items WHERE kind = ? AND doc_key = ?`, companionReaderPDFMarksKind, key).Scan(&existing); err != nil {
				return fmt.Errorf("check companion pdf marks: %w", err)
			}
			if existing > 0 {
				continue
			}
			if err := replaceCompanionDocItemsTx(tx, companionReaderPDFMarksKind, key, marks, now); err != nil {
				return fmt.Errorf("import companion pdf marks: %w", err)
			}
		}
	}
	if legacyPDFTranslationsJSON != "" {
		var doc map[string]json.RawMessage
		if json.Unmarshal([]byte(legacyPDFTranslationsJSON), &doc) != nil {
			return fmt.Errorf("companion pdf translations import must be a JSON object")
		}
		for path, rawList := range doc {
			key := companionReaderPathKey(path)
			if key == "" || len(key) > companionReaderKeyMaxBytes {
				continue
			}
			var list []json.RawMessage
			if json.Unmarshal(rawList, &list) != nil || len(list) == 0 {
				continue
			}
			var existing int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM companion_doc_items WHERE kind = ? AND doc_key = ?`, companionReaderPDFTranslationsKind, key).Scan(&existing); err != nil {
				return fmt.Errorf("check companion pdf translations: %w", err)
			}
			if existing > 0 {
				continue
			}
			if err := replaceCompanionDocItemsTx(tx, companionReaderPDFTranslationsKind, key, list, now); err != nil {
				return fmt.Errorf("import companion pdf translations: %w", err)
			}
		}
	}
	if legacyInputHistoryJSON != "" {
		var rawEntries []json.RawMessage
		if json.Unmarshal([]byte(legacyInputHistoryJSON), &rawEntries) != nil {
			return fmt.Errorf("companion input history import must be a JSON array")
		}
		entries := make([]string, 0, len(rawEntries))
		for _, raw := range rawEntries {
			var text string
			if json.Unmarshal(raw, &text) == nil {
				entries = append(entries, text)
			}
		}
		entries = companionReaderNormalizeHistory(entries)
		if len(entries) > 0 {
			var existing int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM companion_input_history`).Scan(&existing); err != nil {
				return fmt.Errorf("check companion input history: %w", err)
			}
			if existing == 0 {
				if err := replaceCompanionInputHistoryTx(tx, entries, now); err != nil {
					return fmt.Errorf("import companion input history: %w", err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit companion reader state import: %w", err)
	}
	return nil
}

// SaveCompanionPdfMarks stores one document's highlights. An empty list removes
// the rows, which is what clearing every highlight means.
func (a *App) SaveCompanionPdfMarks(path, marksJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	marksJSON = strings.TrimSpace(marksJSON)
	if len(marksJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion pdf marks exceed %d bytes", companionReaderValueMaxBytes)
	}
	var marks []json.RawMessage
	if err := json.Unmarshal([]byte(marksJSON), &marks); err != nil {
		return fmt.Errorf("companion pdf marks must be a JSON array")
	}
	if len(marks) == 0 {
		return a.deleteCompanionReaderState(companionReaderPDFMarksKind, key)
	}
	return a.writeCompanionDocItems(companionReaderPDFMarksKind, key, marks)
}

// SaveCompanionPdfBookmarks stores one document's bookmarks. An empty list
// removes the rows, which is what clearing every bookmark means. Order in the
// array is the order the reader added them.
func (a *App) SaveCompanionPdfBookmarks(path, bookmarksJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	bookmarksJSON = strings.TrimSpace(bookmarksJSON)
	if len(bookmarksJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion pdf bookmarks exceed %d bytes", companionReaderValueMaxBytes)
	}
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(bookmarksJSON), &list); err != nil {
		return fmt.Errorf("companion pdf bookmarks must be a JSON array")
	}
	if len(list) == 0 {
		return a.deleteCompanionReaderState(companionReaderPDFBookmarksKind, key)
	}
	return a.writeCompanionDocItems(companionReaderPDFBookmarksKind, key, list)
}

// SaveCompanionPdfDrawings stores one document's freehand strokes and boxes.
// An empty list removes the rows, which is what clearing every drawing means.
func (a *App) SaveCompanionPdfDrawings(path, drawingsJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	drawingsJSON = strings.TrimSpace(drawingsJSON)
	if len(drawingsJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion pdf drawings exceed %d bytes", companionReaderValueMaxBytes)
	}
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(drawingsJSON), &list); err != nil {
		return fmt.Errorf("companion pdf drawings must be a JSON array")
	}
	if len(list) == 0 {
		return a.deleteCompanionReaderState(companionReaderPDFDrawingsKind, key)
	}
	return a.writeCompanionDocItems(companionReaderPDFDrawingsKind, key, list)
}

// SaveCompanionPdfTranslations stores one document's translations. An empty
// list removes the rows, which is what clearing every translation means.
func (a *App) SaveCompanionPdfTranslations(path, translationsJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	translationsJSON = strings.TrimSpace(translationsJSON)
	if len(translationsJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion pdf translations exceed %d bytes", companionReaderValueMaxBytes)
	}
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(translationsJSON), &list); err != nil {
		return fmt.Errorf("companion pdf translations must be a JSON array")
	}
	if len(list) == 0 {
		return a.deleteCompanionReaderState(companionReaderPDFTranslationsKind, key)
	}
	return a.writeCompanionDocItems(companionReaderPDFTranslationsKind, key, list)
}

// SaveCompanionChatMarks stores the highlights a reader placed on the agent's
// answers for one document. The answer text itself is transcript data and is
// not touched. An empty list removes the rows.
func (a *App) SaveCompanionChatMarks(path, marksJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	marksJSON = strings.TrimSpace(marksJSON)
	if len(marksJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion chat marks exceed %d bytes", companionReaderValueMaxBytes)
	}
	var marks []json.RawMessage
	if err := json.Unmarshal([]byte(marksJSON), &marks); err != nil {
		return fmt.Errorf("companion chat marks must be a JSON array")
	}
	if len(marks) == 0 {
		return a.deleteCompanionReaderState(companionReaderChatMarksKind, key)
	}
	return a.writeCompanionDocItems(companionReaderChatMarksKind, key, marks)
}

// SaveCompanionChatAnnotations stores the notes a reader placed on the agent's
// answers for one document. An empty list removes the rows. The answer text
// itself is not touched.
func (a *App) SaveCompanionChatAnnotations(path, notesJSON string) error {
	key := companionReaderPathKey(path)
	if key == "" || len(key) > companionReaderKeyMaxBytes {
		return fmt.Errorf("invalid companion document path")
	}
	notesJSON = strings.TrimSpace(notesJSON)
	if len(notesJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion chat annotations exceed %d bytes", companionReaderValueMaxBytes)
	}
	var notes []json.RawMessage
	if err := json.Unmarshal([]byte(notesJSON), &notes); err != nil {
		return fmt.Errorf("companion chat annotations must be a JSON array")
	}
	if len(notes) == 0 {
		return a.deleteCompanionReaderState(companionReaderChatAnnotationsKind, key)
	}
	return a.writeCompanionDocItems(companionReaderChatAnnotationsKind, key, notes)
}

// SaveCompanionInputHistory stores the composer's typed-question history. The
// caller sends the full list, newest last.
func (a *App) SaveCompanionInputHistory(historyJSON string) error {
	historyJSON = strings.TrimSpace(historyJSON)
	if len(historyJSON) > companionReaderValueMaxBytes {
		return fmt.Errorf("companion input history exceeds %d bytes", companionReaderValueMaxBytes)
	}
	var entries []string
	if err := json.Unmarshal([]byte(historyJSON), &entries); err != nil {
		return fmt.Errorf("companion input history must be a JSON array of strings")
	}
	entries = companionReaderNormalizeHistory(entries)
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return err
	}
	defer release()
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin companion input history save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceCompanionInputHistoryTx(tx, entries, companionReaderStateNow()); err != nil {
		if !testing.Testing() {
			closeCompanionReaderStateDBLocked()
		}
		return err
	}
	return tx.Commit()
}

func (a *App) writeCompanionDocItems(kind, key string, items []json.RawMessage) error {
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return err
	}
	defer release()
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin companion reader state save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceCompanionDocItemsTx(tx, kind, key, items, companionReaderStateNow()); err != nil {
		if !testing.Testing() {
			closeCompanionReaderStateDBLocked()
		}
		return fmt.Errorf("save companion reader state: %w", err)
	}
	return tx.Commit()
}

func (a *App) writeCompanionReaderState(kind, key, value string) error {
	if kind == companionReaderInputHistoryKind {
		return a.SaveCompanionInputHistory(value)
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(value), &items); err != nil {
		return fmt.Errorf("companion reader state %s must be a JSON array: %w", kind, err)
	}
	if len(items) == 0 {
		return a.deleteCompanionReaderState(kind, key)
	}
	return a.writeCompanionDocItems(kind, key, items)
}

func (a *App) readCompanionReaderValue(kind, key string) (string, bool, error) {
	if a == nil || strings.TrimSpace(kind) == "" || strings.TrimSpace(key) == "" {
		return "", false, nil
	}
	companionReaderStateMu.Lock()
	defer companionReaderStateMu.Unlock()
	db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
	if err != nil {
		return "", false, err
	}
	defer release()
	if kind == companionReaderInputHistoryKind {
		entries, err := readCompanionInputHistory(db)
		if err != nil {
			if !testing.Testing() {
				closeCompanionReaderStateDBLocked()
			}
			return "", false, fmt.Errorf("read companion input history: %w", err)
		}
		if len(entries) == 0 {
			return "", false, nil
		}
		encoded, err := json.Marshal(entries)
		if err != nil {
			return "", false, err
		}
		return string(encoded), true, nil
	}
	raw, ok, err := readCompanionDocItemsJSON(db, kind, key)
	if err != nil {
		if !testing.Testing() {
			closeCompanionReaderStateDBLocked()
		}
		return "", false, fmt.Errorf("read companion reader state: %w", err)
	}
	if !ok {
		return "", false, nil
	}
	return string(raw), true, nil
}

func (a *App) deleteCompanionReaderState(kind, key string) error {
	err := func() error {
		companionReaderStateMu.Lock()
		defer companionReaderStateMu.Unlock()
		db, release, err := acquireCompanionReaderStateDBLocked(a.companionReaderStateDBPath())
		if err != nil {
			return err
		}
		defer release()
		if kind == companionReaderInputHistoryKind {
			if _, err := db.Exec(`DELETE FROM companion_input_history`); err != nil {
				if !testing.Testing() {
					closeCompanionReaderStateDBLocked()
				}
				return fmt.Errorf("clear companion input history: %w", err)
			}
			return nil
		}
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin clear companion reader state: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`DELETE FROM companion_doc_items WHERE kind = ? AND doc_key = ?`, kind, key); err != nil {
			if !testing.Testing() {
				closeCompanionReaderStateDBLocked()
			}
			return fmt.Errorf("clear companion doc items: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM companion_doc_item_fields WHERE kind = ? AND doc_key = ?`, kind, key); err != nil {
			if !testing.Testing() {
				closeCompanionReaderStateDBLocked()
			}
			return fmt.Errorf("clear companion doc item fields: %w", err)
		}
		return tx.Commit()
	}()
	if err != nil {
		return err
	}
	// Drop the cached snapshot after the database lock is gone. Purge calls
	// this directly, so the open path cannot keep serving the deleted thread.
	if kind == companionReaderDiscussionNotesKind {
		a.rememberFileCompanionDiscussionNotes(key, nil)
	}
	return nil
}

type fileCompanionDiscussionNoteCacheHit struct {
	notes json.RawMessage
}

var (
	fileCompanionDiscussionNoteCacheMu sync.Mutex
	fileCompanionDiscussionNoteCache   sync.Map
)

// fileCompanionDiscussionNoteCacheCap bounds the per-document discussion
// snapshots kept in memory. A long-lived process opens many documents and each
// key carries the document's raw notes JSON.
const fileCompanionDiscussionNoteCacheCap = 64

func pruneFileCompanionDiscussionNoteCacheLocked(keepKey string) {
	count := 0
	fileCompanionDiscussionNoteCache.Range(func(_, _ any) bool {
		count++
		return true
	})
	excess := count - fileCompanionDiscussionNoteCacheCap
	if excess <= 0 {
		return
	}
	fileCompanionDiscussionNoteCache.Range(func(key, _ any) bool {
		if excess <= 0 {
			return false
		}
		if keepKey != "" && key == keepKey {
			return true
		}
		fileCompanionDiscussionNoteCache.Delete(key)
		excess--
		return true
	})
}

func (a *App) fileCompanionDiscussionNoteCacheKey(docKey string) string {
	dbPath := ""
	if a != nil {
		dbPath = a.companionReaderStateDBPath()
	}
	return dbPath + "\x00" + docKey
}

func (a *App) rememberFileCompanionDiscussionNotes(docKey string, notes json.RawMessage) {
	if a == nil || docKey == "" {
		return
	}
	fileCompanionDiscussionNoteCacheMu.Lock()
	key := a.fileCompanionDiscussionNoteCacheKey(docKey)
	fileCompanionDiscussionNoteCache.Store(key, fileCompanionDiscussionNoteCacheHit{notes: notes})
	pruneFileCompanionDiscussionNoteCacheLocked(key)
	fileCompanionDiscussionNoteCacheMu.Unlock()
}

func (a *App) cachedFileCompanionDiscussionNotes(docKey string) (json.RawMessage, bool) {
	if a == nil || docKey == "" {
		return nil, false
	}
	fileCompanionDiscussionNoteCacheMu.Lock()
	defer fileCompanionDiscussionNoteCacheMu.Unlock()
	hit, ok := fileCompanionDiscussionNoteCache.Load(a.fileCompanionDiscussionNoteCacheKey(docKey))
	if !ok {
		return nil, false
	}
	return hit.(fileCompanionDiscussionNoteCacheHit).notes, true
}

// storeFileCompanionDiscussionNotesIfAbsent keeps a save or delete that landed
// while this read was querying. The newer value wins.
func (a *App) storeFileCompanionDiscussionNotesIfAbsent(docKey string, notes json.RawMessage) (json.RawMessage, bool) {
	if a == nil || docKey == "" {
		return notes, false
	}
	fileCompanionDiscussionNoteCacheMu.Lock()
	defer fileCompanionDiscussionNoteCacheMu.Unlock()
	key := a.fileCompanionDiscussionNoteCacheKey(docKey)
	if hit, ok := fileCompanionDiscussionNoteCache.Load(key); ok {
		return hit.(fileCompanionDiscussionNoteCacheHit).notes, true
	}
	fileCompanionDiscussionNoteCache.Store(key, fileCompanionDiscussionNoteCacheHit{notes: notes})
	pruneFileCompanionDiscussionNoteCacheLocked(key)
	return notes, false
}
