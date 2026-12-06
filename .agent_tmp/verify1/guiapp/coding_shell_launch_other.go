//go:build !windows

package guiapp

import "os/exec"

func newCodingShellCommand(shellName string, shellArgs []string) *exec.Cmd {
	return exec.Command(shellName, shellArgs...)
}
