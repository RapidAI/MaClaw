package main

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDoneMessageEndsTakeoverOncePerRun(t *testing.T) {
	prev := desktopRemoteCtl
	defer func() { desktopRemoteCtl = prev }()
	var ops []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		ops = append(ops, req["op"].(string))
		return map[string]any{"ok": true}, nil
	}
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("u_1", "bot_a"), RunID: "run_hb1"}
	turn := func(text string) agentruntime.TurnRequest {
		return agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: text}}}
	}
	// The chat's 登录完成，继续 sends this text (guiapp BOT_RETURN_TASK).
	done := turn("登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。")
	if !desktopHandBackOnDoneTurn(context.Background(), done, scope) {
		t.Fatal("done message did not hand the display back")
	}
	if desktopHandBackOnDoneTurn(context.Background(), done, scope) {
		t.Fatal("second action of the same run ended the takeover again")
	}
	if len(ops) != 1 || ops[0] != desktop.CtlTakeoverEnd {
		t.Fatalf("ops=%v", ops)
	}
	// An ordinary task does not end a takeover. A label embedded in a larger
	// instruction is still instruction text, not the button event itself.
	scope.RunID = "run_hb2"
	if desktopHandBackOnDoneTurn(context.Background(), turn("去小红书发一篇帖子"), scope) {
		t.Fatal("ordinary message ended the takeover")
	}
	if desktopHandBackOnDoneTurn(context.Background(), turn("完成，继续把标题改短一点"), scope) {
		t.Fatal("embedded return label ended the takeover")
	}
	// Hub's hand-back text counts too.
	if !desktopHandBackOnDoneTurn(context.Background(), turn("我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。"), scope) {
		t.Fatal("hub hand-back text did not hand back")
	}
	// The payment/captcha return control sends its exact label. Those are
	// explicit hand-back events too, not ordinary chat text.
	for _, label := range []string{"验证完成，继续", "完成，继续"} {
		scope.RunID = "run_hb_" + label
		if !desktopHandBackOnDoneTurn(context.Background(), turn(label), scope) {
			t.Fatalf("%s did not hand back", label)
		}
	}
	// The owner's own (shared) desktop has no takeover to end.
	shared := agentruntime.Scope{TenantID: "t", UserID: "u_1", RunID: "run_hb3"}
	if desktopHandBackOnDoneTurn(context.Background(), done, shared) {
		t.Fatal("shared desktop handed back")
	}
}

func TestPaymentConfirmationEndsTakeoverWithoutOpeningVerification(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	var ops []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		ops = append(ops, req["op"].(string))
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_hb_confirm_origin"}
	continuation := origin
	continuation.RunID = "run_hb_confirm"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "确认支付 ¥66"}}}
	if !desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("typed payment confirmation did not hand the display back")
	}
	if len(ops) != 1 || ops[0] != desktop.CtlTakeoverEnd {
		t.Fatalf("ops=%v", ops)
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.ContinuationRun != "" {
		t.Fatalf("payment approval was treated as verification before a commit: %#v", episode)
	}
	if browser.RunHasCheckoutCommit(continuation.RunID) {
		t.Fatal("payment approval marked a commit before the checkout click")
	}
}

func TestStaleAwaitingPaymentEpisodeMarksHandBackWithoutLabel(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		// bot_state reports no yield and no human lease: the person already
		// handed the display back through a path that carries no protocol
		// label (auto hand-back, a typed note, a queued replay).
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_hb_stale_origin"}
	continuation := origin
	continuation.RunID = "run_hb_stale_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "桌面已自动交还给你，继续刚才的任务。"}}}
	if desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("a non-protocol message is not a takeover-end event")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != continuation.RunID {
		t.Fatalf("stale awaiting episode was not moved to verification: %#v", episode)
	}
	if !browser.RunHasCheckoutCommit(continuation.RunID) {
		t.Fatal("verification run did not inherit the checkout commitment")
	}
}

func TestStaleAwaitingPaymentEpisodeStaysWhilePersonHoldsDesktop(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		// The person still holds the display — takeover open AND input two
		// seconds ago: a non-protocol message must not consume the awaited
		// confirmation. (Before handoffs opened takeovers, the takeover flag
		// alone was the holding proof; now every payment handoff opens one,
		// so holding means recent input.)
		return map[string]any{"ok": true, "yield": true, "takeover": true, "human_input_age": float64(2)}, nil
	}
	user := desktop.BotDesktopUser("u_pay", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_hb_held_origin"}
	continuation := origin
	continuation.RunID = "run_hb_held_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "随便看看"}}}
	if desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("a non-protocol message is not a takeover-end event")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentAwaitingUser {
		t.Fatalf("episode moved off awaiting_user while the person still holds the display: %#v", episode)
	}
}

