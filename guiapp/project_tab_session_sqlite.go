package guiapp

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const sessionDBFileName = "sessions.db"

func (p *ProjectTabSessionPersist) withSessionDB(fn func(*sql.DB) error) error {
	if p == nil {
		return fmt.Errorf("session persist is nil")
	}
	// Hold the database lock for the whole call. Close waits for an in-flight
	// save instead of dropping the file underneath it, and a save that arrives
	// after Close does not reopen the file.
	p.dbMu.Lock()
	defer p.dbMu.Unlock()
	db, dir, err := p.sessionDBLocked()
	if err != nil {
		return err
	}
	if err := p.importLegacySessionFiles(db, dir); err != nil {
		return err
	}
	return fn(db)
}

// sessionDBLocked returns the process-lifetime database. The caller holds dbMu.
func (p *ProjectTabSessionPersist) sessionDBLocked() (*sql.DB, string, error) {
	if p.dbClosed {
		return nil, "", fmt.Errorf("session persist is closed")
	}
	dir, err := p.sessionsDir()
	if err != nil {
		return nil, "", err
	}
	if p.db != nil && p.dbDir == dir {
		return p.db, dir, nil
	}
	if p.db != nil {
		_ = p.db.Close()
		p.db = nil
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, sessionDBFileName)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, "", fmt.Errorf("open session db: %w", err)
	}
	db.SetMaxOpenConns(1)
	// Tests remove the temp directory as soon as the test returns. An idle
	// connection would still hold the file, so tests drop it after each call.
	// The process keeps one connection so a conversation save does not reopen
	// the database.
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if err := configureSessionDB(db); err != nil {
		_ = db.Close()
		return nil, "", err
	}
	p.db = db
	p.dbDir = dir
	return db, dir, nil
}

// Close releases the database file. A replaced data directory and process
// shutdown both call it; tests can call it before their temp dir is removed.
func (p *ProjectTabSessionPersist) Close() error {
	if p == nil {
		return nil
	}
	p.dbMu.Lock()
	defer p.dbMu.Unlock()
	p.dbClosed = true
	if p.db == nil {
		return nil
	}
	err := p.db.Close()
	p.db = nil
	p.dbDir = ""
	return err
}

