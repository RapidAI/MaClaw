package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClusterEndpointSelectorAntiThunderingHerdAndFailover(t *testing.T) {
	sel := NewClusterEndpointSelector(nil, nil)
	sel.SetSeedForTest(42)

	// Three healthy nodes with similar quality scores, but n1 is 90% loaded while n2/n3 are 10% loaded!
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "n1", ShardID: "shard-0", BaseURL: "https://hub1.example.com", Weight: 100, QualityScore: 95, Routable: true, ActiveConns: 900, MaxConns: 1000},
		{NodeID: "n2", ShardID: "shard-0", BaseURL: "https://hub2.example.com", Weight: 100, QualityScore: 95, Routable: true, ActiveConns: 100, MaxConns: 1000},
		{NodeID: "n3", ShardID: "shard-0", BaseURL: "https://hub3.example.com", Weight: 100, QualityScore: 94, Routable: true, ActiveConns: 100, MaxConns: 1000},
	})

	counts := map[string]int{}
	for i := 0; i < 600; i++ {
		ep, ok := sel.Select("shard-0", "")
		if !ok {
			t.Fatal("expected routable endpoint")
		}
		counts[ep.NodeID]++
	}
	// Anti-thundering-herd: both n2 and n3 must receive substantial traffic, and overloaded n1 must receive far less!
	if counts["n2"] < 150 || counts["n3"] < 150 {
		t.Fatalf("expected balanced Top-K spread across n2 and n3, got %v", counts)
	}
	if counts["n1"] >= counts["n2"] {
		t.Fatalf("expected heavily loaded n1 to shed load relative to n2: %v", counts)
	}

	// Live probe + peer discovery via /api/client/quality and /api/client/endpoints.
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/client/quality":
			_ = json.NewEncoder(w).Encode(clusterQualityWire{
				OK: true, ClusterID: "hub-prod", ShardID: "shard-0", NodeID: "n1",
				QualityScore: 98, Routable: true, ActiveConns: 10, MaxConns: 1000,
			})
		case "/api/client/endpoints":
			_ = json.NewEncoder(w).Encode(clusterEndpointsWire{
				OK: true, ClusterID: "hub-prod",
				Nodes: []ClusterEndpoint{
					{NodeID: "n1", BaseURL: srvURL, QualityScore: 98, Routable: true},
					{NodeID: "n2", BaseURL: "https://hub2-discovered.example.com", QualityScore: 95, Routable: true},
				},
			})
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	sel2 := NewClusterEndpointSelector(srv.Client(), []string{srvURL})
	sel2.ProbeAll(context.Background())

	// Verify discoverFrom's /api/client/endpoints (which omits ActiveConns/MaxConns) did NOT clobber
	// the directly probed ActiveConns=10, MaxConns=1000, QualityScore=98 on srvURL!
	sel2.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "n1", BaseURL: srvURL, QualityScore: 50, Routable: true},
	})
	probedEp, ok := sel2.Select("", "https://hub2-discovered.example.com")
	if !ok || probedEp.ActiveConns != 10 || probedEp.MaxConns != 1000 || probedEp.QualityScore != 98 {
		t.Fatalf("expected UpdateEndpoints to preserve probed telemetry, got %+v ok=%v", probedEp, ok)
	}

	// Exclude srvURL (simulating n1 dying) -> must fail over to auto-discovered hub2!
	ep, ok := sel2.Select("", srvURL)
	if !ok || ep.BaseURL != "https://hub2-discovered.example.com" {
		t.Fatalf("expected failover to discovered peer, got %+v ok=%v", ep, ok)
	}

	// Graceful close(1001) delay must stay in [100ms, 800ms].
	d := sel2.ReconnectDelay(true, 1)
	if d < 100*1e6 || d > 800*1e6 {
		t.Fatalf("unexpected graceful close(1001) reconnect delay: %v", d)
	}
}

