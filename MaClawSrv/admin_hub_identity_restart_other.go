//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// desktopHubIdentityScheduleRestart asks systemd to restart this srv after
// the answer is on the wire.
//
// The restart is not what makes the new Hub pairing work: the environment
// is read on every desktop call, so the service already uses the new values.
// It is here for the operator who changed the rest of the environment file
// and wants the service to reload it.
//
// --no-block keeps systemctl from waiting for this process to stop, and the
// detached session keeps the restart alive when this process goes away.
func desktopHubIdentityScheduleRestart(unit string) bool {
	if !desktopHubIdentityValidUnit(unit) {
		return false
	}
	go func() {
		// The response must reach the Hub before the service goes down.
		time.Sleep(2 * time.Second)
		cmd := exec.Command("systemctl", "restart", "--no-block", unit)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		// Run waits for the child, so the process handle is released
		// instead of piling up on every save.
		_ = cmd.Run()
	}()
	return true
}
