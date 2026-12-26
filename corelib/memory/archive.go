package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type archiveTransitionEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	IDs       []string  `json:"ids"`
	Count     int       `json:"count"`
}

// ArchiveStore manages cold storage for evicted memory entries.
// Live reads use the in-memory slice. Durable rows live in SQLite. archive.json
// is only the pre-migration file: the first open copies it once and does not
// rewrite it. An empty database after that stays empty.
type ArchiveStore struct {
	mu          sync.RWMutex
	entries     []Entry
	path        string
	dbPath      string
	db          *sql.DB
	auditPath   string
	dirty       bool
	rewriteAll  bool
	dirtyUpsert map[string]struct{}
	dirtyDelete map[string]struct{}
	saveCh      chan struct{}
	stopCh      chan struct{}
	stopOnce    sync.Once
	maxItems    int
}

// NewArchiveStore creates an ArchiveStore that persists to the given path.
func NewArchiveStore(path string) (*ArchiveStore, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("archive_store: resolve path: %w", err)
	}

	a := &ArchiveStore{
		entries:     make([]Entry, 0),
		path:        absPath,
		dbPath:      archiveDBPath(absPath),
		auditPath:   absPath + ".transitions.jsonl",
		dirtyUpsert: make(map[string]struct{}),
		dirtyDelete: make(map[string]struct{}),
		saveCh:      make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
		maxItems:    1000,
	}

	if err := a.load(); err != nil {
		if a.db != nil {
			_ = a.db.Close()
			a.db = nil
		}
		return nil, err
	}

	go a.persistLoop()
	return a, nil
}

