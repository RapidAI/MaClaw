package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

func TestDesktopRepoCreateRequiresConfirmAndAutoGrants(t *testing.T) {
	t.Setenv("MACLAW_REPO_AUTH_DIR", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"login":"znsoftm"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/user/repos":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"full_name":"znsoftm/angrybird","html_url":"https://github.com/znsoftm/angrybird","clone_url":"https://github.com/znsoftm/angrybird.git"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevHTTP := desktopRepoHTTP
	desktopRepoHTTP = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			return srv.Client().Transport.RoundTrip(cloned)
		}),
	}
	t.Cleanup(func() { desktopRepoHTTP = prevHTTP })

	botID := "bot_create_test"
	desktopSaveBotSecret(botID, "GITHUB_TOKEN", "gho_secret_token_123")
	desktopSetRepoGrant(botID, gitforge.GitHub, false, map[string]bool{"znsoftm/other": true})

	call := agentservice.RepoCall{
		TenantID:   "tenant-1",
		UserID:     "alice",
		BotID:      botID,
		InstanceID: "inst-1",
		RunID:      "run-create-1",
		Args: map[string]interface{}{
			"action": "create_repo",
			"host":   "github",
			"repo":   "znsoftm/angrybird",
		},
	}

	// First call must ask for confirmation via danger gate.
	if _, err := desktopRepoCall(context.Background(), call); err == nil {
		t.Fatal("expected create_repo to require confirmation on first call")
	}

	// Second call with user confirmation proceeds and creates the repo.
	call.UserText = "确认"
	out, err := desktopRepoCall(context.Background(), call)
	if err != nil {
		t.Fatalf("confirmed create_repo err=%v", err)
	}
	if !strings.Contains(out, "znsoftm/angrybird") || !strings.Contains(out, "https://github.com/znsoftm/angrybird") {
		t.Fatalf("unexpected output: %q", out)
	}
	if strings.Contains(out, "gho_secret_token_123") {
		t.Fatalf("token leaked in output: %q", out)
	}

	// Newly created repo must be automatically admitted for subsequent ops.
	scope := agentruntime.Scope{TenantID: "tenant-1", UserID: "alice::desk::" + botID, InstanceID: "inst-1"}
	parsed, err := gitforge.Parse("znsoftm/angrybird", gitforge.GitHub, "")
	if err != nil {
		t.Fatalf("parse err=%v", err)
	}
	if err := desktopRepoAdmit(scope, parsed); err != nil {
		t.Fatalf("newly created repo was not auto-granted: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
