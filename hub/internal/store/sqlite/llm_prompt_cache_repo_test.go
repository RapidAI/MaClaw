package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestLLMPromptCacheRepositoryRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	expiresAt := now.Add(time.Hour)

	entry := &store.LLMPromptCacheEntry{
		CacheKey:          "cache-1",
		ProviderID:        "openai",
		Model:             "gpt-5",
		Kind:              "metadata",
		InputHash:         "hash-1",
		Payload:           []byte("payload"),
		CachedInputTokens: 42,
		CacheWriteTokens:  7,
		CreatedAt:         now,
		AccessedAt:        now,
		ExpiresAt:         &expiresAt,
	}
	if err := st.LLMPromptCache.Put(ctx, entry); err != nil {
		t.Fatalf("put cache entry: %v", err)
	}

	got, err := st.LLMPromptCache.Get(ctx, entry.CacheKey)
	if err != nil {
		t.Fatalf("get cache entry: %v", err)
	}
	if got == nil || got.ProviderID != entry.ProviderID || got.HitCount != 1 {
		t.Fatalf("unexpected cache entry: %#v", got)
	}

	stats, err := st.LLMPromptCache.Stats(ctx, now)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Entries != 1 || stats.TotalBytes != int64(len(entry.Payload)) || stats.TotalHits != 1 {
		t.Fatalf("unexpected stats: %#v", stats)
	}

	if err := st.LLMPromptCache.Delete(ctx, entry.CacheKey); err != nil {
		t.Fatalf("delete cache entry: %v", err)
	}
	got, err = st.LLMPromptCache.Get(ctx, entry.CacheKey)
	if err != nil {
		t.Fatalf("get deleted cache entry: %v", err)
	}
	if got != nil {
		t.Fatalf("expected deleted cache entry to be nil, got %#v", got)
	}
}

