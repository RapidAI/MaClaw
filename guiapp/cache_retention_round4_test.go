package guiapp

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFileTypeIconCacheStaysBounded(t *testing.T) {
	const prefix = "test-file-type-icon-cache-"
	t.Cleanup(func() {
		fileTypeIconCache.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				fileTypeIconCache.Delete(key)
			}
			return true
		})
	})

	for i := 0; i < fileTypeIconCacheMaxEntries+20; i++ {
		rememberFileTypeIcon(fmt.Sprintf("%s%d", prefix, i), fileTypeIconEntry{url: "data:image/png;base64,AA=="})
	}
	live := 0
	fileTypeIconCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > fileTypeIconCacheMaxEntries {
		t.Fatalf("file type icon cache size = %d, want <= %d", live, fileTypeIconCacheMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, fileTypeIconCacheMaxEntries+19)
	if _, ok := cachedFileTypeIcon(newest); !ok {
		t.Fatal("newest file type icon entry was evicted")
	}
}

func TestExpertDefCacheStaysBounded(t *testing.T) {
	const prefix = "test-expert-def-cache-"
	t.Cleanup(func() {
		expertDefCache.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				expertDefCache.Delete(key)
			}
			return true
		})
	})

	now := time.Now()
	staleKey := prefix + "stale"
	freshKey := prefix + "fresh"
	expertDefCache.Store(staleKey, expertDefCacheEntry{def: &ExpertDefinition{}, expiresAt: now.Add(-time.Minute)})
	expertDefCache.Store(freshKey, expertDefCacheEntry{def: &ExpertDefinition{}, expiresAt: now.Add(time.Minute)})
	pruneExpertDefCache(now, freshKey)
	if _, ok := expertDefCache.Load(staleKey); ok {
		t.Fatal("expired expert definition cache entry was not pruned")
	}
	if _, ok := expertDefCache.Load(freshKey); !ok {
		t.Fatal("live expert definition cache entry was pruned")
	}

	for i := 0; i < expertDefCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		expertDefCache.Store(key, expertDefCacheEntry{def: &ExpertDefinition{}, expiresAt: now.Add(time.Minute)})
		pruneExpertDefCache(now, key)
	}
	live := 0
	expertDefCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > expertDefCacheMaxEntries {
		t.Fatalf("expert definition cache size = %d, want <= %d", live, expertDefCacheMaxEntries)
	}
	newestKey := fmt.Sprintf("%s%d", prefix, expertDefCacheMaxEntries+9)
	if _, ok := expertDefCache.Load(newestKey); !ok {
		t.Fatal("newest expert definition cache entry was evicted")
	}
}

func TestRemoteCodegraphBootstrapTryStaysBounded(t *testing.T) {
	const prefix = "test-remote-codegraph-bootstrap-"
	t.Cleanup(func() {
		remoteCodegraphBootstrapTry.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				remoteCodegraphBootstrapTry.Delete(key)
			}
			return true
		})
	})

	for i := 0; i < remoteCodegraphBootstrapCacheMax+10; i++ {
		rememberRemoteCodegraphBootstrapDone(fmt.Sprintf("%s%d", prefix, i))
	}
	live := 0
	remoteCodegraphBootstrapTry.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > remoteCodegraphBootstrapCacheMax {
		t.Fatalf("remote codegraph bootstrap entries = %d, want <= %d", live, remoteCodegraphBootstrapCacheMax)
	}
	newest := fmt.Sprintf("%s%d", prefix, remoteCodegraphBootstrapCacheMax+9)
	if _, ok := remoteCodegraphBootstrapTry.Load(newest); !ok {
		t.Fatal("newest remote codegraph bootstrap entry was evicted")
	}

	runningKey := prefix + "running"
	remoteCodegraphBootstrapTry.Store(runningKey, remoteCodegraphBootstrapRunning)
	rememberRemoteCodegraphBootstrapDone(prefix + "trigger")
	if _, ok := remoteCodegraphBootstrapTry.Load(runningKey); !ok {
		t.Fatal("in-flight bootstrap claim was evicted by pruning")
	}
}

