//go:build windows

package main

// desktopHubIdentityScheduleRestart does nothing on Windows: there is no
// systemd unit to restart, and the pairing takes effect without one.
func desktopHubIdentityScheduleRestart(unit string) bool {
	return false
}
