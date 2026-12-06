package main

import (
	"context"
	"log"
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

// desktopHandBackIdleTakeover ends a payment takeover the person has
// stopped using: a continuation turn reached the desktop (which only the
// person's own engagement admits) while nobody has touched the display for
// the supervisor's yield window. Twenty seconds mirrors
// BOT_HUMAN_YIELD_SECONDS, the same input-recency line the inference used
// before handoffs opened takeovers; human_input_age -1 means the display
// never saw input at all. A person mid-payment is typing every few seconds,
// so the window does not fire under them; a queued replay racing an active
// cashier is exactly what it keeps out. The episode transition is claimed
// before the display control; if that control fails, this same owner rewinds
// the unused claim so the next action can retry instead of spawning afresh.
func desktopHandBackIdleTakeover(ctx context.Context, scope agentruntime.Scope) bool {
	req := map[string]any{"op": desktop.CtlBotState}
	if _, bot := desktop.SplitDesktopUser(scope.UserID); bot != "" {
		req["srv_bot"] = bot
	}
	if scope.RunID != "" {
		req["srv_run"] = scope.RunID
	}
	out, err := desktopCtlCall(ctx, scope, "", req)
	if err != nil {
		return false
	}
	if takeover, _ := out["takeover"].(bool); !takeover {
		return false
	}
	age := -1.0
	if v, ok := out["human_input_age"].(float64); ok {
		age = v
	}
	if age >= 0 && age < 20 {
		return false // someone touched the display inside the yield window
	}
	if !desktopMarkPaymentHandBack(scope) {
		return false
	}
	if _, err := desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlTakeoverEnd}); err != nil {
		desktopRewindPaymentHandBack(scope)
		return false
	}
	return true
}

// desktopPaymentHandBackClaimToken is the immutable fan-in claim carried by
// a hub continuation. client_message_id is the same key MaClawSrv already
// uses for run replay; the explicit metadata alias keeps the payment meaning
// visible even if a future transport changes generic key folding.
func desktopPaymentHandBackClaimToken(meta map[string]string) string {
	if meta == nil {
		return ""
	}
	if claim := strings.TrimSpace(meta["payment_handback_claim"]); claim != "" {
		return claim
	}
	return strings.TrimSpace(meta["client_message_id"])
}

// desktopReleasePaymentHandoffScene best-effort ends the protective takeover
// and drops the handoff wait once the payment episode no longer needs the
// person. The takeover and the banner exist for the episode; the episode is
// their lifecycle authority. A point-in-time end through the hand-back
// control chain is fragile, so the episode transitions re-assert it here —
// and the keepalive reconciler re-asserts it again — instead of the display
// reading "still waiting for you" after everything is logically done (JD
// bot2 2026-12-05: episode closed 03:42, banner and dedupe confusion ran to
// 03:52+). A person still typing is protected by the input lease, which is
// the actual evidence of hands on the desktop.
func desktopReleasePaymentHandoffScene(scope agentruntime.Scope) {
	clearDesktopHandoffWait(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
	if !desktopIsolatedBot(scope) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlTakeoverEnd}); err != nil {
			log.Printf("[desktop] payment handoff scene release: takeover_end failed run=%s err=%v", scope.RunID, err)
		}
	}()
}

// desktopHandBackOnDoneTurn ends an open takeover once per run when the
// turn's message says the person is done. It reports whether it did.
func desktopHandBackOnDoneTurn(ctx context.Context, request agentruntime.TurnRequest, scope agentruntime.Scope) bool {
	if !desktopIsolatedBot(scope) {
		return false
	}
	content, meta := desktopTurnMessage(request)
	desktopAdoptPaymentHandBackClaim(scope, desktopPaymentHandBackClaimToken(meta))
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
		// Awaiting-manual is the inference transition, but the verification
		// owner needs this branch too: a hub pre-claim moves the episode to
		// verifying before the continuation starts, so the gate would never
		// open again — while ending the idle takeover is exactly what the
		// winning run must do before it can read the cashier. The owner is
		// also the recovery path for a mid-verification grab the person walks
		// away from; a non-owner run still gets nothing here.
		if desktopPaymentAwaitingManualAction(scope) || desktopPaymentVerificationOpen(scope) {
			if desktopBotYield(ctx, scope) == nil {
				desktopMarkPaymentHandBack(scope)
			} else if desktopHandBackIdleTakeover(ctx, scope) {
				// 2026-12-04: every reasoned handoff now opens a supervisor
				// takeover, so the plain yield check above is almost always
				// blocked here — the takeover itself is what yields. Left
				// alone every desktop action of this continuation would
				// bounce off 用户正在接管 until the payment ceiling expired,
				// locking the bot out of the exact verification the person
				// came back for. The discriminator the yield check really
				// stood for is recent input, not the takeover's existence.
				return true
			}
		}
		return false
	}
	if returnControl && desktopPaymentEpisodeActive(scope) && !desktopMarkPaymentHandBack(scope) {
		// Another hand-back path already owns this payment episode's
		// verification. This signal is a duplicate, not merely a repeated
		// action inside one run: do not end the takeover again or let this
		// continuation act as a second verifier.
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