func configureSessionDB(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS session_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tab_index (
    position INTEGER NOT NULL,
    id TEXT PRIMARY KEY,
    type TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    project_path TEXT NOT NULL DEFAULT '',
    agent_mode TEXT NOT NULL DEFAULT '',
    remote_host TEXT NOT NULL DEFAULT '',
    remote_safety TEXT NOT NULL DEFAULT '',
    last_active_at INTEGER NOT NULL DEFAULT 0,
    archived INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS tab_sessions (
    tab_id TEXT PRIMARY KEY,
    project_path TEXT NOT NULL DEFAULT '',
    working_dir TEXT NOT NULL DEFAULT '',
    conversation_json TEXT NOT NULL DEFAULT '[]',
    conversation_count INTEGER NOT NULL DEFAULT 0,
    conversation_cleared_at INTEGER NOT NULL DEFAULT 0,
    scroll_top INTEGER NOT NULL DEFAULT 0,
    input_text TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    last_active_at TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_tab_sessions_project ON tab_sessions(project_path);
CREATE TABLE IF NOT EXISTS conversation_view_archives (
    tab_id TEXT PRIMARY KEY,
    messages_json TEXT NOT NULL,
    message_count INTEGER NOT NULL
);
`)
	if err != nil {
		return fmt.Errorf("session db schema: %w", err)
	}
	if err := ensureSessionConversationCount(db); err != nil {
		return err
	}
	return ensureConversationStateSchema(db)
}

// ensureSessionConversationCount adds the stored message count used to rank
// sessions. Parsing every conversation JSON on that read is the expensive part.
func ensureSessionConversationCount(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(tab_sessions)`)
	if err != nil {
		return fmt.Errorf("session db columns: %w", err)
	}
	hasCount := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == "conversation_count" {
			hasCount = true
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	if hasCount {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE tab_sessions ADD COLUMN conversation_count INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("session db conversation count: %w", err)
	}
	if _, err := db.Exec(`UPDATE tab_sessions SET conversation_count = COALESCE(json_array_length(conversation_json), 0)`); err != nil {
		return fmt.Errorf("session db conversation count backfill: %w", err)
	}
	return nil
}

func (p *ProjectTabSessionPersist) importLegacySessionFiles(db *sql.DB, dir string) error {
	p.importMu.Lock()
	defer p.importMu.Unlock()
	if p.legacyImported {
		return nil
	}
	var imported string
	err := db.QueryRow(`SELECT value FROM session_meta WHERE key = 'legacy_json_imported'`).Scan(&imported)
	if err == nil {
		p.legacyImported = true
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read session import marker: %w", err)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if data, readErr := os.ReadFile(filepath.Join(dir, sessionIndexFileName)); readErr == nil && len(data) > 0 {
		var index TabIndex
		if json.Unmarshal(data, &index) != nil {
			log.Printf("[session-persist] corrupted index file, skipping legacy import")
		} else if err := insertTabIndex(tx, &index); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read sessions dir: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || skipSessionDirEntry(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read session %s: %w", name, readErr)
		}
		var session TabSessionData
		if json.Unmarshal(data, &session) != nil {
			log.Printf("[session-persist] corrupted session file %s, ignoring", name)
			continue
		}
		if strings.TrimSpace(session.TabID) == "" {
			session.TabID = strings.TrimSuffix(name, ".json")
		}
		info, _ := entry.Info()
		updated := time.Now()
		if info != nil {
			updated = info.ModTime()
		}
		if err := upsertTabSession(tx, &session, updated); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !isConversationViewArchiveFile(name) {
			continue
		}
		tabID := strings.TrimSuffix(name, conversationViewArchiveSuffix)
		data, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			return fmt.Errorf("read conversation archive %s: %w", name, readErr)
		}
		messages, count, ok := decodeConversationViewArchive(data)
		if !ok {
			continue
		}
		if err := upsertConversationArchive(tx, tabID, messages, count); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO session_meta(key, value) VALUES('legacy_json_imported', '1')`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	p.legacyImported = true
	return nil
}

type tabIndexRow struct {
	position     int
	id           string
	tabType      string
	title        string
	projectPath  string
	agentMode    string
	remoteHost   string
	remoteSafety string
	lastActiveAt int64
	archived     int
}

func insertTabIndex(tx *sql.Tx, index *TabIndex) error {
	if index == nil || len(index.Tabs) == 0 {
		_, err := tx.Exec(`DELETE FROM tab_index`)
		return err
	}

	existing := make(map[string]tabIndexRow)
	rows, err := tx.Query(`SELECT position, id, type, title, project_path, agent_mode, remote_host, remote_safety, last_active_at, archived FROM tab_index`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var row tabIndexRow
		if err := rows.Scan(&row.position, &row.id, &row.tabType, &row.title, &row.projectPath, &row.agentMode, &row.remoteHost, &row.remoteSafety, &row.lastActiveAt, &row.archived); err != nil {
			_ = rows.Close()
			return err
		}
		existing[row.id] = row
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	kept := make(map[string]struct{}, len(index.Tabs))
	var upsertStmt *sql.Stmt
	defer func() {
		if upsertStmt != nil {
			_ = upsertStmt.Close()
		}
	}()

	for i, entry := range index.Tabs {
		archived := 0
		if entry.Archived {
			archived = 1
		}
		want := tabIndexRow{
			position:     i,
			id:           entry.ID,
			tabType:      entry.Type,
			title:        entry.Title,
			projectPath:  entry.ProjectPath,
			agentMode:    entry.AgentMode,
			remoteHost:   entry.RemoteHost,
			remoteSafety: entry.RemoteSafety,
			lastActiveAt: entry.LastActiveAt,
			archived:     archived,
		}
		kept[entry.ID] = struct{}{}
		if prev, ok := existing[entry.ID]; ok && prev == want {
			continue
		}
		if upsertStmt == nil {
			upsertStmt, err = tx.Prepare(`INSERT INTO tab_index(position, id, type, title, project_path, agent_mode, remote_host, remote_safety, last_active_at, archived)
				VALUES(?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(id) DO UPDATE SET
					position = excluded.position,
					type = excluded.type,
					title = excluded.title,
					project_path = excluded.project_path,
					agent_mode = excluded.agent_mode,
					remote_host = excluded.remote_host,
					remote_safety = excluded.remote_safety,
					last_active_at = excluded.last_active_at,
					archived = excluded.archived`)
			if err != nil {
				return err
			}
		}
		if _, err := upsertStmt.Exec(want.position, want.id, want.tabType, want.title, want.projectPath, want.agentMode, want.remoteHost, want.remoteSafety, want.lastActiveAt, want.archived); err != nil {
			return fmt.Errorf("insert tab index %s: %w", entry.ID, err)
		}
	}

	var deleteStmt *sql.Stmt
	defer func() {
		if deleteStmt != nil {
			_ = deleteStmt.Close()
		}
	}()
	for id := range existing {
		if _, ok := kept[id]; ok {
			continue
		}
		if deleteStmt == nil {
			deleteStmt, err = tx.Prepare(`DELETE FROM tab_index WHERE id = ?`)
			if err != nil {
				return err
			}
		}
		if _, err := deleteStmt.Exec(id); err != nil {
			return fmt.Errorf("delete stale tab index %s: %w", id, err)
		}
	}
	return nil
}

func marshalTabConversation(session *TabSessionData) (string, int, error) {
	if session == nil || strings.TrimSpace(session.TabID) == "" {
		return "", 0, fmt.Errorf("save session: tab_id is required")
	}
	conversation := session.Conversation
	if conversation == nil {
		conversation = []interface{}{}
	}
	raw, err := json.Marshal(conversation)
	if err != nil {
		return "", 0, fmt.Errorf("marshal session %s: %w", session.TabID, err)
	}
	return string(raw), len(conversation), nil
}

func upsertTabSession(tx *sql.Tx, session *TabSessionData, updated time.Time) error {
	raw, count, err := marshalTabConversation(session)
	if err != nil {
		return err
	}
	return writeTabSession(tx, session, raw, count, updated)
}

func writeTabSession(exec interface {
	Exec(string, ...any) (sql.Result, error)
}, session *TabSessionData, conversationJSON string, count int, updated time.Time) error {
	if updated.IsZero() {
		updated = time.Now()
	}
	_, err := exec.Exec(`INSERT INTO tab_sessions(tab_id, project_path, working_dir, conversation_json, conversation_count, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tab_id) DO UPDATE SET
			project_path = excluded.project_path,
			working_dir = excluded.working_dir,
			conversation_json = excluded.conversation_json,
			conversation_count = excluded.conversation_count,
			conversation_cleared_at = excluded.conversation_cleared_at,
			scroll_top = excluded.scroll_top,
			input_text = excluded.input_text,
			created_at = excluded.created_at,
			last_active_at = excluded.last_active_at,
			updated_at = excluded.updated_at`,
		session.TabID, session.ProjectPath, session.WorkingDir, conversationJSON, count, session.ConversationClearedAt, session.ScrollTop, session.InputText, session.CreatedAt, session.LastActiveAt, updated.UnixNano())
	if err != nil {
		return fmt.Errorf("save session %s: %w", session.TabID, err)
	}
	return nil
}

func writeConversationArchiveRaw(exec interface {
	Exec(string, ...any) (sql.Result, error)
}, tabID, raw string, count int) error {
	_, err := exec.Exec(`INSERT INTO conversation_view_archives(tab_id, messages_json, message_count) VALUES(?,?,?)
		ON CONFLICT(tab_id) DO UPDATE SET messages_json = excluded.messages_json, message_count = excluded.message_count`,
		tabID, raw, count)
	if err != nil {
		return fmt.Errorf("save conversation archive %s: %w", tabID, err)
	}
	return nil
}

func upsertConversationArchive(tx *sql.Tx, tabID string, messages []interface{}, count int) error {
	raw, err := json.Marshal(messages)
	if err != nil {
		return fmt.Errorf("marshal conversation archive %s: %w", tabID, err)
	}
	return writeConversationArchiveRaw(tx, tabID, string(raw), count)
}

func decodeConversationViewArchive(data []byte) ([]interface{}, int, bool) {
	var document conversationViewArchiveDocument
	if json.Unmarshal(data, &document) != nil || len(document.Messages) == 0 {
		return nil, 0, false
	}
	count := len(document.Messages)
	if document.Count != nil {
		count = *document.Count
	}
	return document.Messages, count, true
}

func (p *ProjectTabSessionPersist) loadIndexDB() (*TabIndex, error) {
	index := &TabIndex{Tabs: []TabIndexEntry{}}
	err := p.withSessionDB(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT id, type, title, project_path, agent_mode, remote_host, remote_safety, last_active_at, archived FROM tab_index ORDER BY position ASC, id ASC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entry TabIndexEntry
			var archived int
			if err := rows.Scan(&entry.ID, &entry.Type, &entry.Title, &entry.ProjectPath, &entry.AgentMode, &entry.RemoteHost, &entry.RemoteSafety, &entry.LastActiveAt, &archived); err != nil {
				return err
			}
			entry.Archived = archived != 0
			index.Tabs = append(index.Tabs, entry)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return index, nil
}

func (p *ProjectTabSessionPersist) saveIndexDB(index *TabIndex) error {
	if index == nil {
		index = &TabIndex{}
	}
	return p.withSessionDB(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if err := insertTabIndex(tx, index); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	})
}

func (p *ProjectTabSessionPersist) loadIndexEntryDB(tabID string) (*TabIndexEntry, error) {
	var loaded *TabIndexEntry
	err := p.withSessionDB(func(db *sql.DB) error {
		var entry TabIndexEntry
		var archived int
		rowErr := db.QueryRow(`SELECT id, type, title, project_path, agent_mode, remote_host, remote_safety, last_active_at, archived FROM tab_index WHERE id = ?`, tabID).
			Scan(&entry.ID, &entry.Type, &entry.Title, &entry.ProjectPath, &entry.AgentMode, &entry.RemoteHost, &entry.RemoteSafety, &entry.LastActiveAt, &archived)
		if errors.Is(rowErr, sql.ErrNoRows) {
			return nil
		}
		if rowErr != nil {
			return rowErr
		}
		entry.Archived = archived != 0
		loaded = &entry
		return nil
	})
	return loaded, err
}

func (p *ProjectTabSessionPersist) upsertIndexEntryDB(entry TabIndexEntry) error {
	archived := 0
	if entry.Archived {
		archived = 1
	}
	return p.withSessionDB(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO tab_index(position, id, type, title, project_path, agent_mode, remote_host, remote_safety, last_active_at, archived)
			VALUES(COALESCE((SELECT MAX(position) + 1 FROM tab_index), 0), ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				title = excluded.title,
				project_path = excluded.project_path,
				agent_mode = excluded.agent_mode,
				remote_host = excluded.remote_host,
				remote_safety = excluded.remote_safety,
				last_active_at = excluded.last_active_at,
				archived = excluded.archived`,
			entry.ID, entry.Type, entry.Title, entry.ProjectPath, entry.AgentMode, entry.RemoteHost, entry.RemoteSafety, entry.LastActiveAt, archived)
		return err
	})
}

