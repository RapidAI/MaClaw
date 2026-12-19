package httpapi

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type fakeRankingTenantLister struct{ ids []string }

func (f fakeRankingTenantLister) List(context.Context) ([]*store.Tenant, error) {
	out := make([]*store.Tenant, 0, len(f.ids))
	for _, id := range f.ids {
		out = append(out, &store.Tenant{ID: id})
	}
	return out, nil
}

type fakeRankingSessions struct {
	probeActive   map[string]bool
	probeErr      error
	probed        map[string]int
	tokenCalls    map[string]int
	durationCalls map[string]int
}

func (f *fakeRankingSessions) SummarizeUserTokenUsage(_ context.Context, tenantID string, _, _ time.Time) ([]store.UserTokenSummary, error) {
	if f.tokenCalls == nil {
		f.tokenCalls = map[string]int{}
	}
	f.tokenCalls[tenantID]++
	if tenantID != "tenant_active" {
		return nil, nil
	}
	return []store.UserTokenSummary{{
		UserID:    "u1",
		UserEmail: "u1@example.com",
		Usage:     store.UserTokenUsage{InputTokens: 100},
	}}, nil
}

func (f *fakeRankingSessions) SummarizeUserDurations(_ context.Context, tenantID string, _, _, _ time.Time) ([]store.UserDurationSummary, error) {
	if f.durationCalls == nil {
		f.durationCalls = map[string]int{}
	}
	f.durationCalls[tenantID]++
	return nil, nil
}

func (f *fakeRankingSessions) HasUserUsageInRange(_ context.Context, tenantID string, _, _ time.Time) (bool, error) {
	if f.probed == nil {
		f.probed = map[string]int{}
	}
	f.probed[tenantID]++
	if f.probeErr != nil {
		return false, f.probeErr
	}
	return f.probeActive[tenantID], nil
}

func cacheEntriesForTenant(rc *RankingCache, tenantID string) map[string]*rankingCacheEntry {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	out := map[string]*rankingCacheEntry{}
	prefix := tenantID + "|"
	for key, entry := range rc.cache {
		if strings.HasPrefix(key, prefix) {
			out[key] = entry
		}
	}
	return out
}

func TestRankingCacheSkipsIdleTenants(t *testing.T) {
	sessions := &fakeRankingSessions{probeActive: map[string]bool{
		"tenant_active": true,
		"tenant_idle":   false,
	}}
	rc := NewRankingCache(sessions, nil, fakeRankingTenantLister{ids: []string{"tenant_active", "tenant_idle"}}, time.Minute)

	rc.refresh()

	if sessions.tokenCalls["tenant_idle"] != 0 || sessions.durationCalls["tenant_idle"] != 0 {
		t.Fatalf("idle tenant was aggregated: tokens=%d durations=%d", sessions.tokenCalls["tenant_idle"], sessions.durationCalls["tenant_idle"])
	}
	if sessions.tokenCalls["tenant_active"] != 3 {
		t.Fatalf("active tenant token queries = %d, want 3 (daily/weekly/monthly)", sessions.tokenCalls["tenant_active"])
	}
	if sessions.probed["tenant_idle"] == 0 || sessions.probed["tenant_active"] == 0 {
		t.Fatalf("usage probe not called for all tenants: %#v", sessions.probed)
	}
	idleEntries := cacheEntriesForTenant(rc, "tenant_idle")
	if len(idleEntries) != 3 {
		t.Fatalf("idle tenant cached entries = %d, want 3 empty period entries", len(idleEntries))
	}
	for key, entry := range idleEntries {
		if entry == nil || len(entry.Rows) != 0 {
			t.Fatalf("idle entry %s = %#v, want empty rows", key, entry)
		}
	}
	activeEntries := cacheEntriesForTenant(rc, "tenant_active")
	if len(activeEntries) != 3 {
		t.Fatalf("active tenant cached entries = %d, want 3", len(activeEntries))
	}
	for key, entry := range activeEntries {
		if entry == nil || len(entry.Rows) != 1 || entry.Rows[0].TotalTokens != 100 {
			t.Fatalf("active entry %s = %#v, want one row with 100 tokens", key, entry)
		}
	}
}

func TestRankingCacheProbeErrorFallsBackToCompute(t *testing.T) {
	sessions := &fakeRankingSessions{
		probeActive: map[string]bool{},
		probeErr:    errors.New("probe unavailable"),
	}
	rc := NewRankingCache(sessions, nil, fakeRankingTenantLister{ids: []string{"tenant_a", "tenant_b"}}, time.Minute)

	rc.refresh()

	for _, tenantID := range []string{"tenant_default", "tenant_a", "tenant_b"} {
		if sessions.tokenCalls[tenantID] != 3 {
			t.Fatalf("tenant %s token queries = %d, want 3 after probe failure", tenantID, sessions.tokenCalls[tenantID])
		}
		if sessions.durationCalls[tenantID] != 3 {
			t.Fatalf("tenant %s duration queries = %d, want 3 after probe failure", tenantID, sessions.durationCalls[tenantID])
		}
	}
}

type panicOnceRankingSessions struct {
	mu       sync.Mutex
	panicked bool
}

func (s *panicOnceRankingSessions) SummarizeUserTokenUsage(_ context.Context, _ string, _, _ time.Time) ([]store.UserTokenSummary, error) {
	s.mu.Lock()
	first := !s.panicked
	s.panicked = true
	s.mu.Unlock()
	if first {
		panic("ranking summary boom")
	}
	return []store.UserTokenSummary{{
		UserID:    "u1",
		UserEmail: "u1@example.com",
		Usage:     store.UserTokenUsage{InputTokens: 42},
	}}, nil
}

func (s *panicOnceRankingSessions) SummarizeUserDurations(_ context.Context, _ string, _, _, _ time.Time) ([]store.UserDurationSummary, error) {
	return nil, nil
}

func TestRankingCacheGetOrComputeRecoversAfterPanic(t *testing.T) {
	rc := NewRankingCache(&panicOnceRankingSessions{}, nil, nil, time.Hour)
	now := time.Now().UTC()
	start := now.Add(-24 * time.Hour)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected first computeEntry to panic")
			}
		}()
		rc.GetOrCompute(context.Background(), "tenant_panic", "daily", "today", start, now)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	entry := rc.GetOrCompute(ctx, "tenant_panic", "daily", "today", start, now)
	if entry == nil {
		t.Fatal("ranking key stayed wedged in inflight after computeEntry panicked")
	}
	if len(entry.Rows) != 1 || entry.Rows[0].TotalTokens != 42 {
		t.Fatalf("recovered ranking rows = %+v, want one row with 42 tokens", entry.Rows)
	}
}

func TestRankingCacheStopIsIdempotent(t *testing.T) {
	rc := NewRankingCache(&fakeRankingSessions{}, nil, nil, time.Hour)
	rc.Start()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rc.Stop()
		}()
	}
	wg.Wait()
	rc.Stop()
}
