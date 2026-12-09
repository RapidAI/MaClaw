package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

// accessLogTestSystem is a settings scope that can reach the access-log
// tables, exactly like the application wiring does.
type accessLogTestSystem struct {
	store.SystemSettingsRepository
	repo store.LLMEndpointAccessLogRepository
}

func (s *accessLogTestSystem) LLMEndpointAccessLogRepository() store.LLMEndpointAccessLogRepository {
	return s.repo
}

// newAccessLogTestSystem returns a settings scope backed by a fresh SQLite
// database together with the repository it reads and writes.
func newAccessLogTestSystem(t *testing.T) (*accessLogTestSystem, *store.Store, *sqlite.Provider) {
	t.Helper()
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               filepath.Join(t.TempDir(), "access-log-httpapi.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  2,
		MaxReadIdleConns:  1,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	st := sqlite.NewStore(provider)
	repo := sqlite.NewLLMEndpointAccessLogRepository(provider.Write, provider.Read)
	return &accessLogTestSystem{SystemSettingsRepository: st.System, repo: repo}, st, provider
}

// resetLLMEndpointAccessLogAccumulator empties the pending entries of the
// global accumulator and restores them afterwards.
func resetLLMEndpointAccessLogAccumulator(t *testing.T) {
	t.Helper()
	globalLLMEndpointAccessLogAccumulator.mu.Lock()
	saved := globalLLMEndpointAccessLogAccumulator.pending
	globalLLMEndpointAccessLogAccumulator.pending = map[store.SystemSettingsRepository]*llmEndpointAccessLogStore{}
	globalLLMEndpointAccessLogAccumulator.mu.Unlock()
	t.Cleanup(func() {
		globalLLMEndpointAccessLogAccumulator.mu.Lock()
		globalLLMEndpointAccessLogAccumulator.pending = saved
		globalLLMEndpointAccessLogAccumulator.mu.Unlock()
	})
}

// accessLogLegacyDocument is the legacy JSON document of one tenant.
func accessLogLegacyDocument(totalRequests int64) map[string]any {
	return map[string]any{
		"version":        1,
		"total_requests": totalRequests,
		"ip_counts":      map[string]any{"10.0.0.1": 2, "10.0.0.2": 1},
		"entries": []any{
			map[string]any{
				"id":          "legacy-1",
				"email":       "a@example.com",
				"client_ip":   "10.0.0.1",
				"provider_id": "provider-a",
				"status_code": 200,
				"created_at":  "2026-01-02T03:04:05Z",
				"total_tokens": 15,
			},
			map[string]any{
				"id":          "legacy-2",
				"email":       "b@example.com",
				"client_ip":   "10.0.0.2",
				"provider_id": "provider-b",
				"status_code": 200,
				"created_at":  "2026-01-02T03:05:05Z",
				"total_tokens": 18,
			},
		},
	}
}

// The legacy JSON document must be imported into the tables, and the settings
// row must be gone afterwards so the multi-megabyte blob is not kept around.
func TestLLMEndpointAccessLogsMigrateTheLegacyDocumentIntoTheTables(t *testing.T) {
	system, st, provider := newAccessLogTestSystem(t)
	ctx := context.Background()
	document, err := json.Marshal(accessLogLegacyDocument(3))
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, "llm_endpoint_access_logs_v1", string(document)); err != nil {
		t.Fatalf("write legacy document: %v", err)
	}

	MigrateLLMEndpointAccessLogsToTables(ctx, st.System, st.Tenants, system.repo)

	var legacy string
	if err := provider.Read.QueryRow("SELECT value_json FROM system_settings WHERE key = ?", "llm_endpoint_access_logs_v1").Scan(&legacy); err == nil {
		t.Fatalf("the legacy row must be gone, got %q", legacy)
	}
	state, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if state.TotalRequests != 3 {
		t.Fatalf("total requests = %d, want 3", state.TotalRequests)
	}
	if len(state.Entries) != 2 {
		t.Fatalf("entries len = %d, want 2", len(state.Entries))
	}
	if state.Entries[0].ID != "legacy-1" || state.Entries[1].ID != "legacy-2" {
		t.Fatalf("unexpected entries: %#v", state.Entries)
	}
	if got := state.IPCounts["10.0.0.1"]; got != 2 {
		t.Fatalf("ip count = %d, want 2", got)
	}
}

