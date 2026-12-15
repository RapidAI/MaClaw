package guiapp

import (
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
// frontend pushes every change here and re-seeds its cache from it at boot,
// so a quota-starved cache can no longer lose read marks or transcripts.
//
// The file lives next to desktop_bot_order.db / desktop_bot_appearance.db
// and follows their shape: one row per (account, bot).

const desktopBotLocalStoreDBFile = "desktop_bot_local_store.db"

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
// otherwise sit forever — a transcript row can reach several MB. Keep the
// newest rows per table; a dropped bot's transcript comes back through the
// Hub journal replay if it is ever needed again.
const maxDesktopBotLocalStoreKeepRows = 600

// pruneDesktopBotLocalStoreTable deletes rows older than the newest keepRows
// window. Rows of one batch save share a timestamp, so a tie group survives
// whole and the bound holds approximately.
func pruneDesktopBotLocalStoreTable(tx *sql.Tx, table string) error {
	// The table names are file-local constants, never user input.
	_, err := tx.Exec(`DELETE FROM `+table+` WHERE updated_at < COALESCE((
		SELECT MIN(updated_at) FROM (
			SELECT updated_at FROM `+table+` ORDER BY updated_at DESC LIMIT ?
		)
	), 0)`, maxDesktopBotLocalStoreKeepRows)
	if err != nil {
		return fmt.Errorf("prune desktop bot local store %s: %w", table, err)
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
	db, err := sql.Open("sqlite", dbPath)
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
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS bot_transcript (
			user_key TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			messages TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_key, bot_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_transcript_updated_at ON bot_transcript(updated_at)`,
		`CREATE TABLE IF NOT EXISTS bot_seen (
			user_key TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			seen_ids TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_key, bot_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_seen_updated_at ON bot_seen(updated_at)`,
		`CREATE TABLE IF NOT EXISTS bot_cleared (
			user_key TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			cleared_before INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_key, bot_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_cleared_updated_at ON bot_cleared(updated_at)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("create desktop bot local store table: %w", err)
		}
	}
	return db, nil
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

// SaveDesktopBotLocalStore upserts the rows the frontend changed. Rows are
// replaced whole — the frontend is the only writer and sends its newest
// state, so the latest save wins per (account, bot). A bad row is skipped
// rather than refused, so one oversized transcript still lands the rest.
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
		if len(row.Messages) == 0 {
			// An empty list is a real state (/clear, everything settled off
			// the window), not garbage — store it so a restart does not
			// resurrect what the cache dropped.
			if _, err := tx.Exec(`INSERT INTO bot_transcript (user_key, bot_id, messages, updated_at) VALUES (?, ?, '[]', ?)
				ON CONFLICT (user_key, bot_id) DO UPDATE SET messages = '[]', updated_at = excluded.updated_at`,
				desktopBotLocalStoreUserKey(row.UserID), botID, now); err != nil {
				return fmt.Errorf("save desktop bot transcript: %w", err)
			}
			wroteTranscripts = true
			continue
		}
		messages, err := json.Marshal(row.Messages)
		if err != nil {
			continue
		}
		if len(messages) > maxDesktopBotTranscriptJSONChars {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO bot_transcript (user_key, bot_id, messages, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_key, bot_id) DO UPDATE SET messages = excluded.messages, updated_at = excluded.updated_at`,
			desktopBotLocalStoreUserKey(row.UserID), botID, string(messages), now); err != nil {
			return fmt.Errorf("save desktop bot transcript: %w", err)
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
		if len(row.IDs) > maxDesktopBotSeenIDs {
			row.IDs = row.IDs[:maxDesktopBotSeenIDs]
		}
		ids, err := json.Marshal(row.IDs)
		if err != nil {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO bot_seen (user_key, bot_id, seen_ids, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_key, bot_id) DO UPDATE SET seen_ids = excluded.seen_ids, updated_at = excluded.updated_at`,
			desktopBotLocalStoreUserKey(row.UserID), botID, string(ids), now); err != nil {
			return fmt.Errorf("save desktop bot seen marks: %w", err)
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
		if err := pruneDesktopBotLocalStoreTable(tx, "bot_transcript"); err != nil {
			return err
		}
	}
	if wroteSeen {
		if err := pruneDesktopBotLocalStoreTable(tx, "bot_seen"); err != nil {
			return err
		}
	}
	if wroteCleared {
		if err := pruneDesktopBotLocalStoreTable(tx, "bot_cleared"); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit desktop bot local store save: %w", err)
	}
	return nil
}

// LoadDesktopBotLocalStore returns every stored row. legacyTranscriptsJSON /
// legacySeenJSON / legacyClearedJSON are the old whole-map WebView documents
// (maclaw.desktopBotMessages.v1, maclaw.desktopBotUnread.v1's seen map and
// maclaw.desktopBotSyncCleared.v1): rows the database has never heard of are
// imported from them, so an upgrade keeps the state the cache still holds,
// and a repeat call is a no-op. One bad row is skipped. The caller keeps the
// browser keys — they remain the synchronous reload cache.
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
	rows, err := db.Query(`SELECT user_key, bot_id, messages FROM bot_transcript`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot transcripts: %w", err)
	}
	for rows.Next() {
		var row desktopBotLocalTranscriptRow
		var userKey, messages string
		if err := rows.Scan(&userKey, &row.BotID, &messages); err != nil {
			rows.Close()
			return "", fmt.Errorf("read desktop bot transcripts: %w", err)
		}
		row.UserID = userKey
		if json.Unmarshal([]byte(messages), &row.Messages) != nil {
			continue
		}
		file.Transcripts = append(file.Transcripts, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot transcripts: %w", err)
	}

	rows, err = db.Query(`SELECT user_key, bot_id, seen_ids FROM bot_seen`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot seen marks: %w", err)
	}
	for rows.Next() {
		var row desktopBotLocalSeenRow
		var userKey, ids string
		if err := rows.Scan(&userKey, &row.BotID, &ids); err != nil {
			rows.Close()
			return "", fmt.Errorf("read desktop bot seen marks: %w", err)
		}
		row.UserID = userKey
		if json.Unmarshal([]byte(ids), &row.IDs) != nil {
			continue
		}
		file.Seen = append(file.Seen, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read desktop bot seen marks: %w", err)
	}

	rows, err = db.Query(`SELECT user_key, bot_id, cleared_before FROM bot_cleared`)
	if err != nil {
		return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
	}
	for rows.Next() {
		var row desktopBotLocalClearedRow
		var userKey string
		if err := rows.Scan(&userKey, &row.BotID, &row.Before); err != nil {
			rows.Close()
			return "", fmt.Errorf("read desktop bot cleared marks: %w", err)
		}
		row.UserID = userKey
		file.Cleared = append(file.Cleared, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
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
		for botID, messages := range bots {
			validBot, ok := validDesktopBotID(botID)
			if !ok || len(messages) == 0 {
				continue
			}
			encoded, err := json.Marshal(messages)
			if err != nil || len(encoded) > maxDesktopBotTranscriptJSONChars {
				continue
			}
			res, err := tx.Exec(`INSERT INTO bot_transcript (user_key, bot_id, messages, updated_at) VALUES (?, ?, ?, ?)
				ON CONFLICT (user_key, bot_id) DO NOTHING`,
				desktopBotLocalStoreUserKey(userID), validBot, string(encoded), now)
			if err != nil {
				return imported, fmt.Errorf("import desktop bot transcript: %w", err)
			}
			if affected, err := res.RowsAffected(); err == nil && affected > 0 {
				imported++
			}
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
		for botID, ids := range bots {
			validBot, ok := validDesktopBotID(botID)
			if !ok || len(ids) == 0 {
				continue
			}
			if len(ids) > maxDesktopBotSeenIDs {
				ids = ids[:maxDesktopBotSeenIDs]
			}
			encoded, err := json.Marshal(ids)
			if err != nil {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO bot_seen (user_key, bot_id, seen_ids, updated_at) VALUES (?, ?, ?, ?)
				ON CONFLICT (user_key, bot_id) DO NOTHING`,
				desktopBotLocalStoreUserKey(userID), validBot, string(encoded), now); err != nil {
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
