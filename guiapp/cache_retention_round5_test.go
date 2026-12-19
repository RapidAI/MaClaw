package guiapp

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSkillArtifactRegistryFingerprintCacheStaysBounded(t *testing.T) {
	const prefix = "test-skill-artifact-fingerprint-"
	t.Cleanup(func() {
		skillArtifactRegistryWriteFingerprints.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				skillArtifactRegistryWriteFingerprints.Delete(key)
			}
			return true
		})
	})

	for i := 0; i < skillArtifactRegistryFingerprintCacheMaxEntries+10; i++ {
		rememberSkillArtifactRegistryFingerprint(fmt.Sprintf("%s%d", prefix, i), fmt.Sprintf("fp-%d", i))
	}
	live := 0
	skillArtifactRegistryWriteFingerprints.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > skillArtifactRegistryFingerprintCacheMaxEntries {
		t.Fatalf("artifact fingerprint cache size = %d, want <= %d", live, skillArtifactRegistryFingerprintCacheMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, skillArtifactRegistryFingerprintCacheMaxEntries+9)
	if got, ok := skillArtifactRegistryWriteFingerprints.Load(newest); !ok || got != fmt.Sprintf("fp-%d", skillArtifactRegistryFingerprintCacheMaxEntries+9) {
		t.Fatalf("newest artifact fingerprint missing: ok=%v got=%v", ok, got)
	}
}

func TestStickyConflictPruneAtStaysBounded(t *testing.T) {
	const prefix = "test-sticky-conflict-prune-"
	t.Cleanup(func() {
		stickyConflictPruneAt.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				stickyConflictPruneAt.Delete(key)
			}
			return true
		})
	})

	for i := 0; i < stickyConflictPruneUserMaxEntries+10; i++ {
		rememberStickyConflictPruneAt(fmt.Sprintf("%s%d", prefix, i))
	}
	live := 0
	stickyConflictPruneAt.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > stickyConflictPruneUserMaxEntries {
		t.Fatalf("sticky conflict prune map size = %d, want <= %d", live, stickyConflictPruneUserMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, stickyConflictPruneUserMaxEntries+9)
	if _, ok := stickyConflictPruneAt.Load(newest); !ok {
		t.Fatal("newest sticky conflict prune timestamp was evicted")
	}
}

func TestCodingInteractiveAcceptanceRememberedStaysBounded(t *testing.T) {
	const prefix = "test-coding-interactive-acceptance-"
	codingExecCheckpointEpochMu.Lock()
	saved := make(map[string]*codingInteractiveAcceptanceRecord, len(codingInteractiveAcceptanceRemembered))
	for k, v := range codingInteractiveAcceptanceRemembered {
		saved[k] = v
	}
	codingExecCheckpointEpochMu.Unlock()
	t.Cleanup(func() {
		codingExecCheckpointEpochMu.Lock()
		for k := range codingInteractiveAcceptanceRemembered {
			delete(codingInteractiveAcceptanceRemembered, k)
		}
		for k, v := range saved {
			codingInteractiveAcceptanceRemembered[k] = v
		}
		codingExecCheckpointEpochMu.Unlock()
	})

	for i := 0; i < codingInteractiveAcceptanceMaxEntries+10; i++ {
		userID := fmt.Sprintf("%s%d", prefix, i)
		codingExecCheckpointEpochMu.Lock()
		rememberCodingInteractiveAcceptanceLocked(userID, codingInteractiveAcceptanceRecord{
			Artifact: fmt.Sprintf("artifact-%d", i),
			Status:   acceptanceStatusPassed,
		})
		codingExecCheckpointEpochMu.Unlock()
	}
	codingExecCheckpointEpochMu.Lock()
	live := len(codingInteractiveAcceptanceRemembered)
	newest := fmt.Sprintf("%s%d", prefix, codingInteractiveAcceptanceMaxEntries+9)
	rec := codingInteractiveAcceptanceRemembered[newest]
	codingExecCheckpointEpochMu.Unlock()
	if live > codingInteractiveAcceptanceMaxEntries {
		t.Fatalf("interactive acceptance map size = %d, want <= %d", live, codingInteractiveAcceptanceMaxEntries)
	}
	if rec == nil || rec.Artifact != fmt.Sprintf("artifact-%d", codingInteractiveAcceptanceMaxEntries+9) {
		t.Fatalf("newest interactive acceptance record missing: %+v", rec)
	}
}

