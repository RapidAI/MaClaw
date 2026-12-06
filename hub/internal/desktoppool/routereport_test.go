package desktoppool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// routeReportHost is a desktop host that answers the route push with the
// given answer. Every other call gets a plain desktop answer.
func routeReportHost(t *testing.T, answer string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/desktops" {
			_, _ = w.Write([]byte(`{"container":"c","status":"running"}`))
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The desktop host says whether it could apply the route. A route for a bot
// that leaves the machine with the account is not applied, and the GUI has
// to be told so.
func TestApplyNetworkRouteReportsWhatTheHostAnswered(t *testing.T) {
	srv := routeReportHost(t, `{"applied":false,"reason":"shared_container"}`)
	pool := assignedPool(t, srv.URL)
	botUser := "alice" + desktop.BotUserSep + "bot1"
	report, err := pool.ApplyNetworkRoute(context.Background(), "tenant-a", botUser, "direct", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied || report.Reason != "shared_container" {
		t.Fatalf("report = %+v", report)
	}
	// The answer is kept, so a later read can tell a route of its own from
	// one that follows the account.
	stored, ok := pool.RouteReportOf("tenant-a", botUser)
	if !ok || stored != report {
		t.Fatalf("stored report = %+v %v", stored, ok)
	}
	// Another desktop keeps its own answer.
	if _, ok := pool.RouteReportOf("tenant-a", "alice"); ok {
		t.Fatal("the account's desktop reported a route it was never told")
	}
}

// An older desktop host says nothing about whether it applied the route. It
// always took the route it was given, so it is taken at its word.
func TestApplyNetworkRouteTakesAnOlderHostAtItsWord(t *testing.T) {
	srv := routeReportHost(t, `{"mode":"direct","changed":true}`)
	pool := assignedPool(t, srv.URL)
	report, err := pool.ApplyNetworkRoute(context.Background(), "tenant-a", "alice", "direct", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !report.Applied || report.Reason != "" {
		t.Fatalf("report = %+v", report)
	}
}

// The chain of a bot carries the account route below the bot's own route:
// the desktop falls back to it when the route above it cannot be served.
func TestRouteChainOfABotCarriesTheAccountRouteBelow(t *testing.T) {
	_, srv := newProxyModeHost(t)
	pool := assignedPool(t, srv.URL)
	ctx := context.Background()
	if _, err := pool.SetUserNetwork(ctx, "tenant-a", "alice", desktop.NetworkSetting{Route: desktop.RouteDirect}); err != nil {
		t.Fatal(err)
	}
	chain := pool.RouteChain(ctx, "tenant-a", "alice"+desktop.BotUserSep+"bot1", desktop.RouteRelay, "")
	if len(chain) < 2 {
		t.Fatalf("chain = %+v", chain)
	}
	if chain[0].Route != desktop.RouteRelay {
		t.Fatalf("first route = %+v", chain[0])
	}
	if chain[1].Route != desktop.RouteDirect {
		t.Fatalf("the account route is missing below it: %+v", chain)
	}
}

// A tenant default that changes reaches the desktop of an account the
// pool can name. The account follows the new default right away, and the
// answer says how many desktops were told.
func TestTenantDefaultChangeIsToldToTheDesktopOfANamedAccount(t *testing.T) {
	host, srv := newProxyModeHost(t)
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, "tenant-a", Server{Name: "h", BaseURL: srv.URL, AccessToken: "tok", Memory: "3g", CPUs: "1.5", ShmSize: "1g"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", Assignment{Scope: ScopeUser, TargetID: "alice", ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	policy, err := pool.SetTenantProxyModePolicy(ctx, "tenant-a", ProxyModePolicy{Default: desktop.RouteDirect})
	if err != nil {
		t.Fatal(err)
	}
	if policy.Reapplied != 1 {
		t.Fatalf("policy = %+v", policy)
	}
	last := host.calls[len(host.calls)-1]
	if last["mode"] != desktop.RouteDirect {
		t.Fatalf("push = %v", last)
	}
}

// The route a desktop host answers with is read from the body, not from the
// status code: a host that says "not applied" still answered.
func TestApplyNetworkRouteReadsTheAnswerFromTheBody(t *testing.T) {
	srv := routeReportHost(t, `{"applied":false,"reason":"not_applied"}`)
	pool := assignedPool(t, srv.URL)
	report, err := pool.ApplyNetworkRoute(context.Background(), "tenant-a", "alice", "direct", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied || report.Reason != "not_applied" {
		t.Fatalf("report = %+v", report)
	}
}