func (p *ProjectTabSessionPersist) archiveIndexEntryIfDB(tabID string, lastActiveAt int64, allow func(projectPath string) bool) (string, bool, bool, error) {
	var projectPath string
	var found bool
	var skipped bool
	err := p.withSessionDB(func(db *sql.DB) error {
		rowErr := db.QueryRow(`SELECT project_path FROM tab_index WHERE id = ?`, tabID).Scan(&projectPath)
		if errors.Is(rowErr, sql.ErrNoRows) {
			return nil
		}
		if rowErr != nil {
			return rowErr
		}
		found = true
		if allow != nil && !allow(projectPath) {
			skipped = true
			return nil
		}
		_, execErr := db.Exec(`UPDATE tab_index SET archived = 1, last_active_at = ? WHERE id = ?`, lastActiveAt, tabID)
		return execErr
	})
	return projectPath, found, skipped, err
}

func (p *ProjectTabSessionPersist) loadSessionMetaDB(tabID string) (*TabSessionData, error) {
	var session *TabSessionData
	err := p.withSessionDB(func(db *sql.DB) error {
		var loaded TabSessionData
		rowErr := db.QueryRow(`SELECT tab_id, project_path, working_dir, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at FROM tab_sessions WHERE tab_id = ?`, tabID).
			Scan(&loaded.TabID, &loaded.ProjectPath, &loaded.WorkingDir, &loaded.ConversationClearedAt, &loaded.ScrollTop, &loaded.InputText, &loaded.CreatedAt, &loaded.LastActiveAt)
		if errors.Is(rowErr, sql.ErrNoRows) {
			return nil
		}
		if rowErr != nil {
			return fmt.Errorf("read session meta %s: %w", tabID, rowErr)
		}
		session = &loaded
		return nil
	})
	return session, err
}

