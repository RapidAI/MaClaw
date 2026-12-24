package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

func TestIntranetGitLabOriginAndRelayDial(t *testing.T) {
	// 1. Intranet http:// GitLab origin is accepted; public http:// is still refused.
	repo, err := gitforge.Parse("group/app", gitforge.GitLab, "http://192.168.1.50:8080")
	if err != nil {
		t.Fatalf("expected intranet http GitLab to parse, got: %v", err)
	}
	if repo.API != "http://192.168.1.50:8080/api/v4" || repo.Clone != "http://192.168.1.50:8080/group/app.git" {
		t.Fatalf("unexpected repo: %+v", repo)
	}
	if _, err := gitforge.Parse("group/app", gitforge.GitLab, "http://gitlab.example.com"); err == nil {
		t.Fatal("expected public http GitLab host to be refused")
	}

	// 2. Forge API calls to an intranet host dial via desktopRepoRelayDial.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			_, _ = w.Write([]byte(`{"username":"intranet_dev","name":"Dev"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	prevRelayDial := desktopRepoRelayDial
	prevTestEnabled := localRelayTestEnabled
	prevHTTP := desktopRepoHTTP
	t.Cleanup(func() {
		desktopRepoRelayDial = prevRelayDial
		localRelayTestEnabled = prevTestEnabled
		desktopRepoHTTP = prevHTTP
	})
	localRelayTestEnabled = true
	desktopRepoHTTP = &http.Client{Timeout: 5 * time.Second}

	var dialedHost string
	var dialedPort int
	desktopRepoRelayDial = func(ctx context.Context, _ agentruntime.Scope, host string, port int) (net.Conn, error) {
		dialedHost, dialedPort = host, port
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}

	scope := agentruntime.Scope{TenantID: "t1", UserID: desktop.BotDesktopUser("u1", "bot6"), InstanceID: "inst_1"}
	client := desktopRepoClientFor(scope, "glpat-test", gitforge.GitLab, repo.API)
	got, err := client.WhoAmI(context.Background(), repo)
	if err != nil {
		t.Fatalf("WhoAmI via relay failed: %v", err)
	}
	if dialedHost != "192.168.1.50" || dialedPort != 8080 {
		t.Fatalf("expected relay dial to 192.168.1.50:8080, got %s:%d", dialedHost, dialedPort)
	}
	if !strings.Contains(got, "intranet_dev") {
		t.Fatalf("unexpected WhoAmI output: %s", got)
	}
}

func TestDesktopGitLabOAuthAutoRefreshAndPersist(t *testing.T) {
	dir := t.TempDir()
	prevDir := desktopForgeSecretDir
	prevHTTP := desktopRepoHTTP
	desktopForgeSecretDir = dir
	t.Cleanup(func() {
		desktopForgeSecretDir = prevDir
		desktopRepoHTTP = prevHTTP
	})

	refreshHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/oauth/token" {
			refreshHits++
			_ = r.ParseForm()
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "old-refresh" {
				http.Error(w, "bad refresh", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "fresh-access-token",
				"refresh_token": "rotated-refresh-token",
				"expires_in":    7200,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	desktopRepoHTTP = srv.Client()

	if err := writeDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitLab, botforge.SyncRequest{
		Service:      botforge.GitLab,
		Host:         srv.URL,
		Token:        "expired-access-token",
		GitLabBearer: true,
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-5 * time.Minute).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	rememberForgeInstance(t, "inst_gl_refresh", "user_srv", "tenant_srv")
	scope := agentruntime.Scope{
		TenantID:   "tenant_default",
		UserID:     desktop.BotDesktopUser("u_hub", "bot6"),
		InstanceID: "inst_gl_refresh",
	}

	tok, refreshed := desktopRefreshGitLabOAuth(context.Background(), scope, false)
	if !refreshed || tok != "fresh-access-token" || refreshHits != 1 {
		t.Fatalf("expected auto-refresh, got tok=%q refreshed=%v hits=%d", tok, refreshed, refreshHits)
	}
	saved, ok := readDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitLab)
	if !ok || saved.Token != "fresh-access-token" || saved.RefreshToken != "rotated-refresh-token" || saved.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("unexpected persisted forge secret: %+v", saved)
	}
}
