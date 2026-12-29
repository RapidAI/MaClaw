package hubcluster

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

func TestHubClusterMultiDomainBindingDrainAndWitness(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN:                 filepath.Join(t.TempDir(), "hc.db"),
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	st, err := NewStore(ctx, p.Write, p.Read, clk)
	if err != nil {
		t.Fatal(err)
	}

	// Bind 3 domains and 2 physical nodes under ONE logical hub_id!
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:              "hub_prod_1",
		ClusterID:          "cls_prod_1",
		NodeID:             "n1",
		ShardID:            "shard-0",
		BaseURL:            "https://hub1.example.com",
		CanonicalPublicURL: "https://hub.example.com",
		ClusterDomains:     []string{"https://hub1.example.com", "https://hub2.example.com"},
		Priority:           100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:     "hub_prod_1",
		ClusterID: "cls_prod_1",
		NodeID:    "n2",
		ShardID:   "shard-0",
		BaseURL:   "https://hub2.example.com",
		Priority:  90,
	}); err != nil {
		t.Fatal(err)
	}

	resolvedHubID, err := st.ResolveHubIDByClusterID(ctx, "cls_prod_1")
	if err != nil || resolvedHubID != "hub_prod_1" {
		t.Fatalf("expected cls_prod_1 -> hub_prod_1, got %q err=%v", resolvedHubID, err)
	}

	domains, err := st.ListDomains(ctx, "hub_prod_1")
	if err != nil || len(domains) != 3 {
		t.Fatalf("expected 3 bound domains (hub, hub1, hub2), got %+v err=%v", domains, err)
	}

	// Drain n1 via admin control -> bestBaseURL MUST immediately switch to n2!
	if err := st.SetNodeDraining(ctx, "hub_prod_1", "n1", true); err != nil {
		t.Fatal(err)
	}
	cid, best, eps, err := st.ClientEndpointsForHub(ctx, "hub_prod_1")
	if err != nil || cid != "cls_prod_1" || best != "https://hub2.example.com" || len(eps) != 2 {
		t.Fatalf("unexpected client endpoints after draining n1: cid=%q best=%q eps=%+v err=%v", cid, best, eps, err)
	}

	// Simulate n2 missing heartbeats beyond 90s stale cutoff -> n2 becomes unroutable.
	clk.Advance(95 * time.Second)
	_, bestAfterStale, _, _ := st.ClientEndpointsForHub(ctx, "hub_prod_1")
	if bestAfterStale != "" {
		t.Fatalf("expected no healthy endpoints when n1 draining and n2 stale, got %q", bestAfterStale)
	}
	// n2 sends node-heartbeat -> immediately returns healthy!
	if err := st.RecordNodeHeartbeat(ctx, "hub_prod_1", NodeHeartbeatInput{
		ClusterID: "cls_prod_1", NodeID: "n2", BaseURL: "https://hub2.example.com", QualityScore: 97, ActiveConns: 42,
	}); err != nil {
		t.Fatal(err)
	}
	_, bestRecovered, _, _ := st.ClientEndpointsForHub(ctx, "hub_prod_1")
	if bestRecovered != "https://hub2.example.com" {
		t.Fatalf("expected n2 recovered after node-heartbeat, got %q", bestRecovered)
	}

	// Rolling restart: n2 self-drains during shutdown (draining=true), then restarts and reports draining=false ->
	// MUST recover automatically, whereas admin-drained n1 MUST remain drained across heartbeats!
	if err := st.RecordNodeHeartbeat(ctx, "hub_prod_1", NodeHeartbeatInput{
		ClusterID: "cls_prod_1", NodeID: "n2", BaseURL: "https://hub2.example.com", Draining: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordNodeHeartbeat(ctx, "hub_prod_1", NodeHeartbeatInput{
		ClusterID: "cls_prod_1", NodeID: "n1", BaseURL: "https://hub1.example.com", Draining: false,
	}); err != nil {
		t.Fatal(err)
	}
	_, bestBothDrained, _, _ := st.ClientEndpointsForHub(ctx, "hub_prod_1")
	if bestBothDrained != "" {
		t.Fatalf("expected no routable node while n1 admin-drained and n2 self-draining, got %q", bestBothDrained)
	}
	if err := st.RecordNodeHeartbeat(ctx, "hub_prod_1", NodeHeartbeatInput{
		ClusterID: "cls_prod_1", NodeID: "n2", BaseURL: "https://hub2.example.com", Draining: false, QualityScore: 99,
	}); err != nil {
		t.Fatal(err)
	}
	_, bestAfterRestart, _, _ := st.ClientEndpointsForHub(ctx, "hub_prod_1")
	if bestAfterRestart != "https://hub2.example.com" {
		t.Fatalf("expected self-drained n2 to auto-recover after restart, got %q", bestAfterRestart)
	}

	// Dynamically Seed-Joined n3 sends only node-heartbeat -> must auto-bind hub3.example.com in hub_cluster_domains!
	if err := st.RecordNodeHeartbeat(ctx, "hub_prod_1", NodeHeartbeatInput{
		ClusterID: "cls_prod_1", NodeID: "n3", ShardID: "shard-1", BaseURL: "https://hub3.example.com", QualityScore: 98,
	}); err != nil {
		t.Fatal(err)
	}
	domainsAfterN3, err := st.ListDomains(ctx, "hub_prod_1")
	if err != nil || len(domainsAfterN3) != 4 {
		t.Fatalf("expected 4 bound domains after n3 node-heartbeat (hub, hub1, hub2, hub3), got %+v err=%v", domainsAfterN3, err)
	}

	// Verify 2-node Witness namespaces leases cleanly per Hub cluster!
	witness, err := NewWitnessService(ctx, p.Write, p.Read, clk)
	if err != nil {
		t.Fatal(err)
	}
	v1 := witness.Vote(ctx, "hub_prod_1", coord.LeaseVoteRequest{LeaseKey: "im:t1:feishu", CandidateID: "n1", FencingToken: 1, TTLMs: 15000})
	if !v1.Granted {
		t.Fatalf("expected witness grant for hub_prod_1/n1")
	}
	v2 := witness.Vote(ctx, "hub_prod_1", coord.LeaseVoteRequest{LeaseKey: "im:t1:feishu", CandidateID: "n2", FencingToken: 2, TTLMs: 15000})
	if v2.Granted {
		t.Fatalf("witness must reject conflicting n2 while n1 lease is unexpired")
	}
	// Different Hub cluster with same lease key must be isolated!
	vOther := witness.Vote(ctx, "hub_prod_2", coord.LeaseVoteRequest{LeaseKey: "im:t1:feishu", CandidateID: "n2", FencingToken: 1, TTLMs: 15000})
	if !vOther.Granted {
		t.Fatalf("witness must isolate lease namespaces across distinct hub_ids")
	}
}

func TestRecordNodeHeartbeatPreservesPriorityAndStandbyDefault(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN:                 filepath.Join(t.TempDir(), "hc_prio.db"),
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	st, err := NewStore(ctx, p.Write, p.Read, clk)
	if err != nil {
		t.Fatal(err)
	}

	// Register a standby node with custom weight=200 and default standby priority (50).
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:     "hub_prio_1",
		ClusterID: "cls_prio_1",
		NodeID:    "standby-1",
		ShardID:   "shard-0",
		Role:      "standby",
		BaseURL:   "https://standby1.example.com",
		Weight:    200,
	}); err != nil {
		t.Fatalf("BindClusterRegistration: %v", err)
	}

	// Periodic heartbeat omitting Priority & Weight (0) MUST preserve stored priority=50 and weight=200!
	if err := st.RecordNodeHeartbeat(ctx, "hub_prio_1", NodeHeartbeatInput{
		ClusterID:    "cls_prio_1",
		NodeID:       "standby-1",
		ShardID:      "shard-0",
		Role:         "standby",
		BaseURL:      "https://standby1.example.com",
		Status:       "online",
		QualityScore: 99,
	}); err != nil {
		t.Fatalf("RecordNodeHeartbeat: %v", err)
	}

	eps, err := st.ListEndpoints(ctx, "hub_prio_1")
	if err != nil || len(eps) != 1 {
		t.Fatalf("ListEndpoints: %+v err=%v", eps, err)
	}
	if eps[0].Priority != 50 || eps[0].Weight != 200 {
		t.Fatalf("expected preserved priority=50 weight=200 after heartbeat, got priority=%d weight=%d", eps[0].Priority, eps[0].Weight)
	}
}

