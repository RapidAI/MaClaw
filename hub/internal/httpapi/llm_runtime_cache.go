package httpapi

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"golang.org/x/sync/singleflight"
)

// llmRuntimeCacheTTL bounds how long a cached registry survives without a
// invalidation signal. Registries are multi-MB JSON documents (tens of MB in
// production), so re-reading and re-unmarshalling on a short TTL dominates hub
// CPU when many machines poll service-account endpoints. Every mutation path
// (card store, provider config, credit billing, system-free, …) calls
// invalidateLLMRuntimeCaches, so a long TTL only delays convergence for
// changes written through paths that missed invalidation wiring.
const llmRuntimeCacheTTL = 60 * time.Second

type llmRuntimeCacheState struct {
	mu           sync.RWMutex
	generation   uint64
	providers    map[string]cachedLLMProviderRegistry
	services     map[string]cachedLLMServiceRegistry
	promptConfig map[string]cachedPromptCacheConfig
}

// llmRuntimeCacheGeneration returns the invalidation generation. A load
// captures it before reading storage and stores its result only when the
// generation is still the same, so an invalidation that lands while the load
// is in flight cannot be undone by the load writing a stale value afterwards.
func llmRuntimeCacheGeneration() uint64 {
	globalLLMRuntimeCache.mu.RLock()
	generation := globalLLMRuntimeCache.generation
	globalLLMRuntimeCache.mu.RUnlock()
	return generation
}

type cachedLLMProviderRegistry struct {
	loadedAt time.Time
	value    *im.LLMProviderRegistry
	err      error
}

type cachedLLMServiceRegistry struct {
	loadedAt time.Time
	value    *llmservice.Registry
	err      error
}

type cachedPromptCacheConfig struct {
	loadedAt time.Time
	value    HubLLMPromptCacheConfig
}

var globalLLMRuntimeCache = &llmRuntimeCacheState{
	providers:    map[string]cachedLLMProviderRegistry{},
	services:     map[string]cachedLLMServiceRegistry{},
	promptConfig: map[string]cachedPromptCacheConfig{},
}

// llmRegistryLoadFlights merges concurrent cache misses so a burst of
// requests for the same tenant loads and unmarshals the multi-MB registry
// once instead of once per request.
var (
	llmProviderRegistryLoadFlight singleflight.Group
	llmServiceRegistryLoadFlight  singleflight.Group
)

type loadedLLMProviderRegistryResult struct {
	reg *im.LLMProviderRegistry
	err error
}

type loadedLLMServiceRegistryResult struct {
	reg *llmservice.Registry
	err error
}

// loadCachedLLMProviderRegistryReadOnly returns the cached provider registry
// without a deep clone. Request admission, selection and forwarding only read
// provider definitions, limits and pricing; token usage is updated on an
// uncached copy by flushProviderUsage. Callers must not mutate the result.
func loadCachedLLMProviderRegistryReadOnly(ctx context.Context, system store.SystemSettingsRepository) (*im.LLMProviderRegistry, error) {
	if system == nil {
		return im.LoadLLMProviderRegistry(ctx, system)
	}
	if reg, err, ok := peekCachedLLMProviderRegistry(system); ok {
		return reg, err
	}
	key := llmRuntimeCacheKey(system)
	result, _, _ := llmProviderRegistryLoadFlight.Do(key, func() (any, error) {
		if reg, err, ok := peekCachedLLMProviderRegistry(system); ok {
			return loadedLLMProviderRegistryResult{reg: reg, err: err}, nil
		}
		generation := llmRuntimeCacheGeneration()
		reg, err := im.LoadLLMProviderRegistry(context.WithoutCancel(ctx), system)
		globalLLMRuntimeCache.mu.Lock()
		if globalLLMRuntimeCache.generation == generation {
			globalLLMRuntimeCache.providers[key] = cachedLLMProviderRegistry{loadedAt: time.Now(), value: reg, err: err}
		}
		globalLLMRuntimeCache.mu.Unlock()
		return loadedLLMProviderRegistryResult{reg: reg, err: err}, nil
	})
	loaded := result.(loadedLLMProviderRegistryResult)
	return loaded.reg, loaded.err
}

