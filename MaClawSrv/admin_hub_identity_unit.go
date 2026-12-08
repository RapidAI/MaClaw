package main

import (
	"regexp"
	"strings"
)

// serviceSystemdUnitName is the shape a systemd unit name must have before
// it is handed to systemctl. The name can come from the environment, so it
// is checked rather than trusted.
var serviceSystemdUnitName = regexp.MustCompile(`^[A-Za-z0-9_.@-]+\.service$`)

// desktopHubIdentityValidUnit reports whether a unit name may be restarted.
func desktopHubIdentityValidUnit(unit string) bool {
	return serviceSystemdUnitName.MatchString(strings.TrimSpace(unit))
}
