package botmgmt

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A bot whose own screen is gone must still let the person hand the
// desktop back. Returning the supervisor's BOT_SCREEN_CLOSED error kept
// Hub's keyboard pin on that bot: every hand-back answered 502, and the
// watch kept reporting "the person has the keyboard" for good
// (2026-12-05, Bot 3: its desktop container was never up).
func TestHandBackReleasesTheKeyboardWhenTheBotScreenIsClosed(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})
	dUser := desktop.BotDesktopUser("alice", "bot_alice")

	counter, ok := svc.Desktop.(*desktopCounter)
	if !ok {
		t.Fatalf("desktop fake = %T", svc.Desktop)
	}
	counter.ctlErr = errors.New("docker service request failed: status 400: invalid desktop request: BOT_SCREEN_CLOSED: this bot's desktop is not open yet")

	// The payment run paused for the person: the keyboard pin is on.
	svc.noteDesktopHeld("tenant-a", dUser, "bot_alice", "turn-payment")
	svc.noteDesktopAttention("tenant-a", dUser, "bot_alice", "payment_confirm")
	if !svc.desktopKeyboardForBot("tenant-a", dUser, "bot_alice") {
		t.Fatal("the person did not hold the keyboard before the hand-back")
	}

	if err := svc.HandBackDesktop(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil {
		t.Fatalf("a closed screen failed the hand-back: %v", err)
	}
	if svc.desktopKeyboardForBot("tenant-a", dUser, "bot_alice") {
		t.Fatal("the keyboard pin outlived the hand-back")
	}
	if got := svc.DesktopAttention("tenant-a", dUser, "bot_alice"); got != "" {
		t.Fatalf("attention outlived the hand-back: %q", got)
	}
}

// Only the closed screen is tolerated. A desktop service that is broken in
// any other way still fails the hand-back, and the pin stays where it is.
func TestHandBackStillFailsWhenTheDesktopServiceIsBroken(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})
	dUser := desktop.BotDesktopUser("alice", "bot_alice")

	counter, ok := svc.Desktop.(*desktopCounter)
	if !ok {
		t.Fatalf("desktop fake = %T", svc.Desktop)
	}
	counter.ctlErr = errors.New("node is offline")

	svc.noteDesktopHeld("tenant-a", dUser, "bot_alice", "turn-payment")
	if err := svc.HandBackDesktop(context.Background(), "tenant-a", "alice", "bot_alice"); err == nil {
		t.Fatal("a broken desktop service must still fail the hand-back")
	}
	if !svc.desktopKeyboardForBot("tenant-a", dUser, "bot_alice") {
		t.Fatal("the pin was dropped even though the hand-back failed")
	}
}
