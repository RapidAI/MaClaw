package desktopd

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A bot whose screen idle-stopped must still be able to end its takeover.
// The takeover marker lives on the bot's key, not on its picture, so the
// hand-back has to reach the supervisor even when the screen is gone: the
// person hands the desktop back long after the screen went to sleep, and a
// marker that cannot be reached keeps the bot yielding 「用户正在接管」 until
// the takeover ceiling (2026-12-05: the hand-back answered 502 and the bot
// stayed pinned).
func TestCtlTakeoverEndReachesTheSupervisorWithAStoppedBotScreen(t *testing.T) {
	ctlRan := false
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "desktop_supervisor.py display") {
			return `{"display": ":21", "running": false}`, nil
		}
		ctlRan = true
		return `{"ok":true}`, nil
	}}
	user := desktop.BotDesktopUser("alice", "bot_1")

	// A screen op still refuses a stopped screen: it would act on a picture
	// that is not there.
	_, err := svc.Ctl(context.Background(), "tenant", user, "", map[string]any{"op": desktop.CtlScreen})
	if err == nil {
		t.Fatal("a screen op accepted a stopped screen")
	}
	if !strings.Contains(err.Error(), desktopbot.CodeBotScreenClosed) {
		t.Fatalf("screen op error = %v", err)
	}
	if ctlRan {
		t.Fatal("the screen op reached the supervisor")
	}

	// The takeover end must go through.
	out, err := svc.Ctl(context.Background(), "tenant", user, "", map[string]any{"op": desktop.CtlTakeoverEnd})
	if err != nil {
		t.Fatalf("takeover_end on a stopped screen: %v", err)
	}
	if !ctlRan {
		t.Fatal("takeover_end never reached the supervisor")
	}
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("takeover_end answer = %#v", out)
	}

	// The view hold release has the same shape: the owner closes the viewer
	// long after the screen stopped, and the release must not answer 400.
	ctlRan = false
	if _, err := svc.Ctl(context.Background(), "tenant", user, "", map[string]any{"op": desktop.CtlViewRelease}); err != nil {
		t.Fatalf("view_release on a stopped screen: %v", err)
	}
}