func loadCachedLLMProviderRegistry(ctx context.Context, system store.SystemSettingsRepository) (*im.LLMProviderRegistry, error) {
	if system == nil {
		return im.LoadLLMProviderRegistry(ctx, system)
	}
	if reg, err, ok := peekCachedLLMProviderRegistry(system); ok {
		return cloneLLMProviderRegistry(reg), err
	}
	key := llmRuntimeCacheKey(system)
	result, _, _ := llmProviderRegistryLoadFlight.Do(key, func() (any, error) {
		if reg, err, ok := peekCachedLLMProviderRegistry(system); ok {
			return loadedLLMProviderRegistryResult{reg: reg, err: err}, nil
		}
		generation := llmRuntimeCacheGeneration()
		// Detach from the requesting context so one caller's cancellation
		// cannot fail the shared load for every waiter; context values
		// (e.g. tenant identity) are preserved.
		reg, err := im.LoadLLMProviderRegistry(context.WithoutCancel(ctx), system)
		globalLLMRuntimeCache.mu.Lock()
		if globalLLMRuntimeCache.generation == generation {
			// The cache owns the freshly loaded registry; every caller gets
			// its own clone below. Cloning once for the cache and again for
			// the caller doubled the copy cost on every cold load.
			globalLLMRuntimeCache.providers[key] = cachedLLMProviderRegistry{loadedAt: time.Now(), value: reg, err: err}
		}
		globalLLMRuntimeCache.mu.Unlock()
		return loadedLLMProviderRegistryResult{reg: reg, err: err}, nil
	})
	loaded := result.(loadedLLMProviderRegistryResult)
	return cloneLLMProviderRegistry(loaded.reg), loaded.err
}

// peekCachedLLMProviderRegistry returns the cached registry without cloning.
// Callers must clone before handing it out.
func peekCachedLLMProviderRegistry(system store.SystemSettingsRepository) (*im.LLMProviderRegistry, error, bool) {
	if system == nil {
		return nil, nil, false
	}
	key := llmRuntimeCacheKey(system)
	now := time.Now()
	globalLLMRuntimeCache.mu.RLock()
	entry, ok := globalLLMRuntimeCache.providers[key]
	globalLLMRuntimeCache.mu.RUnlock()
	if !ok || now.Sub(entry.loadedAt) >= llmRuntimeCacheTTL {
		return nil, nil, false
	}
	return entry.value, entry.err, true
}

func loadCachedLLMServiceRegistryForViewer(ctx context.Context, system store.SystemSettingsRepository, userID, email string) (*llmservice.Registry, error) {
	reg, err := loadCachedLLMServiceRegistry(ctx, system)
	if err != nil || reg == nil {
		return reg, err
	}
	if !llmservice.NeedsNewUserLimitCardBackfill(reg, userID, email) {
		return reg, nil
	}
	issued, ensureErr := llmservice.EnsureNewUserLimitCardForUserID(ctx, system, userID, email)
	if ensureErr == nil && issued {
		invalidateLLMRuntimeCaches(system)
		if fresh, loadErr := loadCachedLLMServiceRegistry(ctx, system); loadErr == nil && fresh != nil {
			reg = fresh
		}
	}
	// No in-memory re-issue fallback here: EnsureNewUserLimitCardForUserID is
	// the idempotent, persisting path. Mutating the shared cached registry
	// without saving produced phantom grants that vanished on the next load.
	return reg, nil
}

func init() {
	llmservice.SetAfterServiceRegistrySave(func(system llmservice.SystemSettingsRepository) {
		repo, ok := system.(store.SystemSettingsRepository)
		if !ok || repo == nil {
			return
		}
		invalidateLLMRuntimeCaches(repo)
	})
}

