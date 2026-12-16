// Package llmcache adapts Hub's persistent prompt-cache repository to the
// shared two-tier cache engine in corelib/llmpool.
//
// The LRU/memory layer, expiration handling and status accounting live in
// llmpool.Cache and are shared with HubCenter, CodegenProxy and TigerProxy.
// This package only translates between Hub's store.LLMPromptCacheEntry type
// and llmpool.CacheEntry and keeps Hub's tenant-scoped purge rules.
package llmcache

import (
	"context"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type Config = llmpool.CacheConfig

type Status = llmpool.CacheStatus

type Cache struct {
	inner *llmpool.Cache
	repo  store.LLMPromptCacheRepository
}

func New(repo store.LLMPromptCacheRepository, cfg Config) *Cache {
	c := &Cache{repo: repo}
	if repo == nil {
		c.inner = llmpool.NewCache(nil, cfg)
		return c
	}
	c.inner = llmpool.NewCache(&hubRepoAdapter{repo: repo}, cfg)
	return c
}

func (c *Cache) UpdateConfig(cfg Config) {
	c.inner.UpdateConfig(cfg)
}

func (c *Cache) Get(ctx context.Context, cacheKey string) (*store.LLMPromptCacheEntry, error) {
	entry, err := c.inner.Get(ctx, cacheKey)
	if err != nil || entry == nil {
		return nil, err
	}
	return storeEntryFromPool(entry), nil
}

func (c *Cache) Put(ctx context.Context, entry *store.LLMPromptCacheEntry) error {
	if entry == nil {
		return nil
	}
	return c.inner.Put(ctx, poolEntryFromStore(entry))
}

func (c *Cache) Delete(ctx context.Context, cacheKey string) error {
	return c.inner.Delete(ctx, cacheKey)
}

func (c *Cache) Purge(ctx context.Context) (int64, error) {
	return c.inner.Purge(ctx)
}

func (c *Cache) PurgeTenant(ctx context.Context, tenantID string) (int64, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	prefix := "tenant:" + tenantID + ":"
	defaultTenant := tenantID == store.DefaultTenantID
	memoryCount := c.inner.PurgeMatching(func(cacheKey string) bool {
		if defaultTenant {
			return !strings.HasPrefix(cacheKey, "tenant:")
		}
		return strings.HasPrefix(cacheKey, prefix)
	})
	if c.repo == nil {
		return memoryCount, nil
	}
	if defaultTenant {
		if purger, ok := c.repo.(interface {
			PurgeDefaultTenant(context.Context) (int64, error)
		}); ok {
			diskCount, err := purger.PurgeDefaultTenant(ctx)
			if err != nil {
				return memoryCount, err
			}
			return memoryCount + diskCount, nil
		}
		return memoryCount, nil
	}
	if purger, ok := c.repo.(interface {
		PurgeByKeyPrefix(context.Context, string) (int64, error)
	}); ok {
		diskCount, err := purger.PurgeByKeyPrefix(ctx, prefix)
		if err != nil {
			return memoryCount, err
		}
		return memoryCount + diskCount, nil
	}
	return memoryCount, nil
}

func (c *Cache) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	return c.inner.DeleteExpired(ctx, now)
}

func (c *Cache) TrimDiskToBytes(ctx context.Context, maxBytes int64) (int64, error) {
	return c.inner.TrimDiskToBytes(ctx, maxBytes)
}

func (c *Cache) Repository() store.LLMPromptCacheRepository {
	return c.repo
}

func (c *Cache) Status(ctx context.Context, now time.Time) (*Status, error) {
	return c.inner.Status(ctx, now)
}

// hubRepoAdapter maps Hub's persistent entry type onto the shared cache engine.
type hubRepoAdapter struct {
	repo store.LLMPromptCacheRepository
}

func (a *hubRepoAdapter) Get(ctx context.Context, cacheKey string) (*llmpool.CacheEntry, error) {
	entry, err := a.repo.Get(ctx, cacheKey)
	if err != nil || entry == nil {
		return nil, err
	}
	return poolEntryFromStore(entry), nil
}

func (a *hubRepoAdapter) Put(ctx context.Context, entry *llmpool.CacheEntry) error {
	if entry == nil {
		return nil
	}
	return a.repo.Put(ctx, storeEntryFromPool(entry))
}

func (a *hubRepoAdapter) Delete(ctx context.Context, cacheKey string) error {
	return a.repo.Delete(ctx, cacheKey)
}

func (a *hubRepoAdapter) Purge(ctx context.Context) (int64, error) {
	return a.repo.Purge(ctx)
}

func (a *hubRepoAdapter) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	return a.repo.DeleteExpired(ctx, now)
}

func (a *hubRepoAdapter) TrimToBytes(ctx context.Context, maxBytes int64) (int64, error) {
	return a.repo.TrimToBytes(ctx, maxBytes)
}

func (a *hubRepoAdapter) Stats(ctx context.Context, now time.Time) (*llmpool.CacheStats, error) {
	stats, err := a.repo.Stats(ctx, now)
	if err != nil || stats == nil {
		return nil, err
	}
	return &llmpool.CacheStats{
		Entries:        stats.Entries,
		TotalBytes:     stats.TotalBytes,
		ExpiredEntries: stats.ExpiredEntries,
		ExpiredBytes:   stats.ExpiredBytes,
		TotalHits:      stats.TotalHits,
	}, nil
}

func poolEntryFromStore(entry *store.LLMPromptCacheEntry) *llmpool.CacheEntry {
	if entry == nil {
		return nil
	}
	out := &llmpool.CacheEntry{
		CacheKey:          entry.CacheKey,
		ProviderID:        entry.ProviderID,
		Model:             entry.Model,
		Kind:              entry.Kind,
		InputHash:         entry.InputHash,
		Payload:           append([]byte(nil), entry.Payload...),
		PayloadBytes:      entry.PayloadBytes,
		CachedInputTokens: entry.CachedInputTokens,
		CacheWriteTokens:  entry.CacheWriteTokens,
		HitCount:          entry.HitCount,
		CreatedAt:         entry.CreatedAt,
		AccessedAt:        entry.AccessedAt,
	}
	if entry.ExpiresAt != nil {
		t := *entry.ExpiresAt
		out.ExpiresAt = &t
	}
	return out
}

func storeEntryFromPool(entry *llmpool.CacheEntry) *store.LLMPromptCacheEntry {
	if entry == nil {
		return nil
	}
	out := &store.LLMPromptCacheEntry{
		CacheKey:          entry.CacheKey,
		ProviderID:        entry.ProviderID,
		Model:             entry.Model,
		Kind:              entry.Kind,
		InputHash:         entry.InputHash,
		Payload:           append([]byte(nil), entry.Payload...),
		PayloadBytes:      entry.PayloadBytes,
		CachedInputTokens: entry.CachedInputTokens,
		CacheWriteTokens:  entry.CacheWriteTokens,
		HitCount:          entry.HitCount,
		CreatedAt:         entry.CreatedAt,
		AccessedAt:        entry.AccessedAt,
	}
	if entry.ExpiresAt != nil {
		t := *entry.ExpiresAt
		out.ExpiresAt = &t
	}
	return out
}