func TestDesktopRequestRouteMapsStayBounded(t *testing.T) {
	const prefix = "test-desktop-request-route-"
	snapshot := func(m *sync.Map) map[any]any {
		out := map[any]any{}
		m.Range(func(k, v any) bool {
			out[k] = v
			return true
		})
		return out
	}
	restore := func(m *sync.Map, saved map[any]any) {
		m.Range(func(k, _ any) bool {
			m.Delete(k)
			return true
		})
		for k, v := range saved {
			m.Store(k, v)
		}
	}
	savedAskRun := snapshot(&desktopAskRunByRequest)
	savedAction := snapshot(&desktopActionByRequest)
	savedContinue := snapshot(&desktopContinueByRequest)
	t.Cleanup(func() {
		restore(&desktopAskRunByRequest, savedAskRun)
		restore(&desktopActionByRequest, savedAction)
		restore(&desktopContinueByRequest, savedContinue)
	})

	for i := 0; i < desktopRequestRouteMapMaxEntries+10; i++ {
		requestID := fmt.Sprintf("%s%d", prefix, i)
		setDesktopAskRun(requestID, fmt.Sprintf("run-%d", i))
		setDesktopBotAction(requestID, "start")
		setDesktopContinueSession(requestID, fmt.Sprintf("session-%d", i))
	}
	for name, m := range map[string]*sync.Map{
		"askRun":   &desktopAskRunByRequest,
		"action":   &desktopActionByRequest,
		"continue": &desktopContinueByRequest,
	} {
		live := 0
		m.Range(func(_, _ any) bool {
			live++
			return true
		})
		if live > desktopRequestRouteMapMaxEntries {
			t.Fatalf("%s request route map size = %d, want <= %d", name, live, desktopRequestRouteMapMaxEntries)
		}
		newest := fmt.Sprintf("%s%d", prefix, desktopRequestRouteMapMaxEntries+9)
		if _, ok := m.Load(newest); !ok {
			t.Fatalf("%s newest request route was evicted", name)
		}
	}
}

func TestRepoMaintTurnFactsStaysBoundedAndConsumed(t *testing.T) {
	const prefix = "test-repo-maint-turn-facts-"
	t.Cleanup(func() {
		repoMaintTurnFacts.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				repoMaintTurnFacts.Delete(key)
			}
			return true
		})
	})

	for i := 0; i < repoMaintTurnFactsMaxEntries+10; i++ {
		rememberRepoMaintTurnFact(fmt.Sprintf("%s%d", prefix, i), repoMaintTurnFact{Set: true, Outcome: "completed"})
	}
	live := 0
	repoMaintTurnFacts.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > repoMaintTurnFactsMaxEntries {
		t.Fatalf("repo maint turn facts size = %d, want <= %d", live, repoMaintTurnFactsMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, repoMaintTurnFactsMaxEntries+9)
	if _, ok := repoMaintTurnFacts.Load(newest); !ok {
		t.Fatal("newest repo maint turn fact was evicted")
	}

	orphan := prefix + "orphan"
	rememberRepoMaintTurnFact(orphan, repoMaintTurnFact{Set: true})
	var nilApp *App
	nilApp.finishRepoMaintTurn(orphan, false, nil)
	if _, ok := repoMaintTurnFacts.Load(orphan); ok {
		t.Fatal("repo maint turn fact stayed after finishing for a missing job")
	}
}

