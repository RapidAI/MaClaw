package computeruse

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A bot asks the person for an authorization it cannot give itself. The
// request names the reason the person reads; the secret never travels
// through the bot.
func TestCtlRequestAsksThePersonForAnAuthorization(t *testing.T) {
	req, err := CtlRequest("request_authorization", map[string]any{
		"reason": "the installer needs an administrator password",
		"title":  "Install the driver",
	}, desktop.Shot{})
	if err != nil {
		t.Fatal(err)
	}
	if req["op"] != desktop.CtlAuthRequired {
		t.Fatalf("op = %v", req["op"])
	}
	if req["reason"] != "the installer needs an administrator password" {
		t.Fatalf("reason = %v", req["reason"])
	}
	if req["title"] != "Install the driver" {
		t.Fatalf("title = %v", req["title"])
	}
}

func TestCtlRequestAuthorizationNeedsAReason(t *testing.T) {
	if _, err := CtlRequest("request_authorization", map[string]any{}, desktop.Shot{}); err == nil {
		t.Fatal("an authorization request without a reason was accepted")
	}
}
