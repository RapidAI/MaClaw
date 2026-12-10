package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// forgeSettings is the hub settings store one forge permission test runs
// against.
type forgeSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (f *forgeSettings) Get(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.m[key]
	if !ok {
		return "", io.EOF
	}
	return value, nil
}

func (f *forgeSettings) Set(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[key] = value
	return nil
}

// forgeAuth is the machine identity of the forge permission surface.
type forgeAuth map[string]string // token -> user

func (a forgeAuth) AuthenticateMachine(_ context.Context, machineID, token string) (*auth.MachinePrincipal, error) {
	if user, ok := a[token]; ok {
		return &auth.MachinePrincipal{TenantID: "tenant_default", UserID: user, MachineID: machineID}, nil
	}
	return nil, errors.New("bad token")
}

func (a forgeAuth) AuthenticateViewer(context.Context, string) (*auth.ViewerPrincipal, error) {
	return nil, errors.New("no viewer")
}

// forgePermissionMux registers the three forge routes the way the hub
// router does, so the service path value is filled in.
func forgePermissionMux(svc *botmgmt.Service, identity botAuthenticator) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/forge-permissions", GetBotForgePermissionsHandler(svc, identity))
	mux.HandleFunc("PUT /api/v1/forge-permissions/{service}", PutBotForgePermissionHandler(svc, identity))
	mux.HandleFunc("DELETE /api/v1/forge-permissions/{service}", DeleteBotForgePermissionHandler(svc, identity))
	return mux
}

func forgeCall(t *testing.T, mux *http.ServeMux, method, target, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Machine-ID", "m1")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestBotForgePermissionsNeedAMachineCredential(t *testing.T) {
	mux := forgePermissionMux(botmgmt.NewService(&forgeSettings{}), forgeAuth{"tok-alice": "alice"})
	rec := forgeCall(t, mux, http.MethodGet, "/api/v1/forge-permissions", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", rec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["code"] != "MACHINE_UNAUTHORIZED" {
		t.Fatalf("payload = %#v", payload)
	}
}

// The grant is stored and the redacted row comes back. The token itself
// never leaves the hub.
func TestBotForgePermissionPutStoresTheGrantAndReturnsTheView(t *testing.T) {
	mux := forgePermissionMux(botmgmt.NewService(&forgeSettings{}), forgeAuth{"tok-alice": "alice"})
	body := `{"service":"github","host":"https://github.com","login":"alice","token":"forge-token-value"}`
	rec := forgeCall(t, mux, http.MethodPut, "/api/v1/forge-permissions/github", "tok-alice", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	var view botforge.View
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 1 {
		t.Fatalf("items = %#v", view.Items)
	}
	item := view.Items[0]
	if item.Service != botforge.GitHub || !item.Granted || item.Host != "https://github.com" || item.Login != "alice" {
		t.Fatalf("item = %#v", item)
	}
	if strings.Contains(rec.Body.String(), "forge-token-value") {
		t.Fatal("the response carried the token")
	}
	// The stored row is what a later read returns.
	rec = forgeCall(t, mux, http.MethodGet, "/api/v1/forge-permissions", "tok-alice", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("read code = %d body = %s", rec.Code, rec.Body.String())
	}
	view = botforge.View{}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 1 || view.Items[0].Service != botforge.GitHub {
		t.Fatalf("read items = %#v", view.Items)
	}
}

// The path names the service. A body that grants another one is refused
// before anything is stored.
func TestBotForgePermissionPutRejectsAServiceMismatch(t *testing.T) {
	mux := forgePermissionMux(botmgmt.NewService(&forgeSettings{}), forgeAuth{"tok-alice": "alice"})
	body := `{"service":"github","token":"forge-token-value"}`
	rec := forgeCall(t, mux, http.MethodPut, "/api/v1/forge-permissions/gitlab", "tok-alice", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["code"] != "INVALID_BOT_SETTINGS" {
		t.Fatalf("payload = %#v", payload)
	}
	if strings.Contains(rec.Body.String(), "forge-token-value") {
		t.Fatal("the error carried the token")
	}
}
