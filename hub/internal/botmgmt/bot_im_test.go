package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type botIMSrvRecorder struct {
	mu      sync.Mutex
	config  map[string]any
	writes  []map[string]any
	qrStart map[string]string
	// failWeixinStatus makes the cloud stop answering for the WeChat
	// channel, the way an unreachable bot service does.
	failWeixinStatus bool
}

func (r *botIMSrvRecorder) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/api/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "owner-token",
				"expires_at":   time.Now().Add(time.Hour).UTC(),
				"principal":    map[string]any{"user_id": "user_alice"},
			})
		case req.Method == http.MethodGet && req.URL.Path == "/api/v1/config":
			if req.Header.Get("Authorization") != "Bearer owner-token" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			r.mu.Lock()
			cfg := make(map[string]any, len(r.config))
			for k, v := range r.config {
				cfg[k] = v
			}
			r.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"app_config": cfg})
		case req.Method == http.MethodPut && req.URL.Path == "/api/v1/config":
			if req.Header.Get("Authorization") != "Bearer owner-token" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			r.mu.Lock()
			r.writes = append(r.writes, body.AppConfig)
			r.config = body.AppConfig
			r.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"app_config": body.AppConfig})
		case req.Method == http.MethodGet && req.URL.Path == "/api/v1/im/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": map[string]any{
				"telegram": map[string]any{"status": "connected"},
				"qq":       map[string]any{"status": "disabled"},
			}})
		case req.Method == http.MethodGet && req.URL.Path == "/api/v1/im/weixin/status":
			r.mu.Lock()
			failed := r.failWeixinStatus
			r.mu.Unlock()
			if failed {
				http.Error(w, `{"error":"weixin status unavailable"}`, http.StatusBadGateway)
				return
			}
			// The real shape MaClawSrv answers with: the runtime state
			// lives under "runtime", not under "status".
			_ = json.NewEncoder(w).Encode(map[string]any{
				"enabled":    true,
				"bound":      true,
				"account_id": "wx-account",
				"runtime":    "connected",
			})
		case req.Method == http.MethodPost && req.URL.Path == "/api/v1/im/qqbot/qr/start":
			_ = json.NewEncoder(w).Encode(map[string]string{"qrcode_url": "https://qq.example/bind", "qrcode_token": "qq-task"})
		case req.Method == http.MethodPost && req.URL.Path == "/api/v1/im/qqbot/qr/poll":
			var body map[string]string
			_ = json.NewDecoder(req.Body).Decode(&body)
			r.mu.Lock()
			r.qrStart = body
			r.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "wait"})
		default:
			http.NotFound(w, req)
		}
	}
}