func TestEnrollmentMultiHubClusterFailover(t *testing.T) {
	// Primary Hub node returns 503 (draining); sibling Hub node succeeds.
	hubDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "draining", http.StatusServiceUnavailable)
	}))
	defer hubDown.Close()

	hubHealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/enroll/start" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "approved",
			"user_id":       "u-100",
			"email":         "alice@example.com",
			"machine_id":    "m-100",
			"machine_token": "tok-100",
		})
	}))
	defer hubHealthy.Close()

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/entry/resolve":
			_ = json.NewEncoder(w).Encode(HubCenterResolveResult{
				Email:        "alice@example.com",
				Mode:         "direct",
				DefaultHubID: "hub-prod-1",
				Hubs: []HubCenterResolveHub{
					{
						HubID:          "hub-prod-1",
						ClusterID:      "cluster-prod-1",
						Name:           "Prod Hub Cluster",
						BaseURL:        hubDown.URL,
						Status:         "online",
						Visibility:     "public",
						EnrollmentMode: "open",
						Endpoints: []ClusterEndpoint{
							{NodeID: "n1", BaseURL: hubDown.URL, QualityScore: 90, Routable: true},
							{NodeID: "n2", BaseURL: hubHealthy.URL, QualityScore: 95, Routable: true},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer center.Close()

	origDefaults := DefaultRemoteHubCenterURLs
	DefaultRemoteHubCenterURLs = []string{center.URL}
	defer func() { DefaultRemoteHubCenterURLs = origDefaults }()

	client := &EnrollmentClient{HTTPClient: center.Client()}
	res, err := client.Enroll(context.Background(), EnrollConfig{
		Email:        "alice@example.com",
		HubCenterURL: center.URL,
		ClientID:     "client-failover-test",
		MachineName:  "dev-laptop",
	})
	if err != nil {
		t.Fatalf("Enroll failed to fail over to healthy sibling Hub: %v", err)
	}
	if res.HubURL != hubHealthy.URL {
		t.Fatalf("expected HubURL=%s after failover, got %s", hubHealthy.URL, res.HubURL)
	}
	if res.HubClusterID != "cluster-prod-1" {
		t.Fatalf("expected HubClusterID=cluster-prod-1, got %q", res.HubClusterID)
	}
	if len(res.HubEndpoints) != 2 {
		t.Fatalf("expected 2 cluster endpoints propagated, got %d", len(res.HubEndpoints))
	}
}

func TestClusterEndpointSelectorActiveOverStandbyPriorityAndFailover(t *testing.T) {
	sel := NewClusterEndpointSelector(nil, nil)
	sel.SetSeedForTest(7)
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "active-1", ShardID: "shard-0", Role: "active", BaseURL: "https://active1.example.com", Priority: 100, Weight: 100, QualityScore: 95, Routable: true},
		{NodeID: "standby-1", ShardID: "shard-0", Role: "standby", BaseURL: "https://standby1.example.com", Weight: 100, QualityScore: 100, Routable: true},
	})

	// While active-1 is healthy, standby-1 (default priority 50) MUST NOT take normal traffic.
	for i := 0; i < 100; i++ {
		ep, ok := sel.Select("shard-0", "")
		if !ok || ep.NodeID != "active-1" {
			t.Fatalf("expected active-1 over healthy standby-1, got %+v ok=%v", ep, ok)
		}
	}

	// When active-1 is excluded (failover), standby-1 MUST take over immediately!
	ep, ok := sel.Select("shard-0", "https://active1.example.com")
	if !ok || ep.NodeID != "standby-1" {
		t.Fatalf("expected failover to standby-1 when active-1 excluded, got %+v ok=%v", ep, ok)
	}
}

func TestClusterEndpointSelectorProbeAllDeadActiveFailsOverToStandby(t *testing.T) {
	activeAlive := true
	activeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !activeAlive {
			http.Error(w, "service down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "node_id": "active-1", "shard_id": "shard-0", "role": "active",
			"quality_score": 100, "routable": true, "active_conns": 10, "max_conns": 1000,
		})
	}))
	defer activeSrv.Close()

	standbySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "node_id": "standby-1", "shard_id": "shard-0", "role": "standby",
			"quality_score": 100, "routable": true, "active_conns": 0, "max_conns": 1000,
		})
	}))
	defer standbySrv.Close()

	sel := NewClusterEndpointSelector(activeSrv.Client(), []string{activeSrv.URL, standbySrv.URL})
	sel.SetSeedForTest(11)
	sel.ProbeAll(context.Background())

	// While both are healthy, active-1 (Priority=100) wins over standby-1 (Role=standby -> Priority=50).
	if ep, ok := sel.Select("shard-0", ""); !ok || ep.NodeID != "active-1" {
		t.Fatalf("expected active-1 while healthy, got %+v ok=%v", ep, ok)
	}

	// Active crashes (returns 503): a single ProbeAll MUST mark active-1 non-routable so
	// Select fails over to standby-1 immediately despite active-1's higher Priority=100!
	activeAlive = false
	sel.ProbeAll(context.Background())
	if ep, ok := sel.Select("shard-0", ""); !ok || ep.NodeID != "standby-1" {
		t.Fatalf("expected immediate failover to standby-1 after active-1 probe failed, got %+v ok=%v", ep, ok)
	}

	// Active recovers: next ProbeAll flips active-1 back to routable and restores priority preference.
	activeAlive = true
	sel.ProbeAll(context.Background())
	if ep, ok := sel.Select("shard-0", ""); !ok || ep.NodeID != "active-1" {
		t.Fatalf("expected recovery back to active-1 once healthy again, got %+v ok=%v", ep, ok)
	}
}

