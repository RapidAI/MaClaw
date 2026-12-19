package hubs

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

// Hub-facing LLM endpoints call VerifyHubSecret on every request. Without a
// cache each request pays a SQLite GetByID lookup. The cache stores just the
// secret digest and disabled flag for a hub, keyed by hub id; writes through
// hubs.Service and HA-applied hub ops call InvalidateHubAuth so a disabled
// hub or rotated secret takes effect immediately, and the TTL bounds
// staleness if a write path ever forgets to invalidate.
const (
	hubAuthCacheTTL         = 30 * time.Second
	hubAuthCacheShardCount  = 16
	hubAuthCacheMaxPerShard = 256
	hubAuthCacheLoadTimeout = 5 * time.Second
)

type hubAuthCacheEntry struct {
	secretHash string
	disabled   bool
	loadedAt   time.Time
}

type hubAuthCacheShard struct {
	mu      sync.RWMutex
	entries map[string]hubAuthCacheEntry
}

type hubAuthCache struct {
	shards [hubAuthCacheShardCount]hubAuthCacheShard
	group  singleflight.Group
	// version increments on every invalidation. A load captures it before the
	// repository read and only fills the cache when it is unchanged, so an
	// invalidation that lands between the read and the fill cannot be undone
	// by a stale entry (for example a disabled hub staying accepted for TTL).
	version atomic.Uint64
}

func (c *hubAuthCache) shardIndex(hubID string) uint32 {
	// Inline FNV-1a: verification runs on every hub request, and a
	// hash.Hash interface would allocate on each call.
	var h uint32 = 2166136261
	for i := 0; i < len(hubID); i++ {
		h ^= uint32(hubID[i])
		h *= 16777619
	}
	return h % hubAuthCacheShardCount
}

func (c *hubAuthCache) get(hubID string, now time.Time) (hubAuthCacheEntry, bool) {
	shard := &c.shards[c.shardIndex(hubID)]
	shard.mu.RLock()
	entry, ok := shard.entries[hubID]
	shard.mu.RUnlock()
	if !ok || now.Sub(entry.loadedAt) >= hubAuthCacheTTL {
		return hubAuthCacheEntry{}, false
	}
	return entry, true
}

func (c *hubAuthCache) set(hubID string, entry hubAuthCacheEntry) {
	shard := &c.shards[c.shardIndex(hubID)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	c.setLocked(shard, hubID, entry)
}

// setIfVersion stores entry only when no invalidation has happened since
// expectedVersion was read. Invalidation increments the version under the
// same shard lock, so a stale load can never re-populate the cache after a
// write that invalidated it.
func (c *hubAuthCache) setIfVersion(hubID string, entry hubAuthCacheEntry, expectedVersion uint64) bool {
	shard := &c.shards[c.shardIndex(hubID)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if c.version.Load() != expectedVersion {
		return false
	}
	c.setLocked(shard, hubID, entry)
	return true
}

func (c *hubAuthCache) setLocked(shard *hubAuthCacheShard, hubID string, entry hubAuthCacheEntry) {
	if shard.entries == nil {
		shard.entries = make(map[string]hubAuthCacheEntry)
	}
	if _, exists := shard.entries[hubID]; !exists && len(shard.entries) >= hubAuthCacheMaxPerShard {
		// Shards are small enough that scanning for the oldest entry on the
		// rare overflow path is cheaper than maintaining a list.
		var oldestID string
		var oldestAt time.Time
		for id, existing := range shard.entries {
			if oldestID == "" || existing.loadedAt.Before(oldestAt) {
				oldestID = id
				oldestAt = existing.loadedAt
			}
		}
		if oldestID != "" {
			delete(shard.entries, oldestID)
		}
	}
	shard.entries[hubID] = entry
}

func (c *hubAuthCache) invalidate(hubID string) {
	shard := &c.shards[c.shardIndex(hubID)]
	shard.mu.Lock()
	c.version.Add(1)
	delete(shard.entries, hubID)
	shard.mu.Unlock()
}

// InvalidateHubAuth drops one hub's cached credential so the next
// verification reads it from storage again. Safe to call from HA appliers.
func (s *Service) InvalidateHubAuth(hubID string) {
	if s == nil {
		return
	}
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		return
	}
	s.authCache.invalidate(hubID)
	// A hub row changed (including HA-applied changes): forget the last
	// replicated fingerprint so the next heartbeat re-evaluates and, when
	// needed, re-appends instead of trusting a snapshot that predates the
	// change.
	s.hubInstanceFingerprints.Delete(hubID)
}

// verifyHubSecretCached returns the cached secret digest and disabled flag,
// loading from the repository (coalescing concurrent misses for the same hub)
// on a miss. Negative results are not cached so a disabled or deleted hub is
// never resurrected by a stale entry; they are only shared within the
// singleflight window.
func (s *Service) verifyHubSecretCached(ctx context.Context, hubID string) (hubAuthCacheEntry, error) {
	now := time.Now()
	if entry, ok := s.authCache.get(hubID, now); ok {
		return entry, nil
	}
	v, err, _ := s.authCache.group.Do(hubID, func() (any, error) {
		if entry, ok := s.authCache.get(hubID, time.Now()); ok {
			return entry, nil
		}
		base := context.Background()
		if ctx != nil {
			base = context.WithoutCancel(ctx)
		}
		version := s.authCache.version.Load()
		loadCtx, cancel := context.WithTimeout(base, hubAuthCacheLoadTimeout)
		defer cancel()
		hub, err := s.hubs.GetByID(loadCtx, hubID)
		if err != nil {
			return nil, err
		}
		if hub == nil {
			return nil, ErrHubUnauthorized
		}
		entry := hubAuthCacheEntry{
			secretHash: strings.TrimSpace(hub.HubSecretHash),
			disabled:   hub.IsDisabled || hub.Status == "disabled",
			loadedAt:   time.Now(),
		}
		s.authCache.setIfVersion(hubID, entry, version)
		return entry, nil
	})
	if err != nil {
		return hubAuthCacheEntry{}, err
	}
	return v.(hubAuthCacheEntry), nil
}
