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

// expert_store_sqlite.go backs expertStore with a normalized SQLite database
// (experts.db) instead of re-reading and rewriting experts.json on every
// lookup and mutation. Pre-existing experts.json files are imported once on
// first open and renamed to experts.json.migrated.

const expertStoreSQLiteSchema = `
CREATE TABLE IF NOT EXISTS experts (
	id TEXT PRIMARY KEY,
	seq INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	system_prompt TEXT NOT NULL DEFAULT '',
	tools_json TEXT NOT NULL DEFAULT '',
	skills_json TEXT NOT NULL DEFAULT '',
	capability_rules_json TEXT NOT NULL DEFAULT '',
	builtin INTEGER NOT NULL DEFAULT 0,
	optimized_from_id TEXT NOT NULL DEFAULT '',
	about TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_experts_seq ON experts(seq);

CREATE TABLE IF NOT EXISTS expert_tombstones (
	id TEXT PRIMARY KEY,
	deleted_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS expert_pending_hub_sync (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL, -- 'upload' | 'delete'
	deleted_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS expert_flags (
	id TEXT PRIMARY KEY,
	local_only INTEGER NOT NULL DEFAULT 0,
	market_install INTEGER NOT NULL DEFAULT 0
);
`

func expertStoreDBPath(jsonPath string) string {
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

func openExpertStoreDB(dbPath string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create experts dir: %w", err)
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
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
	if _, err := db.Exec(expertStoreSQLiteSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func expertStoreBoolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func expertStoreMarshalOpt(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := string(b)
	if s == "null" || s == "[]" || s == "{}" {
		return ""
	}
	return s
}

func readExpertStoreSQLite(db *sql.DB) (expertStoreFile, error) {
	var f expertStoreFile
	rows, err := db.Query(`SELECT id, name, description, icon, system_prompt,
		tools_json, skills_json, capability_rules_json, builtin,
		optimized_from_id, about, category, created_at, updated_at
		FROM experts ORDER BY seq ASC, id ASC`)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var e ExpertDefinition
		var toolsJSON, skillsJSON, rulesJSON string
		var builtin int
		if err := rows.Scan(&e.ID, &e.Name, &e.Description, &e.Icon, &e.SystemPrompt,
			&toolsJSON, &skillsJSON, &rulesJSON, &builtin,
			&e.OptimizedFromID, &e.About, &e.Category, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return f, err
		}
		e.Builtin = builtin != 0
		if toolsJSON != "" {
			_ = json.Unmarshal([]byte(toolsJSON), &e.Tools)
		}
		if skillsJSON != "" {
			_ = json.Unmarshal([]byte(skillsJSON), &e.Skills)
		}
		if rulesJSON != "" {
			_ = json.Unmarshal([]byte(rulesJSON), &e.CapabilityRules)
		}
		f.Experts = append(f.Experts, e)
	}
	if err := rows.Err(); err != nil {
		return f, err
	}

	tRows, err := db.Query(`SELECT id, deleted_at FROM expert_tombstones`)
	if err != nil {
		return f, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var id, ts string
		if err := tRows.Scan(&id, &ts); err != nil {
			return f, err
		}
		if f.DeletedIDs == nil {
			f.DeletedIDs = make(map[string]string)
		}
		f.DeletedIDs[id] = ts
	}
	if err := tRows.Err(); err != nil {
		return f, err
	}

	pRows, err := db.Query(`SELECT id, kind, deleted_at FROM expert_pending_hub_sync`)
	if err != nil {
		return f, err
	}
	defer pRows.Close()
	for pRows.Next() {
		var id, kind, ts string
		if err := pRows.Scan(&id, &kind, &ts); err != nil {
			return f, err
		}
		switch kind {
		case "upload":
			if f.PendingHubUploads == nil {
				f.PendingHubUploads = make(map[string]bool)
			}
			f.PendingHubUploads[id] = true
		case "delete":
			if f.PendingHubDeletes == nil {
				f.PendingHubDeletes = make(map[string]string)
			}
			f.PendingHubDeletes[id] = ts
		}
	}
	if err := pRows.Err(); err != nil {
		return f, err
	}

	flRows, err := db.Query(`SELECT id, local_only, market_install FROM expert_flags`)
	if err != nil {
		return f, err
	}
	defer flRows.Close()
	for flRows.Next() {
		var id string
		var localOnly, marketInstall int
		if err := flRows.Scan(&id, &localOnly, &marketInstall); err != nil {
			return f, err
		}
		if localOnly != 0 {
			if f.LocalOnlyIDs == nil {
				f.LocalOnlyIDs = make(map[string]bool)
			}
			f.LocalOnlyIDs[id] = true
		}
		if marketInstall != 0 {
			if f.MarketInstallIDs == nil {
				f.MarketInstallIDs = make(map[string]bool)
			}
			f.MarketInstallIDs[id] = true
		}
	}
	if err := flRows.Err(); err != nil {
		return f, err
	}
	return f, nil
}

func writeExpertStoreSQLite(db *sql.DB, f expertStoreFile) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM experts`,
		`DELETE FROM expert_tombstones`,
		`DELETE FROM expert_pending_hub_sync`,
		`DELETE FROM expert_flags`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if len(f.Experts) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO experts(
			id, seq, name, description, icon, system_prompt,
			tools_json, skills_json, capability_rules_json, builtin,
			optimized_from_id, about, category, created_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, e := range f.Experts {
			if _, err := stmt.Exec(
				e.ID, i, e.Name, e.Description, e.Icon, e.SystemPrompt,
				expertStoreMarshalOpt(e.Tools), expertStoreMarshalOpt(e.Skills), expertStoreMarshalOpt(e.CapabilityRules),
				expertStoreBoolInt(e.Builtin), e.OptimizedFromID, e.About, e.Category, e.CreatedAt, e.UpdatedAt,
			); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	for id, ts := range f.DeletedIDs {
		if _, err := tx.Exec(`INSERT INTO expert_tombstones(id, deleted_at) VALUES(?,?)`, id, ts); err != nil {
			return err
		}
	}
	for id, ok := range f.PendingHubUploads {
		if ok {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO expert_pending_hub_sync(id, kind, deleted_at) VALUES(?, 'upload', '')`, id); err != nil {
				return err
			}
		}
	}
	for id, ts := range f.PendingHubDeletes {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO expert_pending_hub_sync(id, kind, deleted_at) VALUES(?, 'delete', ?)`, id, ts); err != nil {
			return err
		}
	}
	flagIDs := make(map[string][2]int)
	for id, ok := range f.LocalOnlyIDs {
		if ok {
			v := flagIDs[id]
			v[0] = 1
			flagIDs[id] = v
		}
	}
	for id, ok := range f.MarketInstallIDs {
		if ok {
			v := flagIDs[id]
			v[1] = 1
			flagIDs[id] = v
		}
	}
	for id, v := range flagIDs {
		if _, err := tx.Exec(`INSERT INTO expert_flags(id, local_only, market_install) VALUES(?,?,?)`, id, v[0], v[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}
