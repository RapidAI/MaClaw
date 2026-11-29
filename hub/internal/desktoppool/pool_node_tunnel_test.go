package desktoppool

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

func TestSharedNodeTunnelResolvesAsACloudDesktopOnlyWhenOnline(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "rapidai", BaseURL: NodeBaseURL("node-rapid"), AccessToken: "tok",
		NodeID: "node-rapid", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", Assignment{Scope: ScopeUser, TargetID: "alice", ServerID: view.ID}); err != nil {
		t.Fatal(err)
	}

	var online atomic.Bool
	online.Store(true)
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return &http.Client{Transport: &http.Transport{}}
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return online.Load() }

	server, err := pool.CloudServerFor(ctx, "tenant-a", "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	if server.ID != view.ID || server.NodeID != "node-rapid" {
		t.Fatalf("cloud server %+v, want the shared node service %s", server, view.ID)
	}
	if got := pool.ResolvedServerID(WithComputer(ctx, ""), "tenant-a", "alice"); got != view.ID {
		t.Fatalf("empty computer pin resolves %s, want tunneled cloud desktop %s", got, view.ID)
	}
	adminView, err := pool.ViewAuthorized(ctx, "tenant-a", []AuthorizedUser{{ID: "alice", Label: "alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(adminView.Servers) != 1 || !adminView.Servers[0].NodeOnline {
		t.Fatalf("admin view does not report the host node online: %+v", adminView.Servers)
	}
	if len(adminView.Users) != 1 || adminView.Users[0].NodeID != "node-rapid" || !adminView.Users[0].NodeOnline {
		t.Fatalf("check-desktop user does not report the host node online: %+v", adminView.Users)
	}

	online.Store(false)
	if _, err := pool.CloudServerFor(ctx, "tenant-a", "alice", nil); !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("offline validation err=%v, want ErrNodeOffline", err)
	}
	if _, err := pool.CreateDesktop(ctx, "tenant-a", "alice"); !errors.Is(err, ErrNodeOffline) || !errors.Is(err, ErrService) {
		t.Fatalf("offline create err=%v, want ErrNodeOffline wrapped in ErrService", err)
	}
	adminView, err = pool.ViewAuthorized(ctx, "tenant-a", []AuthorizedUser{{ID: "alice", Label: "alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(adminView.Servers) != 1 || adminView.Servers[0].NodeOnline {
		t.Fatalf("admin view does not report the host node offline: %+v", adminView.Servers)
	}
	if len(adminView.Users) != 1 || adminView.Users[0].NodeID != "node-rapid" || adminView.Users[0].NodeOnline {
		t.Fatalf("check-desktop user does not report the host node offline: %+v", adminView.Users)
	}
}

func TestPersonalNodeTunnelIsNotACloudDesktop(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "alice-pc", BaseURL: NodeBaseURL("node-alice"), AccessToken: "tok",
		NodeID: "node-alice", OwnerUserID: "alice", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", Assignment{Scope: ScopeUser, TargetID: "alice", ServerID: view.ID}); err != nil {
		t.Fatal(err)
	}
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return &http.Client{Transport: &http.Transport{}}
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	if _, err := pool.CloudServerFor(ctx, "tenant-a", "alice", nil); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("personal node cloud validation err=%v, want ErrNotAssigned", err)
	}
}

func TestNodeTunnelCreateSessionBrowserAndClickSmoke(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	key, err := desktop.UserKey("tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	dockerd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer desk-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/health":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/desktops":
			_, _ = w.Write([]byte(`{"container":"desk-1","status":"running","image":"maclaw-gui:2"}`))
		case "/v1/desktops/ensure":
			_, _ = w.Write([]byte(`{"status":"running"}`))
		case "/v1/desktops/session":
			_, _ = w.Write([]byte(`{"cdp_url":"http://desktop:gate@127.0.0.1:19020/v1/desktops/tunnel/` + key + `/cdp","display":":20","novnc_url":"http://desktop:gate@127.0.0.1:6080/v1/desktops/tunnel/` + key + `/vnc/vnc.html"}`))
		case "/v1/desktops/bash":
			if !strings.Contains(body["command"].(string), "chromium") {
				http.Error(w, "browser command missing", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"output":"browser opened","code":""}`))
		case "/v1/desktops/ctl":
			request, _ := body["request"].(map[string]any)
			if request["op"] != desktop.CtlA11yAct {
				http.Error(w, "click op missing", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"acted":"click"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer dockerd.Close()

	reg := edgenode.NewRegistry(&memSettings{})
	code, err := reg.IssueCode(context.Background(), "tenant-a", "rapidai")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(context.Background(), code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Authenticate(context.Background(), enrolled.NodeID, enrolled.NodeSecret)
	if err != nil {
		t.Fatal(err)
	}

	left, right := net.Pipe()
	go func() {
		_ = edgelink.Serve(left, map[string]string{edgelink.TargetDesktopd: dockerd.Listener.Addr().String()})
	}()
	broker := edgenode.NewBroker(reg)
	linkCtx, stopLink := context.WithCancel(context.Background())
	defer stopLink()
	go func() { _ = broker.Attach(linkCtx, node, right) }()
	deadline := time.Now().Add(2 * time.Second)
	for !broker.Online(node.ID) {
		if time.Now().After(deadline) {
			t.Fatal("node stayed offline")
		}
		time.Sleep(10 * time.Millisecond)
	}

	pool := New(&memSettings{}, memDir{})
	pool.Nodes = func(ctx context.Context, tenantID, nodeID, target string) *http.Client {
		return broker.Client(tenantID, nodeID, target)
	}
	pool.NodeOnline = func(_ context.Context, tenantID, nodeID string) bool {
		return tenantID == "tenant-a" && nodeID == node.ID && broker.Online(nodeID)
	}
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "rapidai", BaseURL: NodeBaseURL(node.ID), AccessToken: "desk-key",
		NodeID: node.ID, Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", Assignment{Scope: ScopeUser, TargetID: "alice", ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.CreateDesktop(ctx, "tenant-a", "alice"); err != nil {
		t.Fatalf("create through tunnel: %v", err)
	}
	session, err := pool.OpenDesktop(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatalf("open through tunnel: %v", err)
	}
	if session.NodeID != node.ID || !strings.Contains(session.CDP, ".node.invalid/") || !strings.Contains(session.Novnc, ".node.invalid/") {
		t.Fatalf("session endpoints did not move onto the node virtual host: %+v", session)
	}
	if _, err := pool.RunBashScreen(ctx, "tenant-a", "alice", "chromium --new-window https://example.com", true); err != nil {
		t.Fatalf("browser command through tunnel: %v", err)
	}
	if _, err := pool.Ctl(ctx, "tenant-a", "alice", session.Display, map[string]any{"op": desktop.CtlA11yAct, "action": "click", "target": "登录"}); err != nil {
		t.Fatalf("click through tunnel: %v", err)
	}

	mu.Lock()
	got := append([]string{}, calls...)
	mu.Unlock()
	want := []string{"/v1/desktops", "/v1/desktops/ensure", "/v1/desktops/session", "/v1/desktops/bash", "/v1/desktops/ctl"}
	for _, path := range want {
		found := false
		for _, call := range got {
			if call == path {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s never reached desktopd through the tunnel; calls=%v", path, got)
		}
	}
}
