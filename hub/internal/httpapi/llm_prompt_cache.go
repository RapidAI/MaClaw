package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/llmcache"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type llmPromptCacheStore interface {
	Get(ctx context.Context, cacheKey string) (*store.LLMPromptCacheEntry, error)
	Put(ctx context.Context, entry *store.LLMPromptCacheEntry) error
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
	TrimDiskToBytes(ctx context.Context, maxBytes int64) (int64, error)
	Status(ctx context.Context, now time.Time) (*llmcache.Status, error)
}

type llmPromptCacheTenantContextKey struct{}

type cachedAuthorizedModelResponse struct {
	StatusCode        int                    `json:"status_code"`
	Body              json.RawMessage        `json:"body"`
	ProviderID        string                 `json:"provider_id"`
	ServiceGroupIDs   []string               `json:"service_group_ids,omitempty"`
	Usage             corelib.TokenUsageStat `json:"usage"`
	CachedAt          string                 `json:"cached_at,omitempty"`
	AuthorizedModel   string                 `json:"authorized_model,omitempty"`
	RequestedModel    string                 `json:"requested_model,omitempty"`
	OrderedProviders  []string               `json:"ordered_providers,omitempty"`
	NormalizedRequest json.RawMessage        `json:"normalized_request,omitempty"`
}

type llmPromptCacheRuntimeMetrics struct {
	CacheableRequests      int64            `json:"cacheable_requests"`
	BypassDisabled         int64            `json:"bypass_disabled"`
	BypassEmptyBody        int64            `json:"bypass_empty_body"`
	BypassStreaming        int64            `json:"bypass_streaming"`
	BypassMultiChoice      int64            `json:"bypass_multi_choice"`
	BypassTemperature      int64            `json:"bypass_temperature"`
	BypassTopP             int64            `json:"bypass_top_p"`
	BypassPresencePenalty  int64            `json:"bypass_presence_penalty"`
	BypassFrequencyPenalty int64            `json:"bypass_frequency_penalty"`
	BypassLogitBias        int64            `json:"bypass_logit_bias"`
	BypassStore            int64            `json:"bypass_store"`
	SingleflightSharedHits int64            `json:"singleflight_shared_hits"`
	SingleflightSavedCalls int64            `json:"singleflight_saved_calls"`
	BypassReasons          map[string]int64 `json:"bypass_reasons,omitempty"`
}

const llmPromptCacheMaintenanceMinInterval = 15 * time.Second

var globalLLMPromptCacheMaintenance struct {
	running atomic.Bool
	lastRun atomic.Int64
}

type llmPromptCacheMetricCounters struct {
	cacheableRequests      atomic.Int64
	bypassDisabled         atomic.Int64
	bypassEmptyBody        atomic.Int64
	bypassStreaming        atomic.Int64
	bypassMultiChoice      atomic.Int64
	bypassTemperature      atomic.Int64
	bypassTopP             atomic.Int64
	bypassPresencePenalty  atomic.Int64
	bypassFrequencyPenalty atomic.Int64
	bypassLogitBias        atomic.Int64
	bypassStore            atomic.Int64
	singleflightSharedHits atomic.Int64
	singleflightSavedCalls atomic.Int64
	// otherBypass tracks less common reject reasons (reason -> count).
	otherBypass sync.Map
}

var globalLLMPromptCacheMetrics llmPromptCacheMetricCounters

var tenantLLMPromptCacheMetrics struct {
	mu       sync.RWMutex
	counters map[string]*llmPromptCacheMetricCounters
}

func llmPromptCacheable(body map[string]any, cfg HubLLMPromptCacheConfig) bool {
	reason, cacheable := llmPromptCacheDecision(body, cfg)
	recordLLMPromptCacheDecision(reason, cacheable)
	return cacheable
}

func llmPromptCacheableForTenant(ctx context.Context, body map[string]any, cfg HubLLMPromptCacheConfig) bool {
	reason, cacheable := llmPromptCacheDecision(body, cfg)
	recordLLMPromptCacheDecisionForTenant(ctx, reason, cacheable)
	return cacheable
}

func llmPromptCacheDecision(body map[string]any, cfg HubLLMPromptCacheConfig) (string, bool) {
	decision := corelib.LLMPromptCacheable(body, hubPromptCacheOptions(cfg))
	return decision.Reason, decision.Cacheable
}

