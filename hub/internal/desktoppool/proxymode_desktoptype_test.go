package desktoppool

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// lastProxyModePush is the body of the last route push the host was told.
func lastProxyModePush(host *proxyModeHost) map[string]any {
	host.mu.Lock()
	defer host.mu.Unlock()
	for i := len(host.calls) - 1; i >= 0; i-- {
		if host.paths[i] == "/v1/desktops/proxy-mode" {
			return host.calls[i]
		}
	}
	return nil
}

// The desktop host routes an Android desktop by its own source IP and gives
// a Linux desktop a proxy entry of its own. It can only do that when it
// knows which kind of screen it is talking about, so the push carries it.
func TestApplyNetworkRouteCarriesTheDesktopKind(t *testing.T) {
	host, srv := newProxyModeHost(t)
	pool := assignedPool(t, srv.URL)
	ctx := context.Background()
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := pool.ApplyNetworkRoute(ctx, "tenant-a", botUser, "direct", "", desktop.BotDesktopTypeAndroidTablet); err != nil {
		t.Fatal(err)
	}
	push := lastProxyModePush(host)
	if push == nil {
		t.Fatal("the desktop host was never told a route")
	}
	if got := push["desktop_type"]; got != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("desktop_type = %v", got)
	}
}

// The account's own desktop is the Linux remote desktop, so its push names
// no kind. An older desktop host ignores the field either way.
func TestApplyNetworkRouteOfAnAccountNamesNoDesktopKind(t *testing.T) {
	host, srv := newProxyModeHost(t)
	pool := assignedPool(t, srv.URL)
	if _, err := pool.ApplyNetworkRoute(context.Background(), "tenant-a", "alice", "direct", "", ""); err != nil {
		t.Fatal(err)
	}
	push := lastProxyModePush(host)
	if push == nil {
		t.Fatal("the desktop host was never told a route")
	}
	got, ok := push["desktop_type"]
	if !ok || got != "" {
		t.Fatalf("desktop_type = %v (%v)", got, ok)
	}
}

// The route the host was told still rides along with the kind: the two
// travel together, so a host that knows the kind also gets the route.
func TestApplyNetworkRouteKeepsTheRouteBesideTheDesktopKind(t *testing.T) {
	host, srv := newProxyModeHost(t)
	pool := assignedPool(t, srv.URL)
	if _, err := pool.ApplyNetworkRoute(context.Background(), "tenant-a", "alice", desktop.RouteDirect, "", desktop.BotDesktopTypeAndroidPhone); err != nil {
		t.Fatal(err)
	}
	push := lastProxyModePush(host)
	if push == nil {
		t.Fatal("the desktop host was never told a route")
	}
	if push["route"] != desktop.RouteDirect || push["mode"] != desktop.RouteDirect {
		t.Fatalf("push = %v", push)
	}
	if push["desktop_type"] != desktop.BotDesktopTypeAndroidPhone {
		t.Fatalf("desktop_type = %v", push["desktop_type"])
	}
}
