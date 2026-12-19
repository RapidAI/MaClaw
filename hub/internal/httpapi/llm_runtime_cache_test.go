package httpapi

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// foreignTenantScopedSettings mimics the app package's background tenant
// wrapper: a separate type implementing the shared TenantID and
// GlobalSystemSettings contract.
type foreignTenantScopedSettings struct {
	store.SystemSettingsRepository
	root     store.SystemSettingsRepository
	tenantID string
}

func (s foreignTenantScopedSettings) TenantID() string { return s.tenantID }

func (s foreignTenantScopedSettings) GlobalSystemSettings() store.SystemSettingsRepository {
	return s.root
}

func TestLLMRuntimeCacheKeyUnwrapsForeignTenantScope(t *testing.T) {
	root := newTestLLMServiceSystemSettings()
	localA := tenantScopedSystemSettings{tenantID: "tenant_a", base: root}
	localB := tenantScopedSystemSettings{tenantID: "tenant_b", base: root}
	foreignA := foreignTenantScopedSettings{SystemSettingsRepository: root, root: root, tenantID: "tenant_a"}
	foreignB := foreignTenantScopedSettings{SystemSettingsRepository: root, root: root, tenantID: "tenant_b"}
	if got, want := llmRuntimeCacheKey(foreignA), llmRuntimeCacheKey(localA); got != want {
		t.Fatalf("foreign tenant key = %q, want request-path key %q", got, want)
	}
	if llmRuntimeCacheKey(foreignA) == llmRuntimeCacheKey(foreignB) {
		t.Fatalf("different tenants of a foreign wrapper collided on %q", llmRuntimeCacheKey(foreignA))
	}
	if llmRuntimeCacheKey(localA) == llmRuntimeCacheKey(localB) {
		t.Fatalf("different local tenants collided on %q", llmRuntimeCacheKey(localA))
	}
}

// gatedProviderSettings lets a test pause one registry read after it has
// returned the stored (old) value, to interleave an invalidation with an
// in-flight cache fill.
type gatedProviderSettings struct {
	store.SystemSettingsRepository
	root    store.SystemSettingsRepository
	key     string
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	armed   bool
}

func (s *gatedProviderSettings) GlobalSystemSettings() store.SystemSettingsRepository {
	return s.root
}

func (s *gatedProviderSettings) Get(ctx context.Context, key string) (string, error) {
	value, err := s.SystemSettingsRepository.Get(ctx, key)
	if key == s.key {
		s.mu.Lock()
		armed := s.armed
		if armed {
			s.armed = false
		}
		s.mu.Unlock()
		if armed {
			close(s.entered)
			<-s.release
		}
	}
	return value, err
}

func TestLLMRuntimeCacheDoesNotRefillAfterConcurrentInvalidation(t *testing.T) {
	ctx := context.Background()
	base := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(base)
	if err := im.SaveLLMProviderRegistry(ctx, base, &im.LLMProviderRegistry{Providers: []im.LLMProvider{{ID: "old", Model: "gpt-test"}}}); err != nil {
		t.Fatalf("save initial provider registry: %v", err)
	}
	invalidateLLMRuntimeCaches(base)

	gated := &gatedProviderSettings{
		SystemSettingsRepository: base,
		root:                     base,
		key:                      im.LLMProviderRegistryKey,
		entered:                  make(chan struct{}),
		release:                  make(chan struct{}),
		armed:                    true,
	}
	errs := make(chan error, 1)
	go func() {
		_, err := loadCachedLLMProviderRegistry(ctx, gated)
		errs <- err
	}()
	<-gated.entered
	if err := im.SaveLLMProviderRegistry(ctx, base, &im.LLMProviderRegistry{Providers: []im.LLMProvider{{ID: "new", Model: "gpt-test"}}}); err != nil {
		t.Fatalf("save updated provider registry: %v", err)
	}
	invalidateLLMRuntimeCaches(base)
	close(gated.release)
	if err := <-errs; err != nil {
		t.Fatalf("in-flight load: %v", err)
	}
	loaded, err := loadCachedLLMProviderRegistry(ctx, base)
	if err != nil {
		t.Fatalf("reload provider registry: %v", err)
	}
	if len(loaded.Providers) != 1 || loaded.Providers[0].ID != "new" {
		t.Fatalf("cache refilled with stale provider after invalidation: %+v", loaded.Providers)
	}
}

