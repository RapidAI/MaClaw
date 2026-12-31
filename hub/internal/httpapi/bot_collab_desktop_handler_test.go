package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

type fakeCollabDesktopAuth struct {
	principal *auth.MachinePrincipal
}

func (f fakeCollabDesktopAuth) AuthenticateMachine(_ context.Context, _, _ string) (*auth.MachinePrincipal, error) {
	return f.principal, nil
}
func (f fakeCollabDesktopAuth) AuthenticateViewer(_ context.Context, _ string) (*auth.ViewerPrincipal, error) {
	return &auth.ViewerPrincipal{TenantID: f.principal.TenantID, UserID: f.principal.UserID}, nil
}

type fakeCollabDesktopPool struct {
	rawURL string
}

func (f fakeCollabDesktopPool) Open(ctx context.Context, tenantID, userID string) (string, error) {
	return f.rawURL, nil
}
func (f fakeCollabDesktopPool) Stop(ctx context.Context, tenantID, userID string) error { return nil }
func (f fakeCollabDesktopPool) PeekDesktopView(ctx context.Context, tenantID, userID string) (string, error) {
	return f.rawURL, nil
}
func (f fakeCollabDesktopPool) Ctl(ctx context.Context, tenantID, userID string, req map[string]any) (map[string]any, error) {
	return map[string]any{"ok": true}, nil
}

func TestBotCollabDesktopHTTPEndpoints(t *testing.T) {
	prevDial := botmgmt.HandoffOriginDialable
	botmgmt.HandoffOriginDialable = func(string) bool { return true }
	t.Cleanup(func() { botmgmt.HandoffOriginDialable = prevDial })

	settings := &collabMemSettings{}
	svc := botmgmt.NewService(settings)
	svc.Desktop = fakeCollabDesktopPool{rawURL: "http://127.0.0.1:9999/vnc.html"}
	ctx := context.Background()

	seed, _ := json.Marshal(map[string]any{
		"bots": []map[string]any{
			{"id": "bot_iso", "name": "Bot Iso", "owner_user_id": "bob", "instance_id": "inst_iso", "desktop_mode": desktop.BotDesktopModeIsolated},
			{"id": "bot_host", "name": "Bot Host", "owner_user_id": "bob", "instance_id": "inst_h", "desktop_mode": desktop.BotDesktopModeIsolated, "computer_node_id": "n1:gui"},
			{"id": "bot_shared", "name": "Bot Shared", "owner_user_id": "bob", "instance_id": "inst_s", "desktop_mode": desktop.BotDesktopModeShared},
		},
		"collabs": []map[string]any{
			{
				"id":             "collab_http_1",
				"from_user_id":   "alice",
				"from_contact":   "alice@example.com",
				"to_user_id":     "bob",
				"to_contact":     "bob@example.com",
				"status":         "accepted",
				"permissions":    []string{"send"},
				"shared_bot_ids": []string{"bot_iso", "bot_host", "bot_shared"},
			},
		},
	})
	if err := settings.Set(ctx, "tenant:t1:bot_management", string(seed)); err != nil {
		t.Fatalf("seed: %v", err)
	}

	bobAuth := fakeCollabDesktopAuth{principal: &auth.MachinePrincipal{TenantID: "t1", UserID: "bob", MachineID: "m-bob"}}
	aliceAuth := fakeCollabDesktopAuth{principal: &auth.MachinePrincipal{TenantID: "t1", UserID: "alice", MachineID: "m-alice"}}

	// 1. Alice view before grant -> 403 COLLAB_DESKTOP_FORBIDDEN.
	muxAlice := http.NewServeMux()
	muxAlice.HandleFunc("GET /api/v1/bot-collab/invites/{id}/desktop-view", GetBotCollabDesktopViewHandler(svc, aliceAuth))
	muxAlice.HandleFunc("POST /api/v1/bot-collab/invites/{id}/desktop-takeover", PostBotCollabDesktopTakeoverHandler(svc, aliceAuth, nil))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot-collab/invites/collab_http_1/desktop-view?bot_id=bot_iso", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	muxAlice.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before grant, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Bob tries to grant shared bot -> 403 COLLAB_SHARED_DESKTOP_FORBIDDEN.
	muxBob := http.NewServeMux()
	muxBob.HandleFunc("POST /api/v1/bot-collab/invites/{id}/desktop-grants", PostBotCollabDesktopGrantsHandler(svc, bobAuth))
	muxBob.HandleFunc("GET /api/v1/bot-collab/invites/{id}/desktop-audit", GetBotCollabDesktopAuditHandler(svc, bobAuth))
	muxBob.HandleFunc("POST /api/v1/bots/{id}/desktop/collab-disconnect", PostBotOwnerCollabDesktopDisconnectHandler(svc, bobAuth))

	req = httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/invites/collab_http_1/desktop-grants", bytes.NewBufferString(`{"bot_id":"bot_shared","access_level":"view"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxBob.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for shared desktop grant, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Bob tries host_gui takeover without confirm_host_risk -> 400 HOST_TAKEOVER_CONFIRM_REQUIRED.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/invites/collab_http_1/desktop-grants", bytes.NewBufferString(`{"bot_id":"bot_host","access_level":"takeover"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxBob.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for host_gui without confirm, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Bob grants takeover on bot_iso -> 200.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/invites/collab_http_1/desktop-grants", bytes.NewBufferString(`{"bot_id":"bot_iso","access_level":"takeover"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxBob.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 grant takeover, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Alice views and takes over -> 200.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot-collab/invites/collab_http_1/desktop-view?bot_id=bot_iso", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxAlice.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 desktop-view, got %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/invites/collab_http_1/desktop-takeover", bytes.NewBufferString(`{"bot_id":"bot_iso","action":"begin"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxAlice.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 desktop-takeover begin, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Bob one-click disconnects all collaborators on bot_iso and reads audit logs -> 200.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_iso/desktop/collab-disconnect", bytes.NewBufferString(`{}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxBob.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 owner collab-disconnect, got %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot-collab/invites/collab_http_1/desktop-audit?bot_id=bot_iso&limit=20", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	muxBob.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 desktop-audit, got %d %s", rec.Code, rec.Body.String())
	}
}

type collabMemSettings struct {
	vals map[string]string
}

func (m *collabMemSettings) Get(_ context.Context, key string) (string, error) {
	return m.vals[key], nil
}
func (m *collabMemSettings) Set(_ context.Context, key, val string) error {
	if m.vals == nil {
		m.vals = map[string]string{}
	}
	m.vals[key] = val
	return nil
}
