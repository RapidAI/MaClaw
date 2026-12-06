//go:build windows

package guiapp

import (
	"os/exec"
	"strings"
	"testing"
)

// assertRevealCommandLine checks that the captured reveal command's Windows
// command line contains want. SysProcAttr.CmdLine exists on Windows only, so
// the field access lives in this platform file: a runtime.GOOS guard inside a
// shared test still fails to COMPILE on Linux (the compiler type-checks the
// expression), which broke verify-agent-architecture.
func assertRevealCommandLine(t *testing.T, cmd *exec.Cmd, want string) {
	t.Helper()
	line := ""
	if cmd.SysProcAttr != nil {
		line = cmd.SysProcAttr.CmdLine
	}
	if !strings.Contains(line, want) {
		t.Fatalf("CmdLine %q does not reveal %q", line, want)
	}
}
