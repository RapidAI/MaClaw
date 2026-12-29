package plugin

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	pluginDBRelativeDir  = "data"
	pluginDBFileName     = "plugin.db"
	trustDBFileName      = "plugin_trust.db"
	pluginKVMaxKeys      = 1024
	pluginKVMaxValueSize = 64 * 1024
	pluginKVMaxTotalSize = 4 * 1024 * 1024
)

var (
	// ErrSettingRevisionConflict is returned when an optimistic settings update
	// targets a stale revision.
	ErrSettingRevisionConflict = errors.New("plugin settings revision conflict")
	// ErrKVQuotaExceeded is returned when a plugin exceeds its KV storage quota.
	ErrKVQuotaExceeded = errors.New("plugin kv quota exceeded")
)

func pluginDBPath(root string) string {
	return filepath.Join(root, pluginDBRelativeDir, pluginDBFileName)
}

func removeStagedPluginDB(root string) {
	base := pluginDBPath(root)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(base + suffix)
	}
}

func openSQLiteDB(dbPath string, writeMode bool) (*sql.DB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("plugin db: empty path")
	}
	if writeMode {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	pragmas := []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	}
	if writeMode {
		pragmas = append([]string{
			"PRAGMA journal_mode=WAL",
			"PRAGMA synchronous=NORMAL",
		}, pragmas...)
	}
	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("plugin db pragma %q: %w", pragma, err)
		}
	}
	return db, nil
}

func withPluginDB(root string, create bool, fn func(db *sql.DB) error) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("plugin db: empty root")
	}
	dbPath := pluginDBPath(root)
	if !create {
		if _, err := os.Stat(dbPath); err != nil {
			if os.IsNotExist(err) {
				return os.ErrNotExist
			}
			return err
		}
	}
	db, err := openSQLiteDB(dbPath, create)
	if err != nil {
		return err
	}
	defer db.Close()
	if create {
		if err := ensurePluginSchema(db); err != nil {
			return err
		}
	}
	return fn(db)
}

