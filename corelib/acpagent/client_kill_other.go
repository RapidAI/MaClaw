//go:build !windows

package acpagent

import (
	"os/exec"
	"syscall"
)

// terminateProcess kills the agent process group on POSIX.
func terminateProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
