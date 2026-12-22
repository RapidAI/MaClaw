package guiapp

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	conversationBucketHot     = 0
	conversationBucketArchive = 1
)

const conversationStateSchema = `
CREATE TABLE IF NOT EXISTS tab_conversation_state (
    tab_id TEXT PRIMARY KEY,
    version INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS tab_conversation_order (
    tab_id TEXT NOT NULL,
    bucket INTEGER NOT NULL,
    position INTEGER NOT NULL,
    message_id TEXT NOT NULL,
    PRIMARY KEY (tab_id, bucket, position)
);
CREATE INDEX IF NOT EXISTS idx_tab_conversation_order_msg ON tab_conversation_order(tab_id, message_id);
CREATE TABLE IF NOT EXISTS tab_conversation_messages (
    tab_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    payload_hash TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (tab_id, message_id)
);
CREATE TABLE IF NOT EXISTS tab_conversation_message_fields (
    tab_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    field_path TEXT NOT NULL,
    value_type TEXT NOT NULL,
    value_text TEXT NOT NULL DEFAULT '',
    value_number REAL NOT NULL DEFAULT 0,
    value_bool INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (tab_id, message_id, field_path)
);
`

func ensureConversationStateSchema(db *sql.DB) error {
	if _, err := db.Exec(conversationStateSchema); err != nil {
		return fmt.Errorf("session db conversation state schema: %w", err)
	}
	return migrateConversationStateRelationalSchema(db)
}