func recordLLMPromptCacheDecision(reason string, cacheable bool) {
	recordLLMPromptCacheDecisionOn(&globalLLMPromptCacheMetrics, reason, cacheable)
}

func recordLLMPromptCacheDecisionForTenant(ctx context.Context, reason string, cacheable bool) {
	recordLLMPromptCacheDecision(reason, cacheable)
	recordLLMPromptCacheDecisionOn(tenantLLMPromptCacheMetricCounters(llmPromptCacheTenant(ctx)), reason, cacheable)
}

func recordLLMPromptCacheDecisionOn(metrics *llmPromptCacheMetricCounters, reason string, cacheable bool) {
	if metrics == nil {
		return
	}
	if cacheable {
		metrics.cacheableRequests.Add(1)
		return
	}
	switch reason {
	case "disabled":
		metrics.bypassDisabled.Add(1)
	case "empty_body":
		metrics.bypassEmptyBody.Add(1)
	case "streaming":
		metrics.bypassStreaming.Add(1)
	case "multi_choice":
		metrics.bypassMultiChoice.Add(1)
	case "temperature":
		metrics.bypassTemperature.Add(1)
	case "top_p":
		metrics.bypassTopP.Add(1)
	case "presence_penalty":
		metrics.bypassPresencePenalty.Add(1)
	case "frequency_penalty":
		metrics.bypassFrequencyPenalty.Add(1)
	case "logit_bias":
		metrics.bypassLogitBias.Add(1)
	case "store":
		metrics.bypassStore.Add(1)
	default:
		if reason == "" {
			return
		}
		val, _ := metrics.otherBypass.LoadOrStore(reason, &atomic.Int64{})
		val.(*atomic.Int64).Add(1)
	}
}

func hubLLMPromptCacheRuntimeMetricsSnapshot() llmPromptCacheRuntimeMetrics {
	return llmPromptCacheRuntimeMetricsFromCounters(&globalLLMPromptCacheMetrics)
}

func hubLLMPromptCacheRuntimeMetricsSnapshotForTenant(tenantID string) llmPromptCacheRuntimeMetrics {
	return llmPromptCacheRuntimeMetricsFromCounters(tenantLLMPromptCacheMetricCounters(tenantID))
}

func llmPromptCacheRuntimeMetricsFromCounters(counters *llmPromptCacheMetricCounters) llmPromptCacheRuntimeMetrics {
	bypassReasons := map[string]int64{}
	addReason := func(name string, value int64) {
		if value > 0 {
			bypassReasons[name] = value
		}
	}
	if counters == nil {
		return llmPromptCacheRuntimeMetrics{}
	}
	metrics := llmPromptCacheRuntimeMetrics{
		CacheableRequests:      counters.cacheableRequests.Load(),
		BypassDisabled:         counters.bypassDisabled.Load(),
		BypassEmptyBody:        counters.bypassEmptyBody.Load(),
		BypassStreaming:        counters.bypassStreaming.Load(),
		BypassMultiChoice:      counters.bypassMultiChoice.Load(),
		BypassTemperature:      counters.bypassTemperature.Load(),
		BypassTopP:             counters.bypassTopP.Load(),
		BypassPresencePenalty:  counters.bypassPresencePenalty.Load(),
		BypassFrequencyPenalty: counters.bypassFrequencyPenalty.Load(),
		BypassLogitBias:        counters.bypassLogitBias.Load(),
		BypassStore:            counters.bypassStore.Load(),
		SingleflightSharedHits: counters.singleflightSharedHits.Load(),
		SingleflightSavedCalls: counters.singleflightSavedCalls.Load(),
	}
	addReason("disabled", metrics.BypassDisabled)
	addReason("empty_body", metrics.BypassEmptyBody)
	addReason("streaming", metrics.BypassStreaming)
	addReason("multi_choice", metrics.BypassMultiChoice)
	addReason("temperature", metrics.BypassTemperature)
	addReason("top_p", metrics.BypassTopP)
	addReason("presence_penalty", metrics.BypassPresencePenalty)
	addReason("frequency_penalty", metrics.BypassFrequencyPenalty)
	addReason("logit_bias", metrics.BypassLogitBias)
	addReason("store", metrics.BypassStore)
	counters.otherBypass.Range(func(key, value any) bool {
		reason, _ := key.(string)
		counter, _ := value.(*atomic.Int64)
		if reason == "" || counter == nil {
			return true
		}
		addReason(reason, counter.Load())
		return true
	})
	if len(bypassReasons) > 0 {
		metrics.BypassReasons = bypassReasons
	}
	return metrics
}

