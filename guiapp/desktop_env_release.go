// Desktop-environment gap helper.
//
// releaseBot/releaseAll were reconstructed here after the wails3 merge lost
// them; the original implementation has since returned to
// desktop_env_runtime.go (with stronger nil-lock guards), so those two
// duplicates were removed. Only desktopEnvGap remains unique to this file.
package guiapp

import (
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

// desktopEnvGap explains in one line why the desktop environment is not fully
// available: the session that is missing, or the policy that limits it.
func desktopEnvGap(policy desktopenv.PlatformPolicy, seated bool, mode string, reason string) string {
	if reason != "" {
		return reason
	}
	if seated {
		return ""
	}
	if policy.Mode() == desktopenv.ModeQueue {
		return "this system keeps one interactive session, so bots take turns"
	}
	switch mode {
	case attachModeQueued:
		return "waiting for an interactive session"
	case attachModeLaunched:
		return "the interactive session is still starting"
	}
	return "no interactive session is attached"
}
