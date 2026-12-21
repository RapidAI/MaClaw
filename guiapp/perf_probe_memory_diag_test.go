package guiapp

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMemoryDiagnosticsConfigAndEnv(t *testing.T) {
	prev := IsMemoryDiagnosticsEnabled()
	t.Cleanup(func() { SetMemoryDiagnosticsEnabled(prev) })

	t.Setenv("MACLAW_HEAP_PROFILE", "")
	SetMemoryDiagnosticsEnabled(false)
	if IsMemoryDiagnosticsEnabled() {
		t.Fatal("expected IsMemoryDiagnosticsEnabled() to be false")
	}
	if shouldCollectMemoryDiagnostics() {
		t.Fatal("expected shouldCollectMemoryDiagnostics() to be false when both config and env are off")
	}

	SetMemoryDiagnosticsEnabled(true)
	if !IsMemoryDiagnosticsEnabled() {
		t.Fatal("expected IsMemoryDiagnosticsEnabled() to be true")
	}
	if !shouldCollectMemoryDiagnostics() {
		t.Fatal("expected shouldCollectMemoryDiagnostics() to be true when config is enabled")
	}
	if !perfProbeVerboseEnabled() {
		t.Fatal("expected perfProbeVerboseEnabled() to be true when memory diagnostics is enabled")
	}

	SetMemoryDiagnosticsEnabled(false)
	t.Setenv("MACLAW_HEAP_PROFILE", "1")
	if !shouldCollectMemoryDiagnostics() {
		t.Fatal("expected shouldCollectMemoryDiagnostics() to honor MACLAW_HEAP_PROFILE=1")
	}
}

func TestWriteMemoryDiagnosticsToDir(t *testing.T) {
	dir := t.TempDir()
	// Run twice to verify atomic overwrite leaves no stale temp files behind.
	for i := 0; i < 2; i++ {
		if err := writeMemoryDiagnosticsToDir(dir); err != nil {
			t.Fatalf("writeMemoryDiagnosticsToDir run %d failed: %v", i+1, err)
		}
	}
	for _, name := range []string{"heap.pprof", "goroutine.pprof"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("expected %s to be created: %v", name, err)
		}
		if info.Size() == 0 {
			t.Fatalf("expected %s to be non-empty", name)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected exactly 2 profile files without leftover temp files, got %d", len(entries))
	}
}

func TestGeneralSettingsIncludesMemoryDiagnostics(t *testing.T) {
	keys := settingsTabFieldKeys["general"]
	if !slices.Contains(keys, "memory_diagnostics_enabled") {
		t.Fatalf("expected settingsTabFieldKeys[general] to contain memory_diagnostics_enabled, got %v", keys)
	}
}

func TestPatchConfigFieldsMemoryDiagnostics(t *testing.T) {
	prev := IsMemoryDiagnosticsEnabled()
	t.Cleanup(func() { SetMemoryDiagnosticsEnabled(prev) })

	app := &App{testHomeDir: t.TempDir()}

	cfg, err := app.PatchConfigFields(map[string]any{
		"memory_diagnostics_enabled": true,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(true) failed: %v", err)
	}
	if !cfg.MemoryDiagnosticsEnabled {
		t.Fatal("expected cfg.MemoryDiagnosticsEnabled to be true")
	}
	if !IsMemoryDiagnosticsEnabled() {
		t.Fatal("expected IsMemoryDiagnosticsEnabled() to sync to true after PatchConfigFields")
	}

	tabCfg, err := app.GetSettingsTabConfig("general")
	if err != nil {
		t.Fatalf("GetSettingsTabConfig(general) failed: %v", err)
	}
	if got, ok := tabCfg["memory_diagnostics_enabled"].(bool); !ok || !got {
		t.Fatalf("expected general tab DTO memory_diagnostics_enabled=true, got %#v", tabCfg["memory_diagnostics_enabled"])
	}

	cfg, err = app.PatchConfigFields(map[string]any{
		"memory_diagnostics_enabled": false,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(false) failed: %v", err)
	}
	if cfg.MemoryDiagnosticsEnabled {
		t.Fatal("expected cfg.MemoryDiagnosticsEnabled to be false")
	}
	if IsMemoryDiagnosticsEnabled() {
		t.Fatal("expected IsMemoryDiagnosticsEnabled() to sync to false after PatchConfigFields")
	}

	if _, err := app.PatchConfigFields(map[string]any{
		"memory_diagnostics_enabled": "yes",
	}); err == nil {
		t.Fatal("expected error for non-boolean memory_diagnostics_enabled")
	}
}
