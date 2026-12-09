package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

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
