//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"
)

// stdioProcessTree is a no-op outside Windows; Unix children run in their own
// process group (PrepareCommandForTreeKill sets Setpgid) and
// coretool.TerminateCommandTree kills the group.
type stdioProcessTree struct{}

func (t *stdioProcessTree) terminate() {}
func (t *stdioProcessTree) close()     {}

func prepareStdioProcessForStart(cmd *exec.Cmd) {}

func attachStdioProcessTree(cmd *exec.Cmd) (*stdioProcessTree, error) { return nil, nil }

// reapStdioDescendantsOnExit terminates descendants left in the child's
// process group after the direct child exited. The child is started with
// Setpgid, so its pid is also the process-group id: kill(-pid) reaches
// grandchildren that inherited the stdio pipes even though the group leader
// is already gone.
func reapStdioDescendantsOnExit(cmd *exec.Cmd, tree *stdioProcessTree) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