// Add appends entries to the archive. If the archive exceeds maxItems,
// the oldest entries (by UpdatedAt) are evicted first.
func (a *ArchiveStore) Add(entries ...Entry) error {
	if len(entries) == 0 {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.addLocked(entries)
	a.dirty = true
	a.signalSave()
	return nil
}

// AddDurable adds entries and flushes archive storage before returning. Cross
// store transitions use this so an active tombstone never precedes cold storage.
func (a *ArchiveStore) AddDurable(entries ...Entry) error {
	if len(entries) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.addLocked(entries)
	if err := a.flushLocked(); err != nil {
		return err
	}
	if err := a.appendTransition("archive_add_durable", entryIDs(entries)); err != nil {
		log.Printf("[archive_store] WARNING: transition audit add failed: %v", err)
	}
	return nil
}

func (a *ArchiveStore) addLocked(entries []Entry) {
	// Only an eviction can remove IDs; ordinary adds do not need a before-set
	// copy of every archived ID on each call.
	var before map[string]struct{}
	if len(a.entries)+len(entries) > a.maxItems {
		before = archiveIDSet(a.entries)
	}
	byID := make(map[string]int, len(a.entries)+len(entries))
	for i := range a.entries {
		if a.entries[i].ID != "" {
			byID[a.entries[i].ID] = i
		}
	}
	for _, entry := range entries {
		if entry.ID != "" {
			if idx, ok := byID[entry.ID]; ok {
				a.entries[idx] = entry
				continue
			}
			byID[entry.ID] = len(a.entries)
		}
		a.entries = append(a.entries, entry)
	}

	// Enforce capacity: evict oldest entries by UpdatedAt, keeping the
	// surviving entries in their existing relative order so incremental
	// persistence can delete the evicted rows without rewriting positions.
	evicted := false
	if len(a.entries) > a.maxItems {
		evicted = true
		drop := len(a.entries) - a.maxItems
		indices := make([]int, len(a.entries))
		for i := range indices {
			indices[i] = i
		}
		sort.SliceStable(indices, func(i, j int) bool {
			return a.entries[indices[i]].UpdatedAt.Before(a.entries[indices[j]].UpdatedAt)
		})
		removed := make([]bool, len(a.entries))
		for _, idx := range indices[:drop] {
			removed[idx] = true
		}
		kept := a.entries[:0]
		for i, entry := range a.entries {
			if !removed[i] {
				kept = append(kept, entry)
			}
		}
		a.entries = kept
	}
	a.noteArchiveWrite(before, entries, evicted)
}

// RemoveIDs removes and returns all archived entries whose IDs are present.
// The returned entries follow the requested ID order; missing IDs are skipped.
func (a *ArchiveStore) RemoveIDs(ids []string) ([]Entry, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	removed := a.removeIDsLocked(ids)
	if len(removed) == 0 {
		return nil, nil
	}
	a.dirty = true
	a.signalSave()
	return removed, nil
}

// RemoveIDsDurable removes archived entries and flushes archive storage before
// returning. It is used after active restore succeeds; failure leaves a harmless
// duplicate in cold storage instead of losing active memory.
func (a *ArchiveStore) RemoveIDsDurable(ids []string) ([]Entry, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	removed := a.removeIDsLocked(ids)
	if len(removed) == 0 {
		return nil, nil
	}
	if err := a.flushLocked(); err != nil {
		return nil, err
	}
	if err := a.appendTransition("archive_remove_durable", entryIDs(removed)); err != nil {
		log.Printf("[archive_store] WARNING: transition audit remove failed: %v", err)
	}
	return removed, nil
}

// ReplaceEntriesDurable replaces the complete archive and persists it in one transaction.
func (a *ArchiveStore) ReplaceEntriesDurable(entries []Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	previous := a.entries
	a.entries = append([]Entry(nil), entries...)
	a.rewriteAll = true
	a.dirty = true
	if err := a.flushLocked(); err != nil {
		a.entries = previous
		a.rewriteAll = true
		a.dirty = true
		_ = a.flushLocked()
		return err
	}
	return nil
}

func (a *ArchiveStore) removeIDsLocked(ids []string) []Entry {
	requested := make(map[string]int, len(ids))
	ordered := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := requested[id]; ok {
			continue
		}
		requested[id] = len(ordered)
		ordered = append(ordered, id)
	}
	if len(ordered) == 0 {
		return nil
	}

	removedByID := make(map[string]Entry, len(ordered))
	kept := a.entries[:0]
	for _, entry := range a.entries {
		if _, ok := requested[entry.ID]; ok {
			removedByID[entry.ID] = entry
			continue
		}
		kept = append(kept, entry)
	}
	if len(removedByID) == 0 {
		return nil
	}
	a.entries = kept
	removed := make([]Entry, 0, len(removedByID))
	for _, id := range ordered {
		if entry, ok := removedByID[id]; ok {
			removed = append(removed, entry)
			a.noteArchiveDelete(entry.ID)
		}
	}
	return removed
}

// EntriesByIDs returns archived entries in requested ID order without removing
// them. Missing IDs and duplicate requests are skipped.
func (a *ArchiveStore) EntriesByIDs(ids []string) []Entry {
	if len(ids) == 0 {
		return nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	byID := make(map[string]Entry, len(a.entries))
	for _, entry := range a.entries {
		if entry.ID != "" {
			byID[entry.ID] = entry
		}
	}
	seen := make(map[string]struct{}, len(ids))
	entries := make([]Entry, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if entry, ok := byID[id]; ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

// Remove removes and returns the entry with the given ID from the archive.
// Used for restoring entries back to active memory.
func (a *ArchiveStore) Remove(id string) (*Entry, error) {
	removed, err := a.RemoveIDs([]string{id})
	if err != nil {
		return nil, err
	}
	if len(removed) > 0 {
		return &removed[0], nil
	}
	return nil, fmt.Errorf("archive_store: entry %q not found", id)
}

// List returns archived entries filtered by category and keyword.
func (a *ArchiveStore) List(category Category, keyword string) []Entry {
	a.mu.RLock()
	defer a.mu.RUnlock()

	kw := strings.ToLower(keyword)
	var result []Entry
	for _, e := range a.entries {
		if category != "" && e.Category != category {
			continue
		}
		if kw != "" && !containsKeyword(e, kw) {
			continue
		}
		result = append(result, e)
	}
	return result
}

// FindRelevant returns archived entries that match any of the given tags or
// categories, limited to `limit` results. Used by GC to revive relevant
// archived entries.
// ownerID is used for multi-tenant isolation: only entries belonging to the
// specified owner (or shared entries with empty OwnerID) are returned.
func (a *ArchiveStore) FindRelevant(tags []string, categories []Category, limit int, ownerID string) []Entry {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if limit <= 0 {
		limit = 10
	}

	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[strings.ToLower(t)] = true
	}
	catSet := make(map[Category]bool, len(categories))
	for _, c := range categories {
		catSet[c] = true
	}

	var result []Entry
	for _, e := range a.entries {
		if len(result) >= limit {
			break
		}
		// 多租户隔离：跳过不属于该用户的记忆
		// 空 OwnerID 表示共享记忆，对所有用户可见
		if !namedOwnerVisible(e.OwnerID, ownerID) {
			continue
		}
		// Match by category.
		if catSet[e.Category] {
			result = append(result, e)
			continue
		}
		// Match by tag overlap.
		for _, et := range e.Tags {
			if tagSet[strings.ToLower(et)] {
				result = append(result, e)
				break
			}
		}
	}
	return result
}

// Count returns the number of archived entries.
func (a *ArchiveStore) Count() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.entries)
}