func TestLLMRuntimeCacheAvoidsRepeatedSettingsReads(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := im.SaveLLMProviderRegistry(ctx, system, &im.LLMProviderRegistry{Providers: []im.LLMProvider{{ID: "provider-a", Model: "gpt-test"}}}); err != nil {
		t.Fatalf("save provider registry: %v", err)
	}
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "group-a", Name: "Group A", Models: []llmservice.ModelServiceModel{{Name: "auto", ProviderIDs: []string{"provider-a"}}}}}, GlobalServiceGroupIDs: []string{"group-a"}}); err != nil {
		t.Fatalf("save service registry: %v", err)
	}
	if _, err := SaveHubLLMPromptCacheConfig(ctx, system, HubLLMPromptCacheConfig{Enabled: true, TTLSeconds: 99, MemoryMaxEntries: 8, MemoryMaxBytes: 1024, DiskMaxBytes: 2048}); err != nil {
		t.Fatalf("save prompt cache config: %v", err)
	}

	system.ResetGetCounts()
	invalidateLLMRuntimeCaches(system)

	for i := 0; i < 2; i++ {
		if _, err := loadCachedLLMProviderRegistry(ctx, system); err != nil {
			t.Fatalf("load provider registry #%d: %v", i+1, err)
		}
		if _, err := loadCachedLLMServiceRegistry(ctx, system); err != nil {
			t.Fatalf("load service registry #%d: %v", i+1, err)
		}
		cfg := loadCachedHubLLMPromptCacheConfig(ctx, system)
		if cfg.TTLSeconds != 99 {
			t.Fatalf("prompt cache ttl = %d, want 99", cfg.TTLSeconds)
		}
	}

	if got := system.GetCount(im.LLMProviderRegistryKey); got != 1 {
		t.Fatalf("provider registry Get count = %d, want 1", got)
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("service registry Get count = %d, want 1", got)
	}
	if got := system.GetCount(hubLLMPromptCacheConfigKey); got != 1 {
		t.Fatalf("prompt cache config Get count = %d, want 1", got)
	}
}

func TestLLMRuntimeCacheReturnsClones(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := im.SaveLLMProviderRegistry(ctx, system, &im.LLMProviderRegistry{Providers: []im.LLMProvider{{ID: "provider-a", Model: "gpt-test"}}}); err != nil {
		t.Fatalf("save provider registry: %v", err)
	}
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "group-a", Name: "Group A", Models: []llmservice.ModelServiceModel{{Name: "auto", ProviderIDs: []string{"provider-a"}}}}}, GlobalServiceGroupIDs: []string{"group-a"}}); err != nil {
		t.Fatalf("save service registry: %v", err)
	}

	system.ResetGetCounts()
	invalidateLLMRuntimeCaches(system)

	providerReg1, err := loadCachedLLMProviderRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load provider registry: %v", err)
	}
	providerReg1.Providers[0].Model = "mutated"
	providerReg2, err := loadCachedLLMProviderRegistry(ctx, system)
	if err != nil {
		t.Fatalf("reload provider registry: %v", err)
	}
	if providerReg2.Providers[0].Model != "gpt-test" {
		t.Fatalf("provider cache returned shared mutable state: %#v", providerReg2.Providers[0])
	}
	if got := system.GetCount(im.LLMProviderRegistryKey); got != 1 {
		t.Fatalf("provider registry Get count = %d, want 1", got)
	}

	serviceReg1, err := loadCachedLLMServiceRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load service registry: %v", err)
	}
	group1 := serviceReg1.FindModelServiceGroup("group-a")
	if group1 == nil || len(group1.Models) == 0 || len(group1.Models[0].ProviderIDs) == 0 {
		t.Fatalf("service registry missing expected model group: %#v", serviceReg1.ModelServiceGroups)
	}
	group1.Models[0].ProviderIDs[0] = "mutated"
	serviceReg1.GlobalServiceGroupIDs[0] = "mutated-global"
	serviceReg2, err := loadCachedLLMServiceRegistry(ctx, system)
	if err != nil {
		t.Fatalf("reload service registry: %v", err)
	}
	group2 := serviceReg2.FindModelServiceGroup("group-a")
	if group2 == nil || len(group2.Models) == 0 || len(group2.Models[0].ProviderIDs) == 0 {
		t.Fatalf("reloaded service registry missing expected model group: %#v", serviceReg2.ModelServiceGroups)
	}
	if group2.Models[0].ProviderIDs[0] != "provider-a" {
		t.Fatalf("service cache returned shared mutable state: %#v", group2.Models[0].ProviderIDs)
	}
	if len(serviceReg2.GlobalServiceGroupIDs) != 1 || serviceReg2.GlobalServiceGroupIDs[0] != "group-a" {
		t.Fatalf("service cache returned shared global groups: %#v", serviceReg2.GlobalServiceGroupIDs)
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("service registry Get count = %d, want 1", got)
	}
}