func tenantLLMPromptCacheMetricCounters(tenantID string) *llmPromptCacheMetricCounters {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	tenantLLMPromptCacheMetrics.mu.RLock()
	counters := tenantLLMPromptCacheMetrics.counters[tenantID]
	tenantLLMPromptCacheMetrics.mu.RUnlock()
	if counters != nil {
		return counters
	}
	tenantLLMPromptCacheMetrics.mu.Lock()
	defer tenantLLMPromptCacheMetrics.mu.Unlock()
	if tenantLLMPromptCacheMetrics.counters == nil {
		tenantLLMPromptCacheMetrics.counters = map[string]*llmPromptCacheMetricCounters{}
	}
	if counters = tenantLLMPromptCacheMetrics.counters[tenantID]; counters == nil {
		counters = &llmPromptCacheMetricCounters{}
		tenantLLMPromptCacheMetrics.counters[tenantID] = counters
	}
	return counters
}

func recordLLMPromptCacheSingleflightShared(ctx context.Context) {
	globalLLMPromptCacheMetrics.singleflightSharedHits.Add(1)
	globalLLMPromptCacheMetrics.singleflightSavedCalls.Add(1)
	tenantCounters := tenantLLMPromptCacheMetricCounters(llmPromptCacheTenant(ctx))
	tenantCounters.singleflightSharedHits.Add(1)
	tenantCounters.singleflightSavedCalls.Add(1)
}

func resetLLMPromptCacheMetricsForTest() {
	resetLLMPromptCacheMetricCounters(&globalLLMPromptCacheMetrics)
	tenantLLMPromptCacheMetrics.mu.Lock()
	tenantLLMPromptCacheMetrics.counters = map[string]*llmPromptCacheMetricCounters{}
	tenantLLMPromptCacheMetrics.mu.Unlock()
}

func resetLLMPromptCacheMetricCounters(counters *llmPromptCacheMetricCounters) {
	if counters == nil {
		return
	}
	counters.cacheableRequests.Store(0)
	counters.bypassDisabled.Store(0)
	counters.bypassEmptyBody.Store(0)
	counters.bypassStreaming.Store(0)
	counters.bypassMultiChoice.Store(0)
	counters.bypassTemperature.Store(0)
	counters.bypassTopP.Store(0)
	counters.bypassPresencePenalty.Store(0)
	counters.bypassFrequencyPenalty.Store(0)
	counters.bypassLogitBias.Store(0)
	counters.bypassStore.Store(0)
	counters.singleflightSharedHits.Store(0)
	counters.singleflightSavedCalls.Store(0)
	counters.otherBypass.Range(func(key, _ any) bool {
		counters.otherBypass.Delete(key)
		return true
	})
}

func llmPromptCacheKey(model *llmservice.AuthorizedModel, body map[string]any, externalModel string, cfg HubLLMPromptCacheConfig) (string, string, error) {
	if model == nil {
		return "", "", fmt.Errorf("authorized model is required")
	}
	return corelib.LLMPromptCacheKey(model.Name, externalModel, body, hubPromptCacheOptions(cfg))
}

func withLLMPromptCacheTenant(ctx context.Context, tenantID string) context.Context {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	return context.WithValue(ctx, llmPromptCacheTenantContextKey{}, tenantID)
}

func llmPromptCacheTenant(ctx context.Context) string {
	if ctx == nil {
		return store.DefaultTenantID
	}
	if tenantID, ok := ctx.Value(llmPromptCacheTenantContextKey{}).(string); ok && strings.TrimSpace(tenantID) != "" {
		return strings.TrimSpace(tenantID)
	}
	return store.DefaultTenantID
}

