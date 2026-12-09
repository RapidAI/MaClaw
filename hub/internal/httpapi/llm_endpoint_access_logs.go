package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	llmEndpointAccessLogsKey     = "llm_endpoint_access_logs_v1"
	llmEndpointAccessLogsVersion = 1
	llmEndpointAccessLogsBodyLimit = 65535
	// The window and the address limit live in the store package, so the
	// SQLite repository and the HTTP layer always agree on them.
	llmEndpointAccessLogsKeepEntries  = store.LLMEndpointAccessLogsKeepEntries
	llmEndpointAccessLogMaxIPCounts   = store.LLMEndpointAccessLogMaxIPCounts
	llmEndpointAccessLogOtherIPBucket = store.LLMEndpointAccessLogOtherIPBucket
)

// llmEndpointAccessLogEntry is one access log entry.
//
// The type lives in the store package, so the SQLite repository and the HTTP
// layer share one shape and one set of field names.
type llmEndpointAccessLogEntry = store.LLMEndpointAccessLogEntry

type llmEndpointAccessLogStore struct {
	Version       int                         `json:"version"`
	TotalRequests int64                       `json:"total_requests"`
	IPCounts      map[string]int64            `json:"ip_counts,omitempty"`
	Entries       []llmEndpointAccessLogEntry `json:"entries,omitempty"`
}

type llmEndpointAccessLogSummary struct {
	TotalRequests   int64  `json:"total_requests"`
	UniqueIPCount   int    `json:"unique_ip_count"`
	LatestRequestAt string `json:"latest_request_at,omitempty"`
}