func TestLLMRuntimeCacheFiltersRemoteCodingToolUsagePollution(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := im.SaveLLMProviderRegistry(ctx, system, &im.LLMProviderRegistry{
		Providers: []im.LLMProvider{{ID: "provider-a", Model: "gpt-test"}},
		TokenUsage: map[string]*corelib.TokenUsageStat{
			"codex:gpt-5.4": {InputTokens: 1200, OutputTokens: 80, TotalTokens: 1280, Requests: 1},
			"provider-a":    {InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Requests: 1},
		},
	}); err != nil {
		t.Fatalf("save provider registry: %v", err)
	}

	providerReg, err := loadCachedLLMProviderRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load provider registry: %v", err)
	}
	if _, ok := providerReg.TokenUsage["codex:gpt-5.4"]; ok {
		t.Fatalf("remote coding tool usage key should be filtered from runtime cache clone: %#v", providerReg.TokenUsage)
	}
	if stat := providerReg.TokenUsage["provider-a"]; stat == nil || stat.TotalTokens != 15 || stat.Requests != 1 {
		t.Fatalf("normal provider usage missing from runtime cache clone: %#v", stat)
	}
}

func TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if _, err := SaveHubLLMPromptCacheConfig(ctx, system, HubLLMPromptCacheConfig{Enabled: true, TTLSeconds: 30, MemoryMaxEntries: 4, MemoryMaxBytes: 512, DiskMaxBytes: 1024}); err != nil {
		t.Fatalf("save initial prompt cache config: %v", err)
	}

	system.ResetGetCounts()
	invalidateLLMRuntimeCaches(system)

	cfg := loadCachedHubLLMPromptCacheConfig(ctx, system)
	if cfg.TTLSeconds != 30 {
		t.Fatalf("initial ttl = %d, want 30", cfg.TTLSeconds)
	}
	if got := system.GetCount(hubLLMPromptCacheConfigKey); got != 1 {
		t.Fatalf("prompt cache config Get count after first load = %d, want 1", got)
	}

	if _, err := SaveHubLLMPromptCacheConfig(ctx, system, HubLLMPromptCacheConfig{Enabled: true, TTLSeconds: 45, MemoryMaxEntries: 4, MemoryMaxBytes: 512, DiskMaxBytes: 1024}); err != nil {
		t.Fatalf("save updated prompt cache config: %v", err)
	}
	cfg = loadCachedHubLLMPromptCacheConfig(ctx, system)
	if cfg.TTLSeconds != 45 {
		t.Fatalf("updated ttl = %d, want 45", cfg.TTLSeconds)
	}
	if got := system.GetCount(hubLLMPromptCacheConfigKey); got != 2 {
		t.Fatalf("prompt cache config Get count after invalidated reload = %d, want 2", got)
	}
}

func TestTokenBankGrantInvalidatesServiceRegistryCache(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "paid", Name: "Paid"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCachedLLMServiceRegistry(ctx, system); err != nil {
		t.Fatal(err)
	}
	if _, created, err := llmservice.IssueTokenBankGrant(ctx, system, "user-1", "owner@example.com", "paid", "req-cache", 1_000_000); err != nil || !created {
		t.Fatalf("issue grant created=%v err=%v", created, err)
	}
	reg, err := loadCachedLLMServiceRegistry(ctx, system)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, grant := range reg.Grants {
		if grant.Source == llmservice.TokenBankGrantSource && grant.CardID == "tbk:req-cache" {
			found = true
			if grant.CreditsTotal != 1 {
				t.Fatalf("credits = %v, want 1", grant.CreditsTotal)
			}
		}
	}
	if !found {
		t.Fatalf("cached registry missing token-bank grant: %+v", reg.Grants)
	}
}

