package guiapp

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// The desktop-bot family that used to live only in the WebView's
// localStorage: the per-bot transcript reload cache, the unread reply
// seen-marks, and the /clear watermark. localStorage is a per-origin quota
// (~10MiB shared with every other key), and one oversized key anywhere pins
// the whole origin — the seen-marks write then failed silently, the badge
// cleared from memory only, and every restart counted the same replies as
// unread again (2026-12-06). This database is the durable local copy: the
// frontend pushes every change here and can query transcripts or metadata
// on demand per (account, bot).
//
// Storage is normalized into relational tables (one row per message in
// bot_transcript_messages + typed field rows in bot_transcript_message_fields,
// one row per seen ID in bot_seen_entries, and scalar cleared watermarks in
// bot_cleared) rather than stuffing entire JSON arrays into TEXT columns.

const desktopBotLocalStoreDBFile = "desktop_bot_local_store.db"

const desktopBotLocalStoreMigratedKey = "legacy_blobs_migrated"

// Bounds so a runaway frontend payload cannot write gigabytes. The frontend
// keeps transcripts to its own 80-bubble window and seen lists to what the
// window can hold; these caps only catch a runaway.
const (
	maxDesktopBotLocalStoreRows      = 200
	maxDesktopBotTranscriptJSONChars = 4_000_000
	maxDesktopBotSeenIDs             = 300
	maxDesktopBotLocalKeyChars       = 200
)

// Bots that no longer exist stop being pushed, and their rows would
// otherwise sit forever. Keep the newest rows per meta table; a dropped bot's
// transcript comes back through the Hub journal replay if it is ever needed.
const maxDesktopBotLocalStoreKeepRows = 600

const desktopBotLocalStoreSchema = `
CREATE TABLE IF NOT EXISTS bot_local_store_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bot_transcript_meta (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	message_count INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (user_key, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_transcript_meta_updated_at ON bot_transcript_meta(updated_at);
CREATE TABLE IF NOT EXISTS bot_transcript_messages (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	position INTEGER NOT NULL,
	signature TEXT NOT NULL DEFAULT '',
	message_id TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL DEFAULT '',
	timestamp_ms REAL NOT NULL DEFAULT 0,
	PRIMARY KEY (user_key, bot_id, position)
);
CREATE TABLE IF NOT EXISTS bot_transcript_message_fields (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	message_position INTEGER NOT NULL,
	field_path TEXT NOT NULL,
	value_type TEXT NOT NULL,
	value_text TEXT,
	value_number REAL,
	value_bool INTEGER,
	PRIMARY KEY (user_key, bot_id, message_position, field_path)
);
CREATE TABLE IF NOT EXISTS bot_seen_meta (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (user_key, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_seen_meta_updated_at ON bot_seen_meta(updated_at);
CREATE TABLE IF NOT EXISTS bot_seen_entries (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	position INTEGER NOT NULL,
	seen_id TEXT NOT NULL,
	PRIMARY KEY (user_key, bot_id, position)
);
CREATE TABLE IF NOT EXISTS bot_cleared (
	user_key TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	cleared_before INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (user_key, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_bot_cleared_updated_at ON bot_cleared(updated_at);
DROP INDEX IF EXISTS idx_bot_transcript_messages_bot;
DROP INDEX IF EXISTS idx_bot_transcript_message_fields_bot;
DROP INDEX IF EXISTS idx_bot_seen_entries_bot;
`

func pruneDesktopBotTranscriptTables(tx *sql.Tx) error {
	res, err := tx.Exec(`DELETE FROM bot_transcript_meta WHERE updated_at < COALESCE((
		SELECT MIN(updated_at) FROM (
			SELECT updated_at FROM bot_transcript_meta ORDER BY updated_at DESC LIMIT ?
		)
	), 0)`, maxDesktopBotLocalStoreKeepRows)
	if err != nil {
		return fmt.Errorf("prune desktop bot transcript meta: %w", err)
	}
	if n, nErr := res.RowsAffected(); nErr == nil && n == 0 {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM bot_transcript_messages WHERE NOT EXISTS (
		SELECT 1 FROM bot_transcript_meta m
		WHERE m.user_key = bot_transcript_messages.user_key AND m.bot_id = bot_transcript_messages.bot_id
	)`); err != nil {
		return fmt.Errorf("prune desktop bot transcript messages: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM bot_transcript_message_fields WHERE NOT EXISTS (
		SELECT 1 FROM bot_transcript_meta m
		WHERE m.user_key = bot_transcript_message_fields.user_key AND m.bot_id = bot_transcript_message_fields.bot_id
	)`); err != nil {
		return fmt.Errorf("prune desktop bot transcript message fields: %w", err)
	}
	return nil
}