func ensurePluginSchema(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS plugin_module_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	trusted_source_sha256 TEXT NOT NULL DEFAULT '',
	install_channel TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS plugin_approved_permissions (
	permission TEXT PRIMARY KEY,
	ord INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS plugin_build_record (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	source_sha256 TEXT NOT NULL DEFAULT '',
	binary_sha256 TEXT NOT NULL DEFAULT '',
	sdk_api TEXT NOT NULL DEFAULT '',
	go_version TEXT NOT NULL DEFAULT '',
	built_at TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	success INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS plugin_runtime_settings (
	setting_key TEXT PRIMARY KEY,
	setting_value TEXT NOT NULL,
	is_secret INTEGER NOT NULL DEFAULT 0,
	revision INTEGER NOT NULL DEFAULT 1,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS plugin_kv (
	kv_key TEXT PRIMARY KEY,
	kv_value BLOB NOT NULL,
	updated_at TEXT NOT NULL DEFAULT ''
);
`
	_, err := db.Exec(schema)
	return err
}

func ensureTrustSchema(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS plugin_trust_records (
	scope TEXT NOT NULL,
	name TEXT NOT NULL,
	source_sha256 TEXT NOT NULL,
	channel TEXT NOT NULL,
	granted_at TEXT NOT NULL,
	PRIMARY KEY (scope, name)
);
CREATE TABLE IF NOT EXISTS plugin_trust_grants (
	scope TEXT NOT NULL,
	name TEXT NOT NULL,
	grant_name TEXT NOT NULL,
	ord INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (scope, name, grant_name),
	FOREIGN KEY (scope, name) REFERENCES plugin_trust_records(scope, name) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS plugin_legacy_trust (
	name TEXT PRIMARY KEY,
	trusted_at TEXT NOT NULL
);
`
	_, err := db.Exec(schema)
	return err
}

func readModuleStateSQLite(root string) (ModuleState, error) {
	var st ModuleState
	err := withPluginDB(root, false, func(db *sql.DB) error {
		var enabledInt int
		err := db.QueryRow(`
			SELECT enabled, status, last_error, trusted_source_sha256, install_channel
			FROM plugin_module_state WHERE id = 1
		`).Scan(&enabledInt, &st.Status, &st.LastError, &st.TrustedSourceSHA256, &st.InstallChannel)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		st.Enabled = enabledInt != 0

		rows, err := db.Query(`SELECT permission FROM plugin_approved_permissions ORDER BY ord ASC, permission ASC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			st.ApprovedPermissions = append(st.ApprovedPermissions, p)
		}
		return rows.Err()
	})
	if errors.Is(err, os.ErrNotExist) {
		return ModuleState{}, nil
	}
	return st, err
}

func writeModuleStateSQLite(root string, st ModuleState) error {
	return withPluginDB(root, true, func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		enabledInt := 0
		if st.Enabled {
			enabledInt = 1
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.Exec(`
			INSERT INTO plugin_module_state (id, enabled, status, last_error, trusted_source_sha256, install_channel, updated_at)
			VALUES (1, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				enabled = excluded.enabled,
				status = excluded.status,
				last_error = excluded.last_error,
				trusted_source_sha256 = excluded.trusted_source_sha256,
				install_channel = excluded.install_channel,
				updated_at = excluded.updated_at
		`, enabledInt, st.Status, st.LastError, st.TrustedSourceSHA256, st.InstallChannel, now); err != nil {
			return err
		}

		if _, err := tx.Exec(`DELETE FROM plugin_approved_permissions`); err != nil {
			return err
		}
		seen := make(map[string]struct{}, len(st.ApprovedPermissions))
		for idx, p := range st.ApprovedPermissions {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			if _, err := tx.Exec(`INSERT INTO plugin_approved_permissions (permission, ord) VALUES (?, ?)`, p, idx); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func readBuildRecordSQLite(root string) (BuildRecord, error) {
	var rec BuildRecord
	err := withPluginDB(root, false, func(db *sql.DB) error {
		var successInt int
		err := db.QueryRow(`
			SELECT source_sha256, binary_sha256, sdk_api, go_version, built_at, duration_ms, success, error
			FROM plugin_build_record WHERE id = 1
		`).Scan(&rec.SourceSHA256, &rec.BinarySHA256, &rec.SDKAPI, &rec.GoVersion, &rec.BuiltAt, &rec.DurationMS, &successInt, &rec.Error)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rec.Success = successInt != 0
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return BuildRecord{}, nil
	}
	return rec, err
}

func writeBuildRecordSQLite(root string, rec BuildRecord) error {
	return withPluginDB(root, true, func(db *sql.DB) error {
		successInt := 0
		if rec.Success {
			successInt = 1
		}
		_, err := db.Exec(`
			INSERT INTO plugin_build_record (id, source_sha256, binary_sha256, sdk_api, go_version, built_at, duration_ms, success, error)
			VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				source_sha256 = excluded.source_sha256,
				binary_sha256 = excluded.binary_sha256,
				sdk_api = excluded.sdk_api,
				go_version = excluded.go_version,
				built_at = excluded.built_at,
				duration_ms = excluded.duration_ms,
				success = excluded.success,
				error = excluded.error
		`, rec.SourceSHA256, rec.BinarySHA256, rec.SDKAPI, rec.GoVersion, rec.BuiltAt, rec.DurationMS, successInt, rec.Error)
		return err
	})
}

func clearBuildRecordSQLite(root string) error {
	err := withPluginDB(root, false, func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM plugin_build_record`)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// RuntimeSettingRow is one persisted runtime override in plugin.db.
type RuntimeSettingRow struct {
	Key       string
	Value     string
	IsSecret  bool
	Revision  int64
	UpdatedAt string
}

// ReadRuntimeSettings returns all persisted runtime setting overrides and the
// current highest revision for optimistic updates.
func ReadRuntimeSettings(root string) ([]RuntimeSettingRow, int64, error) {
	var out []RuntimeSettingRow
	var maxRev int64
	err := withPluginDB(root, false, func(db *sql.DB) error {
		rows, err := db.Query(`
			SELECT setting_key, setting_value, is_secret, revision, updated_at
			FROM plugin_runtime_settings
			ORDER BY setting_key ASC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r RuntimeSettingRow
			var secInt int
			if err := rows.Scan(&r.Key, &r.Value, &secInt, &r.Revision, &r.UpdatedAt); err != nil {
				return err
			}
			r.IsSecret = secInt != 0
			if r.Revision > maxRev {
				maxRev = r.Revision
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	return out, maxRev, err
}

// SettingUpdate describes one field mutation from the UI or API.
type SettingUpdate struct {
	Value    string `json:"value"`
	Delete   bool   `json:"delete,omitempty"`
	Preserve bool   `json:"preserve,omitempty"` // keep existing secret without echoing it back
	IsSecret bool   `json:"is_secret,omitempty"`
}

// SaveRuntimeSettings applies runtime setting mutations atomically inside plugin.db.
// Editing runtime settings does NOT modify plugin.yaml and does NOT invalidate source_sha256.
func SaveRuntimeSettings(root string, updates map[string]SettingUpdate, expectedRevision int64) (int64, error) {
	var nextRev int64
	err := withPluginDB(root, true, func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		var curRev int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(revision), 0) FROM plugin_runtime_settings`).Scan(&curRev); err != nil {
			return err
		}
		if expectedRevision > 0 && curRev != expectedRevision {
			return ErrSettingRevisionConflict
		}
		nextRev = curRev + 1
		now := time.Now().UTC().Format(time.RFC3339)
		mutated := false

		keys := make([]string, 0, len(updates))
		for k := range updates {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !safeSettingEnvKey(k) {
				return fmt.Errorf("invalid setting key %q", k)
			}
			u := updates[k]
			if u.Preserve {
				continue
			}
			if u.Delete {
				res, err := tx.Exec(`DELETE FROM plugin_runtime_settings WHERE setting_key = ?`, k)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n > 0 {
					mutated = true
				}
				continue
			}
			if strings.ContainsRune(u.Value, '\x00') {
				return fmt.Errorf("setting %q contains NUL byte", k)
			}
			secInt := 0
			if u.IsSecret {
				secInt = 1
			}
			if _, err := tx.Exec(`
				INSERT INTO plugin_runtime_settings (setting_key, setting_value, is_secret, revision, updated_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(setting_key) DO UPDATE SET
					setting_value = excluded.setting_value,
					is_secret = excluded.is_secret,
					revision = excluded.revision,
					updated_at = excluded.updated_at
			`, k, u.Value, secInt, nextRev, now); err != nil {
				return err
			}
			mutated = true
		}
		if !mutated {
			nextRev = curRev
		}
		return tx.Commit()
	})
	return nextRev, err
}

// KVGet reads one plugin-scoped KV entry from plugin.db.
func KVGet(root, key string) ([]byte, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, false, fmt.Errorf("kv: empty key")
	}
	var val []byte
	var found bool
	err := withPluginDB(root, false, func(db *sql.DB) error {
		err := db.QueryRow(`SELECT kv_value FROM plugin_kv WHERE kv_key = ?`, key).Scan(&val)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return val, found, err
}

// KVSet writes one plugin-scoped KV entry to plugin.db with quota enforcement.
func KVSet(root, key string, val []byte) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 256 {
		return fmt.Errorf("kv: invalid key")
	}
	if len(val) > pluginKVMaxValueSize {
		return fmt.Errorf("%w: value exceeds %d bytes", ErrKVQuotaExceeded, pluginKVMaxValueSize)
	}
	return withPluginDB(root, true, func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		var existingSize int
		var exists bool
		err = tx.QueryRow(`SELECT LENGTH(kv_value) FROM plugin_kv WHERE kv_key = ?`, key).Scan(&existingSize)
		if err == nil {
			exists = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		var count int
		var total int64
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(kv_value)), 0) FROM plugin_kv`).Scan(&count, &total); err != nil {
			return err
		}
		if !exists && count >= pluginKVMaxKeys {
			return fmt.Errorf("%w: max %d keys", ErrKVQuotaExceeded, pluginKVMaxKeys)
		}
		nextTotal := total - int64(existingSize) + int64(len(val))
		if nextTotal > pluginKVMaxTotalSize {
			return fmt.Errorf("%w: total exceeds %d bytes", ErrKVQuotaExceeded, pluginKVMaxTotalSize)
		}

		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.Exec(`
			INSERT INTO plugin_kv (kv_key, kv_value, updated_at)
			VALUES (?, ?, ?)
			ON CONFLICT(kv_key) DO UPDATE SET
				kv_value = excluded.kv_value,
				updated_at = excluded.updated_at
		`, key, val, now); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// KVDelete removes one key from plugin.db.
func KVDelete(root, key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("kv: empty key")
	}
	err := withPluginDB(root, false, func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM plugin_kv WHERE kv_key = ?`, key)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// KVList lists keys matching an optional prefix from plugin.db.
func KVList(root, prefix string, limit int) ([]string, error) {
	if limit <= 0 || limit > pluginKVMaxKeys {
		limit = 200
	}
	var out []string
	err := withPluginDB(root, false, func(db *sql.DB) error {
		var rows *sql.Rows
		var err error
		if prefix == "" {
			rows, err = db.Query(`SELECT kv_key FROM plugin_kv ORDER BY kv_key ASC LIMIT ?`, limit)
		} else {
			rows, err = db.Query(`SELECT kv_key FROM plugin_kv WHERE kv_key >= ? AND kv_key < ? ORDER BY kv_key ASC LIMIT ?`, prefix, prefix+"\U0010FFFF", limit)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return out, err
}