func loadCachedLLMServiceRegistry(ctx context.Context, system store.SystemSettingsRepository) (*llmservice.Registry, error) {
	if system == nil {
		return llmservice.LoadRegistry(ctx, system)
	}
	if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
		return cloneLLMServiceRegistry(reg), err
	}
	key := llmRuntimeCacheKey(system)
	// Merge concurrent misses so the shared multi-MB load runs once; the load
	// detaches from the requesting context so one caller's cancellation cannot
	// fail it for every waiter. The registry lock is inside the flight so a
	// token-bank pull cannot commit between this load and the cache fill.
	result, _, _ := llmServiceRegistryLoadFlight.Do(key, func() (any, error) {
		if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
			return loadedLLMServiceRegistryResult{reg: reg, err: err}, nil
		}
		llmservice.LockServiceRegistryMutation()
		defer llmservice.UnlockServiceRegistryMutation()
		if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
			return loadedLLMServiceRegistryResult{reg: reg, err: err}, nil
		}
		return loadLLMServiceRegistryOnce(ctx, system, key)
	})
	loaded := result.(loadedLLMServiceRegistryResult)
	return cloneLLMServiceRegistry(loaded.reg), loaded.err
}

// loadCachedLLMServiceRegistryReadOnly returns the cached registry itself, not
// a clone. Callers must only read it (no Normalize, no slice writes, no
// mutating helpers). Request admission reads the multi-MB grant/catalog state
// several times without modifying it; avoiding a per-request deep clone keeps
// the hot path proportional to the request, not to the tenant's grant history.
func loadCachedLLMServiceRegistryReadOnly(ctx context.Context, system store.SystemSettingsRepository) (*llmservice.Registry, error) {
	if system == nil {
		return llmservice.LoadRegistry(ctx, system)
	}
	if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
		return reg, err
	}
	key := llmRuntimeCacheKey(system)
	result, _, _ := llmServiceRegistryLoadFlight.Do(key, func() (any, error) {
		if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
			return loadedLLMServiceRegistryResult{reg: reg, err: err}, nil
		}
		llmservice.LockServiceRegistryMutation()
		defer llmservice.UnlockServiceRegistryMutation()
		if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
			return loadedLLMServiceRegistryResult{reg: reg, err: err}, nil
		}
		return loadLLMServiceRegistryOnce(ctx, system, key)
	})
	loaded := result.(loadedLLMServiceRegistryResult)
	return loaded.reg, loaded.err
}

// loadCachedLLMServiceRegistryLocked is loadCachedLLMServiceRegistry for a
// caller that already holds the service-registry mutation lock. It must not
// enter the singleflight above: that flight takes the same lock.
func loadCachedLLMServiceRegistryLocked(ctx context.Context, system store.SystemSettingsRepository) (*llmservice.Registry, error) {
	if system == nil {
		return llmservice.LoadRegistry(ctx, system)
	}
	if reg, err, ok := peekCachedLLMServiceRegistry(system); ok {
		return cloneLLMServiceRegistry(reg), err
	}
	loaded, err := loadLLMServiceRegistryOnce(ctx, system, llmRuntimeCacheKey(system))
	if err != nil {
		return nil, err
	}
	return cloneLLMServiceRegistry(loaded.reg), loaded.err
}

// peekCachedLLMServiceRegistry returns the cached registry without cloning.
// Callers must clone before handing it out.
func peekCachedLLMServiceRegistry(system store.SystemSettingsRepository) (*llmservice.Registry, error, bool) {
	if system == nil {
		return nil, nil, false
	}
	key := llmRuntimeCacheKey(system)
	now := time.Now()
	globalLLMRuntimeCache.mu.RLock()
	entry, ok := globalLLMRuntimeCache.services[key]
	globalLLMRuntimeCache.mu.RUnlock()
	if !ok || now.Sub(entry.loadedAt) >= llmRuntimeCacheTTL {
		return nil, nil, false
	}
	return entry.value, entry.err, true
}

