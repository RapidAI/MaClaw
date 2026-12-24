package desktopbot

import (
	"context"
	"sync"
)

// AskUserGuardFunc inspects a non-plan-phase ask_user call before it pauses
// the turn. Returning (refusal, true) rejects the call as a tool error so the
// model can continue immediately without disturbing the user.
type AskUserGuardFunc func(ctx context.Context, tenantID, userID, botID, runID string, args map[string]any) (string, bool)

var (
	askUserGuardMu sync.RWMutex
	askUserGuardFn AskUserGuardFunc
)

// RegisterAskUserGuard installs the host-level ask_user guard callback.
func RegisterAskUserGuard(fn AskUserGuardFunc) {
	askUserGuardMu.Lock()
	askUserGuardFn = fn
	askUserGuardMu.Unlock()
}

// CheckAskUserGuard runs the registered ask_user guard, if any.
func CheckAskUserGuard(ctx context.Context, tenantID, userID, botID, runID string, args map[string]any) (string, bool) {
	askUserGuardMu.RLock()
	fn := askUserGuardFn
	askUserGuardMu.RUnlock()
	if fn == nil {
		return "", false
	}
	return fn(ctx, tenantID, userID, botID, runID, args)
}