func tenantScopedLLMPromptCacheKey(ctx context.Context, cacheKey string) string {
	tenantID := llmPromptCacheTenant(ctx)
	if tenantID == store.DefaultTenantID || strings.TrimSpace(cacheKey) == "" {
		return cacheKey
	}
	return "tenant:" + tenantID + ":" + cacheKey
}

// hubPromptCachePlan holds the one-per-path cacheability decision, tenant
// scoped key and normalized request body so read, log and store do not each
// re-normalize large message arrays or re-count metrics.
type hubPromptCachePlan struct {
	cacheable      bool
	reason         string
	cacheKey       string
	inputHash      string
	normalizedBody map[string]any
}

func planHubPromptCache(ctx context.Context, cache llmPromptCacheStore, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, cfg HubLLMPromptCacheConfig, recordMetrics bool) (hubPromptCachePlan, error) {
	if cache == nil {
		return hubPromptCachePlan{}, nil
	}
	reason, cacheable := llmPromptCacheDecision(body, cfg)
	plan := hubPromptCachePlan{cacheable: cacheable, reason: reason}
	recordDecision := func(decisionReason string, decisionCacheable bool) {
		if recordMetrics {
			recordLLMPromptCacheDecisionForTenant(ctx, decisionReason, decisionCacheable)
		}
	}
	if !cacheable {
		recordDecision(reason, false)
		return plan, nil
	}
	if model == nil {
		return plan, fmt.Errorf("authorized model is required")
	}
	opts := hubPromptCacheOptions(cfg)
	normalizedBody := corelib.NormalizeLLMPromptCacheBody(body, opts)
	cacheKey, inputHash, err := corelib.LLMPromptCacheKeyFromNormalized(model.Name, externalModel, normalizedBody, opts)
	if err != nil {
		// Cache planning is best-effort: a key derivation failure degrades to
		// an uncacheable plan instead of failing the upstream LLM request.
		plan.cacheable = false
		plan.reason = "key_error:" + err.Error()
		recordDecision(plan.reason, false)
		return plan, nil
	}
	plan.cacheKey = tenantScopedLLMPromptCacheKey(ctx, cacheKey)
	plan.inputHash = inputHash
	plan.normalizedBody = normalizedBody
	recordDecision(reason, true)
	return plan, nil
}