type llmEndpointAccessLogView struct {
	ID                string         `json:"id"`
	Email             string         `json:"email,omitempty"`
	ClientIP          string         `json:"client_ip,omitempty"`
	RequestedModel    string         `json:"requested_model,omitempty"`
	AuthorizedModel   string         `json:"authorized_model,omitempty"`
	ProviderID        string         `json:"provider_id,omitempty"`
	StatusCode        int            `json:"status_code"`
	ErrorCode         string         `json:"error_code,omitempty"`
	InputTokens       int64          `json:"input_tokens,omitempty"`
	OutputTokens      int64          `json:"output_tokens,omitempty"`
	TotalTokens       int64          `json:"total_tokens,omitempty"`
	CachedInputTokens int64          `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int64          `json:"cache_write_tokens,omitempty"`
	CacheUsageSource  string         `json:"cache_usage_source,omitempty"`
	UsageAnomaly      string         `json:"usage_anomaly,omitempty"`
	PricingSource     string         `json:"pricing_source,omitempty"`
	InputCostRMB      float64        `json:"input_cost_rmb,omitempty"`
	OutputCostRMB     float64        `json:"output_cost_rmb,omitempty"`
	CacheReadCostRMB  float64        `json:"cache_read_cost_rmb,omitempty"`
	CacheWriteCostRMB float64        `json:"cache_write_cost_rmb,omitempty"`
	TotalCostRMB      float64        `json:"total_cost_rmb,omitempty"`
	CreditMultiplier  float64        `json:"credit_multiplier,omitempty"`
	Credits           float64        `json:"credits,omitempty"`
	BillingRecorded   bool           `json:"billing_recorded,omitempty"`
	RequestBytes      int            `json:"request_bytes,omitempty"`
	RequestBody       string         `json:"request_body,omitempty"`
	CreatedAt         string         `json:"created_at"`
	Metadata          map[string]any `json:"metadata,omitempty"`
}

type llmEndpointAccessLogResponse struct {
	Summary llmEndpointAccessLogSummary `json:"summary"`
	Logs    []llmEndpointAccessLogView  `json:"logs"`
	Total   int                         `json:"total"`
	Offset  int                         `json:"offset"`
	Limit   int                         `json:"limit"`
}

type llmEndpointAccessLogAccumulator struct {
	mu       sync.Mutex
	once     sync.Once
	pending  map[store.SystemSettingsRepository]*llmEndpointAccessLogStore
	interval time.Duration
}

var globalLLMEndpointAccessLogAccumulator = &llmEndpointAccessLogAccumulator{
	pending:  map[store.SystemSettingsRepository]*llmEndpointAccessLogStore{},
	interval: 5 * time.Second,
}

func enqueueLLMEndpointAccessLog(system store.SystemSettingsRepository, entry llmEndpointAccessLogEntry) {
	if system == nil {
		return
	}
	globalLLMEndpointAccessLogAccumulator.start()
	globalLLMEndpointAccessLogAccumulator.enqueue(system, entry)
}

func (a *llmEndpointAccessLogAccumulator) start() {
	a.once.Do(func() {
		go func() {
			ticker := time.NewTicker(a.interval)
			defer ticker.Stop()
			for range ticker.C {
				a.flush(context.Background())
			}
		}()
	})
}

func (a *llmEndpointAccessLogAccumulator) enqueue(system store.SystemSettingsRepository, entry llmEndpointAccessLogEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	buf := a.pending[system]
	if buf == nil {
		buf = newLLMEndpointAccessLogStore()
		a.pending[system] = buf
	}
	buf.add(entry)
}

func (a *llmEndpointAccessLogAccumulator) flush(ctx context.Context) {
	a.mu.Lock()
	snapshot := a.pending
	a.pending = map[store.SystemSettingsRepository]*llmEndpointAccessLogStore{}
	a.mu.Unlock()
	for system, pending := range snapshot {
		if system == nil || pending == nil || pending.TotalRequests == 0 {
			continue
		}
		if err := flushLLMEndpointAccessLogs(ctx, system, pending); err != nil {
			a.requeue(system, pending)
		}
	}
}

func (a *llmEndpointAccessLogAccumulator) requeue(system store.SystemSettingsRepository, pending *llmEndpointAccessLogStore) {
	if system == nil || pending == nil || pending.TotalRequests == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.pending[system]
	if current == nil {
		current = newLLMEndpointAccessLogStore()
		a.pending[system] = current
	}
	mergeLLMEndpointAccessLogs(current, pending)
}

func (a *llmEndpointAccessLogAccumulator) snapshot(system store.SystemSettingsRepository) *llmEndpointAccessLogStore {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneLLMEndpointAccessLogStore(a.pending[system])
}

func newLLMEndpointAccessLogStore() *llmEndpointAccessLogStore {
	return &llmEndpointAccessLogStore{Version: llmEndpointAccessLogsVersion, IPCounts: map[string]int64{}, Entries: []llmEndpointAccessLogEntry{}}
}

func cloneLLMEndpointAccessLogStore(src *llmEndpointAccessLogStore) *llmEndpointAccessLogStore {
	if src == nil {
		return nil
	}
	clone := &llmEndpointAccessLogStore{
		Version:       src.Version,
		TotalRequests: src.TotalRequests,
		IPCounts:      map[string]int64{},
		Entries:       append([]llmEndpointAccessLogEntry(nil), src.Entries...),
	}
	for ip, count := range src.IPCounts {
		clone.IPCounts[ip] = count
	}
	return clone
}

func (s *llmEndpointAccessLogStore) add(entry llmEndpointAccessLogEntry) {
	if s == nil {
		return
	}
	if s.Version == 0 {
		s.Version = llmEndpointAccessLogsVersion
	}
	if s.IPCounts == nil {
		s.IPCounts = map[string]int64{}
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	entry.ID = strings.TrimSpace(entry.ID)
	if entry.ID == "" {
		entry.ID = llmEndpointAccessLogEntryID(entry.CreatedAt)
	}
	entry.Email = strings.ToLower(strings.TrimSpace(entry.Email))
	entry.ClientIP = strings.TrimSpace(entry.ClientIP)
	entry.RequestedModel = strings.TrimSpace(entry.RequestedModel)
	entry.AuthorizedModel = strings.TrimSpace(entry.AuthorizedModel)
	entry.ProviderID = strings.TrimSpace(entry.ProviderID)
	entry.ErrorCode = strings.TrimSpace(entry.ErrorCode)
	entry.RequestBody = trimLLMEndpointAccessLogBody(entry.RequestBody)
	s.TotalRequests++
	if entry.ClientIP != "" {
		s.IPCounts[entry.ClientIP]++
	}
	s.Entries = append(s.Entries, entry)
	pruneLLMEndpointAccessLogs(s)
}

// llmEndpointAccessLogIDSequence keeps the generated entry ids apart.
//
// The id of an entry is derived from its creation time, but the clock of a
// Windows host has a coarse resolution: two requests of the same tick would
// share an id, and the table stores one row per (tenant, id), so the second
// request would be dropped.
var llmEndpointAccessLogIDSequence atomic.Uint64

// llmEndpointAccessLogEntryID builds the id of one entry.
func llmEndpointAccessLogEntryID(createdAt time.Time) string {
	sequence := llmEndpointAccessLogIDSequence.Add(1) % 1000000
	return fmt.Sprintf("%s-%06d", createdAt.UTC().Format("20060102T150405.000000000"), sequence)
}

func pruneLLMEndpointAccessLogs(logs *llmEndpointAccessLogStore) {
	if logs == nil {
		return
	}
	if len(logs.Entries) > llmEndpointAccessLogsKeepEntries {
		overflow := len(logs.Entries) - llmEndpointAccessLogsKeepEntries
		copy(logs.Entries, logs.Entries[overflow:])
		for i := llmEndpointAccessLogsKeepEntries; i < len(logs.Entries); i++ {
			logs.Entries[i] = llmEndpointAccessLogEntry{}
		}
		logs.Entries = logs.Entries[:llmEndpointAccessLogsKeepEntries]
	}
	// The busiest addresses stay, the rest is summed into the synthetic
	// bucket. The rule lives in the store package, so the stored counters
	// and the counters of a merged document always agree.
	store.FoldLLMEndpointAccessLogIPCounts(logs.IPCounts)
}

func mergeLLMEndpointAccessLogs(dst, src *llmEndpointAccessLogStore) {
	if dst == nil || src == nil {
		return
	}
	if dst.IPCounts == nil {
		dst.IPCounts = map[string]int64{}
	}
	dst.TotalRequests += src.TotalRequests
	for ip, count := range src.IPCounts {
		dst.IPCounts[ip] += count
	}
	dst.Entries = append(dst.Entries, src.Entries...)
	sort.Slice(dst.Entries, func(i, j int) bool {
		return dst.Entries[i].CreatedAt.Before(dst.Entries[j].CreatedAt)
	})
	pruneLLMEndpointAccessLogs(dst)
}

// loadLLMEndpointAccessLogDocument reads the legacy JSON document of the
// access log of one tenant.
func loadLLMEndpointAccessLogDocument(ctx context.Context, system store.SystemSettingsRepository) (*llmEndpointAccessLogStore, error) {
	if system == nil {
		return newLLMEndpointAccessLogStore(), nil
	}
	raw, err := system.Get(ctx, llmEndpointAccessLogsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return newLLMEndpointAccessLogStore(), nil
	}
	var out llmEndpointAccessLogStore
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out.Version == 0 {
		out.Version = llmEndpointAccessLogsVersion
	}
	if out.IPCounts == nil {
		out.IPCounts = map[string]int64{}
	}
	if out.Entries == nil {
		out.Entries = []llmEndpointAccessLogEntry{}
	}
	pruneLLMEndpointAccessLogs(&out)
	return &out, nil
}

// saveLLMEndpointAccessLogs replaces the stored access log of one tenant.
//
// The table path writes the rows in one transaction; the document path is the
// fallback for a scope that has no repository.
func saveLLMEndpointAccessLogs(ctx context.Context, system store.SystemSettingsRepository, logs *llmEndpointAccessLogStore) error {
	if system == nil {
		return nil
	}
	if logs == nil {
		logs = newLLMEndpointAccessLogStore()
	}
	logs.Version = llmEndpointAccessLogsVersion
	if logs.IPCounts == nil {
		logs.IPCounts = map[string]int64{}
	}
	if logs.Entries == nil {
		logs.Entries = []llmEndpointAccessLogEntry{}
	}
	pruneLLMEndpointAccessLogs(logs)
	repo := llmEndpointAccessLogRepository(system)
	if repo == nil {
		data, err := json.Marshal(logs)
		if err != nil {
			return err
		}
		return system.Set(ctx, llmEndpointAccessLogsKey, string(data))
	}
	tenantID, _ := llmEndpointAccessLogScope(system)
	return repo.ReplaceLLMEndpointAccessLogs(ctx, tenantID, llmEndpointAccessLogBatch(logs))
}

// loadLLMEndpointAccessLogs reads the stored access log of one tenant.
//
// The table path reads the request bodies as well: the caller asked for the
// whole log. The admin view uses the snapshot instead, which reads only the
// rows it shows.
func loadLLMEndpointAccessLogs(ctx context.Context, system store.SystemSettingsRepository) (*llmEndpointAccessLogStore, error) {
	repo := llmEndpointAccessLogRepository(system)
	if repo == nil {
		return loadLLMEndpointAccessLogDocument(ctx, system)
	}
	tenantID, _ := llmEndpointAccessLogScope(system)
	if err := ensureLLMEndpointAccessLogsImported(ctx, system, repo, tenantID); err != nil {
		return nil, err
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	logs := newLLMEndpointAccessLogStore()
	logs.TotalRequests = state.TotalRequests
	logs.IPCounts = state.IPCounts
	logs.Entries = state.Entries
	ids := make([]string, 0, len(logs.Entries))
	for _, entry := range logs.Entries {
		ids = append(ids, entry.ID)
	}
	bodies, err := repo.LoadLLMEndpointAccessLogBodies(ctx, tenantID, ids)
	if err != nil {
		return nil, err
	}
	for i := range logs.Entries {
		if body, ok := bodies[logs.Entries[i].ID]; ok {
			logs.Entries[i].RequestBody = body
		}
	}
	return logs, nil
}

// flushLLMEndpointAccessLogs stores one batch of pending entries.
//
// The table path writes the pending entries, the per-address counters and the
// lifetime counter; it never reads or rewrites the whole log.
func flushLLMEndpointAccessLogs(ctx context.Context, system store.SystemSettingsRepository, pending *llmEndpointAccessLogStore) error {
	if pending == nil || pending.TotalRequests == 0 {
		return nil
	}
	repo := llmEndpointAccessLogRepository(system)
	if repo == nil {
		stored, err := loadLLMEndpointAccessLogDocument(ctx, system)
		if err != nil {
			return err
		}
		mergeLLMEndpointAccessLogs(stored, pending)
		return saveLLMEndpointAccessLogs(ctx, system, stored)
	}
	tenantID, _ := llmEndpointAccessLogScope(system)
	if err := ensureLLMEndpointAccessLogsImported(ctx, system, repo, tenantID); err != nil {
		return err
	}
	return repo.AppendLLMEndpointAccessLogs(ctx, tenantID, llmEndpointAccessLogBatch(pending))
}

// currentLLMEndpointAccessLogs returns the access log of one tenant, with the
// entries that are not written yet merged in.
func currentLLMEndpointAccessLogs(ctx context.Context, system store.SystemSettingsRepository) (*llmEndpointAccessLogStore, error) {
	snapshot, err := currentLLMEndpointAccessLogSnapshot(ctx, system)
	if err != nil {
		return nil, err
	}
	if err := snapshot.fillBodies(ctx, snapshot.Entries); err != nil {
		return nil, err
	}
	logs := newLLMEndpointAccessLogStore()
	logs.TotalRequests = snapshot.TotalRequests
	logs.IPCounts = snapshot.IPCounts
	logs.Entries = snapshot.Entries
	return logs, nil
}

func buildLLMEndpointAccessLogSummary(logs *llmEndpointAccessLogStore) llmEndpointAccessLogSummary {
	summary := llmEndpointAccessLogSummary{}
	if logs == nil {
		return summary
	}
	summary.TotalRequests = logs.TotalRequests
	summary.UniqueIPCount = len(logs.IPCounts)
	if _, ok := logs.IPCounts[llmEndpointAccessLogOtherIPBucket]; ok {
		// The synthetic "_other" bucket aggregates many IPs; it is not a
		// unique address and must not inflate the count.
		summary.UniqueIPCount--
	}
	if n := len(logs.Entries); n > 0 {
		summary.LatestRequestAt = logs.Entries[n-1].CreatedAt.UTC().Format(time.RFC3339)
	}
	return summary
}

func trimLLMEndpointAccessLogBody(body string) string {
	return trimLLMEndpointAccessLogBodyBytes([]byte(body))
}

func trimLLMEndpointAccessLogBodyBytes(body []byte) string {
	body = bytes.TrimSpace(body)
	if len(body) <= llmEndpointAccessLogsBodyLimit {
		return string(body)
	}
	return string(body[:llmEndpointAccessLogsBodyLimit]) + "\n...[truncated]"
}

func llmEndpointClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	for _, key := range []string{"X-Forwarded-For", "X-Real-IP"} {
		value := strings.TrimSpace(r.Header.Get(key))
		if value == "" {
			continue
		}
		if key == "X-Forwarded-For" && strings.Contains(value, ",") {
			value = strings.TrimSpace(strings.Split(value, ",")[0])
		}
		if value != "" {
			return value
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return strings.TrimSpace(host)
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func llmEndpointRequestedModel(body map[string]any) string {
	if body == nil {
		return ""
	}
	value, ok := body["model"]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprintf("%v", value))
}

func llmEndpointUpstreamHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Host)
}

func llmEndpointMetadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	value, ok := metadata[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprintf("%v", value))
}

type llmEndpointAccessLogFilter struct {
	ProviderID   string
	UpstreamHost string
	ClientIP     string
	Email        string
	Query        string
	CachedOnly   bool
	StartAt      time.Time
	EndAt        time.Time
}

func parseLLMEndpointAccessLogFilterTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func parseLLMEndpointAccessLogBool(raw string) bool {
	value := strings.TrimSpace(strings.ToLower(raw))
	switch value {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func filterLLMEndpointAccessLogs(entries []llmEndpointAccessLogEntry, filter llmEndpointAccessLogFilter) []llmEndpointAccessLogEntry {
	providerID := strings.ToLower(strings.TrimSpace(filter.ProviderID))
	upstreamHost := strings.ToLower(strings.TrimSpace(filter.UpstreamHost))
	clientIP := strings.ToLower(strings.TrimSpace(filter.ClientIP))
	email := strings.ToLower(strings.TrimSpace(filter.Email))
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	if providerID == "" && upstreamHost == "" && clientIP == "" && email == "" && query == "" && !filter.CachedOnly && filter.StartAt.IsZero() && filter.EndAt.IsZero() {
		return append([]llmEndpointAccessLogEntry(nil), entries...)
	}
	filtered := make([]llmEndpointAccessLogEntry, 0, len(entries))
	for _, item := range entries {
		if !filter.StartAt.IsZero() && item.CreatedAt.Before(filter.StartAt) {
			continue
		}
		if !filter.EndAt.IsZero() && item.CreatedAt.After(filter.EndAt) {
			continue
		}
		if providerID != "" && !strings.Contains(strings.ToLower(strings.TrimSpace(item.ProviderID)), providerID) {
			continue
		}
		if upstreamHost != "" && !strings.Contains(strings.ToLower(llmEndpointMetadataString(item.Metadata, "upstream_host")), upstreamHost) {
			continue
		}
		if clientIP != "" && !strings.Contains(strings.ToLower(strings.TrimSpace(item.ClientIP)), clientIP) {
			continue
		}
		if email != "" && !strings.Contains(strings.ToLower(strings.TrimSpace(item.Email)), email) {
			continue
		}
		if filter.CachedOnly && item.CachedInputTokens <= 0 && item.CacheWriteTokens <= 0 {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(strings.Join([]string{
				strings.TrimSpace(item.ProviderID),
				llmEndpointMetadataString(item.Metadata, "upstream_host"),
				strings.TrimSpace(item.ClientIP),
				strings.TrimSpace(item.Email),
				strings.TrimSpace(item.RequestedModel),
				strings.TrimSpace(item.AuthorizedModel),
				strings.TrimSpace(item.ErrorCode),
			}, "\n"))
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func buildLLMEndpointAccessLogSummaryFromEntries(totalRequests int64, entries []llmEndpointAccessLogEntry) llmEndpointAccessLogSummary {
	summary := llmEndpointAccessLogSummary{TotalRequests: totalRequests}
	if len(entries) == 0 {
		return summary
	}
	uniqueIPs := map[string]struct{}{}
	latest := entries[0].CreatedAt
	for _, entry := range entries {
		if ip := strings.TrimSpace(entry.ClientIP); ip != "" {
			uniqueIPs[ip] = struct{}{}
		}
		if entry.CreatedAt.After(latest) {
			latest = entry.CreatedAt
		}
	}
	summary.UniqueIPCount = len(uniqueIPs)
	if !latest.IsZero() {
		summary.LatestRequestAt = latest.UTC().Format(time.RFC3339)
	}
	return summary
}

func GetLLMEndpointAccessLogsHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		// The snapshot reads every column except the request body: the view
		// shows one page, and a body is tens of kilobytes.
		snapshot, err := currentLLMEndpointAccessLogSnapshot(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_ENDPOINT_ACCESS_LOG_LOAD_FAILED", err.Error())
			return
		}
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		offset, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("offset")))
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		if offset < 0 {
			offset = 0
		}
		entries := filterLLMEndpointAccessLogs(snapshot.Entries, llmEndpointAccessLogFilter{
			ProviderID:   r.URL.Query().Get("provider"),
			UpstreamHost: r.URL.Query().Get("upstream_host"),
			ClientIP:     r.URL.Query().Get("client_ip"),
			Email:        r.URL.Query().Get("email"),
			Query:        r.URL.Query().Get("q"),
			CachedOnly:   parseLLMEndpointAccessLogBool(r.URL.Query().Get("cached_only")),
			StartAt:      parseLLMEndpointAccessLogFilterTime(r.URL.Query().Get("start_at")),
			EndAt:        parseLLMEndpointAccessLogFilterTime(r.URL.Query().Get("end_at")),
		})
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].CreatedAt.After(entries[j].CreatedAt)
		})
		total := len(entries)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		page := entries[offset:end]
		// Only the rows of the page need their request body.
		if err := snapshot.fillBodies(r.Context(), page); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_ENDPOINT_ACCESS_LOG_LOAD_FAILED", err.Error())
			return
		}
		views := make([]llmEndpointAccessLogView, 0, len(page))
		for _, item := range page {
			totalCost := item.TotalCostRMB
			if item.InputCostRMB != 0 || item.OutputCostRMB != 0 || item.CacheReadCostRMB != 0 || item.CacheWriteCostRMB != 0 {
				totalCost = item.InputCostRMB + item.CacheReadCostRMB + item.CacheWriteCostRMB + item.OutputCostRMB
			}
			views = append(views, llmEndpointAccessLogView{
				ID:                item.ID,
				Email:             item.Email,
				ClientIP:          item.ClientIP,
				RequestedModel:    item.RequestedModel,
				AuthorizedModel:   item.AuthorizedModel,
				ProviderID:        item.ProviderID,
				StatusCode:        item.StatusCode,
				ErrorCode:         item.ErrorCode,
				InputTokens:       item.InputTokens,
				OutputTokens:      item.OutputTokens,
				TotalTokens:       item.TotalTokens,
				CachedInputTokens: item.CachedInputTokens,
				CacheWriteTokens:  item.CacheWriteTokens,
				CacheUsageSource:  item.CacheUsageSource,
				UsageAnomaly:      item.UsageAnomaly,
				PricingSource:     item.PricingSource,
				InputCostRMB:      item.InputCostRMB,
				OutputCostRMB:     item.OutputCostRMB,
				CacheReadCostRMB:  item.CacheReadCostRMB,
				CacheWriteCostRMB: item.CacheWriteCostRMB,
				TotalCostRMB:      totalCost,
				CreditMultiplier:  item.CreditMultiplier,
				Credits:           item.Credits,
				BillingRecorded:   item.BillingRecorded,
				RequestBytes:      item.RequestBytes,
				RequestBody:       item.RequestBody,
				CreatedAt:         item.CreatedAt.UTC().Format(time.RFC3339),
				Metadata:          item.Metadata,
			})
		}
		writeJSON(w, http.StatusOK, llmEndpointAccessLogResponse{
			Summary: buildLLMEndpointAccessLogSummaryFromEntries(int64(total), entries),
			Logs:    views,
			Total:   total,
			Offset:  offset,
			Limit:   limit,
		})
	}
}