func TestClusterEndpointSelectorRecoverAfterAllOfflineOutage(t *testing.T) {
	// Simulate local Wi-Fi outage: both endpoints fail direct ProbeAll -> both become Routable=false.
	downA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	downB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer downA.Close()
	defer downB.Close()

	sel := NewClusterEndpointSelector(downA.Client(), []string{downA.URL, downB.URL})
	sel.ProbeAll(context.Background())

	tried := map[string]bool{downA.URL: true}
	if _, ok := sel.SelectExcluding("", tried); ok {
		t.Fatalf("expected SelectExcluding to return false while all endpoints unroutable")
	}

	// Fallback recovery must still yield untried sibling downB so reconnect can recover after Wi-Fi returns!
	fb, ok := sel.SelectFallbackExcluding(tried)
	if !ok || fb.BaseURL != downB.URL {
		t.Fatalf("expected SelectFallbackExcluding to return %s, got %+v ok=%v", downB.URL, fb, ok)
	}

	// Once real dial succeeds on downB, RecordOutcome(true) MUST heal Routable=true & QualityScore>0!
	sel.RecordOutcome(downB.URL, true)
	got, ok := sel.Select("", "")
	if !ok || got.BaseURL != downB.URL || !got.Routable || got.QualityScore <= 0 {
		t.Fatalf("expected healed routable endpoint %s after RecordOutcome(true), got %+v ok=%v", downB.URL, got, ok)
	}

	// Fresh UpdateEndpoints reporting downA back online (Routable=true) MUST revive it even though
	// a prior ProbeAll marked it unroutable, and witness/worker endpoints must never be selected.
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "a", BaseURL: downA.URL, Role: "active", Priority: 100, QualityScore: 95, Routable: true},
		{NodeID: "w", BaseURL: "https://witness.example.com", Role: "witness", Priority: 200, QualityScore: 100, Routable: true},
	})
	if rev, ok := sel.SelectExcluding("", map[string]bool{downB.URL: true}); !ok || rev.BaseURL != downA.URL {
		t.Fatalf("expected UpdateEndpoints to revive downA (and ignore witness), got %+v ok=%v", rev, ok)
	}
	if _, ok := sel.SelectFallbackExcluding(map[string]bool{downA.URL: true, downB.URL: true}); ok {
		t.Fatalf("SelectFallbackExcluding must never return witness role")
	}
}

func TestClusterEndpointSelectorCaseNormalizationAndFallbackRoleGuard(t *testing.T) {
	// 1. Mixed-case scheme & host must deduplicate into one canonical endpoint key.
	sel := NewClusterEndpointSelector(nil, []string{"HTTPS://Hub1.Example.COM/"})
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "n1", BaseURL: "https://hub1.example.com", Role: "active", Priority: 100, QualityScore: 95, Routable: true},
	})
	sel.mu.RLock()
	nEntries := len(sel.endpoints)
	sel.mu.RUnlock()
	if nEntries != 1 {
		t.Fatalf("expected mixed-case URLs to deduplicate to 1 entry, got %d", nEntries)
	}

	// 2. Last-resort Select(excludeURL=witness) must NEVER return a witness endpoint.
	selW := NewClusterEndpointSelector(nil, nil)
	selW.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "w1", BaseURL: "https://witness.example.com", Role: "witness", Priority: 100, QualityScore: 100, Routable: true},
	})
	if ep, ok := selW.Select("", "https://witness.example.com"); ok {
		t.Fatalf("Select last-resort fallback must never return witness endpoint, got %+v", ep)
	}

	// 3. ProbeAll must preserve reported QualityScore=0 (not inflate to 60 via RecordOutcome).
	overloaded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "node_id": "hot-1", "shard_id": "shard-0", "role": "active",
			"quality_score": 0, "routable": true, "active_conns": 9999, "max_conns": 10000,
		})
	}))
	defer overloaded.Close()
	selP := NewClusterEndpointSelector(overloaded.Client(), []string{overloaded.URL})
	selP.ProbeAll(context.Background())
	ep, ok := selP.Select("", "")
	if !ok || ep.QualityScore != 0 {
		t.Fatalf("expected ProbeAll to preserve exact QualityScore=0, got %+v ok=%v", ep, ok)
	}
}