func getCachedAuthorizedModelResponseWithPlan(ctx context.Context, cache llmPromptCacheStore, plan hubPromptCachePlan, externalModel string) ([]byte, int, string, []string, corelib.TokenUsageStat, bool, error) {
	if cache == nil || !plan.cacheable || strings.TrimSpace(plan.cacheKey) == "" {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	entry, err := cache.Get(ctx, plan.cacheKey)
	if err != nil {
		// Cache is best-effort: a read failure must fall through to upstream
		// instead of failing the LLM request.
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	if entry == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	var cached cachedAuthorizedModelResponse
	if err := json.Unmarshal(entry.Payload, &cached); err != nil {
		dropCorruptLLMPromptCacheEntry(ctx, cache, plan.cacheKey)
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	if cached.StatusCode <= 0 {
		dropCorruptLLMPromptCacheEntry(ctx, cache, plan.cacheKey)
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	if store := corelib.LLMPromptCacheShouldStore(cached.Body, cached.StatusCode); !store.Store {
		// Invalid or now-disallowed cached payloads (old tool-call entries,
		// non-2xx responses, oversized bodies) are dropped as a miss.
		dropCorruptLLMPromptCacheEntry(ctx, cache, plan.cacheKey)
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	respBody := corelib.OverrideOpenAIResponseModel(append([]byte(nil), cached.Body...), strings.TrimSpace(externalModel))
	return respBody, cached.StatusCode, strings.TrimSpace(cached.ProviderID), normalizeCacheServiceGroupIDs(cached.ServiceGroupIDs), cached.Usage, true, nil
}

// dropCorruptLLMPromptCacheEntry deletes one unusable entry when the store
// supports single-key deletion. The cache remains usable for later requests
// even when the backing store only implements the read/write interface.
func dropCorruptLLMPromptCacheEntry(ctx context.Context, cache llmPromptCacheStore, cacheKey string) {
	if cache == nil || strings.TrimSpace(cacheKey) == "" {
		return
	}
	if deleter, ok := cache.(interface {
		Delete(context.Context, string) error
	}); ok {
		_ = deleter.Delete(ctx, cacheKey)
	}
}

func getCachedAuthorizedModelResponse(ctx context.Context, cache llmPromptCacheStore, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, cfg HubLLMPromptCacheConfig) ([]byte, int, string, []string, corelib.TokenUsageStat, bool, error) {
	if cache == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, nil
	}
	plan, err := planHubPromptCache(ctx, cache, model, body, externalModel, cfg, true)
	if err != nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, err
	}
	return getCachedAuthorizedModelResponseWithPlan(ctx, cache, plan, externalModel)
}

func logHubAuthorizedModelPromptCacheEvent(ctx context.Context, event string, hit bool, model *llmservice.AuthorizedModel, externalModel, key, providerID, reason string, size int) {
	authorized := ""
	if model != nil {
		authorized = strings.TrimSpace(model.Name)
	}
	corelib.LogLLMPromptCacheEvent(corelib.LLMPromptCacheLogEvent{
		Component:      "hub",
		Event:          event,
		Hit:            hit,
		Protocol:       "openai",
		Provider:       providerID,
		Model:          authorized,
		RequestedModel: strings.TrimSpace(externalModel),
		Tenant:         llmPromptCacheTenant(ctx),
		Key:            key,
		Reason:         reason,
		Bytes:          size,
	})
}

func putCachedAuthorizedModelResponse(ctx context.Context, cache llmPromptCacheStore, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, respBody []byte, statusCode int, providerID string, serviceGroupIDs []string, usage corelib.TokenUsageStat, cfg HubLLMPromptCacheConfig) error {
	if cache == nil {
		return nil
	}
	plan, err := planHubPromptCache(ctx, cache, model, body, externalModel, cfg, true)
	if err != nil {
		return err
	}
	return putCachedAuthorizedModelResponseWithPlan(ctx, cache, plan, model, externalModel, respBody, statusCode, providerID, serviceGroupIDs, usage, cfg)
}

func putCachedAuthorizedModelResponseWithPlan(ctx context.Context, cache llmPromptCacheStore, plan hubPromptCachePlan, model *llmservice.AuthorizedModel, externalModel string, respBody []byte, statusCode int, providerID string, serviceGroupIDs []string, usage corelib.TokenUsageStat, cfg HubLLMPromptCacheConfig) error {
	if cache == nil || !plan.cacheable {
		return nil
	}
	if store := corelib.LLMPromptCacheShouldStore(respBody, statusCode); !store.Store {
		logHubAuthorizedModelPromptCacheEvent(ctx, "store_skipped", false, model, externalModel, plan.cacheKey, strings.TrimSpace(providerID), store.Reason, len(respBody))
		return nil
	}
	normalizedBody := plan.normalizedBody
	if normalizedBody == nil {
		normalizedBody = map[string]any{}
	}
	now := time.Now().UTC()
	orderedProviders := []string(nil)
	if model != nil {
		orderedProviders = llmservice.PeekProvidersForRequest(normalizedBody, model)
	}
	serviceGroupIDs = normalizeCacheServiceGroupIDs(serviceGroupIDs)
	normalizedPayload, err := json.Marshal(normalizedBody)
	if err != nil {
		return err
	}
	authorizedModel := ""
	if model != nil {
		authorizedModel = strings.TrimSpace(model.Name)
	}
	payload, err := json.Marshal(cachedAuthorizedModelResponse{
		StatusCode:        statusCode,
		Body:              append([]byte(nil), respBody...),
		ProviderID:        strings.TrimSpace(providerID),
		ServiceGroupIDs:   append([]string(nil), serviceGroupIDs...),
		Usage:             usage,
		CachedAt:          now.Format(time.RFC3339),
		AuthorizedModel:   authorizedModel,
		RequestedModel:    strings.TrimSpace(externalModel),
		OrderedProviders:  orderedProviders,
		NormalizedRequest: json.RawMessage(normalizedPayload),
	})
	if err != nil {
		return err
	}
	expiresAt := now.Add(time.Duration(cfg.TTLSeconds) * time.Second)
	entry := &store.LLMPromptCacheEntry{
		CacheKey:          plan.cacheKey,
		ProviderID:        strings.TrimSpace(providerID),
		Model:             authorizedModel,
		Kind:              "chat_completion_response",
		InputHash:         plan.inputHash,
		Payload:           payload,
		PayloadBytes:      int64(len(payload)),
		CachedInputTokens: usage.CachedInputTokens,
		CacheWriteTokens:  usage.CacheWriteTokens,
		CreatedAt:         now,
		AccessedAt:        now,
		ExpiresAt:         &expiresAt,
	}
	if err := cache.Put(ctx, entry); err != nil {
		logHubAuthorizedModelPromptCacheEvent(ctx, "store_failed", false, model, externalModel, plan.cacheKey, strings.TrimSpace(providerID), err.Error(), len(respBody))
		return err
	}
	logHubAuthorizedModelPromptCacheEvent(ctx, "stored", false, model, externalModel, plan.cacheKey, strings.TrimSpace(providerID), "", len(respBody))
	scheduleHubLLMPromptCacheMaintenance(cache, cfg)
	return nil
}

func anySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func mapFromPromptCacheAny(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	default:
		return nil
	}
}

func scheduleHubLLMPromptCacheMaintenance(cache llmPromptCacheStore, cfg HubLLMPromptCacheConfig) {
	if cache == nil {
		return
	}
	now := time.Now().UnixNano()
	lastRun := globalLLMPromptCacheMaintenance.lastRun.Load()
	if now-lastRun < int64(llmPromptCacheMaintenanceMinInterval) {
		return
	}
	if !globalLLMPromptCacheMaintenance.running.CompareAndSwap(false, true) {
		return
	}
	if !globalLLMPromptCacheMaintenance.lastRun.CompareAndSwap(lastRun, now) {
		globalLLMPromptCacheMaintenance.running.Store(false)
		return
	}
	go func() {
		defer globalLLMPromptCacheMaintenance.running.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		runHubLLMPromptCacheMaintenance(ctx, cache, cfg)
	}()
}

func runHubLLMPromptCacheMaintenance(ctx context.Context, cache llmPromptCacheStore, cfg HubLLMPromptCacheConfig) {
	if cache == nil {
		return
	}
	now := time.Now().UTC()
	_, _ = cache.DeleteExpired(ctx, now)
	_, _ = cache.TrimDiskToBytes(ctx, cfg.DiskMaxBytes)
}

func normalizePromptCacheBody(body map[string]any, cfg HubLLMPromptCacheConfig) map[string]any {
	return corelib.NormalizeLLMPromptCacheBody(body, hubPromptCacheOptions(cfg))
}

func hubPromptCacheOptions(cfg HubLLMPromptCacheConfig) corelib.LLMPromptCacheOptions {
	return corelib.LLMPromptCacheOptions{
		Enabled:                      cfg.Enabled,
		NormalizeDeterministicParams: cfg.NormalizeDeterministicParams,
		IgnoreModelField:             cfg.IgnoreModelField,
		IgnoreUserField:              cfg.IgnoreUserField,
		IgnoreMetadataField:          cfg.IgnoreMetadataField,
	}
}

func promptCacheStatusFromSource(ctx context.Context, cacheSource any) (*llmcache.Status, error) {
	switch source := cacheSource.(type) {
	case nil:
		return nil, nil
	case llmPromptCacheStore:
		return source.Status(ctx, time.Now().UTC())
	case store.LLMPromptCacheRepository:
		stats, err := source.Stats(ctx, time.Now().UTC())
		if err != nil || stats == nil {
			return nil, err
		}
		return &llmcache.Status{
			DiskEntries:      stats.Entries,
			DiskBytes:        stats.TotalBytes,
			DiskExpired:      stats.ExpiredEntries,
			DiskExpiredBytes: stats.ExpiredBytes,
			DiskHits:         stats.TotalHits,
		}, nil
	default:
		return nil, nil
	}
}

func firstPromptCacheStatusSource(sources []any) any {
	for _, source := range sources {
		if source != nil {
			return source
		}
	}
	return nil
}

func normalizeCacheServiceGroupIDs(serviceGroupIDs []string) []string {
	if len(serviceGroupIDs) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(serviceGroupIDs))
	for _, id := range serviceGroupIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