func loadLLMServiceRegistryOnce(ctx context.Context, system store.SystemSettingsRepository, key string) (loadedLLMServiceRegistryResult, error) {
	// Load the configuration plus grants/reservations without the settlement
	// ledger. The ledger is the largest part of the registry and only the
	// settlement path needs it; idempotency checks resolve entries through the
	// registry's ledger lookup instead of carrying the window in memory.
	// Ledger trimming is enforced by the SQL append path's retention window,
	// and queued-grant promotion runs in the background maintenance loop,
	// never on the request path.
	generation := llmRuntimeCacheGeneration()
	reg, err := llmservice.LoadServiceRegistry(context.WithoutCancel(ctx), system)
	globalLLMRuntimeCache.mu.Lock()
	if globalLLMRuntimeCache.generation == generation {
		// The cache owns the freshly loaded registry; every caller gets its
		// own clone at the load boundary. Avoiding a second clone here halves
		// the copy cost of a cold multi-MB registry load.
		globalLLMRuntimeCache.services[key] = cachedLLMServiceRegistry{loadedAt: time.Now(), value: reg, err: err}
	}
	globalLLMRuntimeCache.mu.Unlock()
	return loadedLLMServiceRegistryResult{reg: reg, err: err}, nil
}

func loadCachedHubLLMPromptCacheConfig(ctx context.Context, system store.SystemSettingsRepository) HubLLMPromptCacheConfig {
	if system == nil {
		return LoadHubLLMPromptCacheConfig(ctx, system)
	}
	key := llmRuntimeCacheKey(system)
	now := time.Now()
	globalLLMRuntimeCache.mu.RLock()
	entry, ok := globalLLMRuntimeCache.promptConfig[key]
	globalLLMRuntimeCache.mu.RUnlock()
	if ok && now.Sub(entry.loadedAt) < llmRuntimeCacheTTL {
		return entry.value
	}
	generation := llmRuntimeCacheGeneration()
	cfg := LoadHubLLMPromptCacheConfig(ctx, system)
	globalLLMRuntimeCache.mu.Lock()
	if globalLLMRuntimeCache.generation == generation {
		globalLLMRuntimeCache.promptConfig[key] = cachedPromptCacheConfig{loadedAt: now, value: cfg}
	}
	globalLLMRuntimeCache.mu.Unlock()
	return cfg
}

func invalidateLLMRuntimeCaches(system store.SystemSettingsRepository) {
	if system == nil {
		return
	}
	key := llmRuntimeCacheKey(system)
	globalLLMRuntimeCache.mu.Lock()
	globalLLMRuntimeCache.generation++
	delete(globalLLMRuntimeCache.providers, key)
	delete(globalLLMRuntimeCache.services, key)
	delete(globalLLMRuntimeCache.promptConfig, key)
	globalLLMRuntimeCache.mu.Unlock()
}

func invalidateLLMEntitlementCaches(system store.SystemSettingsRepository) {
	if system == nil {
		return
	}
	key := llmRuntimeCacheKey(system)
	globalLLMRuntimeCache.mu.Lock()
	globalLLMRuntimeCache.generation++
	delete(globalLLMRuntimeCache.providers, key)
	delete(globalLLMRuntimeCache.services, key)
	globalLLMRuntimeCache.mu.Unlock()
}

// llmRuntimeCacheKey returns a stable identity for a settings repository.
// Handlers wrap the root repository in per-request decorators
// (tenantScopedSystemSettings, userReferralMetricSystemSettings), so keying on
// the wrapper itself — or formatting a wrapper struct with %v — produces a new
// key per request and silently disables the cache. Unwrap to the root
// repository and key on its pointer plus the tenant scope.
func llmRuntimeCacheKey(system store.SystemSettingsRepository) string {
	if system == nil {
		return "<nil>"
	}
	tenantID := ""
	root := system
	for root != nil {
		switch v := root.(type) {
		case tenantScopedSystemSettings:
			if tenantID == "" {
				tenantID = v.tenantID
			}
			root = v.base
			continue
		case *tenantScopedSystemSettings:
			if tenantID == "" {
				tenantID = v.tenantID
			}
			root = v.base
			continue
		case userReferralMetricSystemSettings:
			root = v.SystemSettingsRepository
			continue
		case *userReferralMetricSystemSettings:
			root = v.SystemSettingsRepository
			continue
		}
		// Other packages wrap the root settings too (the app package's
		// background tenant scope, for example). Unwrap through the shared
		// GlobalSystemSettings/TenantID contract so those callers share the
		// request path's cache entries; otherwise every tenant of a foreign
		// wrapper type collides on one key.
		if wrapped, ok := root.(interface {
			GlobalSystemSettings() store.SystemSettingsRepository
		}); ok {
			if tenantID == "" {
				if scoped, ok := root.(interface{ TenantID() string }); ok {
					tenantID = strings.TrimSpace(scoped.TenantID())
				}
			}
			if next := wrapped.GlobalSystemSettings(); next != nil && next != root {
				root = next
				continue
			}
		}
		break
	}
	if root == nil {
		if tenantID == "" {
			return "<nil>"
		}
		return tenantID + "|<nil>"
	}
	rv := reflect.ValueOf(root)
	var ptr uintptr
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		ptr = rv.Pointer()
	}
	return fmt.Sprintf("%s|%T:%x", tenantID, root, ptr)
}

