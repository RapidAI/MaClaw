package guiapp

import (
	"fmt"
	"log"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/configdb"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
)

// migrateSkillEvolutionDefaultOnce turns skill self-evolution on for installs
// that predate the default-on flip (2026-12-19). Safe to call multiple times.
//
// An install saved before the flip carries the machine-seeded explicit false
// the old defaults wrote on every save, so "absent means on" alone would leave
// every existing install off. ApplySkillEvolutionDefaultMigration flips it one
// time; a user who turns the switch off afterwards keeps that choice.
//
// A false that was written on its own after the defaults were seeded is not a
// leftover default but a choice made before the flip — the settings switch,
// `nlskill evolution disable --persist`, the manage_skill tool — and is kept.
// The config store stamps every write, which is what tells the two apart
// (configdb.KeySetAfterSeed). When the stamp cannot be read the stored value
// is left alone and the migration stays pending: it must not widen its own
// reach on a read error.
//
// Skips while MACLAW_DISABLE_SKILL_EVOLUTION is set: the operator owns the mode
// through the environment and the config is not rewritten under them. The
// migration is not marked complete in that case, and the kill switch still
// overrides whenever it is set.
func (a *App) migrateSkillEvolutionDefaultOnce() {
	if a == nil {
		return
	}
	if cskill.EvolutionEnvDisabled() {
		return
	}
	// After its first start there is nothing left to do. The marker is read
	// from the published snapshot before the store is opened, so a later
	// start does not touch the database for this.
	if cfg := a.PeekConfig(); cfg != nil && cfg.SkillEvolutionDefaultMigrated {
		return
	}
	storedChoice, err := a.storedSkillEvolutionChoice()
	if err != nil {
		log.Printf("[migrate] skill evolution default: %v", err)
		return
	}
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		return corelib.ApplySkillEvolutionDefaultMigration(cfg, storedChoice)
	})
	if err != nil {
		log.Printf("[migrate] skill evolution default: %v", err)
		return
	}
	if changed {
		if cfg, loadErr := a.LoadConfig(); loadErr == nil {
			a.syncEvolutionPipelineFromConfig(cfg)
		}
	}
	switch {
	case storedChoice:
		log.Printf("[migrate] skill evolution default: kept the stored choice (set on its own after the defaults were seeded)")
	case changed:
		log.Printf("[migrate] skill evolution enabled for existing install (one-time default-on migration)")
	}
}

// storedSkillEvolutionChoice reports whether the stored switch was written on
// its own after the defaults were seeded. The stamp is read before the patch:
// the patch itself writes the key when it flips it.
func (a *App) storedSkillEvolutionChoice() (bool, error) {
	if a == nil {
		return false, fmt.Errorf("app is nil")
	}
	dbPath, err := a.getConfigDBPath()
	if err != nil {
		return false, err
	}
	return configdb.KeySetAfterSeed(dbPath, "skill_evolution_enabled")
}
