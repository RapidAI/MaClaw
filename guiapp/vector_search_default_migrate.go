package guiapp

import (
	"fmt"
	"log"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/configdb"
)

// migrateVectorSearchDefaultOnce turns vector search back on for existing
// installs whose stored false came from a seeded default or a bulk zero-value
// write rather than an individual toggle. Safe to call multiple times.
//
// A false written on its own after the store's first stamp is treated as an
// explicit user opt-out (configdb.KeySetAfterSeed) and preserved. When the
// stamp cannot be read, the stored value is left untouched and the migration
// stays pending so a read error never widens its reach.
func (a *App) migrateVectorSearchDefaultOnce() {
	if a == nil {
		return
	}
	if cfg := a.PeekConfig(); cfg != nil && cfg.VectorSearchDefaultMigrated {
		return
	}
	storedChoice, err := a.storedVectorSearchChoice()
	if err != nil {
		log.Printf("[migrate] vector search default: %v", err)
		return
	}
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		return corelib.ApplyVectorSearchDefaultMigration(cfg, storedChoice)
	})
	if err != nil {
		log.Printf("[migrate] vector search default: %v", err)
		return
	}
	switch {
	case storedChoice:
		log.Printf("[migrate] vector search default: kept the stored choice (set on its own after the defaults were seeded)")
	case changed:
		log.Printf("[migrate] vector search enabled for existing install (one-time default-on migration)")
	}
}

func (a *App) storedVectorSearchChoice() (bool, error) {
	if a == nil {
		return false, fmt.Errorf("app is nil")
	}
	dbPath, err := a.getConfigDBPath()
	if err != nil {
		return false, err
	}
	return configdb.KeySetAfterSeed(dbPath, "vector_search_enabled")
}