// A second import must not change anything.
func TestLLMEndpointAccessLogsImportIsIdempotent(t *testing.T) {
	system, st, _ := newAccessLogTestSystem(t)
	ctx := context.Background()
	document, err := json.Marshal(accessLogLegacyDocument(3))
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, "llm_endpoint_access_logs_v1", string(document)); err != nil {
		t.Fatalf("write legacy document: %v", err)
	}
	MigrateLLMEndpointAccessLogsToTables(ctx, st.System, st.Tenants, system.repo)
	first, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	// The document is gone, so the second run has nothing to do.
	MigrateLLMEndpointAccessLogsToTables(ctx, st.System, st.Tenants, system.repo)
	second, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if second.TotalRequests != first.TotalRequests || len(second.Entries) != len(first.Entries) {
		t.Fatalf("a second import must change nothing: first=%d/%d second=%d/%d",
			first.TotalRequests, len(first.Entries), second.TotalRequests, len(second.Entries))
	}
	if second.IPCounts["10.0.0.1"] != first.IPCounts["10.0.0.1"] {
		t.Fatalf("a second import must change nothing: %d != %d", second.IPCounts["10.0.0.1"], first.IPCounts["10.0.0.1"])
	}
}

// A legacy document that shows up after the first import must still be
// imported: it must not be dropped.
func TestLLMEndpointAccessLogsImportKeepsALateLegacyDocument(t *testing.T) {
	system, st, provider := newAccessLogTestSystem(t)
	ctx := context.Background()
	document, err := json.Marshal(accessLogLegacyDocument(3))
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, "llm_endpoint_access_logs_v1", string(document)); err != nil {
		t.Fatalf("write legacy document: %v", err)
	}
	MigrateLLMEndpointAccessLogsToTables(ctx, st.System, st.Tenants, system.repo)

	// An older process writes the document again with one more request.
	late, err := json.Marshal(map[string]any{
		"version":        1,
		"total_requests": 4,
		"ip_counts":      map[string]any{"10.0.0.1": 2, "10.0.0.2": 1, "10.0.0.3": 1},
		"entries": []any{
			map[string]any{
				"id":         "legacy-3",
				"email":      "c@example.com",
				"client_ip":  "10.0.0.3",
				"status_code": 200,
				"created_at": "2026-01-02T03:06:05Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, "llm_endpoint_access_logs_v1", string(late)); err != nil {
		t.Fatalf("write late legacy document: %v", err)
	}
	MigrateLLMEndpointAccessLogsToTables(ctx, st.System, st.Tenants, system.repo)

	var legacy string
	if err := provider.Read.QueryRow("SELECT value_json FROM system_settings WHERE key = ?", "llm_endpoint_access_logs_v1").Scan(&legacy); err == nil {
		t.Fatalf("the legacy row must be gone, got %q", legacy)
	}
	state, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if len(state.Entries) != 3 {
		t.Fatalf("entries len = %d, want 3", len(state.Entries))
	}
	found := false
	for _, entry := range state.Entries {
		if entry.ID == "legacy-3" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the late legacy entry must not be dropped: %#v", state.Entries)
	}
	// The counters describe the same requests, so they keep the larger value
	// instead of counting every request twice.
	if state.TotalRequests != 4 {
		t.Fatalf("total requests = %d, want 4", state.TotalRequests)
	}
	if got := state.IPCounts["10.0.0.3"]; got != 1 {
		t.Fatalf("ip count = %d, want 1", got)
	}
}

// A failed import must leave the legacy row untouched, so the next load
// retries it.
func TestLLMEndpointAccessLogsFailedImportLeavesTheLegacyRow(t *testing.T) {
	system, st, provider := newAccessLogTestSystem(t)
	ctx := context.Background()
	if err := st.System.Set(ctx, "llm_endpoint_access_logs_v1", "{not json"); err != nil {
		t.Fatalf("write legacy document: %v", err)
	}
	if err := ensureLLMEndpointAccessLogsImported(ctx, system, system.repo, store.DefaultTenantID); err == nil {
		t.Fatal("a broken legacy document must fail the import")
	}
	var legacy string
	if err := provider.Read.QueryRow("SELECT value_json FROM system_settings WHERE key = ?", "llm_endpoint_access_logs_v1").Scan(&legacy); err != nil {
		t.Fatalf("the legacy row must survive a failed import: %v", err)
	}
	if legacy != "{not json" {
		t.Fatalf("the legacy row must survive a failed import, got %q", legacy)
	}
}

// The flush must store the pending entries in the tables instead of rewriting
// the whole document.
func TestLLMEndpointAccessLogsFlushStoresThePendingEntries(t *testing.T) {
	system, _, _ := newAccessLogTestSystem(t)
	resetLLMEndpointAccessLogAccumulator(t)
	ctx := context.Background()

	enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
		Email:       "a@example.com",
		ClientIP:    "10.0.0.1",
		ProviderID:  "provider-a",
		StatusCode:  http.StatusOK,
		RequestBody: `{"model":"auto"}`,
	})
	enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
		Email:      "b@example.com",
		ClientIP:   "10.0.0.2",
		ProviderID: "provider-b",
		StatusCode: http.StatusOK,
	})
	// The accumulator flush clears the pending entries, exactly like the
	// background flush of the application does.
	globalLLMEndpointAccessLogAccumulator.flush(ctx)
	state, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if state.TotalRequests != 2 {
		t.Fatalf("total requests = %d, want 2", state.TotalRequests)
	}
	if len(state.Entries) != 2 {
		t.Fatalf("entries len = %d, want 2", len(state.Entries))
	}
	if got := state.IPCounts["10.0.0.1"]; got != 1 {
		t.Fatalf("ip count = %d, want 1", got)
	}
	bodies, err := system.repo.LoadLLMEndpointAccessLogBodies(ctx, store.DefaultTenantID, []string{state.Entries[0].ID})
	if err != nil {
		t.Fatalf("load bodies: %v", err)
	}
	if bodies[state.Entries[0].ID] != `{"model":"auto"}` {
		t.Fatalf("body = %q", bodies[state.Entries[0].ID])
	}
}

