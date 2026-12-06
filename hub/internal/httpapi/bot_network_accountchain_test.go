package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// A bot that follows the account must be told the account's chain. Without
// that, a route the bot had stayed in effect on the desktop host until the
// next desktop session: the person had cleared it and the traffic still
// left the machine by it.
func TestBotNetworkClearedRoutePushesTheAccountChain(t *testing.T) {
	host, srv := newDesktopKindHost(t)
	mem := newDesktopSettingsMem()
	mem.values["tenant:tenant-a:bot_management"] = `{"bots":[
		{"id":"bot_a","name":"a","instance_id":"i","owner_user_id":"alice","desktop_mode":"isolated"}
	]}`
	pool := desktoppool.New(mem, nil)
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, "tenant-a", desktoppool.Server{Name: "h", BaseURL: srv.URL, AccessToken: "tok", Memory: "3g", CPUs: "1.5", ShmSize: "1g"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.SetUserNetwork(ctx, "tenant-a", "alice", desktop.NetworkSetting{Route: desktop.RouteSmart}); err != nil {
		t.Fatal(err)
	}
	svc := botmgmt.NewService(mem)
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-1"},
	}}
	put := PutBotNetworkHandler(pool, svc, authn)
	send := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/bot_a/network", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer machine-token")
		req.Header.Set("X-Machine-ID", "machine-1")
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", "bot_a")
		rec := httptest.NewRecorder()
		put(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
		}
	}
	send(`{"route":"direct"}`)
	push := host.lastPush()
	if push == nil {
		t.Fatal("the desktop host was never told a route")
	}
	if push["route"] != desktop.RouteDirect {
		t.Fatalf("route = %v", push["route"])
	}
	// The bot follows the account again: the host is told that the bot
	// has no route of its own, and the account's chain below it.
	send(`{"route":"default"}`)
	push = host.lastPush()
	if push == nil {
		t.Fatal("the desktop host was never told the account's chain")
	}
	if push["route"] != "" {
		t.Fatalf("route = %v, want no route of its own", push["route"])
	}
	fallbacks, _ := push["fallback_routes"].([]any)
	if len(fallbacks) == 0 {
		t.Fatal("the account's chain was not sent")
	}
	first, _ := fallbacks[0].(map[string]any)
	if first["route"] != desktop.RouteSmart {
		t.Fatalf("first route below = %v, want the account's route %q", first["route"], desktop.RouteSmart)
	}
}
