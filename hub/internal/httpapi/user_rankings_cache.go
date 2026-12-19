package httpapi

import (
	"context"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// rankingCacheEntry holds pre-computed ranking data for a specific
// (tenantID, period, periodLabel) combination.
// Rows are sorted by TotalTokens descending (default dimension).
type rankingCacheEntry struct {
	Rows        []userRankingRow
	GeneratedAt time.Time
}

// rankingPeriodWindow is one ranking period window refreshed together so a
// tenant's daily, weekly and monthly rows share one heartbeat scan.
type rankingPeriodWindow struct {
	period string
	start  time.Time
	end    time.Time
	label  string
}

// tenantLister is the subset of store.TenantRepository used by the cache.
type tenantLister interface {
	List(ctx context.Context) ([]*store.Tenant, error)
}

// RankingCache pre-computes user rankings on a background timer so that
// HTTP handlers return instantly from cache instead of running expensive
// SQL aggregation queries on every request.
//
// Rankings are computed per-tenant: each tenant's ranking is independent.
// The background refresh covers all known tenants (from TenantRepository)
// so that any tenant's ranking page opens instantly.
//
// Thread safety: Get/GetOrCompute return a snapshot copy of the rows slice,
// safe to sort in-place without affecting other concurrent readers.
type RankingCache struct {
	sessions userUsageSummarizer
	users    store.UserRepository
	tenants  tenantLister // nil = only compute default tenant

	mu    sync.RWMutex
	cache map[string]*rankingCacheEntry // key = tenantID + "|" + period + "|" + label

	// inflight tracks on-demand computations in progress, keyed by cache key.
	// This prevents thundering herd per-key without globally serializing
	// unrelated keys (unlike a single computeMu).
	inflight   map[string]*inflightEntry
	inflightMu sync.Mutex

	refreshInterval time.Duration
	startOnce       sync.Once
	stopOnce        sync.Once
	stopCh          chan struct{}
	stopped         chan struct{}
}

type userDurationRangeSummarizer interface {
	SummarizeUserDurationsRanges(ctx context.Context, tenantID string, ranges []store.UserDurationRange, now time.Time) ([][]store.UserDurationSummary, error)
}

// userUsagePresenceProbe is an optional probe implemented by the session
// repository. When present, the refresh skips tenants with no token usage and
// no heartbeat points in the widest ranking window instead of running three
// period aggregations for them (CPU-10).
type userUsagePresenceProbe interface {
	HasUserUsageInRange(ctx context.Context, tenantID string, start, end time.Time) (bool, error)
}

type inflightEntry struct {
	done   chan struct{}      // closed when computation is complete
	result *rankingCacheEntry // nil if computation failed
}

// NewRankingCache creates a ranking cache that refreshes every interval.
// tenants may be nil (only default tenant is pre-computed; others computed on first request).
// Call Start() to begin background refresh and Stop() on shutdown.
func NewRankingCache(sessions userUsageSummarizer, users store.UserRepository, tenants tenantLister, interval time.Duration) *RankingCache {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	return &RankingCache{
		sessions:        sessions,
		users:           users,
		tenants:         tenants,
		cache:           make(map[string]*rankingCacheEntry),
		inflight:        make(map[string]*inflightEntry),
		refreshInterval: interval,
		stopCh:          make(chan struct{}),
		stopped:         make(chan struct{}),
	}
}

// Start begins background refresh. Non-blocking. Repeated calls are no-ops.
// The initial refresh runs asynchronously. Requests arriving before it completes
// will be handled by GetOrCompute (on-demand computation with caching).
func (rc *RankingCache) Start() {
	rc.startOnce.Do(func() {
		go rc.loop()
	})
}

// Stop halts background refresh and waits for the goroutine to exit. Safe to
// call repeatedly and from several goroutines; Start must be called first.
// Any in-flight refresh will be interrupted via stopCh (checked between tenants).
func (rc *RankingCache) Stop() {
	rc.stopOnce.Do(func() {
		close(rc.stopCh)
	})
	<-rc.stopped
}

func (rc *RankingCache) loop() {
	defer close(rc.stopped)
	// Initial refresh — warm up the cache before first ticker fires.
	rc.refresh()
	ticker := time.NewTicker(rc.refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-rc.stopCh:
			return
		case <-ticker.C:
			rc.refresh()
		}
	}
}