func pruneDesktopBotSeenTables(tx *sql.Tx) error {
	res, err := tx.Exec(`DELETE FROM bot_seen_meta WHERE updated_at < COALESCE((
		SELECT MIN(updated_at) FROM (
			SELECT updated_at FROM bot_seen_meta ORDER BY updated_at DESC LIMIT ?
		)
	), 0)`, maxDesktopBotLocalStoreKeepRows)
	if err != nil {
		return fmt.Errorf("prune desktop bot seen meta: %w", err)
	}
	if n, nErr := res.RowsAffected(); nErr == nil && n == 0 {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM bot_seen_entries WHERE NOT EXISTS (
		SELECT 1 FROM bot_seen_meta m
		WHERE m.user_key = bot_seen_entries.user_key AND m.bot_id = bot_seen_entries.bot_id
	)`); err != nil {
		return fmt.Errorf("prune desktop bot seen entries: %w", err)
	}
	return nil
}

func pruneDesktopBotClearedTable(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM bot_cleared WHERE updated_at < COALESCE((
		SELECT MIN(updated_at) FROM (
			SELECT updated_at FROM bot_cleared ORDER BY updated_at DESC LIMIT ?
		)
	), 0)`, maxDesktopBotLocalStoreKeepRows); err != nil {
		return fmt.Errorf("prune desktop bot cleared: %w", err)
	}
	return nil
}

var (
	desktopBotLocalStoreMu           sync.Mutex
	desktopBotLocalStoreDB           *sql.DB
	desktopBotLocalStoreDBPathCached string
)

func closeDesktopBotLocalStoreDBLocked() {
	if desktopBotLocalStoreDB != nil {
		_ = desktopBotLocalStoreDB.Close()
		desktopBotLocalStoreDB = nil
		desktopBotLocalStoreDBPathCached = ""
	}
}

func closeDesktopBotLocalStoreDB() {
	desktopBotLocalStoreMu.Lock()
	closeDesktopBotLocalStoreDBLocked()
	desktopBotLocalStoreMu.Unlock()
}

func acquireDesktopBotLocalStoreDBLocked(dbPath string) (*sql.DB, func(), error) {
	if testing.Testing() {
		db, err := openDesktopBotLocalStoreDB(dbPath)
		if err != nil {
			return nil, nil, err
		}
		db.SetMaxIdleConns(0)
		return db, func() { _ = db.Close() }, nil
	}
	if desktopBotLocalStoreDB != nil && desktopBotLocalStoreDBPathCached == dbPath {
		return desktopBotLocalStoreDB, func() {}, nil
	}
	closeDesktopBotLocalStoreDBLocked()
	db, err := openDesktopBotLocalStoreDB(dbPath)
	if err != nil {
		return nil, nil, err
	}
	desktopBotLocalStoreDB = db
	desktopBotLocalStoreDBPathCached = dbPath
	return db, func() {}, nil
}

func (a *App) desktopBotLocalStoreDBPath() string {
	return filepath.Join(a.GetDataDir(), desktopBotLocalStoreDBFile)
}

func desktopBotLocalStoreUserKey(userID string) string {
	key := strings.TrimSpace(userID)
	if key == "" {
		return "local"
	}
	if len(key) > maxDesktopBotLocalKeyChars {
		return key[:maxDesktopBotLocalKeyChars]
	}
	return key
}

func openDesktopBotLocalStoreDB(dbPath string) (*sql.DB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("desktop bot local store database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create desktop bot local store directory: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open desktop bot local store: %w", err)
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA busy_timeout=5000"} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure desktop bot local store: %w", err)
		}
	}
	if _, err := db.Exec(desktopBotLocalStoreSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create desktop bot local store tables: %w", err)
	}
	if err := ensureDesktopBotTranscriptSignatureColumn(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure desktop bot transcript signature column: %w", err)
	}
	if err := migrateLegacyDesktopBotLocalStore(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate legacy desktop bot local store: %w", err)
	}
	return db, nil
}

func ensureDesktopBotTranscriptSignatureColumn(db *sql.DB) error {
	var hasSignature int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('bot_transcript_messages') WHERE name='signature'`).Scan(&hasSignature); err != nil {
		return err
	}
	if hasSignature > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE bot_transcript_messages ADD COLUMN signature TEXT NOT NULL DEFAULT ''`)
	return err
}

