package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// desktopKindHost is a desktop host that keeps the body of every route push
// it was told, so a test can see what the Hub sent.
type desktopKindHost struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func newDesktopKindHost(t *testing.T) (*desktopKindHost, *httptest.Server) {
	t.Helper()
	host := &desktopKindHost{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/desktops" {
			_, _ = w.Write([]byte(`{"container":"c","status":"running"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		host.mu.Lock()
		host.bodies = append(host.bodies, body)
		host.mu.Unlock()
		_, _ = w.Write([]byte(`{"applied":true,"changed":true}`))
	}))
	t.Cleanup(srv.Close)
	return host, srv
}

// lastPush is the body of the last route push the host was told.
func (h *desktopKindHost) lastPush() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bodies) == 0 {
		return nil
	}
	return h.bodies[len(h.bodies)-1]
}

// The desktop host routes an Android bot by its own source IP and gives a
// Linux bot a proxy entry of its own. It cannot tell the two apart unless
// the push says which kind of screen the bot drives.
func TestBotNetworkPushCarriesTheDesktopKind(t *testing.T) {
	host, srv := newDesktopKindHost(t)
	mem := newDesktopSettingsMem()
	mem.values["tenant:tenant-a:bot_management"] = `{"bots":[
		{"id":"bot_a","name":"a","instance_id":"i","owner_user_id":"alice","desktop_mode":"isolated","desktop_type":"android_tablet"},
		{"id":"bot_b","name":"b","instance_id":"j","owner_user_id":"alice","desktop_mode":"isolated"}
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
	svc := botmgmt.NewService(mem)
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-1"},
	}}
	put := PutBotNetworkHandler(pool, svc, authn)
	for _, botID := range []string{"bot_a", "bot_b"} {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+botID+"/network", strings.NewReader(`{"route":"direct"}`))
		req.Header.Set("Authorization", "Bearer machine-token")
		req.Header.Set("X-Machine-ID", "machine-1")
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", botID)
		rec := httptest.NewRecorder()
		put(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("put %s = %d %s", botID, rec.Code, rec.Body.String())
		}
	}
	push := host.lastPush()
	if push == nil {
		t.Fatal("the desktop host was never told a route")
	}
	// The last push was the Linux bot: it names no kind.
	if got := push["desktop_type"]; got != "" {
		t.Fatalf("desktop_type = %v", got)
	}
	// The Android bot named its kind, so the host can route it by its own
	// source IP instead of giving it a proxy entry.
	if _, err := pool.ApplyNetworkRoute(ctx, "tenant-a", "alice"+desktop.BotUserSep+"bot_a", "direct", "", desktop.BotDesktopTypeAndroidTablet); err != nil {
		t.Fatal(err)
	}
	push = host.lastPush()
	if got := push["desktop_type"]; got != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("desktop_type = %v", got)
	}
}

// A failure nobody mapped must be answered with a generic error. Answering
// it by calling the mapper again never ended: the request died with a blown
// stack instead of an error.
func TestWriteBotNetworkErrorAnswersAnUnknownFailureWithAGenericError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBotNetworkError(rec, errors.New("a failure nobody mapped"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d %s", rec.Code, rec.Body.String())
	}
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["code"] != "BOT_NETWORK_FAILED" {
		t.Fatalf("code = %v", answer["code"])
	}
}

// The failures the GUI knows keep their own code: the person is told why in
// their language instead of a generic failure.
func TestWriteBotNetworkErrorKeepsItsKnownFailures(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{desktoppool.ErrProxyModeLocked, http.StatusForbidden, "DESKTOP_PROXY_MODE_LOCKED"},
		{botmgmt.ErrBotNetworkSharedDesktop, http.StatusBadRequest, "DESKTOP_NETWORK_SHARED_DESKTOP"},
		{botmgmt.ErrNotFound, http.StatusNotFound, "BOT_NOT_FOUND"},
		{botmgmt.ErrInvalidInput, http.StatusBadRequest, "INVALID_BOT_NETWORK"},
		{botmgmt.ErrSettingsUnavailable, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeBotNetworkError(rec, tc.err)
		if rec.Code != tc.status {
			t.Fatalf("%v: code = %d %s", tc.err, rec.Code, rec.Body.String())
		}
		var answer map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer["code"] != tc.code {
			t.Fatalf("%v: code = %v", tc.err, answer["code"])
		}
	}
}
