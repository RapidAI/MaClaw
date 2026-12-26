package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// The Apps panel contains user-owned state (custom apps, ordering, pins and
// visibility). Keep it in the MaClaw data directory so it survives WebView
// profile changes and can be included in the normal data backup.
//
// Storage is normalized into typed relational rows (apps_panel_meta +
// apps_panel_fields indexed by top-level section) rather than a single
// state_json blob row, enabling incremental diff writes and on-demand
// section-level SQL queries.
const maxMaclawAppsPanelStateBytes = 10 << 20

const (
	appsPanelMetaInitializedKey    = "initialized"
	appsPanelMetaUpdatedAtKey      = "updated_at"
	appsPanelMetaLegacyMigratedKey = "legacy_migrated"
)

const appsPanelRelationalSchema = `
CREATE TABLE IF NOT EXISTS apps_panel_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS apps_panel_fields (
	section TEXT NOT NULL,
	field_path TEXT PRIMARY KEY,
	value_type TEXT NOT NULL,
	value_text TEXT,
	value_number REAL,
	value_bool INTEGER
);
CREATE INDEX IF NOT EXISTS idx_apps_panel_fields_section ON apps_panel_fields(section);
`

var (
	maclawAppsPanelStateMu           sync.Mutex
	maclawAppsPanelStateDB           *sql.DB
	maclawAppsPanelStateDBPathCached string
)

func closeMaclawAppsPanelStateDBLocked() {
	if maclawAppsPanelStateDB != nil {
		_ = maclawAppsPanelStateDB.Close()
		maclawAppsPanelStateDB = nil
		maclawAppsPanelStateDBPathCached = ""
	}
}

func closeMaclawAppsPanelStateDB() {
	maclawAppsPanelStateMu.Lock()
	closeMaclawAppsPanelStateDBLocked()
	maclawAppsPanelStateMu.Unlock()
}

func acquireMaclawAppsPanelStateDBLocked(dbPath string) (*sql.DB, func(), error) {
	if testing.Testing() {
		db, err := openMaclawAppsPanelStateDB(dbPath)
		if err != nil {
			return nil, nil, err
		}
		db.SetMaxIdleConns(0)
		return db, func() { _ = db.Close() }, nil
	}
	if maclawAppsPanelStateDB != nil && maclawAppsPanelStateDBPathCached == dbPath {
		return maclawAppsPanelStateDB, func() {}, nil
	}
	closeMaclawAppsPanelStateDBLocked()
	db, err := openMaclawAppsPanelStateDB(dbPath)
	if err != nil {
		return nil, nil, err
	}
	maclawAppsPanelStateDB = db
	maclawAppsPanelStateDBPathCached = dbPath
	return db, func() {}, nil
}

func (a *App) maclawAppsPanelStateDBPath() string {
	return filepath.Join(a.GetDataDir(), "apps_panel.db")
}

func openMaclawAppsPanelStateDB(dbPath string) (*sql.DB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("apps panel database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create apps panel database directory: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("open apps panel database: %w", err)
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA busy_timeout=5000", "PRAGMA foreign_keys=ON"} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure apps panel database: %w", err)
		}
	}
	if _, err := db.Exec(appsPanelRelationalSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create apps panel relational tables: %w", err)
	}
	if err := migrateLegacyMaclawAppsPanelState(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate legacy apps panel state: %w", err)
	}
	return db, nil
}

func appsPanelSectionFromPath(fieldPath string) string {
	segs, err := parseSQLiteValueFieldPath(fieldPath)
	if err != nil || len(segs) == 0 || segs[0].isArray {
		return ""
	}
	return segs[0].key
}

