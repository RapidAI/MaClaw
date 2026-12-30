package remote

import (
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// ClusterEndpoint describes one routable endpoint belonging to either a Hub cluster
// or a Hub Center cluster.
type ClusterEndpoint struct {
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name,omitempty"`
	ShardID      string `json:"shard_id,omitempty"`
	Role         string `json:"role,omitempty"`
	BaseURL      string `json:"base_url"`
	Priority     int    `json:"priority,omitempty"`
	Weight       int    `json:"weight,omitempty"`
	QualityScore int    `json:"quality_score"`
	Routable     bool   `json:"routable"`
	ActiveConns  int    `json:"active_conns,omitempty"`
	MaxConns     int    `json:"max_conns,omitempty"`
	RTTMs        int64  `json:"rtt_ms,omitempty"`
}

type clusterQualityWire struct {
	OK            bool   `json:"ok"`
	ClusterID     string `json:"cluster_id,omitempty"`
	ShardID       string `json:"shard_id,omitempty"`
	NodeID        string `json:"node_id,omitempty"`
	Role          string `json:"role,omitempty"`
	ServiceStatus string `json:"service_status,omitempty"`
	QualityScore  int    `json:"quality_score"`
	Routable      bool   `json:"routable"`
	ActiveConns   int    `json:"active_conns,omitempty"`
	MaxConns      int    `json:"max_conns,omitempty"`
}

type clusterEndpointsWire struct {
	OK                 bool              `json:"ok"`
	ClusterID          string            `json:"cluster_id,omitempty"`
	CanonicalPublicURL string            `json:"canonical_public_url,omitempty"`
	Nodes              []ClusterEndpoint `json:"nodes"`
}

// ClusterEndpointSelector is the unified multi-endpoint discovery, health-probing,
// and anti-thundering-herd failover selector shared by Hub and Hub Center clients.
type ClusterEndpointSelector struct {
	mu          sync.RWMutex
	endpoints   map[string]*ClusterEndpoint // normalized base_url -> endpoint
	probed      map[string]bool             // endpoints with fresh direct /api/client/quality telemetry
	failPenalty map[string]int              // normalized base_url -> recent failure penalty
	topKDelta   int
	rng         *rand.Rand
	client      *http.Client
}

// NewClusterEndpointSelector creates a ClusterEndpointSelector initialized with seed URLs.
func NewClusterEndpointSelector(client *http.Client, seedURLs []string) *ClusterEndpointSelector {
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	s := &ClusterEndpointSelector{
		endpoints:   make(map[string]*ClusterEndpoint),
		probed:      make(map[string]bool),
		failPenalty: make(map[string]int),
		topKDelta:   10,
		rng:         rand.New(rand.NewSource(time.Now().UnixNano())),
		client:      client,
	}
	s.AddSeeds(seedURLs)
	return s
}

// SetSeedForTest makes weighted Top-K selection deterministic in unit tests.
func (s *ClusterEndpointSelector) SetSeedForTest(seed int64) {
	s.mu.Lock()
	s.rng = rand.New(rand.NewSource(seed))
	s.mu.Unlock()
}

// AddSeeds merges candidate base URLs into the selector.
func (s *ClusterEndpointSelector) AddSeeds(urls []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range urls {
		u := normalizeClusterURL(raw)
		if u == "" {
			continue
		}
		if _, exists := s.endpoints[u]; !exists {
			s.endpoints[u] = &ClusterEndpoint{
				BaseURL:      u,
				Weight:       100,
				Priority:     100,
				QualityScore: 80,
				Routable:     true,
			}
		}
	}
}

// UpdateEndpoints merges discovered ClusterEndpoint records (e.g. from HubCenter /api/entry/resolve
// or from a Hub's /api/client/endpoints) without clobbering locally probed RTT/load/quality telemetry.
func (s *ClusterEndpointSelector) UpdateEndpoints(list []ClusterEndpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ep := range list {
		u := normalizeClusterURL(ep.BaseURL)
		if u == "" {
			continue
		}
		rawWeight := ep.Weight
		rawPriority := ep.Priority
		cp := ep
		cp.BaseURL = u
		if cp.QualityScore > 100 {
			cp.QualityScore = 100
		} else if cp.QualityScore < 0 {
			cp.QualityScore = 0
		}
		if cp.Weight <= 0 {
			cp.Weight = 100
		}
		if cp.Priority <= 0 {
			if strings.EqualFold(cp.Role, "standby") {
				cp.Priority = 50
			} else {
				cp.Priority = 100
			}
		}
		if existing := s.endpoints[u]; existing != nil && s.probed[u] {
			if cp.NodeID != "" {
				existing.NodeID = cp.NodeID
			}
			if cp.NodeName != "" {
				existing.NodeName = cp.NodeName
			}
			if cp.ShardID != "" {
				existing.ShardID = cp.ShardID
			}
			if cp.Role != "" {
				existing.Role = cp.Role
			}
			if rawPriority > 0 {
				existing.Priority = rawPriority
			} else if cp.Role != "" {
				if strings.EqualFold(cp.Role, "standby") && existing.Priority == 100 {
					existing.Priority = 50
				} else if strings.EqualFold(cp.Role, "active") && existing.Priority == 50 {
					existing.Priority = 100
				}
			}
			if rawWeight > 0 {
				existing.Weight = rawWeight
			}
			// Honor an explicit unroutable signal (e.g. peer draining/offline), and allow a
			// fresh discovery signal with Routable=true to revive a previously probe-failed
			// node; otherwise keep directly probed RTTMs, load, and QualityScore intact.
			if !cp.Routable {
				existing.Routable = false
				existing.QualityScore = 0
			} else if !existing.Routable {
				existing.Routable = true
				if cp.QualityScore > 0 {
					existing.QualityScore = cp.QualityScore
				} else if existing.QualityScore <= 0 {
					existing.QualityScore = 80
				}
			}
			continue
		}
		s.endpoints[u] = &cp
	}
}

// RecordOutcome updates failure memory for baseURL.
func (s *ClusterEndpointSelector) RecordOutcome(baseURL string, ok bool) {
	u := normalizeClusterURL(baseURL)
	if u == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		if cur := s.failPenalty[u]; cur > 0 {
			s.failPenalty[u] = cur - 3
			if s.failPenalty[u] < 0 {
				s.failPenalty[u] = 0
			}
		}
		if ep := s.endpoints[u]; ep != nil {
			ep.Routable = true
			if ep.QualityScore <= 0 {
				ep.QualityScore = 60
			}
		}
	} else {
		p := s.failPenalty[u] + 5
		if p > 30 {
			p = 30
		}
		s.failPenalty[u] = p
		if ep := s.endpoints[u]; ep != nil {
			ep.QualityScore -= 10
			if ep.QualityScore < 0 {
				ep.QualityScore = 0
			}
		}
	}
}