func cloneLLMProviderRegistry(reg *im.LLMProviderRegistry) *im.LLMProviderRegistry {
	if reg == nil {
		return nil
	}
	clone := *reg
	clone.Providers = make([]im.LLMProvider, len(reg.Providers))
	// Deep-copy each provider's mutable fields (presence-aware pricing,
	// schedule windows, extra body and drop list) so saving a normalized clone
	// can never rewrite slices/maps the cached registry still serves.
	for i, provider := range reg.Providers {
		clone.Providers[i] = provider
		clone.Providers[i].TokenPricing = provider.TokenPricing.Clone()
		clone.Providers[i].CreditMultiplierSchedule = cloneLLMCreditMultiplierWindows(provider.CreditMultiplierSchedule)
		clone.Providers[i].ExtraBody = cloneLLMExtraBody(provider.ExtraBody)
		clone.Providers[i].DropFields = append([]string(nil), provider.DropFields...)
	}
	clone.TokenUsage = corelib.FilterRemoteCodingToolTokenUsage(reg.TokenUsage)
	return &clone
}

func cloneLLMCreditMultiplierWindows(in []llmpool.CreditMultiplierWindow) []llmpool.CreditMultiplierWindow {
	if in == nil {
		return nil
	}
	out := make([]llmpool.CreditMultiplierWindow, len(in))
	for i, window := range in {
		out[i] = window
		out[i].Days = append([]int(nil), window.Days...)
	}
	return out
}

func cloneLLMExtraBody(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = cloneLLMExtraBodyValue(value)
	}
	return out
}

func cloneLLMExtraBodyValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		if typed == nil {
			return typed
		}
		out := make(map[string]any, len(typed))
		for key, nested := range typed {
			out[key] = cloneLLMExtraBodyValue(nested)
		}
		return out
	case []any:
		if typed == nil {
			return typed
		}
		out := make([]any, len(typed))
		for i, nested := range typed {
			out[i] = cloneLLMExtraBodyValue(nested)
		}
		return out
	default:
		return value
	}
}