func TestBareHostPortDomainAndNonRoutableHeartbeatStatuses(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN: filepath.Join(t.TempDir(), "hc_edge.db"), WAL: true, BusyTimeoutMS: 5000,
		MaxWriteOpenConns: 1, MaxWriteIdleConns: 1, MaxReadOpenConns: 4, MaxReadIdleConns: 2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	st, err := NewStore(ctx, p.Write, p.Read, clk)
	if err != nil {
		t.Fatal(err)
	}

	// Bare host:port in ClusterDomains must normalize to clean hostname + https://host:port
	// so ResolveHubIDByOrigin matches exact scheme+host+port.
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:          "hub_port_1",
		ClusterID:      "cls_port_1",
		NodeID:         "n1",
		BaseURL:        "https://hub1.example.com:8443",
		ClusterDomains: []string{"hub2.example.com:8443"},
		Role:           "active",
	}); err != nil {
		t.Fatalf("BindClusterRegistration: %v", err)
	}
	gotHubID, err := st.ResolveHubIDByOrigin(ctx, "https://hub2.example.com:8443")
	if err != nil || gotHubID != "hub_port_1" {
		t.Fatalf("expected bare host:port domain to resolve hub_port_1, got %q err=%v", gotHubID, err)
	}

	// Isolated / joining / draining nodes reporting QualityScore=0 must NOT have score bumped to 100
	// and MUST report Routable=false in ListEndpoints!
	for _, tc := range []NodeHeartbeatInput{
		{ClusterID: "cls_port_1", NodeID: "n_iso", BaseURL: "https://iso.example.com", Role: "active", Status: "isolated", QualityScore: 0},
		{ClusterID: "cls_port_1", NodeID: "n_join", BaseURL: "https://join.example.com", Role: "active", Status: "joining", QualityScore: 0},
		{ClusterID: "cls_port_1", NodeID: "n_drain", BaseURL: "https://drain.example.com", Role: "active", Status: "online", Draining: true, QualityScore: 0},
	} {
		if err := st.RecordNodeHeartbeat(ctx, "hub_port_1", tc); err != nil {
			t.Fatalf("RecordNodeHeartbeat %s: %v", tc.NodeID, err)
		}
	}
	eps, err := st.ListEndpoints(ctx, "hub_port_1")
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]EndpointRecord, len(eps))
	for _, ep := range eps {
		byID[ep.NodeID] = ep
	}
	for _, id := range []string{"n_iso", "n_join", "n_drain"} {
		ep := byID[id]
		if ep.Routable {
			t.Fatalf("node %s (status=%s draining=%v) must NOT be routable", id, ep.Status, ep.Draining)
		}
		if ep.QualityScore != 0 {
			t.Fatalf("node %s expected preserved quality_score=0, got %d", id, ep.QualityScore)
		}
	}
	if !byID["n1"].Routable {
		t.Fatalf("healthy active node n1 must remain routable")
	}
}