// The cached registry clone used to share the reset-voucher and billing-
// reservation slices with the cached copy. Both are normalized in place, so
// two concurrent requests wrote the same timestamp at the same time. The
// clone must own them.
func TestCloneLLMProviderRegistryOwnsNestedMutableFields(t *testing.T) {
	price := func(v float64) *float64 { return &v }
	source := &im.LLMProviderRegistry{
		Providers: []im.LLMProvider{{
			ID:   "p1",
			Name: "Provider 1",
			TokenPricing: llmpool.TokenPricing{
				CacheReadCreditsPer10K: price(2),
				PriceSchedule:          []llmpool.TokenPriceWindow{{ID: "w1", Days: []int{1, 2}}},
			},
			CreditMultiplierSchedule: []llmpool.CreditMultiplierWindow{{Days: []int{3}, Start: "22:00", End: "08:00", Multiplier: 0.5}},
			ExtraBody: map[string]any{
				"reasoning_effort": "none",
				"nested":           map[string]any{"keep": []any{"a", map[string]any{"b": "c"}}},
			},
			DropFields: []string{"thinking"},
		}},
	}
	clone := cloneLLMProviderRegistry(source)
	clone.Providers[0].Name = "Clone"
	*clone.Providers[0].TokenPricing.CacheReadCreditsPer10K = 99
	clone.Providers[0].TokenPricing.PriceSchedule[0].Days[0] = 99
	clone.Providers[0].CreditMultiplierSchedule[0].Days[0] = 99
	clone.Providers[0].ExtraBody["reasoning_effort"] = "high"
	clone.Providers[0].ExtraBody["nested"].(map[string]any)["keep"].([]any)[1].(map[string]any)["b"] = "mutated"
	clone.Providers[0].DropFields[0] = "mutated"

	orig := source.Providers[0]
	if orig.Name != "Provider 1" {
		t.Fatalf("source name changed: %q", orig.Name)
	}
	if got := *orig.TokenPricing.CacheReadCreditsPer10K; got != 2 {
		t.Fatalf("token pricing cache read = %v, want 2", got)
	}
	if got := orig.TokenPricing.PriceSchedule[0].Days[0]; got != 1 {
		t.Fatalf("token pricing schedule day = %d, want 1", got)
	}
	if got := orig.CreditMultiplierSchedule[0].Days[0]; got != 3 {
		t.Fatalf("credit multiplier schedule day = %d, want 3", got)
	}
	if got := orig.ExtraBody["reasoning_effort"]; got != "none" {
		t.Fatalf("extra body reasoning_effort = %v, want none", got)
	}
	if got := orig.ExtraBody["nested"].(map[string]any)["keep"].([]any)[1].(map[string]any)["b"]; got != "c" {
		t.Fatalf("nested extra body value = %v, want c", got)
	}
	if got := orig.DropFields[0]; got != "thinking" {
		t.Fatalf("drop fields = %v, want thinking", got)
	}
}

