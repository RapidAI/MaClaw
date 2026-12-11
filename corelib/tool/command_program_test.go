package tool

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

// Command resolves the program the way a new logon shell would: a program
// that is not on the process PATH but is on the logon Path still starts.
func TestCommandStartsTheResolvedProgram(t *testing.T) {
	dir := t.TempDir()
	path := writeProgram(t, dir, "maclaw-mcp-command")
	prev := resolveCommandProgram
	resolveCommandProgram = func(name string) (string, string) {
		if name == "maclaw-mcp-command" {
			return path, dir
		}
		return name, ""
	}
	t.Cleanup(func() { resolveCommandProgram = prev })

	cmd := Command("maclaw-mcp-command")
	if cmd.Path != path {
		t.Fatalf("command path = %q, want %q", cmd.Path, path)
	}
	if cmd.Err != nil {
		t.Fatalf("command error = %v, want none", cmd.Err)
	}
}

// A clean hit keeps the bare name, so exec.Command keeps its own resolution.
func TestCommandKeepsTheBareNameForACleanHit(t *testing.T) {
	prev := resolveCommandProgram
	resolveCommandProgram = func(name string) (string, string) { return name, "" }
	t.Cleanup(func() { resolveCommandProgram = prev })

	cmd := Command("maclaw-mcp-bare")
	if cmd.Path != "maclaw-mcp-bare" {
		t.Fatalf("command path = %q, want the bare name", cmd.Path)
	}
}

// An unsafe miss becomes a not-found error before the process is created.
// A file planted at the stand-in path is never run.
func TestCommandReportsNotFoundForAnUnsafeMiss(t *testing.T) {
	standIn := filepath.Join(t.TempDir(), missingProgramDirName, "maclaw-mcp-missing")
	prev := resolveCommandProgram
	resolveCommandProgram = func(name string) (string, string) { return standIn, "" }
	t.Cleanup(func() { resolveCommandProgram = prev })

	cmd := Command("maclaw-mcp-missing")
	if cmd.Err == nil {
		t.Fatal("command error = nil, want not found")
	}
	if !errors.Is(cmd.Err, exec.ErrNotFound) {
		t.Fatalf("command error = %v, want not found", cmd.Err)
	}
}
