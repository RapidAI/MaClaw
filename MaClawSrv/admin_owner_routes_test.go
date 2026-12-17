package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The desktop keepalive write and the three help mirror schedule writes are
// owner-only. They change what stays alive on a tenant's desktop or pull a
// remote git tree into the service, so an operator session may read them
// but must not change them. The Hub calls them with the root admin secret
// (botmgmt.doAdmin), which stays unaffected.
func TestAdminOwnerOnlyMutationsRejectOperatorSessions(t *testing.T) {
	isolateKeepaliveConfig(t)
	dataRoot := t.TempDir()
	t.Setenv(adminBootstrapSetupTokenEnv, "setup-token-owner-only-routes")
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "root-admin-secret", nil)

	post := func(path, body, token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-MaClaw-Admin-Secret", token)
		}
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		return w
	}
	// One login, one token: asking twice would leave a second session
	// behind and hide which token the rest of the test used.
	login := func(username, password string) string {
		t.Helper()
		w := post("/api/v1/admin/auth/login", `{"username":"`+username+`","password":"`+password+`"}`, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s login = %d body = %s", username, w.Code, w.Body.String())
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s login: %v", username, err)
		}
		return out.Token
	}

	if w := post("/api/v1/admin/bootstrap/initialize", `{"setup_token":"setup-token-owner-only-routes","username":"owner","password":"owner-password-123"}`, ""); w.Code != http.StatusCreated {
		t.Fatalf("bootstrap initialize = %d body = %s", w.Code, w.Body.String())
	}
	ownerToken := login("owner", "owner-password-123")
	if w := post("/api/v1/admin/auth/users", `{"username":"ops","password":"operator-password-123","display_name":"Ops","role":"operator","locale":"en_US"}`, ownerToken); w.Code != http.StatusCreated {
		t.Fatalf("create operator = %d body = %s", w.Code, w.Body.String())
	}
	operatorToken := login("ops", "operator-password-123")

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"keepalive write", http.MethodPut, "/api/v1/admin/desktop/keepalive", `{"minutes":30}`},
		{"schedule write", http.MethodPut, "/api/v1/admin/help-source/schedules/tenant-owner-only", `{"instance_id":"inst-missing"}`},
		{"schedule delete", http.MethodDelete, "/api/v1/admin/help-source/schedules/tenant-owner-only", ""},
		{"schedule sync", http.MethodPost, "/api/v1/admin/help-source/schedules/tenant-owner-only/sync", "{}"},
		{"shared write", http.MethodPut, "/api/v1/admin/help-source/shared", `{"git_url":"https://example.com/help.git","git_branch":"main","sync":false}`},
		{"shared delete", http.MethodDelete, "/api/v1/admin/help-source/shared", ""},
		{"shared sync", http.MethodPost, "/api/v1/admin/help-source/shared/sync", "{}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call := func(token string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
				if tc.body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				if token != "" {
					req.Header.Set("X-MaClaw-Admin-Secret", token)
				}
				w := httptest.NewRecorder()
				server.Handler().ServeHTTP(w, req)
				return w
			}

			if w := call(operatorToken); w.Code != http.StatusForbidden {
				t.Fatalf("operator %s %s should be forbidden, got %d body = %s", tc.method, tc.path, w.Code, w.Body.String())
			}
			// The owner session and the root admin secret must both pass the
			// gate: a 403 here would mean the tightening also locked out the
			// Hub, which calls these routes with the root admin secret.
			if w := call(ownerToken); w.Code == http.StatusForbidden {
				t.Fatalf("owner %s %s was refused: %s", tc.method, tc.path, w.Body.String())
			}
			if w := call("root-admin-secret"); w.Code == http.StatusForbidden {
				t.Fatalf("admin secret %s %s was refused: %s", tc.method, tc.path, w.Body.String())
			}
		})
	}

	// The keepalive write is the one route the owner path fully accepts: it
	// must actually store the value, otherwise the gate passes but the write
	// never happened.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/desktop/keepalive", bytes.NewBufferString(`{"minutes":45}`))
	req.Header.Set("X-MaClaw-Admin-Secret", ownerToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("owner keepalive write = %d body = %s", w.Code, w.Body.String())
	}
	if got := desktopKeepaliveTTLFor(""); got != 45*time.Minute {
		t.Fatalf("owner keepalive write did not persist: %v", got)
	}
}
