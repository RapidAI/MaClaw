package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const conversationSQLiteSchema = `
CREATE TABLE IF NOT EXISTS sessions (
    session_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL DEFAULT '',
    isolation_key TEXT NOT NULL DEFAULT '',
    detached_path TEXT NOT NULL DEFAULT '',
    active_branch_tip TEXT NOT NULL DEFAULT '',
    last_access_ns INTEGER NOT NULL DEFAULT 0,
    created_at_ns INTEGER NOT NULL DEFAULT 0,
    updated_at_ns INTEGER NOT NULL DEFAULT 0,
    metadata_json TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS conversation_entries (
    session_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    parent_id TEXT NOT NULL DEFAULT '',
    branch_info_json TEXT NOT NULL DEFAULT '{}',
    entry_json TEXT NOT NULL,
    entry_order INTEGER NOT NULL DEFAULT 0,
    created_at_ns INTEGER NOT NULL DEFAULT 0,
    updated_at_ns INTEGER NOT NULL DEFAULT 0,
    role TEXT NOT NULL DEFAULT '',
    tool_name TEXT NOT NULL DEFAULT '',
    tool_call_id TEXT NOT NULL DEFAULT '',
    content_text TEXT NOT NULL DEFAULT '',
    ts_ns INTEGER NOT NULL DEFAULT 0,
    compaction_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (session_id, node_id),
    FOREIGN KEY (session_id) REFERENCES sessions(session_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS conversation_entries_parent
    ON conversation_entries(session_id, parent_id);
CREATE INDEX IF NOT EXISTS conversation_entries_updated
    ON conversation_entries(session_id, updated_at_ns);
CREATE INDEX IF NOT EXISTS conversation_entries_walk
    ON conversation_entries(session_id, node_id, parent_id);
CREATE INDEX IF NOT EXISTS conversation_entries_order
    ON conversation_entries(session_id, entry_order, node_id);
CREATE TABLE IF NOT EXISTS conversation_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
`

// conversationMetaLegacyImportKey marks that the one-shot legacy JSON import
// committed. Deciding "already imported" from the database file's existence
// strands legacy sessions when the process dies after the file is created but
// before the import transaction commits: the next open would skip the import
// while the untouched JSON files are never read again.
const conversationMetaLegacyImportKey = "legacy_import"

type conversationSQLiteStore struct {
	db   *sql.DB
	path string
}

type legacyConversationMigration struct {
	sessions map[string]persistedSession
	detached map[string]string
	files    []string
}

func conversationSQLitePath(storePath string) string {
	ext := filepath.Ext(storePath)
	return strings.TrimSuffix(storePath, ext) + ".db"
}

