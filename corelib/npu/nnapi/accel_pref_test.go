package nnapi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadAccelPref(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.gguf")

	// No file: the old behaviour.
	if got := ReadAccelPref(model); got != "" {
		t.Fatalf("ReadAccelPref without a file = %q, want empty", got)
	}
	if !AccelAllowed(model) {
		t.Fatalf("the accelerator must stay allowed without a preference")
	}

	for _, pref := range []string{AccelAuto, AccelCPU, AccelNPU} {
		if err := os.WriteFile(AccelPrefPath(model), []byte(pref+"\n"), 0o644); err != nil {
			t.Fatalf("write preference: %v", err)
		}
		if got := ReadAccelPref(model); got != pref {
			t.Fatalf("ReadAccelPref = %q, want %q", got, pref)
		}
	}

	// Only "cpu" turns the accelerator off.
	if err := os.WriteFile(AccelPrefPath(model), []byte(AccelCPU), 0o644); err != nil {
		t.Fatalf("write preference: %v", err)
	}
	if AccelAllowed(model) {
		t.Fatalf("the accelerator must be off for the cpu preference")
	}

	// Something this build does not know keeps the old behaviour.
	if err := os.WriteFile(AccelPrefPath(model), []byte("quantum"), 0o644); err != nil {
		t.Fatalf("write preference: %v", err)
	}
	if got := ReadAccelPref(model); got != "" {
		t.Fatalf("ReadAccelPref for an unknown preference = %q, want empty", got)
	}
	if !AccelAllowed(model) {
		t.Fatalf("an unknown preference must not turn the accelerator off")
	}
}

func TestReadAccelPrefIgnoresAnEmptyPath(t *testing.T) {
	if got := ReadAccelPref(""); got != "" {
		t.Fatalf("ReadAccelPref without a model = %q, want empty", got)
	}
}
