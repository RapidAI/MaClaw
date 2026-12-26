package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// file_companion_library_sqlite.go replaces file-companion/library.json with
// normalized SQLite tables (companion_library_items, companion_library_notes,
// companion_library_titles) in library.db. Pre-existing library.json files are
// imported once on first read and renamed to library.json.migrated.

const fileCompanionLibrarySQLiteSchema = `
CREATE TABLE IF NOT EXISTS companion_library_items (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	opened_at TEXT NOT NULL DEFAULT '',
	owner TEXT NOT NULL DEFAULT '',
	share_url TEXT NOT NULL DEFAULT '',
	hub_origin TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	visibility TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	permanent INTEGER NOT NULL DEFAULT 0,
	mine INTEGER NOT NULL DEFAULT 0,
	admin INTEGER NOT NULL DEFAULT 0,
	host INTEGER NOT NULL DEFAULT 0,
	host_label TEXT NOT NULL DEFAULT '',
	host_known INTEGER NOT NULL DEFAULT 0,
	pending_host INTEGER NOT NULL DEFAULT 0,
	pending_host_label TEXT NOT NULL DEFAULT '',
	token TEXT NOT NULL DEFAULT '',
	revision INTEGER NOT NULL DEFAULT 0,
	target TEXT NOT NULL DEFAULT '',
	group_id TEXT NOT NULL DEFAULT '',
	expired INTEGER NOT NULL DEFAULT 0,
	notes_revision INTEGER NOT NULL DEFAULT 0,
	marks_revision INTEGER NOT NULL DEFAULT 0,
	chat_revision INTEGER NOT NULL DEFAULT 0,
	kept_share_copy INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_companion_library_items_seq ON companion_library_items(seq);
CREATE INDEX IF NOT EXISTS idx_companion_library_items_token ON companion_library_items(token);

CREATE TABLE IF NOT EXISTS companion_library_notes (
	item_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	id TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	host INTEGER NOT NULL DEFAULT 0,
	reply_to TEXT NOT NULL DEFAULT '',
	decision TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (item_id, seq),
	FOREIGN KEY (item_id) REFERENCES companion_library_items(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS companion_library_titles (
	path_key TEXT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	mod INTEGER NOT NULL DEFAULT 0,
	ver INTEGER NOT NULL DEFAULT 0
);
`

var (
	fileCompanionLibraryDB     *sql.DB
	fileCompanionLibraryDBPath string
)

func fileCompanionLibrarySQLitePath(jsonPath string) string {
	jsonPath = strings.TrimSpace(jsonPath)
	if jsonPath == "" {
		return ""
	}
	ext := filepath.Ext(jsonPath)
	if strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(jsonPath, ext) + ".db"
	}
	return jsonPath + ".db"
}

