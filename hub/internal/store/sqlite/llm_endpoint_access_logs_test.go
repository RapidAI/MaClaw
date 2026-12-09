package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// newLLMEndpointAccessLogTestRepo returns an access-log repository backed by
// a fresh SQLite database.
func newLLMEndpointAccessLogTestRepo(t *testing.T) (store.LLMEndpointAccessLogRepository, *Provider) {
	t.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "access-log.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	return NewLLMEndpointAccessLogRepository(provider.Write, provider.Read), provider
}

// accessLogTestEntry builds one entry with a distinct id and timestamp.
func accessLogTestEntry(index int) store.LLMEndpointAccessLogEntry {
	return store.LLMEndpointAccessLogEntry{
		ID:              fmt.Sprintf("entry-%04d", index),
		Email:           fmt.Sprintf("user%d@example.com", index),
		ClientIP:        fmt.Sprintf("10.0.%d.%d", index/256, index%256),
		RequestedModel:  "auto",
		AuthorizedModel: "auto",
		ProviderID:      "provider-a",
		StatusCode:      200,
		InputTokens:     10,
		OutputTokens:    5,
		TotalTokens:     15,
		BillingRecorded: true,
		RequestBytes:    32,
		RequestBody:     fmt.Sprintf(`{"model":"auto","index":%d}`, index),
		CreatedAt:       time.Unix(int64(index), 0).UTC(),
		Metadata:        map[string]any{"upstream_host": "api.provider-a.example"},
	}
}

// writeLegacyAccessLogRow stores a legacy JSON document in the settings
// table, exactly like the old flush did.
func writeLegacyAccessLogRow(t *testing.T, provider *Provider, key string, document map[string]any) {
	t.Helper()
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if _, err := provider.Write.Exec(
		"INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at",
		key,
		string(data),
		time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		t.Fatalf("write legacy row: %v", err)
	}
}

// legacyAccessLogValue reads the raw value of a settings row.
func legacyAccessLogValue(t *testing.T, provider *Provider, key string) string {
	t.Helper()
	var value string
	err := provider.Read.QueryRow("SELECT value_json FROM system_settings WHERE key = ?", key).Scan(&value)
	if err != nil {
		return ""
	}
	return value
}

