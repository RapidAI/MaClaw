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


