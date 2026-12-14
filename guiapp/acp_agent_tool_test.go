package guiapp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestACPAgentWorkingDirWithinRejectsEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(filepath.Dir(workspace), "outside")
	if _, err := acpAgentWorkingDirWithin(map[string]interface{}{"working_dir": outside}, workspace); err == nil {
		t.Fatal("a working_dir outside the workspace must be refused")
	}
	if _, err := acpAgentWorkingDirWithin(map[string]interface{}{"working_dir": "../.."}, workspace); err == nil {
		t.Fatal("a relative escape must be refused")
	}
}

func TestACPAgentWorkingDirWithinAcceptsSubdirectory(t *testing.T) {
	workspace := t.TempDir()
	resolved, err := acpAgentWorkingDirWithin(map[string]interface{}{"working_dir": "pkg/sub"}, workspace)
	if err != nil {
		t.Fatalf("acpAgentWorkingDirWithin: %v", err)
	}
	if resolved != filepath.Join(workspace, "pkg", "sub") {
		t.Fatalf("resolved = %q", resolved)
	}
}

func TestACPAgentWorkingDirWithinDefaultsToWorkspace(t *testing.T) {
	workspace := t.TempDir()
	resolved, err := acpAgentWorkingDirWithin(nil, workspace)
	if err != nil {
		t.Fatalf("acpAgentWorkingDirWithin: %v", err)
	}
	if resolved != workspace {
		t.Fatalf("resolved = %q, want %q", resolved, workspace)
	}
}

func TestACPAgentTimeoutArgAcceptsNumbersAndStrings(t *testing.T) {
	if got := acpAgentTimeoutArg(map[string]interface{}{"timeout": float64(120)}); got != 120 {
		t.Fatalf("timeout = %d, want 120", got)
	}
	if got := acpAgentTimeoutArg(map[string]interface{}{"timeout": "300"}); got != 300 {
		t.Fatalf("timeout = %d, want 300", got)
	}
	if got := acpAgentTimeoutArg(map[string]interface{}{"timeout": "not-a-number"}); got != 0 {
		t.Fatalf("timeout = %d, want 0", got)
	}
	if got := acpAgentTimeoutArg(nil); got != 0 {
		t.Fatalf("timeout = %d, want 0", got)
	}
}

func TestToolACPAgentWithoutAppDoesNotPanic(t *testing.T) {
	handler := &IMMessageHandler{}
	out := handler.toolACPAgent(context.Background(), map[string]interface{}{"task": "do it"}, nil)
	if !strings.Contains(out, "ACP") {
		t.Fatalf("out = %q, want the not-configured message", out)
	}
}