// The admin view must return the same shape and apply the same filters when
// the log lives in the tables.
func TestGetLLMEndpointAccessLogsHandlerReadsTheTables(t *testing.T) {
	system, _, _ := newAccessLogTestSystem(t)
	resetLLMEndpointAccessLogAccumulator(t)
	ctx := context.Background()

	enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
		Email:       "a@example.com",
		ClientIP:    "10.0.0.1",
		ProviderID:  "provider-a",
		StatusCode:  http.StatusOK,
		RequestBody: `{"model":"auto"}`,
		Metadata:    map[string]any{"upstream_host": "api.provider-a.example"},
	})
	enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
		Email:      "b@example.com",
		ClientIP:   "10.0.0.2",
		ProviderID: "provider-b",
		StatusCode: http.StatusOK,
	})
	// Store the entries, so the view reads the rows and not the pending
	// entries.
	// The accumulator flush clears the pending entries, exactly like the
	// background flush of the application does.
	globalLLMEndpointAccessLogAccumulator.flush(ctx)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/llm/access-logs?limit=10", nil)
	rec := httptest.NewRecorder()
	GetLLMEndpointAccessLogsHandler(system).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp llmEndpointAccessLogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Total != 2 || len(resp.Logs) != 2 {
		t.Fatalf("unexpected response: total=%d logs=%d", resp.Total, len(resp.Logs))
	}
	if resp.Summary.TotalRequests != 2 || resp.Summary.UniqueIPCount != 2 {
		t.Fatalf("unexpected summary: %#v", resp.Summary)
	}
	if resp.Offset != 0 || resp.Limit != 10 {
		t.Fatalf("unexpected page: offset=%d limit=%d", resp.Offset, resp.Limit)
	}
	// The displayed rows carry the request body they were stored with.
	for _, item := range resp.Logs {
		switch item.Email {
		case "a@example.com":
			if item.RequestBody != `{"model":"auto"}` {
				t.Fatalf("the displayed row must carry its request body: %#v", item)
			}
		case "b@example.com":
			if item.RequestBody != "" {
				t.Fatalf("the displayed row must carry the stored request body: %#v", item)
			}
		default:
			t.Fatalf("unexpected row: %#v", item)
		}
	}

	// The filters apply the same way.
	req = httptest.NewRequest(http.MethodGet, "/api/admin/llm/access-logs?limit=10&provider=provider-a&upstream_host=provider-a.example&client_ip=10.0.0.1&email=a@example.com", nil)
	rec = httptest.NewRecorder()
	GetLLMEndpointAccessLogsHandler(system).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	resp = llmEndpointAccessLogResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Total != 1 || len(resp.Logs) != 1 {
		t.Fatalf("unexpected filtered response: total=%d logs=%d", resp.Total, len(resp.Logs))
	}
	if resp.Logs[0].ProviderID != "provider-a" || resp.Logs[0].ClientIP != "10.0.0.1" || resp.Logs[0].Email != "a@example.com" {
		t.Fatalf("unexpected filtered entry: %+v", resp.Logs[0])
	}
}

