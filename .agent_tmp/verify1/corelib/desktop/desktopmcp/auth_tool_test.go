package desktopmcp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The bot reaches the person through one control request. The op and the
// reason have to arrive on the desktop, and the answer the desktop sends
// back has to reach the bot.
func TestDesktopRequestAuthorizationReachesTheDesktop(t *testing.T) {
	f := &fakeBackend{}
	_, srv := newTestServer(f)
	result := callTool(t, srv.URL, "control-token", "desktop_request_authorization", map[string]any{
		"reason": "the installer needs an administrator password",
		"title":  "Install the driver",
	})
	// The server reads the desktop state first, so the authorization is the
	// request that carries the op.
	var auth map[string]any
	for _, request := range f.ctl {
		if request["op"] == desktop.CtlAuthRequired {
			auth = request
		}
	}
	if auth == nil {
		t.Fatalf("the authorization never reached the desktop: %+v", f.ctl)
	}
	if auth["reason"] != "the installer needs an administrator password" {
		t.Fatalf("reason = %v", auth["reason"])
	}
	if !strings.Contains(contentText(result), "ok") {
		t.Fatalf("the answer did not reach the bot: %s", contentText(result))
	}
}

// A read-only token may not ask the person for anything.
func TestDesktopRequestAuthorizationNeedsTheControlScope(t *testing.T) {
	f := &fakeBackend{}
	_, srv := newTestServer(f)
	out := rpc(t, srv.URL, "read-token", "tools/call", map[string]any{
		"name":      "desktop_request_authorization",
		"arguments": map[string]any{"reason": "needs an administrator password"},
	})
	if errText, _ := out["error"].(map[string]any); errText != nil {
		if message, _ := errText["message"].(string); !strings.Contains(message, "control") {
			t.Fatalf("error = %v", errText)
		}
	} else if len(f.ctl) != 0 {
		t.Fatalf("a read-only token asked the person: %+v", f.ctl)
	}
}
