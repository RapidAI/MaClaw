package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKnowledgeCloudSyncSQLiteStateAndLegacyMigration(t *testing.T) {
	dataRoot := t.TempDir()
	// Seed a legacy knowledge_cloud_sync.json file to verify one-time read-only
	// migration into SQLite and archival to .migrated.
	legacyJSON := `{"digest":"sha-legacy","imported":{"src-1":"fp-1"},"updated_at":"2026-12-27T00:00:00Z"}`
	legacyPath := knowledgeCloudSyncStatePath(dataRoot)
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := loadKnowledgeCloudSyncState(dataRoot)
	if loaded.Digest != "sha-legacy" {
		t.Fatalf("migrated digest = %q, want sha-legacy", loaded.Digest)
	}
	if fp, ok := loaded.Imported["src-1"]; !ok || fp != "fp-1" {
		t.Fatalf("migrated imported map = %#v", loaded.Imported)
	}
	// Legacy JSON file should have been archived to .migrated and SQLite DB created.
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy JSON file removed/renamed after migration, err=%v", err)
	}
	if _, err := os.Stat(legacyPath + ".migrated"); err != nil {
		t.Fatalf("expected legacy JSON archived to .migrated: %v", err)
	}
	if _, err := os.Stat(knowledgeCloudSyncDBPath(dataRoot)); err != nil {
		t.Fatalf("expected SQLite state DB created: %v", err)
	}

	// Saving updated state must persist to SQLite only (no .json file created).
	loaded.Digest = "sha-next"
	loaded.Imported["src-2"] = "fp-2"
	saveKnowledgeCloudSyncState(dataRoot, loaded)
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("saveKnowledgeCloudSyncState must not write a .json file")
	}

	reloaded := loadKnowledgeCloudSyncState(dataRoot)
	if reloaded.Digest != "sha-next" || len(reloaded.Imported) != 2 || reloaded.Imported["src-2"] != "fp-2" {
		t.Fatalf("reloaded SQLite state mismatch: %#v", reloaded)
	}

	// Verify empty state clears old rows cleanly.
	saveKnowledgeCloudSyncState(dataRoot, knowledgeCloudSyncState{
		Digest:   "sha-empty",
		Imported: map[string]string{},
	})
	cleared := loadKnowledgeCloudSyncState(dataRoot)
	if cleared.Digest != "sha-empty" || len(cleared.Imported) != 0 {
		t.Fatalf("cleared SQLite state mismatch: %#v", cleared)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "knowledge_cloud_sync.db")); err != nil {
		t.Fatalf("expected knowledge_cloud_sync.db to exist: %v", err)
	}
}