func TestLLMPromptCacheRepositoryDeleteExpiredAndTrim(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	expiredAt := now.Add(-time.Minute)
	futureAt := now.Add(time.Hour)

	entries := []*store.LLMPromptCacheEntry{
		{CacheKey: "expired", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h1", Payload: []byte("1234"), CreatedAt: now.Add(-2 * time.Hour), AccessedAt: now.Add(-2 * time.Hour), ExpiresAt: &expiredAt},
		{CacheKey: "old", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h2", Payload: []byte("123456"), CreatedAt: now.Add(-time.Hour), AccessedAt: now.Add(-time.Hour), ExpiresAt: &futureAt},
		{CacheKey: "new", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h3", Payload: []byte("12345678"), CreatedAt: now, AccessedAt: now, ExpiresAt: &futureAt},
	}
	for _, entry := range entries {
		if err := st.LLMPromptCache.Put(ctx, entry); err != nil {
			t.Fatalf("put %s: %v", entry.CacheKey, err)
		}
	}

	deleted, err := st.LLMPromptCache.DeleteExpired(ctx, now)
	if err != nil {
		t.Fatalf("delete expired: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted expired = %d, want 1", deleted)
	}

	trimmed, err := st.LLMPromptCache.TrimToBytes(ctx, 8)
	if err != nil {
		t.Fatalf("trim to bytes: %v", err)
	}
	if trimmed != 1 {
		t.Fatalf("trimmed = %d, want 1", trimmed)
	}

	stats, err := st.LLMPromptCache.Stats(ctx, now)
	if err != nil {
		t.Fatalf("stats after trim: %v", err)
	}
	if stats.Entries != 1 || stats.TotalBytes != 8 {
		t.Fatalf("unexpected stats after trim: %#v", stats)
	}
}

func TestLLMPromptCacheRepositoryDelete(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for _, key := range []string{"one", "two"} {
		if err := st.LLMPromptCache.Put(ctx, &store.LLMPromptCacheEntry{CacheKey: key, ProviderID: "p", Model: "m", Kind: "metadata", InputHash: key, Payload: []byte("1234"), CreatedAt: now, AccessedAt: now}); err != nil {
			t.Fatalf("put %s: %v", key, err)
		}
	}
	for _, key := range []string{"one", "two"} {
		if err := st.LLMPromptCache.Delete(ctx, key); err != nil {
			t.Fatalf("delete %s: %v", key, err)
		}
	}
	stats, err := st.LLMPromptCache.Stats(ctx, now)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Entries != 0 || stats.TotalBytes != 0 {
		t.Fatalf("unexpected stats after delete: %#v", stats)
	}
}

func TestLLMPromptCacheRepositoryPeekDoesNotMutateStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	accessedAt := now.Add(-time.Hour)
	futureAt := now.Add(time.Hour)
	entry := &store.LLMPromptCacheEntry{
		CacheKey: "peek-key", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h",
		Payload: []byte("payload"), HitCount: 2, CreatedAt: accessedAt, AccessedAt: accessedAt, ExpiresAt: &futureAt,
	}
	peeker, ok := st.LLMPromptCache.(interface {
		Peek(context.Context, string) (*store.LLMPromptCacheEntry, error)
	})
	if !ok {
		t.Fatal("LLMPromptCacheRepository does not implement Peek")
	}
	if err := st.LLMPromptCache.Put(ctx, entry); err != nil {
		t.Fatalf("put: %v", err)
	}
	for i := 0; i < 2; i++ {
		got, err := peeker.Peek(ctx, entry.CacheKey)
		if err != nil {
			t.Fatalf("peek %d: %v", i+1, err)
		}
		if got == nil || got.HitCount != 2 || !got.AccessedAt.Equal(accessedAt) || string(got.Payload) != "payload" {
			t.Fatalf("peek %d = %#v, want unchanged metadata", i+1, got)
		}
	}
	stats, err := st.LLMPromptCache.Stats(ctx, now)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.TotalHits != 2 {
		t.Fatalf("TotalHits = %d after Peek, want 2", stats.TotalHits)
	}
	expiredAt := now.Add(-time.Minute)
	if err := st.LLMPromptCache.Put(ctx, &store.LLMPromptCacheEntry{
		CacheKey: "peek-expired", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h2",
		Payload: []byte("old"), ExpiresAt: &expiredAt,
	}); err != nil {
		t.Fatalf("put expired: %v", err)
	}
	if got, err := peeker.Peek(ctx, "peek-expired"); err != nil || got != nil {
		t.Fatalf("peek expired = %#v/%v, want nil/nil", got, err)
	}
}

func TestLLMPromptCacheRepositoryListRecentForTenant(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	makeEntry := func(key string, accessed time.Time) *store.LLMPromptCacheEntry {
		return &store.LLMPromptCacheEntry{CacheKey: key, ProviderID: "p", Model: "m", Kind: "metadata", InputHash: key, Payload: []byte("{}"), CreatedAt: accessed, AccessedAt: accessed}
	}
	for _, entry := range []*store.LLMPromptCacheEntry{
		makeEntry("tenant:tenant_a:a", now.Add(-time.Hour)),
		makeEntry("tenant:tenant_b:b", now),
		makeEntry("legacy-default", now.Add(-2*time.Hour)),
	} {
		if err := st.LLMPromptCache.Put(ctx, entry); err != nil {
			t.Fatalf("put %s: %v", entry.CacheKey, err)
		}
	}

	lister, ok := st.LLMPromptCache.(interface {
		ListRecentForTenant(context.Context, string, int) ([]*store.LLMPromptCacheEntry, error)
	})
	if !ok {
		t.Fatal("LLMPromptCacheRepository does not implement ListRecentForTenant")
	}
	items, err := lister.ListRecentForTenant(ctx, "tenant_a", 1)
	if err != nil {
		t.Fatalf("list tenant_a: %v", err)
	}
	if len(items) != 1 || items[0].CacheKey != "tenant:tenant_a:a" {
		t.Fatalf("tenant_a items = %#v", items)
	}

	items, err = lister.ListRecentForTenant(ctx, store.DefaultTenantID, 10)
	if err != nil {
		t.Fatalf("list default: %v", err)
	}
	if len(items) != 1 || items[0].CacheKey != "legacy-default" {
		t.Fatalf("default items = %#v", items)
	}
}
