package agentservice

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreSkillDirFromArchivePreservesOriginalOnCorruptArchive(t *testing.T) {
	parent := t.TempDir()
	skillDir := filepath.Join(parent, "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origFile := filepath.Join(skillDir, "skill.yaml")
	if err := os.WriteFile(origFile, []byte("name: demo-skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := restoreSkillDirFromArchive(skillDir, []byte("not-a-valid-zip")); err == nil {
		t.Fatal("expected error for corrupt archive")
	}
	got, err := os.ReadFile(origFile)
	if err != nil {
		t.Fatalf("original file lost after failed restore: %v", err)
	}
	if string(got) != "name: demo-skill\n" {
		t.Fatalf("unexpected original content: %q", string(got))
	}
}

func TestRestoreSkillDirFromArchiveReplacesContentsAtomically(t *testing.T) {
	parent := t.TempDir()
	srcDir := filepath.Join(parent, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "skill.yaml"), []byte("name: restored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive, err := zipDirectoryBytes(srcDir)
	if err != nil {
		t.Fatal(err)
	}

	targetDir := filepath.Join(parent, "target")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "stale.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := restoreSkillDirFromArchive(targetDir, archive); err != nil {
		t.Fatalf("restoreSkillDirFromArchive: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(targetDir, "skill.yaml"))
	if err != nil {
		t.Fatalf("restored skill.yaml missing: %v", err)
	}
	if string(got) != "name: restored\n" {
		t.Fatalf("unexpected restored content: %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(targetDir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected stale.txt removed after restore, got err=%v", err)
	}
}

func TestBoundSkillCallSurfaceReplaceNilParametersDoesNotPanic(t *testing.T) {
	surface := newBoundSkillCallSurface()
	surface.replace(map[string]boundSkillAdapter{
		"invoke_skill_test": {
			Binding:    SkillBinding{StableID: "s1", Name: "demo"},
			Parameters: nil,
		},
	})
	adapter, ok := surface.adapter("invoke_skill_test")
	if !ok {
		t.Fatal("expected adapter to be stored")
	}
	if adapter.Parameters != nil {
		t.Fatalf("expected nil parameters, got %#v", adapter.Parameters)
	}
}
