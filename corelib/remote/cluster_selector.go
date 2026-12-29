package remote

import (
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	mu           sync.RWMutex
	endpoints    map[string]*ClusterEndpoint // normalized base_url -> endpoint
	probed       map[string]bool             // endpoints with fresh direct /api/client/quality telemetry
	failPenalty  map[string]int              // normalized base_url -> recent failure penalty
	preferredURL string
	topKDelta    int
	rng          *rand.Rand
	client       *http.Client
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
			}
			if rawWeight > 0 {
				existing.Weight = rawWeight
			}
			// Honor an explicit unroutable signal (e.g. peer draining/offline), but keep
			// directly probed RTTMs, ActiveConns, MaxConns, and QualityScore intact.
			if !cp.Routable {
				existing.Routable = false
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
		s.preferredURL = u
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
// refreshes peer discovery via /api/client/endpoints from the first responsive node
// whose discovery endpoint succeeds.
func (s *ClusterEndpointSelector) ProbeAll(ctx context.Context) {
	s.mu.RLock()
	urls := make([]string, 0, len(s.endpoints))
	for u := range s.endpoints {
		urls = append(urls, u)
	}
	s.mu.RUnlock()

	var wg sync.WaitGroup
	var discovered atomic.Bool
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
				return
			}
			resp, err := s.client.Do(req)
			if err != nil {
				s.markProbeFailed(ctx, u)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				s.markProbeFailed(ctx, u)
				return
			}
			var q clusterQualityWire
			if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&q); err != nil {
				s.markProbeFailed(ctx, u)
				return
			}
			rtt := time.Since(start).Milliseconds()

			s.mu.Lock()
			ep := s.endpoints[u]
			if ep == nil {
				ep = &ClusterEndpoint{BaseURL: u, Weight: 100, Priority: 100}
				s.endpoints[u] = ep
			}
			ep.NodeID = q.NodeID
			ep.ShardID = q.ShardID
			if q.Role != "" {
				ep.Role = q.Role
				if strings.EqualFold(q.Role, "standby") && ep.Priority == 100 {
					ep.Priority = 50
				}
			}
			ep.QualityScore = q.QualityScore
			ep.Routable = q.Routable
			ep.ActiveConns = q.ActiveConns
			ep.MaxConns = q.MaxConns
			ep.RTTMs = rtt
			s.probed[u] = true
			s.mu.Unlock()
			s.RecordOutcome(u, q.Routable)

			if q.Routable && !discovered.Load() {
				if s.discoverFrom(ctx, u) {
					discovered.Store(true)
				}
			}
		}()
	}
	wg.Wait()
}

func (s *ClusterEndpointSelector) discoverFrom(ctx context.Context, baseURL string) bool {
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
		s.UpdateEndpoints(view.Nodes)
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

func (s *ClusterEndpointSelector) selectLocked(preferredShardID string, excludeSet map[string]bool, fallbackURL string) (ClusterEndpoint, bool) {
	type scored struct {
		ep    ClusterEndpoint
		score int
		w     float64
	}
	var pool []scored
	for u, ep := range s.endpoints {
		if ep == nil || !ep.Routable || excludeSet[u] {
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
			if ep := s.endpoints[fallbackURL]; ep != nil && ep.Routable {
				return *ep, true
			}
		}
		return ClusterEndpoint{}, false
	}

	sort.Slice(pool, func(i, j int) bool { return pool[i].score > pool[j].score })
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
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}
