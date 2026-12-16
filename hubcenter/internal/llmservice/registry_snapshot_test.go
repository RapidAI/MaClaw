package llmservice

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// countingSettings records Get calls and can hold a Get open so a test can
// interleave a save or invalidation with an in-flight load.
type countingSettings struct {
	mu      sync.Mutex
	data    map[string]string
	gets    atomic.Int32
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (s *countingSettings) Set(_ context.Context, key, val string) error {
	s.mu.Lock()
	if s.data == nil {
		s.data = map[string]string{}
	}
	s.data[key] = val
	s.mu.Unlock()
	return nil
}

func (s *countingSettings) Get(_ context.Context, key string) (string, error) {
	s.gets.Add(1)
	s.mu.Lock()
	entered, gate := s.entered, s.gate
	// Only the first Get after the gate is installed blocks; later calls
	// (for example the save path's stored-secret lookup) pass through.
	s.gate = nil
	val := s.data[key]
	s.mu.Unlock()
	if entered != nil {
		s.once.Do(func() { close(entered) })
	}
	if gate != nil {
		<-gate
	}
	return val, nil
}

func (s *countingSettings) List(_ context.Context) ([]*store.SystemSettingEntry, error) {
	return nil, nil
}

func registryWithProvider(id string) *Registry {
	return &Registry{
		Providers: []llmpool.ProviderConfig{{ID: id, Name: id, APIURL: "https://example.com/v1"}},
	}
}

func encodeRegistry(t *testing.T, reg *Registry) string {
	t.Helper()
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	return string(data)
}

func TestCloneRegistryDeepCopiesModelProviderTokenPricing(t *testing.T) {
	cacheRead := 1.25
	windowInput := 2.5
	reg := &Registry{
		ServiceGroups: []llmpool.ServiceGroup{{
			ID: "g",
			Models: []llmpool.ModelConfig{{
				Name: "m",
				ProviderConfigs: []llmpool.ModelProviderConfig{{
					ProviderID: "p",
					TokenPricing: llmpool.TokenPricing{
						InputCreditsPer10K:     1,
						CacheReadCreditsPer10K: &cacheRead,
						PriceSchedule: []llmpool.TokenPriceWindow{{
							ID:                 "night",
							Days:               []int{1, 2},
							InputCreditsPer10K: &windowInput,
						}},
					},
				}},
			}},
		}},
	}
	clone := cloneRegistry(reg)
	orig := reg.ServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing
	got := clone.ServiceGroups[0].Models[0].ProviderConfigs[0].TokenPricing
	if got.CacheReadCreditsPer10K == nil || got.CacheReadCreditsPer10K == orig.CacheReadCreditsPer10K {
		t.Fatalf("CacheReadCreditsPer10K pointer was aliased: %p", got.CacheReadCreditsPer10K)
	}
	if *got.CacheReadCreditsPer10K != cacheRead {
		t.Fatalf("cloned CacheReadCreditsPer10K = %v, want %v", *got.CacheReadCreditsPer10K, cacheRead)
	}
	if len(got.PriceSchedule) != 1 || got.PriceSchedule[0].InputCreditsPer10K == nil ||
		got.PriceSchedule[0].InputCreditsPer10K == orig.PriceSchedule[0].InputCreditsPer10K {
		t.Fatalf("schedule window pointer was aliased: %+v", got.PriceSchedule)
	}
	*got.CacheReadCreditsPer10K = 9
	*got.PriceSchedule[0].InputCreditsPer10K = 7
	got.PriceSchedule[0].Days[0] = 6
	if *orig.CacheReadCreditsPer10K != cacheRead || *orig.PriceSchedule[0].InputCreditsPer10K != windowInput || orig.PriceSchedule[0].Days[0] != 1 {
		t.Fatalf("mutating the clone changed the source pricing: %+v", orig)
	}
}

func TestLoadRegistryHotPathUsesSnapshotWithoutReload(t *testing.T) {
	settings := &countingSettings{data: map[string]string{RegistrySettingKey: encodeRegistry(t, registryWithProvider("p1"))}}
	svc := NewService(settings)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		reg, err := svc.LoadRegistry(ctx)
		if err != nil {
			t.Fatalf("load #%d: %v", i, err)
		}
		if len(reg.Providers) != 1 || reg.Providers[0].ID != "p1" {
			t.Fatalf("unexpected registry: %+v", reg)
		}
	}
	if got := settings.gets.Load(); got != 1 {
		t.Fatalf("Get calls = %d, want 1", got)
	}
}