func (s *ClusterEndpointSelector) markProbeFailed(ctx context.Context, u string) {
	if ctx.Err() == nil {
		s.mu.Lock()
		if ep := s.endpoints[u]; ep != nil {
			ep.Routable = false
			ep.QualityScore = 0
		}
		s.probed[u] = true
		s.mu.Unlock()
	}
	s.RecordOutcome(u, false)
}

// ProbeAll probes /api/client/quality across all known endpoints concurrently and
// refreshes peer discovery via /api/client/endpoints from a responsive routable node
// without letting stale peer views revive endpoints that just failed direct probing.
func (s *ClusterEndpointSelector) ProbeAll(ctx context.Context) {
	s.mu.RLock()
	urls := make([]string, 0, len(s.endpoints))
	for u := range s.endpoints {
		urls = append(urls, u)
	}
	s.mu.RUnlock()

	var wg sync.WaitGroup
	var resMu sync.Mutex
	failedThisRound := make(map[string]bool)
	var discoverCandidates []string

	for _, u := range urls {
		u := u
		wg.Add(1)
		go func() {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			start := time.Now()
			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, u+"/api/client/quality", nil)
			if err != nil {
				s.markProbeFailed(ctx, u)
				resMu.Lock()
				failedThisRound[u] = true
				resMu.Unlock()
				return
			}
			resp, err := s.client.Do(req)
			if err != nil {
				s.markProbeFailed(ctx, u)
				resMu.Lock()
				failedThisRound[u] = true
				resMu.Unlock()
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				s.markProbeFailed(ctx, u)
				resMu.Lock()
				failedThisRound[u] = true
				resMu.Unlock()
				return
			}
			var q clusterQualityWire
			if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&q); err != nil {
				s.markProbeFailed(ctx, u)
				resMu.Lock()
				failedThisRound[u] = true
				resMu.Unlock()
				return
			}
			rtt := time.Since(start).Milliseconds()

			qScore := q.QualityScore
			if qScore > 100 {
				qScore = 100
			} else if qScore < 0 {
				qScore = 0
			}

			s.mu.Lock()
			ep := s.endpoints[u]
			if ep == nil {
				ep = &ClusterEndpoint{BaseURL: u, Weight: 100, Priority: 100}
				s.endpoints[u] = ep
			}
			if q.NodeID != "" {
				ep.NodeID = q.NodeID
			}
			if q.ShardID != "" {
				ep.ShardID = q.ShardID
			}
			if q.Role != "" {
				ep.Role = q.Role
				if strings.EqualFold(q.Role, "standby") && ep.Priority == 100 {
					ep.Priority = 50
				} else if strings.EqualFold(q.Role, "active") && ep.Priority == 50 {
					ep.Priority = 100
				}
			}
			ep.QualityScore = qScore
			ep.Routable = q.Routable
			if !q.Routable {
				ep.QualityScore = 0
			} else if s.failPenalty[u] > 0 {
				// Direct live /api/client/quality confirmed healthy: decay or clear stale penalty
				// without clobbering ep.QualityScore across probe goroutines.
				if qScore >= 50 {
					s.failPenalty[u] = 0
				} else if s.failPenalty[u] > 3 {
					s.failPenalty[u] -= 3
				} else {
					s.failPenalty[u] = 0
				}
			}
			ep.ActiveConns = q.ActiveConns
			ep.MaxConns = q.MaxConns
			ep.RTTMs = rtt
			s.probed[u] = true
			s.mu.Unlock()

			if q.Routable {
				resMu.Lock()
				discoverCandidates = append(discoverCandidates, u)
				resMu.Unlock()
			} else {
				resMu.Lock()
				failedThisRound[u] = true
				resMu.Unlock()
			}
		}()
	}
	wg.Wait()

	for _, u := range discoverCandidates {
		if ctx.Err() != nil {
			break
		}
		if s.discoverFrom(ctx, u, failedThisRound) {
			break
		}
	}
}