// An entry must come back exactly as it was written, including its request
// body and its metadata.
func TestLLMEndpointAccessLogEntriesRoundTripThroughTheTables(t *testing.T) {
	repo, _ := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	entry := accessLogTestEntry(1)
	if err := repo.AppendLLMEndpointAccessLogs(ctx, store.DefaultTenantID, store.LLMEndpointAccessLogBatch{
		Entries:       []store.LLMEndpointAccessLogEntry{entry},
		IPCounts:      map[string]int64{entry.ClientIP: 1},
		TotalRequests: 1,
	}); err != nil {
		t.Fatalf("append access logs: %v", err)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if state.TotalRequests != 1 {
		t.Fatalf("total requests = %d, want 1", state.TotalRequests)
	}
	if got := state.IPCounts[entry.ClientIP]; got != 1 {
		t.Fatalf("ip count = %d, want 1", got)
	}
	if len(state.Entries) != 1 {
		t.Fatalf("entries len = %d, want 1", len(state.Entries))
	}
	stored := state.Entries[0]
	if stored.ID != entry.ID || stored.Email != entry.Email || stored.ProviderID != entry.ProviderID {
		t.Fatalf("unexpected entry: %+v", stored)
	}
	if stored.TotalTokens != 15 || stored.StatusCode != 200 || !stored.BillingRecorded {
		t.Fatalf("unexpected entry facts: %+v", stored)
	}
	if !stored.CreatedAt.Equal(entry.CreatedAt) {
		t.Fatalf("created at = %s, want %s", stored.CreatedAt, entry.CreatedAt)
	}
	if stored.Metadata["upstream_host"] != "api.provider-a.example" {
		t.Fatalf("metadata = %#v", stored.Metadata)
	}
	// A state read does not carry the request body: it is read back per row.
	if stored.RequestBody != "" {
		t.Fatalf("state read must not carry the request body: %q", stored.RequestBody)
	}
	bodies, err := repo.LoadLLMEndpointAccessLogBodies(ctx, store.DefaultTenantID, []string{entry.ID})
	if err != nil {
		t.Fatalf("load bodies: %v", err)
	}
	if bodies[entry.ID] != entry.RequestBody {
		t.Fatalf("body = %q, want %q", bodies[entry.ID], entry.RequestBody)
	}
}

// The window keeps the newest entries: the oldest ones fall out.
func TestLLMEndpointAccessLogKeepsTheNewestEntries(t *testing.T) {
	repo, _ := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	entries := make([]store.LLMEndpointAccessLogEntry, 0, 250)
	for i := 0; i < 250; i++ {
		entries = append(entries, accessLogTestEntry(i))
	}
	if err := repo.AppendLLMEndpointAccessLogs(ctx, store.DefaultTenantID, store.LLMEndpointAccessLogBatch{
		Entries:       entries,
		IPCounts:      map[string]int64{"10.0.0.1": 250},
		TotalRequests: 250,
	}); err != nil {
		t.Fatalf("append access logs: %v", err)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if len(state.Entries) != store.LLMEndpointAccessLogsKeepEntries {
		t.Fatalf("entries len = %d, want %d", len(state.Entries), store.LLMEndpointAccessLogsKeepEntries)
	}
	if state.Entries[0].ID != "entry-0050" {
		t.Fatalf("oldest kept entry = %s, want entry-0050", state.Entries[0].ID)
	}
	if state.Entries[len(state.Entries)-1].ID != "entry-0249" {
		t.Fatalf("newest kept entry = %s, want entry-0249", state.Entries[len(state.Entries)-1].ID)
	}
}

// The lifetime counter keeps counting after the entries fell out of the
// window.
func TestLLMEndpointAccessLogTotalRequestsSurvivesThePruning(t *testing.T) {
	repo, _ := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	entries := make([]store.LLMEndpointAccessLogEntry, 0, 250)
	for i := 0; i < 250; i++ {
		entries = append(entries, accessLogTestEntry(i))
	}
	if err := repo.AppendLLMEndpointAccessLogs(ctx, store.DefaultTenantID, store.LLMEndpointAccessLogBatch{
		Entries:       entries,
		IPCounts:      map[string]int64{"10.0.0.1": 250},
		TotalRequests: 250,
	}); err != nil {
		t.Fatalf("append access logs: %v", err)
	}
	if err := repo.AppendLLMEndpointAccessLogs(ctx, store.DefaultTenantID, store.LLMEndpointAccessLogBatch{
		Entries:       []store.LLMEndpointAccessLogEntry{accessLogTestEntry(250)},
		IPCounts:      map[string]int64{"10.0.0.1": 1},
		TotalRequests: 1,
	}); err != nil {
		t.Fatalf("append access logs: %v", err)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if state.TotalRequests != 251 {
		t.Fatalf("total requests = %d, want 251", state.TotalRequests)
	}
	if len(state.Entries) != store.LLMEndpointAccessLogsKeepEntries {
		t.Fatalf("entries len = %d, want %d", len(state.Entries), store.LLMEndpointAccessLogsKeepEntries)
	}
}

// The addresses that do not fit into the window are summed into the synthetic
// bucket, which is not a unique address.
func TestLLMEndpointAccessLogFoldsTheOverflowAddressesIntoOther(t *testing.T) {
	repo, _ := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	entries := make([]store.LLMEndpointAccessLogEntry, 0, 1500)
	counts := map[string]int64{}
	for i := 0; i < 1500; i++ {
		entry := accessLogTestEntry(i)
		entry.ClientIP = fmt.Sprintf("10.1.%d.%d", i/256, i%256)
		entries = append(entries, entry)
		counts[entry.ClientIP] = 1
	}
	if err := repo.AppendLLMEndpointAccessLogs(ctx, store.DefaultTenantID, store.LLMEndpointAccessLogBatch{
		Entries:       entries,
		IPCounts:      counts,
		TotalRequests: 1500,
	}); err != nil {
		t.Fatalf("append access logs: %v", err)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	realIPs := 0
	for ip := range state.IPCounts {
		if ip == store.LLMEndpointAccessLogOtherIPBucket {
			continue
		}
		realIPs++
	}
	if realIPs != store.LLMEndpointAccessLogMaxIPCounts {
		t.Fatalf("real ip count = %d, want %d", realIPs, store.LLMEndpointAccessLogMaxIPCounts)
	}
	if got := state.IPCounts[store.LLMEndpointAccessLogOtherIPBucket]; got != 500 {
		t.Fatalf("_other count = %d, want 500", got)
	}
}

// The legacy JSON document must be imported into the tables, and the settings
// row must be gone afterwards so the multi-megabyte blob is not kept around.
func TestLLMEndpointAccessLogImportsTheLegacyDocument(t *testing.T) {
	repo, provider := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	writeLegacyAccessLogRow(t, provider, "llm_endpoint_access_logs_v1", map[string]any{
		"version":        1,
		"total_requests": 7,
		"ip_counts":      map[string]any{"10.0.0.1": 3, "10.0.0.2": 4},
		"entries": []any{
			map[string]any{
				"id":            "legacy-1",
				"email":         "a@example.com",
				"client_ip":     "10.0.0.1",
				"provider_id":   "provider-a",
				"status_code":   200,
				"request_body":  `{"model":"auto"}`,
				"created_at":    "2026-01-02T03:04:05Z",
				"total_tokens":  15,
				"billing_recorded": true,
			},
		},
	})
	batch := store.LLMEndpointAccessLogBatch{
		Entries: []store.LLMEndpointAccessLogEntry{{
			ID:          "legacy-1",
			Email:       "a@example.com",
			ClientIP:    "10.0.0.1",
			ProviderID:  "provider-a",
			StatusCode:  200,
			TotalTokens: 15,
			RequestBody: `{"model":"auto"}`,
			CreatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		}},
		IPCounts:      map[string]int64{"10.0.0.1": 3, "10.0.0.2": 4},
		TotalRequests: 7,
	}
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 128, batch); err != nil {
		t.Fatalf("import legacy document: %v", err)
	}
	if got := legacyAccessLogValue(t, provider, "llm_endpoint_access_logs_v1"); got != "" {
		t.Fatalf("legacy row must be gone, got %q", got)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if state.TotalRequests != 7 {
		t.Fatalf("total requests = %d, want 7", state.TotalRequests)
	}
	if got := state.IPCounts["10.0.0.2"]; got != 4 {
		t.Fatalf("ip count = %d, want 4", got)
	}
	if len(state.Entries) != 1 || state.Entries[0].ID != "legacy-1" {
		t.Fatalf("unexpected entries: %#v", state.Entries)
	}
}

// A second import must not change anything.
func TestLLMEndpointAccessLogImportIsIdempotent(t *testing.T) {
	repo, provider := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	batch := store.LLMEndpointAccessLogBatch{
		Entries:       []store.LLMEndpointAccessLogEntry{accessLogTestEntry(1)},
		IPCounts:      map[string]int64{"10.0.0.1": 1},
		TotalRequests: 1,
	}
	writeLegacyAccessLogRow(t, provider, "llm_endpoint_access_logs_v1", map[string]any{"total_requests": 1})
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 64, batch); err != nil {
		t.Fatalf("import legacy document: %v", err)
	}
	first, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 64, batch); err != nil {
		t.Fatalf("import legacy document again: %v", err)
	}
	second, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if second.TotalRequests != first.TotalRequests {
		t.Fatalf("total requests = %d, want %d", second.TotalRequests, first.TotalRequests)
	}
	if len(second.Entries) != len(first.Entries) {
		t.Fatalf("entries len = %d, want %d", len(second.Entries), len(first.Entries))
	}
	if second.IPCounts["10.0.0.1"] != first.IPCounts["10.0.0.1"] {
		t.Fatalf("ip count = %d, want %d", second.IPCounts["10.0.0.1"], first.IPCounts["10.0.0.1"])
	}
}

// A legacy document that shows up after the first import must still be
// imported: it must not be dropped.
func TestLLMEndpointAccessLogImportKeepsALateLegacyDocument(t *testing.T) {
	repo, provider := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	first := store.LLMEndpointAccessLogBatch{
		Entries:       []store.LLMEndpointAccessLogEntry{accessLogTestEntry(1)},
		IPCounts:      map[string]int64{"10.0.0.1": 1},
		TotalRequests: 1,
	}
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 64, first); err != nil {
		t.Fatalf("import legacy document: %v", err)
	}
	// An older process writes the document again, with one more request.
	late := store.LLMEndpointAccessLogBatch{
		Entries:       []store.LLMEndpointAccessLogEntry{accessLogTestEntry(2)},
		IPCounts:      map[string]int64{"10.0.0.2": 1},
		TotalRequests: 2,
	}
	writeLegacyAccessLogRow(t, provider, "llm_endpoint_access_logs_v1", map[string]any{"total_requests": 2})
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 96, late); err != nil {
		t.Fatalf("import late legacy document: %v", err)
	}
	if got := legacyAccessLogValue(t, provider, "llm_endpoint_access_logs_v1"); got != "" {
		t.Fatalf("legacy row must be gone, got %q", got)
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if len(state.Entries) != 2 {
		t.Fatalf("entries len = %d, want 2", len(state.Entries))
	}
	if state.Entries[1].ID != "entry-0002" {
		t.Fatalf("late entry = %s, want entry-0002", state.Entries[1].ID)
	}
	// The counters describe the same requests, so they keep the larger value
	// instead of counting every request twice.
	if state.TotalRequests != 2 {
		t.Fatalf("total requests = %d, want 2", state.TotalRequests)
	}
	if got := state.IPCounts["10.0.0.1"]; got != 1 {
		t.Fatalf("ip count = %d, want 1", got)
	}
	if got := state.IPCounts["10.0.0.2"]; got != 1 {
		t.Fatalf("ip count = %d, want 1", got)
	}
}

// A failed import must leave the legacy row untouched, so the next load
// retries it.
func TestLLMEndpointAccessLogFailedImportLeavesTheLegacyRow(t *testing.T) {
	repo, provider := newLLMEndpointAccessLogTestRepo(t)
	ctx := context.Background()
	writeLegacyAccessLogRow(t, provider, "llm_endpoint_access_logs_v1", map[string]any{"total_requests": 3})
	// The metadata of the second entry cannot be stored, so the whole import
	// fails.
	batch := store.LLMEndpointAccessLogBatch{
		Entries: []store.LLMEndpointAccessLogEntry{
			accessLogTestEntry(1),
			{ID: "entry-0002", CreatedAt: time.Unix(2, 0).UTC(), Metadata: map[string]any{"broken": math.NaN()}},
		},
		IPCounts:      map[string]int64{"10.0.0.1": 1},
		TotalRequests: 2,
	}
	if err := repo.ImportLLMEndpointAccessLogs(ctx, store.DefaultTenantID, "llm_endpoint_access_logs_v1", 64, batch); err == nil {
		t.Fatal("import with an unstoreable entry must fail")
	}
	if got := legacyAccessLogValue(t, provider, "llm_endpoint_access_logs_v1"); got == "" {
		t.Fatal("legacy row must survive a failed import")
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load access log state: %v", err)
	}
	if len(state.Entries) != 0 || state.TotalRequests != 0 {
		t.Fatalf("a failed import must not write anything: entries=%d total=%d", len(state.Entries), state.TotalRequests)
	}
}
