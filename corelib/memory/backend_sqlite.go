package memory

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	corebm25 "github.com/RapidAI/CodeClaw/corelib/bm25"
	_ "modernc.org/sqlite"
)

// sqliteBackend implements StorageBackend using a local SQLite database
// in WAL mode. Designed for maclawsrv multi-instance deployments where
// multiple processes share the same database file on a local filesystem.
//
// Key properties:
//   - WAL mode: concurrent readers + serialized writers (no reader blocking)
//   - busy_timeout=5000: writers wait up to 5s instead of immediate SQLITE_BUSY
//   - version column: monotonically increasing, enables incremental sync via Since()
//   - soft delete: deleted_at column for sync propagation (other instances need to know)
type sqliteBackend struct {
	db            *sql.DB
	path          string
	maintMu       sync.Mutex
	lastVacuumAt  time.Time
}

// NewSQLiteBackend creates a SQLite backend at the given database path.
// Creates the file and tables if they don't exist.
func NewSQLiteBackend(dbPath string) (*sqliteBackend, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("sqlite_backend: mkdir: %w", err)
	}

	// Pass connection-local PRAGMAs in the DSN so they persist if the driver
	// ever opens a fresh connection.
	// - WAL + busy_timeout=5000 + synchronous=NORMAL: safe cross-process concurrency
	// - cache_size=-8000 (8MB) + mmap_size=67108864 (64MB): fast startup reads
	// - wal_autocheckpoint(1000): cap WAL growth between maintenance passes
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)&_pragma=foreign_keys(0)&_pragma=mmap_size(67108864)&_pragma=wal_autocheckpoint(1000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: open: %w", err)
	}

	// SQLite is file-level locking. Limit to 1 open connection to serialize
	// all access and avoid SQLITE_BUSY errors within the same process.
	// Cross-process concurrency is handled by SQLite's WAL + busy_timeout.
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}

	if err := createMemoryTables(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &sqliteBackend{db: db, path: dbPath}, nil
}

func createMemoryTables(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS memories (
    id                         TEXT PRIMARY KEY,
    content                    TEXT NOT NULL DEFAULT '',
    compact_form               TEXT NOT NULL DEFAULT '',
    content_hash               TEXT NOT NULL DEFAULT '',
    category                   TEXT NOT NULL DEFAULT '',
    owner_id                   TEXT NOT NULL DEFAULT '',
    embedding                  BLOB DEFAULT NULL,
    strength                   REAL NOT NULL DEFAULT 1.0,
    access_count               INTEGER NOT NULL DEFAULT 1,
    scope                      TEXT NOT NULL DEFAULT '',
    source_type                TEXT NOT NULL DEFAULT '',
    source_url                 TEXT NOT NULL DEFAULT '',
    title                      TEXT NOT NULL DEFAULT '',
    stale                      INTEGER NOT NULL DEFAULT 0,
    dormant                    INTEGER NOT NULL DEFAULT 0,
    superseded                 INTEGER NOT NULL DEFAULT 0,
    pinned                     INTEGER NOT NULL DEFAULT 0,
    level                      INTEGER NOT NULL DEFAULT 0,
    version                    INTEGER NOT NULL DEFAULT 0,
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL,
    deleted_at                 TEXT DEFAULT NULL,
    parent_id                  TEXT NOT NULL DEFAULT '',
    valid_at                   TEXT DEFAULT NULL,
    invalid_at                 TEXT DEFAULT NULL,
    derived_kind               TEXT NOT NULL DEFAULT '',
    interval_start             TEXT DEFAULT NULL,
    interval_end               TEXT DEFAULT NULL,
    stability_present          INTEGER NOT NULL DEFAULT 0,
    stability_level            TEXT NOT NULL DEFAULT '',
    stability_confirm_count    INTEGER NOT NULL DEFAULT 0,
    stability_contradict_count INTEGER NOT NULL DEFAULT 0,
    stability_last_verified_at TEXT DEFAULT NULL,
    boundary_present           INTEGER NOT NULL DEFAULT 0,
    boundary_project_path      TEXT NOT NULL DEFAULT '',
    boundary_owner_id          TEXT NOT NULL DEFAULT '',
    boundary_task_type         TEXT NOT NULL DEFAULT '',
    boundary_workflow          TEXT NOT NULL DEFAULT '',
    boundary_toolchain         TEXT NOT NULL DEFAULT '',
    boundary_source_scope      TEXT NOT NULL DEFAULT '',
    boundary_since             TEXT DEFAULT NULL,
    boundary_until             TEXT DEFAULT NULL
);

CREATE INDEX IF NOT EXISTS idx_memories_version ON memories(version);
CREATE INDEX IF NOT EXISTS idx_memories_active_version ON memories(version) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_memories_deleted_version ON memories(version) WHERE deleted_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_memories_owner ON memories(owner_id) WHERE owner_id != '';
CREATE INDEX IF NOT EXISTS idx_memories_category ON memories(category);
CREATE INDEX IF NOT EXISTS idx_memories_hash ON memories(content_hash) WHERE content_hash != '';
CREATE INDEX IF NOT EXISTS idx_memories_created_at ON memories(created_at);
CREATE INDEX IF NOT EXISTS idx_memories_source_url ON memories(source_url) WHERE source_url != '';

CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
    id UNINDEXED,
    text,
    tokenize='trigram'
);

