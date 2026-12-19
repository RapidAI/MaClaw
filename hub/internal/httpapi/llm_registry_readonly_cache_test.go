package httpapi

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

func TestCrossPackageReadOnlyRegistryLoaderSharesHTTPCache(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "group-a", Name: "Group A"}},
	}); err != nil {
		t.Fatalf("save initial registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)
	system.ResetGetCounts()

	first, err := llmservice.LoadCachedServiceRegistryReadOnly(ctx, system)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	second, err := llmservice.LoadCachedServiceRegistryReadOnly(ctx, system)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if first == nil || first != second {
		t.Fatalf("read-only loader did not reuse the cached snapshot: %p vs %p", first, second)
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("registry Get count = %d, want 1", got)
	}

	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "group-b", Name: "Group B"}},
	}); err != nil {
		t.Fatalf("save updated registry: %v", err)
	}
	system.ResetGetCounts()
	third, err := llmservice.LoadCachedServiceRegistryReadOnly(ctx, system)
	if err != nil {
		t.Fatalf("reload after save: %v", err)
	}
	if third == first {
		t.Fatal("save did not invalidate the cached snapshot")
	}
	if third.FindModelServiceGroup("group-b") == nil || third.FindModelServiceGroup("group-a") != nil {
		t.Fatalf("reloaded registry stale: %#v", third.ModelServiceGroups)
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("registry Get count after save = %d, want 1", got)
	}
}

func TestValidatePlatformEmployeeServiceGroupUsesCachedReadOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{
			ID: "group-a", Name: "Group A", AccessPolicy: llmservice.AccessPolicyGrantRequired,
		}},
	}); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)
	system.ResetGetCounts()
	for i := 0; i < 2; i++ {
		if err := validatePlatformEmployeeLLMServiceGroup(ctx, system, "group-a"); err != nil {
			t.Fatalf("validate #%d: %v", i+1, err)
		}
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("registry Get count = %d, want 1 (cached snapshot reused)", got)
	}
}

func TestLoadSystemFreeRegistryReadReusesCachedReadySnapshot(t *testing.T) {
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	invalidateLLMRuntimeCaches(system)
	reg := &llmservice.Registry{}
	llmservice.EnsureSystemFreeServiceGroup(reg)
	if err := llmservice.SaveRegistry(ctx, system, reg); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)
	system.ResetGetCounts()
	req := httptest.NewRequest("GET", "/api/admin/system-free", nil)
	first, err := loadSystemFreeRegistryRead(req, system)
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	second, err := loadSystemFreeRegistryRead(req, system)
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	if first == nil || first != second {
		t.Fatalf("system-free read did not reuse cached snapshot: %p vs %p", first, second)
	}
	if first.FindModelServiceGroup(llmservice.SystemFreeServiceGroupID) == nil {
		t.Fatal("cached snapshot missing system-free group")
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("registry Get count = %d, want 1", got)
	}
}

func TestCollectLLMServiceProviderReferenceIssuesNormalizedDoesNotMutate(t *testing.T) {
	reg := &llmservice.Registry{ModelServiceGroups: []llmservice.ModelServiceGroup{{
		ID: " padded ", Name: " padded name ",
	}}}
	issues := collectLLMServiceProviderReferenceIssuesNormalized(reg, &im.LLMProviderRegistry{})
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
	if reg.ModelServiceGroups[0].ID != " padded " || reg.ModelServiceGroups[0].Name != " padded name " {
		t.Fatalf("normalized collector mutated registry: %#v", reg.ModelServiceGroups[0])
	}
}