func TestVeDiscoverableCacheStaysBounded(t *testing.T) {
	app := &App{}
	const prefix = "test-ve-discoverable-"
	t.Cleanup(func() {
		app.veDiscoverableCache.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				app.veDiscoverableCache.Delete(key)
			}
			return true
		})
	})

	now := time.Now()
	expiredKey := prefix + "expired"
	app.veDiscoverableCache.Store(expiredKey, veDiscoverableCacheEntry{expiresAt: now.Add(-time.Minute)})
	freshKey := prefix + "fresh"
	app.rememberDiscoverableVECacheEntry(freshKey, veDiscoverableCacheEntry{expiresAt: now.Add(time.Minute)})
	if _, ok := app.veDiscoverableCache.Load(expiredKey); ok {
		t.Fatal("expired discoverable VE cache entry was not pruned")
	}
	if _, ok := app.veDiscoverableCache.Load(freshKey); !ok {
		t.Fatal("fresh discoverable VE cache entry was pruned")
	}

	for i := 0; i < veDiscoverableCacheMaxEntries+10; i++ {
		app.rememberDiscoverableVECacheEntry(fmt.Sprintf("%s%d", prefix, i), veDiscoverableCacheEntry{expiresAt: now.Add(time.Minute)})
	}
	live := 0
	app.veDiscoverableCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > veDiscoverableCacheMaxEntries {
		t.Fatalf("discoverable VE cache size = %d, want <= %d", live, veDiscoverableCacheMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, veDiscoverableCacheMaxEntries+9)
	if _, ok := app.veDiscoverableCache.Load(newest); !ok {
		t.Fatal("newest discoverable VE cache entry was evicted")
	}
}

func TestBotFilesAttemptMapsStayBounded(t *testing.T) {
	const prefix = "test-bot-files-attempt-"
	botFilesMu.Lock()
	savedStarted := make(map[string]time.Time, len(botFilesStarted))
	for k, v := range botFilesStarted {
		savedStarted[k] = v
	}
	savedGivenUp := make(map[string]bool, len(botFilesGivenUp))
	for k, v := range botFilesGivenUp {
		savedGivenUp[k] = v
	}
	botFilesMu.Unlock()
	t.Cleanup(func() {
		botFilesMu.Lock()
		botFilesStarted = savedStarted
		botFilesGivenUp = savedGivenUp
		botFilesMu.Unlock()
	})

	now := time.Now()
	botFilesMu.Lock()
	botFilesStarted[prefix+"stale"] = now.Add(-2 * time.Hour)
	for i := 0; i < botFilesAttemptMapMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		botFilesStarted[key] = now.Add(time.Duration(i) * time.Millisecond)
		botFilesGivenUp[key] = true
	}
	pruneBotFilesAttemptMapsLocked(now)
	startedLive := len(botFilesStarted)
	givenUpLive := len(botFilesGivenUp)
	_, staleKept := botFilesStarted[prefix+"stale"]
	newest := fmt.Sprintf("%s%d", prefix, botFilesAttemptMapMaxEntries+9)
	_, newestKept := botFilesStarted[newest]
	botFilesMu.Unlock()
	if startedLive > botFilesAttemptMapMaxEntries {
		t.Fatalf("bot files started map size = %d, want <= %d", startedLive, botFilesAttemptMapMaxEntries)
	}
	if givenUpLive > botFilesAttemptMapMaxEntries {
		t.Fatalf("bot files given-up map size = %d, want <= %d", givenUpLive, botFilesAttemptMapMaxEntries)
	}
	if staleKept {
		t.Fatal("stale bot files attempt was not pruned")
	}
	if !newestKept {
		t.Fatal("newest bot files attempt was evicted")
	}
}

