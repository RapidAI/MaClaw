package corelib

import (
	"encoding/json"
	"testing"
)

// Self-evolution is default-on since 2026-12-19: a missing field is the
// default, and only an explicit false is an opt-out. Do not flip this back to
// opt-in — the settings toggle persists an explicit false when the operator
// turns the switch off, so upgrading installs keep that choice.
func TestIsSkillEvolutionEnabled_DefaultEnabled(t *testing.T) {
	var cfg AppConfig
	if !cfg.IsSkillEvolutionEnabled() {
		t.Fatal("nil SkillEvolutionEnabled should default to true")
	}
	cfg.SetSkillEvolutionEnabled(false)
	if cfg.IsSkillEvolutionEnabled() {
		t.Fatal("expected false after SetSkillEvolutionEnabled(false)")
	}
	cfg.SetSkillEvolutionEnabled(true)
	if !cfg.IsSkillEvolutionEnabled() {
		t.Fatal("expected true after SetSkillEvolutionEnabled(true)")
	}
}

// AppConfigDefaults seeds an explicit value, and an explicit false survives a
// load: the seed must not override a stored opt-out.
func TestSkillEvolutionDefaultSeedAndOptOutRoundTrip(t *testing.T) {
	if !AppConfigDefaults().IsSkillEvolutionEnabled() {
		t.Fatal("AppConfigDefaults should enable skill evolution")
	}
	// The migration marker is deliberately not seeded: UnmarshalJSON applies
	// defaults to absent keys, and a true seed would mark every legacy install
	// as already migrated.
	if AppConfigDefaults().SkillEvolutionDefaultMigrated {
		t.Fatal("AppConfigDefaults must not seed SkillEvolutionDefaultMigrated")
	}

	var optedOut AppConfig
	if err := json.Unmarshal([]byte(`{"skill_evolution_enabled":false}`), &optedOut); err != nil {
		t.Fatal(err)
	}
	if optedOut.IsSkillEvolutionEnabled() {
		t.Fatal("a stored explicit false must survive a load")
	}
	if optedOut.SkillEvolutionDefaultMigrated {
		t.Fatal("an absent migration marker must load as not migrated")
	}

	var untouched AppConfig
	if err := json.Unmarshal([]byte(`{}`), &untouched); err != nil {
		t.Fatal(err)
	}
	if !untouched.IsSkillEvolutionEnabled() {
		t.Fatal("an absent key must load as the default-on policy")
	}
	// Remote publication is a separate switch and stays opt-in.
	if untouched.IsSkillAutoUploadEnabled() {
		t.Fatal("skill_auto_upload_enabled must stay opt-in")
	}
}

// An install saved before the flip carries the machine-seeded false that the
// old defaults wrote on every save. The migration turns it on once and
// records that it ran.
func TestApplySkillEvolutionDefaultMigration_FlipsTheSeededDefault(t *testing.T) {
	cfg := AppConfig{}
	cfg.SetSkillEvolutionEnabled(false)
	if !ApplySkillEvolutionDefaultMigration(&cfg, false) {
		t.Fatal("first migration should change the config")
	}
	if !cfg.IsSkillEvolutionEnabled() {
		t.Fatal("migration should turn skill evolution on")
	}
	if !cfg.SkillEvolutionDefaultMigrated {
		t.Fatal("migration should set the migrated marker")
	}

	// A later opt-out is the user's choice and must stick.
	cfg.SetSkillEvolutionEnabled(false)
	if ApplySkillEvolutionDefaultMigration(&cfg, false) {
		t.Fatal("a migrated install must not be migrated again")
	}
	if cfg.IsSkillEvolutionEnabled() {
		t.Fatal("a post-migration opt-out must be kept")
	}
}

// A stored false that was set on its own after the defaults were seeded is a
// choice somebody made before the flip (the settings switch, the TUI's
// --persist, the manage_skill tool). The migration records that it ran and
// leaves that choice alone; an absent key holds no stored choice and is on.
func TestApplySkillEvolutionDefaultMigration_KeepsAStoredChoice(t *testing.T) {
	cfg := AppConfig{}
	cfg.SetSkillEvolutionEnabled(false)
	if !ApplySkillEvolutionDefaultMigration(&cfg, true) {
		t.Fatal("the migration should still record that it ran")
	}
	if cfg.IsSkillEvolutionEnabled() {
		t.Fatal("a stored choice must not be re-enabled by the default migration")
	}
	if !cfg.SkillEvolutionDefaultMigrated {
		t.Fatal("the migration should set the migrated marker")
	}

	absent := AppConfig{}
	if !ApplySkillEvolutionDefaultMigration(&absent, true) || !absent.IsSkillEvolutionEnabled() {
		t.Fatal("an absent key is the default-on policy")
	}
}

func TestApplySkillEvolutionDefaultMigration_Nil(t *testing.T) {
	if ApplySkillEvolutionDefaultMigration(nil, false) {
		t.Fatal("nil config must be a no-op")
	}
}

func TestApplySkillEvolutionDefaultMigration_MarksAnEnabledInstall(t *testing.T) {
	// A fresh install is already on: the migration only records that it ran,
	// so the switch is not rewritten on every start.
	cfg := AppConfigDefaults()
	if !ApplySkillEvolutionDefaultMigration(&cfg, true) {
		t.Fatal("an unmarked install should be marked")
	}
	if !cfg.IsSkillEvolutionEnabled() || !cfg.SkillEvolutionDefaultMigrated {
		t.Fatalf("enabled=%v migrated=%v, want both true", cfg.IsSkillEvolutionEnabled(), cfg.SkillEvolutionDefaultMigrated)
	}
}