CREATE TABLE IF NOT EXISTS memories_fts_rowid (
    id        TEXT PRIMARY KEY,
    fts_rowid INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS memory_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

INSERT OR IGNORE INTO memory_meta(key, value) VALUES ('max_version', '0');
`
	_, err := db.Exec(schema)
	if err != nil {
		return fmt.Errorf("sqlite_backend: create tables: %w", err)
	}
	if err := ensureRelationalV2Schema(db, memoryRelV2); err != nil {
		return fmt.Errorf("sqlite_backend: relational_v2: %w", err)
	}
	if err := ensureMemoriesFTSRowidMap(db); err != nil {
		return fmt.Errorf("sqlite_backend: init fts rowid map: %w", err)
	}
	if err := ensureMemoriesFTSIntegrity(db); err != nil {
		return fmt.Errorf("sqlite_backend: ensure fts integrity: %w", err)
	}
	return nil
}

func ensureMemoriesFTSRowidMap(db *sql.DB) error {
	var done string
	err := db.QueryRow(`SELECT value FROM memory_meta WHERE key = 'fts_rowid_map_v1'`).Scan(&done)
	if err == nil && done == "1" {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM memories_fts_rowid`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO memories_fts_rowid(id, fts_rowid) SELECT id, rowid FROM memories_fts`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO memory_meta(key, value) VALUES ('fts_rowid_map_v1', '1')`); err != nil {
		return err
	}
	return tx.Commit()
}

func ensureMemoriesFTSIntegrity(db *sql.DB) error {
	var ftsCount, mapCount, activeCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM memories_fts`).Scan(&ftsCount); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM memories_fts_rowid`).Scan(&mapCount); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM memories WHERE deleted_at IS NULL AND dormant = 0 AND superseded = 0 AND TRIM(id) != ''`).Scan(&activeCount); err != nil {
		return err
	}
	var v2Done string
	_ = db.QueryRow(`SELECT value FROM memory_meta WHERE key = 'fts_integrity_v2'`).Scan(&v2Done)

	if ftsCount == mapCount && mapCount == activeCount && v2Done == "1" {
		return nil
	}

	var distinctCount int
	if err := db.QueryRow(`SELECT COUNT(DISTINCT id) FROM memories_fts`).Scan(&distinctCount); err != nil {
		return err
	}
	if ftsCount == distinctCount && distinctCount == mapCount && mapCount == activeCount {
		_, err := db.Exec(`INSERT OR REPLACE INTO memory_meta(key, value) VALUES ('fts_integrity_v2', '1')`)
		return err
	}

	rows, err := db.Query(`SELECT ` + relationalV2SelectCols + ` FROM memories WHERE deleted_at IS NULL AND dormant = 0 AND superseded = 0 AND TRIM(id) != ''`)
	if err != nil {
		return err
	}
	activeEntries := make([]Entry, 0, activeCount)
	for rows.Next() {
		e, scanErr := scanEntry(rows)
		if scanErr != nil {
			continue
		}
		if strings.TrimSpace(e.ID) == "" || !e.IsActive() {
			continue
		}
		activeEntries = append(activeEntries, e)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return rowsErr
	}
	if err := hydrateAllEntriesRelations(db, memoryRelV2, activeEntries); err != nil {
		return err
	}
	type ftsDoc struct {
		id   string
		text string
	}
	docs := make([]ftsDoc, 0, len(activeEntries))
	for _, e := range activeEntries {
		docs = append(docs, ftsDoc{id: e.ID, text: sqliteFTSText(e)})
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM memories_fts`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM memories_fts_rowid`); err != nil {
		return err
	}
	insertFTS, err := tx.Prepare(`INSERT INTO memories_fts(id, text) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer insertFTS.Close()
	upsertMap, err := tx.Prepare(`INSERT OR REPLACE INTO memories_fts_rowid(id, fts_rowid) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer upsertMap.Close()
	for _, d := range docs {
		res, err := insertFTS.Exec(d.id, d.text)
		if err != nil {
			return err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := upsertMap.Exec(d.id, rowid); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO memory_meta(key, value) VALUES ('fts_rowid_map_v1', '1')`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO memory_meta(key, value) VALUES ('fts_integrity_v2', '1')`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("[sqlite_backend] rebuilt memories_fts integrity (before: fts=%d distinct=%d map=%d active=%d; rebuilt=%d)",
		ftsCount, distinctCount, mapCount, activeCount, len(docs))
	return nil
}

// --- StorageBackend interface implementation ---

func (b *sqliteBackend) LoadAll() ([]Entry, error) {
	rows, err := b.db.Query(`SELECT ` + relationalV2SelectCols + ` FROM memories WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: load all: %w", err)
	}
	var entries []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			log.Printf("[sqlite_backend] WARNING: skip corrupt row: %v", err)
			continue
		}
		entries = append(entries, e)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil, rowsErr
	}
	if err := hydrateAllEntriesRelations(b.db, memoryRelV2, entries); err != nil {
		return nil, fmt.Errorf("sqlite_backend: hydrate relations: %w", err)
	}
	return entries, nil
}

