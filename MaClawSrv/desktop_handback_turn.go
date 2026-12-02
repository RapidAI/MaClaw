package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A turn whose message is the person's "done" (the chat's 登录完成，继续, or
// Hub's hand-back text) hands the bot's display back by itself. Before, the
// chat button only sent the message: the takeover stayed open in the
// supervisor, every desktop action yielded with 用户正在接管这个桌面, and
// the person also had to press 交还 on the desktop (papers 2026-10-31 05:5x).
// One click is the hand-back: the first desktop action of such a turn ends
// the takeover, then the bot continues on the same page. The exact protocol
// labels live in corelib/desktop so Hub admission and this executor agree.

var (
	desktopHandBackTurnMu sync.Mutex
	desktopHandBackTurns  = map[string]time.Time{}
)

// desktopPaymentCancelOnTurn turns the person's exact negative checkout
// answer into a host state transition before the model acts. The canonical
// answer is used: a structured choice token means its host-stored label, and
// the pending-question wrapper remains model context, not control input.
func desktopPaymentCancelOnTurn(request agentruntime.TurnRequest, scope agentruntime.Scope) bool {
	content, _ := desktopTurnMessage(request)
	if !desktopPaymentCancelMessage(content) {
		return false
	}
	return desktopCancelPaymentEpisode(scope)
}

// desktopHandBackOnDoneTurn ends an open takeover once per run when the
// turn's message says the person is done. It reports whether it did.
func desktopHandBackOnDoneTurn(ctx context.Context, request agentruntime.TurnRequest, scope agentruntime.Scope) bool {
	if !desktopIsolatedBot(scope) {
		return false
	}
	content, _ := desktopTurnMessage(request)
	returnControl := desktop.IsReturnControlMessage(content)
	needsUser := desktopPaymentNeedsUser(scope)
	// A typed amount confirmation is also the person's hand-back for a
	// payment episode: they may have opened the interactive desktop to check
	// the cashier, then answered the chat instead of pressing 完成，继续.
	if !returnControl && !(needsUser && browser.CheckoutConfirmationMessage(content)) {
		// A turn that reaches the desktop while the episode still awaits
		// the person — and the person is no longer holding the display —
		// is the hand-back even without the protocol label: an auto
		// hand-back resume, a typed note, or a queued replay all land
		// here. This inference applies only to a manual-payment episode;
		// a typed authorization is not evidence that payment happened.
		if desktopPaymentAwaitingManualAction(scope) && desktopBotYield(ctx, scope) == nil {
			desktopMarkPaymentHandBack(scope)
		}
		return false
	}
	key := scope.TenantID + "\x00" + scope.UserID + "\x00" + strings.TrimSpace(scope.RunID)
	if strings.TrimSpace(scope.RunID) == "" {
		key += "\x00" + strings.TrimSpace(scope.SessionID)
	}
	now := time.Now()
	desktopHandBackTurnMu.Lock()
	for k, at := range desktopHandBackTurns {
		if now.Sub(at) > time.Hour {
			delete(desktopHandBackTurns, k)
		}
	}
	if _, done := desktopHandBackTurns[key]; done {
		desktopHandBackTurnMu.Unlock()
		return false
	}
	desktopHandBackTurns[key] = now
	desktopHandBackTurnMu.Unlock()
	if _, err := desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlTakeoverEnd}); err != nil {
		desktopHandBackTurnMu.Lock()
		delete(desktopHandBackTurns, key) // try again on the next action
		desktopHandBackTurnMu.Unlock()
		if returnControl && needsUser && desktopBotYield(ctx, scope) == nil {
			// takeover_end could not reach the display, but the person is
			// not holding it either: the hand-back still happened, and
			// skipping the episode transition here hands the same payment
			// step back on every continuation.
			desktopMarkPaymentHandBack(scope)
		}
		return false
	}
	if returnControl {
		desktopMarkPaymentHandBack(scope)
	}
	return true
}