func TestDoneMessageMovesPaymentEpisodeToVerification(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_hb_pay_origin"}
	continuation := origin
	continuation.RunID = "run_hb_pay_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "完成，继续"}}}
	if !desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("payment return label did not hand back")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != continuation.RunID {
		t.Fatalf("payment return did not move the episode to verification: %#v", episode)
	}
	if !browser.RunHasCheckoutCommit(continuation.RunID) {
		t.Fatal("verification run did not inherit the checkout commitment")
	}
}

func TestAuthorizationEpisodeDoesNotInferPaymentFromOrdinaryContinuation(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_authz", "bot_authz")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_authz", RunID: "run_authz_origin"}
	continuation := origin
	continuation.RunID = "run_authz_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopRestartPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "等一下，我先看看"}}}
	if desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("ordinary continuation ended a takeover")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentAwaitingUser || episode.UserStep != desktopPaymentStepAuthorization {
		t.Fatalf("ordinary continuation moved an authorization episode: %#v", episode)
	}
	if browser.RunHasCheckoutCommit(continuation.RunID) {
		t.Fatal("ordinary continuation inherited a payment commit")
	}
}

// A non-protocol continuation that reaches the desktop while the payment
// takeover stands but nobody has touched the display for the yield window
// is the hand-back: the takeover ends and the episode moves to
// verification. Before handoffs opened takeovers the bare yield check
// covered this; with the takeover permanent the input-recency line is what
// remains of it.
func TestIdlePaymentTakeoverHandsBackOnContinuationTurn(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	var ops []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		ops = append(ops, req["op"].(string))
		if req["op"] == desktop.CtlBotState {
			// Takeover open, last human input 40s ago — outside the 20s
			// yield window, so the person is done rather than mid-payment.
			return map[string]any{"ok": true, "yield": true, "takeover": true, "human_input_age": float64(40)}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_hb_idle_origin"}
	continuation := origin
	continuation.RunID = "run_hb_idle_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(continuation.RunID)
		browser.ClearRunCheckoutCommit(continuation.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	turn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "桌面已自动交还给你，继续刚才的任务。"}}}
	if !desktopHandBackOnDoneTurn(context.Background(), turn, continuation) {
		t.Fatal("the idle takeover was not ended for the continuation")
	}
	ended := 0
	for _, op := range ops {
		if op == desktop.CtlTakeoverEnd {
			ended++
		}
	}
	if ended != 1 {
		t.Fatalf("takeover_end fired %d times, ops=%v", ended, ops)
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentVerifying {
		t.Fatalf("episode did not move to verification: %#v", episode)
	}

	// Input inside the yield window keeps the takeover: mid-payment pauses
	// are seconds, and a queued replay must not rip the cashier away.
	user2 := desktop.BotDesktopUser("u_pay2", "bot_pay2")
	origin2 := agentruntime.Scope{TenantID: "t", UserID: user2, InstanceID: "bot_pay2", RunID: "run_hb_busy_origin"}
	cont2 := origin2
	cont2.RunID = "run_hb_busy_cont"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin2.RunID)
		desktopLedgerRunKeys.Delete(cont2.RunID)
		browser.ClearRunCheckoutCommit(cont2.RunID)
	})
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		if req["op"] == desktop.CtlBotState {
			return map[string]any{"ok": true, "yield": true, "takeover": true, "human_input_age": float64(3)}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	desktopBeginPaymentEpisode(origin2)
	if desktopHandBackOnDoneTurn(context.Background(), turn, cont2) {
		t.Fatal("handed back while the person typed three seconds ago")
	}
	if episode, ok := desktopPaymentEpisodeFor(cont2); !ok || episode.State != desktopPaymentAwaitingUser {
		t.Fatalf("episode moved off awaiting_user with the person active: %#v", episode)
	}
}

