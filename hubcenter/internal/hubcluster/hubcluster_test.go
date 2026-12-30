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

	// Promoting standby -> active (omitting Priority=0) must promote default priority 50 -> 100
	// while still preserving custom weight=200 and clamping negative ActiveConns to 0!
	if err := st.RecordNodeHeartbeat(ctx, "hub_prio_1", NodeHeartbeatInput{
		ClusterID:    "cls_prio_1",
		NodeID:       "standby-1",
		ShardID:      "shard-0",
		Role:         "active",
		BaseURL:      "https://standby1.example.com",
		Status:       "online",
		QualityScore: 95,
		ActiveConns:  -7,
	}); err != nil {
		t.Fatalf("RecordNodeHeartbeat promote: %v", err)
	}
	eps, err = st.ListEndpoints(ctx, "hub_prio_1")
	if err != nil || len(eps) != 1 {
		t.Fatalf("ListEndpoints after promote: %+v err=%v", eps, err)
	}
	if eps[0].Priority != 100 || eps[0].Weight != 200 || eps[0].ActiveConns != 0 {
		t.Fatalf("expected priority=100 weight=200 active_conns=0 after promote, got %+v", eps[0])
	}

	// Demoting active -> standby (omitting Priority=0) must drop default priority 100 -> 50.
	if err := st.RecordNodeHeartbeat(ctx, "hub_prio_1", NodeHeartbeatInput{
		ClusterID:    "cls_prio_1",
		NodeID:       "standby-1",
		ShardID:      "shard-0",
		Role:         "standby",
		BaseURL:      "https://standby1.example.com",
		Status:       "online",
		QualityScore: 95,
	}); err != nil {
		t.Fatalf("RecordNodeHeartbeat demote: %v", err)
	}
	eps, err = st.ListEndpoints(ctx, "hub_prio_1")
	if err != nil || len(eps) != 1 || eps[0].Priority != 50 {
		t.Fatalf("expected priority=50 after demote, got %+v err=%v", eps, err)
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

	// IPv6 literal origins (with explicit and default ports) must format with brackets cleanly.
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:          "hub_ipv6_1",
		ClusterID:      "cls_ipv6_1",
		NodeID:         "n-v6",
		BaseURL:        "https://[2001:db8::1]:8443",
		ClusterDomains: []string{"https://[2001:db8::2]:443"},
		Role:           "active",
	}); err != nil {
		t.Fatalf("BindClusterRegistration IPv6: %v", err)
	}
	if hid, err := st.ResolveHubIDByOrigin(ctx, "https://[2001:db8::1]:8443"); err != nil || hid != "hub_ipv6_1" {
		t.Fatalf("expected IPv6 host:port origin to resolve hub_ipv6_1, got %q err=%v", hid, err)
	}
	if hid, err := st.ResolveHubIDByOrigin(ctx, "https://[2001:db8::2]"); err != nil || hid != "hub_ipv6_1" {
		t.Fatalf("expected IPv6 default-443 origin to resolve hub_ipv6_1, got %q err=%v", hid, err)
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

func TestHubClusterNormalizationWitnessIsolationAndScoring(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN: filepath.Join(t.TempDir(), "hc_p30.db"), WAL: true, BusyTimeoutMS: 5000,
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

	// 1. Bare host:port BaseURL in BindClusterRegistration & RecordNodeHeartbeat must normalize
	//    to https://host:port with clean fqdn and bind into hub_cluster_domains.
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:     "hub_norm",
		ClusterID: "cls_norm",
		NodeID:    "n1",
		BaseURL:   "hub1.example.com:9443",
		Role:      "active",
		Priority:  100,
	}); err != nil {
		t.Fatalf("BindClusterRegistration bare host:port: %v", err)
	}
	if err := st.RecordNodeHeartbeat(ctx, "hub_norm", NodeHeartbeatInput{
		ClusterID: "cls_norm",
		NodeID:    "n2",
		BaseURL:   "hub2.example.com:9443",
		Role:      "standby",
		Priority:  50,
		Status:    "online",
	}); err != nil {
		t.Fatalf("RecordNodeHeartbeat bare host:port: %v", err)
	}
	// Witness node must NOT be added to hub_cluster_domains or returned by ClientEndpointsForHub.
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID:     "hub_norm",
		ClusterID: "cls_norm",
		NodeID:    "w1",
		BaseURL:   "https://witness.example.com",
		Role:      "witness",
	}); err != nil {
		t.Fatalf("BindClusterRegistration witness: %v", err)
	}

	if hid, err := st.ResolveHubIDByOrigin(ctx, "https://hub1.example.com:9443"); err != nil || hid != "hub_norm" {
		t.Fatalf("expected hub1.example.com:9443 -> hub_norm, got %q err=%v", hid, err)
	}
	if hid, err := st.ResolveHubIDByOrigin(ctx, "https://hub2.example.com:9443"); err != nil || hid != "hub_norm" {
		t.Fatalf("expected hub2.example.com:9443 -> hub_norm, got %q err=%v", hid, err)
	}
	if domains, err := st.ListDomains(ctx, "hub_norm"); err != nil || len(domains) != 2 {
		t.Fatalf("expected exactly 2 domains (witness excluded), got %+v err=%v", domains, err)
	}

	// 2. Admin-drain n1 (priority=100) -> n2 (standby, priority=50) MUST sort first,
	//    n1 MUST report QualityScore=0, and witness w1 MUST be excluded from ClientEndpointsForHub!
	if err := st.SetNodeDraining(ctx, "hub_norm", "n1", true); err != nil {
		t.Fatal(err)
	}
	_, best, clientEps, err := st.ClientEndpointsForHub(ctx, "hub_norm")
	if err != nil {
		t.Fatal(err)
	}
	if best != "https://hub2.example.com:9443" {
		t.Fatalf("expected best=hub2, got %q", best)
	}
	if len(clientEps) != 2 {
		t.Fatalf("expected 2 client endpoints (witness excluded), got %+v", clientEps)
	}
	if clientEps[0].NodeID != "n2" || !clientEps[0].Routable {
		t.Fatalf("expected live routable n2 sorted first, got %+v", clientEps[0])
	}
	if clientEps[1].NodeID != "n1" || clientEps[1].Routable || clientEps[1].QualityScore != 0 {
		t.Fatalf("expected drained n1 sorted second with QualityScore=0, got %+v", clientEps[1])
	}

	// 3. WitnessService.Vote must reject empty hubID or empty LeaseKey.
	witness, err := NewWitnessService(ctx, p.Write, p.Read, clk)
	if err != nil {
		t.Fatal(err)
	}
	if r := witness.Vote(ctx, "", coord.LeaseVoteRequest{LeaseKey: "k", CandidateID: "n1", FencingToken: 1, TTLMs: 5000}); r.Granted {
		t.Fatalf("expected WitnessService.Vote to reject empty hubID")
	}
	if r := witness.Vote(ctx, "hub_norm", coord.LeaseVoteRequest{LeaseKey: "  ", CandidateID: "n1", FencingToken: 1, TTLMs: 5000}); r.Granted {
		t.Fatalf("expected WitnessService.Vote to reject empty LeaseKey")
	}

	// 4. Out-of-range heartbeat QualityScore > 100 is clamped to 100 and idx_hce_fqdn exists.
	if err := st.RecordNodeHeartbeat(ctx, "hub_norm", NodeHeartbeatInput{
		ClusterID: "cls_norm", NodeID: "n2", BaseURL: "https://hub2.example.com:9443",
		Role: "standby", Status: "online", QualityScore: 999,
	}); err != nil {
		t.Fatalf("RecordNodeHeartbeat clamp: %v", err)
	}
	eps, err := st.ListEndpoints(ctx, "hub_norm")
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		if ep.NodeID == "n2" && ep.QualityScore != 100 {
			t.Fatalf("expected clamped QualityScore=100, got %d", ep.QualityScore)
		}
	}
	var idxName string
	if err := p.Read.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_hce_fqdn'`).Scan(&idxName); err != nil || idxName != "idx_hce_fqdn" {
		t.Fatalf("expected idx_hce_fqdn index to exist, got %q err=%v", idxName, err)
	}
}

