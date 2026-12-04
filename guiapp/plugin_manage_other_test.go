//go:build !windows

package guiapp

import (
	"os/exec"
	"testing"
)

// assertRevealCommandLine is a no-op off Windows: the reveal command line is
// built by Explorer, which only exists there.
func assertRevealCommandLine(t *testing.T, cmd *exec.Cmd, want string) {
	t.Helper()
}
