package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// TestBotNetworkRouteReportsWhatTheHostCouldNotApply checks that the GUI is
// told the truth. A bot that leaves the machine with the account cannot have
// a route of its own: the desktop host says so, and the answer says the
// route is not in effect instead of claiming it is.
func TestBotNetworkRouteReportsWhatTheHostCouldNotApply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/desktops" {
			_, _ = w.Write([]byte(`{"container":"c","status":"running"}`))
			return
		}
		_, _ = w.Write([]byte(`{"applied":false,"reason":"shared_container"}`))
	}))
	defer srv.Close()
	mem := newDesktopSettingsMem()
	mem.values["tenant:tenant-a:bot_management"] = `{"bots":[{"id":"bot_a","name":"a","instance_id":"i","owner_user_id":"alice","desktop_mode":"isolated"}]}`
	pool := desktoppool.New(mem, nil)
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, "tenant-a", desktoppool.Server{Name: "h", BaseURL: srv.URL, AccessToken: "tok", Memory: "3g", CPUs: "1.5", ShmSize: "1g"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	svc := botmgmt.NewService(mem)
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-1"},
	}}
	put := PutBotNetworkHandler(pool, svc, authn)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/bot_a/network", strings.NewReader(`{"route":"direct"}`))
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "bot_a")
	rec := httptest.NewRecorder()
	put(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
	}
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["applied"] != false {
		t.Fatalf("applied = %v", answer["applied"])
	}
	if answer["reason"] != "shared_container" {
		t.Fatalf("reason = %v", answer["reason"])
	}
	// The choice itself is kept: the person did pick it.
	if answer["route"] != "direct" {
		t.Fatalf("the choice changed: %v", answer["route"])
	}
	// The read says the same thing, so a GUI that only reads knows it too.
	get := GetBotNetworkHandler(pool, svc, authn)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_a/network", nil)
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	req.SetPathValue("id", "bot_a")
	rec = httptest.NewRecorder()
	get(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
	}
	answer = map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["applied"] != false || answer["reason"] != "shared_container" {
		t.Fatalf("read = %v", answer)
	}
}