func ensureFileCompanionLibraryDBLocked(jsonPath string) (*sql.DB, error) {
	dbPath := fileCompanionLibrarySQLitePath(jsonPath)
	if dbPath == "" {
		return nil, fmt.Errorf("library db path is empty")
	}
	if fileCompanionLibraryDB != nil && fileCompanionLibraryDBPath == dbPath {
		return fileCompanionLibraryDB, nil
	}
	if fileCompanionLibraryDB != nil {
		_ = fileCompanionLibraryDB.Close()
		fileCompanionLibraryDB = nil
		fileCompanionLibraryDBPath = ""
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(fileCompanionLibrarySQLiteSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	fileCompanionLibraryDB = db
	fileCompanionLibraryDBPath = dbPath
	return db, nil
}

func companionBoolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func readFileCompanionLibrarySQLite(db *sql.DB) (fileCompanionLibraryFile, error) {
	var out fileCompanionLibraryFile
	rows, err := db.Query(`SELECT id, name, title, path, source, opened_at, owner, share_url, hub_origin,
		expires_at, visibility, size, permanent, mine, admin, host, host_label, host_known,
		pending_host, pending_host_label, token, revision, target, group_id, expired,
		notes_revision, marks_revision, chat_revision, kept_share_copy
		FROM companion_library_items ORDER BY seq ASC`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	byID := make(map[string]int)
	for rows.Next() {
		var it FileCompanionLibraryItem
		var perm, mine, admin, host, hostKnown, pendHost, expired, kept int
		if err := rows.Scan(
			&it.ID, &it.Name, &it.Title, &it.Path, &it.Source, &it.OpenedAt, &it.Owner, &it.ShareURL, &it.HubOrigin,
			&it.ExpiresAt, &it.Visibility, &it.Size, &perm, &mine, &admin, &host, &it.HostLabel, &hostKnown,
			&pendHost, &it.PendingHostLabel, &it.Token, &it.Revision, &it.Target, &it.GroupID, &expired,
			&it.NotesRevision, &it.MarksRevision, &it.ChatRevision, &kept,
		); err != nil {
			return out, err
		}
		it.Permanent = perm != 0
		it.Mine = mine != 0
		it.Admin = admin != 0
		it.Host = host != 0
		it.HostKnown = hostKnown != 0
		it.PendingHost = pendHost != 0
		it.Expired = expired != 0
		it.KeptShareCopy = kept != 0
		byID[it.ID] = len(out.Items)
		out.Items = append(out.Items, it)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	nRows, err := db.Query(`SELECT item_id, id, author, text, created_at, host, reply_to, decision
		FROM companion_library_notes ORDER BY item_id, seq ASC`)
	if err != nil {
		return out, err
	}
	defer nRows.Close()
	for nRows.Next() {
		var itemID string
		var n FileCompanionShareNote
		var host int
		if err := nRows.Scan(&itemID, &n.ID, &n.Author, &n.Text, &n.CreatedAt, &host, &n.ReplyTo, &n.Decision); err != nil {
			return out, err
		}
		n.Host = host != 0
		if idx, ok := byID[itemID]; ok {
			out.Items[idx].Notes = append(out.Items[idx].Notes, n)
		}
	}
	if err := nRows.Err(); err != nil {
		return out, err
	}

	tRows, err := db.Query(`SELECT path_key, title, size, mod, ver FROM companion_library_titles`)
	if err != nil {
		return out, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var key string
		var rec fileCompanionTitleRecord
		if err := tRows.Scan(&key, &rec.Title, &rec.Size, &rec.Mod, &rec.Version); err != nil {
			return out, err
		}
		if out.Titles == nil {
			out.Titles = make(map[string]fileCompanionTitleRecord)
		}
		out.Titles[key] = rec
	}
	return out, tRows.Err()
}

func writeFileCompanionLibrarySQLite(db *sql.DB, items []FileCompanionLibraryItem, titles map[string]fileCompanionTitleRecord, writeTitles bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM companion_library_notes`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM companion_library_items`); err != nil {
		return err
	}
	if len(items) > 0 {
		itemStmt, err := tx.Prepare(`INSERT OR REPLACE INTO companion_library_items(
			seq, id, name, title, path, source, opened_at, owner, share_url, hub_origin,
			expires_at, visibility, size, permanent, mine, admin, host, host_label, host_known,
			pending_host, pending_host_label, token, revision, target, group_id, expired,
			notes_revision, marks_revision, chat_revision, kept_share_copy
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		noteStmt, err := tx.Prepare(`INSERT INTO companion_library_notes(
			item_id, seq, id, author, text, created_at, host, reply_to, decision
		) VALUES(?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			_ = itemStmt.Close()
			return err
		}
		for i, it := range items {
			if _, err := itemStmt.Exec(
				i, it.ID, it.Name, it.Title, it.Path, it.Source, it.OpenedAt, it.Owner, it.ShareURL, it.HubOrigin,
				it.ExpiresAt, it.Visibility, it.Size, companionBoolInt(it.Permanent), companionBoolInt(it.Mine),
				companionBoolInt(it.Admin), companionBoolInt(it.Host), it.HostLabel, companionBoolInt(it.HostKnown),
				companionBoolInt(it.PendingHost), it.PendingHostLabel, it.Token, it.Revision, it.Target, it.GroupID,
				companionBoolInt(it.Expired), it.NotesRevision, it.MarksRevision, it.ChatRevision, companionBoolInt(it.KeptShareCopy),
			); err != nil {
				_ = noteStmt.Close()
				_ = itemStmt.Close()
				return err
			}
			for ni, n := range it.Notes {
				if _, err := noteStmt.Exec(it.ID, ni, n.ID, n.Author, n.Text, n.CreatedAt, companionBoolInt(n.Host), n.ReplyTo, n.Decision); err != nil {
					_ = noteStmt.Close()
					_ = itemStmt.Close()
					return err
				}
			}
		}
		_ = noteStmt.Close()
		_ = itemStmt.Close()
	}
	if writeTitles {
		if _, err := tx.Exec(`DELETE FROM companion_library_titles`); err != nil {
			return err
		}
		if len(titles) > 0 {
			tStmt, err := tx.Prepare(`INSERT INTO companion_library_titles(path_key, title, size, mod, ver) VALUES(?,?,?,?,?)`)
			if err != nil {
				return err
			}
			for key, rec := range titles {
				if _, err := tStmt.Exec(key, rec.Title, rec.Size, rec.Mod, rec.Version); err != nil {
					_ = tStmt.Close()
					return err
				}
			}
			_ = tStmt.Close()
		}
	}
	return tx.Commit()
}

// migrateLegacyFileCompanionLibraryJSONLocked imports a pre-existing
// library.json file into library.db once and renames it to library.json.migrated.
func migrateLegacyFileCompanionLibraryJSONLocked(jsonPath string, db *sql.DB) (fileCompanionLibraryFile, bool) {
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		return fileCompanionLibraryFile{}, false
	}
	var stored fileCompanionLibraryFile
	if json.Unmarshal(raw, &stored) != nil {
		return fileCompanionLibraryFile{}, false
	}
	if err := writeFileCompanionLibrarySQLite(db, stored.Items, pruneFileCompanionTitles(stored.Items, stored.Titles), true); err == nil {
		_ = os.Rename(jsonPath, jsonPath+".migrated")
	}
	return stored, true
}