// The episode transition is the single-flight token across independent
// hand-back paths. Here the inference path wins first (an automatic/typed
// continuation); when the explicit button continuation reaches the desktop
// afterwards it must be dropped as a duplicate: no second takeover_end and
// no second episode migration.
func TestPaymentHandBackSignalsSingleFlightAcrossRuns(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	var ops []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		ops = append(ops, req["op"].(string))
		if req["op"] == desktop.CtlBotState {
			return map[string]any{"ok": true, "yield": true, "takeover": true, "human_input_age": float64(40)}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay_singleflight", "bot_pay")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_sf_origin"}
	inferred := origin
	inferred.RunID = "run_sf_inferred"
	button := origin
	button.RunID = "run_sf_button"
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(origin.RunID)
		desktopLedgerRunKeys.Delete(inferred.RunID)
		desktopLedgerRunKeys.Delete(button.RunID)
		browser.ClearRunCheckoutCommit(inferred.RunID)
		browser.ClearRunCheckoutCommit(button.RunID)
	})
	desktopBeginPaymentEpisode(origin)
	inferredTurn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "桌面已自动交还给你，继续刚才的任务。"}}}
	if !desktopHandBackOnDoneTurn(context.Background(), inferredTurn, inferred) {
		t.Fatal("the first inference hand-back did not win the episode")
	}
	buttonTurn := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "完成，继续"}}}
	if desktopHandBackOnDoneTurn(context.Background(), buttonTurn, button) {
		t.Fatal("the late explicit hand-back was treated as a first-class continuation")
	}
	ends := 0
	for _, op := range ops {
		if op == desktop.CtlTakeoverEnd {
			ends++
		}
	}
	if ends != 1 {
		t.Fatalf("takeover_end fired %d times, ops=%v", ends, ops)
	}
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok || episode.State != desktopPaymentVerifying || episode.ContinuationRun != inferred.RunID {
		t.Fatalf("episode migrated more than once or changed owner: %#v", episode)
	}
}

// A hub pre-claimed episode is already verifying when the winning
// continuation starts. The auto hand-back resume is not a return-control
// message, and Hub deliberately does not end the takeover for it — ending it
// when the person is demonstrably gone is the run's own job. That job must
// not depend on the episode still awaiting the person: after the pre-claim
// it never is, so without the owner clause the verification run bounced off
// 用户正在接管 until the episode died of old age.
func TestVerificationOwnerEndsIdleTakeover(t *testing.T) {
	prev := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prev, oldLedger }()
	var ops []string
	idle := 40.0
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		ops = append(ops, req["op"].(string))
		if req["op"] == desktop.CtlBotState {
			return map[string]any{"ok": true, "yield": true, "takeover": true, "human_input_age": idle}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	user := desktop.BotDesktopUser("u_pay_owner_end", "bot_pay")
	owner := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay", RunID: "run_owner_end"}
	t.Cleanup(func() {
		desktopLedgerRunKeys.Delete(owner.RunID)
		browser.ClearRunCheckoutCommit(owner.RunID)
	})
	desktopStorePaymentEpisode(owner, desktopPaymentEpisode{
		State:           desktopPaymentVerifying,
		UserStep:        desktopPaymentStepManual,
		OriginRunID:     "run_owner_origin",
		ContinuationRun: owner.RunID,
		HandBackClaim:   "handback-bot_pay-1",
		Confirmation:    "desktop hand-back",
	})
	resume := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Message: agentservice.Message{Content: "桌面已自动交还给你（对方一段时间没再操作）。接着做刚才的任务。"}}}
	if !desktopHandBackOnDoneTurn(context.Background(), resume, owner) {
		t.Fatal("the verification owner did not end the idle takeover")
	}
	ends := 0
	for _, op := range ops {
		if op == desktop.CtlTakeoverEnd {
			ends++
		}
	}
	if ends != 1 {
		t.Fatalf("takeover_end fired %d times, ops=%v", ends, ops)
	}

	// Recent input means the person is still at the cashier: the verifier
	// waits instead of ripping the desktop back.
	ops = nil
	idle = 5
	if desktopHandBackOnDoneTurn(context.Background(), resume, owner) {
		t.Fatal("the takeover ended while the person was actively using it")
	}
	for _, op := range ops {
		if op == desktop.CtlTakeoverEnd {
			t.Fatal("takeover_end fired under active input")
		}
	}

	// A different run never owns this verification: it must not end the
	// takeover either.
	ops = nil
	idle = 40
	other := owner
	other.RunID = "run_owner_other"
	if desktopHandBackOnDoneTurn(context.Background(), resume, other) {
		t.Fatal("a non-owner run ended the takeover")
	}
	for _, op := range ops {
		if op == desktop.CtlTakeoverEnd {
			t.Fatal("takeover_end fired from a non-owner run")
		}
	}
}
