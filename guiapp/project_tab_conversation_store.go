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

const conversationStateSchema = `
CREATE TABLE IF NOT EXISTS tab_conversation_state (
    tab_id TEXT PRIMARY KEY,
    version INTEGER NOT NULL DEFAULT 0,
    hot_ids_json TEXT NOT NULL DEFAULT '[]',
    archive_ids_json TEXT NOT NULL DEFAULT '[]',
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS tab_conversation_messages (
    tab_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    PRIMARY KEY (tab_id, message_id)
);
`

func ensureConversationStateSchema(db *sql.DB) error {
	if _, err := db.Exec(conversationStateSchema); err != nil {
		return fmt.Errorf("session db conversation state schema: %w", err)
	}
	return nil
}

type conversationSQL interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
	Exec(query string, args ...any) (sql.Result, error)
}

var errConversationVersionConflict = errors.New("project tab conversation version conflict")

// conversationStateRow is the versioned manifest for one tab's transcript.
// Message bodies live once in tab_conversation_messages; hot and archived
// order lists only carry storage keys, so appending/updating a token does not
// rewrite the full conversation JSON blob.
type conversationStateRow struct {
	Version    int64
	HotIDs     []string
	ArchiveIDs []string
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

func encodeConversationIDs(ids []string) (string, error) {
	if ids == nil {
		ids = []string{}
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func loadConversationStateRow(q conversationSQL, tabID string) (conversationStateRow, bool, error) {
	var row conversationStateRow
	var hotJSON, archiveJSON string
	err := q.QueryRow(`SELECT version, hot_ids_json, archive_ids_json FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&row.Version, &hotJSON, &archiveJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return conversationStateRow{}, false, nil
	}
	if err != nil {
		return conversationStateRow{}, false, err
	}
	if strings.TrimSpace(hotJSON) != "" && hotJSON != "null" {
		if err := json.Unmarshal([]byte(hotJSON), &row.HotIDs); err != nil {
			return conversationStateRow{}, true, fmt.Errorf("decode hot ids for %s: %w", tabID, err)
		}
	}
	if strings.TrimSpace(archiveJSON) != "" && archiveJSON != "null" {
		if err := json.Unmarshal([]byte(archiveJSON), &row.ArchiveIDs); err != nil {
			return conversationStateRow{}, true, fmt.Errorf("decode archive ids for %s: %w", tabID, err)
		}
	}
	if row.HotIDs == nil {
		row.HotIDs = []string{}
	}
	if row.ArchiveIDs == nil {
		row.ArchiveIDs = []string{}
	}
	return row, true, nil
}

func loadConversationPayloadMap(q conversationSQL, tabID string, ids []string) (map[string]string, error) {
	result := make(map[string]string, len(ids))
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
		rows, err := q.Query(`SELECT message_id, payload_json FROM tab_conversation_messages WHERE tab_id = ? AND message_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, payload string
			if err := rows.Scan(&id, &payload); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[id] = payload
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}

func loadRawPayloadsInOrder(q conversationSQL, tabID string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	payloads, err := loadConversationPayloadMap(q, tabID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		raw, ok := payloads[id]
		if !ok {
			return nil, fmt.Errorf("conversation message %q missing for tab %q", id, tabID)
		}
		out = append(out, raw)
	}
	return out, nil
}

func decodeRawConversationPayloads(raws []string) ([]interface{}, error) {
	out := make([]interface{}, 0, len(raws))
	for i, raw := range raws {
		var message interface{}
		if err := json.Unmarshal([]byte(raw), &message); err != nil {
			return nil, fmt.Errorf("decode conversation message %d: %w", i, err)
		}
		out = append(out, message)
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
	// unchanged payload rows are skipped by comparing against the stored text.
	Upserts         map[string]string
	DiffUpserts     bool
	Session         *TabSessionData
	ExpectedVersion *int64
}

func writeConversationStateRow(q conversationSQL, tabID string, hotIDs, archiveIDs []string, version int64, updatedAt time.Time) error {
	hotJSON, err := encodeConversationIDs(hotIDs)
	if err != nil {
		return err
	}
	archiveJSON, err := encodeConversationIDs(archiveIDs)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO tab_conversation_state(tab_id, version, hot_ids_json, archive_ids_json, updated_at)
		VALUES(?,?,?,?,?)
		ON CONFLICT(tab_id) DO UPDATE SET
			version = excluded.version,
			hot_ids_json = excluded.hot_ids_json,
			archive_ids_json = excluded.archive_ids_json,
			updated_at = excluded.updated_at`,
		tabID, version, hotJSON, archiveJSON, updatedAt.UnixNano())
	return err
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
		if _, err := q.Exec(`DELETE FROM tab_conversation_messages WHERE tab_id = ? AND message_id IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// applyConversationStateWriteTx atomically advances the tab's conversation
// version, updates only changed message payload rows, and optionally rewrites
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
	existing := map[string]string{}
	if w.DiffUpserts && len(writeKeys) > 0 {
		existing, err = loadConversationPayloadMap(tx, tabID, writeKeys)
		if err != nil {
			return 0, err
		}
	}
	for _, key := range writeKeys {
		raw := upserts[key]
		if w.DiffUpserts && existing[key] == raw {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO tab_conversation_messages(tab_id, message_id, payload_json) VALUES(?,?,?)
			ON CONFLICT(tab_id, message_id) DO UPDATE SET payload_json = excluded.payload_json`,
			tabID, key, raw); err != nil {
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
	if err := writeConversationStateRow(tx, tabID, hotIDs, archiveIDs, newVersion, now); err != nil {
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
	_, _, version, exists, err := p.ConversationState(tabID)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	return version, nil
}

// ConversationMeta reads the version, archive count and clear fence together
// for a versioned load response, using one lock and one database callback.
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
		state, exists, stateErr := loadConversationStateRow(db, tabID)
		if stateErr != nil {
			return stateErr
		}
		if exists {
			version = state.Version
			archiveCount = len(state.ArchiveIDs)
		} else {
			var legacyCount int
			countErr := db.QueryRow(`SELECT message_count FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&legacyCount)
			if countErr == nil {
				archiveCount = legacyCount
			} else if !errors.Is(countErr, sql.ErrNoRows) {
				return countErr
			}
		}
		clearErr := db.QueryRow(`SELECT conversation_cleared_at FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&clearedAt)
		if clearErr != nil && !errors.Is(clearErr, sql.ErrNoRows) {
			return clearErr
		}
		return nil
	})
	return version, archiveCount, clearedAt, err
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
	var rawPayloads []string
	err = p.withSessionDB(func(db *sql.DB) error {
		tx, txErr := db.Begin()
		if txErr != nil {
			return txErr
		}
		defer func() { _ = tx.Rollback() }()
		state, ok, stateErr := loadConversationStateRow(tx, tabID)
		if stateErr != nil {
			return stateErr
		}
		if !ok {
			return nil
		}
		exists = true
		version = state.Version
		archiveCount = len(state.ArchiveIDs)
		rawPayloads, stateErr = loadRawPayloadsInOrder(tx, tabID, state.HotIDs)
		if stateErr != nil {
			return stateErr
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
	messages, err = decodeRawConversationPayloads(rawPayloads)
	if err != nil {
		return nil, version, archiveCount, clearedAt, true, err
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

// LoadConversationPayloads reads raw payload JSON for the given storage keys.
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
	var payloads map[string]string
	err := p.withSessionDB(func(db *sql.DB) error {
		var loadErr error
		payloads, loadErr = loadConversationPayloadMap(db, tabID, keys)
		return loadErr
	})
	if payloads == nil {
		payloads = map[string]string{}
	}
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