func cloneLLMServiceRegistry(reg *llmservice.Registry) *llmservice.Registry {
	if reg == nil {
		return nil
	}
	clone := *reg
	clone.ModelServiceGroups = make([]llmservice.ModelServiceGroup, len(reg.ModelServiceGroups))
	for i, group := range reg.ModelServiceGroups {
		clone.ModelServiceGroups[i] = group
		clone.ModelServiceGroups[i].Routes = append([]llmpool.WorkloadRoute(nil), group.Routes...)
		clone.ModelServiceGroups[i].ExposedModels = append([]string(nil), group.ExposedModels...)
		clone.ModelServiceGroups[i].Models = make([]llmservice.ModelServiceModel, len(group.Models))
		for j, model := range group.Models {
			clone.ModelServiceGroups[i].Models[j] = model
			clone.ModelServiceGroups[i].Models[j].ProviderIDs = append([]string(nil), model.ProviderIDs...)
			clone.ModelServiceGroups[i].Models[j].CapabilityTags = append([]string(nil), model.CapabilityTags...)
			clone.ModelServiceGroups[i].Models[j].ProviderConfigs = make([]llmservice.ModelServiceProviderConfig, len(model.ProviderConfigs))
			for k, cfg := range model.ProviderConfigs {
				clone.ModelServiceGroups[i].Models[j].ProviderConfigs[k] = cfg
				clone.ModelServiceGroups[i].Models[j].ProviderConfigs[k].CapabilityTags = append([]string(nil), cfg.CapabilityTags...)
				// Token pricing carries presence-aware pointers and a schedule
				// slice; a shallow copy would let an admin edit on a clone
				// rewrite price state the cached snapshot still serves.
				clone.ModelServiceGroups[i].Models[j].ProviderConfigs[k].TokenPricing = cfg.TokenPricing.Clone()
			}
		}
	}
	clone.GlobalServiceGroupIDs = append([]string(nil), reg.GlobalServiceGroupIDs...)
	clone.GroupBindings = make([]llmservice.GroupBinding, len(reg.GroupBindings))
	for i, binding := range reg.GroupBindings {
		clone.GroupBindings[i] = binding
		clone.GroupBindings[i].ServiceGroupIDs = append([]string(nil), binding.ServiceGroupIDs...)
	}
	clone.UserBindings = make([]llmservice.UserBinding, len(reg.UserBindings))
	for i, binding := range reg.UserBindings {
		clone.UserBindings[i] = binding
		clone.UserBindings[i].ServiceGroupIDs = append([]string(nil), binding.ServiceGroupIDs...)
	}
	clone.Cards = append([]llmservice.RechargeCard(nil), reg.Cards...)
	for i := range clone.Cards {
		clone.Cards[i].ServiceGroupIDs = append([]string(nil), reg.Cards[i].ServiceGroupIDs...)
		if reg.Cards[i].RedeemedAt != nil {
			redeemed := *reg.Cards[i].RedeemedAt
			clone.Cards[i].RedeemedAt = &redeemed
		}
	}
	clone.Grants = append([]llmservice.Grant(nil), reg.Grants...)
	for i := range clone.Grants {
		if reg.Grants[i].UsageEvents != nil {
			clone.Grants[i].UsageEvents = append([]llmservice.CreditUsageEvent(nil), reg.Grants[i].UsageEvents...)
		}
	}
	// Reset vouchers and billing reservations are small and are normalized
	// in place, so the clone must own them: a shared element would let two
	// concurrent requests write the same timestamp at the same time.
	clone.ResetVouchers = append([]llmservice.ResetVoucher(nil), reg.ResetVouchers...)
	for i := range clone.ResetVouchers {
		if reg.ResetVouchers[i].RedeemedAt != nil {
			redeemed := *reg.ResetVouchers[i].RedeemedAt
			clone.ResetVouchers[i].RedeemedAt = &redeemed
		}
	}
	clone.BillingReservations = make([]llmservice.BillingReservation, len(reg.BillingReservations))
	for i, reservation := range reg.BillingReservations {
		clone.BillingReservations[i] = reservation
		clone.BillingReservations[i].ServiceGroupIDs = append([]string(nil), reservation.ServiceGroupIDs...)
	}
	if len(reg.BillingLedger) > 0 {
		clone.BillingLedger = make([]llmservice.BillingLedgerEntry, len(reg.BillingLedger))
		for i, entry := range reg.BillingLedger {
			clone.BillingLedger[i] = entry
			clone.BillingLedger[i].ServiceGroupIDs = append([]string(nil), entry.ServiceGroupIDs...)
			if entry.Pricing != nil {
				pricing := *entry.Pricing
				pricing.TokenPricing = entry.Pricing.TokenPricing.Clone()
				clone.BillingLedger[i].Pricing = &pricing
			}
		}
	} else {
		clone.BillingLedger = nil
	}
	if len(reg.UserBillingTimezones) > 0 {
		clone.UserBillingTimezones = make(map[string]string, len(reg.UserBillingTimezones))
		for email, timezone := range reg.UserBillingTimezones {
			clone.UserBillingTimezones[email] = timezone
		}
	} else {
		clone.UserBillingTimezones = nil
	}
	clone.DefaultNewUserLimitCard.ServiceGroupIDs = append([]string(nil), reg.DefaultNewUserLimitCard.ServiceGroupIDs...)
	clone.DefaultNewUserServiceGroups = append([]string(nil), reg.DefaultNewUserServiceGroups...)
	return &clone
}