func TestLoadRegistryServesStaleWhileRefreshingInBackground(t *testing.T) {
	settings := &countingSettings{data: map[string]string{RegistrySettingKey: encodeRegistry(t, registryWithProvider("old"))}}
	svc := NewService(settings)
	ctx := context.Background()
	if _, err := svc.LoadRegistry(ctx); err != nil {
		t.Fatalf("initial load: %v", err)
	}

	// Age the snapshot past the cache TTL but inside the stale window.
	snap := svc.snapshot.Load()
	if snap == nil {
		t.Fatal("expected snapshot")
	}
	snap.loadedAt = time.Now().Add(-registryCacheTTL - time.Second)

	// Replace stored data and block the background refresh until the caller
	// has returned the stale snapshot.
	entered := make(chan struct{})
	release := make(chan struct{})
	settings.mu.Lock()
	settings.data[RegistrySettingKey] = encodeRegistry(t, registryWithProvider("new"))
	settings.entered = entered
	settings.gate = release
	settings.mu.Unlock()

	start := time.Now()
	reg, err := svc.LoadRegistry(ctx)
	if err != nil {
		t.Fatalf("stale load: %v", err)
	}
	if len(reg.Providers) != 1 || reg.Providers[0].ID != "old" {
		t.Fatalf("stale read = %+v, want old provider", reg)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("stale read blocked for %v", elapsed)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("background refresh did not start")
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for {
		reg, err = svc.LoadRegistry(ctx)
		if err != nil {
			t.Fatalf("load after refresh: %v", err)
		}
		if len(reg.Providers) == 1 && reg.Providers[0].ID == "new" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background refresh did not publish new snapshot: %+v", reg)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := settings.gets.Load(); got != 2 {
		t.Fatalf("Get calls = %d, want 2", got)
	}
}

// cancelAwareSettings blocks the first Get until released and fails it if the
// context passed to Get was canceled. It verifies that a shared singleflight
// load is detached from the first caller's cancellation.
type cancelAwareSettings struct {
	countingSettings
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *cancelAwareSettings) Get(ctx context.Context, key string) (string, error) {
	s.once.Do(func() { close(s.started) })
	<-s.release
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.countingSettings.Get(ctx, key)
}

func TestSharedRegistryRefreshSurvivesFirstCallerCancellation(t *testing.T) {
	settings := &cancelAwareSettings{
		countingSettings: countingSettings{data: map[string]string{RegistrySettingKey: encodeRegistry(t, registryWithProvider("shared"))}},
		started:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	svc := NewService(settings)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, err := svc.LoadRegistry(leaderCtx)
		leaderErr <- err
	}()
	select {
	case <-settings.started:
	case <-time.After(2 * time.Second):
		t.Fatal("leader load did not reach Get")
	}

	followerDone := make(chan *Registry, 1)
	followerErr := make(chan error, 1)
	go func() {
		reg, err := svc.LoadRegistry(context.Background())
		if err != nil {
			followerErr <- err
			return
		}
		followerDone <- reg
	}()
	// Let the follower join the in-flight singleflight call.
	time.Sleep(50 * time.Millisecond)
	cancelLeader()
	close(settings.release)

	select {
	case err := <-leaderErr:
		if err != nil {
			t.Fatalf("leader load failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader load did not finish")
	}
	select {
	case err := <-followerErr:
		t.Fatalf("follower load failed: %v", err)
	case reg := <-followerDone:
		if len(reg.Providers) != 1 || reg.Providers[0].ID != "shared" {
			t.Fatalf("follower got %+v, want shared registry", reg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("follower load did not finish")
	}
	if got := settings.gets.Load(); got != 1 {
		t.Fatalf("Get calls = %d, want 1", got)
	}
}

func TestInvalidateCacheForcesSynchronousReload(t *testing.T) {
	settings := &countingSettings{data: map[string]string{RegistrySettingKey: encodeRegistry(t, registryWithProvider("v1"))}}
	svc := NewService(settings)
	ctx := context.Background()
	if _, err := svc.LoadRegistry(ctx); err != nil {
		t.Fatalf("load v1: %v", err)
	}
	settings.mu.Lock()
	settings.data[RegistrySettingKey] = encodeRegistry(t, registryWithProvider("v2"))
	settings.mu.Unlock()
	svc.InvalidateCache()
	reg, err := svc.LoadRegistry(ctx)
	if err != nil {
		t.Fatalf("load v2: %v", err)
	}
	if len(reg.Providers) != 1 || reg.Providers[0].ID != "v2" {
		t.Fatalf("after invalidation got %+v, want v2", reg)
	}
	if got := settings.gets.Load(); got != 2 {
		t.Fatalf("Get calls = %d, want 2", got)
	}
}

func TestInFlightLoadCannotOverwriteNewerSave(t *testing.T) {
	settings := &countingSettings{data: map[string]string{RegistrySettingKey: encodeRegistry(t, registryWithProvider("old"))}}
	svc := NewService(settings)
	ctx := context.Background()

	entered := make(chan struct{})
	release := make(chan struct{})
	settings.mu.Lock()
	settings.entered = entered
	settings.gate = release
	settings.mu.Unlock()

	loaded := make(chan *Registry, 1)
	errCh := make(chan error, 1)
	go func() {
		reg, err := svc.LoadRegistry(ctx)
		if err != nil {
			errCh <- err
			return
		}
		loaded <- reg
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("load did not reach Get")
	}

	if err := svc.SaveRegistry(ctx, registryWithProvider("saved")); err != nil {
		t.Fatalf("save: %v", err)
	}
	close(release)
	select {
	case err := <-errCh:
		t.Fatalf("load error: %v", err)
	case reg := <-loaded:
		if len(reg.Providers) != 1 || reg.Providers[0].ID != "saved" {
			t.Fatalf("in-flight load returned %+v, want saved registry", reg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("load did not finish")
	}
	reg, err := svc.LoadRegistry(ctx)
	if err != nil {
		t.Fatalf("final load: %v", err)
	}
	if len(reg.Providers) != 1 || reg.Providers[0].ID != "saved" {
		t.Fatalf("final snapshot = %+v, want saved registry", reg)
	}
}
