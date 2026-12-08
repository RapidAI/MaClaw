package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// newHubIdentityTestServer builds the admin surface used by the hub-identity
// routes.
func newHubIdentityTestServer(t *testing.T) *HTTPServer {
	t.Helper()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return NewHTTPServer(svc, "admin-secret", nil)
}

// writeHubIdentityEnvFile lays out an environment file like the deployment
// does and returns its path.
func writeHubIdentityEnvFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "maclawsrv.env")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	return path
}

func TestDesktopHubIdentityPutWritesEnvFileAndAppliesAtOnce(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	path := writeHubIdentityEnvFile(t, "MACLAW_ADMIN_SECRET=keep-me\nMACLAW_HTTP_ADDR=127.0.0.1:18080\n")
	t.Setenv(serviceEnvFileEnv, path)

	server := newHubIdentityTestServer(t)
	body := `{"hub_url":"https://hub3.maclaw.top/","desktop_api_token":"abc123"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/service-config/hub-identity", bytes.NewBufferString(body))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", w.Code, w.Body.String())
	}
	var view desktopHubIdentityView
	if err := json.NewDecoder(w.Body).Decode(&view); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if view.HubURL != "https://hub3.maclaw.top" {
		t.Fatalf("hub url = %q", view.HubURL)
	}
	if !view.DesktopAPITokenSet || !view.Applied {
		t.Fatalf("view = %#v", view)
	}
	if view.EnvFile != path {
		t.Fatalf("env file = %q", view.EnvFile)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	written := string(raw)
	if !strings.Contains(written, "MACLAW_HUB_URL=https://hub3.maclaw.top\n") {
		t.Fatalf("hub url not written: %s", written)
	}
	if !strings.Contains(written, "MACLAW_DESKTOP_API_TOKEN=abc123\n") {
		t.Fatalf("token not written: %s", written)
	}
	if !strings.Contains(written, "MACLAW_ADMIN_SECRET=keep-me\n") {
		t.Fatalf("other lines dropped: %s", written)
	}
	// The environment is read on every desktop call, so the running
	// process uses the new pairing without a restart.
	if got := os.Getenv(desktopHubURLEnv); got != "https://hub3.maclaw.top" {
		t.Fatalf("applied hub url = %q", got)
	}
	if got := os.Getenv(desktopHubTokenEnv); got != "abc123" {
		t.Fatalf("applied token = %q", got)
	}
}

// TestDesktopHubIdentityReportsAHalfSetPairingAsNotApplied pins the
// state that broke hub3: an address without a token leaves the desktop
// tools reporting an unconfigured connection, so it is not "applied".
func TestDesktopHubIdentityReportsAHalfSetPairingAsNotApplied(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "https://hub3.maclaw.top")
	t.Setenv(desktopHubTokenEnv, "")
	view := currentDesktopHubIdentity()
	if view.Applied {
		t.Fatalf("an address without a token is not a working pairing: %#v", view)
	}
	if view.DesktopAPITokenSet {
		t.Fatalf("view = %#v", view)
	}
	t.Setenv(desktopHubTokenEnv, "abc123")
	view = currentDesktopHubIdentity()
	if !view.Applied {
		t.Fatalf("view = %#v", view)
	}
}

func TestDesktopHubIdentityPutKeepsTheStoredTokenWhenTheRequestHasNone(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	path := writeHubIdentityEnvFile(t, "MACLAW_DESKTOP_API_TOKEN=keep-this-token\nMACLAW_HUB_URL=https://old.hub.example\n")
	t.Setenv(serviceEnvFileEnv, path)

	server := newHubIdentityTestServer(t)
	body := `{"hub_url":"https://hub3.maclaw.top"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/service-config/hub-identity", bytes.NewBufferString(body))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", w.Code, w.Body.String())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	written := string(raw)
	if !strings.Contains(written, "MACLAW_DESKTOP_API_TOKEN=keep-this-token\n") {
		t.Fatalf("stored token dropped: %s", written)
	}
	if strings.Contains(written, "MACLAW_DESKTOP_API_TOKEN=\n") {
		t.Fatalf("token was blanked: %s", written)
	}
	if got := os.Getenv(desktopHubTokenEnv); got != "keep-this-token" {
		t.Fatalf("applied token = %q", got)
	}
}

func TestDesktopHubIdentityPutRejectsValuesTheEnvironmentFileCannotCarry(t *testing.T) {
	t.Setenv(serviceEnvFileEnv, writeHubIdentityEnvFile(t, "MACLAW_HUB_URL=https://old.hub.example\n"))
	server := newHubIdentityTestServer(t)

	for _, body := range []string{
		`{"hub_url":"https://hub3.maclaw.top","desktop_api_token":"tok$en"}`,
		`{"hub_url":"https://hub3.maclaw.top","desktop_api_token":"tok en"}`,
		`{"hub_url":"https://hub3.maclaw.top","desktop_api_token":"tok\"en"}`,
		`{"hub_url":"ftp://hub3.maclaw.top"}`,
		`{"hub_url":""}`,
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/service-config/hub-identity", bytes.NewBufferString(body))
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d body = %s", body, w.Code, w.Body.String())
		}
	}
}

func TestDesktopHubIdentityPutNeedsAnEnvironmentFile(t *testing.T) {
	t.Setenv(serviceEnvFileEnv, "")
	fallbacks := serviceEnvFileFallbacks
	serviceEnvFileFallbacks = nil
	defer func() { serviceEnvFileFallbacks = fallbacks }()

	server := newHubIdentityTestServer(t)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/service-config/hub-identity", bytes.NewBufferString(`{"hub_url":"https://hub3.maclaw.top","desktop_api_token":"abc"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
}

func TestDesktopHubIdentityGetReportsThePairingAndNeedsAnAdminOwner(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "https://hub3.maclaw.top")
	t.Setenv(desktopHubTokenEnv, "abc123")
	t.Setenv(serviceEnvFileEnv, writeHubIdentityEnvFile(t, "MACLAW_HUB_URL=https://hub3.maclaw.top\nMACLAW_DESKTOP_API_TOKEN=abc123\n"))
	server := newHubIdentityTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/service-config/hub-identity", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d body = %s", w.Code, w.Body.String())
	}
	var view desktopHubIdentityView
	if err := json.NewDecoder(w.Body).Decode(&view); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if view.HubURL != "https://hub3.maclaw.top" || !view.DesktopAPITokenSet {
		t.Fatalf("view = %#v", view)
	}
	if strings.Contains(w.Body.String(), "abc123") {
		t.Fatalf("the token was echoed: %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/service-config/hub-identity", nil)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d body = %s", w.Code, w.Body.String())
	}
}

func TestDesktopHubIdentitySafeValue(t *testing.T) {
	for _, ok := range []string{"https://hub3.maclaw.top", "0123456789abcdef", "a-b_c.d:e/f@g+h,i=j~k"} {
		if !desktopHubIdentitySafeValue(ok) {
			t.Fatalf("%q should be safe", ok)
		}
	}
	for _, bad := range []string{"tok$en", "tok en", "tok\"en", "tok#en", "tok'en"} {
		if desktopHubIdentitySafeValue(bad) {
			t.Fatalf("%q should not be safe", bad)
		}
	}
}
