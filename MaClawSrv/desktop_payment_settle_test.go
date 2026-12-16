package main

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Settling a verification run as unverified is a terminal episode state, so
// the protective payment handoff scene must end with it. Leaving the takeover
// standing blocked the next turn's first action (JD bot2 run_138 -> run_e93).
func TestPaymentSettleUnverifiedReleasesHandoffScene(t *testing.T) {
	prevCtl := desktopRemoteCtl
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	defer func() { desktopRemoteCtl, desktopLedgerDir = prevCtl, oldLedger }()

	ctlOps := make(chan string, 4)
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, req map[string]any) (map[string]any, error) {
		if op, _ := req["op"].(string); op != "" {
			select {
			case ctlOps <- op:
			default:
			}
		}
		return map[string]any{"ok": true}, nil
	}

	user := desktop.BotDesktopUser("u_pay_settle", "bot_pay_settle")
	origin := agentruntime.Scope{TenantID: "t", UserID: user, InstanceID: "bot_pay_settle", RunID: "run_pay_settle_origin"}
	continuation := origin
	continuation.RunID = "run_pay_settle_cont"
	desktopRunFor(continuation).scope = continuation
	handoffKey := desktopHandoffKey(continuation.TenantID, continuation.UserID, continuation.InstanceID)
	t.Cleanup(func() {
		clearDesktopHandoffWait(handoffKey)
		desktopTrajRuns.Delete(desktopTrajRunKey(continuation))
		for _, run := range []string{origin.RunID, continuation.RunID} {
			desktopLedgerRunKeys.Delete(run)
			browser.ClearRunCheckoutCommit(run)
		}
	})

	desktopBeginPaymentEpisode(origin)
	if !desktopMarkPaymentHandBack(continuation) {
		t.Fatal("hand-back did not move the episode to verifying")
	}
	desktopHandoffWaiting.Store(handoffKey, time.Now())
	desktopHandoffWaitReason.Store(handoffKey, "payment_confirm")

	if _, settled := desktopPaymentEpisodeSettleRun(continuation.RunID); !settled {
		t.Fatal("verification episode did not settle as unverified")
	}
	episode, ok := desktopPaymentEpisodeFor(continuation)
	if !ok || episode.State != desktopPaymentUnverified {
		t.Fatalf("episode not settled unverified: %#v", episode)
	}
	if _, still := desktopHandoffWaiting.Load(handoffKey); still {
		t.Fatal("handoff wait survived the terminal settlement")
	}
	select {
	case op := <-ctlOps:
		if op != desktop.CtlTakeoverEnd {
			t.Fatalf("unexpected ctl op %q", op)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("terminal settlement did not end the takeover")
	}
}
