//go:build !windows

package desktopd

import (
	"os"
	"syscall"
)

// killHostProcessTree ends a host binary. On Unix the process group is not
// set here: Command does not start a new group, so Kill on the parent is
// the process the caller started. A child that detached is the same leak
// on every platform; the Windows tree kill is the one adb shell needs.
func killHostProcessTree(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGKILL)
}
