package guiapp

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAgentViewPatternRegexpCacheStaysBounded(t *testing.T) {
	const prefix = "test-agent-view-pattern-cache-"
	t.Cleanup(func() {
		agentViewPatternReCacheMu.Lock()
		for key := range agentViewPatternReCache {
			if strings.HasPrefix(key, prefix) {
				delete(agentViewPatternReCache, key)
			}
		}
		agentViewPatternReCacheMu.Unlock()
	})

	for i := 0; i < agentViewPatternReCacheLimit+20; i++ {
		pattern := fmt.Sprintf("%s%d", prefix, i)
		if re := cachedAgentViewPatternRegexp(pattern); re == nil {
			t.Fatalf("pattern %q compiled to nil", pattern)
		}
	}
	agentViewPatternReCacheMu.Lock()
	gotLen := len(agentViewPatternReCache)
	_, hasNewest := agentViewPatternReCache[fmt.Sprintf("%s%d", prefix, agentViewPatternReCacheLimit+19)]
	agentViewPatternReCacheMu.Unlock()
	if gotLen > agentViewPatternReCacheLimit {
		t.Fatalf("regexp cache size = %d, want <= %d", gotLen, agentViewPatternReCacheLimit)
	}
	if !hasNewest {
		t.Fatal("newest pattern was evicted from cache")
	}
	if re := cachedAgentViewPatternRegexp(prefix + "["); re != nil {
		t.Fatal("invalid pattern should return nil")
	}
}

func TestGitPathIdentityCachesStayBounded(t *testing.T) {
	const prefix = "test-git-path-cache-"
	t.Cleanup(func() {
		gitPathCacheMu.Lock()
		for key := range gitPathIDCache {
			if strings.HasPrefix(key, prefix) {
				delete(gitPathIDCache, key)
			}
		}
		for stamp := range gitPathIDByStamp {
			if strings.HasPrefix(stamp, prefix) {
				delete(gitPathIDByStamp, stamp)
			}
		}
		gitPathCacheMu.Unlock()
	})

	for i := 0; i < gitPathIDCacheMaxEntries+20; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		storeGitPathCacheEntry(key, gitPathCacheEntry{stamp: "stamp", id: gitPathID{top: key}})
	}
	for i := 0; i < gitPathIDByStampMaxEntries+20; i++ {
		stamp := fmt.Sprintf("%s%d", prefix, i)
		storeGitPathIDByStamp(stamp, gitPathID{top: stamp})
	}
	gitPathCacheMu.RLock()
	pathLen, stampLen := len(gitPathIDCache), len(gitPathIDByStamp)
	newestKey := gitPathIDCache[fmt.Sprintf("%s%d", prefix, gitPathIDCacheMaxEntries+19)]
	newestStamp, hasNewestStamp := gitPathIDByStamp[fmt.Sprintf("%s%d", prefix, gitPathIDByStampMaxEntries+19)]
	gitPathCacheMu.RUnlock()
	if pathLen > gitPathIDCacheMaxEntries {
		t.Fatalf("git path cache size = %d, want <= %d", pathLen, gitPathIDCacheMaxEntries)
	}
	if stampLen > gitPathIDByStampMaxEntries {
		t.Fatalf("git stamp cache size = %d, want <= %d", stampLen, gitPathIDByStampMaxEntries)
	}
	if newestKey.id.top == "" {
		t.Fatal("newest path entry was evicted")
	}
	if !hasNewestStamp || newestStamp.top == "" {
		t.Fatal("newest stamp entry was evicted")
	}
}

func TestRepoMaintBranchCachePrunesExpiredAndCaps(t *testing.T) {
	const prefix = "test-owner/repo-"
	t.Cleanup(func() {
		repoMaintBranchCacheMu.Lock()
		repoMaintBranchCache.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				repoMaintBranchCache.Delete(key)
			}
			return true
		})
		repoMaintBranchCacheMu.Unlock()
	})
	now := time.Now()
	repoMaintBranchCacheMu.Lock()
	repoMaintBranchCache.Store(prefix+"expired", cachedDefaultBranch{Name: "main", At: now.Add(-2 * time.Hour)})
	repoMaintBranchCache.Store(prefix+"fresh", cachedDefaultBranch{Name: "main", At: now.Add(-time.Minute)})
	pruneRepoMaintBranchCacheLocked(now, prefix+"fresh")
	repoMaintBranchCacheMu.Unlock()
	if _, ok := repoMaintBranchCache.Load(prefix + "expired"); ok {
		t.Fatal("expired default-branch entry was not pruned")
	}

	repoMaintBranchCacheMu.Lock()
	for i := 0; i < repoMaintBranchCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		pruneRepoMaintBranchCacheLocked(now, key)
		repoMaintBranchCache.Store(key, cachedDefaultBranch{Name: "main", At: now})
	}
	repoMaintBranchCacheMu.Unlock()
	live := 0
	repoMaintBranchCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > repoMaintBranchCacheMaxEntries {
		t.Fatalf("branch cache size = %d, want <= %d", live, repoMaintBranchCacheMaxEntries)
	}
}

