package rdpd

import "testing"

func TestDesktopControlGateHumanPreemptsMBot(t *testing.T) {
	g := NewDesktopControlGate()

	// Observer cannot inject input.
	if res := g.AuthorizeInput(RoleObserver, "obs-1", false); res.Allowed || res.Code != "PERMISSION_DENIED" {
		t.Fatalf("observer must be denied: %+v", res)
	}
	// MBot without input permission cannot inject.
	if res := g.AuthorizeInput(RoleMBotAgent, "bot-1", false); res.Allowed || res.Code != "PERMISSION_DENIED" {
		t.Fatalf("read-only mbot must be denied: %+v", res)
	}
	// MBot with input permission succeeds while no human owns takeover.
	if res := g.AuthorizeInput(RoleMBotAgent, "bot-1", true); !res.Allowed {
		t.Fatalf("mbot should be allowed when idle: %+v", res)
	}
	// Human takeover preempts MBot.
	if res := g.AcquireHumanTakeover("human-1", true); !res.Allowed {
		t.Fatalf("human takeover should succeed: %+v", res)
	}
	if res := g.AuthorizeInput(RoleMBotAgent, "bot-1", true); res.Allowed || res.Code != "LEASE_HELD_BY_HUMAN" {
		t.Fatalf("mbot must be paused while human holds takeover: %+v", res)
	}
	// A second human cannot steal takeover silently.
	if res := g.AuthorizeInput(RoleHumanTakeover, "human-2", true); res.Allowed || res.Code != "LEASE_HELD_BY_HUMAN" {
		t.Fatalf("second human must be blocked: %+v", res)
	}
	// Once human releases, MBot resumes cleanly.
	g.ReleaseHumanTakeover("human-1")
	if res := g.AuthorizeInput(RoleMBotAgent, "bot-1", true); !res.Allowed {
		t.Fatalf("mbot should resume after human release: %+v", res)
	}
}