func openConversationSQLite(storePath string) (*conversationSQLiteStore, error) {
	dbPath := conversationSQLitePath(storePath)
	_, statErr := os.Stat(dbPath)
	newDB := os.IsNotExist(statErr)
	if statErr != nil && !newDB {
		return nil, statErr
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	// WAL + NORMAL keeps committed transactions durable across process crashes
	// (the recovery-checkpoint case) without paying an fsync on every
	// debounced flush and every synchronous tool checkpoint.
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &conversationSQLiteStore{db: db, path: dbPath}
	fail := func(err error) (*conversationSQLiteStore, error) {
		_ = db.Close()
		if newDB {
			_ = os.Remove(dbPath)
			_ = os.Remove(dbPath + "-wal")
			_ = os.Remove(dbPath + "-shm")
		}
		return nil, err
	}
	if _, err := db.Exec(conversationSQLiteSchema); err != nil {
		return fail(err)
	}
	if err := ensureConversationSearchSchema(db); err != nil {
		return fail(err)
	}
	imported, err := sqliteLegacyImportDone(db)
	if err != nil {
		return fail(err)
	}
	if !imported {
		migration, err := readLegacyConversationMigration(storePath)
		if err != nil {
			return fail(err)
		}
		if err := store.importLegacy(migration); err != nil {
			return fail(err)
		}
		for _, path := range migration.files {
			if err := os.Rename(path, path+".migrated.bak"); err != nil && !os.IsNotExist(err) {
				log.Printf("[ConversationMemory] migrated legacy file backup failed path=%q err=%v", path, err)
			}
		}
	}
	if err := backfillConversationSearchFields(db); err != nil {
		return fail(err)
	}
	return store, nil
}

func sqliteLegacyImportDone(db *sql.DB) (bool, error) {
	var value string
	err := db.QueryRow(`SELECT value FROM conversation_meta WHERE key=?`, conversationMetaLegacyImportKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return value != "", nil
}

func readLegacyConversationMigration(storePath string) (legacyConversationMigration, error) {
	migration := legacyConversationMigration{
		sessions: map[string]persistedSession{},
		detached: map[string]string{},
	}
	seen := map[string]struct{}{}
	readSnapshot := func(path string) (memorySnapshot, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return memorySnapshot{}, err
		}
		var snapshot memorySnapshot
		if err := json.Unmarshal(data, &snapshot); err != nil {
			return memorySnapshot{}, fmt.Errorf("parse legacy conversation %s: %w", path, err)
		}
		if _, ok := seen[path]; !ok {
			seen[path] = struct{}{}
			migration.files = append(migration.files, path)
		}
		return snapshot, nil
	}
	if _, err := os.Stat(storePath); err == nil {
		snapshot, err := readSnapshot(storePath)
		if err != nil {
			return migration, err
		}
		for userID, session := range snapshot.Sessions {
			migration.sessions[userID] = normalizeLegacyPersistedSession(session, snapshot.SchemaVersion)
		}
	} else if !os.IsNotExist(err) {
		return migration, err
	}

	indexPath := storePath + ".detached.json"
	var indexedPaths []string
	if data, err := os.ReadFile(indexPath); err == nil {
		var index detachedSessionIndex
		if err := json.Unmarshal(data, &index); err != nil {
			return migration, fmt.Errorf("parse detached index: %w", err)
		}
		migration.files = append(migration.files, indexPath)
		for userID, path := range index.Sessions {
			userID, path = strings.TrimSpace(userID), strings.TrimSpace(path)
			if userID == "" || path == "" {
				continue
			}
			migration.detached[userID] = path
			indexedPaths = append(indexedPaths, path)
		}
	} else if !os.IsNotExist(err) {
		return migration, err
	}
	transcriptPaths, _ := filepath.Glob(filepath.Join(filepath.Dir(storePath), "session-transcripts", "*.json"))
	paths := append(indexedPaths, transcriptPaths...)
	sort.Strings(paths)
	processed := map[string]struct{}{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if _, ok := processed[path]; ok {
			continue
		}
		processed[path] = struct{}{}
		snapshot, err := readSnapshot(path)
		if err != nil {
			return migration, err
		}
		for userID, session := range snapshot.Sessions {
			session = normalizeLegacyPersistedSession(session, snapshot.SchemaVersion)
			current, exists := migration.sessions[userID]
			if !exists || persistedSessionReplaces(current, session) {
				migration.sessions[userID] = session
			}
			if _, indexed := migration.detached[userID]; !indexed {
				migration.detached[userID] = path
			}
		}
	}
	return migration, nil
}

func persistedSessionReplaces(current, candidate persistedSession) bool {
	if candidate.LastAccess.IsZero() {
		return false
	}
	return current.LastAccess.IsZero() || candidate.LastAccess.After(current.LastAccess)
}

func normalizeLegacyPersistedSession(session persistedSession, schemaVersion int) persistedSession {
	entries := session.Entries
	if snapshotEntriesNeedSanitize(schemaVersion) {
		entries, _ = sanitizeConversationEntriesForPersistence(entries)
	}
	entries = repairOrphanedToolEntries(entries)
	entries = DeduplicateAdjacentAssistantEntries(entries)
	if len(entries) > 0 {
		needsNodeIDs := false
		for _, entry := range entries {
			if entry.ID == "" {
				needsNodeIDs = true
				break
			}
		}
		if needsNodeIDs {
			tree := NewConversationTreeWithTip(entries, session.ActiveBranchTipID)
			session.Entries = tree.AllConversationEntries()
			session.ActiveBranchTipID = tree.TipID()
		} else {
			session.Entries = entries
			tipFound := false
			for _, entry := range entries {
				if entry.ID == session.ActiveBranchTipID {
					tipFound = true
					break
				}
			}
			if !tipFound {
				session.ActiveBranchTipID = entries[len(entries)-1].ID
			}
		}
	} else {
		session.Entries = nil
		session.ActiveBranchTipID = ""
	}
	if strings.TrimSpace(session.InFlightTask) != "" && session.InFlightSetAt.IsZero() {
		session.InFlightSetAt = session.LastAccess
	}
	if session.UnfinishedSlot != nil {
		session.UnfinishedSlot.LegacySessionID = nil
	}
	for _, slot := range session.RecoverySlots {
		if slot != nil {
			slot.LegacySessionID = nil
		}
	}
	return session
}

func (s *conversationSQLiteStore) importLegacy(migration legacyConversationMigration) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	userIDs := make([]string, 0, len(migration.sessions))
	for userID := range migration.sessions {
		userIDs = append(userIDs, userID)
	}
	sort.Strings(userIDs)
	for _, userID := range userIDs {
		session := migration.sessions[userID]
		if staleProjectSession(userID, session, now) {
			continue
		}
		if err := writeSQLiteSession(tx, userID, session, migration.detached[userID], nil, true); err != nil {
			return err
		}
	}
	for userID, path := range migration.detached {
		if _, ok := migration.sessions[userID]; ok {
			continue
		}
		session := persistedSession{}
		if err := writeSQLiteSession(tx, userID, session, path, nil, true); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO conversation_meta(key, value) VALUES(?, ?)`, conversationMetaLegacyImportKey, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

func staleProjectSession(userID string, session persistedSession, now time.Time) bool {
	if !strings.HasPrefix(userID, "desktop-user:") || len(userID) <= len("desktop-user:") {
		return false
	}
	hasRecovery := unfinishedSlotIsPendingDecision(session.UnfinishedSlot) || len(session.RecoverySlots) > 0 || strings.TrimSpace(session.InFlightTask) != ""
	return !hasRecovery && !session.LastAccess.IsZero() && now.Sub(session.LastAccess) > 30*24*time.Hour
}

func sessionProjectID(userID string) string {
	if strings.HasPrefix(userID, "desktop-user:") {
		return strings.TrimPrefix(userID, "desktop-user:")
	}
	return ""
}

func sessionLastAccessNS(session persistedSession) int64 {
	if session.LastAccess.IsZero() {
		return 0
	}
	return session.LastAccess.UnixNano()
}

func writeSQLiteSession(tx *sql.Tx, userID string, session persistedSession, detachedPath string, baseline []ConversationEntry, writeEntries bool) error {
	var plan sqliteEntryPlan
	if writeEntries {
		var err error
		plan, err = planSQLiteEntries(session.Entries, baseline)
		if err != nil {
			return fmt.Errorf("conversation session %q: %w", userID, err)
		}
	}
	_, err := writePlannedSQLiteSession(tx, userID, session, detachedPath, plan, nil, false, writeEntries)
	return err
}

func writePlannedSQLiteSession(tx *sql.Tx, userID string, session persistedSession, detachedPath string, plan sqliteEntryPlan, orders map[string]int, ordersKnown, writeEntries bool) (map[string]int, error) {
	metadata := session
	metadata.Entries = nil
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixNano()
	lastAccess := sessionLastAccessNS(session)
	_, err = tx.Exec(`
INSERT INTO sessions(session_id, project_id, isolation_key, detached_path, active_branch_tip,
    last_access_ns, created_at_ns, updated_at_ns, metadata_json)
VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(session_id) DO UPDATE SET
    project_id=excluded.project_id, isolation_key=excluded.isolation_key,
    detached_path=excluded.detached_path, active_branch_tip=excluded.active_branch_tip,
    last_access_ns=excluded.last_access_ns, updated_at_ns=excluded.updated_at_ns,
    metadata_json=excluded.metadata_json`,
		userID, sessionProjectID(userID), detachedPath, detachedPath, session.ActiveBranchTipID,
		lastAccess, lastAccess, now, string(metadataJSON))
	if err != nil || !writeEntries || (len(plan.upserts) == 0 && len(plan.deletes) == 0) {
		if err != nil || !ordersKnown {
			return nil, err
		}
		return orders, err
	}
	ftsStmts, err := prepareConversationFTSStmts(tx, len(plan.upserts) > 0)
	if err != nil {
		return nil, err
	}
	defer ftsStmts.Close()
	if len(plan.deletes) > 0 {
		delStmt, err := tx.Prepare(`DELETE FROM conversation_entries WHERE session_id=? AND node_id=?`)
		if err != nil {
			return nil, err
		}
		defer delStmt.Close()
		for _, id := range plan.deletes {
			if err := ftsStmts.delete(userID, id); err != nil {
				return nil, err
			}
			if _, err := delStmt.Exec(userID, id); err != nil {
				return nil, err
			}
		}
	}
	baselineOrder := cloneEntryOrders(orders)
	if !ordersKnown {
		baselineOrder = map[string]int{}
	}
	if len(plan.upserts) == 0 {
		for _, id := range plan.deletes {
			delete(baselineOrder, id)
		}
		if !ordersKnown {
			return nil, nil
		}
		return baselineOrder, nil
	}
	maxOrder := 0
	for _, order := range baselineOrder {
		if order > maxOrder {
			maxOrder = order
		}
	}
	if !ordersKnown {
		orderRows, err := tx.Query(`SELECT node_id, entry_order FROM conversation_entries INDEXED BY conversation_entries_order WHERE session_id=?`, userID)
		if err != nil {
			return nil, err
		}
		for orderRows.Next() {
			var nodeID string
			var order int
			if err := orderRows.Scan(&nodeID, &order); err != nil {
				_ = orderRows.Close()
				return nil, err
			}
			baselineOrder[nodeID] = order
			if order > maxOrder {
				maxOrder = order
			}
		}
		if err := orderRows.Close(); err != nil {
			return nil, err
		}
	}
	for _, id := range plan.deletes {
		delete(baselineOrder, id)
	}
	upsertStmt, err := tx.Prepare(`
INSERT INTO conversation_entries(session_id, node_id, parent_id, branch_info_json,
    entry_json, entry_order, created_at_ns, updated_at_ns, role, tool_name, tool_call_id, content_text, ts_ns, compaction_id)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(session_id,node_id) DO UPDATE SET
    parent_id=excluded.parent_id, branch_info_json=excluded.branch_info_json,
    entry_json=excluded.entry_json, entry_order=excluded.entry_order,
    updated_at_ns=excluded.updated_at_ns,
    role=excluded.role, tool_name=excluded.tool_name, tool_call_id=excluded.tool_call_id,
    content_text=excluded.content_text, ts_ns=excluded.ts_ns, compaction_id=excluded.compaction_id`)
	if err != nil {
		return nil, err
	}
	defer upsertStmt.Close()
	for _, entry := range plan.upserts {
		order, ok := baselineOrder[entry.id]
		if !ok {
			maxOrder++
			order = maxOrder
			baselineOrder[entry.id] = order
		}
		created := entry.created
		if created == 0 {
			created = now
		}
		branchInfo := `{"root":false}`
		if entry.parentID == "" {
			branchInfo = `{"root":true}`
		}
		if _, err := upsertStmt.Exec(
			userID, entry.id, entry.parentID, branchInfo, entry.payload, order, created, now,
			entry.role, entry.toolName, entry.toolCallID, entry.contentText, entry.tsNS, entry.compactionID); err != nil {
			return nil, err
		}
		if err := ftsStmts.upsert(userID, entry.id, strings.ToLower(entry.role), strings.ToLower(entry.toolName), strings.ToLower(entry.contentText)); err != nil {
			return nil, err
		}
	}
	return baselineOrder, nil
}

func cloneEntryOrders(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for id, order := range in {
		out[id] = order
	}
	return out
}

func (cm *ConversationMemory) sqliteActive() bool {
	return cm != nil && cm.sqlite != nil && !cm.legacyJSON && conversationSQLitePath(cm.storePath) == cm.sqlite.path
}

// sqliteReadable reports whether entries can be read from the opened SQLite
// store. It stays true if a caller changes storePath after opening (legacy
// fallback tests do this), while writes continue to follow sqliteActive.
func (cm *ConversationMemory) sqliteReadable() bool {
	return cm != nil && cm.sqlite != nil && !cm.legacyJSON
}

func (cm *ConversationMemory) loadFromSQLite() error {
	rows, err := cm.sqlite.db.Query(`SELECT session_id, detached_path, metadata_json FROM sessions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	detached := map[string]string{}
	now := time.Now()
	for rows.Next() {
		var userID, detachedPath, metadataJSON string
		if err := rows.Scan(&userID, &detachedPath, &metadataJSON); err != nil {
			return err
		}
		var session persistedSession
		if err := json.Unmarshal([]byte(metadataJSON), &session); err != nil {
			return fmt.Errorf("decode SQLite session %q: %w", userID, err)
		}
		if staleProjectSession(userID, session, now) {
			cm.markSessionDeleted(userID)
			continue
		}
		if detachedPath != "" {
			detached[userID] = detachedPath
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		sh.sessions[userID] = conversationSessionFromPersisted(session)
		sh.sessions[userID].entriesLoaded = false
		sh.sessions[userID].entries = nil
		sh.mu.Unlock()
	}
	if err := rows.Err(); err != nil {
		return err
	}
	cm.detachedMu.Lock()
	cm.detached = detached
	cm.detachedMu.Unlock()
	if cm.promoteRecoverableCheckpoints(now) == 0 {
		cm.expireStaleInFlightTasks(now, InFlightTaskLease)
	}
	return nil
}

func (s *conversationSQLiteStore) loadEntries(userID string) ([]ConversationEntry, map[string]int, error) {
	rows, err := s.db.Query(`SELECT entry_order, entry_json FROM conversation_entries WHERE session_id=? ORDER BY entry_order, node_id`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var entries []ConversationEntry
	orders := map[string]int{}
	for rows.Next() {
		var order int
		var payload string
		if err := rows.Scan(&order, &payload); err != nil {
			return nil, nil, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			return nil, nil, err
		}
		entries = append(entries, entry)
		if entry.ID != "" {
			orders[entry.ID] = order
		}
	}
	return entries, orders, rows.Err()
}

func (s *conversationSQLiteStore) loadEntry(userID, nodeID string) (ConversationEntry, bool, error) {
	var payload string
	err := s.db.QueryRow(`SELECT entry_json FROM conversation_entries WHERE session_id=? AND node_id=?`, userID, nodeID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationEntry{}, false, nil
	}
	if err != nil {
		return ConversationEntry{}, false, err
	}
	var entry ConversationEntry
	if err := json.Unmarshal([]byte(payload), &entry); err != nil {
		return ConversationEntry{}, false, err
	}
	return entry, true, nil
}

func (s *conversationSQLiteStore) loadActiveBranch(userID, tipID string) ([]ConversationEntry, error) {
	if tipID == "" {
		latest, err := s.latestEntryID(userID)
		if err != nil || latest == "" {
			return nil, err
		}
		tipID = latest
	}
	entries, err := s.loadBranchFromTip(userID, tipID)
	if err != nil || len(entries) > 0 {
		return entries, err
	}
	latest, err := s.latestEntryID(userID)
	if err != nil || latest == "" || latest == tipID {
		return nil, err
	}
	return s.loadBranchFromTip(userID, latest)
}

func (s *conversationSQLiteStore) latestEntryID(userID string) (string, error) {
	var tipID string
	err := s.db.QueryRow(`SELECT node_id FROM conversation_entries INDEXED BY conversation_entries_order WHERE session_id=? ORDER BY entry_order DESC, node_id DESC LIMIT 1`, userID).Scan(&tipID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tipID, err
}

// conversationBranchFromTipSQL walks parent links from the tip using UNION
// (not UNION ALL) so a malformed cycle terminates when the same
// (node_id, parent_id) pair repeats. Unlike a path-prefix guard this keeps
// only two ids per recursive row instead of copying a growing path string,
// avoiding O(depth²) transient memory on long transcripts.
const conversationBranchFromTipSQL = `
WITH RECURSIVE branch(node_id, parent_id) AS (
    SELECT node_id, parent_id
    FROM conversation_entries INDEXED BY conversation_entries_walk
    WHERE session_id=? AND node_id=?
    UNION
    SELECT e.node_id, e.parent_id
    FROM conversation_entries e INDEXED BY conversation_entries_walk
    JOIN branch ON e.session_id=? AND e.node_id=branch.parent_id
    WHERE branch.parent_id<>''
)
SELECT branch.node_id, branch.parent_id, e.entry_json
FROM branch
JOIN conversation_entries e ON e.session_id=? AND e.node_id=branch.node_id`

func (s *conversationSQLiteStore) loadBranchFromTip(userID, tipID string) ([]ConversationEntry, error) {
	if strings.TrimSpace(tipID) == "" {
		return nil, nil
	}
	rows, err := s.db.Query(conversationBranchFromTipSQL, userID, tipID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type branchRow struct {
		parentID string
		entry    ConversationEntry
	}
	rowsList := make([]branchRow, 0)
	indexByID := make(map[string]int)
	for rows.Next() {
		var nodeID, parentID, payload string
		if err := rows.Scan(&nodeID, &parentID, &payload); err != nil {
			return nil, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			return nil, err
		}
		indexByID[nodeID] = len(rowsList)
		rowsList = append(rowsList, branchRow{parentID: parentID, entry: entry})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	path := make([]ConversationEntry, 0, len(rowsList))
	visited := make(map[string]bool, len(indexByID))
	for current := tipID; current != ""; {
		if visited[current] {
			break
		}
		visited[current] = true
		index, ok := indexByID[current]
		if !ok {
			break
		}
		row := rowsList[index]
		path = append(path, row.entry)
		current = row.parentID
	}
	for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
		path[left], path[right] = path[right], path[left]
	}
	return path, nil
}

// conversationBranchTailFromTipSQL walks the parent chain from the tip for at
// most limit rows. The depth bound makes the recursive term finite on a
// malformed cycle without a UNION dedup over the whole branch, and only the
// rows in the requested window are decoded.
const conversationBranchTailFromTipSQL = `
WITH RECURSIVE tail(node_id, parent_id, depth) AS (
    SELECT node_id, parent_id, 0
    FROM conversation_entries INDEXED BY conversation_entries_walk
    WHERE session_id=? AND node_id=?
    UNION ALL
    SELECT e.node_id, e.parent_id, tail.depth+1
    FROM conversation_entries e INDEXED BY conversation_entries_walk
    JOIN tail ON e.session_id=? AND e.node_id=tail.parent_id
    WHERE tail.parent_id<>'' AND tail.depth+1 < ?
)
SELECT tail.node_id, tail.parent_id, e.entry_json
FROM tail
JOIN conversation_entries e ON e.session_id=? AND e.node_id=tail.node_id
ORDER BY tail.depth ASC`

// loadActiveBranchTail returns the last limit entries of the active branch in
// chronological order without decoding the rest of the transcript. A caller
// that only inspects the recent end of a long conversation (last user line,
// recent turns) would otherwise allocate the whole branch on every call.
func (s *conversationSQLiteStore) loadActiveBranchTail(userID, tipID string, limit int) ([]ConversationEntry, error) {
	if limit <= 0 {
		return nil, nil
	}
	if tipID == "" {
		latest, err := s.latestEntryID(userID)
		if err != nil || latest == "" {
			return nil, err
		}
		tipID = latest
	}
	entries, err := s.loadBranchTailFromTip(userID, tipID, limit)
	if err != nil || len(entries) > 0 {
		return entries, err
	}
	latest, err := s.latestEntryID(userID)
	if err != nil || latest == "" || latest == tipID {
		return nil, err
	}
	return s.loadBranchTailFromTip(userID, latest, limit)
}

func (s *conversationSQLiteStore) loadBranchTailFromTip(userID, tipID string, limit int) ([]ConversationEntry, error) {
	if strings.TrimSpace(tipID) == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(conversationBranchTailFromTipSQL, userID, tipID, userID, limit, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Rows arrive tip-first. A cycle would repeat node ids inside the depth
	// window; skip the repeat so the tail holds each entry once.
	var rev []ConversationEntry
	seen := make(map[string]struct{}, limit)
	for rows.Next() {
		var nodeID, parentID, payload string
		if err := rows.Scan(&nodeID, &parentID, &payload); err != nil {
			return nil, err
		}
		if _, dup := seen[nodeID]; dup {
			continue
		}
		seen[nodeID] = struct{}{}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			return nil, err
		}
		rev = append(rev, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for left, right := 0, len(rev)-1; left < right; left, right = left+1, right-1 {
		rev[left], rev[right] = rev[right], rev[left]
	}
	return rev, nil
}

// noteSessionEntriesLoad counts a transcript read. Tests set it. Production
// leaves it nil, and a session whose entries are already in memory does not
// call it.
var noteSessionEntriesLoad func(userID string)

// blockSessionEntriesLoad, when it reports true, leaves that transcript
// unread. Tests use it for a failed read. Production leaves it nil.
var blockSessionEntriesLoad func(userID string) bool

func (cm *ConversationMemory) ensureSessionEntriesLoaded(userID string) bool {
	if !cm.sqliteReadable() {
		return true
	}
	sh := cm.shardNoWait(userID)
	for {
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil || s.entriesLoaded {
			sh.mu.Unlock()
			return true
		}
		epoch := s.entriesEpoch
		sh.mu.Unlock()
		if noteSessionEntriesLoad != nil {
			noteSessionEntriesLoad(userID)
		}
		if blockSessionEntriesLoad != nil && blockSessionEntriesLoad(userID) {
			return false
		}
		entries, orders, err := cm.sqlite.loadEntries(userID)
		if err != nil {
			// One session's transcript staying unread is not a partial store.
			// Flush already skips bodies that are not loaded, so this must not
			// freeze every other session's save.
			log.Printf("[ConversationMemory] SQLite entry load failed user=%q err=%v", userID, err)
			return false
		}
		sh.mu.Lock()
		s = sh.sessions[userID]
		if s == nil || s.entriesLoaded {
			sh.mu.Unlock()
			return true
		}
		if s.entriesEpoch != epoch {
			// A direct SQLite write committed while these rows were being
			// read. Retry so a stale transcript is never installed.
			sh.mu.Unlock()
			continue
		}
		// Loaded rows are already sanitized on disk, so the sanitized
		// baseline starts as the same slice instead of a second full copy of
		// the transcript. Every in-place edit clones first (the compaction
		// rewrites and RewriteAllSessions callbacks); every other mutation
		// replaces s.entries wholesale, so the baseline stays intact.
		s.entries = entries
		s.persistedEntries = entries
		// Loaded entries are already sanitized on disk. Keep only the sanitized
		// baseline: sanitizeConversationEntriesWithBaseline falls back to it when
		// no separate raw snapshot exists, so an untouched session does not hold
		// a third full slice of structs in memory.
		s.persistedRawEntries = nil
		s.entryOrder = orders
		s.entriesLoaded = true
		s.entryCacheAt = time.Now()
		sh.mu.Unlock()
		return true
	}
}

// ReleaseIdleEntries drops the decoded entry cache of clean SQLite-backed
// sessions that have been idle past idleTTL. Session metadata (branch tip,
// recovery slots, in-flight markers) stays resident so UI/list features keep
// working without decoding transcripts; later reads reload entries from the
// database on demand. Dirty sessions, in-flight turns and mailbox latches that
// still need history are never released.
func (cm *ConversationMemory) ReleaseIdleEntries(now time.Time, idleTTL time.Duration) int {
	if cm == nil || !cm.sqliteActive() {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	if idleTTL <= 0 {
		idleTTL = MemoryEntryIdleTTL
	}
	cm.ensureLoaded()
	// Serialize with mutations (checkpointMu) and flushes (flushMu) so an
	// unload cannot interleave between a Save's entry load and its write.
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()
	return cm.releaseLoadedSQLiteEntriesLocked(now, idleTTL, false)
}

// releaseCleanEntriesAfterFlush releases clean transcripts immediately after a
// durable flush wrote them. A mutation in progress makes the TryLock fail (and
// that mutation keeps its session dirty anyway); the periodic idle release
// handles it later. Callers must not hold checkpointMu or flushMu.
func (cm *ConversationMemory) releaseCleanEntriesAfterFlush() {
	if cm == nil || !cm.sqliteActive() || !cm.persistentLoadFinished() {
		return
	}
	if !cm.checkpointMu.TryLock() {
		return
	}
	defer cm.checkpointMu.Unlock()
	if !cm.flushMu.TryLock() {
		return
	}
	defer cm.flushMu.Unlock()
	cm.releaseLoadedSQLiteEntriesLocked(time.Now(), 0, true)
}

func (cm *ConversationMemory) releaseLoadedSQLiteEntriesLocked(now time.Time, idleTTL time.Duration, ignoreAge bool) int {
	cm.persistStateMu.Lock()
	globalDirty := cm.dirty && len(cm.dirtySessions) == 0 && len(cm.deletedSessions) == 0
	dirtySessions := make(map[string]struct{}, len(cm.dirtySessions))
	for userID := range cm.dirtySessions {
		dirtySessions[userID] = struct{}{}
	}
	cm.persistStateMu.Unlock()
	if globalDirty {
		return 0
	}
	cm.detachedMu.Lock()
	detachedPending := make(map[string]struct{}, len(cm.detachedPendingGen))
	for userID := range cm.detachedPendingGen {
		detachedPending[userID] = struct{}{}
	}
	cm.detachedMu.Unlock()

	released := 0
	for _, sh := range cm.shards {
		sh.mu.Lock()
		for userID, s := range sh.sessions {
			if s == nil || !s.entriesLoaded {
				continue
			}
			if s.clearEntries {
				// The visible transcript is empty but the DELETE has not
				// committed yet; keep the cache until the flush clears the rows.
				continue
			}
			if _, ok := dirtySessions[userID]; ok {
				continue
			}
			if _, ok := detachedPending[userID]; ok {
				continue
			}
			if strings.TrimSpace(s.inFlightTask) != "" {
				continue
			}
			if sessionRequiresLatchHistory(s) {
				continue
			}
			last := s.entryCacheAt
			if last.IsZero() {
				last = s.lastAccess
			}
			if !ignoreAge && !last.IsZero() && now.Sub(last) < idleTTL {
				continue
			}
			s.entries = nil
			s.persistedEntries = nil
			s.persistedRawEntries = nil
			s.entryOrder = nil
			s.entriesLoaded = false
			s.entryCacheAt = time.Time{}
			released++
		}
		sh.mu.Unlock()
	}
	return released
}

// updateCompactionEntrySQLite updates checkpoint separator rows directly in
// SQLite when the session transcript is not loaded in memory. It avoids
// hydrating the whole history just to rewrite one or two compaction fields.
func (cm *ConversationMemory) updateCompactionEntrySQLite(userID, compactionID, content string, replace bool) (bool, error) {
	if cm == nil || cm.sqlite == nil {
		return false, fmt.Errorf("conversation SQLite store is unavailable")
	}
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()
	tx, err := cm.sqlite.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT node_id, entry_json FROM conversation_entries
		WHERE session_id=? AND compaction_id=?`, userID, compactionID)
	if err != nil {
		return false, err
	}
	type compactionUpdate struct {
		nodeID        string
		entry         ConversationEntry
		payload       string
		searchText    string
		searchChanged bool
	}
	updates := make([]compactionUpdate, 0, 1)
	for rows.Next() {
		var nodeID, payload string
		if err := rows.Scan(&nodeID, &payload); err != nil {
			_ = rows.Close()
			return false, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			_ = rows.Close()
			return false, err
		}
		if entry.CompactionID != compactionID || strings.TrimSpace(entry.CompactionSource) == "" {
			continue
		}
		oldSearch := conversationEntrySearchText(entry)
		if replace {
			if strings.TrimSpace(content) != "" {
				entry.Content = content
			}
		}
		entry.CompactionSource = ""
		encoded, err := json.Marshal(entry)
		if err != nil {
			_ = rows.Close()
			return false, err
		}
		item := compactionUpdate{nodeID: nodeID, entry: entry, payload: string(encoded)}
		if replace {
			item.searchText = conversationEntrySearchText(entry)
			item.searchChanged = item.searchText != oldSearch
		}
		updates = append(updates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	_ = rows.Close()
	if len(updates) == 0 {
		return false, nil
	}
	now := time.Now().UnixNano()
	var updateStmt *sql.Stmt
	if replace {
		updateStmt, err = tx.Prepare(`UPDATE conversation_entries
			SET entry_json=?, role=?, tool_name=?, tool_call_id=?, content_text=?, ts_ns=?, updated_at_ns=?
			WHERE session_id=? AND node_id=?`)
	} else {
		updateStmt, err = tx.Prepare(`UPDATE conversation_entries SET entry_json=?, updated_at_ns=?
			WHERE session_id=? AND node_id=?`)
	}
	if err != nil {
		return false, err
	}
	defer updateStmt.Close()
	var ftsStmts *conversationFTSStmts
	defer func() {
		if ftsStmts != nil {
			ftsStmts.Close()
		}
	}()
	for _, item := range updates {
		if replace {
			tsNS := item.entry.Timestamp * int64(time.Millisecond)
			if _, err := updateStmt.Exec(
				item.payload, item.entry.Role, item.entry.ToolName, item.entry.ToolCallID,
				item.searchText, tsNS, now, userID, item.nodeID); err != nil {
				return false, err
			}
			if item.searchChanged {
				if ftsStmts == nil {
					ftsStmts, err = prepareConversationFTSStmts(tx, true)
					if err != nil {
						return false, err
					}
				}
				if err := ftsStmts.upsert(userID, item.nodeID,
					strings.ToLower(item.entry.Role), strings.ToLower(item.entry.ToolName), strings.ToLower(item.searchText)); err != nil {
					return false, err
				}
			}
		} else {
			if _, err := updateStmt.Exec(item.payload, now, userID, item.nodeID); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// noteDirectEntryUpdateSQLite refreshes metadata after a direct SQL entry
// update and drops any transcript cache a concurrent reader hydrated from the
// pre-update rows. Callers hold checkpointMu.
func (cm *ConversationMemory) noteDirectEntryUpdateSQLite(userID string, now time.Time) {
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	if cur := sh.sessions[userID]; cur != nil {
		cur.lastAccess = now
		cur.entryCacheAt = now
		cur.entriesEpoch++
		if cur.entriesLoaded {
			cur.entries = nil
			cur.persistedEntries = nil
			cur.persistedRawEntries = nil
			cur.entryOrder = nil
			cur.entriesLoaded = false
		}
	}
	sh.mu.Unlock()
	cm.markSessionDirty(userID)
}

func (cm *ConversationMemory) markSessionDeleted(userID string) {
	if cm == nil || cm.storePath == "" {
		return
	}
	cm.persistStateMu.Lock()
	if cm.deletedSessions == nil {
		cm.deletedSessions = map[string]struct{}{}
	}
	cm.deletedSessions[userID] = struct{}{}
	cm.dirty = true
	cm.persistStateMu.Unlock()
	cm.signalPersist()
}

func (cm *ConversationMemory) markSQLiteSessionDirty(userID string) {
	cm.persistStateMu.Lock()
	if cm.dirtySessions == nil {
		cm.dirtySessions = map[string]struct{}{}
	}
	cm.dirtySessions[userID] = struct{}{}
	cm.dirty = true
	cm.persistStateMu.Unlock()
	cm.signalPersist()
}

type sqlitePendingSession struct {
	userID       string
	session      persistedSession
	baseline     []ConversationEntry
	rawEntries   []ConversationEntry
	writeEntries bool
	clearEntries bool
	plan         sqliteEntryPlan
	orders       map[string]int
	ordersKnown  bool
	savedOrders  map[string]int
}

type sqliteEntryPlan struct {
	upserts []sqlitePlannedEntry
	deletes []string
}

type sqlitePlannedEntry struct {
	id          string
	parentID    string
	payload     string
	created     int64
	role        string
	toolName    string
	toolCallID  string
	contentText  string
	tsNS         int64
	compactionID string
}

// conversationEntriesEqual compares two ConversationEntry values directly
// without reflect.DeepEqual on the common path (scalar fields + string Content),
// avoiding O(M²) reflection allocations during per-turn SQLite flushes.
func conversationEntriesEqual(a, b ConversationEntry) bool {
	if a.ID != b.ID ||
		a.ParentID != b.ParentID ||
		a.Role != b.Role ||
		a.Timestamp != b.Timestamp ||
		a.ReasoningContent != b.ReasoningContent ||
		a.ThoughtSignature != b.ThoughtSignature ||
		a.ToolCallID != b.ToolCallID ||
		a.ToolName != b.ToolName ||
		a.ToolOutcome != b.ToolOutcome ||
		a.FailureKind != b.FailureKind ||
		a.FinishReason != b.FinishReason ||
		a.TerminalClass != b.TerminalClass ||
		a.CancelSource != b.CancelSource ||
		a.HostContinuation != b.HostContinuation ||
		a.HostTask != b.HostTask ||
		a.HostInitiated != b.HostInitiated ||
		a.HostAuthored != b.HostAuthored ||
		a.HostOpensOwnTask != b.HostOpensOwnTask ||
		a.CompactionID != b.CompactionID ||
		a.CompactionSource != b.CompactionSource ||
		a.CompactionFiles != b.CompactionFiles {
		return false
	}
	if (a.LocalFilePaths == nil) != (b.LocalFilePaths == nil) || len(a.LocalFilePaths) != len(b.LocalFilePaths) {
		return false
	}
	for i := range a.LocalFilePaths {
		if a.LocalFilePaths[i] != b.LocalFilePaths[i] {
			return false
		}
	}
	if a.Content != nil || b.Content != nil {
		sa, okA := a.Content.(string)
		sb, okB := b.Content.(string)
		if okA && okB {
			if sa != sb {
				return false
			}
		} else if !reflect.DeepEqual(a.Content, b.Content) {
			return false
		}
	}
	if a.ToolCalls != nil || b.ToolCalls != nil {
		if !reflect.DeepEqual(a.ToolCalls, b.ToolCalls) {
			return false
		}
	}
	return true
}

func planSQLiteEntries(entries, baseline []ConversationEntry) (sqliteEntryPlan, error) {
	// Index baseline by position instead of copying full entry structs into
	// the map; the slice already owns them and large flushes avoid another
	// O(N) copy of every ConversationEntry header.
	baselineIndex := make(map[string]int, len(baseline))
	for i, entry := range baseline {
		baselineIndex[entry.ID] = i
	}
	var plan sqliteEntryPlan
	currentIDs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.ID == "" {
			return sqliteEntryPlan{}, fmt.Errorf("conversation entry is missing a node ID")
		}
		currentIDs[entry.ID] = struct{}{}
		if index, ok := baselineIndex[entry.ID]; ok && conversationEntriesEqual(baseline[index], entry) {
			continue
		}
		payload, err := json.Marshal(entry)
		if err != nil {
			return sqliteEntryPlan{}, err
		}
		plan.upserts = append(plan.upserts, sqlitePlannedEntry{
			id:          entry.ID,
			parentID:    entry.ParentID,
			payload:     string(payload),
			created:     entry.Timestamp * int64(time.Millisecond),
			role:        entry.Role,
			toolName:    entry.ToolName,
			toolCallID:  entry.ToolCallID,
			contentText:  conversationEntrySearchText(entry),
			tsNS:         entry.Timestamp * int64(time.Millisecond),
			compactionID: entry.CompactionID,
		})
	}
	for id := range baselineIndex {
		if _, ok := currentIDs[id]; ok {
			continue
		}
		plan.deletes = append(plan.deletes, id)
	}
	return plan, nil
}

func (cm *ConversationMemory) flushSQLiteDirty() error {
	return cm.flushSQLiteDirtyForUser("")
}

func (cm *ConversationMemory) flushSQLiteDirtyForUser(onlyUser string) error {
	if !cm.persistentLoadFinished() {
		return errPersistentLoadPending
	}
	if cm.loadBroken.Load() {
		return fmt.Errorf("conversation SQLite store is in a failed load state")
	}
	cm.persistStateMu.Lock()
	dirty := cm.dirty
	dirtySessions := cm.dirtySessions
	deletedSessions := cm.deletedSessions
	globalDirty := dirty && len(dirtySessions) == 0 && len(deletedSessions) == 0
	if onlyUser != "" {
		dirtySessions = map[string]struct{}{}
		deletedSessions = map[string]struct{}{}
		if _, ok := cm.dirtySessions[onlyUser]; ok || globalDirty {
			dirtySessions[onlyUser] = struct{}{}
			delete(cm.dirtySessions, onlyUser)
		}
		if _, ok := cm.deletedSessions[onlyUser]; ok {
			deletedSessions[onlyUser] = struct{}{}
			delete(cm.deletedSessions, onlyUser)
		}
		dirty = len(dirtySessions) > 0 || len(deletedSessions) > 0
		cm.dirty = globalDirty || len(cm.dirtySessions) > 0 || len(cm.deletedSessions) > 0
	} else {
		cm.dirty = false
		cm.dirtySessions = nil
		cm.deletedSessions = nil
	}
	cm.persistStateMu.Unlock()
	if !dirty && len(dirtySessions) == 0 && len(deletedSessions) == 0 {
		return nil
	}
	restore := func(err error) error {
		cm.persistStateMu.Lock()
		cm.dirty = true
		if cm.dirtySessions == nil {
			cm.dirtySessions = map[string]struct{}{}
		}
		for userID := range dirtySessions {
			cm.dirtySessions[userID] = struct{}{}
		}
		if cm.deletedSessions == nil {
			cm.deletedSessions = map[string]struct{}{}
		}
		for userID := range deletedSessions {
			cm.deletedSessions[userID] = struct{}{}
		}
		cm.persistStateMu.Unlock()
		return err
	}
	if dirty && len(dirtySessions) == 0 && len(deletedSessions) == 0 {
		dirtySessions = map[string]struct{}{}
		for _, sh := range cm.shards {
			sh.mu.RLock()
			for userID := range sh.sessions {
				dirtySessions[userID] = struct{}{}
			}
			sh.mu.RUnlock()
		}
	}
	detached := cm.copyDetached()
	pending := make([]sqlitePendingSession, 0, len(dirtySessions))
	for userID := range dirtySessions {
		sh := cm.shardNoWait(userID)
		sh.mu.RLock()
		session := sh.sessions[userID]
		if session != nil {
			item := sqlitePendingSession{
				userID:  userID,
				session: persistedFromSession(session),
				// persistedEntries is only ever replaced as a whole slice (never
				// mutated in place), so snapshotting the header is enough.
				baseline:     session.persistedEntries,
				rawEntries:   append([]ConversationEntry(nil), session.entries...),
				writeEntries: session.entriesLoaded || session.clearEntries,
				clearEntries: session.clearEntries,
				orders:       session.entryOrder,
				ordersKnown:  session.entryOrder != nil,
			}
			if !item.writeEntries {
				item.session.Entries = nil
			}
			if item.clearEntries {
				// Existing rows are deleted wholesale in the transaction; plan
				// only inserts for whatever was saved after the clear.
				item.baseline = nil
				item.orders = nil
				item.ordersKnown = false
			}
			pending = append(pending, item)
		}
		sh.mu.RUnlock()
	}
	for i := range pending {
		if !pending[i].writeEntries {
			continue
		}
		plan, err := planSQLiteEntries(pending[i].session.Entries, pending[i].baseline)
		if err != nil {
			return restore(fmt.Errorf("conversation session %q: %w", pending[i].userID, err))
		}
		pending[i].plan = plan
	}
	tx, err := cm.sqlite.db.Begin()
	if err != nil {
		return restore(err)
	}
	for userID := range deletedSessions {
		if err := deleteConversationFTSSessionTx(tx, userID); err != nil {
			_ = tx.Rollback()
			return restore(err)
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE session_id=?`, userID); err != nil {
			_ = tx.Rollback()
			return restore(err)
		}
	}
	for i := range pending {
		if pending[i].clearEntries {
			if err := deleteConversationFTSSessionTx(tx, pending[i].userID); err != nil {
				_ = tx.Rollback()
				return restore(err)
			}
			if _, err := tx.Exec(`DELETE FROM conversation_entries WHERE session_id=?`, pending[i].userID); err != nil {
				_ = tx.Rollback()
				return restore(err)
			}
		}
		saved, err := writePlannedSQLiteSession(tx, pending[i].userID, pending[i].session, detached[pending[i].userID], pending[i].plan, pending[i].orders, pending[i].ordersKnown, pending[i].writeEntries)
		if err != nil {
			_ = tx.Rollback()
			return restore(err)
		}
		pending[i].savedOrders = saved
	}
	if err := tx.Commit(); err != nil {
		return restore(err)
	}
	for _, item := range pending {
		if !item.writeEntries {
			continue
		}
		sh := cm.shardNoWait(item.userID)
		sh.mu.Lock()
		if session := sh.sessions[item.userID]; session != nil {
			// The transaction just committed row changes for this session,
			// so bump the load epoch like the direct-write paths do: a
			// concurrent ensureSessionEntriesLoaded that read rows before
			// this commit (clearEntries wholesale delete, or a session
			// released by ReleaseIdleEntries between snapshot and commit)
			// must retry instead of installing the stale transcript.
			session.entriesEpoch++
			// item owns these slices after the transaction; transferring them
			// avoids copying the full transcript baseline on every flush.
			session.persistedEntries = item.session.Entries
			session.persistedRawEntries = item.rawEntries
			if item.clearEntries {
				session.entryOrder = item.savedOrders
				session.clearEntries = false
			} else if item.savedOrders != nil {
				session.entryOrder = item.savedOrders
			}
		}
		sh.mu.Unlock()
	}
	return nil
}

func (cm *ConversationMemory) bindSQLiteDetachedSession(userID, path string) error {
	cm.detachedMu.Lock()
	previous, had := cm.detached[userID]
	if cm.detached == nil {
		cm.detached = map[string]string{}
	}
	cm.detached[userID] = path
	cm.detachedMu.Unlock()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	session := persistedSession{}
	if current := sh.sessions[userID]; current != nil {
		session = persistedFromSession(current)
	}
	sh.mu.RUnlock()
	tx, err := cm.sqlite.db.Begin()
	if err == nil {
		err = writeSQLiteSession(tx, userID, session, path, nil, false)
	}
	if err == nil {
		err = tx.Commit()
	} else if tx != nil {
		_ = tx.Rollback()
	}
	if err != nil {
		cm.detachedMu.Lock()
		if had {
			cm.detached[userID] = previous
		} else {
			delete(cm.detached, userID)
		}
		cm.detachedMu.Unlock()
		return err
	}
	return nil
}

func loadSQLiteSeparateSessionEntries(path, userID string) ([]ConversationEntry, error) {
	dir := filepath.Dir(path)
	candidates := []string{
		filepath.Join(dir, "conversation.db"),
		filepath.Join(dir, "ai_assistant_conversation.db"),
		filepath.Join(filepath.Dir(dir), "conversation.db"),
		filepath.Join(filepath.Dir(dir), "ai_assistant_conversation.db"),
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*conversation*.db"))
	parentMatches, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*conversation*.db"))
	candidates = append(candidates, matches...)
	candidates = append(candidates, parentMatches...)
	seen := map[string]struct{}{}
	for _, dbPath := range candidates {
		if _, ok := seen[dbPath]; ok {
			continue
		}
		seen[dbPath] = struct{}{}
		if info, err := os.Stat(dbPath); err != nil || info.IsDir() {
			continue
		}
		db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)")
		if err != nil {
			continue
		}
		store := &conversationSQLiteStore{db: db, path: dbPath}
		var boundPath string
		err = db.QueryRow(`SELECT detached_path FROM sessions WHERE session_id=?`, userID).Scan(&boundPath)
		if err == nil && (boundPath == path || boundPath == "") {
			entries, _, loadErr := store.loadEntries(userID)
			_ = db.Close()
			return entries, loadErr
		}
		_ = db.Close()
	}
	return nil, nil
}

func ensureConversationSearchSchema(db *sql.DB) error {
	have := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(conversation_entries)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		have[name] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	alters := []struct{ name, stmt string }{
		{"role", `ALTER TABLE conversation_entries ADD COLUMN role TEXT NOT NULL DEFAULT ''`},
		{"tool_name", `ALTER TABLE conversation_entries ADD COLUMN tool_name TEXT NOT NULL DEFAULT ''`},
		{"tool_call_id", `ALTER TABLE conversation_entries ADD COLUMN tool_call_id TEXT NOT NULL DEFAULT ''`},
		{"content_text", `ALTER TABLE conversation_entries ADD COLUMN content_text TEXT NOT NULL DEFAULT ''`},
		{"ts_ns", `ALTER TABLE conversation_entries ADD COLUMN ts_ns INTEGER NOT NULL DEFAULT 0`},
		{"compaction_id", `ALTER TABLE conversation_entries ADD COLUMN compaction_id TEXT NOT NULL DEFAULT ''`},
	}
	compactionAdded := false
	for _, col := range alters {
		if have[col.name] {
			continue
		}
		if _, err := db.Exec(col.stmt); err != nil {
			return err
		}
		if col.name == "compaction_id" {
			compactionAdded = true
		}
	}
	if compactionAdded {
		if _, err := db.Exec(`UPDATE conversation_entries
			SET compaction_id = COALESCE(json_extract(entry_json, '$.compaction_id'), '')
			WHERE compaction_id = '' AND entry_json LIKE '%compaction_id%'`); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS conversation_entries_role`,
		`DROP INDEX IF EXISTS conversation_entries_tool`,
		`CREATE INDEX IF NOT EXISTS conversation_entries_ts ON conversation_entries(session_id, ts_ns)`,
		`CREATE INDEX IF NOT EXISTS conversation_entries_compaction_id ON conversation_entries(session_id, compaction_id) WHERE compaction_id != ''`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS conversation_entries_fts USING fts5(
			session_id UNINDEXED,
			node_id UNINDEXED,
			role,
			tool_name,
			content_text,
			tokenize='trigram'
		)`,
		`CREATE TABLE IF NOT EXISTS conversation_entries_fts_rowid (
			session_id TEXT NOT NULL,
			node_id    TEXT NOT NULL,
			fts_rowid  INTEGER NOT NULL,
			PRIMARY KEY (session_id, node_id)
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

type conversationFTSStmts struct {
	selectRowid *sql.Stmt
	deleteFTS   *sql.Stmt
	deleteMap   *sql.Stmt
	insertFTS   *sql.Stmt
	upsertMap   *sql.Stmt
}

func (s *conversationFTSStmts) Close() {
	if s == nil {
		return
	}
	if s.selectRowid != nil {
		_ = s.selectRowid.Close()
	}
	if s.deleteFTS != nil {
		_ = s.deleteFTS.Close()
	}
	if s.deleteMap != nil {
		_ = s.deleteMap.Close()
	}
	if s.insertFTS != nil {
		_ = s.insertFTS.Close()
	}
	if s.upsertMap != nil {
		_ = s.upsertMap.Close()
	}
}

func prepareConversationFTSStmts(tx *sql.Tx, forUpsert bool) (*conversationFTSStmts, error) {
	s := &conversationFTSStmts{}
	var err error
	if s.selectRowid, err = tx.Prepare(`SELECT fts_rowid FROM conversation_entries_fts_rowid WHERE session_id=? AND node_id=?`); err != nil {
		s.Close()
		return nil, err
	}
	if s.deleteFTS, err = tx.Prepare(`DELETE FROM conversation_entries_fts WHERE rowid=?`); err != nil {
		s.Close()
		return nil, err
	}
	if s.deleteMap, err = tx.Prepare(`DELETE FROM conversation_entries_fts_rowid WHERE session_id=? AND node_id=?`); err != nil {
		s.Close()
		return nil, err
	}
	if forUpsert {
		if s.insertFTS, err = tx.Prepare(`INSERT INTO conversation_entries_fts(session_id, node_id, role, tool_name, content_text) VALUES(?,?,?,?,?)`); err != nil {
			s.Close()
			return nil, err
		}
		if s.upsertMap, err = tx.Prepare(`INSERT OR REPLACE INTO conversation_entries_fts_rowid(session_id, node_id, fts_rowid) VALUES(?,?,?)`); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *conversationFTSStmts) delete(sessionID, nodeID string) error {
	var ftsRowid int64
	err := s.selectRowid.QueryRow(sessionID, nodeID).Scan(&ftsRowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.deleteFTS.Exec(ftsRowid); err != nil {
		return err
	}
	_, err = s.deleteMap.Exec(sessionID, nodeID)
	return err
}

func (s *conversationFTSStmts) upsert(sessionID, nodeID, role, toolName, contentText string) error {
	if err := s.delete(sessionID, nodeID); err != nil {
		return err
	}
	res, err := s.insertFTS.Exec(sessionID, nodeID, role, toolName, contentText)
	if err != nil {
		return err
	}
	ftsRowid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	_, err = s.upsertMap.Exec(sessionID, nodeID, ftsRowid)
	return err
}

func deleteConversationFTSEntryTx(tx *sql.Tx, sessionID, nodeID string) error {
	var ftsRowid int64
	err := tx.QueryRow(`SELECT fts_rowid FROM conversation_entries_fts_rowid WHERE session_id=? AND node_id=?`, sessionID, nodeID).Scan(&ftsRowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM conversation_entries_fts WHERE rowid=?`, ftsRowid); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM conversation_entries_fts_rowid WHERE session_id=? AND node_id=?`, sessionID, nodeID)
	return err
}

func upsertConversationFTSEntryTx(tx *sql.Tx, sessionID, nodeID, role, toolName, contentText string) error {
	if err := deleteConversationFTSEntryTx(tx, sessionID, nodeID); err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO conversation_entries_fts(session_id, node_id, role, tool_name, content_text) VALUES(?,?,?,?,?)`,
		sessionID, nodeID, role, toolName, contentText)
	if err != nil {
		return err
	}
	ftsRowid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO conversation_entries_fts_rowid(session_id, node_id, fts_rowid) VALUES(?,?,?)`,
		sessionID, nodeID, ftsRowid)
	return err
}

func deleteConversationFTSSessionTx(tx *sql.Tx, sessionID string) error {
	if _, err := tx.Exec(`DELETE FROM conversation_entries_fts WHERE rowid IN (SELECT fts_rowid FROM conversation_entries_fts_rowid WHERE session_id=?)`, sessionID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM conversation_entries_fts_rowid WHERE session_id=?`, sessionID)
	return err
}

func ensureConversationFTSRowidMap(db *sql.DB) error {
	var value string
	err := db.QueryRow(`SELECT value FROM conversation_meta WHERE key='fts_rowid_map_v1'`).Scan(&value)
	if err == nil && value == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM conversation_entries_fts_rowid`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO conversation_entries_fts_rowid(session_id, node_id, fts_rowid) SELECT session_id, node_id, rowid FROM conversation_entries_fts`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO conversation_meta(key, value) VALUES('fts_rowid_map_v1','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		return err
	}
	return tx.Commit()
}

func backfillConversationSearchFields(db *sql.DB) error {
	var value string
	err := db.QueryRow(`SELECT value FROM conversation_meta WHERE key='entry_fields_v1'`).Scan(&value)
	if err == nil && value == "1" {
		if err := lowerConversationFTS(db); err != nil {
			return err
		}
		return ensureConversationFTSRowidMap(db)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var lastRowid int64
	wipe := true
	for {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		done, err := backfillConversationChunk(tx, &lastRowid, wipe)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if done {
			if err := lowerConversationFTS(db); err != nil {
				return err
			}
			return ensureConversationFTSRowidMap(db)
		}
		wipe = false
	}
}

type conversationBackfillEntry struct {
	sessionID, nodeID, role, toolName, toolCallID, text string
	ts                                                  int64
}

// backfillConversationChunk fills one page of search columns. The first page
// clears the full-text index. The marker is written on the page that exhausts
// the table, so a crash before that marker redoes the fill on the next open.
// That same page marks fts_lower_v1 because the fill already stores lowercase text.
func backfillConversationChunk(tx *sql.Tx, lastRowid *int64, wipe bool) (bool, error) {
	if wipe {
		if _, err := tx.Exec(`DELETE FROM conversation_entries_fts`); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM conversation_entries_fts_rowid`); err != nil {
			return false, err
		}
	}
	rows, err := tx.Query(`SELECT rowid, session_id, node_id, entry_json FROM conversation_entries WHERE rowid > ? ORDER BY rowid LIMIT 400`, *lastRowid)
	if err != nil {
		return false, err
	}
	var pending []conversationBackfillEntry
	scanned := 0
	for rows.Next() {
		var rowid int64
		var sessionID, nodeID, payload string
		if err := rows.Scan(&rowid, &sessionID, &nodeID, &payload); err != nil {
			_ = rows.Close()
			return false, err
		}
		scanned++
		*lastRowid = rowid
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			continue
		}
		pending = append(pending, conversationBackfillEntry{
			sessionID: sessionID, nodeID: nodeID,
			role: entry.Role, toolName: entry.ToolName, toolCallID: entry.ToolCallID,
			text: conversationEntrySearchText(entry), ts: entry.Timestamp * int64(time.Millisecond),
		})
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return false, err
	}
	if len(pending) > 0 {
		updateStmt, err := tx.Prepare(`UPDATE conversation_entries SET role=?, tool_name=?, tool_call_id=?, content_text=?, ts_ns=? WHERE session_id=? AND node_id=?`)
		if err != nil {
			return false, err
		}
		defer updateStmt.Close()
		insertStmt, err := tx.Prepare(`INSERT INTO conversation_entries_fts(session_id, node_id, role, tool_name, content_text) VALUES(?,?,?,?,?)`)
		if err != nil {
			return false, err
		}
		defer insertStmt.Close()
		rowidStmt, err := tx.Prepare(`INSERT OR REPLACE INTO conversation_entries_fts_rowid(session_id, node_id, fts_rowid) VALUES(?,?,?)`)
		if err != nil {
			return false, err
		}
		defer rowidStmt.Close()
		for _, item := range pending {
			if _, err := updateStmt.Exec(item.role, item.toolName, item.toolCallID, item.text, item.ts, item.sessionID, item.nodeID); err != nil {
				return false, err
			}
			res, err := insertStmt.Exec(item.sessionID, item.nodeID, strings.ToLower(item.role), strings.ToLower(item.toolName), strings.ToLower(item.text))
			if err != nil {
				return false, err
			}
			if ftsRowid, err := res.LastInsertId(); err == nil {
				if _, err := rowidStmt.Exec(item.sessionID, item.nodeID, ftsRowid); err != nil {
					return false, err
				}
			}
		}
	}
	if scanned == 400 {
		return false, nil
	}
	if _, err := tx.Exec(`INSERT INTO conversation_meta(key, value) VALUES('entry_fields_v1','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO conversation_meta(key, value) VALUES('fts_lower_v1','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		return false, err
	}
	return true, nil
}

// lowerConversationFTS rebuilds the trigram index in lowercase once.
// The tokenizer keeps letter case, so a hit in one case used to hide the other.
// The fold is strings.ToLower, the same fold the query uses. SQLite lower() only
// folds ASCII, so a rebuilt row could miss the query.
func lowerConversationFTS(db *sql.DB) error {
	var value string
	err := db.QueryRow(`SELECT value FROM conversation_meta WHERE key='fts_lower_v1'`).Scan(&value)
	if err == nil && value == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var lastRowid int64
	wipe := true
	for {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		done, err := lowerConversationFTSChunk(tx, &lastRowid, wipe)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if done {
			return nil
		}
		wipe = false
	}
}

func lowerConversationFTSChunk(tx *sql.Tx, lastRowid *int64, wipe bool) (bool, error) {
	if wipe {
		if _, err := tx.Exec(`DELETE FROM conversation_entries_fts`); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM conversation_entries_fts_rowid`); err != nil {
			return false, err
		}
	}
	rows, err := tx.Query(`SELECT rowid, session_id, node_id, role, tool_name, content_text FROM conversation_entries WHERE rowid > ? ORDER BY rowid LIMIT 400`, *lastRowid)
	if err != nil {
		return false, err
	}
	type ftsRow struct {
		sessionID, nodeID, role, toolName, text string
	}
	var pending []ftsRow
	scanned := 0
	for rows.Next() {
		var rowid int64
		var item ftsRow
		if err := rows.Scan(&rowid, &item.sessionID, &item.nodeID, &item.role, &item.toolName, &item.text); err != nil {
			_ = rows.Close()
			return false, err
		}
		scanned++
		*lastRowid = rowid
		pending = append(pending, item)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return false, err
	}
	if len(pending) > 0 {
		insertStmt, err := tx.Prepare(`INSERT INTO conversation_entries_fts(session_id, node_id, role, tool_name, content_text) VALUES(?,?,?,?,?)`)
		if err != nil {
			return false, err
		}
		defer insertStmt.Close()
		rowidStmt, err := tx.Prepare(`INSERT OR REPLACE INTO conversation_entries_fts_rowid(session_id, node_id, fts_rowid) VALUES(?,?,?)`)
		if err != nil {
			return false, err
		}
		defer rowidStmt.Close()
		for _, item := range pending {
			res, err := insertStmt.Exec(item.sessionID, item.nodeID, strings.ToLower(item.role), strings.ToLower(item.toolName), strings.ToLower(item.text))
			if err != nil {
				return false, err
			}
			if ftsRowid, err := res.LastInsertId(); err == nil {
				if _, err := rowidStmt.Exec(item.sessionID, item.nodeID, ftsRowid); err != nil {
					return false, err
				}
			}
		}
	}
	if scanned == 400 {
		return false, nil
	}
	if _, err := tx.Exec(`INSERT INTO conversation_meta(key, value) VALUES('fts_lower_v1','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		return false, err
	}
	return true, nil
}

// SearchEntries finds messages in one session by role, tool name, or text.
func (cm *ConversationMemory) SearchEntries(userID, query string, limit int) ([]ConversationEntry, error) {
	if cm == nil {
		return nil, nil
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if cm.sqliteActive() {
		return cm.sqlite.searchEntries(userID, query, limit)
	}
	return cm.searchLoadedEntries(userID, query, limit), nil
}

func (s *conversationSQLiteStore) searchEntries(userID, query string, limit int) ([]ConversationEntry, error) {
	if utf8.RuneCountInString(query) < 3 {
		return s.searchEntriesLike(userID, query, limit)
	}
	rows, err := s.db.Query(`
		SELECT e.entry_json
		FROM conversation_entries_fts
		JOIN conversation_entries e
		  ON e.session_id = conversation_entries_fts.session_id
		 AND e.node_id = conversation_entries_fts.node_id
		WHERE conversation_entries_fts MATCH ?
		  AND e.session_id = ?
		ORDER BY e.ts_ns DESC, e.entry_order DESC
		LIMIT ?`, conversationFTSPhrase(strings.ToLower(query)), userID, limit)
	if err != nil {
		return s.searchEntriesLike(userID, query, limit)
	}
	defer rows.Close()
	var out []ConversationEntry
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			continue
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		_ = rows.Close()
		return s.searchEntriesLike(userID, query, limit)
	}
	return out, nil
}

func (s *conversationSQLiteStore) searchEntriesLike(userID, query string, limit int) ([]ConversationEntry, error) {
	like := conversationLikeContains(query)
	rows, err := s.db.Query(`
		SELECT entry_json FROM conversation_entries
		WHERE session_id = ?
		  AND (content_text LIKE ? ESCAPE '\' OR role LIKE ? ESCAPE '\'
		    OR tool_name LIKE ? ESCAPE '\' OR tool_call_id LIKE ? ESCAPE '\')
		ORDER BY ts_ns DESC, entry_order DESC
		LIMIT ?`, userID, like, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversationEntry
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (cm *ConversationMemory) searchLoadedEntries(userID, query string, limit int) []ConversationEntry {
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	session := sh.sessions[userID]
	var entries []ConversationEntry
	if session != nil {
		entries = append(entries, session.entries...)
	}
	sh.mu.RUnlock()
	needle := strings.ToLower(query)
	var out []ConversationEntry
	for i := len(entries) - 1; i >= 0 && len(out) < limit; i-- {
		if strings.Contains(strings.ToLower(conversationEntrySearchText(entries[i])), needle) {
			out = append(out, entries[i])
		}
	}
	return out
}

func conversationEntrySearchText(entry ConversationEntry) string {
	text := strings.Join([]string{
		entry.Role,
		entry.ToolName,
		entry.ToolCallID,
		entry.ReasoningContent,
		conversationContentText(entry.Content),
	}, "\n")
	return trimSearchText(text, 4000)
}

func trimSearchText(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func conversationLikeContains(text string) string {
	var b strings.Builder
	b.Grow(len(text) + 2)
	b.WriteByte('%')
	for _, r := range text {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('%')
	return b.String()
}

func conversationContentText(content interface{}) string {
	switch value := content.(type) {
	case string:
		return value
	case nil:
		return ""
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return string(raw)
	}
}

func conversationFTSPhrase(query string) string {
	return `"` + strings.ReplaceAll(strings.TrimSpace(query), `"`, "") + `"`
}