func newBotIMFixture(t *testing.T) (*Service, *botIMSrvRecorder) {
	t.Helper()
	recorder := &botIMSrvRecorder{config: map[string]any{
		"language":                "zh",
		"telegram_bot_enabled":    true,
		"telegram_bot_token":      "******",
		"telegram_owner_chat_id":  "123",
		"qqbot_app_secret":        "******",
		"unrelated_service_field": "keep",
	}}
	srv := httptest.NewServer(recorder.serve(t))
	t.Cleanup(srv.Close)
	rec := record{
		BaseURL: srv.URL, AdminSecret: "admin-secret", MaClawTenantID: "maclaw-tenant",
		Principals: []ownerPrincipal{{HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice"}},
		Grants:     []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	useDirectNodeDial(svc)
	svc.Now = func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) }
	return svc, recorder
}

func TestOwnerIMSettingsRedactsSecretsAndReportsStatus(t *testing.T) {
	svc, _ := newBotIMFixture(t)
	view, err := svc.OwnerIMSettings(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Configured["telegram"] || !view.Configured["qq"] {
		t.Fatalf("configured flags = %#v", view.Configured)
	}
	if _, ok := view.Config["telegram_bot_token"]; ok {
		t.Fatalf("telegram secret leaked in view: %#v", view.Config)
	}
	if _, ok := view.Config["qqbot_app_secret"]; ok {
		t.Fatalf("qq secret leaked in view: %#v", view.Config)
	}
	if view.Config["telegram_owner_chat_id"] != "123" {
		t.Fatalf("non-secret setting missing: %#v", view.Config)
	}
	item, _ := view.Status["telegram"].(map[string]any)
	if item["status"] != "connected" {
		t.Fatalf("status = %#v", view.Status)
	}
}

func TestOwnerIMSettingsReportsWeixinRuntimeShape(t *testing.T) {
	svc, _ := newBotIMFixture(t)
	view, err := svc.OwnerIMSettings(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	item, _ := view.Status["weixin"].(map[string]any)
	if item["runtime"] != "connected" {
		t.Fatalf("weixin runtime state = %#v", view.Status["weixin"])
	}
	if item["bound"] != true {
		t.Fatalf("weixin bound flag = %#v", item)
	}
}

func TestOwnerIMSettingsWarnsWhenWeixinStatusIsUnavailable(t *testing.T) {
	svc, recorder := newBotIMFixture(t)
	recorder.mu.Lock()
	recorder.failWeixinStatus = true
	recorder.mu.Unlock()
	view, err := svc.OwnerIMSettings(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := view.Status["weixin"]; ok {
		t.Fatalf("weixin state must be absent when the cloud does not answer: %#v", view.Status)
	}
	// A dropped answer must not read as a channel that is not connected:
	// the panel needs to know the cloud stayed silent.
	if !strings.Contains(view.Warning, "weixin") {
		t.Fatalf("warning = %q", view.Warning)
	}
}

func TestUpdateOwnerIMSettingsPatchesOnlyAllowlistedKeysAndPreservesBlankSecret(t *testing.T) {
	svc, recorder := newBotIMFixture(t)
	if _, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{"remote_machine_token": "bad"}); err == nil || !strings.Contains(err.Error(), "unsupported IM setting") {
		t.Fatalf("unsupported key error = %v", err)
	}
	view, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{
		"telegram_bot_enabled":   false,
		"telegram_bot_token":     "",
		"telegram_owner_chat_id": "456",
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder.mu.Lock()
	if len(recorder.writes) != 1 {
		recorder.mu.Unlock()
		t.Fatalf("writes = %d", len(recorder.writes))
	}
	written := recorder.writes[0]
	recorder.mu.Unlock()
	if written["telegram_bot_token"] != "******" {
		t.Fatalf("blank token must preserve the masked round-trip: %#v", written)
	}
	if written["telegram_bot_enabled"] != false || written["telegram_owner_chat_id"] != "456" {
		t.Fatalf("patch not applied: %#v", written)
	}
	if written["language"] != "zh" {
		t.Fatalf("unrelated visible config dropped: %#v", written)
	}
	if _, ok := view.Config["telegram_bot_token"]; ok {
		t.Fatalf("secret echoed after update: %#v", view.Config)
	}
}

func TestUpdateOwnerIMSettingsNullClearsSecret(t *testing.T) {
	svc, recorder := newBotIMFixture(t)
	_, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{
		"telegram_bot_enabled":   false,
		"telegram_bot_token":     nil,
		"telegram_owner_chat_id": nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.writes) != 1 {
		t.Fatalf("writes = %d", len(recorder.writes))
	}
	written := recorder.writes[0]
	if written["telegram_bot_token"] != "" || written["telegram_owner_chat_id"] != "" {
		t.Fatalf("null patch must clear binding fields: %#v", written)
	}
	if written["language"] != "zh" {
		t.Fatalf("unrelated visible config dropped: %#v", written)
	}
}

func TestUpdateOwnerIMSettingsStoresSlackWithoutEchoingTheToken(t *testing.T) {
	svc, recorder := newBotIMFixture(t)
	if _, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{"slack_client_secret": "no"}); err == nil || !strings.Contains(err.Error(), "unsupported IM setting") {
		t.Fatalf("product client secret must stay off the allowlist: %v", err)
	}
	view, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{
		"slack_enabled":     true,
		"slack_bot_token":   "xoxb-secret",
		"slack_team_id":     "T1",
		"slack_team_name":   "Acme",
		"slack_bot_user_id": "U1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.Configured["slack"] {
		t.Fatalf("configured = %#v", view.Configured)
	}
	if _, ok := view.Config["slack_bot_token"]; ok {
		t.Fatalf("slack token leaked: %#v", view.Config)
	}
	if view.Config["slack_team_name"] != "Acme" || view.Config["slack_team_id"] != "T1" || view.Config["slack_bot_user_id"] != "U1" {
		t.Fatalf("workspace identity missing: %#v", view.Config)
	}
	recorder.mu.Lock()
	if len(recorder.writes) != 1 || recorder.writes[0]["slack_bot_token"] != "xoxb-secret" {
		recorder.mu.Unlock()
		t.Fatalf("writes = %#v", recorder.writes)
	}
	recorder.mu.Unlock()

	if _, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{
		"slack_bot_token": "",
		"slack_team_name": "Acme Two",
	}); err != nil {
		t.Fatal(err)
	}
	recorder.mu.Lock()
	if recorder.writes[1]["slack_bot_token"] != "xoxb-secret" || recorder.writes[1]["slack_team_name"] != "Acme Two" {
		recorder.mu.Unlock()
		t.Fatalf("blank token must keep the saved secret: %#v", recorder.writes[1])
	}
	recorder.mu.Unlock()

	cleared, err := svc.UpdateOwnerIMSettings(context.Background(), "tenant-a", "alice", map[string]any{
		"slack_enabled":     false,
		"slack_bot_token":   nil,
		"slack_team_id":     nil,
		"slack_team_name":   nil,
		"slack_bot_user_id": nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Configured["slack"] {
		t.Fatalf("cleared configured = %#v", cleared.Configured)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	written := recorder.writes[2]
	if written["slack_bot_token"] != "" || written["slack_team_name"] != "" || written["slack_team_id"] != "" || written["slack_bot_user_id"] != "" {
		t.Fatalf("null patch must clear the slack binding: %#v", written)
	}
	if written["language"] != "zh" || written["telegram_bot_token"] != "******" {
		t.Fatalf("unrelated config dropped: %#v", written)
	}
}

func TestOwnerIMQQBotQRProxy(t *testing.T) {
	svc, recorder := newBotIMFixture(t)
	start, err := svc.OwnerIMQQBotQRStart(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if start["qrcode_token"] != "qq-task" || start["qrcode_url"] == "" {
		t.Fatalf("start = %#v", start)
	}
	poll, err := svc.OwnerIMQQBotQRPoll(context.Background(), "tenant-a", "alice", "qq-task")
	if err != nil {
		t.Fatal(err)
	}
	if poll["status"] != "wait" {
		t.Fatalf("poll = %#v", poll)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.qrStart["qrcode_token"] != "qq-task" {
		t.Fatalf("proxied poll body = %#v", recorder.qrStart)
	}
}
