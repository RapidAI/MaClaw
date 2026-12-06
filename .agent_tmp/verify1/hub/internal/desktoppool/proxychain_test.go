package desktoppool

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// fakeRelay stands in for the person's MaClaw machine: it says whether it is
// running and mints the grant the desktop host needs.
type fakeRelay struct {
	available bool
	minted    int
}

func (f *fakeRelay) RelayAvailable(ctx context.Context, tenantID, userID string) bool {
	return f.available
}

func (f *fakeRelay) MintRelayRoute(ctx context.Context, tenantID, userID, botID, botName string) (RelayRoute, error) {
	f.minted++
	return RelayRoute{URL: "https://hub.example/api/v1/desktop-services/relay/connect", Token: "lr_test"}, nil
}

// A desktop whose route is the person's machine falls back to the
// configuration below it while that machine is not running, and the desktop
// host is told the whole chain so it can do the same at connection time.
func TestNetworkChainFallsBackToTheConfigurationBelow(t *testing.T) {
	host, srv := newProxyModeHost(t)
	pool := assignedPool(t, srv.URL)
	relay := &fakeRelay{available: false}
	pool.Relay = relay
	ctx := context.Background()
	if _, err := pool.SetTenantProxyModePolicy(ctx, "tenant-a", ProxyModePolicy{Default: ProxyModeSmart}); err != nil {
		t.Fatal(err)
	}
	view, err := pool.SetUserNetwork(ctx, "tenant-a", "alice", desktop.NetworkSetting{Route: desktop.RouteRelay})
	if err != nil {
		t.Fatal(err)
	}
	// The choice stays; the route in effect is the one below it while the
	// person's machine is not running.
	if view.Route != desktop.RouteRelay {
		t.Fatalf("the choice changed: %+v", view)
	}
	// Mode is the legacy name of the choice, and effective_route is what
	// is in effect: they differ while the person's machine is away.
	if view.EffectiveRoute != ProxyModeSmart || view.Mode != desktop.RouteRelay {
		t.Fatalf("effective route = %+v", view)
	}
	// The desktop host is told the whole chain: the relay route first with
	// its credentials, the configuration below it after it.
	last := host.calls[len(host.calls)-1]
	if last["route"] != desktop.RouteRelay {
		t.Fatalf("push = %v", last)
	}
	if last["relay_token"] != "lr_test" || last["relay_url"] == "" {
		t.Fatalf("relay credentials = %v", last)
	}
	fallbacks, _ := last["fallback_routes"].([]any)
	if len(fallbacks) != 1 {
		t.Fatalf("fallbacks = %v", last["fallback_routes"])
	}
	first, _ := fallbacks[0].(map[string]any)
	if first["route"] != ProxyModeSmart {
		t.Fatalf("fallback = %v", first)
	}
	// While the person's machine is running the relay route is the one in
	// effect.
	relay.available = true
	view, err = pool.ProxyMode(ctx, "tenant-a", "alice")
	if err != nil || view.EffectiveRoute != desktop.RouteRelay {
		t.Fatalf("online view = %+v err=%v", view, err)
	}
}