func sqliteTableExists(db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func migrateLegacyDesktopBotLocalStore(db *sql.DB) error {
	var migrated string
	err := db.QueryRow(`SELECT value FROM bot_local_store_meta WHERE key = ?`, desktopBotLocalStoreMigratedKey).Scan(&migrated)
	if err == nil && migrated == "1" {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	hasLegacyTranscript, err := sqliteTableExists(db, "bot_transcript")
	if err != nil {
		return err
	}
	hasLegacySeen, err := sqliteTableExists(db, "bot_seen")
	if err != nil {
		return err
	}
	if !hasLegacyTranscript && !hasLegacySeen {
		_, err := db.Exec(`INSERT INTO bot_local_store_meta (key, value) VALUES (?, '1')
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, desktopBotLocalStoreMigratedKey)
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if hasLegacyTranscript {
		type legacyTranscript struct {
			userKey, botID, messages string
			updatedAt                int64
		}
		var rowsData []legacyTranscript
		rows, err := tx.Query(`SELECT user_key, bot_id, messages, updated_at FROM bot_transcript`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var item legacyTranscript
			if scanErr := rows.Scan(&item.userKey, &item.botID, &item.messages, &item.updatedAt); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			rowsData = append(rowsData, item)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, item := range rowsData {
			var messages []json.RawMessage
			if json.Unmarshal([]byte(item.messages), &messages) != nil {
				continue
			}
			if err := upsertDesktopBotTranscriptTx(tx, item.userKey, item.botID, messages, item.updatedAt, false); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE IF EXISTS bot_transcript`); err != nil {
			return err
		}
	}

	if hasLegacySeen {
		type legacySeen struct {
			userKey, botID, seenIDs string
			updatedAt               int64
		}
		var rowsData []legacySeen
		rows, err := tx.Query(`SELECT user_key, bot_id, seen_ids, updated_at FROM bot_seen`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var item legacySeen
			if scanErr := rows.Scan(&item.userKey, &item.botID, &item.seenIDs, &item.updatedAt); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			rowsData = append(rowsData, item)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, item := range rowsData {
			var ids []string
			if json.Unmarshal([]byte(item.seenIDs), &ids) != nil {
				continue
			}
			if err := upsertDesktopBotSeenTx(tx, item.userKey, item.botID, ids, item.updatedAt, false); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE IF EXISTS bot_seen`); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`INSERT INTO bot_local_store_meta (key, value) VALUES (?, '1')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, desktopBotLocalStoreMigratedKey); err != nil {
		return err
	}
	return tx.Commit()
}

type desktopBotLocalTranscriptRow struct {
	UserID   string            `json:"user_id"`
	BotID    string            `json:"bot_id"`
	Messages []json.RawMessage `json:"messages"`
}

type desktopBotLocalSeenRow struct {
	UserID string   `json:"user_id"`
	BotID  string   `json:"bot_id"`
	IDs    []string `json:"ids"`
}

type desktopBotLocalClearedRow struct {
	UserID string `json:"user_id"`
	BotID  string `json:"bot_id"`
	Before int64  `json:"before"`
}

type desktopBotLocalStoreSave struct {
	Transcripts []desktopBotLocalTranscriptRow `json:"transcripts"`
	Seen        []desktopBotLocalSeenRow       `json:"seen"`
	Cleared     []desktopBotLocalClearedRow    `json:"cleared"`
}

type desktopBotLocalStoreFile struct {
	Transcripts []desktopBotLocalTranscriptRow `json:"transcripts"`
	Seen        []desktopBotLocalSeenRow       `json:"seen"`
	Cleared     []desktopBotLocalClearedRow    `json:"cleared"`
}

type desktopBotLocalMetadataFile struct {
	Seen    []desktopBotLocalSeenRow    `json:"seen"`
	Cleared []desktopBotLocalClearedRow `json:"cleared"`
}

func extractDesktopBotMessageColumns(raw json.RawMessage) (msgID, role, content string, ts float64, fields []sqliteValueField, ok bool) {
	var decoded interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", "", "", 0, nil, false
	}
	if obj, isMap := decoded.(map[string]interface{}); isMap {
		if v, exists := obj["id"].(string); exists {
			msgID = v
		}
		if v, exists := obj["role"].(string); exists {
			role = v
		}
		if v, exists := obj["content"].(string); exists {
			content = v
		}
		if v, exists := obj["timestamp"].(float64); exists {
			ts = v
		} else if v, exists := obj["ts"].(float64); exists {
			ts = v
		}
		// Flatten the full message object into typed field rows so every
		// property round-trips losslessly without a JSON blob column.
		flattened, err := flattenSQLiteValueFields(obj)
		if err != nil {
			return "", "", "", 0, nil, false
		}
		return msgID, role, content, ts, flattened, true
	}
	// Non-object message fallback: wrap under root scalar marker.
	flattened, err := flattenSQLiteValueFields(map[string]interface{}{"_scalar": decoded})
	if err != nil {
		return "", "", "", 0, nil, false
	}
	return "", "", "", 0, flattened, true
}

func upsertDesktopBotTranscriptTx(tx *sql.Tx, userKey, botID string, messages []json.RawMessage, now int64, replaceExisting bool) error {
	if !replaceExisting {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM bot_transcript_meta WHERE user_key = ? AND bot_id = ?`, userKey, botID).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return nil
		}
	}
	existingRows, err := tx.Query(`SELECT position, signature FROM bot_transcript_messages WHERE user_key = ? AND bot_id = ?`, userKey, botID)
	if err != nil {
		return fmt.Errorf("read desktop bot transcript signatures: %w", err)
	}
	existing := make(map[int]string)
	maxExistingPos := -1
	for existingRows.Next() {
		var pos int
		var sig string
		if scanErr := existingRows.Scan(&pos, &sig); scanErr != nil {
			_ = existingRows.Close()
			return fmt.Errorf("scan desktop bot transcript signature: %w", scanErr)
		}
		existing[pos] = sig
		if pos > maxExistingPos {
			maxExistingPos = pos
		}
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("iterate desktop bot transcript signatures: %w", err)
	}
	_ = existingRows.Close()

	var msgStmt, delFieldStmt, fieldStmt *sql.Stmt
	defer func() {
		if msgStmt != nil {
			_ = msgStmt.Close()
		}
		if delFieldStmt != nil {
			_ = delFieldStmt.Close()
		}
		if fieldStmt != nil {
			_ = fieldStmt.Close()
		}
	}()

	storedCount := 0
	for pos, raw := range messages {
		sig := fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(raw)))
		storedSig, existed := existing[storedCount]
		if existed && storedSig != "" && storedSig == sig {
			storedCount++
			continue
		}
		msgID, role, content, ts, fields, ok := extractDesktopBotMessageColumns(raw)
		if !ok {
			continue
		}
		if msgStmt == nil {
			msgStmt, err = tx.Prepare(`INSERT INTO bot_transcript_messages (user_key, bot_id, position, signature, message_id, role, content, timestamp_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (user_key, bot_id, position) DO UPDATE SET
					signature = excluded.signature,
					message_id = excluded.message_id,
					role = excluded.role,
					content = excluded.content,
					timestamp_ms = excluded.timestamp_ms`)
			if err != nil {
				return fmt.Errorf("prepare desktop bot transcript message upsert: %w", err)
			}
		}
		if _, err := msgStmt.Exec(userKey, botID, storedCount, sig, msgID, role, content, ts); err != nil {
			return fmt.Errorf("upsert desktop bot transcript message %d: %w", pos, err)
		}
		if existed {
			if delFieldStmt == nil {
				delFieldStmt, err = tx.Prepare(`DELETE FROM bot_transcript_message_fields WHERE user_key = ? AND bot_id = ? AND message_position = ?`)
				if err != nil {
					return fmt.Errorf("prepare desktop bot transcript field delete: %w", err)
				}
			}
			if _, err := delFieldStmt.Exec(userKey, botID, storedCount); err != nil {
				return fmt.Errorf("clear desktop bot transcript message fields %d: %w", pos, err)
			}
		}
		for _, f := range fields {
			if f.Path == "" {
				continue
			}
			if fieldStmt == nil {
				fieldStmt, err = tx.Prepare(`INSERT INTO bot_transcript_message_fields (user_key, bot_id, message_position, field_path, value_type, value_text, value_number, value_bool)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
				if err != nil {
					return fmt.Errorf("prepare desktop bot transcript field insert: %w", err)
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
			if _, err := fieldStmt.Exec(userKey, botID, storedCount, f.Path, f.Kind, textArg, numArg, boolArg); err != nil {
				return fmt.Errorf("insert desktop bot transcript message field: %w", err)
			}
		}
		storedCount++
	}
	if maxExistingPos >= storedCount {
		if _, err := tx.Exec(`DELETE FROM bot_transcript_messages WHERE user_key = ? AND bot_id = ? AND position >= ?`, userKey, botID, storedCount); err != nil {
			return fmt.Errorf("trim desktop bot transcript messages: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM bot_transcript_message_fields WHERE user_key = ? AND bot_id = ? AND message_position >= ?`, userKey, botID, storedCount); err != nil {
			return fmt.Errorf("trim desktop bot transcript message fields: %w", err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO bot_transcript_meta (user_key, bot_id, message_count, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_key, bot_id) DO UPDATE SET message_count = excluded.message_count, updated_at = excluded.updated_at`,
		userKey, botID, storedCount, now); err != nil {
		return fmt.Errorf("save desktop bot transcript meta: %w", err)
	}
	return nil
}

func upsertDesktopBotSeenTx(tx *sql.Tx, userKey, botID string, ids []string, now int64, replaceExisting bool) error {
	if !replaceExisting {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM bot_seen_meta WHERE user_key = ? AND bot_id = ?`, userKey, botID).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return nil
		}
	}
	if len(ids) > maxDesktopBotSeenIDs {
		ids = ids[:maxDesktopBotSeenIDs]
	}
	existingRows, err := tx.Query(`SELECT seen_id FROM bot_seen_entries WHERE user_key = ? AND bot_id = ? ORDER BY position ASC`, userKey, botID)
	if err != nil {
		return fmt.Errorf("read desktop bot seen entries: %w", err)
	}
	var existing []string
	for existingRows.Next() {
		var id string
		if scanErr := existingRows.Scan(&id); scanErr != nil {
			_ = existingRows.Close()
			return fmt.Errorf("scan desktop bot seen entry: %w", scanErr)
		}
		existing = append(existing, id)
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("iterate desktop bot seen entries: %w", err)
	}
	_ = existingRows.Close()

	same := len(existing) == len(ids)
	if same {
		for i := range ids {
			if existing[i] != ids[i] {
				same = false
				break
			}
		}
	}
	if !same {
		if _, err := tx.Exec(`DELETE FROM bot_seen_entries WHERE user_key = ? AND bot_id = ?`, userKey, botID); err != nil {
			return fmt.Errorf("clear desktop bot seen entries: %w", err)
		}
		if len(ids) > 0 {
			seenStmt, err := tx.Prepare(`INSERT INTO bot_seen_entries (user_key, bot_id, position, seen_id) VALUES (?, ?, ?, ?)`)
			if err != nil {
				return fmt.Errorf("prepare desktop bot seen entry insert: %w", err)
			}
			defer seenStmt.Close()
			for pos, id := range ids {
				if _, err := seenStmt.Exec(userKey, botID, pos, id); err != nil {
					return fmt.Errorf("insert desktop bot seen entry: %w", err)
				}
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO bot_seen_meta (user_key, bot_id, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (user_key, bot_id) DO UPDATE SET updated_at = excluded.updated_at`,
		userKey, botID, now); err != nil {
		return fmt.Errorf("save desktop bot seen meta: %w", err)
	}
	return nil
}

// SaveDesktopBotLocalStore upserts the rows the frontend changed into
// normalized relational tables. A bad row is skipped rather than refused.
func (a *App) SaveDesktopBotLocalStore(payload string) error {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return nil
	}
	var save desktopBotLocalStoreSave
	if err := json.Unmarshal([]byte(payload), &save); err != nil {
		return fmt.Errorf("decode desktop bot local store save: %w", err)
	}
	desktopBotLocalStoreMu.Lock()
	defer desktopBotLocalStoreMu.Unlock()
	db, releaseDB, err := acquireDesktopBotLocalStoreDBLocked(a.desktopBotLocalStoreDBPath())
	if err != nil {
		return err
	}
	defer releaseDB()
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin desktop bot local store save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UnixMilli()

	wroteTranscripts := false
	rows := 0
	for _, row := range save.Transcripts {
		if rows++; rows > maxDesktopBotLocalStoreRows {
			break
		}
		botID, ok := validDesktopBotID(row.BotID)
		if !ok {
			continue
		}
		totalChars := 0
		for _, msg := range row.Messages {
			totalChars += len(msg)
		}
		if totalChars > maxDesktopBotTranscriptJSONChars {
			continue
		}
		if err := upsertDesktopBotTranscriptTx(tx, desktopBotLocalStoreUserKey(row.UserID), botID, row.Messages, now, true); err != nil {
			return err
		}
		wroteTranscripts = true
	}

	wroteSeen := false
	rows = 0
	for _, row := range save.Seen {
		if rows++; rows > maxDesktopBotLocalStoreRows {
			break
		}
		botID, ok := validDesktopBotID(row.BotID)
		if !ok {
			continue
		}
		if err := upsertDesktopBotSeenTx(tx, desktopBotLocalStoreUserKey(row.UserID), botID, row.IDs, now, true); err != nil {
			return err
		}
		wroteSeen = true
	}

	wroteCleared := false
	rows = 0
	for _, row := range save.Cleared {
		if rows++; rows > maxDesktopBotLocalStoreRows {
			break
		}
		botID, ok := validDesktopBotID(row.BotID)
		if !ok {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO bot_cleared (user_key, bot_id, cleared_before, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_key, bot_id) DO UPDATE SET cleared_before = excluded.cleared_before, updated_at = excluded.updated_at`,
			desktopBotLocalStoreUserKey(row.UserID), botID, row.Before, now); err != nil {
			return fmt.Errorf("save desktop bot cleared mark: %w", err)
		}
		wroteCleared = true
	}

	if wroteTranscripts {
		if err := pruneDesktopBotTranscriptTables(tx); err != nil {
			return err
		}
	}
	if wroteSeen {
		if err := pruneDesktopBotSeenTables(tx); err != nil {
			return err
		}
	}
	if wroteCleared {
		if err := pruneDesktopBotClearedTable(tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit desktop bot local store save: %w", err)
	}
	return nil
}

func loadDesktopBotTranscriptMessages(db *sql.DB, userKey, botID string, limit, offset int) ([]json.RawMessage, error) {
	query := `SELECT position FROM bot_transcript_messages WHERE user_key = ? AND bot_id = ? ORDER BY position ASC`
	args := []any{userKey, botID}
	if limit > 0 {
		if offset < 0 {
			offset = 0
		}
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	posRows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var positions []int
	for posRows.Next() {
		var pos int
		if err := posRows.Scan(&pos); err != nil {
			_ = posRows.Close()
			return nil, err
		}
		positions = append(positions, pos)
	}
	_ = posRows.Close()
	if err := posRows.Err(); err != nil {
		return nil, err
	}
	if len(positions) == 0 {
		return []json.RawMessage{}, nil
	}

	minPos, maxPos := positions[0], positions[len(positions)-1]
	indexByPos := make(map[int]int, len(positions))
	for i, pos := range positions {
		indexByPos[pos] = i
	}
	type decodedTranscriptSlot struct {
		raw  json.RawMessage
		skip bool
	}
	slots := make([]decodedTranscriptSlot, len(positions))
	fieldRows, err := db.Query(`SELECT message_position, field_path, value_type, value_text, value_number, value_bool
		FROM bot_transcript_message_fields
		WHERE user_key = ? AND bot_id = ? AND message_position >= ? AND message_position <= ?
		ORDER BY message_position ASC, field_path ASC`, userKey, botID, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	defer fieldRows.Close()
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
		if err := fieldRows.Scan(&pos, &f.Path, &f.Kind, &textVal, &numVal, &boolVal); err != nil {
			return nil, err
		}
		if len(currentFields) > 0 && pos != currentPos {
			flushPos(currentPos, currentFields)
			currentFields = currentFields[:0]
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
		return nil, err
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
	return out, nil
}

// LoadDesktopBotTranscript queries a single bot's transcript on demand from
// SQLite with optional LIMIT/OFFSET pagination, avoiding loading other bots'
// transcripts into memory.
func (a *App) LoadDesktopBotTranscript(userID, botID string, limit, offset int) (string, error) {
	validBot, ok := validDesktopBotID(botID)
	if !ok {
		return "[]", nil
	}
	userKey := desktopBotLocalStoreUserKey(userID)
	desktopBotLocalStoreMu.Lock()
	defer desktopBotLocalStoreMu.Unlock()
	db, releaseDB, err := acquireDesktopBotLocalStoreDBLocked(a.desktopBotLocalStoreDBPath())
	if err != nil {
		return "", err
	}
	defer releaseDB()

	messages, err := loadDesktopBotTranscriptMessages(db, userKey, validBot, limit, offset)
	if err != nil {
		return "", fmt.Errorf("read desktop bot transcript: %w", err)
	}
	out, err := json.Marshal(messages)
	if err != nil {
		return "", fmt.Errorf("encode desktop bot transcript: %w", err)
	}
	return string(out), nil
}

// LoadDesktopBotMetadata queries only lightweight seen-IDs and cleared
// watermarks for one user on demand, without loading any transcript bodies.
func (a *App) LoadDesktopBotMetadata(userID string) (string, error) {
	userKey := desktopBotLocalStoreUserKey(userID)
	desktopBotLocalStoreMu.Lock()
	defer desktopBotLocalStoreMu.Unlock()
	db, releaseDB, err := acquireDesktopBotLocalStoreDBLocked(a.desktopBotLocalStoreDBPath())
	if err != nil {
		return "", err
	}
	defer releaseDB()

	meta := desktopBotLocalMetadataFile{
		Seen:    []desktopBotLocalSeenRow{},
		Cleared: []desktopBotLocalClearedRow{},
	}

	seenMetaRows, err := db.Query(`SELECT bot_id FROM bot_seen_meta WHERE user_key = ? ORDER BY bot_id ASC`, userKey)
	if err != nil {
		return "", fmt.Errorf("read desktop bot seen meta: %w", err)
	}
	var seenBots []string
	for seenMetaRows.Next() {
		var botID string
		if err := seenMetaRows.Scan(&botID); err != nil {
			_ = seenMetaRows.Close()
			return "", fmt.Errorf("read desktop bot seen meta: %w", err)
		}
		seenBots = append(seenBots, botID)
	}
	_ = seenMetaRows.Close()
	if err := seenMetaRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot seen meta: %w", err)
	}

	seenMap := make(map[string][]string, len(seenBots))
	for _, botID := range seenBots {
		seenMap[botID] = []string{}
	}
	entryRows, err := db.Query(`SELECT bot_id, seen_id FROM bot_seen_entries WHERE user_key = ? ORDER BY bot_id ASC, position ASC`, userKey)
	if err != nil {
		return "", fmt.Errorf("read desktop bot seen entries: %w", err)
	}
	for entryRows.Next() {
		var botID, seenID string
		if err := entryRows.Scan(&botID, &seenID); err != nil {
			_ = entryRows.Close()
			return "", fmt.Errorf("read desktop bot seen entries: %w", err)
		}
		seenMap[botID] = append(seenMap[botID], seenID)
	}
	_ = entryRows.Close()
	if err := entryRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot seen entries: %w", err)
	}
	for _, botID := range seenBots {
		meta.Seen = append(meta.Seen, desktopBotLocalSeenRow{
			UserID: userKey,
			BotID:  botID,
			IDs:    seenMap[botID],
		})
	}

	clearedRows, err := db.Query(`SELECT bot_id, cleared_before FROM bot_cleared WHERE user_key = ? ORDER BY bot_id ASC`, userKey)
	if err != nil {
		return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
	}
	for clearedRows.Next() {
		var row desktopBotLocalClearedRow
		row.UserID = userKey
		if err := clearedRows.Scan(&row.BotID, &row.Before); err != nil {
			_ = clearedRows.Close()
			return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
		}
		meta.Cleared = append(meta.Cleared, row)
	}
	_ = clearedRows.Close()
	if err := clearedRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
	}

	out, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("encode desktop bot metadata: %w", err)
	}
	return string(out), nil
}

// LoadDesktopBotLocalStore imports any unstored legacy localStorage documents
// and returns the stored rows reconstructed from the normalized relational
// tables. New callers should prefer LoadDesktopBotMetadata +
// LoadDesktopBotTranscript for on-demand retrieval.
func (a *App) LoadDesktopBotLocalStore(legacyTranscriptsJSON, legacySeenJSON, legacyClearedJSON string) (string, error) {
	desktopBotLocalStoreMu.Lock()
	defer desktopBotLocalStoreMu.Unlock()
	db, releaseDB, err := acquireDesktopBotLocalStoreDBLocked(a.desktopBotLocalStoreDBPath())
	if err != nil {
		return "", err
	}
	defer releaseDB()
	tx, err := db.Begin()
	if err != nil {
		return "", fmt.Errorf("begin desktop bot local store load: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UnixMilli()
	imported, err := importDesktopBotLegacyTranscripts(tx, legacyTranscriptsJSON, now)
	if err != nil {
		return "", err
	}
	if err := importDesktopBotLegacySeen(tx, legacySeenJSON, now); err != nil {
		return "", err
	}
	if err := importDesktopBotLegacyCleared(tx, legacyClearedJSON, now); err != nil {
		return "", err
	}
	if imported > 0 {
		log.Printf("[desktop-bot-store] imported %d transcript rows from the reload cache", imported)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit desktop bot local store import: %w", err)
	}

	file := desktopBotLocalStoreFile{
		Transcripts: []desktopBotLocalTranscriptRow{},
		Seen:        []desktopBotLocalSeenRow{},
		Cleared:     []desktopBotLocalClearedRow{},
	}

	// Reconstruct transcripts from bot_transcript_meta + bot_transcript_messages.
	type userBotKey struct {
		userKey string
		botID   string
	}
	tMetaRows, err := db.Query(`SELECT user_key, bot_id FROM bot_transcript_meta ORDER BY user_key ASC, bot_id ASC`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot transcript meta: %w", err)
	}
	var transcriptKeys []userBotKey
	for tMetaRows.Next() {
		var k userBotKey
		if err := tMetaRows.Scan(&k.userKey, &k.botID); err != nil {
			_ = tMetaRows.Close()
			return "", fmt.Errorf("read desktop bot transcript meta: %w", err)
		}
		transcriptKeys = append(transcriptKeys, k)
	}
	_ = tMetaRows.Close()
	if err := tMetaRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot transcript meta: %w", err)
	}
	for _, k := range transcriptKeys {
		msgs, err := loadDesktopBotTranscriptMessages(db, k.userKey, k.botID, 0, 0)
		if err != nil {
			return "", fmt.Errorf("read desktop bot transcripts: %w", err)
		}
		file.Transcripts = append(file.Transcripts, desktopBotLocalTranscriptRow{
			UserID:   k.userKey,
			BotID:    k.botID,
			Messages: msgs,
		})
	}

	// Reconstruct seen lists from bot_seen_meta + bot_seen_entries.
	sMetaRows, err := db.Query(`SELECT user_key, bot_id FROM bot_seen_meta ORDER BY user_key ASC, bot_id ASC`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot seen meta: %w", err)
	}
	var seenKeys []userBotKey
	seenMap := make(map[userBotKey][]string)
	for sMetaRows.Next() {
		var k userBotKey
		if err := sMetaRows.Scan(&k.userKey, &k.botID); err != nil {
			_ = sMetaRows.Close()
			return "", fmt.Errorf("read desktop bot seen meta: %w", err)
		}
		seenKeys = append(seenKeys, k)
		seenMap[k] = []string{}
	}
	_ = sMetaRows.Close()
	if err := sMetaRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot seen meta: %w", err)
	}
	sEntryRows, err := db.Query(`SELECT user_key, bot_id, seen_id FROM bot_seen_entries ORDER BY user_key ASC, bot_id ASC, position ASC`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot seen entries: %w", err)
	}
	for sEntryRows.Next() {
		var k userBotKey
		var seenID string
		if err := sEntryRows.Scan(&k.userKey, &k.botID, &seenID); err != nil {
			_ = sEntryRows.Close()
			return "", fmt.Errorf("read desktop bot seen entries: %w", err)
		}
		seenMap[k] = append(seenMap[k], seenID)
	}
	_ = sEntryRows.Close()
	if err := sEntryRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot seen entries: %w", err)
	}
	for _, k := range seenKeys {
		file.Seen = append(file.Seen, desktopBotLocalSeenRow{
			UserID: k.userKey,
			BotID:  k.botID,
			IDs:    seenMap[k],
		})
	}

	// Read cleared watermarks.
	clearedRows, err := db.Query(`SELECT user_key, bot_id, cleared_before FROM bot_cleared ORDER BY user_key ASC, bot_id ASC`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
	}
	for clearedRows.Next() {
		var row desktopBotLocalClearedRow
		var userKey string
		if err := clearedRows.Scan(&userKey, &row.BotID, &row.Before); err != nil {
			_ = clearedRows.Close()
			return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
		}
		row.UserID = userKey
		file.Cleared = append(file.Cleared, row)
	}
	_ = clearedRows.Close()
	if err := clearedRows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
	}

	out, err := json.Marshal(file)
	if err != nil {
		return "", fmt.Errorf("encode desktop bot local store: %w", err)
	}
	return string(out), nil
}

// importDesktopBotLegacyTranscripts fills transcript rows the table has never
// heard of from the old whole-map cache document. Rows already stored (from a
// later push) are left alone.
func importDesktopBotLegacyTranscripts(tx *sql.Tx, legacyJSON string, now int64) (int, error) {
	legacyJSON = strings.TrimSpace(legacyJSON)
	if legacyJSON == "" {
		return 0, nil
	}
	var legacy map[string]map[string][]json.RawMessage
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		return 0, nil // a broken cache document imports nothing
	}
	imported := 0
	for userID, bots := range legacy {
		userKey := desktopBotLocalStoreUserKey(userID)
		for botID, messages := range bots {
			validBot, ok := validDesktopBotID(botID)
			if !ok || len(messages) == 0 {
				continue
			}
			totalChars := 0
			for _, msg := range messages {
				totalChars += len(msg)
			}
			if totalChars > maxDesktopBotTranscriptJSONChars {
				continue
			}
			var exists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM bot_transcript_meta WHERE user_key = ? AND bot_id = ?`, userKey, validBot).Scan(&exists); err != nil {
				return imported, fmt.Errorf("check desktop bot transcript: %w", err)
			}
			if exists > 0 {
				continue
			}
			if err := upsertDesktopBotTranscriptTx(tx, userKey, validBot, messages, now, false); err != nil {
				return imported, fmt.Errorf("import desktop bot transcript: %w", err)
			}
			imported++
		}
	}
	return imported, nil
}

// importDesktopBotLegacySeen imports the seen map the same way. A stored row
// for the same bot is never replaced: the pushed mark is the authority.
func importDesktopBotLegacySeen(tx *sql.Tx, legacyJSON string, now int64) error {
	legacyJSON = strings.TrimSpace(legacyJSON)
	if legacyJSON == "" {
		return nil
	}
	var legacy struct {
		Seen map[string]map[string][]string `json:"seen"`
	}
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		return nil
	}
	for userID, bots := range legacy.Seen {
		userKey := desktopBotLocalStoreUserKey(userID)
		for botID, ids := range bots {
			validBot, ok := validDesktopBotID(botID)
			if !ok || len(ids) == 0 {
				continue
			}
			if err := upsertDesktopBotSeenTx(tx, userKey, validBot, ids, now, false); err != nil {
				return fmt.Errorf("import desktop bot seen marks: %w", err)
			}
		}
	}
	return nil
}

// importDesktopBotLegacyCleared keeps the highest /clear watermark per bot.
func importDesktopBotLegacyCleared(tx *sql.Tx, legacyJSON string, now int64) error {
	legacyJSON = strings.TrimSpace(legacyJSON)
	if legacyJSON == "" {
		return nil
	}
	var legacy map[string]map[string]int64
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		return nil
	}
	for userID, bots := range legacy {
		for botID, before := range bots {
			validBot, ok := validDesktopBotID(botID)
			if !ok {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO bot_cleared (user_key, bot_id, cleared_before, updated_at) VALUES (?, ?, ?, ?)
				ON CONFLICT (user_key, bot_id) DO UPDATE SET cleared_before = MAX(cleared_before, excluded.cleared_before), updated_at = excluded.updated_at`,
				desktopBotLocalStoreUserKey(userID), validBot, before, now); err != nil {
				return fmt.Errorf("import desktop bot cleared mark: %w", err)
			}
		}
	}
	return nil
}
