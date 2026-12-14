//go:build windows

package acpagent

import "os/exec"

// terminateProcess kills the agent process tree on Windows.
func terminateProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