// refresh rebuilds rankings for all known tenants across current
// daily/weekly/monthly periods.
func (rc *RankingCache) refresh() {
	started := time.Now()
	now := started.UTC()

	// Derive context from stopCh so SQL queries are cancelled on shutdown.
	ctx, cancel := rc.contextFromStop()
	defer cancel()

	// Collect all tenant IDs to pre-compute.
	tenantIDs := rc.collectTenantIDs()

	periods := make([]rankingPeriodWindow, 0, 3)
	var probeStart, probeEnd time.Time
	for _, period := range []string{"daily", "weekly", "monthly"} {
		start, end, label := userRankingRange(nil, period, now)
		periods = append(periods, rankingPeriodWindow{period: period, start: start, end: end, label: label})
		if probeStart.IsZero() || start.Before(probeStart) {
			probeStart = start
		}
		if probeEnd.IsZero() || end.After(probeEnd) {
			probeEnd = end
		}
	}
	probe, hasProbe := rc.sessions.(userUsagePresenceProbe)

	newCache := make(map[string]*rankingCacheEntry, len(tenantIDs)*len(periods))
	interrupted := false
	skipped := 0
	computed := 0
	queries := 0

	for _, tid := range tenantIDs {
		// Check for shutdown between tenants (early exit).
		select {
		case <-rc.stopCh:
			interrupted = true
			log.Printf("[ranking-cache] refresh interrupted by shutdown after %d/%d tenants", computed+skipped, len(tenantIDs))
			goto commit
		default:
		}
		if hasProbe && probe != nil {
			queries++
			active, err := probe.HasUserUsageInRange(ctx, tid, probeStart, probeEnd)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("[ranking-cache] usage probe failed (tenant=%s): %v (computing anyway)", tid, err)
				}
			} else if !active {
				skipped++
				// Cache the empty ranking so requests for an idle tenant stay
				// instant instead of falling back to on-demand aggregation.
				for _, p := range periods {
					newCache[tid+"|"+p.period+"|"+p.label] = &rankingCacheEntry{Rows: []userRankingRow{}, GeneratedAt: now}
				}
				continue
			}
		}
		entries, tenantQueries := rc.computeEntries(ctx, tid, periods, now)
		queries += tenantQueries
		computed++
		for key, entry := range entries {
			newCache[tid+"|"+key] = entry
		}
	}

commit:
	// Write results even on partial completion — partial fresh data is
	// better than fully stale data during graceful shutdown.
	if len(newCache) > 0 {
		rc.mu.Lock()
		rc.cache = newCache
		rc.mu.Unlock()
	}

	elapsed := time.Since(started)
	if !interrupted {
		log.Printf("[ranking-cache] refreshed %d entries for %d/%d tenants (skipped %d idle, %d queries) in %v", len(newCache), computed, len(tenantIDs), skipped, queries, elapsed.Round(time.Millisecond))
	}
}

// contextFromStop returns a context that is cancelled when stopCh is closed.
func (rc *RankingCache) contextFromStop() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-rc.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// collectTenantIDs returns all tenant IDs to pre-compute rankings for.
// Always includes DefaultTenantID. If TenantRepository is available,
// includes all tenants from the database.
func (rc *RankingCache) collectTenantIDs() []string {
	seen := map[string]struct{}{store.DefaultTenantID: {}}
	if rc.tenants != nil {
		tenants, err := rc.tenants.List(context.Background())
		if err != nil {
			log.Printf("[ranking-cache] failed to list tenants: %v (using default only)", err)
		} else {
			for _, t := range tenants {
				if t != nil && t.ID != "" {
					seen[t.ID] = struct{}{}
				}
			}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (rc *RankingCache) computeEntry(ctx context.Context, tenantID string, start, end, now time.Time) *rankingCacheEntry {
	if rc.sessions == nil {
		return nil
	}
	ctxTenant := store.WithTenant(ctx, tenantID)

	tokenRows, err := rc.sessions.SummarizeUserTokenUsage(ctxTenant, tenantID, start, end)
	if err != nil {
		if ctx.Err() == nil { // don't log if cancelled by shutdown
			log.Printf("[ranking-cache] SummarizeUserTokenUsage failed (tenant=%s): %v", tenantID, err)
		}
		return nil
	}
	durationRows, err := rc.sessions.SummarizeUserDurations(ctxTenant, tenantID, start, end, now)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[ranking-cache] SummarizeUserDurations failed (tenant=%s): %v", tenantID, err)
		}
		return nil
	}

	merged := mergeUserRankingRows(ctxTenant, tenantID, rc.users, tokenRows, durationRows)
	assignUserRankingRanks(merged)
	// Store sorted by tokens (default dimension). Handlers copy and re-sort as needed.
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].TotalTokens > merged[j].TotalTokens
	})

	return &rankingCacheEntry{
		Rows:        merged,
		GeneratedAt: now,
	}
}