func TestMaclawAppHubTLSPreflightCacheStaysBounded(t *testing.T) {
	const prefix = "test-tls-preflight-cache-"
	maclawAppHubTLSPreflightMu.Lock()
	saved := make(map[string]*maclawAppHubTLSPreflightCacheEntry, len(maclawAppHubTLSPreflightCache))
	for k, v := range maclawAppHubTLSPreflightCache {
		saved[k] = v
	}
	maclawAppHubTLSPreflightMu.Unlock()
	t.Cleanup(func() {
		maclawAppHubTLSPreflightMu.Lock()
		maclawAppHubTLSPreflightCache = saved
		maclawAppHubTLSPreflightMu.Unlock()
	})

	now := time.Now()
	maclawAppHubTLSPreflightMu.Lock()
	expiredKey := prefix + "expired"
	inflightKey := prefix + "inflight"
	maclawAppHubTLSPreflightCache[expiredKey] = &maclawAppHubTLSPreflightCacheEntry{expiresAt: now.Add(-time.Minute)}
	maclawAppHubTLSPreflightCache[inflightKey] = &maclawAppHubTLSPreflightCacheEntry{done: make(chan struct{})}
	keepKey := prefix + "keep"
	pruneMaclawAppHubTLSPreflightCacheLocked(now, keepKey)
	_, expiredKept := maclawAppHubTLSPreflightCache[expiredKey]
	_, inflightKept := maclawAppHubTLSPreflightCache[inflightKey]
	for i := 0; i < maclawAppHubTLSPreflightCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		maclawAppHubTLSPreflightCache[key] = &maclawAppHubTLSPreflightCacheEntry{expiresAt: now.Add(time.Minute)}
		pruneMaclawAppHubTLSPreflightCacheLocked(now, key)
	}
	live := len(maclawAppHubTLSPreflightCache)
	newest := fmt.Sprintf("%s%d", prefix, maclawAppHubTLSPreflightCacheMaxEntries+9)
	_, newestKept := maclawAppHubTLSPreflightCache[newest]
	maclawAppHubTLSPreflightMu.Unlock()
	if expiredKept {
		t.Fatal("expired TLS preflight cache entry was not pruned")
	}
	if !inflightKept {
		t.Fatal("in-flight TLS preflight entry was pruned")
	}
	if live > maclawAppHubTLSPreflightCacheMaxEntries {
		t.Fatalf("TLS preflight cache size = %d, want <= %d", live, maclawAppHubTLSPreflightCacheMaxEntries)
	}
	if !newestKept {
		t.Fatal("newest TLS preflight cache entry was evicted")
	}
}

func TestDesktopRunDeliveryCachesStayBounded(t *testing.T) {
	const prefix = "test-desktop-run-delivery-"
	activeDesktopRunsMu.Lock()
	savedShown := make(map[string]time.Time, len(shownDesktopRuns))
	for k, v := range shownDesktopRuns {
		savedShown[k] = v
	}
	savedAcked := make(map[string]struct{}, len(ackedDesktopRuns))
	for k, v := range ackedDesktopRuns {
		savedAcked[k] = v
	}
	savedPayloads := make(map[string]shownDesktopDeliveryPayload, len(shownDesktopDeliveryPayloads))
	for k, v := range shownDesktopDeliveryPayloads {
		savedPayloads[k] = v
	}
	activeDesktopRunsMu.Unlock()
	t.Cleanup(func() {
		activeDesktopRunsMu.Lock()
		shownDesktopRuns = savedShown
		ackedDesktopRuns = savedAcked
		shownDesktopDeliveryPayloads = savedPayloads
		activeDesktopRunsMu.Unlock()
	})

	now := time.Now()
	activeDesktopRunsMu.Lock()
	for i := 0; i < desktopRunDeliveryMapMaxEntries+10; i++ {
		key := fmt.Sprintf("%s%d", prefix, i)
		shownDesktopRuns[key] = now.Add(time.Duration(i) * time.Millisecond)
		ackedDesktopRuns[key] = struct{}{}
		shownDesktopDeliveryPayloads[key] = shownDesktopDeliveryPayload{Fingerprint: "fp", Payload: "{}"}
	}
	pruneDesktopRunDeliveryMapsLocked()
	shownLive := len(shownDesktopRuns)
	ackedLive := len(ackedDesktopRuns)
	payloadLive := len(shownDesktopDeliveryPayloads)
	newest := fmt.Sprintf("%s%d", prefix, desktopRunDeliveryMapMaxEntries+9)
	_, newestShown := shownDesktopRuns[newest]
	activeDesktopRunsMu.Unlock()
	if shownLive > desktopRunDeliveryMapMaxEntries {
		t.Fatalf("shown desktop runs size = %d, want <= %d", shownLive, desktopRunDeliveryMapMaxEntries)
	}
	if ackedLive > desktopRunDeliveryMapMaxEntries {
		t.Fatalf("acked desktop runs size = %d, want <= %d", ackedLive, desktopRunDeliveryMapMaxEntries)
	}
	if payloadLive > desktopRunDeliveryMapMaxEntries {
		t.Fatalf("shown desktop delivery payloads size = %d, want <= %d", payloadLive, desktopRunDeliveryMapMaxEntries)
	}
	if !newestShown {
		t.Fatal("newest shown desktop run was evicted")
	}
}