func TestClusterEndpointSelectorProbeAllNoStaleReviveAndRolePromotion(t *testing.T) {
	// 1. Dead node A fails direct ProbeAll, while healthy node B's /api/client/endpoints
	//    still lists A as Routable=true. ProbeAll MUST keep A unroutable!
	deadA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer deadA.Close()

	roleB := "standby"
	var healthyBURL string
	healthyB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/client/quality":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "node_id": "n-b", "shard_id": "shard-0", "role": roleB,
				"quality_score": 500, "routable": true, "active_conns": 1, "max_conns": 1000,
			})
		case "/api/client/endpoints":
			prioB := 50
			if roleB == "active" {
				prioB = 0
			}
			_ = json.NewEncoder(w).Encode(clusterEndpointsWire{
				OK: true, ClusterID: "cls",
				Nodes: []ClusterEndpoint{
					{NodeID: "n-a", BaseURL: deadA.URL, Role: "active", Priority: 100, QualityScore: 100, Routable: true},
					{NodeID: "n-b", BaseURL: healthyBURL, Role: roleB, Priority: prioB, QualityScore: 95, Routable: true},
				},
			})
		}
	}))
	defer healthyB.Close()
	healthyBURL = healthyB.URL

	sel := NewClusterEndpointSelector(healthyB.Client(), []string{deadA.URL, healthyBURL})
	sel.ProbeAll(context.Background())

	// Dead A must NOT have been revived by B's stale /api/client/endpoints!
	if ep, ok := sel.SelectExcluding("", map[string]bool{healthyBURL: true}); ok {
		t.Fatalf("stale peer discovery revived deadA inside same ProbeAll round: %+v", ep)
	}
	// B's QualityScore > 100 must be clamped to 100, and standby role starts at Priority=50.
	epB, ok := sel.Select("", "")
	if !ok || epB.BaseURL != healthyBURL || epB.QualityScore != 100 || epB.Priority != 50 {
		t.Fatalf("expected healthyB clamped score=100 priority=50, got %+v ok=%v", epB, ok)
	}

	// 2. Promote B from standby -> active: next ProbeAll must restore Priority=100.
	roleB = "active"
	sel.ProbeAll(context.Background())
	epB2, ok := sel.Select("", "")
	if !ok || epB2.Priority != 100 {
		t.Fatalf("expected standby->active promotion to restore Priority=100, got %+v ok=%v", epB2, ok)
	}

	// 3. UpdateEndpoints on an already-probed endpoint must also transition default priority
	//    on active -> standby -> active (Priority: 0) and clamp QualityScore to [0, 100].
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "n-b", BaseURL: healthyBURL, Role: "standby", Priority: 0, QualityScore: 999, Routable: true},
		{NodeID: "n-c", BaseURL: "https://hub-c.example.com", Role: "active", Priority: 100, QualityScore: 999, Routable: true},
	})
	epB3, ok := sel.SelectExcluding("", map[string]bool{"https://hub-c.example.com": true})
	if !ok || epB3.Priority != 50 {
		t.Fatalf("expected UpdateEndpoints active->standby to drop Priority=50, got %+v ok=%v", epB3, ok)
	}
	epC, ok := sel.SelectExcluding("", map[string]bool{healthyBURL: true})
	if !ok || epC.QualityScore != 100 {
		t.Fatalf("expected UpdateEndpoints to clamp QualityScore=999 to 100, got %+v ok=%v", epC, ok)
	}
	sel.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "n-b", BaseURL: healthyBURL, Role: "active", Priority: 0, QualityScore: 90, Routable: true},
	})
	epB4, ok := sel.SelectExcluding("", map[string]bool{"https://hub-c.example.com": true})
	if !ok || epB4.Priority != 100 {
		t.Fatalf("expected UpdateEndpoints standby->active to restore Priority=100, got %+v ok=%v", epB4, ok)
	}

	// 4. ProbeAll against a minimal /api/client/quality omitting node_id/shard_id must preserve known metadata.
	minimal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "quality_score": 88, "routable": true})
	}))
	defer minimal.Close()
	selMin := NewClusterEndpointSelector(minimal.Client(), nil)
	selMin.UpdateEndpoints([]ClusterEndpoint{
		{NodeID: "hub-min", ShardID: "shard-3", BaseURL: minimal.URL, Role: "active", Priority: 100, QualityScore: 80, Routable: true},
	})
	selMin.ProbeAll(context.Background())
	epMin, ok := selMin.Select("shard-3", "")
	if !ok || epMin.NodeID != "hub-min" || epMin.ShardID != "shard-3" || epMin.QualityScore != 88 {
		t.Fatalf("expected ProbeAll to preserve NodeID/ShardID when omitted, got %+v ok=%v", epMin, ok)
	}
}