// Stop gracefully shuts down the persistence loop.
func (a *ArchiveStore) Stop() {
	a.stopOnce.Do(func() {
		a.mu.RLock()
		dirty := a.dirty
		a.mu.RUnlock()

		if dirty {
			_ = a.flush()
		}

		close(a.stopCh)
		a.mu.Lock()
		if a.db != nil {
			_ = a.db.Close()
			a.db = nil
		}
		a.mu.Unlock()
	})
}

// ---------------------------------------------------------------------------
// Persistence internals
// ---------------------------------------------------------------------------

func archiveDBPath(jsonPath string) string {
	ext := filepath.Ext(jsonPath)
	if strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(jsonPath, ext) + ".db"
	}
	return jsonPath + ".db"
}

func (a *ArchiveStore) load() error {
	if err := a.openDB(); err != nil {
		return err
	}
	done, err := a.legacyImportDone()
	if err != nil {
		return err
	}
	n, err := a.countDB()
	if err != nil {
		return err
	}
	if done || n > 0 {
		// Rows without a marker were imported by an older build. Mark them
		// and do not merge archive.json back in, or a deleted row returns.
		if !done {
			if err := a.markLegacyImportDone(); err != nil {
				return err
			}
		}
		if n == 0 {
			return nil
		}
		return a.loadDB()
	}
	if err := a.loadJSON(); err != nil {
		return err
	}
	if len(a.entries) > 0 {
		a.rewriteAll = true
		a.dirty = true
		if err := a.flushLocked(); err != nil {
			return err
		}
	}
	return a.markLegacyImportDone()
}