// The window keeps the newest entries, and the lifetime counter keeps
// counting after the entries fell out.
func TestLLMEndpointAccessLogsFlushKeepsTheWindowAndTheCounter(t *testing.T) {
	system, _, _ := newAccessLogTestSystem(t)
	resetLLMEndpointAccessLogAccumulator(t)
	ctx := context.Background()

	pending := newLLMEndpointAccessLogStore()
	for i := 0; i < llmEndpointAccessLogsKeepEntries+20; i++ {
		pending.add(llmEndpointAccessLogEntry{
			Email:      "user@example.com",
			ClientIP:   "10.0.0.1",
			StatusCode: http.StatusOK,
			CreatedAt:  time.Unix(int64(i), 0).UTC(),
		})
	}
	if err := flushLLMEndpointAccessLogs(ctx, system, pending); err != nil {
		t.Fatalf("flush access logs: %v", err)
	}
	state, err := system.repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if len(state.Entries) != llmEndpointAccessLogsKeepEntries {
		t.Fatalf("entries len = %d, want %d", len(state.Entries), llmEndpointAccessLogsKeepEntries)
	}
	if state.TotalRequests != int64(llmEndpointAccessLogsKeepEntries+20) {
		t.Fatalf("total requests = %d, want %d", state.TotalRequests, llmEndpointAccessLogsKeepEntries+20)
	}
}

// The tenants must stay apart: the rows of one tenant are never shown to
// another one.
func TestLLMEndpointAccessLogsKeepTheTenantsApart(t *testing.T) {
	system, _, _ := newAccessLogTestSystem(t)
	resetLLMEndpointAccessLogAccumulator(t)
	ctx := context.Background()

	global := newLLMEndpointAccessLogStore()
	global.add(llmEndpointAccessLogEntry{Email: "global@example.com", ClientIP: "10.0.0.1", StatusCode: http.StatusOK})
	if err := flushLLMEndpointAccessLogs(ctx, system, global); err != nil {
		t.Fatalf("flush global access logs: %v", err)
	}
	tenantSystem := scopedSystemSettingsForTenant("tenant_a", system)
	tenant := newLLMEndpointAccessLogStore()
	tenant.add(llmEndpointAccessLogEntry{Email: "tenant@example.com", ClientIP: "10.0.0.2", StatusCode: http.StatusOK})
	if err := flushLLMEndpointAccessLogs(ctx, tenantSystem, tenant); err != nil {
		t.Fatalf("flush tenant access logs: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/admin/llm/access-logs?limit=10", nil)
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant_a"}))
	rec := httptest.NewRecorder()
	GetLLMEndpointAccessLogsHandler(system).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp llmEndpointAccessLogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Total != 1 || len(resp.Logs) != 1 || resp.Logs[0].Email != "tenant@example.com" {
		t.Fatalf("the tenant must not read the global rows: total=%d logs=%#v", resp.Total, resp.Logs)
	}
}
