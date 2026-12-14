//go:build windows

package acpagent

import (
	"os/exec"
	"syscall"
)

// applySpawnAttributes hides the console window of spawned agent processes.
func applySpawnAttributes(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
