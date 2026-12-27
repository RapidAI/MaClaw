package guiapp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/configdb"
)

func legacyVectorSearchTestApp(t *testing.T) (*App, func(entries map[string]json.RawMessage)) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	jsonPath, err := app.getConfigPath()
	if err != nil {
		t.Fatalf("getConfigPath() error = %v", err)
	}
	dbPath := config.ConfigDBPathForJSON(jsonPath)
	return app, func(entries map[string]json.RawMessage) {
		t.Helper()
		time.Sleep(10 * time.Millisecond)
		if err := configdb.SaveEntries(dbPath, entries); err != nil {
			t.Fatalf("SaveEntries() error = %v", err)
		}
	}
}

func vectorSearchEnabledAfterMigration(t *testing.T, app *App) bool {
	t.Helper()
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !loaded.VectorSearchDefaultMigrated {
		t.Fatal("the migration did not record that it ran")
	}
	return loaded.VectorSearchEnabled
}

func TestMigrateVectorSearchDefaultOnceFlipsBulkZeroedInstallOneTime(t *testing.T) {
	app, seed := legacyVectorSearchTestApp(t)
	seed(map[string]json.RawMessage{"pet_enabled": json.RawMessage(`false`)})
	seed(map[string]json.RawMessage{
		"vector_search_enabled":   json.RawMessage(`false`),
		"check_update_on_startup": json.RawMessage(`false`),
	})

	app.migrateVectorSearchDefaultOnce()
	if !vectorSearchEnabledAfterMigration(t, app) {
		t.Fatal("bulk-zeroed vector_search_enabled should be flipped back to true")
	}

	// A later explicit opt-out must stick.
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.VectorSearchEnabled = false
	}); err != nil {
		t.Fatalf("opt out: %v", err)
	}
	app.migrateVectorSearchDefaultOnce()
	if vectorSearchEnabledAfterMigration(t, app) {
		t.Fatal("a post-migration opt-out must not be re-enabled")
	}
}

func TestMigrateVectorSearchDefaultOnceKeepsExplicitStoredChoice(t *testing.T) {
	app, seed := legacyVectorSearchTestApp(t)
	seed(map[string]json.RawMessage{"pet_enabled": json.RawMessage(`false`)})
	seed(map[string]json.RawMessage{"vector_search_enabled": json.RawMessage(`false`)})

	app.migrateVectorSearchDefaultOnce()
	if vectorSearchEnabledAfterMigration(t, app) {
		t.Fatal("an explicit standalone false choice must be preserved")
	}
}

func TestMigrateVectorSearchDefaultOnceFlipsSeededFalse(t *testing.T) {
	app, seed := legacyVectorSearchTestApp(t)
	seed(map[string]json.RawMessage{
		"vector_search_enabled": json.RawMessage(`false`),
		"pet_enabled":           json.RawMessage(`false`),
	})

	app.migrateVectorSearchDefaultOnce()
	if !vectorSearchEnabledAfterMigration(t, app) {
		t.Fatal("a seeded false should be flipped back to true")
	}
}
