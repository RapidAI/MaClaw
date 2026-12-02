package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotSSHStateAndCommandsUseTheBotsSrvAsOwner(t *testing.T) {
	var sawBearer, closePath, killPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/ssh/state":
			sawBearer = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"sessions":[{"session_id":"ssh-1","host_id":"root@example:22","status":"running"}],"background_tasks":[{"task_id":"task-1","session_id":"ssh-1","command":"sleep 100","status":"running","pid":"42"}]}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/ssh/sessions/"):
			closePath = r.URL.Path
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/ssh/background-tasks/"):
			killPath = r.URL.Path
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots:   []Bot{{ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	state, err := svc.BotSSHState(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if state.Scope != "owner" || len(state.Sessions) != 1 || len(state.BackgroundTasks) != 1 {
		t.Fatalf("state=%#v", state)
	}
	if sawBearer != "Bearer bearer-alice" {
		t.Fatalf("owner bearer=%q", sawBearer)
	}
	if err := svc.CloseBotSSHSession(context.Background(), "tenant-a", "alice", "bot_4", "ssh-1"); err != nil {
		t.Fatal(err)
	}
	if closePath != "/api/v1/ssh/sessions/ssh-1/close" {
		t.Fatalf("close path=%q", closePath)
	}
	if err := svc.KillBotSSHBackgroundTask(context.Background(), "tenant-a", "alice", "bot_4", "task-1"); err != nil {
		t.Fatal(err)
	}
	if killPath != "/api/v1/ssh/background-tasks/task-1/kill" {
		t.Fatalf("kill path=%q", killPath)
	}
}

func TestBotSSHStateRejectsAnotherOwnersBot(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots: []Bot{{ID: "bot_bob", OwnerUserID: "bob", InstanceID: "inst_bob"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	if _, err := svc.BotSSHState(context.Background(), "tenant-a", "alice", "bot_bob"); err == nil {
		t.Fatal("another owner's bot must not expose ssh state")
	}
}

func TestBotSSHStateReportsAnOutdatedSrv(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token" {
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice"}`))
			return
		}
		// A srv that predates the SSH management endpoints answers the
		// default mux 404 for the state read.
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots:   []Bot{{ID: "bot_4", OwnerUserID: "alice", InstanceID: "inst_4"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if _, err := svc.BotSSHState(context.Background(), "tenant-a", "alice", "bot_4"); !errors.Is(err, ErrSSHUnsupported) {
		t.Fatalf("expected ErrSSHUnsupported, got %v", err)
	}
}