func TestCloneLLMServiceRegistryOwnsNestedMutableFields(t *testing.T) {
	now := time.Now().UTC()
	price := func(v float64) *float64 { return &v }
	source := &llmservice.Registry{
		Cards: []llmservice.RechargeCard{{
			ID:              "c1",
			ServiceGroupIDs: []string{"group-a"},
			RedeemedAt:      &now,
		}},
		Grants: []llmservice.Grant{{
			ID:          "g1",
			UsageEvents: []llmservice.CreditUsageEvent{{OccurredAt: now, CreditsUsed: 1}},
		}},
		ResetVouchers: []llmservice.ResetVoucher{{ID: "v1", IssuedAt: now, RedeemedAt: &now}},
		UserBillingTimezones: map[string]string{
			"a@example.com": "Asia/Shanghai",
		},
		DefaultNewUserLimitCard: llmservice.NewUserLimitCard{ServiceGroupIDs: []string{"group-a"}},
		BillingLedger: []llmservice.BillingLedgerEntry{{
			RequestID:       "req-1",
			ServiceGroupIDs: []string{"group-a"},
			Pricing: &llmpool.ResolvedTokenPricing{
				TokenPricing: llmpool.TokenPricing{CacheReadCreditsPer10K: price(2), PriceSchedule: []llmpool.TokenPriceWindow{{ID: "w1", Days: []int{1}}}},
			},
		}},
		ModelServiceGroups: []llmservice.ModelServiceGroup{{
			ID: "group-a",
			Models: []llmservice.ModelServiceModel{{
				Name: "auto",
				ProviderConfigs: []llmservice.ModelServiceProviderConfig{{
					ProviderID:     "p1",
					CapabilityTags: []string{"chat"},
					TokenPricing:   llmpool.TokenPricing{CacheReadCreditsPer10K: price(3), PriceSchedule: []llmpool.TokenPriceWindow{{ID: "w2", Days: []int{2}}}},
				}},
			}},
		}},
	}

	clone := cloneLLMServiceRegistry(source)
	clone.Cards[0].ServiceGroupIDs[0] = "mutated-card-group"
	*clone.Cards[0].RedeemedAt = now.Add(time.Hour)
	clone.Grants[0].UsageEvents[0].CreditsUsed = 99
	*clone.ResetVouchers[0].RedeemedAt = now.Add(2 * time.Hour)
	clone.UserBillingTimezones["a@example.com"] = "UTC"
	clone.DefaultNewUserLimitCard.ServiceGroupIDs[0] = "mutated-limit-group"
	clone.BillingLedger[0].ServiceGroupIDs[0] = "mutated-ledger-group"
	*clone.BillingLedger[0].Pricing.CacheReadCreditsPer10K = 99
	clone.BillingLedger[0].Pricing.PriceSchedule[0].Days[0] = 99
	*clone.ModelServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing.CacheReadCreditsPer10K = 99
	clone.ModelServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing.PriceSchedule[0].Days[0] = 99

	if got := source.Cards[0].ServiceGroupIDs[0]; got != "group-a" {
		t.Fatalf("card service group = %q, want group-a", got)
	}
	if !source.Cards[0].RedeemedAt.Equal(now) {
		t.Fatalf("card redeemed_at = %v, want %v", source.Cards[0].RedeemedAt, now)
	}
	if got := source.Grants[0].UsageEvents[0].CreditsUsed; got != 1 {
		t.Fatalf("grant usage event credits = %v, want 1", got)
	}
	if !source.ResetVouchers[0].RedeemedAt.Equal(now) {
		t.Fatalf("voucher redeemed_at = %v, want %v", source.ResetVouchers[0].RedeemedAt, now)
	}
	if got := source.UserBillingTimezones["a@example.com"]; got != "Asia/Shanghai" {
		t.Fatalf("timezone = %q, want Asia/Shanghai", got)
	}
	if got := source.DefaultNewUserLimitCard.ServiceGroupIDs[0]; got != "group-a" {
		t.Fatalf("limit card group = %q, want group-a", got)
	}
	if got := source.BillingLedger[0].ServiceGroupIDs[0]; got != "group-a" {
		t.Fatalf("ledger service group = %q, want group-a", got)
	}
	if got := *source.BillingLedger[0].Pricing.CacheReadCreditsPer10K; got != 2 {
		t.Fatalf("ledger pricing cache read = %v, want 2", got)
	}
	if got := source.BillingLedger[0].Pricing.PriceSchedule[0].Days[0]; got != 1 {
		t.Fatalf("ledger pricing schedule day = %d, want 1", got)
	}
	if got := *source.ModelServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing.CacheReadCreditsPer10K; got != 3 {
		t.Fatalf("provider token pricing cache read = %v, want 3", got)
	}
	if got := source.ModelServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing.PriceSchedule[0].Days[0]; got != 2 {
		t.Fatalf("provider token pricing schedule day = %d, want 2", got)
	}
}

func TestCloneLLMServiceRegistryOwnsVoucherAndReservationSlices(t *testing.T) {
	now := time.Now().UTC()
	source := &llmservice.Registry{
		ResetVouchers:       []llmservice.ResetVoucher{{ID: "v1", IssuedAt: now}},
		BillingReservations: []llmservice.BillingReservation{{RequestID: "r1", CreatedAt: now, ServiceGroupIDs: []string{"group-a"}}},
	}

	clone := cloneLLMServiceRegistry(source)
	clone.ResetVouchers[0].IssuedAt = now.Add(time.Hour)
	clone.BillingReservations[0].CreatedAt = now.Add(time.Hour)
	clone.BillingReservations[0].ServiceGroupIDs[0] = "group-b"

	if !source.ResetVouchers[0].IssuedAt.Equal(now) {
		t.Fatalf("source voucher issued_at = %v, want %v", source.ResetVouchers[0].IssuedAt, now)
	}
	if !source.BillingReservations[0].CreatedAt.Equal(now) {
		t.Fatalf("source reservation created_at = %v, want %v", source.BillingReservations[0].CreatedAt, now)
	}
	if got := source.BillingReservations[0].ServiceGroupIDs[0]; got != "group-a" {
		t.Fatalf("source reservation service group = %q, want group-a", got)
	}
}

