package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

func TestQRScanAckClearsThePopupWithoutWritingTheCamera(t *testing.T) {
	var hits []string
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(docker.Close)

	settings := newDesktopSettingsMem()
	pool := desktoppool.New(settings, nil)
	server, err := pool.CreateServer(t.Context(), "tenant-a", desktoppool.Server{
		Name: "lab", BaseURL: docker.URL, AccessToken: "desk-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(t.Context(), "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"bots": []botmgmt.Bot{{
			ID: "bot_1", Name: "tablet", InstanceID: "inst_1", OwnerUserID: "alice",
			DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(t.Context(), "tenant:tenant-a:bot_management", string(raw)); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(settings)
	bots.NotePendingScanForTest("tenant-a", "alice", "bot_1", "run_1", "请扫登录码", "to_android")

	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "alice"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_1/desktop/qr-scan", strings.NewReader(`{"ack":true}`))
	req.SetPathValue("id", "bot_1")
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopQRScanHandler(pool, bots, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["acked"] != true {
		t.Fatalf("ack body %#v", out)
	}
	if reason, direction := bots.DesktopBotScan("tenant-a", "alice", "bot_1"); reason != "" || direction != "" {
		t.Fatalf("popup stayed %q %q", reason, direction)
	}
	if len(hits) != 0 {
		t.Fatalf("ack wrote the camera via %v", hits)
	}
}

// A viewer of another user in the same tenant must not reach the bot's
// camera or screen: the scan resolves the bot's OWNER first.
func TestQRScanRefusesAnotherUsersBot(t *testing.T) {
	var hits []string
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(docker.Close)

	settings := newDesktopSettingsMem()
	pool := desktoppool.New(settings, nil)
	server, err := pool.CreateServer(t.Context(), "tenant-a", desktoppool.Server{
		Name: "lab", BaseURL: docker.URL, AccessToken: "desk-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(t.Context(), "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"bots": []botmgmt.Bot{{
			ID: "bot_1", Name: "tablet", InstanceID: "inst_1", OwnerUserID: "alice",
			DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(t.Context(), "tenant:tenant-a:bot_management", string(raw)); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(settings)

	authn := fakeVEMachineAuth{token: "viewer-token", viewer: &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "bob"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_1/desktop/qr-scan", strings.NewReader(`{"direction":"to_gui"}`))
	req.SetPathValue("id", "bot_1")
	req.Header.Set("Authorization", "Bearer viewer-token")
	rec := httptest.NewRecorder()
	PostBotDesktopQRScanHandler(pool, bots, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if len(hits) != 0 {
		t.Fatalf("another user's bot reached desktopd via %v", hits)
	}
}