func (p *ProjectTabSessionPersist) sessionExistsDB(tabID string) (bool, error) {
	var exists bool
	err := p.withSessionDB(func(db *sql.DB) error {
		var one int
		rowErr := db.QueryRow(`SELECT 1 FROM tab_sessions WHERE tab_id = ? LIMIT 1`, tabID).Scan(&one)
		if errors.Is(rowErr, sql.ErrNoRows) {
			return nil
		}
		if rowErr != nil {
			return rowErr
		}
		exists = true
		return nil
	})
	return exists, err
}

func (p *ProjectTabSessionPersist) updateSessionWorkingDirDB(tabID, workingDir string, now time.Time) error {
	lastActive := now.UTC().Format(time.RFC3339Nano)
	return p.withSessionDB(func(db *sql.DB) error {
		_, err := db.Exec(`UPDATE tab_sessions SET working_dir = ?, last_active_at = ?, updated_at = ? WHERE tab_id = ?`,
			workingDir, lastActive, now.UnixNano(), tabID)
		return err
	})
}

// scanTabSessionRaw scans a session row without decoding the conversation
// JSON. The caller decodes after releasing the database lock so a large
// transcript in one tab cannot serialize every other tab's SQLite access.
func scanTabSessionRaw(scanner interface{ Scan(...any) error }) (*TabSessionData, string, int64, error) {
	var session TabSessionData
	var conversation string
	var updated int64
	if err := scanner.Scan(&session.TabID, &session.ProjectPath, &session.WorkingDir, &conversation, &session.ConversationClearedAt, &session.ScrollTop, &session.InputText, &session.CreatedAt, &session.LastActiveAt, &updated); err != nil {
		return nil, "", 0, err
	}
	return &session, conversation, updated, nil
}