func TestViewerProgressTailStaysBounded(t *testing.T) {
	const prefix = "test-viewer-progress-"
	t.Cleanup(func() {
		viewerProgressTail.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				viewerProgressTail.Delete(key)
			}
			return true
		})
	})
	session := prefix + "dup"
	if rememberViewerProgressTail(session, "step") {
		t.Fatal("first progress delivery should not be a duplicate")
	}
	if !rememberViewerProgressTail(session, "step") {
		t.Fatal("repeated progress text should collapse")
	}
	if rememberViewerProgressTail(session, "other") {
		t.Fatal("changed progress text should relay")
	}

	for i := 0; i < viewerProgressTailMaxSessions+20; i++ {
		rememberViewerProgressTail(fmt.Sprintf("%s%d", prefix, i), "step")
	}
	live := 0
	viewerProgressTail.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > viewerProgressTailMaxSessions {
		t.Fatalf("viewer progress tail size = %d, want <= %d", live, viewerProgressTailMaxSessions)
	}
}

func TestWorkBuddyCatalogCachePrunesExpiredAndCaps(t *testing.T) {
	const prefix = "test-workbuddy-cache-"
	t.Cleanup(func() {
		workBuddyCatalogCache.Lock()
		for key := range workBuddyCatalogCache.items {
			if strings.HasPrefix(key, prefix) {
				delete(workBuddyCatalogCache.items, key)
			}
		}
		workBuddyCatalogCache.Unlock()
	})
	now := time.Now()
	workBuddyCatalogCache.Lock()
	if workBuddyCatalogCache.items == nil {
		workBuddyCatalogCache.items = make(map[string]workBuddyCatalogHit)
	}
	workBuddyCatalogCache.items[prefix+"expired"] = workBuddyCatalogHit{at: now.Add(-2 * workBuddyCatalogTTL)}
	workBuddyCatalogCache.items[prefix+"fresh"] = workBuddyCatalogHit{at: now.Add(-time.Minute)}
	pruneWorkBuddyCatalogCacheLocked(now, prefix+"fresh")
	_, expiredStill := workBuddyCatalogCache.items[prefix+"expired"]
	workBuddyCatalogCache.Unlock()
	if expiredStill {
		t.Fatal("expired workBuddy catalog entry was not pruned")
	}

	workBuddyCatalogCache.Lock()
	for i := 0; i < workBuddyCatalogCacheCap+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		pruneWorkBuddyCatalogCacheLocked(now, key)
		workBuddyCatalogCache.items[key] = workBuddyCatalogHit{at: now}
	}
	live := 0
	for range workBuddyCatalogCache.items {
		live++
	}
	workBuddyCatalogCache.Unlock()
	if live > workBuddyCatalogCacheCap {
		t.Fatalf("workBuddy catalog cache size = %d, want <= %d", live, workBuddyCatalogCacheCap)
	}
}

func TestScreenshotCooldownScopesPruneExpired(t *testing.T) {
	h := &IMMessageHandler{}
	now := time.Now()
	h.recordScreenshotAtForScope("owner:old", true, now.Add(-time.Minute))
	h.recordScreenshotAtForScope("owner:recent", true, now.Add(-5*time.Second))
	h.recordScreenshotAtForScope("owner:new", true, now)
	if _, ok := h.screenshotCooldowns.Load("owner:old"); ok {
		t.Fatal("expired screenshot cooldown entry was not pruned")
	}
	if _, ok := h.screenshotCooldowns.Load("owner:recent"); !ok {
		t.Fatal("recent screenshot cooldown entry should remain")
	}
	if got := h.lastScreenshotAtForScope("owner:new", true); !got.Equal(now) {
		t.Fatalf("new scope cooldown = %v, want %v", got, now)
	}

	for i := 0; i < screenshotCooldownScopesMax+10; i++ {
		h.recordScreenshotAtForScope(fmt.Sprintf("owner:cap:%d", i), true, now)
	}
	live := 0
	h.screenshotCooldowns.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > screenshotCooldownScopesMax {
		t.Fatalf("screenshot cooldown scopes = %d, want <= %d", live, screenshotCooldownScopesMax)
	}
}