func TestCodegraphIndexFailedStaysBounded(t *testing.T) {
	const prefix = "test-codegraph-index-failed-"
	t.Cleanup(func() {
		codegraphIndexMu.Lock()
		for key := range codegraphIndexFailed {
			if strings.HasPrefix(key, prefix) {
				delete(codegraphIndexFailed, key)
			}
		}
		codegraphIndexMu.Unlock()
	})

	for i := 0; i < codegraphIndexFailedMaxEntries+10; i++ {
		codegraphRememberIndexFailure(fmt.Sprintf("%s%d", prefix, i))
	}
	newest := fmt.Sprintf("%s%d", prefix, codegraphIndexFailedMaxEntries+9)
	codegraphIndexMu.Lock()
	live := len(codegraphIndexFailed)
	_, hasNewest := codegraphIndexFailed[newest]
	codegraphIndexMu.Unlock()
	if live > codegraphIndexFailedMaxEntries {
		t.Fatalf("codegraph index failed entries = %d, want <= %d", live, codegraphIndexFailedMaxEntries)
	}
	if !hasNewest {
		t.Fatal("newest codegraph index failed entry was evicted")
	}
}

func TestMobileBackendSSHTasksMapStaysBounded(t *testing.T) {
	client := &RemoteHubClient{}
	const prefix = "test-mobile-ssh-task-"
	for i := 0; i < mobileBackendSSHTaskMapMaxEntries+10; i++ {
		client.rememberMobileBackendSSHTask(fmt.Sprintf("%s%d", prefix, i), fmt.Sprintf("bg_%d", i))
	}
	live := 0
	client.mobileBackendSSHTasks.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > mobileBackendSSHTaskMapMaxEntries {
		t.Fatalf("mobile backend ssh task map size = %d, want <= %d", live, mobileBackendSSHTaskMapMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, mobileBackendSSHTaskMapMaxEntries+9)
	if got, ok := client.mobileBackendSSHCoreTaskID(newest); !ok || got != fmt.Sprintf("bg_%d", mobileBackendSSHTaskMapMaxEntries+9) {
		t.Fatalf("newest mobile backend ssh task mapping missing: ok=%v got=%q", ok, got)
	}
}

func TestMCPObservationRefreshInFlightStaysBounded(t *testing.T) {
	const prefix = "test-mcp-observation-refresh-"
	t.Cleanup(func() {
		mcpObservationRefreshInFlight.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				mcpObservationRefreshInFlight.Delete(key)
			}
			return true
		})
	})

	now := time.Now()
	staleKey := prefix + "stale"
	freshKey := prefix + "fresh"
	mcpObservationRefreshInFlight.Store(staleKey, now.Add(-2*time.Hour))
	mcpObservationRefreshInFlight.Store(freshKey, now.Add(-time.Minute))
	pruneMCPObservationRefreshInFlight(now, freshKey)
	if _, ok := mcpObservationRefreshInFlight.Load(staleKey); ok {
		t.Fatal("stale refresh entry was not pruned")
	}
	if _, ok := mcpObservationRefreshInFlight.Load(freshKey); !ok {
		t.Fatal("fresh refresh entry was pruned")
	}

	for i := 0; i < mcpObservationRefreshMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		mcpObservationRefreshInFlight.Store(key, now)
		pruneMCPObservationRefreshInFlight(now, key)
	}
	live := 0
	mcpObservationRefreshInFlight.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > mcpObservationRefreshMaxEntries {
		t.Fatalf("mcp observation refresh map size = %d, want <= %d", live, mcpObservationRefreshMaxEntries)
	}
	newestKey := fmt.Sprintf("%s%d", prefix, mcpObservationRefreshMaxEntries+9)
	if _, ok := mcpObservationRefreshInFlight.Load(newestKey); !ok {
		t.Fatal("newest mcp observation refresh entry was evicted")
	}
}