func decodeTabConversation(session *TabSessionData, conversation string) error {
	if conversation != "" && conversation != "null" {
		if err := json.Unmarshal([]byte(conversation), &session.Conversation); err != nil {
			return err
		}
	}
	if session.Conversation == nil {
		session.Conversation = []interface{}{}
	}
	return nil
}

const tabSessionSelect = `SELECT tab_id, project_path, working_dir, conversation_json, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at, updated_at FROM tab_sessions`
const tabSessionMetaSelect = `SELECT tab_id, project_path, working_dir, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at, updated_at FROM tab_sessions`

func (p *ProjectTabSessionPersist) loadSessionDB(tabID string) (*TabSessionData, error) {
	var session *TabSessionData
	var conversation string
	var normalizedMsgs []interface{}
	useNormalized := false
	err := p.withSessionDB(func(db *sql.DB) error {
		// Read metadata without touching legacy conversation_json; normalized
		// sessions store messages in tab_conversation_messages and never need
		// the legacy blob.
		var loaded TabSessionData
		var updated int64
		if err := db.QueryRow(tabSessionMetaSelect+` WHERE tab_id = ?`, tabID).Scan(
			&loaded.TabID, &loaded.ProjectPath, &loaded.WorkingDir, &loaded.ConversationClearedAt,
			&loaded.ScrollTop, &loaded.InputText, &loaded.CreatedAt, &loaded.LastActiveAt, &updated,
		); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("read session %s: %w", tabID, err)
		}
		session = &loaded
		var ver int64
		verErr := db.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&ver)
		if verErr != nil && !errors.Is(verErr, sql.ErrNoRows) {
			return fmt.Errorf("read session %s: %w", tabID, verErr)
		}
		if verErr == nil {
			useNormalized = true
			hotIDs, idErr := loadConversationBucketIDs(db, tabID, conversationBucketHot)
			if idErr != nil {
				return fmt.Errorf("read session %s: %w", tabID, idErr)
			}
			normalizedMsgs, idErr = loadConversationValuesInOrder(db, tabID, hotIDs)
			if idErr != nil {
				return fmt.Errorf("read session %s: %w", tabID, idErr)
			}
			return nil
		}
		// Legacy fallback: load conversation_json only when normalized state is absent.
		if err := db.QueryRow(`SELECT conversation_json FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&conversation); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read session %s: %w", tabID, err)
		}
		return nil
	})
	if err != nil || session == nil {
		return session, err
	}
	if useNormalized {
		if normalizedMsgs == nil {
			normalizedMsgs = []interface{}{}
		}
		session.Conversation = normalizedMsgs
		return session, nil
	}
	if err := decodeTabConversation(session, conversation); err != nil {
		return nil, fmt.Errorf("read session %s: %w", tabID, err)
	}
	return session, nil
}

func (p *ProjectTabSessionPersist) upsertSessionDB(session *TabSessionData) error {
	_, err := p.upsertSessionDBWithVersion(session)
	return err
}

func (p *ProjectTabSessionPersist) upsertSessionDBWithVersion(session *TabSessionData) (int64, error) {
	hotIDs, payloads, err := conversationStorageKeysAndPayloads(session.Conversation)
	if err != nil {
		return 0, fmt.Errorf("marshal session %s: %w", session.TabID, err)
	}
	return p.applyConversationStateDB(session.TabID, conversationStateWrite{
		ReplaceHot:  true,
		HotIDs:      hotIDs,
		Upserts:     payloads,
		DiffUpserts: true,
		Session:     session,
	})
}

type sessionHead struct {
	data    TabSessionData
	convLen int
	updated time.Time
}

// listSessionHeadsDB ranks sessions without decoding conversation JSON.
func (p *ProjectTabSessionPersist) listSessionHeadsDB() ([]sessionHead, error) {
	var heads []sessionHead
	err := p.withSessionDB(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT tab_id, project_path, conversation_cleared_at, last_active_at, updated_at, conversation_count FROM tab_sessions`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var head sessionHead
			var updated int64
			if err := rows.Scan(&head.data.TabID, &head.data.ProjectPath, &head.data.ConversationClearedAt, &head.data.LastActiveAt, &updated, &head.convLen); err != nil {
				return err
			}
			head.updated = time.Unix(0, updated)
			heads = append(heads, head)
		}
		return rows.Err()
	})
	return heads, err
}

