package maclawpath

import (
	"path/filepath"
	"testing"
)

func TestDerivedDirsUseEffectiveBaseDir(t *testing.T) {
	oldBase := BaseDir()
	base := t.TempDir()
	SetBaseDir(base)
	t.Cleanup(func() { SetBaseDir(oldBase) })

	if got := DataDir(); got != filepath.Join(base, "data") {
		t.Fatalf("DataDir() = %q, want %q", got, filepath.Join(base, "data"))
	}
	if got := LogsDir(); got != filepath.Join(base, "logs") {
		t.Fatalf("LogsDir() = %q, want %q", got, filepath.Join(base, "logs"))
	}
	if got := SkillsDir(); got != filepath.Join(base, "data", "skills") {
		t.Fatalf("SkillsDir() = %q, want %q", got, filepath.Join(base, "data", "skills"))
	}
	if got := RuntimeDir(); got != filepath.Join(base, "data", "runtimes") {
		t.Fatalf("RuntimeDir() = %q, want %q", got, filepath.Join(base, "data", "runtimes"))
	}
	if got := AppOutputsDir(); got != filepath.Join(base, "data", "app-outputs") {
		t.Fatalf("AppOutputsDir() = %q, want %q", got, filepath.Join(base, "data", "app-outputs"))
	}
	if got := TempDir(); got != filepath.Join(base, "temp") {
		t.Fatalf("TempDir() = %q, want %q", got, filepath.Join(base, "temp"))
	}
	if got := TempSubDir("ppt-import-preview"); got != filepath.Join(base, "temp", "ppt-import-preview") {
		t.Fatalf("TempSubDir() = %q, want %q", got, filepath.Join(base, "temp", "ppt-import-preview"))
	}
	if got := TempSubDir("../escape/dir"); got != filepath.Join(base, "temp", "escape-dir") {
		t.Fatalf("TempSubDir(traversal) = %q, want %q", got, filepath.Join(base, "temp", "escape-dir"))
	}
	if got := TempSubDir("///"); got != filepath.Join(base, "temp") {
		t.Fatalf("TempSubDir(empty-after-sanitize) = %q, want %q", got, filepath.Join(base, "temp"))
	}
}
