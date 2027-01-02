package rdpd

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestResolveMonitorAndVirtualCoords(t *testing.T) {
	mons := []mrdp.Monitor{
		{ID: "0", Name: `\\.\DISPLAY1`, X: 0, Y: 0, Width: 3840, Height: 2160, Primary: true},
		{ID: "1", Name: `\\.\DISPLAY2`, X: -1440, Y: 0, Width: 1440, Height: 2560, Primary: false},
	}
	m0, ok := ResolveMonitor(mons, "")
	if !ok || m0.ID != "0" {
		t.Fatalf("empty displayID -> %+v, want ID=0", m0)
	}
	m1, ok := ResolveMonitor(mons, "1")
	if !ok || m1.ID != "1" || m1.Height != 2560 {
		t.Fatalf("displayID=1 -> %+v, want portrait monitor 1", m1)
	}
	// Virtual desktop spans X=[-1440..3840] (W=5280), Y=[0..2560] (H=2560).
	// Top-left of portrait monitor 1 (-1440, 0) maps to virtual (0, 0).
	ax, ay := MonitorNormToVirtualAbs(m1, 0, 0, -1440, 0, 5280, 2560)
	if ax != 0 || ay != 0 {
		t.Fatalf("monitor 1 (0,0) -> (%d,%d), want (0,0)", ax, ay)
	}
	// Bottom-right of primary monitor 0 (3839, 2159) maps to X=65535.
	ax2, _ := MonitorNormToVirtualAbs(m0, 1, 1, -1440, 0, 5280, 2560)
	if ax2 != 65535 {
		t.Fatalf("monitor 0 right edge -> %d, want 65535", ax2)
	}
}

func TestControlGateMultiMonitorRefCount(t *testing.T) {
	g := NewDesktopControlGate()
	if !g.AcquireHumanTakeover("grant-1", true).Allowed {
		t.Fatal("mon0 acquire failed")
	}
	if !g.AcquireHumanTakeover("grant-1", true).Allowed {
		t.Fatal("mon1 acquire failed")
	}
	// Closing secondary monitor must keep primary monitor's lease active (blocking MBot).
	g.ReleaseHumanTakeover("grant-1")
	if g.AuthorizeInput(RoleMBotAgent, "mbot", true).Allowed {
		t.Fatal("MBot should remain paused while primary monitor stream is open")
	}
	if !g.AuthorizeInput(RoleHumanTakeover, "grant-1", true).Allowed {
		t.Fatal("primary monitor should still be authorized")
	}
	// Closing primary monitor releases the lease so MBot resumes.
	g.ReleaseHumanTakeover("grant-1")
	if !g.AuthorizeInput(RoleMBotAgent, "mbot", true).Allowed {
		t.Fatal("MBot should resume after all human monitor streams close")
	}
}
