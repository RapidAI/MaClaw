package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/eventnotify"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

func openToolPolicyTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "hub.sqlite")
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:           dbPath,
		BusyTimeoutMS: 5000,
	})
	if err != nil {
		t.Fatalf("open sqlite provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	return provider.Write
}

type recordingToolPolicyBroadcaster struct {
	frames [][]byte
}

func (r *recordingToolPolicyBroadcaster) BroadcastAllOnlineRaw(rawJSON []byte) int {
	cp := make([]byte, len(rawJSON))
	copy(cp, rawJSON)
	r.frames = append(r.frames, cp)
	return 1
}

func TestTenantToolPoliciesDefaultAndUpdate(t *testing.T) {
	db := openToolPolicyTestDB(t)
	broadcaster := &recordingToolPolicyBroadcaster{}
	getHandler := GetTenantToolPoliciesAdminHandler(db)
	putHandler := PutTenantToolPoliciesAdminHandler(db, eventnotify.NewPublisher(broadcaster))

	// Default: all 5 manageable tools enabled.
	req := httptest.NewRequest(http.MethodGet, "/api/admin/tools/policy", nil)
	req = req.WithContext(WithTenantAdmin(req.Context(), "tenant_alpha"))
	rec := httptest.NewRecorder()
	getHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control no-store, got %q", cc)
	}
	var got struct {
		TenantID      string                 `json:"tenant_id"`
		Items         []TenantToolPolicyItem `json:"items"`
		DisabledTools []string               `json:"disabled_tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if len(got.Items) != 5 {
		t.Fatalf("expected 5 manageable tools, got %d", len(got.Items))
	}
	if len(got.DisabledTools) != 0 {
		t.Fatalf("expected 0 disabled tools by default, got %v", got.DisabledTools)
	}

	// Disable two manageable tools for tenant_alpha.
	body := `{"items":[{"key":"mcp-server","enabled":false},{"key":"bot-node","enabled":false}]}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/tools/policy", bytes.NewBufferString(body))
	putReq = putReq.WithContext(WithTenantAdmin(putReq.Context(), "tenant_alpha"))
	putRec := httptest.NewRecorder()
	putHandler(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d: %s", putRec.Code, putRec.Body.String())
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode PUT response: %v", err)
	}
	if len(got.DisabledTools) != 2 || got.DisabledTools[0] != "mcp-server" || got.DisabledTools[1] != "bot-node" {
		t.Fatalf("unexpected disabled_tools: %v", got.DisabledTools)
	}
	if len(broadcaster.frames) != 1 {
		t.Fatalf("expected 1 broadcast frame on save, got %d", len(broadcaster.frames))
	}
	var pushEvent struct {
		Type    string            `json:"type"`
		Payload eventnotify.Event `json:"payload"`
	}
	if err := json.Unmarshal(broadcaster.frames[0], &pushEvent); err != nil {
		t.Fatalf("decode broadcast frame: %v", err)
	}
	if pushEvent.Type != eventnotify.WireType || pushEvent.Payload.Topic != toolPoliciesUpdatedTopic || pushEvent.Payload.Scope != eventnotify.ScopeTenant || pushEvent.Payload.TenantID != "tenant_alpha" {
		t.Fatalf("unexpected broadcast event: %+v", pushEvent)
	}

	// Other tenant remains unaffected (all enabled).
	otherReq := httptest.NewRequest(http.MethodGet, "/api/admin/tools/policy", nil)
	otherReq = otherReq.WithContext(WithTenantAdmin(otherReq.Context(), "tenant_beta"))
	otherRec := httptest.NewRecorder()
	getHandler(otherRec, otherReq)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("GET other tenant expected 200, got %d", otherRec.Code)
	}
	if err := json.Unmarshal(otherRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode other tenant GET: %v", err)
	}
	if len(got.DisabledTools) != 0 {
		t.Fatalf("expected tenant_beta to have 0 disabled tools, got %v", got.DisabledTools)
	}
}

func TestTenantToolPoliciesRejectExemptTools(t *testing.T) {
	db := openToolPolicyTestDB(t)
	putHandler := PutTenantToolPoliciesAdminHandler(db)

	exemptKeys := []string{
		"browser-extension",
		"virtual-repository",
		"meeting",
		"github-repo-maint",
		"survey",
		"vscode",
		"vscode-ext",
	}
	for _, key := range exemptKeys {
		body, _ := json.Marshal(map[string]any{"key": key, "enabled": false})
		req := httptest.NewRequest(http.MethodPut, "/api/admin/tools/policy", bytes.NewReader(body))
		req = req.WithContext(WithTenantAdmin(req.Context(), "tenant_alpha"))
		rec := httptest.NewRecorder()
		putHandler(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("exempt tool %q expected 400, got %d: %s", key, rec.Code, rec.Body.String())
		}
	}
}
