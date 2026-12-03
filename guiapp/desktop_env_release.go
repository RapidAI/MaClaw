// Reconstructed helpers for the desktop-environment service.
//
// The file that originally defined releaseBot, releaseAll and desktopEnvGap
// was an untracked working-tree file on wails3-migration and was lost when
// that branch was merged into main (git stash does not keep untracked files),
// so the guiapp package stopped compiling. These three functions restore the
// call sites in desktop_env_runtime.go and desktop_env_service.go.
// If the original implementation returns, delete this file.
package guiapp

import (
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

// releaseBot frees one bot's occupancy of this computer and forgets the
// interactive session it was holding. The occupancy lock promotes the next
// queued bot on its own.
func (s *desktopEnvService) releaseBot(botID string) (desktopenv.Hold, bool) {
	if s == nil {
		return desktopenv.Hold{}, false
	}
	hold, released := s.lock.Release(botID)
	if released && s.sessions != nil {
		s.sessions.clear()
	}
	return hold, released
}

// releaseAll frees every occupancy of this computer and forgets the attached
// interactive session.
func (s *desktopEnvService) releaseAll() []desktopenv.Hold {
	if s == nil {
		return nil
	}
	holds := s.lock.ReleaseAll()
	if s.sessions != nil {
		s.sessions.clear()
	}
	return holds
}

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
