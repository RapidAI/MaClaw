// Reconstructed helpers for the desktop-environment service.
//
// The file that originally defined desktopEnvGap was an untracked working-tree
// file on wails3-migration and was lost when that branch was merged into main
// (git stash does not keep untracked files), so the guiapp package stopped
// compiling. This function restores the call site in desktop_env_service.go.
// releaseBot and releaseAll now live in desktop_env_runtime.go.
// If the original implementation returns, delete this file.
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
	// Nobody has asked for the screen. That is idle, not a missing session.
	return ""
}
