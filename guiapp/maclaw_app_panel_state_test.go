package guiapp

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaclawAppsPanelStatePersistsInDataSQLite(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	state := `{"orderedIds":["pdf-translate"],"customApps":[{"id":"pdf-translate","name":"PDF翻译工具"}]}`
	if err := app.SaveMaclawAppsPanelState(state); err != nil {
		t.Fatalf("SaveMaclawAppsPanelState() error = %v", err)
	}
	if got, err := app.LoadMaclawAppsPanelState(); err != nil || !strings.Contains(got, `"PDF翻译工具"`) || !strings.Contains(got, `"pdf-translate"`) {
		t.Fatalf("LoadMaclawAppsPanelState() = %q, %v; want persisted JSON", got, err)
	}
	path := app.maclawAppsPanelStateDBPath()
	if !strings.HasSuffix(path, filepath.Join("data", "apps_panel.db")) {
		t.Fatalf("database path = %q, want data/apps_panel.db", path)
	}
}

func TestMaclawAppsPanelStateReturnsEmptyForNewDatabase(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	got, err := app.LoadMaclawAppsPanelState()
	if err != nil {
		t.Fatalf("LoadMaclawAppsPanelState() error = %v", err)
	}
	if got != "" {
		t.Fatalf("LoadMaclawAppsPanelState() = %q, want empty state", got)
	}
}

func TestMaclawAppsPanelStateCanonicalizesJSONObject(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveMaclawAppsPanelState(` { "z" : 1, "a" : { "enabled" : true } } `); err != nil {
		t.Fatalf("SaveMaclawAppsPanelState() error = %v", err)
	}
	got, err := app.LoadMaclawAppsPanelState()
	if err != nil {
		t.Fatalf("LoadMaclawAppsPanelState() error = %v", err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("persisted state %q is not JSON: %v", got, err)
	}
	if string(decoded["z"]) != "1" || string(decoded["a"]) != `{"enabled":true}` {
		t.Fatalf("persisted state = %q, want canonical object fields", got)
	}
}

func TestMaclawAppsPanelStateRejectsNonObjectJSON(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	for _, state := range []string{"", "[]", `"value"`, "not-json"} {
		if err := app.SaveMaclawAppsPanelState(state); err == nil {
			t.Fatalf("SaveMaclawAppsPanelState(%q) error = nil, want validation error", state)
		}
	}
}

func TestMaclawAppsPanelStateStoresRelationalRowsAndQueriesSectionOnDemand(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	state := `{"orderedIds":["a","b"],"pinnedIds":["a"],"customApps":[{"id":"x","name":"Demo","enabled":true,"order":2}]}`
	if err := app.SaveMaclawAppsPanelState(state); err != nil {
		t.Fatalf("SaveMaclawAppsPanelState() error = %v", err)
	}
	// Verify on-demand section query returns only the requested section.
	section, err := app.LoadMaclawAppsPanelSection("orderedIds")
	if err != nil {
		t.Fatalf("LoadMaclawAppsPanelSection() error = %v", err)
	}
	if section != `["a","b"]` {
		t.Fatalf("LoadMaclawAppsPanelSection(orderedIds) = %q, want [\"a\",\"b\"]", section)
	}
	// Verify legacy JSON blob table is not used and relational rows exist.
	db, err := openMaclawAppsPanelStateDB(app.maclawAppsPanelStateDBPath())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	var legacyCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='apps_panel_state'`).Scan(&legacyCount); err != nil {
		t.Fatalf("check legacy table: %v", err)
	}
	if legacyCount != 0 {
		t.Fatalf("legacy apps_panel_state blob table should not exist, got %d", legacyCount)
	}
	var fieldCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM apps_panel_fields WHERE section = 'customApps'`).Scan(&fieldCount); err != nil {
		t.Fatalf("count relational fields: %v", err)
	}
	if fieldCount < 4 {
		t.Fatalf("expected >=4 relational rows for customApps, got %d", fieldCount)
	}
}

func TestMaclawAppsPanelStateMigratesLegacyJSONBlobTable(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dbPath := app.maclawAppsPanelStateDBPath()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE apps_panel_state (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		state_json TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`); err != nil {
		legacyDB.Close()
		t.Fatalf("create legacy table: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO apps_panel_state (id, state_json, updated_at) VALUES (1, ?, '2026-01-01T00:00:00Z')`,
		`{"orderedIds":["legacy-app"],"pinnedIds":["legacy-app"]}`); err != nil {
		legacyDB.Close()
		t.Fatalf("insert legacy row: %v", err)
	}
	legacyDB.Close()

	got, err := app.LoadMaclawAppsPanelState()
	if err != nil {
		t.Fatalf("LoadMaclawAppsPanelState() after legacy migration error = %v", err)
	}
	if !strings.Contains(got, `"legacy-app"`) {
		t.Fatalf("migrated state = %q, want legacy-app", got)
	}
	section, err := app.LoadMaclawAppsPanelSection("pinnedIds")
	if err != nil || section != `["legacy-app"]` {
		t.Fatalf("LoadMaclawAppsPanelSection(pinnedIds) = %q, %v; want [\"legacy-app\"]", section, err)
	}
}