// migrateConversationStateRelationalSchema upgrades legacy tab_conversation_state
// (hot_ids_json / archive_ids_json) and tab_conversation_messages (payload_json)
// into normalized relational tables and rebuilds the parent tables without JSON columns.
func migrateConversationStateRelationalSchema(db *sql.DB) error {
	hasHotJSON, err := sqliteColumnExists(db, "tab_conversation_state", "hot_ids_json")
	if err != nil {
		return err
	}
	hasArchiveJSON, err := sqliteColumnExists(db, "tab_conversation_state", "archive_ids_json")
	if err != nil {
		return err
	}
	if hasHotJSON || hasArchiveJSON {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		type legacyState struct {
			tabID       string
			version     int64
			hotJSON     string
			archiveJSON string
			updatedAt   int64
		}
		rows, qerr := tx.Query(`SELECT tab_id, version, hot_ids_json, archive_ids_json, updated_at FROM tab_conversation_state`)
		if qerr != nil {
			_ = tx.Rollback()
			return qerr
		}
		var items []legacyState
		for rows.Next() {
			var item legacyState
			if err := rows.Scan(&item.tabID, &item.version, &item.hotJSON, &item.archiveJSON, &item.updatedAt); err != nil {
				rows.Close()
				_ = tx.Rollback()
				return err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = tx.Rollback()
			return err
		}
		rows.Close()

		for _, item := range items {
			var hotIDs, archiveIDs []string
			if strings.TrimSpace(item.hotJSON) != "" && item.hotJSON != "null" {
				_ = json.Unmarshal([]byte(item.hotJSON), &hotIDs)
			}
			if strings.TrimSpace(item.archiveJSON) != "" && item.archiveJSON != "null" {
				_ = json.Unmarshal([]byte(item.archiveJSON), &archiveIDs)
			}
			if err := replaceConversationOrderTx(tx, item.tabID, hotIDs, archiveIDs); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if _, err := tx.Exec(`CREATE TABLE tab_conversation_state_v2 (
			tab_id TEXT PRIMARY KEY,
			version INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`INSERT INTO tab_conversation_state_v2(tab_id, version, updated_at)
			SELECT tab_id, version, updated_at FROM tab_conversation_state`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DROP TABLE tab_conversation_state`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`ALTER TABLE tab_conversation_state_v2 RENAME TO tab_conversation_state`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}

	hasPayloadJSON, err := sqliteColumnExists(db, "tab_conversation_messages", "payload_json")
	if err != nil || !hasPayloadJSON {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	type legacyMsg struct {
		tabID   string
		msgID   string
		payload string
	}
	rows, qerr := tx.Query(`SELECT tab_id, message_id, payload_json FROM tab_conversation_messages`)
	if qerr != nil {
		_ = tx.Rollback()
		return qerr
	}
	var msgs []legacyMsg
	for rows.Next() {
		var item legacyMsg
		if err := rows.Scan(&item.tabID, &item.msgID, &item.payload); err != nil {
			rows.Close()
			_ = tx.Rollback()
			return err
		}
		msgs = append(msgs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		_ = tx.Rollback()
		return err
	}
	rows.Close()

	if _, err := tx.Exec(`CREATE TABLE tab_conversation_messages_v2 (
		tab_id TEXT NOT NULL,
		message_id TEXT NOT NULL,
		payload_hash TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (tab_id, message_id)
	)`); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DROP TABLE tab_conversation_messages`); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE tab_conversation_messages_v2 RENAME TO tab_conversation_messages`); err != nil {
		_ = tx.Rollback()
		return err
	}
	writer := conversationRelationalWriter{q: tx}
	for _, item := range msgs {
		if err := writer.upsert(item.tabID, item.msgID, item.payload, ""); err != nil {
			writer.close()
			_ = tx.Rollback()
			return err
		}
	}
	writer.close()
	return tx.Commit()
}

type conversationSQL interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
	Exec(query string, args ...any) (sql.Result, error)
	Prepare(query string) (*sql.Stmt, error)
}

var errConversationVersionConflict = errors.New("project tab conversation version conflict")

// conversationStateRow is the versioned manifest for one tab's transcript.
// Message bodies live in normalized relational rows; hot and archived order
// lists live in tab_conversation_order.
type conversationStateRow struct {
	Version    int64
	HotIDs     []string
	ArchiveIDs []string
}

func conversationPayloadHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

// conversationStorageKeyForMessage returns the stable key for one message.
// Messages with an id use that id; id-less legacy messages fall back to a
// content hash so moving between hot tail and archive keeps the same row.
func conversationStorageKeyForMessage(raw interface{}) string {
	if id := strings.TrimSpace(conversationMessageID(raw)); id != "" {
		return "id:" + id
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return "anon:invalid"
	}
	sum := sha256.Sum256(encoded)
	return "anon:" + hex.EncodeToString(sum[:16])
}

func conversationStorageKeyFromID(id string) string {
	return "id:" + strings.TrimSpace(id)
}

func conversationStorageKeysAndPayloads(messages []interface{}) ([]string, map[string]string, error) {
	keys := make([]string, len(messages))
	payloads := make(map[string]string, len(messages))
	used := make(map[string]int, len(messages))
	for i, raw := range messages {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal conversation message %d: %w", i, err)
		}
		base := "id:" + strings.TrimSpace(conversationMessageID(raw))
		if strings.TrimSpace(conversationMessageID(raw)) == "" {
			sum := sha256.Sum256(encoded)
			base = "anon:" + hex.EncodeToString(sum[:16])
		}
		used[base]++
		key := base
		if used[base] > 1 {
			key = fmt.Sprintf("%s#dup:%d", base, used[base])
		}
		keys[i] = key
		payloads[key] = string(encoded)
	}
	return keys, payloads, nil
}

func loadConversationBucketIDs(q conversationSQL, tabID string, bucket int) ([]string, error) {
	rows, err := q.Query(`SELECT message_id FROM tab_conversation_order WHERE tab_id = ? AND bucket = ? ORDER BY position ASC`, tabID, bucket)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var msgID string
		if err := rows.Scan(&msgID); err != nil {
			return nil, err
		}
		ids = append(ids, msgID)
	}
	return ids, rows.Err()
}

func loadConversationStateRow(q conversationSQL, tabID string) (conversationStateRow, bool, error) {
	var row conversationStateRow
	err := q.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&row.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return conversationStateRow{}, false, nil
	}
	if err != nil {
		return conversationStateRow{}, false, err
	}
	row.HotIDs = []string{}
	row.ArchiveIDs = []string{}
	rows, err := q.Query(`SELECT bucket, message_id FROM tab_conversation_order WHERE tab_id = ? ORDER BY bucket ASC, position ASC`, tabID)
	if err != nil {
		return conversationStateRow{}, true, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket int
		var msgID string
		if err := rows.Scan(&bucket, &msgID); err != nil {
			return conversationStateRow{}, true, err
		}
		if bucket == conversationBucketArchive {
			row.ArchiveIDs = append(row.ArchiveIDs, msgID)
		} else {
			row.HotIDs = append(row.HotIDs, msgID)
		}
	}
	return row, true, rows.Err()
}