func TestPartialHeartbeatPreservesRoleAndShard(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN: filepath.Join(t.TempDir(), "hc_partial_hb.db"), WAL: true, BusyTimeoutMS: 5000,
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

	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID: "hub_part", ClusterID: "cls_part", NodeID: "sb-2", ShardID: "shard-2",
		Role: "standby", BaseURL: "https://sb2.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.BindClusterRegistration(ctx, ClusterRegistrationBinding{
		HubID: "hub_part", ClusterID: "cls_part", NodeID: "wit-1", ShardID: "shard-3",
		Role: "witness", BaseURL: "https://wit1.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	// Partial heartbeat omitting Role and ShardID MUST preserve standby/shard-2/priority=50 and witness/shard-3/quality=0!
	if err := st.RecordNodeHeartbeat(ctx, "hub_part", NodeHeartbeatInput{
		NodeID: "sb-2", Status: "online", QualityScore: 92,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordNodeHeartbeat(ctx, "hub_part", NodeHeartbeatInput{
		NodeID: "wit-1", BaseURL: "https://wit1.example.com", Status: "online", QualityScore: 99,
	}); err != nil {
		t.Fatal(err)
	}

	eps, err := st.ListEndpoints(ctx, "hub_part")
	if err != nil || len(eps) != 2 {
		t.Fatalf("ListEndpoints: %+v err=%v", eps, err)
	}
	byID := make(map[string]EndpointRecord, len(eps))
	for _, ep := range eps {
		byID[ep.NodeID] = ep
	}
	if sb := byID["sb-2"]; sb.Role != "standby" || sb.ShardID != "shard-2" || sb.Priority != 50 || sb.QualityScore != 92 {
		t.Fatalf("partial heartbeat clobbered standby node: %+v", sb)
	}
	if wit := byID["wit-1"]; wit.Role != "witness" || wit.ShardID != "shard-3" || wit.QualityScore != 0 || wit.Routable {
		t.Fatalf("partial heartbeat clobbered witness node: %+v", wit)
	}
	doms, err := st.ListDomains(ctx, "hub_part")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range doms {
		if d.NodeID == "wit-1" {
			t.Fatalf("witness node must not be inserted into hub_cluster_domains on partial heartbeat: %+v", d)
		}
	}
}