func (a *ArchiveStore) legacyImportDone() (bool, error) {
	var n int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM archive_meta WHERE key = 'legacy_json_imported'`).Scan(&n); err != nil {
		return false, fmt.Errorf("archive_store: import marker: %w", err)
	}
	return n > 0, nil
}

func (a *ArchiveStore) markLegacyImportDone() error {
	if _, err := a.db.Exec(`INSERT INTO archive_meta(key, value) VALUES('legacy_json_imported', '1') ON CONFLICT(key) DO NOTHING`); err != nil {
		return fmt.Errorf("archive_store: mark import: %w", err)
	}
	return nil
}

func (a *ArchiveStore) openDB() error {
	if err := os.MkdirAll(filepath.Dir(a.dbPath), 0o755); err != nil {
		return fmt.Errorf("archive_store: create dir: %w", err)
	}
	db, err := sql.Open("sqlite", a.dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return fmt.Errorf("archive_store: open db: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS archive_entries (
		id TEXT PRIMARY KEY,
		position INTEGER NOT NULL,
		updated_at TEXT NOT NULL DEFAULT '',
		entry_json TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		compact_form TEXT NOT NULL DEFAULT '',
		content_hash TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT '',
		owner_id TEXT NOT NULL DEFAULT '',
		tags TEXT NOT NULL DEFAULT '[]',
		entities TEXT NOT NULL DEFAULT '[]',
		embedding BLOB DEFAULT NULL,
		strength REAL NOT NULL DEFAULT 1.0,
		access_count INTEGER NOT NULL DEFAULT 1,
		scope TEXT NOT NULL DEFAULT '',
		source_type TEXT NOT NULL DEFAULT '',
		source_url TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		stale INTEGER NOT NULL DEFAULT 0,
		dormant INTEGER NOT NULL DEFAULT 0,
		superseded INTEGER NOT NULL DEFAULT 0,
		pinned INTEGER NOT NULL DEFAULT 0,
		level INTEGER NOT NULL DEFAULT 0,
		version INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT '',
		extra TEXT NOT NULL DEFAULT '{}'
	)`); err != nil {
		_ = db.Close()
		return fmt.Errorf("archive_store: schema: %w", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS archive_meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`); err != nil {
		_ = db.Close()
		return fmt.Errorf("archive_store: schema: %w", err)
	}
	if err := ensureArchiveRelationalSchema(db); err != nil {
		_ = db.Close()
		return err
	}
	a.db = db
	return nil
}

var archiveRelationalAlters = []string{
	`ALTER TABLE archive_entries ADD COLUMN content TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN compact_form TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN content_hash TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN category TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN owner_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN tags TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE archive_entries ADD COLUMN entities TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE archive_entries ADD COLUMN embedding BLOB DEFAULT NULL`,
	`ALTER TABLE archive_entries ADD COLUMN strength REAL NOT NULL DEFAULT 1.0`,
	`ALTER TABLE archive_entries ADD COLUMN access_count INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE archive_entries ADD COLUMN scope TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN source_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN source_url TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN stale INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN dormant INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN superseded INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN level INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN version INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_entries ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE archive_entries ADD COLUMN extra TEXT NOT NULL DEFAULT '{}'`,
	`CREATE INDEX IF NOT EXISTS idx_archive_entries_position ON archive_entries(position, id)`,
	`CREATE INDEX IF NOT EXISTS idx_archive_entries_owner_category ON archive_entries(owner_id, category)`,
}

func ensureArchiveRelationalSchema(db *sql.DB) error {
	var done string
	if err := db.QueryRow(`SELECT value FROM archive_meta WHERE key='relational_v1'`).Scan(&done); err == nil && done == "1" {
		return nil
	}
	// Check whether archive_entries already has all relational columns (e.g.
	// freshly created table) before issuing 22 ALTER TABLE statements. Checking
	// both the first and last columns prevents a partial crash from stranding
	// missing columns behind relational_v1 = '1'.
	existingCols := map[string]bool{}
	if cols, err := db.Query(`PRAGMA table_info(archive_entries)`); err == nil {
		for cols.Next() {
			var cid, notNull, pk int
			var name, ctype string
			var dflt sql.NullString
			if cols.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk) == nil {
				existingCols[name] = true
			}
		}
		_ = cols.Close()
	}
	requiredCols := []string{
		"content", "compact_form", "content_hash", "category", "owner_id",
		"tags", "entities", "embedding", "strength", "access_count",
		"scope", "source_type", "source_url", "title", "stale",
		"dormant", "superseded", "pinned", "level", "version",
		"created_at", "extra",
	}
	allRelationalColsPresent := true
	for _, col := range requiredCols {
		if !existingCols[col] {
			allRelationalColsPresent = false
			break
		}
	}
	if !allRelationalColsPresent {
		for _, stmt := range archiveRelationalAlters {
			if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
				return fmt.Errorf("archive_store: alter: %w", err)
			}
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_archive_entries_position ON archive_entries(position, id);
		CREATE INDEX IF NOT EXISTS idx_archive_entries_owner_category ON archive_entries(owner_id, category);`); err != nil {
		return fmt.Errorf("archive_store: index: %w", err)
	}
	var legacyCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM archive_entries WHERE length(entry_json) > 0`).Scan(&legacyCount); err != nil {
		return err
	}
	if legacyCount == 0 {
		_, err := db.Exec(`INSERT OR REPLACE INTO archive_meta(key, value) VALUES('relational_v1', '1')`)
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, position, entry_json FROM archive_entries WHERE length(entry_json) > 0`)
	if err != nil {
		return err
	}
	type legacyRow struct {
		id  string
		pos int
		e   Entry
	}
	var legacy []legacyRow
	for rows.Next() {
		var r legacyRow
		var raw string
		if err := rows.Scan(&r.id, &r.pos, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(raw), &r.e); err != nil {
			continue
		}
		legacy = append(legacy, r)
	}
	rows.Close()
	if len(legacy) > 0 {
		stmt, err := tx.Prepare(archiveUpsertSQL(true))
		if err != nil {
			return err
		}
		for _, r := range legacy {
			if err := execArchiveEntryStmt(stmt, r.pos, r.e, true); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO archive_meta(key, value) VALUES('relational_v1', '1')`); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *ArchiveStore) countDB() (int, error) {
	if a.db == nil {
		return 0, fmt.Errorf("archive_store: database is closed")
	}
	var n int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM archive_entries`).Scan(&n); err != nil {
		return 0, fmt.Errorf("archive_store: count: %w", err)
	}
	return n, nil
}