func (b *sqliteBackend) SaveEntry(entry *Entry) error {
	// Tokenize FTS text before opening the SQLite write transaction so we do
	// not hold the single write connection while contending on global segMu.
	ftsText := ""
	if entry != nil && strings.TrimSpace(entry.ID) != "" && entry.IsActive() {
		ftsText = sqliteFTSText(*entry)
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, err := sqliteNextVersionTx(tx)
	if err != nil {
		return err
	}
	entry.Version = version
	if err := sqliteSaveEntryTx(tx, entry); err != nil {
		return err
	}
	if err := sqliteUpsertFTSWithTextTx(tx, entry, ftsText); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *sqliteBackend) UpdateEntry(entry *Entry) error {
	// UpdateEntry is the same as SaveEntry (INSERT OR REPLACE) with a new version.
	return b.SaveEntry(entry)
}

// UpdateEntryEmbedding updates only the embedding BLOB and version columns
// without rewriting all 24 columns, secondary indexes, or memories_fts.
// Returns updated=false (with rolled-back tx) if the row was deleted or its
// content changed concurrently.
func (b *sqliteBackend) UpdateEntryEmbedding(entry *Entry) (bool, error) {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return false, nil
	}
	tx, err := b.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	version, err := sqliteNextVersionTx(tx)
	if err != nil {
		return false, err
	}
	embBlob := encodeEmbedding(entry.Embedding)
	var (
		res sql.Result
	)
	if entry.ContentHash != "" {
		res, err = tx.Exec(
			`UPDATE memories SET embedding = ?, version = ? WHERE id = ? AND deleted_at IS NULL AND (content_hash = ? OR content_hash = '')`,
			embBlob, version, entry.ID, entry.ContentHash,
		)
	} else {
		res, err = tx.Exec(
			`UPDATE memories SET embedding = ?, version = ? WHERE id = ? AND deleted_at IS NULL`,
			embBlob, version, entry.ID,
		)
	}
	if err != nil {
		return false, fmt.Errorf("sqlite_backend: update embedding: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("sqlite_backend: update embedding rows affected: %w", err)
	}
	if affected == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	entry.Version = version
	return true, nil
}

func (b *sqliteBackend) UpdateEntries(entries []*Entry) error {
	return b.UpdateEntriesAndDeleteIDs(entries, nil)
}

func (b *sqliteBackend) UpdateEntriesAndDeleteIDs(entries []*Entry, deleteIDs []string) error {
	var trimmedDeleteIDs []string
	if len(deleteIDs) > 0 {
		trimmedDeleteIDs = make([]string, 0, len(deleteIDs))
		for _, id := range deleteIDs {
			if id = strings.TrimSpace(id); id != "" {
				trimmedDeleteIDs = append(trimmedDeleteIDs, id)
			}
		}
	}
	totalOps := len(entries) + len(trimmedDeleteIDs)
	if totalOps == 0 {
		return nil
	}
	ftsTexts := make([]string, len(entries))
	needsFTSInsert := false
	for i, entry := range entries {
		if entry != nil && strings.TrimSpace(entry.ID) != "" && entry.IsActive() {
			ftsTexts[i] = sqliteFTSText(*entry)
			needsFTSInsert = true
		}
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nextVersion, err := sqliteReserveVersionsTx(tx, totalOps)
	if err != nil {
		return err
	}
	ftsStmts, err := prepareSQLiteMemoryFTSStmts(tx, needsFTSInsert)
	if err != nil {
		return err
	}
	defer ftsStmts.Close()

	if len(entries) > 0 {
		saveStmt, err := tx.Prepare(sqliteSaveEntrySQL)
		if err != nil {
			return err
		}
		defer saveStmt.Close()
		for i, entry := range entries {
			entry.Version = nextVersion
			nextVersion++
			if err := sqliteExecSaveEntryStmt(saveStmt, entry); err != nil {
				return err
			}
			if err := saveEntryRelationsTx(tx, memoryRelV2, entry.ID, entry); err != nil {
				return err
			}
			if err := ftsStmts.upsert(entry, ftsTexts[i]); err != nil {
				return err
			}
		}
	}
	if len(trimmedDeleteIDs) > 0 {
		delStmt, err := tx.Prepare(`UPDATE memories SET deleted_at = ?, version = ? WHERE id = ?`)
		if err != nil {
			return err
		}
		defer delStmt.Close()
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, id := range trimmedDeleteIDs {
			version := nextVersion
			nextVersion++
			if _, err := delStmt.Exec(now, version, id); err != nil {
				return err
			}
			if err := deleteSingleEntryRelationsTx(tx, memoryRelV2, id); err != nil {
				return err
			}
			if err := ftsStmts.delete(id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (b *sqliteBackend) DeleteEntry(id string) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, err := sqliteNextVersionTx(tx)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(`UPDATE memories SET deleted_at = ?, version = ? WHERE id = ?`, now, version, id); err != nil {
		return err
	}
	if err := deleteSingleEntryRelationsTx(tx, memoryRelV2, id); err != nil {
		return err
	}
	if err := sqliteDeleteFTSTx(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *sqliteBackend) Since(version int64) ([]Entry, []string, error) {
	// Modified entries (created or updated after version, not deleted).
	rows, err := b.db.Query(`SELECT ` + relationalV2SelectCols + ` FROM memories WHERE version > ? AND deleted_at IS NULL ORDER BY version ASC`, version)
	if err != nil {
		return nil, nil, fmt.Errorf("sqlite_backend: since modified: %w", err)
	}
	var modified []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			continue
		}
		modified = append(modified, e)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil, nil, rowsErr
	}
	if err := hydrateEntriesRelationsByIDs(b.db, memoryRelV2, modified); err != nil {
		return nil, nil, fmt.Errorf("sqlite_backend: since hydrate: %w", err)
	}

	// Deleted entries after version.
	delRows, err := b.db.Query(`SELECT id FROM memories WHERE version > ? AND deleted_at IS NOT NULL ORDER BY version ASC`, version)
	if err != nil {
		return modified, nil, fmt.Errorf("sqlite_backend: since deleted: %w", err)
	}
	defer delRows.Close()

	var deletedIDs []string
	for delRows.Next() {
		var id string
		if err := delRows.Scan(&id); err == nil {
			deletedIDs = append(deletedIDs, id)
		}
	}

	return modified, deletedIDs, delRows.Err()
}

// SearchTextIDs returns IDs matching the SQLite FTS index. It is intentionally
// a prefilter helper; the Store still owns final ranking and prompt selection.
type sqliteTextFilter struct {
	OwnerID     string
	Category    Category
	ProjectPath string
	Since       time.Time
	Until       time.Time
}

func (b *sqliteBackend) SearchTextIDs(query string, limit int) ([]string, error) {
	ftsQuery := sqliteFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := b.db.Query(`SELECT id FROM memories_fts WHERE memories_fts MATCH ? LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: fts search: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil || len(ids) > 0 {
		return ids, err
	}
	return b.searchTextIDsLikeFallback(query, limit)
}

func (b *sqliteBackend) SearchTextIDsFiltered(query string, filter sqliteTextFilter, limit int) ([]string, error) {
	ftsQuery := sqliteFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	where, args := sqliteTextFilterWhere(filter)
	args = append([]any{ftsQuery}, args...)
	args = append(args, limit)
	rows, err := b.db.Query("SELECT f.id FROM memories_fts f JOIN memories m ON m.id = f.id WHERE f.text MATCH ?"+where+" LIMIT ?", args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: filtered fts search: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil || len(ids) > 0 {
		return ids, err
	}
	return b.searchTextIDsLikeFallbackFiltered(query, filter, limit)
}

func (b *sqliteBackend) searchTextIDsLikeFallback(query string, limit int) ([]string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	pattern := "%" + query + "%"
	rows, err := b.db.Query(`SELECT m.id FROM memories m
		WHERE m.deleted_at IS NULL AND (
			m.content LIKE ? OR m.compact_form LIKE ? OR m.title LIKE ?
			OR EXISTS (SELECT 1 FROM memory_tags t WHERE t.memory_id = m.id AND t.tag LIKE ?)
			OR EXISTS (SELECT 1 FROM memory_entities e WHERE e.memory_id = m.id AND e.entity LIKE ?)
		)
		LIMIT ?`, pattern, pattern, pattern, pattern, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: text fallback search: %w", err)
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (b *sqliteBackend) searchTextIDsLikeFallbackFiltered(query string, filter sqliteTextFilter, limit int) ([]string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	where, args := sqliteTextFilterWhere(filter)
	pattern := "%" + strings.ToLower(query) + "%"
	args = append([]any{pattern, pattern, pattern, pattern, pattern}, args...)
	args = append(args, limit)
	rows, err := b.db.Query("SELECT m.id FROM memories m WHERE m.deleted_at IS NULL AND (LOWER(m.content) LIKE ? OR LOWER(m.compact_form) LIKE ? OR LOWER(m.title) LIKE ? OR EXISTS (SELECT 1 FROM memory_tags t WHERE t.memory_id = m.id AND LOWER(t.tag) LIKE ?) OR EXISTS (SELECT 1 FROM memory_entities e WHERE e.memory_id = m.id AND LOWER(e.entity) LIKE ?))"+where+" LIMIT ?", args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite_backend: filtered text fallback search: %w", err)
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func sqliteTextFilterWhere(filter sqliteTextFilter) (string, []any) {
	var where strings.Builder
	args := make([]any, 0, 8)
	where.WriteString(" AND m.deleted_at IS NULL")
	if filter.OwnerID != "" {
		where.WriteString(" AND (m.owner_id = '' OR m.owner_id = ?)")
		args = append(args, filter.OwnerID)
	}
	if filter.Category != "" {
		where.WriteString(" AND m.category = ?")
		args = append(args, string(filter.Category))
	}
	if !filter.Since.IsZero() {
		where.WriteString(" AND m.created_at >= ?")
		args = append(args, filter.Since.UTC().Format(time.RFC3339Nano))
	}
	if !filter.Until.IsZero() {
		where.WriteString(" AND m.created_at <= ?")
		args = append(args, filter.Until.UTC().Format(time.RFC3339Nano))
	}
	if project := strings.ToLower(strings.TrimSpace(filter.ProjectPath)); project != "" {
		like := "%" + project + "%"
		where.WriteString(" AND (LOWER(m.source_url) LIKE ? OR EXISTS (SELECT 1 FROM memory_tags t WHERE t.memory_id = m.id AND LOWER(t.tag) LIKE ?))")
		args = append(args, like, like)
	}
	return where.String(), args
}

func (b *sqliteBackend) upsertFTS(entry *Entry) error {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return nil
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := sqliteUpsertFTSTx(tx, entry); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *sqliteBackend) deleteFTS(id string) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := sqliteDeleteFTSTx(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func sqliteUpsertFTSTx(tx *sql.Tx, entry *Entry) error {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return nil
	}
	ftsText := ""
	if entry.IsActive() {
		ftsText = sqliteFTSText(*entry)
	}
	return sqliteUpsertFTSWithTextTx(tx, entry, ftsText)
}

type sqliteMemoryFTSStmts struct {
	tx          *sql.Tx
	selectRowid *sql.Stmt
	deleteFTS   *sql.Stmt
	deleteMap   *sql.Stmt
	insertFTS   *sql.Stmt
	upsertMap   *sql.Stmt
}

func (s *sqliteMemoryFTSStmts) Close() {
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

func prepareSQLiteMemoryFTSStmts(tx *sql.Tx, forInsert bool) (*sqliteMemoryFTSStmts, error) {
	s := &sqliteMemoryFTSStmts{tx: tx}
	var err error
	if s.selectRowid, err = tx.Prepare(`SELECT fts_rowid FROM memories_fts_rowid WHERE id = ?`); err != nil {
		s.Close()
		return nil, fmt.Errorf("sqlite_backend: prepare fts rowid lookup: %w", err)
	}
	if s.deleteFTS, err = tx.Prepare(`DELETE FROM memories_fts WHERE rowid = ?`); err != nil {
		s.Close()
		return nil, fmt.Errorf("sqlite_backend: prepare fts delete: %w", err)
	}
	if s.deleteMap, err = tx.Prepare(`DELETE FROM memories_fts_rowid WHERE id = ?`); err != nil {
		s.Close()
		return nil, fmt.Errorf("sqlite_backend: prepare fts rowid delete: %w", err)
	}
	if forInsert {
		if s.insertFTS, err = tx.Prepare(`INSERT INTO memories_fts(id, text) VALUES (?, ?)`); err != nil {
			s.Close()
			return nil, fmt.Errorf("sqlite_backend: prepare fts insert: %w", err)
		}
		if s.upsertMap, err = tx.Prepare(`INSERT OR REPLACE INTO memories_fts_rowid(id, fts_rowid) VALUES (?, ?)`); err != nil {
			s.Close()
			return nil, fmt.Errorf("sqlite_backend: prepare fts rowid upsert: %w", err)
		}
	}
	return s, nil
}

func (s *sqliteMemoryFTSStmts) delete(id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	var ftsRowid int64
	err := s.selectRowid.QueryRow(id).Scan(&ftsRowid)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid lookup: %w", err)
	}
	res, err := s.deleteFTS.Exec(ftsRowid)
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts delete: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 && s.tx != nil {
		log.Printf("[sqlite_backend] WARNING: fts_rowid_map drift on batch delete id=%q rowid=%d, falling back to id delete", id, ftsRowid)
		if _, err := s.tx.Exec(`DELETE FROM memories_fts WHERE id = ?`, id); err != nil {
			return fmt.Errorf("sqlite_backend: fts fallback delete: %w", err)
		}
	}
	if _, err := s.deleteMap.Exec(id); err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid delete: %w", err)
	}
	return nil
}

func (s *sqliteMemoryFTSStmts) upsert(entry *Entry, ftsText string) error {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return nil
	}
	if err := s.delete(entry.ID); err != nil {
		return err
	}
	if !entry.IsActive() {
		return nil
	}
	res, err := s.insertFTS.Exec(entry.ID, ftsText)
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts upsert: %w", err)
	}
	ftsRowid, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts last insert id: %w", err)
	}
	if _, err := s.upsertMap.Exec(entry.ID, ftsRowid); err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid upsert: %w", err)
	}
	return nil
}

func sqliteUpsertFTSWithTextTx(tx *sql.Tx, entry *Entry, ftsText string) error {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return nil
	}
	if err := sqliteDeleteFTSTx(tx, entry.ID); err != nil {
		return err
	}
	if !entry.IsActive() {
		return nil
	}
	res, err := tx.Exec(`INSERT INTO memories_fts(id, text) VALUES (?, ?)`, entry.ID, ftsText)
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts upsert: %w", err)
	}
	ftsRowid, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts last insert id: %w", err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO memories_fts_rowid(id, fts_rowid) VALUES (?, ?)`, entry.ID, ftsRowid); err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid upsert: %w", err)
	}
	return nil
}

func sqliteDeleteFTSTx(tx *sql.Tx, id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	var ftsRowid int64
	err := tx.QueryRow(`SELECT fts_rowid FROM memories_fts_rowid WHERE id = ?`, id).Scan(&ftsRowid)
	if err == sql.ErrNoRows {
		// O(log N) PK miss: brand-new or already-deleted ID needs no FTS5 scan.
		return nil
	}
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid lookup: %w", err)
	}
	res, err := tx.Exec(`DELETE FROM memories_fts WHERE rowid = ?`, ftsRowid)
	if err != nil {
		return fmt.Errorf("sqlite_backend: fts delete: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		log.Printf("[sqlite_backend] WARNING: fts_rowid_map drift on delete id=%q rowid=%d, falling back to id delete", id, ftsRowid)
		if _, err := tx.Exec(`DELETE FROM memories_fts WHERE id = ?`, id); err != nil {
			return fmt.Errorf("sqlite_backend: fts fallback delete: %w", err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM memories_fts_rowid WHERE id = ?`, id); err != nil {
		return fmt.Errorf("sqlite_backend: fts rowid delete: %w", err)
	}
	return nil
}

func sqliteFTSText(entry Entry) string {
	text := entryToDoc(entry).Text
	if entry.Title != "" {
		text += " " + entry.Title
	}
	// Add the same lexical fallback tokens used by the in-memory BM25 layer so
	// CJK phrase queries can hit even when SQLite's tokenizer keeps long runs.
	if tokens := corebm25.Tokenize(text); len(tokens) > 0 {
		text += " " + strings.Join(tokens, " ")
	}
	return text
}

func sqliteFTSQuery(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	// Composite or unknown names are conjunctions of their real spans. ORing
	// character trigrams lets "中国人" satisfy a query for a different name.
	if anchors, strict := corebm25.QueryAnchors(query); strict && len(anchors) > 0 {
		parts := make([]string, 0, len(anchors))
		for _, anchor := range anchors {
			parts = append(parts, "\""+strings.ReplaceAll(anchor, "\"", "\"\"")+"\"")
		}
		if len(parts) == 1 {
			return parts[0]
		}
		return strings.Join(parts, " AND ")
	}
	tokens := append([]string{query}, corebm25.Tokenize(query)...)
	seen := make(map[string]struct{}, len(tokens))
	parts := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if len([]rune(token)) < 3 {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		parts = append(parts, "\""+strings.ReplaceAll(token, "\"", "\"\"")+"\"")
		if len(parts) >= 12 {
			break
		}
	}
	return strings.Join(parts, " OR ")
}

func (b *sqliteBackend) MaxVersion() (int64, error) {
	var val string
	err := b.db.QueryRow(`SELECT value FROM memory_meta WHERE key = 'max_version'`).Scan(&val)
	if err != nil {
		return 0, err
	}
	var v int64
	fmt.Sscanf(val, "%d", &v)
	return v, nil
}

// DeletedMaxVersionAfter returns the highest version among tombstoned rows
// with version greater than the given watermark. syncOnce uses it to advance
// its watermark past deletions without jumping over commits that arrived after
// its Since() snapshot.
func (b *sqliteBackend) DeletedMaxVersionAfter(version int64) (int64, error) {
	var v int64
	if err := b.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM memories WHERE version > ? AND deleted_at IS NOT NULL`, version).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func (b *sqliteBackend) SupportsSync() bool {
	return true
}

func (b *sqliteBackend) DB() *sql.DB {
	if b == nil {
		return nil
	}
	return b.db
}

func (b *sqliteBackend) Checkpoint(truncate bool) error {
	if b == nil || b.db == nil {
		return nil
	}
	mode := "PASSIVE"
	if truncate {
		mode = "TRUNCATE"
	}
	_, err := b.db.Exec("PRAGMA wal_checkpoint(" + mode + ")")
	return err
}

func (b *sqliteBackend) MaintainSpace(ctx context.Context) error {
	if b == nil || b.db == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	_ = b.Checkpoint(false)
	return maintainSQLiteSpace(ctx, b.db, b.path, &b.maintMu, &b.lastVacuumAt)
}

func maintainSQLiteSpace(ctx context.Context, db *sql.DB, dbPath string, mu *sync.Mutex, lastVacuumAt *time.Time) error {
	if db == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	mu.Lock()
	defer mu.Unlock()
	if !lastVacuumAt.IsZero() && time.Since(*lastVacuumAt) < 24*time.Hour {
		return nil
	}
	var pageCount, freelistCount, autoVacuum int64
	if err := db.QueryRow(`PRAGMA page_count`).Scan(&pageCount); err != nil || pageCount <= 0 {
		return err
	}
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&freelistCount); err != nil {
		return err
	}
	if float64(freelistCount)/float64(pageCount) <= 0.20 {
		return nil
	}
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		return err
	}
	if autoVacuum == 0 {
		if info, err := os.Stat(dbPath); err == nil && info.Size() >= 200<<20 {
			return nil
		}
		if _, err := db.Exec(`PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
			return err
		}
		if _, err := db.Exec(`VACUUM`); err != nil {
			return err
		}
		*lastVacuumAt = time.Now()
		log.Printf("[sqlite_maint] enabled incremental auto_vacuum and vacuumed %s (freelist=%d/%d)", filepath.Base(dbPath), freelistCount, pageCount)
		return nil
	}
	if _, err := db.Exec(`PRAGMA incremental_vacuum(200)`); err != nil {
		return err
	}
	*lastVacuumAt = time.Now()
	log.Printf("[sqlite_maint] ran incremental_vacuum(200) on %s (freelist=%d/%d)", filepath.Base(dbPath), freelistCount, pageCount)
	return nil
}

func (b *sqliteBackend) Close() error {
	if b == nil || b.db == nil {
		return nil
	}
	_, _ = b.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return b.db.Close()
}

// --- Internal helpers ---

func (b *sqliteBackend) nextVersion() (int64, error) {
	// Use a single UPDATE ... RETURNING to atomically increment and read.
	// This avoids the TOCTOU race of separate UPDATE + SELECT.
	// Fallback for SQLite versions without RETURNING: use a transaction.
	var val int64
	err := b.db.QueryRow(`UPDATE memory_meta SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT) WHERE key = 'max_version' RETURNING CAST(value AS INTEGER)`).Scan(&val)
	if err == nil {
		return val, nil
	}
	// Fallback: transaction-based increment (for older SQLite without RETURNING).
	tx, err := b.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`UPDATE memory_meta SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT) WHERE key = 'max_version'`)
	if err != nil {
		return 0, err
	}

	var valStr string
	err = tx.QueryRow(`SELECT value FROM memory_meta WHERE key = 'max_version'`).Scan(&valStr)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	fmt.Sscanf(valStr, "%d", &val)
	return val, nil
}

func sqliteNextVersionTx(tx *sql.Tx) (int64, error) {
	return sqliteReserveVersionsTx(tx, 1)
}

func sqliteReserveVersionsTx(tx *sql.Tx, count int) (int64, error) {
	if count <= 0 {
		return 0, nil
	}
	var endVal int64
	err := tx.QueryRow(`UPDATE memory_meta SET value = CAST(CAST(value AS INTEGER) + ? AS TEXT) WHERE key = 'max_version' RETURNING CAST(value AS INTEGER)`, count).Scan(&endVal)
	if err == nil {
		return endVal - int64(count) + 1, nil
	}
	if _, err := tx.Exec(`UPDATE memory_meta SET value = CAST(CAST(value AS INTEGER) + ? AS TEXT) WHERE key = 'max_version'`, count); err != nil {
		return 0, err
	}
	var valStr string
	if err := tx.QueryRow(`SELECT value FROM memory_meta WHERE key = 'max_version'`).Scan(&valStr); err != nil {
		return 0, err
	}
	fmt.Sscanf(valStr, "%d", &endVal)
	return endVal - int64(count) + 1, nil
}

const sqliteSaveEntrySQL = `INSERT OR REPLACE INTO memories
	(id, content, compact_form, content_hash, category, owner_id,
	 embedding, strength, access_count, scope, source_type, source_url, title,
	 stale, dormant, superseded, pinned, level, version, created_at, updated_at,
	 parent_id, valid_at, invalid_at, derived_kind,
	 interval_start, interval_end,
	 stability_present, stability_level, stability_confirm_count, stability_contradict_count, stability_last_verified_at,
	 boundary_present, boundary_project_path, boundary_owner_id, boundary_task_type,
	 boundary_workflow, boundary_toolchain, boundary_source_scope, boundary_since, boundary_until)
	VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

func sqliteEntryScalarArgs(entry *Entry) []any {
	embBlob := encodeEmbedding(entry.Embedding)
	base := []any{
		entry.ID, entry.Content, entry.CompactForm, entry.ContentHash,
		string(entry.Category), entry.OwnerID,
		embBlob,
		entry.Strength, entry.AccessCount, string(entry.Scope),
		entry.SourceType, entry.SourceURL, entry.Title,
		boolToInt(entry.Stale),
		boolToInt(entry.Status == StatusDormant),
		boolToInt(entry.Status == StatusSuperseded),
		boolToInt(entry.Pinned), int(entry.Level), entry.Version,
		entry.CreatedAt.UTC().Format(time.RFC3339Nano),
		entry.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	return append(base, entryV2ScalarArgs(entry)...)
}

func sqliteSaveEntryTx(tx *sql.Tx, entry *Entry) error {
	if _, err := tx.Exec(sqliteSaveEntrySQL, sqliteEntryScalarArgs(entry)...); err != nil {
		return err
	}
	return saveEntryRelationsTx(tx, memoryRelV2, entry.ID, entry)
}

func sqliteExecSaveEntryStmt(stmt *sql.Stmt, entry *Entry) error {
	_, err := stmt.Exec(sqliteEntryScalarArgs(entry)...)
	return err
}

// scanEntry reads a row into an Entry (scalar columns; call hydrate* for
// relation tables). The scanner interface matches both *sql.Row and *sql.Rows.
func scanEntry(scanner interface{ Scan(...interface{}) error }) (Entry, error) {
	var e Entry
	var embBlob []byte
	var category, scope, sourceType, sourceURL string
	var stale, dormant, superseded, pinned, level int
	var version int64
	var createdAt, updatedAt string
	var validAt, invalidAt, intervalStart, intervalEnd sql.NullString
	var stabilityPresent, stabilityConfirm, stabilityContradict int
	var stabilityLevel string
	var stabilityLastVerified sql.NullString
	var boundaryPresent int
	var bProject, bOwner, bTaskType, bWorkflow, bToolchain, bSourceScope string
	var bSince, bUntil sql.NullString

	err := scanner.Scan(
		&e.ID, &e.Content, &e.CompactForm, &e.ContentHash,
		&category, &e.OwnerID,
		&embBlob,
		&e.Strength, &e.AccessCount, &scope,
		&sourceType, &sourceURL, &e.Title,
		&stale, &dormant, &superseded, &pinned, &level,
		&version, &createdAt, &updatedAt,
		&e.ParentID, &validAt, &invalidAt, &e.DerivedKind,
		&intervalStart, &intervalEnd,
		&stabilityPresent, &stabilityLevel, &stabilityConfirm, &stabilityContradict, &stabilityLastVerified,
		&boundaryPresent, &bProject, &bOwner, &bTaskType,
		&bWorkflow, &bToolchain, &bSourceScope, &bSince, &bUntil,
	)
	if err != nil {
		return Entry{}, err
	}

	e.Category = Category(category)
	e.Scope = Scope(scope)
	e.SourceType = sourceType
	e.SourceURL = sourceURL
	e.Stale = stale != 0
	e.Pinned = pinned != 0
	e.Level = TemporalLevel(level)
	e.Version = version
	e.Embedding = decodeEmbeddingBlob(embBlob)

	// Reconstruct Status from dormant/superseded columns.
	switch {
	case superseded != 0:
		e.Status = StatusSuperseded
	case dormant != 0:
		e.Status = StatusDormant
	default:
		e.Status = StatusActive
	}

	if t, err := time.Parse(time.RFC3339Nano, createdAt); err == nil {
		e.CreatedAt = t
	}
	if t, err := time.Parse(time.RFC3339Nano, updatedAt); err == nil {
		e.UpdatedAt = t
	}
	e.ValidAt = parseTimeNull(validAt)
	e.InvalidAt = parseTimeNull(invalidAt)
	if intervalStart.Valid || intervalEnd.Valid {
		ti := &TimeInterval{}
		if t := parseTimeNull(intervalStart); t != nil {
			ti.Start = *t
		}
		if t := parseTimeNull(intervalEnd); t != nil {
			ti.End = *t
		}
		e.Interval = ti
	}
	if stabilityPresent != 0 {
		sm := &StabilityMeta{
			Level:           StabilityLevel(stabilityLevel),
			ConfirmCount:    stabilityConfirm,
			ContradictCount: stabilityContradict,
		}
		if t := parseTimeNull(stabilityLastVerified); t != nil {
			sm.LastVerifiedAt = *t
		}
		e.Stability = sm
	}
	if boundaryPresent != 0 {
		e.Boundary = &MemoryBoundary{
			ProjectPath: bProject,
			OwnerID:     bOwner,
			TaskType:    bTaskType,
			Workflow:    bWorkflow,
			Toolchain:   bToolchain,
			SourceScope: bSourceScope,
			Since:       parseTimeNull(bSince),
			Until:       parseTimeNull(bUntil),
		}
	}

	return e, nil
}

// --- Embedding binary encoding ---

func encodeEmbedding(vec []float32) []byte {
	if len(vec) == 0 {
		return nil
	}
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func decodeEmbeddingBlob(data []byte) []float32 {
	if len(data) == 0 || len(data)%4 != 0 {
		return nil
	}
	vec := make([]float32, len(data)/4)
	for i := range vec {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return vec
}

// --- Extra field JSON packing ---

type entryExtra struct {
	RelatedIDs   []string          `json:"related_ids,omitempty"`
	RelatedEdges []RelatedEdge     `json:"related_edges,omitempty"`
	Versions     []VersionSnapshot `json:"versions,omitempty"`
	Interval     *TimeInterval     `json:"interval,omitempty"`
	ParentID     string            `json:"parent_id,omitempty"`
	ChildIDs     []string          `json:"child_ids,omitempty"`
	ValidAt      *time.Time        `json:"valid_at,omitempty"`
	InvalidAt    *time.Time        `json:"invalid_at,omitempty"`
	Stability    *StabilityMeta    `json:"stability_meta,omitempty"`
	EvidenceIDs  []string          `json:"evidence_ids,omitempty"`
	DerivedKind  string            `json:"derived_kind,omitempty"`
	Boundary     *MemoryBoundary   `json:"boundary,omitempty"`
	// Note: Status is NOT stored here — it's derived from the dormant/superseded columns.
}

func marshalExtra(e *Entry) []byte {
	ex := entryExtra{
		RelatedIDs:   e.RelatedIDs,
		RelatedEdges: e.RelatedEdges,
		Versions:     e.Versions,
		Interval:     e.Interval,
		ParentID:     e.ParentID,
		ChildIDs:     e.ChildIDs,
		ValidAt:      e.ValidAt,
		InvalidAt:    e.InvalidAt,
		Stability:    e.Stability,
		EvidenceIDs:  e.EvidenceIDs,
		DerivedKind:  e.DerivedKind,
		Boundary:     e.Boundary,
	}
	data, _ := json.Marshal(ex)
	return data
}

func unmarshalExtra(e *Entry, data string) {
	if data == "" || data == "{}" {
		return
	}
	var ex entryExtra
	if err := json.Unmarshal([]byte(data), &ex); err != nil {
		return
	}
	e.RelatedIDs = ex.RelatedIDs
	e.RelatedEdges = ex.RelatedEdges
	e.Versions = ex.Versions
	e.Interval = ex.Interval
	e.ParentID = ex.ParentID
	e.ChildIDs = ex.ChildIDs
	e.ValidAt = ex.ValidAt
	e.InvalidAt = ex.InvalidAt
	e.Stability = ex.Stability
	e.EvidenceIDs = ex.EvidenceIDs
	e.DerivedKind = ex.DerivedKind
	e.Boundary = ex.Boundary
}

// --- Utility ---

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
