package guiapp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/configdb"
)

// legacyEvolutionTestApp is an install whose config store was written before
// the default-on flip. Each call to seed is one earlier transaction, the way
// the store itself writes: only changed keys, one stamp per transaction.
func legacyEvolutionTestApp(t *testing.T) (*App, func(entries map[string]json.RawMessage)) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "")
	app := &App{testHomeDir: tmpHome}
	jsonPath, err := app.getConfigPath()
	if err != nil {
		t.Fatalf("getConfigPath() error = %v", err)
	}
	dbPath := config.ConfigDBPathForJSON(jsonPath)
	return app, func(entries map[string]json.RawMessage) {
		t.Helper()
		// One stamp per transaction: two writes inside one clock tick would
		// look like one bulk write.
		time.Sleep(10 * time.Millisecond)
		if err := configdb.SaveEntries(dbPath, entries); err != nil {
			t.Fatalf("SaveEntries() error = %v", err)
		}
	}
}

// evolutionEnabled loads the config and insists that the migration ran.
func evolutionEnabled(t *testing.T, app *App) bool {
	t.Helper()
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !loaded.SkillEvolutionDefaultMigrated {
		t.Fatal("the migration did not record that it ran")
	}
	return loaded.IsSkillEvolutionEnabled()
}

// An install saved before the default-on flip carries the machine-seeded
// explicit false. The one-time migration turns the switch on and records that
// it ran, so a later opt-out is never undone.
func TestMigrateSkillEvolutionDefaultOnceFlipsALegacyInstallOneTime(t *testing.T) {
	app, seed := legacyEvolutionTestApp(t)
	// The old defaults seeded the switch together with the store.
	seed(map[string]json.RawMessage{
		"skill_evolution_enabled": json.RawMessage(`false`),
		"pet_enabled":             json.RawMessage(`false`),
	})

	app.migrateSkillEvolutionDefaultOnce()
	if !evolutionEnabled(t, app) {
		t.Fatal("legacy install should be migrated onto the default-on policy")
	}

	// The user turns it off afterwards: that choice must stick.
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.SetSkillEvolutionEnabled(false)
	}); err != nil {
		t.Fatalf("opt out: %v", err)
	}
	app.migrateSkillEvolutionDefaultOnce()
	if evolutionEnabled(t, app) {
		t.Fatal("a post-migration opt-out must not be re-enabled")
	}
}

// A false written on its own after the defaults were seeded is a choice made
// before the flip: the settings switch, nlskill evolution disable --persist,
// the manage_skill tool. The migration records that it ran and keeps it.
func TestMigrateSkillEvolutionDefaultOnceKeepsAStoredChoice(t *testing.T) {
	app, seed := legacyEvolutionTestApp(t)
	seed(map[string]json.RawMessage{"pet_enabled": json.RawMessage(`false`)})
	seed(map[string]json.RawMessage{"skill_evolution_enabled": json.RawMessage(`false`)})

	app.migrateSkillEvolutionDefaultOnce()
	if evolutionEnabled(t, app) {
		t.Fatal("a stored choice must not be re-enabled by the default migration")
	}
}

// A false that a later version seeded together with its other new fields
// moved in a bulk write. It is still a default, and it is flipped.
func TestMigrateSkillEvolutionDefaultOnceFlipsADefaultSeededByALaterVersion(t *testing.T) {
	app, seed := legacyEvolutionTestApp(t)
	seed(map[string]json.RawMessage{"pet_enabled": json.RawMessage(`false`)})
	seed(map[string]json.RawMessage{
		"skill_evolution_enabled": json.RawMessage(`false`),
		"language":                json.RawMessage(`"en"`),
	})

	app.migrateSkillEvolutionDefaultOnce()
	if !evolutionEnabled(t, app) {
		t.Fatal("a bulk-seeded default should be migrated onto the default-on policy")
	}
}

// The kill switch is the operator's own mode: the config is not rewritten
// under it, and the migration stays pending for a later start.
func TestMigrateSkillEvolutionDefaultOnceSkipsUnderTheKillSwitch(t *testing.T) {
	app, seed := legacyEvolutionTestApp(t)
	seed(map[string]json.RawMessage{
		"skill_evolution_enabled": json.RawMessage(`false`),
		"pet_enabled":             json.RawMessage(`false`),
	})
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "1")

	app.migrateSkillEvolutionDefaultOnce()
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if loaded.IsSkillEvolutionEnabled() || loaded.SkillEvolutionDefaultMigrated {
		t.Fatalf("kill-switched migration rewrote the config: enabled=%v migrated=%v",
			loaded.IsSkillEvolutionEnabled(), loaded.SkillEvolutionDefaultMigrated)
	}
}