type conversationRelationalWriter struct {
	q                conversationSQL
	upsertMsgStmt    *sql.Stmt
	deleteFieldsStmt *sql.Stmt
	insertFieldStmt  *sql.Stmt
}

func (w *conversationRelationalWriter) close() {
	for _, stmt := range []*sql.Stmt{w.upsertMsgStmt, w.deleteFieldsStmt, w.insertFieldStmt} {
		if stmt != nil {
			_ = stmt.Close()
		}
	}
}

func (w *conversationRelationalWriter) upsert(tabID, msgID, raw, precomputedHash string) error {
	var decoded interface{}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return fmt.Errorf("decode conversation message %q for relational storage: %w", msgID, err)
	}
	fields, err := flattenSQLiteValueFields(decoded)
	if err != nil {
		return err
	}
	hash := precomputedHash
	if hash == "" {
		hash = conversationPayloadHash(raw)
	}
	if w.upsertMsgStmt == nil {
		w.upsertMsgStmt, err = w.q.Prepare(`INSERT INTO tab_conversation_messages(tab_id, message_id, payload_hash) VALUES(?,?,?)
			ON CONFLICT(tab_id, message_id) DO UPDATE SET payload_hash = excluded.payload_hash`)
		if err != nil {
			return err
		}
	}
	if _, err := w.upsertMsgStmt.Exec(tabID, msgID, hash); err != nil {
		return err
	}
	if w.deleteFieldsStmt == nil {
		w.deleteFieldsStmt, err = w.q.Prepare(`DELETE FROM tab_conversation_message_fields WHERE tab_id = ? AND message_id = ?`)
		if err != nil {
			return err
		}
	}
	if _, err := w.deleteFieldsStmt.Exec(tabID, msgID); err != nil {
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	if w.insertFieldStmt == nil {
		w.insertFieldStmt, err = w.q.Prepare(`INSERT INTO tab_conversation_message_fields(tab_id, message_id, field_path, value_type, value_text, value_number, value_bool)
			VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
	}
	for _, f := range fields {
		boolInt := 0
		if f.Bool {
			boolInt = 1
		}
		if _, err := w.insertFieldStmt.Exec(tabID, msgID, f.Path, f.Kind, f.Text, f.Number, boolInt); err != nil {
			return err
		}
	}
	return nil
}

func upsertConversationMessageRelational(q conversationSQL, tabID, msgID, raw string) error {
	writer := conversationRelationalWriter{q: q}
	defer writer.close()
	return writer.upsert(tabID, msgID, raw, "")
}

func loadConversationPayloadHashes(q conversationSQL, tabID string, ids []string) (map[string]string, error) {
	result := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	const chunkSize = 300
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, tabID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := q.Query(`SELECT message_id, payload_hash FROM tab_conversation_messages WHERE tab_id = ? AND message_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, hash string
			if err := rows.Scan(&id, &hash); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[id] = hash
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}

func loadConversationValueMap(q conversationSQL, tabID string, ids []string) (map[string]interface{}, error) {
	result := make(map[string]interface{}, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	seen := make(map[string]struct{}, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	const chunkSize = 300
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, tabID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := q.Query(`SELECT message_id, field_path, value_type, value_text, value_number, value_bool
			FROM tab_conversation_message_fields
			WHERE tab_id = ? AND message_id IN (`+placeholders+`)
			ORDER BY message_id ASC, field_path ASC`, args...)
		if err != nil {
			return nil, err
		}
		var currentID string
		hasCurrent := false
		currentFields := make([]sqliteValueField, 0, 32)
		flushCurrent := func() error {
			if !hasCurrent || len(currentFields) == 0 {
				return nil
			}
			if len(currentFields) == 1 && currentFields[0].Path == "" {
				result[currentID] = sqliteValueFromField(currentFields[0])
				return nil
			}
			m, uErr := unflattenSQLiteValueFields(currentFields)
			if uErr != nil {
				return fmt.Errorf("reconstruct conversation message %q: %w", currentID, uErr)
			}
			result[currentID] = m
			return nil
		}
		for rows.Next() {
			var msgID string
			var f sqliteValueField
			var boolInt int
			if err := rows.Scan(&msgID, &f.Path, &f.Kind, &f.Text, &f.Number, &boolInt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if hasCurrent && msgID != currentID {
				if err := flushCurrent(); err != nil {
					_ = rows.Close()
					return nil, err
				}
				currentFields = currentFields[:0]
			}
			currentID = msgID
			hasCurrent = true
			f.Bool = boolInt != 0
			currentFields = append(currentFields, f)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if err := flushCurrent(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func loadConversationValuesInOrder(q conversationSQL, tabID string, ids []string) ([]interface{}, error) {
	if len(ids) == 0 {
		return []interface{}{}, nil
	}
	values, err := loadConversationValueMap(q, tabID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		val, ok := values[id]
		if !ok {
			return nil, fmt.Errorf("conversation message %q missing for tab %q", id, tabID)
		}
		out = append(out, val)
	}
	return out, nil
}

func legacySessionConversationPayloads(q conversationSQL, tabID string) ([]string, map[string]string, error) {
	var raw string
	err := q.QueryRow(`SELECT conversation_json FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, map[string]string{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(raw) == "" || raw == "null" {
		return []string{}, map[string]string{}, nil
	}
	var messages []interface{}
	if err := json.Unmarshal([]byte(raw), &messages); err != nil {
		return nil, nil, fmt.Errorf("decode legacy session %s: %w", tabID, err)
	}
	return conversationStorageKeysAndPayloads(messages)
}

func legacyConversationArchivePayloads(q conversationSQL, tabID string) ([]string, map[string]string, error) {
	var raw string
	err := q.QueryRow(`SELECT messages_json FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, map[string]string{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(raw) == "" || raw == "null" {
		return []string{}, map[string]string{}, nil
	}
	var messages []interface{}
	if err := json.Unmarshal([]byte(raw), &messages); err != nil {
		// A corrupted legacy archive is treated as empty, matching the old
		// archive reader's ignore-on-decode-failure behavior.
		return []string{}, map[string]string{}, nil
	}
	return conversationStorageKeysAndPayloads(messages)
}

type conversationStateWrite struct {
	ReplaceHot     bool
	HotIDs         []string
	ReplaceArchive bool
	ArchiveIDs     []string
	// Upserts maps storage keys to full message JSON. When DiffUpserts is true
	// unchanged payload rows are skipped by comparing against the stored hash.
	Upserts         map[string]string
	DiffUpserts     bool
	Session         *TabSessionData
	ExpectedVersion *int64
}

func replaceConversationBucketOrderTx(q conversationSQL, tabID string, bucket int, ids []string) error {
	if _, err := q.Exec(`DELETE FROM tab_conversation_order WHERE tab_id = ? AND bucket = ?`, tabID, bucket); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	stmt, err := q.Prepare(`INSERT INTO tab_conversation_order(tab_id, bucket, position, message_id) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for pos, id := range ids {
		if _, err := stmt.Exec(tabID, bucket, pos, id); err != nil {
			return err
		}
	}
	return nil
}

func replaceConversationOrderTx(q conversationSQL, tabID string, hotIDs, archiveIDs []string) error {
	if err := replaceConversationBucketOrderTx(q, tabID, conversationBucketHot, hotIDs); err != nil {
		return err
	}
	return replaceConversationBucketOrderTx(q, tabID, conversationBucketArchive, archiveIDs)
}

func conversationStringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeConversationStateRowSelective(q conversationSQL, tabID string, writeHot bool, hotIDs []string, writeArchive bool, archiveIDs []string, version int64, updatedAt time.Time) error {
	if _, err := q.Exec(`INSERT INTO tab_conversation_state(tab_id, version, updated_at)
		VALUES(?,?,?)
		ON CONFLICT(tab_id) DO UPDATE SET
			version = excluded.version,
			updated_at = excluded.updated_at`,
		tabID, version, updatedAt.UnixNano()); err != nil {
		return err
	}
	if writeHot {
		if err := replaceConversationBucketOrderTx(q, tabID, conversationBucketHot, hotIDs); err != nil {
			return err
		}
	}
	if writeArchive {
		if err := replaceConversationBucketOrderTx(q, tabID, conversationBucketArchive, archiveIDs); err != nil {
			return err
		}
	}
	return nil
}

func writeConversationStateRow(q conversationSQL, tabID string, hotIDs, archiveIDs []string, version int64, updatedAt time.Time) error {
	return writeConversationStateRowSelective(q, tabID, true, hotIDs, true, archiveIDs, version, updatedAt)
}

func deleteConversationPayloadKeys(q conversationSQL, tabID string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	const chunkSize = 300
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		chunk := keys[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, tabID)
		for _, key := range chunk {
			args = append(args, key)
		}
		if _, err := q.Exec(`DELETE FROM tab_conversation_message_fields WHERE tab_id = ? AND message_id IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
		if _, err := q.Exec(`DELETE FROM tab_conversation_messages WHERE tab_id = ? AND message_id IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// applyConversationStateWriteTx atomically advances the tab's conversation
// version, updates only changed message rows, and optionally rewrites
// the session metadata row. Callers hold the database transaction.
func applyConversationStateWriteTx(tx *sql.Tx, tabID string, w conversationStateWrite) (int64, error) {
	cur, stateExists, err := loadConversationStateRow(tx, tabID)
	if err != nil {
		return 0, err
	}
	baseVersion := int64(0)
	if stateExists {
		baseVersion = cur.Version
	}
	if w.ExpectedVersion != nil && *w.ExpectedVersion != baseVersion {
		return baseVersion, errConversationVersionConflict
	}
	hotIDs := cur.HotIDs
	archiveIDs := cur.ArchiveIDs
	upserts := make(map[string]string, len(w.Upserts))
	for key, raw := range w.Upserts {
		upserts[key] = raw
	}
	if !stateExists {
		if !w.ReplaceHot {
			legacyHotIDs, legacyPayloads, err := legacySessionConversationPayloads(tx, tabID)
			if err != nil {
				return 0, err
			}
			hotIDs = legacyHotIDs
			for key, raw := range legacyPayloads {
				if _, exists := upserts[key]; !exists {
					upserts[key] = raw
				}
			}
		}
		if !w.ReplaceArchive {
			legacyArchiveIDs, legacyPayloads, err := legacyConversationArchivePayloads(tx, tabID)
			if err != nil {
				return 0, err
			}
			archiveIDs = legacyArchiveIDs
			for key, raw := range legacyPayloads {
				if _, exists := upserts[key]; !exists {
					upserts[key] = raw
				}
			}
		}
	}
	if w.ReplaceHot {
		hotIDs = append([]string{}, w.HotIDs...)
	}
	if w.ReplaceArchive {
		archiveIDs = append([]string{}, w.ArchiveIDs...)
	}
	newUnion := make(map[string]struct{}, len(hotIDs)+len(archiveIDs))
	for _, id := range hotIDs {
		newUnion[id] = struct{}{}
	}
	for _, id := range archiveIDs {
		newUnion[id] = struct{}{}
	}
	writeKeys := make([]string, 0, len(upserts))
	for key := range upserts {
		if _, ok := newUnion[key]; !ok {
			continue
		}
		writeKeys = append(writeKeys, key)
	}
	sort.Strings(writeKeys)
	existingHashes := map[string]string{}
	if w.DiffUpserts && len(writeKeys) > 0 {
		existingHashes, err = loadConversationPayloadHashes(tx, tabID, writeKeys)
		if err != nil {
			return 0, err
		}
	}
	writer := conversationRelationalWriter{q: tx}
	defer writer.close()
	for _, key := range writeKeys {
		raw := upserts[key]
		hash := ""
		if w.DiffUpserts {
			hash = conversationPayloadHash(raw)
			if existingHashes[key] != "" && existingHashes[key] == hash {
				continue
			}
		}
		if err := writer.upsert(tabID, key, raw, hash); err != nil {
			return 0, err
		}
	}
	if stateExists {
		oldUnion := make(map[string]struct{}, len(cur.HotIDs)+len(cur.ArchiveIDs))
		for _, id := range cur.HotIDs {
			oldUnion[id] = struct{}{}
		}
		for _, id := range cur.ArchiveIDs {
			oldUnion[id] = struct{}{}
		}
		orphans := make([]string, 0)
		for key := range oldUnion {
			if _, ok := newUnion[key]; !ok {
				orphans = append(orphans, key)
			}
		}
		if err := deleteConversationPayloadKeys(tx, tabID, orphans); err != nil {
			return 0, err
		}
	}
	newVersion := baseVersion + 1
	now := time.Now()
	writeHotOrder := !stateExists || (w.ReplaceHot && !conversationStringSlicesEqual(cur.HotIDs, hotIDs))
	writeArchiveOrder := !stateExists || (w.ReplaceArchive && !conversationStringSlicesEqual(cur.ArchiveIDs, archiveIDs))
	if err := writeConversationStateRowSelective(tx, tabID, writeHotOrder, hotIDs, writeArchiveOrder, archiveIDs, newVersion, now); err != nil {
		return 0, err
	}
	// The normalized state is now authoritative; drop any legacy SQLite blob
	// for this tab so the database does not retain two copies.
	if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, tabID); err != nil {
		return 0, err
	}
	if w.Session != nil {
		if err := writeTabSession(tx, w.Session, "[]", len(hotIDs), now); err != nil {
			return 0, err
		}
	} else {
		if _, err := tx.Exec(`UPDATE tab_sessions SET conversation_json = '[]', conversation_count = ?, updated_at = ? WHERE tab_id = ?`,
			len(hotIDs), now.UnixNano(), tabID); err != nil {
			return 0, err
		}
	}
	return newVersion, nil
}

func (p *ProjectTabSessionPersist) applyConversationStateDB(tabID string, w conversationStateWrite) (int64, error) {
	if p == nil {
		return 0, fmt.Errorf("session persist is nil")
	}
	var version int64
	err := p.withSessionDB(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		version, err = applyConversationStateWriteTx(tx, tabID, w)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
	return version, err
}

// ConversationState returns the current versioned hot/archive id manifests.
func (p *ProjectTabSessionPersist) ConversationState(tabID string) (hotIDs, archiveIDs []string, version int64, exists bool, err error) {
	if p == nil {
		return nil, nil, 0, false, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	err = p.withSessionDB(func(db *sql.DB) error {
		state, ok, stateErr := loadConversationStateRow(db, tabID)
		if stateErr != nil {
			return stateErr
		}
		if !ok {
			return nil
		}
		exists = true
		version = state.Version
		hotIDs = append([]string{}, state.HotIDs...)
		archiveIDs = append([]string{}, state.ArchiveIDs...)
		return nil
	})
	return hotIDs, archiveIDs, version, exists, err
}

func (p *ProjectTabSessionPersist) ConversationVersion(tabID string) (int64, error) {
	if p == nil {
		return 0, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	var version int64
	err := p.withSessionDB(func(db *sql.DB) error {
		qErr := db.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&version)
		if errors.Is(qErr, sql.ErrNoRows) {
			version = 0
			return nil
		}
		return qErr
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// ConversationMeta reads the version, archive count and clear fence together
// for a versioned load response via direct SQL aggregation (without decoding
// full ID lists or message payloads).
func (p *ProjectTabSessionPersist) ConversationMeta(tabID string) (version int64, archiveCount int, clearedAt int64, err error) {
	if p == nil {
		return 0, 0, 0, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	err = p.withSessionDB(func(db *sql.DB) error {
		verErr := db.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&version)
		if verErr == nil {
			if cErr := db.QueryRow(`SELECT COUNT(*) FROM tab_conversation_order WHERE tab_id = ? AND bucket = ?`, tabID, conversationBucketArchive).Scan(&archiveCount); cErr != nil {
				return cErr
			}
		} else if errors.Is(verErr, sql.ErrNoRows) {
			var legacyCount int
			countErr := db.QueryRow(`SELECT message_count FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&legacyCount)
			if countErr == nil {
				archiveCount = legacyCount
			} else if !errors.Is(countErr, sql.ErrNoRows) {
				return countErr
			}
		} else {
			return verErr
		}
		clearErr := db.QueryRow(`SELECT conversation_cleared_at FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&clearedAt)
		if clearErr != nil && !errors.Is(clearErr, sql.ErrNoRows) {
			return clearErr
		}
		return nil
	})
	return version, archiveCount, clearedAt, err
}

// LoadConversationArchivePage loads a page of archived conversation messages on demand
// using SQL LIMIT/OFFSET on tab_conversation_order rather than loading all archived messages.
func (p *ProjectTabSessionPersist) LoadConversationArchivePage(tabID string, limit, offset int) ([]interface{}, error) {
	if p == nil || limit <= 0 {
		return []interface{}{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	var out []interface{}
	err := p.withSessionDB(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT message_id FROM tab_conversation_order
			WHERE tab_id = ? AND bucket = ?
			ORDER BY position ASC LIMIT ? OFFSET ?`, tabID, conversationBucketArchive, limit, offset)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		out, err = loadConversationValuesInOrder(db, tabID, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LoadVersionedConversationSnapshot reads the normalized hot transcript and
// its version/archive/clear metadata in one read transaction. It returns
// exists=false for legacy rows that have no normalized state yet, letting the
// caller use the legacy load/migration path.
func (p *ProjectTabSessionPersist) LoadVersionedConversationSnapshot(tabID string) (messages []interface{}, version int64, archiveCount int, clearedAt int64, exists bool, err error) {
	if p == nil {
		return nil, 0, 0, 0, false, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	err = p.withSessionDB(func(db *sql.DB) error {
		tx, txErr := db.Begin()
		if txErr != nil {
			return txErr
		}
		defer func() { _ = tx.Rollback() }()
		verErr := tx.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&version)
		if errors.Is(verErr, sql.ErrNoRows) {
			return nil
		}
		if verErr != nil {
			return verErr
		}
		exists = true
		if cErr := tx.QueryRow(`SELECT COUNT(*) FROM tab_conversation_order WHERE tab_id = ? AND bucket = ?`, tabID, conversationBucketArchive).Scan(&archiveCount); cErr != nil {
			return cErr
		}
		hotIDs, idErr := loadConversationBucketIDs(tx, tabID, conversationBucketHot)
		if idErr != nil {
			return idErr
		}
		messages, idErr = loadConversationValuesInOrder(tx, tabID, hotIDs)
		if idErr != nil {
			return idErr
		}
		clearErr := tx.QueryRow(`SELECT conversation_cleared_at FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&clearedAt)
		if clearErr != nil && !errors.Is(clearErr, sql.ErrNoRows) {
			return clearErr
		}
		return tx.Commit()
	})
	if err != nil || !exists {
		return nil, version, archiveCount, clearedAt, exists, err
	}
	if messages == nil {
		messages = []interface{}{}
	}
	return messages, version, archiveCount, clearedAt, true, nil
}

// SessionProjectPaths reads only the project_path column for the given tab ids.
// Callers that probe optional archive tabs can check ownership without decoding
// their conversation payloads.
func (p *ProjectTabSessionPersist) SessionProjectPaths(tabIDs []string) (map[string]string, error) {
	result := make(map[string]string, len(tabIDs))
	if p == nil || len(tabIDs) == 0 {
		return result, nil
	}
	seen := make(map[string]struct{}, len(tabIDs))
	unique := make([]string, 0, len(tabIDs))
	for _, rawID := range tabIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return result, nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	err := p.withSessionDB(func(db *sql.DB) error {
		const chunkSize = 300
		for start := 0; start < len(unique); start += chunkSize {
			end := start + chunkSize
			if end > len(unique) {
				end = len(unique)
			}
			chunk := unique[start:end]
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, 0, len(chunk))
			for _, id := range chunk {
				args = append(args, id)
			}
			rows, err := db.Query(`SELECT tab_id, project_path FROM tab_sessions WHERE tab_id IN (`+placeholders+`)`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id, projectPath string
				if err := rows.Scan(&id, &projectPath); err != nil {
					_ = rows.Close()
					return err
				}
				result[id] = projectPath
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
		}
		return nil
	})
	return result, err
}

// LoadConversationPayloadHashes reads stored SHA-256 payload hashes for the given
// storage keys directly from tab_conversation_messages without scanning field rows.
func (p *ProjectTabSessionPersist) LoadConversationPayloadHashes(tabID string, keys []string) (map[string]string, error) {
	if p == nil || len(keys) == 0 {
		return map[string]string{}, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	var hashes map[string]string
	err := p.withSessionDB(func(db *sql.DB) error {
		var loadErr error
		hashes, loadErr = loadConversationPayloadHashes(db, tabID, keys)
		return loadErr
	})
	if hashes == nil {
		hashes = map[string]string{}
	}
	return hashes, err
}

// FindConversationCodingTimelineKeys returns the subset of keys (preserving input
// order) that have a non-empty codingTimeline field in tab_conversation_message_fields.
// Uses the (tab_id, message_id, field_path) primary key for direct B-tree range seeks.
func (p *ProjectTabSessionPersist) FindConversationCodingTimelineKeys(tabID string, keys []string) ([]string, error) {
	if p == nil || len(keys) == 0 {
		return nil, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	const timelinePrefix = "/m14:codingTimeline"
	const timelineChildStart = "/m14:codingTimeline/"
	const timelineChildEnd = "/m14:codingTimeline0"
	matched := make(map[string]struct{})
	err := p.withSessionDB(func(db *sql.DB) error {
		const chunkSize = 300
		for start := 0; start < len(keys); start += chunkSize {
			end := start + chunkSize
			if end > len(keys) {
				end = len(keys)
			}
			chunk := keys[start:end]
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, 0, len(chunk)+4)
			args = append(args, tabID)
			for _, id := range chunk {
				args = append(args, id)
			}
			args = append(args, timelineChildStart, timelineChildEnd, timelinePrefix)
			rows, qErr := db.Query(`SELECT DISTINCT message_id
				FROM tab_conversation_message_fields
				WHERE tab_id = ? AND message_id IN (`+placeholders+`)
				  AND ((field_path >= ? AND field_path < ?) OR (field_path = ? AND value_type NOT IN ('z', 'a', 'm')))`, args...)
			if qErr != nil {
				return qErr
			}
			for rows.Next() {
				var msgID string
				if scanErr := rows.Scan(&msgID); scanErr != nil {
					_ = rows.Close()
					return scanErr
				}
				matched[msgID] = struct{}{}
			}
			if rowsErr := rows.Err(); rowsErr != nil {
				_ = rows.Close()
				return rowsErr
			}
			_ = rows.Close()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(matched) == 0 {
		return nil, nil
	}
	ordered := make([]string, 0, len(matched))
	for _, key := range keys {
		if _, ok := matched[key]; ok {
			ordered = append(ordered, key)
		}
	}
	return ordered, nil
}

// LoadConversationValues reads decoded message values for the given storage keys
// without an intermediate JSON marshal/unmarshal round-trip.
func (p *ProjectTabSessionPersist) LoadConversationValues(tabID string, keys []string) (map[string]interface{}, error) {
	if p == nil || len(keys) == 0 {
		return map[string]interface{}{}, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	var values map[string]interface{}
	err := p.withSessionDB(func(db *sql.DB) error {
		var loadErr error
		values, loadErr = loadConversationValueMap(db, tabID, keys)
		return loadErr
	})
	if values == nil {
		values = map[string]interface{}{}
	}
	return values, err
}

// LoadConversationPayloads reads canonical payload JSON for the given storage keys.
func (p *ProjectTabSessionPersist) LoadConversationPayloads(tabID string, keys []string) (map[string]string, error) {
	if p == nil {
		return map[string]string{}, nil
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	payloads := map[string]string{}
	err := p.withSessionDB(func(db *sql.DB) error {
		values, loadErr := loadConversationValueMap(db, tabID, keys)
		if loadErr != nil {
			return loadErr
		}
		for id, val := range values {
			encoded, mErr := json.Marshal(val)
			if mErr != nil {
				return fmt.Errorf("encode conversation message %q: %w", id, mErr)
			}
			payloads[id] = string(encoded)
		}
		return nil
	})
	return payloads, err
}

// SaveConversationState atomically commits a versioned conversation mutation.
func (p *ProjectTabSessionPersist) SaveConversationState(tabID string, w conversationStateWrite) (int64, error) {
	if p == nil {
		return 0, fmt.Errorf("session persist is nil")
	}
	p.mu.RLock()
	tabLock := p.sessionTabLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		p.mu.RUnlock()
	}()
	return p.applyConversationStateDB(tabID, w)
}