func (a *ArchiveStore) loadDB() error {
	rows, err := a.db.Query(`SELECT id, content, compact_form, content_hash, category, owner_id,
		tags, entities, embedding, strength, access_count, scope, source_type, source_url,
		title, stale, dormant, superseded, pinned, level, version, created_at, updated_at, extra
		FROM archive_entries ORDER BY position ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("archive_store: read db: %w", err)
	}
	defer rows.Close()
	entries := make([]Entry, 0)
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			log.Printf("[archive_store] WARNING: skipped unreadable archived row: %v", err)
			continue
		}
		if strings.HasPrefix(entry.ID, "~anon~") {
			entry.ID = ""
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a.entries = entries
	return nil
}

func (a *ArchiveStore) loadJSON() error {
	data, err := os.ReadFile(a.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("archive_store: read file: %w", err)
	}
	if len(data) == 0 {
		return nil
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		backupPath := a.path + ".corrupt." + time.Now().Format("20060102_150405")
		_ = os.WriteFile(backupPath, data, 0o644)
		log.Printf("[archive_store] WARNING: corrupted archive file backed up to %s, starting with empty archive", backupPath)
		a.entries = make([]Entry, 0)
		return nil
	}
	a.entries = entries
	return nil
}

func (a *ArchiveStore) flush() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.flushLocked()
}

func (a *ArchiveStore) flushLocked() error {
	if a.db == nil {
		return fmt.Errorf("archive_store: database is closed")
	}
	full := a.rewriteAll || archiveSliceNeedsFullRewrite(a.entries)
	if !full && len(a.dirtyDelete) == 0 && len(a.dirtyUpsert) == 0 {
		a.dirty = false
		return nil
	}
	tx, err := a.db.Begin()
	if err != nil {
		return fmt.Errorf("archive_store: begin: %w", err)
	}
	if full {
		if _, err := tx.Exec(`DELETE FROM archive_entries`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("archive_store: clear: %w", err)
		}
		if len(a.entries) > 0 {
			stmt, err := tx.Prepare(archiveUpsertSQL(true))
			if err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("archive_store: prepare insert: %w", err)
			}
			defer stmt.Close()
			for i := range a.entries {
				if err := execArchiveEntryStmt(stmt, i, a.entries[i], true); err != nil {
					_ = tx.Rollback()
					return err
				}
			}
		}
	} else {
		if err := deleteArchiveIDs(tx, a.dirtyDelete); err != nil {
			_ = tx.Rollback()
			return err
		}
		if len(a.dirtyUpsert) > 0 {
			var nextPos int
			if err := tx.QueryRow(`SELECT COALESCE(MAX(position), -1) FROM archive_entries`).Scan(&nextPos); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("archive_store: next position: %w", err)
			}
			nextPos++
			var stmt *sql.Stmt
			defer func() {
				if stmt != nil {
					_ = stmt.Close()
				}
			}()
			for i := range a.entries {
				id := strings.TrimSpace(a.entries[i].ID)
				if _, ok := a.dirtyUpsert[id]; !ok {
					continue
				}
				if stmt == nil {
					stmt, err = tx.Prepare(archiveUpsertSQL(false))
					if err != nil {
						_ = tx.Rollback()
						return fmt.Errorf("archive_store: prepare upsert: %w", err)
					}
				}
				// A conflict keeps the row's position. New rows append. Unused
				// position numbers from an update are only gaps.
				if err := execArchiveEntryStmt(stmt, nextPos, a.entries[i], false); err != nil {
					_ = tx.Rollback()
					return err
				}
				nextPos++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("archive_store: commit: %w", err)
	}
	a.dirty = false
	a.rewriteAll = false
	a.dirtyUpsert = make(map[string]struct{})
	a.dirtyDelete = make(map[string]struct{})
	return nil
}

func deleteArchiveIDs(tx *sql.Tx, ids map[string]struct{}) error {
	if len(ids) == 0 {
		return nil
	}
	list := make([]any, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	const chunk = 200
	for start := 0; start < len(list); start += chunk {
		end := start + chunk
		if end > len(list) {
			end = len(list)
		}
		part := list[start:end]
		query := `DELETE FROM archive_entries WHERE id IN (?` + strings.Repeat(",?", len(part)-1) + `)`
		if _, err := tx.Exec(query, part...); err != nil {
			return fmt.Errorf("archive_store: delete: %w", err)
		}
	}
	return nil
}

func archiveUpsertSQL(updatePos bool) string {
	posClause := ""
	if updatePos {
		posClause = "position = excluded.position,"
	}
	return `INSERT INTO archive_entries(
		id, position, updated_at, entry_json,
		content, compact_form, content_hash, category, owner_id,
		tags, entities, embedding, strength, access_count, scope,
		source_type, source_url, title, stale, dormant, superseded,
		pinned, level, version, created_at, extra
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET ` + posClause + `
		updated_at = excluded.updated_at,
		entry_json = '',
		content = excluded.content,
		compact_form = excluded.compact_form,
		content_hash = excluded.content_hash,
		category = excluded.category,
		owner_id = excluded.owner_id,
		tags = excluded.tags,
		entities = excluded.entities,
		embedding = excluded.embedding,
		strength = excluded.strength,
		access_count = excluded.access_count,
		scope = excluded.scope,
		source_type = excluded.source_type,
		source_url = excluded.source_url,
		title = excluded.title,
		stale = excluded.stale,
		dormant = excluded.dormant,
		superseded = excluded.superseded,
		pinned = excluded.pinned,
		level = excluded.level,
		version = excluded.version,
		created_at = excluded.created_at,
		extra = excluded.extra`
}

func execArchiveEntryStmt(stmt *sql.Stmt, position int, entry Entry, allowAnon bool) error {
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		if !allowAnon {
			return fmt.Errorf("archive_store: entry id is required")
		}
		id = fmt.Sprintf("~anon~%d", position)
	}
	created := ""
	if !entry.CreatedAt.IsZero() {
		created = entry.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	updated := ""
	if !entry.UpdatedAt.IsZero() {
		updated = entry.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	tagsJSON, _ := json.Marshal(entry.Tags)
	entitiesJSON, _ := json.Marshal(entry.Entities)
	extraJSON := marshalExtra(&entry)
	embBlob := encodeEmbedding(entry.Embedding)
	if _, err := stmt.Exec(
		id, position, updated, "",
		entry.Content, entry.CompactForm, entry.ContentHash, string(entry.Category), entry.OwnerID,
		string(tagsJSON), string(entitiesJSON), embBlob, entry.Strength, entry.AccessCount, string(entry.Scope),
		entry.SourceType, entry.SourceURL, entry.Title,
		boolToInt(entry.Stale), boolToInt(entry.Status == StatusDormant), boolToInt(entry.Status == StatusSuperseded),
		boolToInt(entry.Pinned), entry.Level, entry.Version, created, string(extraJSON),
	); err != nil {
		return fmt.Errorf("archive_store: write %s: %w", id, err)
	}
	return nil
}

func archiveIDSet(entries []Entry) map[string]struct{} {
	ids := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if id := strings.TrimSpace(entry.ID); id != "" {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func archiveSliceNeedsFullRewrite(entries []Entry) bool {
	for _, entry := range entries {
		if strings.TrimSpace(entry.ID) == "" {
			return true
		}
	}
	return false
}

func (a *ArchiveStore) noteArchiveWrite(before map[string]struct{}, added []Entry, evicted bool) {
	if a.dirtyUpsert == nil {
		a.dirtyUpsert = make(map[string]struct{})
	}
	if a.dirtyDelete == nil {
		a.dirtyDelete = make(map[string]struct{})
	}
	if archiveSliceNeedsFullRewrite(a.entries) || archiveSliceNeedsFullRewrite(added) {
		a.rewriteAll = true
		a.dirty = true
		return
	}
	if !evicted {
		for _, entry := range added {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				a.rewriteAll = true
				a.dirty = true
				return
			}
			a.dirtyUpsert[id] = struct{}{}
			delete(a.dirtyDelete, id)
		}
		a.dirty = true
		return
	}
	after := archiveIDSet(a.entries)
	for id := range before {
		if _, ok := after[id]; !ok {
			a.dirtyDelete[id] = struct{}{}
			delete(a.dirtyUpsert, id)
		}
	}
	for _, entry := range added {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			a.rewriteAll = true
			a.dirty = true
			return
		}
		if _, alive := after[id]; !alive {
			// This added row was itself evicted in the same batch. If an older
			// row with the same ID existed, the delete pass above covered it;
			// never upsert a row that is absent from memory.
			delete(a.dirtyUpsert, id)
			continue
		}
		a.dirtyUpsert[id] = struct{}{}
		delete(a.dirtyDelete, id)
	}
	a.dirty = true
}

func (a *ArchiveStore) noteArchiveDelete(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		a.rewriteAll = true
		a.dirty = true
		return
	}
	if a.dirtyDelete == nil {
		a.dirtyDelete = make(map[string]struct{})
	}
	a.dirtyDelete[id] = struct{}{}
	if a.dirtyUpsert != nil {
		delete(a.dirtyUpsert, id)
	}
	a.dirty = true
}

func (a *ArchiveStore) persistLoop() {
	for {
		select {
		case <-a.stopCh:
			return
		case <-a.saveCh:
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-a.stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			select {
			case <-a.saveCh:
			default:
			}
			_ = a.flush()
		}
	}
}

func (a *ArchiveStore) signalSave() {
	select {
	case a.saveCh <- struct{}{}:
	default:
	}
}

func (a *ArchiveStore) appendTransition(action string, ids []string) error {
	if a == nil || a.auditPath == "" || action == "" || len(ids) == 0 {
		return nil
	}
	event := archiveTransitionEvent{
		Timestamp: time.Now().UTC(),
		Action:    action,
		IDs:       ids,
		Count:     len(ids),
	}
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("archive_store: marshal transition: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(a.auditPath), 0o755); err != nil {
		return fmt.Errorf("archive_store: transition dir: %w", err)
	}
	f, err := os.OpenFile(a.auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("archive_store: transition open: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("archive_store: transition write: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("archive_store: transition sync: %w", err)
	}
	return nil
}

func entryIDs(entries []Entry) []string {
	ids := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// Flush writes current entries to disk immediately.
func (a *ArchiveStore) Flush() error { return a.flush() }