func migrateLegacyMaclawAppsPanelState(db *sql.DB) error {
	var migrated string
	err := db.QueryRow(`SELECT value FROM apps_panel_meta WHERE key = ?`, appsPanelMetaLegacyMigratedKey).Scan(&migrated)
	if err == nil && migrated == "1" {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	var legacyTableCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='apps_panel_state'`).Scan(&legacyTableCount); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if legacyTableCount == 0 {
		_, err := db.Exec(`INSERT INTO apps_panel_meta (key, value, updated_at) VALUES (?, '1', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			appsPanelMetaLegacyMigratedKey, now)
		return err
	}

	var legacyJSON, legacyUpdatedAt string
	err = db.QueryRow(`SELECT state_json, updated_at FROM apps_panel_state WHERE id = 1`).Scan(&legacyJSON, &legacyUpdatedAt)
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err == nil && strings.TrimSpace(legacyJSON) != "" {
		var obj map[string]interface{}
		if unmarshalErr := json.Unmarshal([]byte(legacyJSON), &obj); unmarshalErr == nil && obj != nil {
			if strings.TrimSpace(legacyUpdatedAt) == "" {
				legacyUpdatedAt = now
			}
			if writeErr := writeAppsPanelObjectTx(tx, obj, legacyUpdatedAt); writeErr != nil {
				return writeErr
			}
		}
	}
	if _, err := tx.Exec(`DROP TABLE IF EXISTS apps_panel_state`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO apps_panel_meta (key, value, updated_at) VALUES (?, '1', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		appsPanelMetaLegacyMigratedKey, now); err != nil {
		return err
	}
	return tx.Commit()
}

func writeAppsPanelObjectTx(tx *sql.Tx, state map[string]interface{}, updatedAt string) error {
	fields, err := flattenSQLiteValueFields(state)
	if err != nil {
		return fmt.Errorf("flatten apps panel state: %w", err)
	}
	desired := make(map[string]sqliteValueField, len(fields))
	for _, f := range fields {
		if f.Path == "" {
			// Empty root object "{}" produces a single empty-path marker; initialized=1
			// already distinguishes empty object from absent state.
			continue
		}
		desired[f.Path] = f
	}

	existing := make(map[string]sqliteValueField)
	rows, err := tx.Query(`SELECT field_path, value_type, value_text, value_number, value_bool FROM apps_panel_fields`)
	if err != nil {
		return fmt.Errorf("read existing apps panel fields: %w", err)
	}
	for rows.Next() {
		var f sqliteValueField
		var textVal sql.NullString
		var numVal sql.NullFloat64
		var boolVal sql.NullInt64
		if scanErr := rows.Scan(&f.Path, &f.Kind, &textVal, &numVal, &boolVal); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		if textVal.Valid {
			f.Text = textVal.String
		}
		if numVal.Valid {
			f.Number = numVal.Float64
		}
		if boolVal.Valid {
			f.Bool = boolVal.Int64 != 0
		}
		existing[f.Path] = f
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	// Delete removed paths only.
	var delStmt *sql.Stmt
	for path := range existing {
		if _, keep := desired[path]; !keep {
			if delStmt == nil {
				var prepErr error
				delStmt, prepErr = tx.Prepare(`DELETE FROM apps_panel_fields WHERE field_path = ?`)
				if prepErr != nil {
					return fmt.Errorf("prepare delete apps panel field: %w", prepErr)
				}
				defer delStmt.Close()
			}
			if _, err := delStmt.Exec(path); err != nil {
				return fmt.Errorf("delete removed apps panel field: %w", err)
			}
		}
	}

	// Upsert added or modified paths only.
	var upsertStmt *sql.Stmt
	for path, f := range desired {
		if prev, ok := existing[path]; ok && prev == f {
			continue
		}
		if upsertStmt == nil {
			var prepErr error
			upsertStmt, prepErr = tx.Prepare(`INSERT INTO apps_panel_fields (section, field_path, value_type, value_text, value_number, value_bool)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(field_path) DO UPDATE SET
					section = excluded.section,
					value_type = excluded.value_type,
					value_text = excluded.value_text,
					value_number = excluded.value_number,
					value_bool = excluded.value_bool`)
			if prepErr != nil {
				return fmt.Errorf("prepare upsert apps panel field: %w", prepErr)
			}
			defer upsertStmt.Close()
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
		section := appsPanelSectionFromPath(f.Path)
		if _, err := upsertStmt.Exec(section, f.Path, f.Kind, textArg, numArg, boolArg); err != nil {
			return fmt.Errorf("upsert apps panel field: %w", err)
		}
	}

	for _, kv := range [][2]string{
		{appsPanelMetaInitializedKey, "1"},
		{appsPanelMetaUpdatedAtKey, updatedAt},
	} {
		if _, err := tx.Exec(`INSERT INTO apps_panel_meta (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			kv[0], kv[1], updatedAt); err != nil {
			return fmt.Errorf("update apps panel meta %s: %w", kv[0], err)
		}
	}
	return nil
}

func scanAppsPanelFields(rows *sql.Rows) ([]sqliteValueField, error) {
	fields := make([]sqliteValueField, 0)
	for rows.Next() {
		var f sqliteValueField
		var textVal sql.NullString
		var numVal sql.NullFloat64
		var boolVal sql.NullInt64
		if err := rows.Scan(&f.Path, &f.Kind, &textVal, &numVal, &boolVal); err != nil {
			return nil, err
		}
		if textVal.Valid {
			f.Text = textVal.String
		}
		if numVal.Valid {
			f.Number = numVal.Float64
		}
		if boolVal.Valid {
			f.Bool = boolVal.Int64 != 0
		}
		fields = append(fields, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return fields, nil
}

// LoadMaclawAppsPanelSection loads a single top-level section (e.g.
// "orderedIds", "customApps") on demand from SQLite without reading or
// decoding unrelated sections of the panel state.
func (a *App) LoadMaclawAppsPanelSection(section string) (string, error) {
	section = strings.TrimSpace(section)
	if section == "" {
		return "", fmt.Errorf("apps panel section is required")
	}
	maclawAppsPanelStateMu.Lock()
	defer maclawAppsPanelStateMu.Unlock()
	db, releaseDB, err := acquireMaclawAppsPanelStateDBLocked(a.maclawAppsPanelStateDBPath())
	if err != nil {
		return "", err
	}
	defer releaseDB()

	rows, err := db.Query(`SELECT field_path, value_type, value_text, value_number, value_bool FROM apps_panel_fields WHERE section = ? ORDER BY field_path`, section)
	if err != nil {
		return "", fmt.Errorf("read apps panel section %s: %w", section, err)
	}
	fields, scanErr := scanAppsPanelFields(rows)
	_ = rows.Close()
	if scanErr != nil {
		return "", fmt.Errorf("scan apps panel section %s: %w", section, scanErr)
	}
	if len(fields) == 0 {
		return "", nil
	}
	root, err := unflattenSQLiteValueFields(fields)
	if err != nil {
		return "", fmt.Errorf("decode apps panel section %s: %w", section, err)
	}
	val, ok := root[section]
	if !ok {
		return "", nil
	}
	encoded, err := json.Marshal(val)
	if err != nil {
		return "", fmt.Errorf("encode apps panel section %s: %w", section, err)
	}
	return string(encoded), nil
}

// LoadMaclawAppsPanelState returns the persisted Apps-panel JSON object, or an
// empty string when no state has been saved yet.
func (a *App) LoadMaclawAppsPanelState() (string, error) {
	maclawAppsPanelStateMu.Lock()
	defer maclawAppsPanelStateMu.Unlock()
	db, releaseDB, err := acquireMaclawAppsPanelStateDBLocked(a.maclawAppsPanelStateDBPath())
	if err != nil {
		return "", err
	}
	defer releaseDB()

	var initialized string
	err = db.QueryRow(`SELECT value FROM apps_panel_meta WHERE key = ?`, appsPanelMetaInitializedKey).Scan(&initialized)
	if err == sql.ErrNoRows || initialized != "1" {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read apps panel meta: %w", err)
	}

	rows, err := db.Query(`SELECT field_path, value_type, value_text, value_number, value_bool FROM apps_panel_fields ORDER BY field_path`)
	if err != nil {
		return "", fmt.Errorf("read apps panel fields: %w", err)
	}
	fields, scanErr := scanAppsPanelFields(rows)
	_ = rows.Close()
	if scanErr != nil {
		return "", fmt.Errorf("scan apps panel fields: %w", scanErr)
	}
	root, err := unflattenSQLiteValueFields(fields)
	if err != nil {
		return "", fmt.Errorf("decode apps panel fields: %w", err)
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return "", fmt.Errorf("encode apps panel state: %w", err)
	}
	return string(encoded), nil
}

// SaveMaclawAppsPanelState writes the frontend's panel state atomically into
// normalized relational rows in the app data SQLite database. The value must
// be a JSON object, never an arbitrary JSON scalar or array.
func (a *App) SaveMaclawAppsPanelState(stateJSON string) error {
	stateJSON = strings.TrimSpace(stateJSON)
	if stateJSON == "" {
		return fmt.Errorf("apps panel state is required")
	}
	if len(stateJSON) > maxMaclawAppsPanelStateBytes {
		return fmt.Errorf("apps panel state exceeds %d bytes", maxMaclawAppsPanelStateBytes)
	}
	var state map[string]interface{}
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil || state == nil {
		return fmt.Errorf("apps panel state must be a JSON object")
	}

	maclawAppsPanelStateMu.Lock()
	defer maclawAppsPanelStateMu.Unlock()
	db, releaseDB, err := acquireMaclawAppsPanelStateDBLocked(a.maclawAppsPanelStateDBPath())
	if err != nil {
		return err
	}
	defer releaseDB()

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin apps panel state save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := writeAppsPanelObjectTx(tx, state, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit apps panel state: %w", err)
	}
	return nil
}
