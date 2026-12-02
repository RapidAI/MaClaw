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
		// The person still holds the display: a non-protocol message must
		// not consume the awaited confirmation.
		return map[string]any{"ok": true, "yield": true, "takeover": true}, nil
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
