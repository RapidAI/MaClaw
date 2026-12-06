package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The person pressed 交还给 MBot: the reason that asked for a human on this
// computer is over. Until the continuation's own settle, the watch kept
// reporting the old ask, so the panel kept offering the takeover the
// person had just handed back - four minutes of 「请先点「人类接管」」 on
// the 2026-12-05 JD payment.
func TestDesktopHandBackForgetsPaymentAttention(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})
	dUser := desktop.BotDesktopUser("alice", "bot_alice")

	// The payment run paused for the person: hold and attention pinned.
	svc.noteDesktopHeld("tenant-a", dUser, "bot_alice", "turn-payment")
	svc.noteDesktopAttention("tenant-a", dUser, "bot_alice", "payment_confirm")
	if got := svc.DesktopAttention("tenant-a", dUser, "bot_alice"); got != "payment_confirm" {
		t.Fatalf("attention before the hand-back = %q", got)
	}

	if err := svc.HandBackDesktop(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil {
		t.Fatal(err)
	}
	if got := svc.DesktopAttention("tenant-a", dUser, "bot_alice"); got != "" {
		t.Fatalf("payment attention outlived the hand-back: %q", got)
	}
}

// The continuation is the answer to the ask, so the reason that asked for
// a human ends with it - not with the continuation's own settle, four
// minutes later on a JD payment (2026-12-05). Every poll in between read
// the old ask, and the panel kept offering the takeover the person had
// already handed back.
func TestDesktopContinuationPostForgetsPaymentAttention(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})
	dUser := desktop.BotDesktopUser("alice", "bot_alice")

	// The payment run paused for the person: hold and attention pinned.
	svc.noteDesktopHeld("tenant-a", dUser, "bot_alice", "turn-payment")
	svc.noteDesktopAttention("tenant-a", dUser, "bot_alice", "payment_confirm")
	if got := svc.DesktopAttention("tenant-a", dUser, "bot_alice"); got != "payment_confirm" {
		t.Fatalf("attention before the continuation = %q", got)
	}

	// The person answers the ask. Nothing waits for a human on this
	// computer from now on; a continuation that asks again notes its own
	// reason.
	if _, err := svc.AdmitDesktopMessage(WithDesktopContinuation(context.Background()), "tenant-a", "alice", "bot_alice", "我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。", "execute", "turn-cont"); err != nil {
		t.Fatal(err)
	}
	if got := svc.DesktopAttention("tenant-a", dUser, "bot_alice"); got != "" {
		t.Fatalf("payment attention outlived the continuation post: %q", got)
	}
}