func (s *ClusterEndpointSelector) discoverFrom(ctx context.Context, baseURL string, failedThisRound map[string]bool) bool {
	dCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dCtx, http.MethodGet, baseURL+"/api/client/endpoints", nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var view clusterEndpointsWire
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&view); err == nil && len(view.Nodes) > 0 {
		filtered := make([]ClusterEndpoint, 0, len(view.Nodes))
		for _, ep := range view.Nodes {
			u := normalizeClusterURL(ep.BaseURL)
			if failedThisRound[u] {
				// Never let a sibling's stale catalog revive an endpoint that just failed
				// our own direct /api/client/quality probe in this same round.
				ep.Routable = false
				ep.QualityScore = 0
			}
			filtered = append(filtered, ep)
		}
		s.UpdateEndpoints(filtered)
		return true
	}
	return false
}

// Select picks one routable endpoint (optionally filtered to preferredShardID) using
// Anti-Thundering-Herd load-aware Top-K weighted randomization:
//   - Computes effectiveScore = priority + quality_score - fail_penalty - rtt_penalty
//   - Forms the Top-K pool of all routable endpoints within topKDelta (10 pts) of best
//   - Picks weighted by weight * (1 - active_conns/max_conns), spreading mass reconnects evenly!
func (s *ClusterEndpointSelector) Select(preferredShardID, excludeURL string) (ClusterEndpoint, bool) {
	exclude := normalizeClusterURL(excludeURL)
	var excludeSet map[string]bool
	if exclude != "" {
		excludeSet = map[string]bool{exclude: true}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectLocked(preferredShardID, excludeSet, exclude)
}

// SelectExcluding picks one routable endpoint excluding every URL in excludeURLs,
// returning (zero, false) if no untried routable endpoint remains.
func (s *ClusterEndpointSelector) SelectExcluding(preferredShardID string, excludeURLs map[string]bool) (ClusterEndpoint, bool) {
	norm := make(map[string]bool, len(excludeURLs))
	for raw, skip := range excludeURLs {
		if skip {
			if u := normalizeClusterURL(raw); u != "" {
				norm[u] = true
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectLocked(preferredShardID, norm, "")
}

func isNonTrafficClusterRole(role string) bool {
	return strings.EqualFold(role, "witness") || strings.EqualFold(role, "worker")
}

// SelectFallbackExcluding picks the highest-priority untried endpoint even if all
// endpoints were previously marked unroutable (e.g. during a local client Wi-Fi outage),
// allowing reconnect loops to self-heal once local connectivity returns.
func (s *ClusterEndpointSelector) SelectFallbackExcluding(excludeURLs map[string]bool) (ClusterEndpoint, bool) {
	norm := make(map[string]bool, len(excludeURLs))
	for raw, skip := range excludeURLs {
		if skip {
			if u := normalizeClusterURL(raw); u != "" {
				norm[u] = true
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var best ClusterEndpoint
	bestScore := -1 << 30
	found := false
	for u, ep := range s.endpoints {
		if ep == nil || norm[u] || ep.BaseURL == "" || isNonTrafficClusterRole(ep.Role) {
			continue
		}
		prio := ep.Priority
		if prio <= 0 {
			prio = 100
		}
		sc := prio + ep.QualityScore - s.failPenalty[u]
		if !found || sc > bestScore || (sc == bestScore && u < best.BaseURL) {
			best = *ep
			bestScore = sc
			found = true
		}
	}
	return best, found
}

func (s *ClusterEndpointSelector) selectLocked(preferredShardID string, excludeSet map[string]bool, fallbackURL string) (ClusterEndpoint, bool) {
	type scored struct {
		ep    ClusterEndpoint
		score int
		w     float64
	}
	var pool []scored
	for u, ep := range s.endpoints {
		if ep == nil || !ep.Routable || excludeSet[u] || isNonTrafficClusterRole(ep.Role) {
			continue
		}
		if preferredShardID != "" && ep.ShardID != "" && ep.ShardID != preferredShardID {
			continue
		}
		prio := ep.Priority
		if prio <= 0 {
			prio = 100
		}
		sc := prio + ep.QualityScore - s.failPenalty[u] - int(ep.RTTMs/50)
		w := float64(ep.Weight)
		if w <= 0 {
			w = 100
		}
		if ep.MaxConns > 0 && ep.ActiveConns >= 0 {
			loadRatio := float64(ep.ActiveConns) / float64(ep.MaxConns)
			if loadRatio > 0.95 {
				loadRatio = 0.95
			}
			w *= (1.0 - loadRatio)
		}
		if w < 1.0 {
			w = 1.0
		}
		pool = append(pool, scored{ep: *ep, score: sc, w: w})
	}
	if len(pool) == 0 && preferredShardID != "" {
		// Fall back to any routable shard endpoint (PeerRelay will forward transparently).
		return s.selectLocked("", excludeSet, fallbackURL)
	}
	if len(pool) == 0 {
		// Last-resort fallback: for single-exclude Select, return fallbackURL if still routable.
		if fallbackURL != "" {
			if ep := s.endpoints[fallbackURL]; ep != nil && ep.Routable && !isNonTrafficClusterRole(ep.Role) {
				return *ep, true
			}
		}
		return ClusterEndpoint{}, false
	}

	sort.Slice(pool, func(i, j int) bool {
		if pool[i].score != pool[j].score {
			return pool[i].score > pool[j].score
		}
		return pool[i].ep.BaseURL < pool[j].ep.BaseURL
	})
	bestScore := pool[0].score
	topPool := pool[:1]
	for i := 1; i < len(pool); i++ {
		if bestScore-pool[i].score <= s.topKDelta {
			topPool = append(topPool, pool[i])
		} else {
			break
		}
	}

	totalW := 0.0
	for _, it := range topPool {
		totalW += it.w
	}
	pick := s.rng.Float64() * totalW
	acc := 0.0
	for _, it := range topPool {
		acc += it.w
		if pick <= acc {
			return it.ep, true
		}
	}
	return topPool[0].ep, true
}

// ReconnectDelay returns a jittered anti-thundering-herd reconnect backoff:
//   - On graceful drain close(1001): 100ms..800ms jittered spread
//   - On hard crash: 200ms..2000ms+ jittered exponential backoff capped at 30s
func (s *ClusterEndpointSelector) ReconnectDelay(gracefulClose1001 bool, attempt int) time.Duration {
	s.mu.Lock()
	r := s.rng.Float64()
	s.mu.Unlock()

	if gracefulClose1001 && attempt <= 1 {
		return time.Duration(100+int(r*700)) * time.Millisecond
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 6 {
		attempt = 6
	}
	baseMs := 200 << attempt
	if baseMs > 30000 {
		baseMs = 30000
	}
	// Full jitter in [50%, 100%] of baseMs.
	ms := baseMs/2 + int(r*float64(baseMs/2))
	return time.Duration(ms) * time.Millisecond
}

func normalizeClusterURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/")
}
