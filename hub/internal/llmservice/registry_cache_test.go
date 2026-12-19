package llmservice

import (
	"context"
	"testing"
)

func TestLoadCachedServiceRegistryReadOnlyUsesRegisteredLoader(t *testing.T) {
	t.Cleanup(func() { SetServiceRegistryReadOnlyLoader(nil) })
	sentinel := &Registry{SystemDefaultServiceGroupID: "sentinel"}
	calls := 0
	SetServiceRegistryReadOnlyLoader(func(ctx context.Context, system SystemSettingsRepository) (*Registry, error) {
		calls++
		return sentinel, nil
	})
	got, err := LoadCachedServiceRegistryReadOnly(context.Background(), newTestSystemSettings())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if calls != 1 || got != sentinel {
		t.Fatalf("loader calls = %d, got sentinel? %v", calls, got == sentinel)
	}
}

func TestLoadCachedServiceRegistryReadOnlyFallsBackWithoutLoader(t *testing.T) {
	SetServiceRegistryReadOnlyLoader(nil)
	ctx := context.Background()
	system := newTestSystemSettings()
	if err := SaveRegistry(ctx, system, &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "group-a", Name: "Group A"}},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadCachedServiceRegistryReadOnly(ctx, system)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got == nil || got.FindModelServiceGroup("group-a") == nil {
		t.Fatalf("fallback registry missing group: %#v", got)
	}
}