// ProjectMessageCounts returns the best-known persisted chat message count
// (hot tail + archive when not explicitly cleared) keyed by normalized
// project_path in a single SQLite query without decoding conversation JSON.
func (p *ProjectTabSessionPersist) ProjectMessageCounts() (map[string]int, error) {
	if p == nil {
		return nil, nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	counts := make(map[string]int)
	err := p.withSessionDB(func(db *sql.DB) error {
		rows, err := db.Query(`
			SELECT s.project_path, s.conversation_count, COALESCE(a.message_count, 0), s.conversation_cleared_at
			FROM tab_sessions s
			LEFT JOIN conversation_view_archives a ON a.tab_id = s.tab_id
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var projectPath string
			var convCount, archiveCount int
			var clearedAt int64
			if err := rows.Scan(&projectPath, &convCount, &archiveCount, &clearedAt); err != nil {
				return err
			}
			key := normalizeProjectSessionPath(projectPath)
			if key == "" {
				continue
			}
			total := convCount
			if clearedAt == 0 {
				total += archiveCount
			}
			if total < 0 {
				total = 0
			}
			if prev, exists := counts[key]; !exists || total > prev {
				counts[key] = total
			}
		}
		return rows.Err()
	})
	return counts, err
}

func (p *ProjectTabSessionPersist) sessionIDsByProject(db *sql.DB, projectPath string) ([]string, error) {
	rows, err := db.Query(`SELECT tab_id, project_path FROM tab_sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		if strings.TrimSpace(id) == "" || normalizeProjectSessionPath(path) != projectPath {
			continue
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func resetConversationStateTx(tx *sql.Tx, tabID string, now time.Time) error {
	var version int64
	if err := tx.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&version); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tab_conversation_message_fields WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tab_conversation_messages WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	// Even a legacy row without normalized state gets a versioned empty state
	// so a clear always advances the conversation version.
	return writeConversationStateRow(tx, tabID, []string{}, []string{}, version+1, now)
}

func deleteConversationStateTx(tx *sql.Tx, tabID string) error {
	if _, err := tx.Exec(`DELETE FROM tab_conversation_message_fields WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tab_conversation_messages WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tab_conversation_order WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tab_conversation_state WHERE tab_id = ?`, tabID); err != nil {
		return err
	}
	return nil
}

func (p *ProjectTabSessionPersist) clearSessionDB(tabID string, clearedAt int64, lastActive string) error {
	return p.withSessionDB(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		now := time.Now()
		res, err := tx.Exec(`UPDATE tab_sessions SET conversation_json = '[]', conversation_count = 0, conversation_cleared_at = ?, last_active_at = ?, updated_at = ? WHERE tab_id = ?`,
			clearedAt, lastActive, now.UnixNano(), tabID)
		if err != nil {
			return fmt.Errorf("clear session %s: %w", tabID, err)
		}
		n, _ := res.RowsAffected()
		_, stateExists, stateErr := loadConversationStateRow(tx, tabID)
		if stateErr != nil {
			return fmt.Errorf("clear session %s: %w", tabID, stateErr)
		}
		if n > 0 || stateExists {
			if err := resetConversationStateTx(tx, tabID, now); err != nil {
				return fmt.Errorf("clear session state %s: %w", tabID, err)
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, tabID); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func (p *ProjectTabSessionPersist) clearProjectSessionsDB(projectPath string, clearedAt int64, lastActive string) (int, error) {
	var cleared int
	err := p.withSessionDB(func(db *sql.DB) error {
		ids, err := p.sessionIDsByProject(db, projectPath)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		now := time.Now()
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE tab_sessions SET conversation_json = '[]', conversation_count = 0, conversation_cleared_at = ?, last_active_at = ?, updated_at = ? WHERE tab_id = ?`,
				clearedAt, lastActive, now.UnixNano(), id); err != nil {
				return fmt.Errorf("clear session %s: %w", id, err)
			}
			if err := resetConversationStateTx(tx, id, now); err != nil {
				return fmt.Errorf("clear session state %s: %w", id, err)
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, id); err != nil {
				return err
			}
		}
		if staged := taskCopyArchiveTabID(projectPath); staged != "" {
			if err := deleteConversationStateTx(tx, staged); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, staged); err != nil {
				return err
			}
		}
		cleared = len(ids)
		return tx.Commit()
	})
	return cleared, err
}

func (p *ProjectTabSessionPersist) deleteSessionDB(tabID string) error {
	return p.withSessionDB(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`DELETE FROM tab_sessions WHERE tab_id = ?`, tabID); err != nil {
			return fmt.Errorf("delete session %s: %w", tabID, err)
		}
		if err := deleteConversationStateTx(tx, tabID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, tabID); err != nil {
			return err
		}
		return tx.Commit()
	})
}

func (p *ProjectTabSessionPersist) deleteProjectSessionsDB(projectPath string) (int, error) {
	removed := map[string]struct{}{}
	indexIDs := make([]string, 0)
	staged := taskCopyArchiveTabID(projectPath)
	err := p.withSessionDB(func(db *sql.DB) error {
		// Scan only id + project_path from tab_index and delete matching rows
		// directly instead of loading and rewriting the entire tab_index table.
		rows, err := db.Query(`SELECT id, project_path FROM tab_index`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, path string
			if scanErr := rows.Scan(&id, &path); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			if normalizeProjectSessionPath(path) != projectPath {
				continue
			}
			id = strings.TrimSpace(id)
			if id != "" {
				removed[id] = struct{}{}
				indexIDs = append(indexIDs, id)
			}
		}
		if closeErr := rows.Close(); closeErr != nil {
			return closeErr
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return rowsErr
		}

		ids, err := p.sessionIDsByProject(db, projectPath)
		if err != nil {
			return err
		}
		for _, id := range ids {
			removed[id] = struct{}{}
		}
		if len(removed) == 0 && staged == "" {
			return nil
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, id := range indexIDs {
			if _, err := tx.Exec(`DELETE FROM tab_index WHERE id = ?`, id); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("delete tab_index %s: %w", id, err)
			}
		}
		for id := range removed {
			if _, err := tx.Exec(`DELETE FROM tab_sessions WHERE tab_id = ?`, id); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("delete session %s: %w", id, err)
			}
			if err := deleteConversationStateTx(tx, id); err != nil {
				_ = tx.Rollback()
				return err
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, id); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if staged != "" {
			if err := deleteConversationStateTx(tx, staged); err != nil {
				_ = tx.Rollback()
				return err
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, staged); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return 0, err
	}
	dir, dirErr := p.sessionsDir()
	if dirErr == nil {
		for id := range removed {
			_ = os.Remove(filepath.Join(dir, id+".json"))
			removeConversationViewArchive(dir, id)
		}
		if staged != "" {
			removeConversationViewArchive(dir, staged)
		}
	}
	return len(removed), nil
}

func (p *ProjectTabSessionPersist) loadConversationArchiveDB(tabID string) ([]interface{}, error) {
	var normalizedMsgs []interface{}
	var legacyRaw string
	foundLegacy := false
	useNormalized := false
	err := p.withSessionDB(func(db *sql.DB) error {
		var ver int64
		verErr := db.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&ver)
		if verErr != nil && !errors.Is(verErr, sql.ErrNoRows) {
			return fmt.Errorf("read conversation archive %s: %w", tabID, verErr)
		}
		if verErr == nil {
			useNormalized = true
			archiveIDs, idErr := loadConversationBucketIDs(db, tabID, conversationBucketArchive)
			if idErr != nil {
				return fmt.Errorf("read conversation archive %s: %w", tabID, idErr)
			}
			normalizedMsgs, idErr = loadConversationValuesInOrder(db, tabID, archiveIDs)
			if idErr != nil {
				return fmt.Errorf("read conversation archive %s: %w", tabID, idErr)
			}
			return nil
		}
		err := db.QueryRow(`SELECT messages_json FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&legacyRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read conversation archive %s: %w", tabID, err)
		}
		foundLegacy = true
		return nil
	})
	if err != nil {
		return []interface{}{}, err
	}
	if useNormalized {
		if normalizedMsgs == nil {
			normalizedMsgs = []interface{}{}
		}
		return normalizedMsgs, nil
	}
	if !foundLegacy {
		return []interface{}{}, nil
	}
	var decoded []interface{}
	if json.Unmarshal([]byte(legacyRaw), &decoded) != nil || len(decoded) == 0 {
		return []interface{}{}, nil
	}
	return decoded, nil
}

func (p *ProjectTabSessionPersist) loadConversationArchiveMessageDB(tabID, id string) (map[string]interface{}, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	var normalizedMsg map[string]interface{}
	var legacyRaw string
	foundLegacy := false
	useNormalized := false
	err := p.withSessionDB(func(db *sql.DB) error {
		var ver int64
		verErr := db.QueryRow(`SELECT version FROM tab_conversation_state WHERE tab_id = ?`, tabID).Scan(&ver)
		if verErr != nil && !errors.Is(verErr, sql.ErrNoRows) {
			return fmt.Errorf("read conversation archive message %s/%s: %w", tabID, id, verErr)
		}
		if verErr == nil {
			useNormalized = true
			baseKey := conversationStorageKeyFromID(id)
			dupPrefix := baseKey + "#dup:"
			dupUpper := baseKey + "#dup;"
			// Prefer the archive bucket, falling back to the hot bucket when a
			// compacted turn is still inside the hot window (SyncProjectTabConversation
			// keeps the fuller stored row in place instead of overwriting it).
			var foundBucket int
			var storageKey string
			rowErr := db.QueryRow(`SELECT bucket, message_id FROM tab_conversation_order
				WHERE tab_id = ? AND bucket IN (?, ?) AND (message_id = ? OR (message_id >= ? AND message_id < ?))
				ORDER BY CASE WHEN bucket = ? THEN 0 ELSE 1 END, position ASC LIMIT 1`,
				tabID, conversationBucketArchive, conversationBucketHot, baseKey, dupPrefix, dupUpper, conversationBucketArchive,
			).Scan(&foundBucket, &storageKey)
			if errors.Is(rowErr, sql.ErrNoRows) {
				return nil
			}
			if rowErr != nil {
				return fmt.Errorf("lookup conversation archive message %s/%s: %w", tabID, id, rowErr)
			}
			values, loadErr := loadConversationValueMap(db, tabID, []string{storageKey})
			if loadErr != nil {
				return fmt.Errorf("load conversation archive message %s/%s: %w", tabID, id, loadErr)
			}
			candidate := conversationViewMap(values[storageKey])
			if foundBucket == conversationBucketHot && !storedValueFuller(candidate) {
				return nil
			}
			normalizedMsg = candidate
			return nil
		}
		err := db.QueryRow(`SELECT messages_json FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&legacyRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read conversation archive message %s/%s: %w", tabID, id, err)
		}
		foundLegacy = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if useNormalized {
		return normalizedMsg, nil
	}
	if !foundLegacy {
		return nil, nil
	}
	var decoded []interface{}
	if json.Unmarshal([]byte(legacyRaw), &decoded) != nil || len(decoded) == 0 {
		return nil, nil
	}
	for _, raw := range decoded {
		if conversationMessageID(raw) != id {
			continue
		}
		return conversationViewMap(raw), nil
	}
	return nil, nil
}

func (p *ProjectTabSessionPersist) saveConversationArchiveDB(tabID string, messages []interface{}) error {
	archiveIDs, payloads, err := conversationStorageKeysAndPayloads(messages)
	if err != nil {
		return fmt.Errorf("marshal conversation archive %s: %w", tabID, err)
	}
	_, err = p.applyConversationStateDB(tabID, conversationStateWrite{
		ReplaceArchive: true,
		ArchiveIDs:     archiveIDs,
		Upserts:        payloads,
		DiffUpserts:    true,
	})
	if err != nil {
		return fmt.Errorf("save conversation archive %s: %w", tabID, err)
	}
	return nil
}

func (p *ProjectTabSessionPersist) conversationArchiveCountDB(tabID string) (int, error) {
	var count int
	err := p.withSessionDB(func(db *sql.DB) error {
		state, exists, stateErr := loadConversationStateRow(db, tabID)
		if stateErr != nil {
			return stateErr
		}
		if exists {
			count = len(state.ArchiveIDs)
			return nil
		}
		err := db.QueryRow(`SELECT message_count FROM conversation_view_archives WHERE tab_id = ?`, tabID).Scan(&count)
		if errors.Is(err, sql.ErrNoRows) {
			count = 0
			return nil
		}
		return err
	})
	return count, err
}

func (p *ProjectTabSessionPersist) cleanupOrphanSessionsDB(index *TabIndex, cutoff time.Time) {
	if index == nil {
		return
	}
	known := make(map[string]bool, len(index.Tabs))
	for _, entry := range index.Tabs {
		known[entry.ID] = true
	}
	err := p.withSessionDB(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT tab_id, updated_at FROM tab_sessions`)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var id string
			var updated int64
			if err := rows.Scan(&id, &updated); err != nil {
				_ = rows.Close()
				return err
			}
			if known[id] || !time.Unix(0, updated).Before(cutoff) {
				continue
			}
			stale = append(stale, id)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		if len(stale) == 0 {
			return nil
		}
		// One transaction instead of two implicit per-row transactions per
		// deleted session (a large orphan sweep paid 2N commits/fsyncs).
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, id := range stale {
			if _, err := tx.Exec(`DELETE FROM tab_sessions WHERE tab_id = ?`, id); err != nil {
				return err
			}
			if err := deleteConversationStateTx(tx, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM conversation_view_archives WHERE tab_id = ?`, id); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		for _, id := range stale {
			log.Printf("[session-persist] cleanup: removed orphaned session %s", id)
		}
		return nil
	})
	if err != nil {
		log.Printf("[session-persist] cleanup: orphan scan failed: %v", err)
	}
}
