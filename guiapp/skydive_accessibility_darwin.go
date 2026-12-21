//go:build darwin

package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
)

func init() {
	// Definitive "not trusted" refuses the arm; every inconclusive outcome
	// (python3 or pyobjc missing, probe error) lets it through — in those
	// environments the input sidecar fails loudly at dispatch time, so a
	// wrong refusal here would block a session that could still observe and
	// answer read-only. The probe runs live on every arm rather than reading
	// the warmup cache: the cache predates permissions the operator may have
	// granted since startup, and a stale "not trusted" would refuse a
	// now-granted app until restart. The screen-recording half of the probe
	// is owned by the foreground probe in SkydiveArm (its failure carries
	// the darwin guidance).
	skydiveAccessibilityTrusted = func() bool {
		perms := accessibility.ProbeDesktopPermissions()
		if msg, _ := perms["error"].(string); strings.TrimSpace(msg) != "" {
			return true
		}
		trusted, _ := perms["accessibility_trusted"].(bool)
		return trusted
	}
}
