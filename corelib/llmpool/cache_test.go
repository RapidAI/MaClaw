package llmpool

import (
	"context"
	"testing"
	"time"
)

type fakeCacheRepo struct {
	items    map[string]*CacheEntry
	stats    *CacheStats
	deleted  []string
	trimmed  int64
	putCalls int
	expired  int64
}

func (f *fakeCacheRepo) Get(_ context.Context, cacheKey string) (*CacheEntry, error) {
	entry := f.items[cacheKey]
	if entry == nil {
		return nil, nil
	}
	cp := *entry
	cp.Payload = append([]byte(nil), entry.Payload...)
	return &cp, nil
}

func (f *fakeCacheRepo) Put(_ context.Context, entry *CacheEntry) error {
	f.putCalls++
	cp := *entry
	cp.Payload = append([]byte(nil), entry.Payload...)
	f.items[entry.CacheKey] = &cp
	return nil
}

func (f *fakeCacheRepo) Delete(_ context.Context, cacheKey string) error {
	f.deleted = append(f.deleted, cacheKey)
	delete(f.items, cacheKey)
	return nil
}

func (f *fakeCacheRepo) Purge(context.Context) (int64, error) {
	n := int64(len(f.items))
	f.items = map[string]*CacheEntry{}
	return n, nil
}

func (f *fakeCacheRepo) DeleteExpired(context.Context, time.Time) (int64, error) {
	return f.expired, nil
}

func (f *fakeCacheRepo) TrimToBytes(_ context.Context, maxBytes int64) (int64, error) {
	f.trimmed = maxBytes
	return 0, nil
}

func (f *fakeCacheRepo) Stats(context.Context, time.Time) (*CacheStats, error) {
	if f.stats == nil {
		return &CacheStats{}, nil
	}
	return f.stats, nil
}

func TestCacheGetDropsExpiredRepositoryEntry(t *testing.T) {
	now := time.Now().UTC()
	expired := now.Add(-time.Second)
	repo := &fakeCacheRepo{items: map[string]*CacheEntry{
		"k": {CacheKey: "k", Payload: []byte("stale"), PayloadBytes: 5, ExpiresAt: &expired, CreatedAt: now.Add(-time.Hour), AccessedAt: now.Add(-time.Hour)},
	}}
	cache := NewCache(repo, CacheConfig{MemoryMaxEntries: 4, MemoryMaxBytes: 64})

	if got, err := cache.Get(context.Background(), "k"); err != nil || got != nil {
		t.Fatalf("Get(expired) = %#v/%v, want nil/nil", got, err)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != "k" {
		t.Fatalf("deleted = %v, want [k]", repo.deleted)
	}
	if st, _ := cache.Status(context.Background(), now); st.MemoryEntries != 0 {
		t.Fatalf("expired entry was promoted into memory: %#v", st)
	}
}

func TestCachePutSkipsExpiredEntry(t *testing.T) {
	now := time.Now().UTC()
	expired := now.Add(-time.Second)
	repo := &fakeCacheRepo{items: map[string]*CacheEntry{}}
	cache := NewCache(repo, CacheConfig{MemoryMaxEntries: 4, MemoryMaxBytes: 64})

	if err := cache.Put(context.Background(), &CacheEntry{CacheKey: "k", Payload: []byte("old"), ExpiresAt: &expired}); err != nil {
		t.Fatalf("Put(expired): %v", err)
	}
	if repo.putCalls != 0 {
		t.Fatalf("repo put calls = %d, want 0", repo.putCalls)
	}
	if st, _ := cache.Status(context.Background(), now); st.MemoryEntries != 0 {
		t.Fatalf("expired Put kept a memory entry: %#v", st)
	}
}

func TestCachePurgeMatchingAndTrimDiskToBytes(t *testing.T) {
	ctx := context.Background()
	repo := &fakeCacheRepo{items: map[string]*CacheEntry{}}
	cache := NewCache(repo, CacheConfig{MemoryMaxEntries: 8, MemoryMaxBytes: 1024})
	for _, key := range []string{"tenant:a:1", "tenant:a:2", "tenant:b:1", "default"} {
		if err := cache.Put(ctx, &CacheEntry{CacheKey: key, Payload: []byte(key)}); err != nil {
			t.Fatalf("Put(%s): %v", key, err)
		}
	}
	removed := cache.PurgeMatching(func(key string) bool { return len(key) >= 9 && key[:9] == "tenant:a:" })
	if removed != 2 {
		t.Fatalf("PurgeMatching removed = %d, want 2", removed)
	}
	if _, err := cache.Get(ctx, "tenant:a:1"); err != nil {
		t.Fatalf("get purged: %v", err)
	}
	if got, err := cache.Get(ctx, "tenant:b:1"); err != nil || got == nil {
		t.Fatalf("tenant:b:1 missing after purge: %v", err)
	}
	if _, err := cache.TrimDiskToBytes(ctx, 4096); err != nil {
		t.Fatalf("TrimDiskToBytes: %v", err)
	}
	if repo.trimmed != 4096 {
		t.Fatalf("trimmed = %d, want 4096", repo.trimmed)
	}
}

func TestCacheDeleteExpiredCountsBothLayers(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Add(time.Second)
	repo := &fakeCacheRepo{items: map[string]*CacheEntry{}, expired: 3}
	cache := NewCache(repo, CacheConfig{MemoryMaxEntries: 8, MemoryMaxBytes: 1024})
	for _, key := range []string{"a", "b"} {
		if err := cache.Put(context.Background(), &CacheEntry{CacheKey: key, Payload: []byte("x"), ExpiresAt: &expires}); err != nil {
			t.Fatalf("Put(%s): %v", key, err)
		}
	}
	deleted, err := cache.DeleteExpired(context.Background(), now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	if deleted != 5 {
		t.Fatalf("DeleteExpired = %d, want 5 (2 memory + 3 disk)", deleted)
	}

	memoryOnly := NewCache(nil, CacheConfig{MemoryMaxEntries: 8, MemoryMaxBytes: 1024})
	if err := memoryOnly.Put(context.Background(), &CacheEntry{CacheKey: "m", Payload: []byte("x"), ExpiresAt: &expires}); err != nil {
		t.Fatalf("Put(m): %v", err)
	}
	deleted, err = memoryOnly.DeleteExpired(context.Background(), now.Add(2*time.Second))
	if err != nil || deleted != 1 {
		t.Fatalf("memory-only DeleteExpired = %d/%v, want 1/nil", deleted, err)
	}
}