// computeEntries fills every period of one tenant. Token usage is read per
// period from the indexed daily table; durations share one heartbeat scan via
// SummarizeUserDurationsRanges when the repository supports it.
func (rc *RankingCache) computeEntries(ctx context.Context, tenantID string, periods []rankingPeriodWindow, now time.Time) (map[string]*rankingCacheEntry, int) {
	entries := map[string]*rankingCacheEntry{}
	queries := 0
	if rc.sessions == nil || len(periods) == 0 {
		return entries, queries
	}
	ctxTenant := store.WithTenant(ctx, tenantID)
	tokenRowsByPeriod := make([][]store.UserTokenSummary, len(periods))
	for i, p := range periods {
		queries++
		rows, err := rc.sessions.SummarizeUserTokenUsage(ctxTenant, tenantID, p.start, p.end)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[ranking-cache] SummarizeUserTokenUsage failed (tenant=%s): %v", tenantID, err)
			}
			return entries, queries
		}
		tokenRowsByPeriod[i] = rows
	}
	durationRowsByPeriod := make([][]store.UserDurationSummary, len(periods))
	if rangeSummarizer, ok := rc.sessions.(userDurationRangeSummarizer); ok {
		ranges := make([]store.UserDurationRange, len(periods))
		for i, p := range periods {
			ranges[i] = store.UserDurationRange{Start: p.start, End: p.end}
		}
		queries++
		rowsByRange, err := rangeSummarizer.SummarizeUserDurationsRanges(ctxTenant, tenantID, ranges, now)
		if err == nil && len(rowsByRange) == len(periods) {
			for i := range periods {
				durationRowsByPeriod[i] = rowsByRange[i]
			}
		} else {
			if err != nil && ctx.Err() == nil {
				log.Printf("[ranking-cache] SummarizeUserDurationsRanges failed (tenant=%s): %v", tenantID, err)
			}
			for i, p := range periods {
				queries++
				rows, loadErr := rc.sessions.SummarizeUserDurations(ctxTenant, tenantID, p.start, p.end, now)
				if loadErr != nil {
					if ctx.Err() == nil {
						log.Printf("[ranking-cache] SummarizeUserDurations failed (tenant=%s): %v", tenantID, loadErr)
					}
					return entries, queries
				}
				durationRowsByPeriod[i] = rows
			}
		}
	} else {
		for i, p := range periods {
			queries++
			rows, err := rc.sessions.SummarizeUserDurations(ctxTenant, tenantID, p.start, p.end, now)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("[ranking-cache] SummarizeUserDurations failed (tenant=%s): %v", tenantID, err)
				}
				return entries, queries
			}
			durationRowsByPeriod[i] = rows
		}
	}
	for i, p := range periods {
		if rc.users != nil {
			// mergeUserRankingRows preloads tenant users and their identities.
			queries += 2
		}
		merged := mergeUserRankingRows(ctxTenant, tenantID, rc.users, tokenRowsByPeriod[i], durationRowsByPeriod[i])
		assignUserRankingRanks(merged)
		sort.SliceStable(merged, func(a, b int) bool {
			return merged[a].TotalTokens > merged[b].TotalTokens
		})
		entries[p.period+"|"+p.label] = &rankingCacheEntry{Rows: merged, GeneratedAt: now}
	}
	return entries, queries
}

// Get retrieves a snapshot copy of cached ranking rows for the given parameters.
// Returns nil if cache miss. The returned slice is safe to sort in-place.
func (rc *RankingCache) Get(tenantID, period, label string) *rankingCacheEntry {
	key := tenantID + "|" + period + "|" + label
	rc.mu.RLock()
	entry := rc.cache[key]
	rc.mu.RUnlock()
	if entry == nil {
		return nil
	}
	return rc.copyEntry(entry)
}

// copyEntry returns a shallow copy of the entry with a copied rows slice.
func (rc *RankingCache) copyEntry(entry *rankingCacheEntry) *rankingCacheEntry {
	copied := make([]userRankingRow, len(entry.Rows))
	copy(copied, entry.Rows)
	return &rankingCacheEntry{
		Rows:        copied,
		GeneratedAt: entry.GeneratedAt,
	}
}

// GetOrCompute returns cached data if available, otherwise computes on-demand.
// Uses per-key deduplication to prevent thundering herd — if multiple goroutines
// request the same missing key, only one computes while others wait.
// The returned slice is a copy safe to sort in-place.
func (rc *RankingCache) GetOrCompute(ctx context.Context, tenantID, period, label string, start, end time.Time) *rankingCacheEntry {
	// Fast path: cache hit.
	entry := rc.Get(tenantID, period, label)
	if entry != nil {
		return entry
	}

	key := tenantID + "|" + period + "|" + label

	// Check if another goroutine is already computing this key.
	rc.inflightMu.Lock()
	if inf, ok := rc.inflight[key]; ok {
		// Another goroutine is computing — wait for it.
		rc.inflightMu.Unlock()
		select {
		case <-inf.done:
			if inf.result != nil {
				return rc.copyEntry(inf.result)
			}
			return nil
		case <-ctx.Done():
			return nil
		}
	}

	// We're the first — register inflight entry and compute.
	inf := &inflightEntry{done: make(chan struct{})}
	rc.inflight[key] = inf
	rc.inflightMu.Unlock()

	// Always unregister and wake waiters, even when computeEntry panics:
	// otherwise the key stays marked in-flight forever and every later caller
	// waits on inf.done until its own context ends, never recomputing.
	defer func() {
		rc.inflightMu.Lock()
		if rc.inflight[key] == inf {
			delete(rc.inflight, key)
		}
		rc.inflightMu.Unlock()
		close(inf.done)
	}()

	// Compute and store result.
	now := time.Now().UTC()
	computed := rc.computeEntry(ctx, tenantID, start, end, now)

	// Cache the result (even if nil — we'll just return nil).
	if computed != nil {
		rc.mu.Lock()
		rc.cache[key] = computed
		rc.mu.Unlock()
		inf.result = computed
	}

	if computed == nil {
		return nil
	}
	return rc.copyEntry(computed)
}
