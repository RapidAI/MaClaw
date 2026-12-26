//go:build windows

package desktopd

import (
	"os/exec"
	"strconv"
)

// killHostProcessTree ends a host binary and the children it started.
// adb shell on Windows keeps running after the parent is killed, and that
// leftover still holds the device the next wheel and the frame poll need.
func killHostProcessTree(pid int) error {
	if pid <= 0 {
		return exec.ErrNotFound
	}
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	return cmd.Run()
}