// A failed registry load (malformed stored JSON here) used to be written to
// the runtime cache together with the error, so every request for the next
// 60s received the cached failure even after storage was repaired. Only
// successful loads may be cached.
func TestLLMRuntimeCacheDoesNotPinLoadErrors(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)

	if err := system.Set(ctx, im.LLMProviderRegistryKey, "{not-json"); err != nil {
		t.Fatalf("seed malformed provider registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)
	if _, err := loadCachedLLMProviderRegistry(ctx, system); err == nil {
		t.Fatal("expected provider registry decode error")
	}
	providerJSON, err := json.Marshal(&im.LLMProviderRegistry{Providers: []im.LLMProvider{{ID: "recovered", Model: "gpt-test"}}})
	if err != nil {
		t.Fatalf("marshal provider registry: %v", err)
	}
	if err := system.Set(ctx, im.LLMProviderRegistryKey, string(providerJSON)); err != nil {
		t.Fatalf("repair provider registry: %v", err)
	}
	recovered, err := loadCachedLLMProviderRegistry(ctx, system)
	if err != nil {
		t.Fatalf("provider registry stayed failed after repair: %v", err)
	}
	if len(recovered.Providers) != 1 || recovered.Providers[0].ID != "recovered" {
		t.Fatalf("recovered provider registry = %+v", recovered.Providers)
	}

	if err := system.Set(ctx, llmservice.RegistryKey, "{not-json"); err != nil {
		t.Fatalf("seed malformed service registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)
	if _, err := loadCachedLLMServiceRegistryReadOnly(ctx, system); err == nil {
		t.Fatal("expected service registry decode error")
	}
	serviceJSON, err := json.Marshal(&llmservice.Registry{
		ModelServiceGroups:    []llmservice.ModelServiceGroup{{ID: "group-recovered", Name: "Recovered"}},
		GlobalServiceGroupIDs: []string{"group-recovered"},
	})
	if err != nil {
		t.Fatalf("marshal service registry: %v", err)
	}
	if err := system.Set(ctx, llmservice.RegistryKey, string(serviceJSON)); err != nil {
		t.Fatalf("repair service registry: %v", err)
	}
	repaired, err := loadCachedLLMServiceRegistryReadOnly(ctx, system)
	if err != nil {
		t.Fatalf("service registry stayed failed after repair: %v", err)
	}
	if repaired.FindModelServiceGroup("group-recovered") == nil {
		t.Fatalf("recovered service registry missing group: %+v", repaired.ModelServiceGroups)
	}
}

// ctxAwarePromptCacheSettings returns the context error instead of reading
// storage when the caller's context is already done, like the SQLite
// repository does.
type ctxAwarePromptCacheSettings struct {
	store.SystemSettingsRepository
}

func (s *ctxAwarePromptCacheSettings) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.SystemSettingsRepository.Get(ctx, key)
}

// A prompt-config read that ended because the caller's context was canceled
// used to cache the default fallback for the full TTL, overriding the stored
// tenant settings for every other request until the cache expired.
func TestLLMRuntimeCacheDoesNotCachePromptConfigForCanceledContext(t *testing.T) {
	ctx := context.Background()
	base := newTestLLMServiceSystemSettings()
	system := &ctxAwarePromptCacheSettings{SystemSettingsRepository: base}
	invalidateLLMRuntimeCaches(base)
	if _, err := SaveHubLLMPromptCacheConfig(ctx, base, HubLLMPromptCacheConfig{
		Enabled:          true,
		TTLSeconds:       77,
		MemoryMaxEntries: 13,
		MemoryMaxBytes:   4096,
		DiskMaxBytes:     8192,
	}); err != nil {
		t.Fatalf("save prompt cache config: %v", err)
	}
	invalidateLLMRuntimeCaches(system)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fallback := loadCachedHubLLMPromptCacheConfig(canceled, system)
	if fallback.TTLSeconds == 77 || fallback.MemoryMaxEntries == 13 {
		t.Fatalf("canceled read returned stored config instead of fallback: %+v", fallback)
	}
	got := loadCachedHubLLMPromptCacheConfig(ctx, system)
	if got.TTLSeconds != 77 || got.MemoryMaxEntries != 13 || !got.Enabled {
		t.Fatalf("prompt cache config after canceled read = %+v, want stored TTL=77 MemoryMaxEntries=13 Enabled=true", got)
	}
}
