package cluster

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/mesh"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

// faultInjectTransport wraps a real signed HTTPTransport with deterministic network partition control.
type faultInjectTransport struct {
	inner  *wire.HTTPTransport
	fromID string
	mu     *sync.RWMutex
	cut    map[string]bool // "a->b" or "a->*"
}

func (f *faultInjectTransport) Do(ctx context.Context, peerID, baseURL, method, path string, body []byte, contentType string) (*wire.PeerResponse, error) {
	f.mu.RLock()
	blocked := f.cut[f.fromID+"->"+peerID] || f.cut[peerID+"->"+f.fromID] || f.cut[f.fromID+"->*"] || f.cut[peerID+"->*"]
	f.mu.RUnlock()
	if blocked {
		return nil, context.DeadlineExceeded
	}
	return f.inner.Do(ctx, peerID, baseURL, method, path, body, contentType)
}

func (f *faultInjectTransport) CircuitState(peerID string) wire.CircuitState {
	return f.inner.CircuitState(peerID)
}

type chaosNode struct {
	id     string
	prov   *sqlitex.Provider
	engine *Engine
	srv    *httptest.Server
	conns  atomic.Int32
}

func initChaosBusinessSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS user_usage_daily (tenant_id TEXT NOT NULL, user_email TEXT NOT NULL, day TEXT NOT NULL, input_tokens INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, user_email, day))`,
		`CREATE TABLE IF NOT EXISTS card_store_orders (seq INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, order_no TEXT NOT NULL, amount_cents INTEGER NOT NULL, UNIQUE(tenant_id, order_no))`,
		`CREATE TABLE IF NOT EXISTS system_settings (key TEXT PRIMARY KEY, val TEXT NOT NULL DEFAULT '')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
}

func chaosPolicies() []cdc.TableSyncPolicy {
	return []cdc.TableSyncPolicy{
		{Table: "users", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_usage_daily", Plane: cdc.PlaneShard, Mode: cdc.SyncDelta, DeltaColumns: []string{"input_tokens"}},
		{Table: "card_store_orders", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync, SyncKeyCols: []string{"tenant_id", "order_no"}, SkipColumns: []string{"seq"}},
		{Table: "system_settings", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, RowFilterSQL: `NEW.key <> 'local_only'`},
		{Table: "cluster_nodes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "cluster_blob_replicas", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cluster_shard_routes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "cluster_lease_votes", Plane: cdc.PlaneShard, Mode: cdc.SyncLocalOnly},
	}
}

func TestThreeNodeChaosClusterAllInvariants(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	const secret = "super-secret-cluster-key-2026"

	var cutMu sync.RWMutex
	cut := make(map[string]bool)

	makeNode := func(id string, staticPeers []NodeConfig) *chaosNode {
		t.Helper()
		dir := t.TempDir()
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN:                 filepath.Join(dir, id+".db"),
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
		t.Cleanup(func() { _ = p.Close() })
		initChaosBusinessSchema(t, p.Write)

		km, err := wire.GenerateEphemeralKeyPair()
		if err != nil {
			t.Fatal(err)
		}

		cn := &chaosNode{id: id, prov: p}
		mux := http.NewServeMux()
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		cn.srv = srv

		signer := wire.NewSigner("hub-prod", id, secret, km, clk)
		httpTr := wire.NewHTTPTransport(signer, srv.Client(), clk)
		tr := &faultInjectTransport{inner: httpTr, fromID: id, mu: &cutMu, cut: cut}

		cfg := Config{
			Enabled:            true,
			ClusterID:          "hub-prod",
			NodeID:             id,
			NodeName:           "hub-" + id,
			SelfFQDN:           id + ".example.com",
			ShardID:            "shard-0",
			Role:               string(coord.RoleActive),
			AdvertiseURL:       srv.URL,
			PublicURL:          srv.URL,
			CanonicalPublicURL: "https://hub.example.com",
			ClusterSecret:      secret,
			MaxConnections:     1000,
			Sync: SyncConfig{
				PullBatchSize:        200,
				OffloadThresholdByte: 128, // exercise >threshold BlobStore offloading!
			},
			Blob: BlobConfig{
				RootDir:           filepath.Join(dir, "blobs"),
				ReplicationFactor: 2,
			},
			Nodes: staticPeers,
		}

		eng, err := NewEngine(ctx, p.Write, p.Read, cfg, EngineOptions{
			Clock:       clk,
			Transport:   tr,
			Keys:        km,
			ActiveConns: func() int { return int(cn.conns.Load()) },
		})
		if err != nil {
			t.Fatalf("new engine %s: %v", id, err)
		}
		if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
			t.Fatalf("register db %s: %v", id, err)
		}
		eng.RegisterRoutes(mux, nil, nil)
		cn.engine = eng
		return cn
	}

	// Start with 2 nodes (n1, n2), then dynamically Seed-Join n3 WITHOUT modifying n1/n2 YAML!
	n1 := makeNode("n1", nil)
	n2 := makeNode("n2", nil)
	if _, err := n2.engine.JoinViaSeed(ctx, n1.srv.URL); err != nil {
		t.Fatalf("n2 seed join n1: %v", err)
	}

	// Write LWW + Large >128B setting + Delta on n1, and concurrent Delta on n2.
	largeVal := strings.Repeat("Z", 512)
	if _, err := n1.prov.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u1', 't1', 'alice@x.com', 'Alice')`); err != nil {
		t.Fatal(err)
	}
	if _, err := n1.prov.Write.Exec(`INSERT INTO system_settings (key, val) VALUES ('big_cfg', ?), ('local_only', 'secret_local')`, largeVal); err != nil {
		t.Fatal(err)
	}
	if _, err := n1.prov.Write.Exec(`INSERT INTO user_usage_daily (tenant_id, user_email, day, input_tokens) VALUES ('t1', 'alice@x.com', '2026-12-28', 100)`); err != nil {
		t.Fatal(err)
	}
	if _, err := n2.prov.Write.Exec(`INSERT INTO user_usage_daily (tenant_id, user_email, day, input_tokens) VALUES ('t1', 'alice@x.com', '2026-12-28', 55)`); err != nil {
		t.Fatal(err)
	}

	// Dynamically Seed-Join n3 into the running cluster!
	n3 := makeNode("n3", nil)
	if _, err := n3.engine.JoinViaSeed(ctx, n1.srv.URL); err != nil {
		t.Fatalf("n3 seed join n1: %v", err)
	}

	// Run 2 full sync rounds across all 3 nodes so cluster_nodes + all tables converge.
	nodes := []*chaosNode{n1, n2, n3}
	for round := 0; round < 3; round++ {
		for _, n := range nodes {
			if err := n.engine.SyncOnce(ctx); err != nil {
				t.Fatalf("sync %s round %d: %v", n.id, round, err)
			}
		}
	}

	// Verify 100% Merkle convergence across all 3 nodes for users, user_usage_daily, system_settings!
	for _, tbl := range []string{"users", "user_usage_daily", "system_settings"} {
		refSum, refCnt, err := n1.engine.Domain("main").TableMerkleChecksum(ctx, tbl)
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range []*chaosNode{n2, n3} {
			s, c, err := other.engine.Domain("main").TableMerkleChecksum(ctx, tbl)
			if err != nil {
				t.Fatal(err)
			}
			if s != refSum || c != refCnt {
				t.Fatalf("table %s Merkle mismatch: n1=(%x,%d) %s=(%x,%d)", tbl, refSum, refCnt, other.id, s, c)
			}
		}
	}
	// Verify Delta exact sum = 155 and large blob hydrated on dynamically joined n3!
	var n3Tokens int64
	var n3Big string
	if err := n3.prov.Read.QueryRow(`SELECT input_tokens FROM user_usage_daily WHERE user_email='alice@x.com'`).Scan(&n3Tokens); err != nil || n3Tokens != 155 {
		t.Fatalf("n3 delta tokens=%d err=%v (want 155)", n3Tokens, err)
	}
	if err := n3.prov.Read.QueryRow(`SELECT val FROM system_settings WHERE key='big_cfg'`).Scan(&n3Big); err != nil || n3Big != largeVal {
		t.Fatalf("n3 large blob offload hydration failed: len=%d err=%v", len(n3Big), err)
	}

	// Invariant 2: Lock-Free Pre-Commit Quorum Sync (RPO=0 on immediate node kill!).
	orderFrame := wire.RowFrame{
		Table:   "card_store_orders",
		SyncKey: "'t1','ORD-RPO0'",
		Op:      wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "order_no", Tag: wire.TagText, Text: "ORD-RPO0"},
			{Name: "amount_cents", Tag: wire.TagInt64, Int64: 19900},
		},
	}
	if err := n1.engine.CommitQuorumSync(ctx, "main", orderFrame); err != nil {
		t.Fatalf("CommitQuorumSync failed: %v", err)
	}
	// Simulate IMMEDIATE hard kill of n1 without any further sync -> surviving majority (n2+n3) MUST already have ORD-RPO0!
	survivorHas := 0
	for _, s := range []*chaosNode{n2, n3} {
		var cnt int
		_ = s.prov.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no='ORD-RPO0'`).Scan(&cnt)
		survivorHas += cnt
	}
	if survivorHas == 0 {
		t.Fatalf("RPO=0 VIOLATION! surviving majority lost committed QuorumSync order")
	}

	// Invariant 3 & 4: Network Partition isolates n1 -> Isolated Safe-Mode drops Leases & rejects QuorumSync with ZERO ghost commit!
	if _, err := n1.engine.Leases().AcquireOrRenew(ctx, "im:t1:feishu"); err != nil {
		t.Fatalf("n1 acquire lease failed: %v", err)
	}
	cutMu.Lock()
	cut["n1->*"] = true
	cutMu.Unlock()

	_ = n1.engine.SyncOnce(ctx)
	if n1.engine.Lifecycle().State() != coord.StateIsolated {
		t.Fatalf("expected isolated n1 state=isolated, got %s", n1.engine.Lifecycle().State())
	}
	if held, _ := n1.engine.Leases().IsHeld("im:t1:feishu"); held {
		t.Fatalf("isolated n1 must drop held leases immediately")
	}
	// QuorumSync on isolated n1 must fail with ZERO ghost row!
	ghostFrame := orderFrame
	ghostFrame.SyncKey = "'t1','ORD-GHOST'"
	ghostFrame.Columns[1].Text = "ORD-GHOST"
	if err := n1.engine.CommitQuorumSync(ctx, "main", ghostFrame); err == nil {
		t.Fatalf("isolated n1 must reject QuorumSync write")
	}
	var ghostCnt int
	_ = n1.prov.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no='ORD-GHOST'`).Scan(&ghostCnt)
	if ghostCnt != 0 {
		t.Fatalf("GHOST COMMIT on isolated node! count=%d", ghostCnt)
	}

	// Heal partition & advance past TTL so n2 cleanly takes over the lease with higher fencing token.
	clk.Advance(16 * time.Second)
	if _, err := n2.engine.Leases().AcquireOrRenew(ctx, "im:t1:feishu"); err != nil {
		t.Fatalf("n2 takeover after n1 isolation failed: %v", err)
	}

	// Invariant 5: Bidirectional TopicRelay (IM on n2 -> Desktop WS on n3 -> Origin return to n2) + SoftState Presence!
	n3.engine.SoftState().SetLocal("device_presence", "mac-pro-1", 1, []byte("online"), 30*time.Second)
	_ = n2.engine.SyncOnce(ctx)
	if owner := n2.engine.SoftState().OwnerNode("device_presence", "mac-pro-1"); owner != "n3" {
		t.Fatalf("expected n2 presence mesh to know mac-pro-1 is on n3, got %q", owner)
	}
	var imReplyReceived atomic.Value
	n2.engine.Relay().HandleRPC("im.agent_response", func(ctx context.Context, req mesh.RelayRequest) ([]byte, error) {
		imReplyReceived.Store(string(req.Payload))
		return []byte("ack"), nil
	})
	n3.engine.Relay().HandleRPC("ws.machine.send", func(ctx context.Context, req mesh.RelayRequest) ([]byte, error) {
		orig, _, ok := mesh.ParseOriginNode(req.RequestID)
		if !ok || orig != "n2" {
			t.Fatalf("bad origin tag: %q", req.RequestID)
		}
		// Route desktop response straight back to originating node n2!
		return n3.engine.Relay().CallNode(ctx, orig, n2.srv.URL, mesh.RelayRequest{
			Topic:     "im.agent_response",
			RequestID: req.RequestID,
			Payload:   []byte("desktop-result-ok"),
		})
	})
	taggedID := mesh.TagRequestID("n2", "req-99")
	if _, err := n2.engine.Relay().CallNode(ctx, "n3", n3.srv.URL, mesh.RelayRequest{
		Topic:     "ws.machine.send",
		RequestID: taggedID,
		Payload:   []byte("run ls"),
	}); err != nil {
		t.Fatalf("bidirectional relay failed: %v", err)
	}
	if got, _ := imReplyReceived.Load().(string); got != "desktop-result-ok" {
		t.Fatalf("expected n2 to receive relayed desktop reply, got %q", got)
	}

	// Invariant 6: 4-Step Graceful Drain releases leases, marks routable=false, flushes writes, and fires WS close(1001)!
	wsClosed := false
	if err := n2.engine.Drain(ctx, func() { wsClosed = true }); err != nil {
		t.Fatalf("n2 drain failed: %v", err)
	}
	if !wsClosed {
		t.Fatalf("expected Drain to invoke WS close(1001) callback")
	}
	if n2.engine.QualityView().Routable {
		t.Fatalf("draining node must report routable=false")
	}
	if held, _ := n2.engine.Leases().IsHeld("im:t1:feishu"); held {
		t.Fatalf("draining node must release all leases immediately")
	}
}

func TestJoinViaSeedPromotesActiveAndRejectsSpoofedNodeID(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	const secret = "join-seed-secret-2026"

	startNode := func(id string) (*sqlitex.Provider, *Engine, *httptest.Server) {
		t.Helper()
		dir := t.TempDir()
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN:                 filepath.Join(dir, id+".db"),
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
		t.Cleanup(func() { _ = p.Close() })
		initChaosBusinessSchema(t, p.Write)
		mux := http.NewServeMux()
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		eng, err := NewEngine(ctx, p.Write, p.Read, Config{
			Enabled:       true,
			ClusterID:     "cls-seed-join",
			ShardID:       "shard-0",
			NodeID:        id,
			NodeName:      id,
			SelfFQDN:      id + ".example.com",
			AdvertiseURL:  srv.URL,
			PublicURL:     srv.URL,
			Role:          "active",
			ClusterSecret: secret,
			Blob:          BlobConfig{RootDir: filepath.Join(dir, "blobs"), ReplicationFactor: 2},
		}, EngineOptions{Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
			t.Fatal(err)
		}
		eng.RegisterRoutes(mux, nil, nil)
		return p, eng, srv
	}

	p1, eng1, srv1 := startNode("n1")
	p2, eng2, _ := startNode("n2")

	// Write a row on seed n1 before n2 joins.
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u-seed', 't1', 'seed@x.com', 'SeedUser')`); err != nil {
		t.Fatal(err)
	}

	// n2 joins dynamically via seed n1.
	if _, err := eng2.JoinViaSeed(ctx, srv1.URL); err != nil {
		t.Fatalf("n2 JoinViaSeed failed: %v", err)
	}

	// 1. n2 caught up seed data and is Active locally.
	var gotName string
	if err := p2.Read.QueryRow(`SELECT name FROM users WHERE id = 'u-seed'`).Scan(&gotName); err != nil || gotName != "SeedUser" {
		t.Fatalf("expected n2 to catch up seed row, got %q err=%v", gotName, err)
	}

	// 2. Seed n1 MUST see n2 promoted to StateActive and routable in EndpointsView!
	nodes, err := eng1.Membership().ListNodes(ctx, "cls-seed-join")
	if err != nil {
		t.Fatal(err)
	}
	foundN2Active := false
	for _, n := range nodes {
		if n.NodeID == "n2" && n.State == coord.StateActive {
			foundN2Active = true
		}
	}
	if !foundN2Active {
		t.Fatalf("expected seed n1 membership to promote n2 to active, got %+v", nodes)
	}
	epView := eng1.EndpointsView(ctx)
	foundN2Routable := false
	for _, ep := range epView.Nodes {
		if ep.NodeID == "n2" && ep.Routable {
			foundN2Routable = true
		}
	}
	if !foundN2Routable {
		t.Fatalf("expected seed n1 EndpointsView to advertise n2 as routable, got %+v", epView.Nodes)
	}

	// 3. Spoofing another node's NodeID in membership/join MUST be rejected with 403 Forbidden!
	spoofRec := coord.NodeRecord{
		ClusterID:    "cls-seed-join",
		ShardID:      "shard-0",
		NodeID:       "n1", // authenticated sender is n2!
		AdvertiseURL: "https://evil.example.com",
		PublicURL:    "https://evil.example.com",
		Role:         coord.RoleActive,
		State:        coord.StateActive,
		Enabled:      true,
	}
	spoofBody, _ := json.Marshal(spoofRec)
	resp, err := eng2.transport.Do(ctx, "n1", srv1.URL, http.MethodPost, "/api/internal/cluster/membership/join", spoofBody, "application/json")
	if err != nil {
		t.Fatalf("spoof request transport error: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for spoofed node_id join, got %d (%s)", resp.StatusCode, string(resp.Body))
	}
}

func TestStaticYAMLClusterAutoKeyExchangeOnFirstBoot(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	const secret = "static-yaml-cluster-secret-2026"

	mux1 := http.NewServeMux()
	srv1 := httptest.NewServer(mux1)
	defer srv1.Close()
	mux2 := http.NewServeMux()
	srv2 := httptest.NewServer(mux2)
	defer srv2.Close()

	staticNodes := []NodeConfig{
		{NodeID: "n1", NodeName: "Hub-1", FQDN: "n1.example.com", ShardID: "shard-0", Role: "active", AdvertiseURL: srv1.URL, PublicURL: srv1.URL, Priority: 200, Enabled: true},
		{NodeID: "n2", NodeName: "Hub-2", FQDN: "n2.example.com", ShardID: "shard-0", Role: "active", AdvertiseURL: srv2.URL, PublicURL: srv2.URL, Priority: 150, Enabled: true},
	}

	bootStatic := func(id, url string, mux *http.ServeMux) (*sqlitex.Provider, *Engine) {
		t.Helper()
		dir := t.TempDir()
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN:                 filepath.Join(dir, id+".db"),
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
		t.Cleanup(func() { _ = p.Close() })
		initChaosBusinessSchema(t, p.Write)
		eng, err := NewEngine(ctx, p.Write, p.Read, Config{
			Enabled:       true,
			ClusterID:     "cls-static-boot",
			ShardID:       "shard-0",
			NodeID:        id,
			NodeName:      "Hub-" + id,
			SelfFQDN:      id + ".example.com",
			AdvertiseURL:  url,
			PublicURL:     url,
			Role:          "active",
			ClusterSecret: secret,
			Nodes:         staticNodes,
			Blob:          BlobConfig{RootDir: filepath.Join(dir, "blobs"), ReplicationFactor: 2},
		}, EngineOptions{Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
			t.Fatal(err)
		}
		eng.RegisterRoutes(mux, nil, nil)
		return p, eng
	}

	p1, eng1 := bootStatic("n1", srv1.URL, mux1)
	p2, eng2 := bootStatic("n2", srv2.URL, mux2)

	// Verify self Priority=200 from static Nodes config was preserved!
	epView := eng1.EndpointsView(ctx)
	for _, ep := range epView.Nodes {
		if ep.NodeID == "n1" && ep.Priority != 200 {
			t.Fatalf("expected n1 configured priority=200 preserved, got %d", ep.Priority)
		}
	}

	// Write distinct rows on n1 and n2 with ZERO manual SetPeerPublicKey calls and ZERO SeedURLs!
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u1', 't1', 'u1@x.com', 'FromN1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u2', 't1', 'u2@x.com', 'FromN2')`); err != nil {
		t.Fatal(err)
	}

	// Single SyncOnce on each node must auto-exchange Ed25519 keys and converge both databases!
	if err := eng1.SyncOnce(ctx); err != nil {
		t.Fatalf("n1 SyncOnce: %v", err)
	}
	if err := eng2.SyncOnce(ctx); err != nil {
		t.Fatalf("n2 SyncOnce: %v", err)
	}

	var nameOnN1, nameOnN2 string
	if err := p1.Read.QueryRow(`SELECT name FROM users WHERE id = 'u2'`).Scan(&nameOnN1); err != nil || nameOnN1 != "FromN2" {
		t.Fatalf("n1 failed to pull u2 on static first boot: %q err=%v", nameOnN1, err)
	}
	if err := p2.Read.QueryRow(`SELECT name FROM users WHERE id = 'u1'`).Scan(&nameOnN2); err != nil || nameOnN2 != "FromN1" {
		t.Fatalf("n2 failed to pull u1 on static first boot: %q err=%v", nameOnN2, err)
	}
}

func TestDrainFanOutFlushesAllHealthySiblings(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	const secret = "drain-fanout-secret-2026"

	mux1 := http.NewServeMux()
	mux2 := http.NewServeMux()
	mux3 := http.NewServeMux()
	srv1 := httptest.NewServer(mux1)
	srv2 := httptest.NewServer(mux2)
	srv3 := httptest.NewServer(mux3)
	defer srv1.Close()
	defer srv2.Close()
	defer srv3.Close()

	staticNodes := []NodeConfig{
		{NodeID: "n1", NodeName: "Hub-1", ShardID: "shard-0", FQDN: "n1.example.com", AdvertiseURL: srv1.URL, PublicURL: srv1.URL, Role: "active", Priority: 100, Enabled: true},
		{NodeID: "n2", NodeName: "Hub-2", ShardID: "shard-0", FQDN: "n2.example.com", AdvertiseURL: srv2.URL, PublicURL: srv2.URL, Role: "active", Priority: 100, Enabled: true},
		{NodeID: "n3", NodeName: "Hub-3", ShardID: "shard-0", FQDN: "n3.example.com", AdvertiseURL: srv3.URL, PublicURL: srv3.URL, Role: "active", Priority: 100, Enabled: true},
	}

	boot := func(id, advURL string, mux *http.ServeMux) (*sqlitex.Provider, *Engine) {
		t.Helper()
		dir := t.TempDir()
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN:                 filepath.Join(dir, id+".db"),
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
		t.Cleanup(func() { _ = p.Close() })
		initChaosBusinessSchema(t, p.Write)
		eng, err := NewEngine(ctx, p.Write, p.Read, Config{
			Enabled:       true,
			ClusterID:     "cls-drain-fanout",
			ShardID:       "shard-0",
			NodeID:        id,
			NodeName:      "Hub-" + id,
			SelfFQDN:      id + ".example.com",
			AdvertiseURL:  advURL,
			PublicURL:     advURL,
			Role:          "active",
			ClusterSecret: secret,
			Nodes:         staticNodes,
			Blob:          BlobConfig{RootDir: filepath.Join(dir, "blobs"), ReplicationFactor: 2},
		}, EngineOptions{Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
			t.Fatal(err)
		}
		eng.RegisterRoutes(mux, nil, nil)
		return p, eng
	}

	p1, eng1 := boot("n1", srv1.URL, mux1)
	p2, eng2 := boot("n2", srv2.URL, mux2)
	p3, eng3 := boot("n3", srv3.URL, mux3)

	// Initial handshake so all 3 peers have pinned Ed25519 keys and baseline acks.
	_ = eng1.SyncOnce(ctx)
	_ = eng2.SyncOnce(ctx)
	_ = eng3.SyncOnce(ctx)

	// Write u1 on n1; only n2 pulls it so n2's ack_seq is ahead of n3's ack_seq!
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u1', 't1', 'u1@x.com', 'EarlierOnN1')`); err != nil {
		t.Fatal(err)
	}
	_ = eng1.SyncOnce(ctx)
	_ = eng2.SyncOnce(ctx) // n2 acks u1; n3 still lags behind!

	// Now write final row u2 on n1 and immediately Drain n1 (simulating SIGTERM before any peer pulls u2).
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u2', 't1', 'u2@x.com', 'FinalBeforeDrain')`); err != nil {
		t.Fatal(err)
	}
	if err := eng1.Drain(ctx, nil); err != nil {
		t.Fatalf("n1 Drain failed: %v", err)
	}

	// Verify BOTH n2 AND lagging sibling n3 received u2 AND u1 directly from Drain fan-out!
	for _, tc := range []struct {
		name string
		db   *sqlitex.Provider
		id   string
		want string
	}{
		{"n2-u2", p2, "u2", "FinalBeforeDrain"},
		{"n3-u2", p3, "u2", "FinalBeforeDrain"},
		{"n3-u1", p3, "u1", "EarlierOnN1"},
	} {
		var got string
		if err := tc.db.Read.QueryRow(`SELECT name FROM users WHERE id = ?`, tc.id).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("%s: expected %q, got %q err=%v", tc.name, tc.want, got, err)
		}
	}
}

func TestQuorumSyncOfflineThirdReplicaConvergesOnRecovery(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	const secret = "quorum-catchup-secret-2026"

	var cutMu sync.RWMutex
	cut := make(map[string]bool)

	mux1 := http.NewServeMux()
	mux2 := http.NewServeMux()
	mux3 := http.NewServeMux()
	srv1 := httptest.NewServer(mux1)
	srv2 := httptest.NewServer(mux2)
	srv3 := httptest.NewServer(mux3)
	defer srv1.Close()
	defer srv2.Close()
	defer srv3.Close()

	staticNodes := []NodeConfig{
		{NodeID: "n1", NodeName: "Hub-1", ShardID: "shard-0", FQDN: "n1.example.com", AdvertiseURL: srv1.URL, PublicURL: srv1.URL, Role: "active", Priority: 100, Enabled: true},
		{NodeID: "n2", NodeName: "Hub-2", ShardID: "shard-0", FQDN: "n2.example.com", AdvertiseURL: srv2.URL, PublicURL: srv2.URL, Role: "active", Priority: 100, Enabled: true},
		{NodeID: "n3", NodeName: "Hub-3", ShardID: "shard-0", FQDN: "n3.example.com", AdvertiseURL: srv3.URL, PublicURL: srv3.URL, Role: "active", Priority: 100, Enabled: true},
	}

	boot := func(id, advURL string, mux *http.ServeMux) (*sqlitex.Provider, *Engine) {
		t.Helper()
		dir := t.TempDir()
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN:                 filepath.Join(dir, id+".db"),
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
		t.Cleanup(func() { _ = p.Close() })
		initChaosBusinessSchema(t, p.Write)
		km, err := wire.GenerateEphemeralKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		signer := wire.NewSigner("cls-q-catchup", id, secret, km, clk)
		tr := &faultInjectTransport{
			inner:  wire.NewHTTPTransport(signer, srv1.Client(), clk),
			fromID: id,
			mu:     &cutMu,
			cut:    cut,
		}
		eng, err := NewEngine(ctx, p.Write, p.Read, Config{
			Enabled:       true,
			ClusterID:     "cls-q-catchup",
			ShardID:       "shard-0",
			NodeID:        id,
			NodeName:      "Hub-" + id,
			SelfFQDN:      id + ".example.com",
			AdvertiseURL:  advURL,
			PublicURL:     advURL,
			Role:          "active",
			ClusterSecret: secret,
			Nodes:         staticNodes,
			Blob:          BlobConfig{RootDir: filepath.Join(dir, "blobs"), ReplicationFactor: 2},
		}, EngineOptions{Clock: clk, Keys: km, Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
			t.Fatal(err)
		}
		eng.RegisterRoutes(mux, nil, nil)
		return p, eng
	}

	p1, eng1 := boot("n1", srv1.URL, mux1)
	p2, eng2 := boot("n2", srv2.URL, mux2)
	p3, eng3 := boot("n3", srv3.URL, mux3)

	// Exchange keys and establish healthy 3-node cluster.
	_ = eng1.SyncOnce(ctx)
	_ = eng2.SyncOnce(ctx)
	_ = eng3.SyncOnce(ctx)

	// Partition n3 completely before CommitQuorumSync on n1.
	cutMu.Lock()
	cut["n3->*"] = true
	cutMu.Unlock()

	orderFrame := wire.RowFrame{
		DBID:    "main",
		Plane:   string(cdc.PlaneShard),
		ShardID: "shard-0",
		Table:   "card_store_orders",
		SyncKey: "'t1','ORD-QUORUM-CATCHUP'",
		Op:      wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "order_no", Tag: wire.TagText, Text: "ORD-QUORUM-CATCHUP"},
			{Name: "amount_cents", Tag: wire.TagInt64, Int64: 9999},
		},
	}
	if err := eng1.CommitQuorumSync(ctx, "main", orderFrame); err != nil {
		t.Fatalf("n1 CommitQuorumSync with n3 partitioned must succeed via 2/3 (n1+n2), got err=%v", err)
	}

	// Verify n1 & n2 committed immediately while partitioned n3 does NOT have it yet.
	var c1, c2, c3 int
	_ = p1.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no='ORD-QUORUM-CATCHUP'`).Scan(&c1)
	_ = p2.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no='ORD-QUORUM-CATCHUP'`).Scan(&c2)
	_ = p3.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no='ORD-QUORUM-CATCHUP'`).Scan(&c3)
	if c1 != 1 || c2 != 1 || c3 != 0 {
		t.Fatalf("unexpected pre-recovery counts: n1=%d n2=%d n3=%d", c1, c2, c3)
	}

	// Heal partition -> n3 MUST pull ORD-QUORUM-CATCHUP from n1's cluster_change_log and converge!
	cutMu.Lock()
	delete(cut, "n3->*")
	cutMu.Unlock()
	if err := eng3.SyncOnce(ctx); err != nil {
		t.Fatalf("n3 recovery SyncOnce failed: %v", err)
	}
	if err := eng2.SyncOnce(ctx); err != nil {
		t.Fatalf("n2 idempotent SyncOnce failed: %v", err)
	}
	var amountOnN3 int64
	if err := p3.Read.QueryRow(`SELECT amount_cents FROM card_store_orders WHERE order_no='ORD-QUORUM-CATCHUP'`).Scan(&amountOnN3); err != nil || amountOnN3 != 9999 {
		t.Fatalf("expected recovered n3 to converge ORD-QUORUM-CATCHUP (amount=9999), got %d err=%v", amountOnN3, err)
	}
}

func TestEngineStopCancelsInFlightSeedJoinAndWitnessNotRoutable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN:                 filepath.Join(dir, "w.db"),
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
	t.Cleanup(func() { _ = p.Close() })

	// Hanging seed server that only unblocks when client cancels the HTTP request.
	inFlight := make(chan struct{}, 1)
	hangingSeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inFlight <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer hangingSeed.Close()

	eng, err := NewEngine(ctx, p.Write, p.Read, Config{
		Enabled:       true,
		ClusterID:     "cls-stop-fast",
		ShardID:       "shard-0",
		NodeID:        "w1",
		Role:          string(coord.RoleWitness),
		AdvertiseURL:  "http://127.0.0.1:19999",
		ClusterSecret: "stop-secret",
		SeedURLs:      []string{hangingSeed.URL},
		Blob:          BlobConfig{RootDir: filepath.Join(dir, "blobs")},
	}, EngineOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Witness role MUST report Routable=false and QualityScore=0 in QualityView.
	eng.Lifecycle().SetState(coord.StateActive)
	if q := eng.QualityView(); q.Routable || q.QualityScore != 0 {
		t.Fatalf("witness node must not be routable in QualityView: %+v", q)
	}

	// Start with context.Background() and wait until Seed-Join HTTP request is in-flight.
	eng.Start(context.Background())
	select {
	case <-inFlight:
	case <-time.After(2 * time.Second):
		t.Fatalf("seed join request did not start in time")
	}

	// Stop() MUST cancel the in-flight 10s Seed-Join immediately (<500ms) and be safe to call repeatedly.
	stopStart := time.Now()
	eng.Stop()
	if elapsed := time.Since(stopStart); elapsed >= 800*time.Millisecond {
		t.Fatalf("Engine.Stop stalled %v waiting for in-flight Seed-Join (expected <800ms)", elapsed)
	}
	// Repeated Stop / Start-Stop must never panic.
	eng.Stop()
	eng.Start(context.Background())
	eng.Stop()
}

func TestWitnessNodeRoleIsolationAndHandlerHardening(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	dir := t.TempDir()

	openDB := func(name string) *sqlitex.Provider {
		p, err := sqlitex.NewProvider(sqlitex.Config{
			DSN: filepath.Join(dir, name), WAL: true, BusyTimeoutMS: 5000,
			MaxWriteOpenConns: 1, MaxWriteIdleConns: 1, MaxReadOpenConns: 4, MaxReadIdleConns: 2,
			DisableCheckpointer: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Close() })
		return p
	}

	p1, p2, pw := openDB("d1.db"), openDB("d2.db"), openDB("w3.db")
	initChaosBusinessSchema(t, p1.Write)
	initChaosBusinessSchema(t, p2.Write)
	_, _ = p1.Write.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_uniq ON users(email)`)
	_, _ = p2.Write.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_uniq ON users(email)`)
	// Intentionally do NOT register "main" business tables on Witness pw!

	secret := "witness-iso-secret"
	k1, _ := wire.GenerateEphemeralKeyPair()
	k2, _ := wire.GenerateEphemeralKeyPair()
	kw, _ := wire.GenerateEphemeralKeyPair()

	mux1, mux2, muxW := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	srv1, srv2, srvW := httptest.NewServer(mux1), httptest.NewServer(mux2), httptest.NewServer(muxW)
	t.Cleanup(func() { srv1.Close(); srv2.Close(); srvW.Close() })

	nodeList := []NodeConfig{
		{NodeID: "d1", NodeName: "d1", ShardID: "shard-0", Role: string(coord.RoleActive), AdvertiseURL: srv1.URL, PublicURL: srv1.URL, Enabled: true},
		{NodeID: "d2", NodeName: "d2", ShardID: "shard-0", Role: string(coord.RoleStandby), AdvertiseURL: srv2.URL, PublicURL: srv2.URL, Enabled: true},
		{NodeID: "w3", NodeName: "w3", ShardID: "shard-0", Role: string(coord.RoleWitness), AdvertiseURL: srvW.URL, PublicURL: srvW.URL, Enabled: true},
	}

	var mu sync.RWMutex
	cut := make(map[string]bool)

	mk := func(id, role, url string, p *sqlitex.Provider, k *wire.NodeKeyMaterial, mux *http.ServeMux, withBiz bool) *Engine {
		signer := wire.NewSigner("cls-wit-iso", id, secret, k, clk)
		signer.SetPeerPublicKey("d1", k1.PublicKey)
		signer.SetPeerPublicKey("d2", k2.PublicKey)
		signer.SetPeerPublicKey("w3", kw.PublicKey)
		tr := &faultInjectTransport{inner: wire.NewHTTPTransport(signer, nil, clk), fromID: id, mu: &mu, cut: cut}
		eng, err := NewEngine(ctx, p.Write, p.Read, Config{
			Enabled: true, ClusterID: "cls-wit-iso", ShardID: "shard-0", NodeID: id, NodeName: id,
			Role: role, AdvertiseURL: url, PublicURL: url, ClusterSecret: secret,
			Nodes: nodeList, Blob: BlobConfig{RootDir: filepath.Join(dir, "blobs-"+id)},
		}, EngineOptions{Clock: clk, Transport: tr, Keys: k})
		if err != nil {
			t.Fatal(err)
		}
		eng.Signer().SetPeerPublicKey("d1", k1.PublicKey)
		eng.Signer().SetPeerPublicKey("d2", k2.PublicKey)
		eng.Signer().SetPeerPublicKey("w3", kw.PublicKey)
		if withBiz {
			if _, err := eng.RegisterDatabase(ctx, "main", p.Write, p.Read, chaosPolicies(), true); err != nil {
				t.Fatal(err)
			}
		}
		eng.RegisterRoutes(mux, nil, nil)
		return eng
	}

	e1 := mk("d1", string(coord.RoleActive), srv1.URL, p1, k1, mux1, true)
	e2 := mk("d2", string(coord.RoleStandby), srv2.URL, p2, k2, mux2, true)
	_ = mk("w3", string(coord.RoleWitness), srvW.URL, pw, kw, muxW, false)

	// 1. Cut d2 completely: d1 + w3 still form 2/3 quorum -> d1 MUST stay StateDegraded (NOT StateIsolated)!
	mu.Lock()
	cut["d1->d2"] = true
	cut["d2->d1"] = true
	mu.Unlock()
	if err := e1.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce with witness alive: %v", err)
	}
	if st := e1.Lifecycle().State(); st != coord.StateDegraded {
		t.Fatalf("expected d1 StateDegraded with live in-cluster witness w3 (2/3 voters), got %s", st)
	}
	// Restore d2.
	mu.Lock()
	delete(cut, "d1->d2")
	delete(cut, "d2->d1")
	mu.Unlock()
	_ = e1.SyncOnce(ctx)

	// 2. QuorumSync MUST reject commit when the sole data peer quarantines a UNIQUE constraint collision!
	// Pre-seed email 'dup@x.com' under user 'u_other' on d2 only.
	if _, err := p2.Write.Exec(`INSERT INTO users (id, tenant_id, email, name) VALUES ('u_other', 't1', 'dup@x.com', 'Existing')`); err != nil {
		t.Fatal(err)
	}
	qErr := e1.CommitQuorumSync(ctx, "main", wire.RowFrame{
		Table:   "users",
		SyncKey: "'u_new'",
		Op:      wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "u_new"},
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "email", Tag: wire.TagText, Text: "dup@x.com"},
			{Name: "name", Tag: wire.TagText, Text: "Conflicting"},
		},
	})
	if qErr == nil {
		t.Fatalf("expected CommitQuorumSync to fail when data peer d2 quarantined UNIQUE collision")
	}
	var ghostCnt int
	_ = p1.Read.QueryRow(`SELECT COUNT(*) FROM users WHERE id = 'u_new'`).Scan(&ghostCnt)
	if ghostCnt != 0 {
		t.Fatalf("expected zero local ghost commit on d1 when d2 quarantined frame, got %d", ghostCnt)
	}

	// 3. Handler hardening:
	//    a) handleMeshGossip must ignore spoofed OwnerNodeID != authenticated sender.
	spoofPayload, _ := json.Marshal([]mesh.SoftEntry{
		{Namespace: "device_presence", Key: "m_spoof", OwnerNodeID: "d2", Epoch: 99, TTLMs: 30000},
		{Namespace: "device_presence", Key: "m_legit", OwnerNodeID: "d1", Epoch: 1, TTLMs: 30000},
	})
	resp, err := e1.transport.Do(ctx, "d2", srv2.URL, http.MethodPost, "/api/internal/cluster/mesh/gossip", spoofPayload, "application/json")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("gossip request failed: status=%v err=%v", resp, err)
	}
	if _, ok := e2.SoftState().Get("device_presence", "m_spoof"); ok {
		t.Fatalf("spoofed OwnerNodeID entry must be rejected by handleMeshGossip")
	}
	if owner := e2.SoftState().OwnerNode("device_presence", "m_legit"); owner != "d1" {
		t.Fatalf("legitimate sender-owned entry should merge, got owner=%q", owner)
	}

	//    b) handleMembershipJoin must reject invalid role & corrupt PublicKeyDER with 400.
	badRoleBody, _ := json.Marshal(coord.NodeRecord{
		ClusterID: "cls-wit-iso", NodeID: "d1", Role: coord.NodeRole("superuser"),
	})
	resp, err = e1.transport.Do(ctx, "d2", srv2.URL, http.MethodPost, "/api/internal/cluster/membership/join", badRoleBody, "application/json")
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid role on join, got %+v err=%v", resp, err)
	}
	badKeyBody, _ := json.Marshal(coord.NodeRecord{
		ClusterID: "cls-wit-iso", NodeID: "d1", Role: coord.RoleActive, PublicKeyDER: []byte("not-a-valid-der"),
	})
	resp, err = e1.transport.Do(ctx, "d2", srv2.URL, http.MethodPost, "/api/internal/cluster/membership/join", badKeyBody, "application/json")
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for corrupt public_key_der on join, got %+v err=%v", resp, err)
	}

	//    c) GET-only public endpoints reject POST with 405.
	httpResp, err := http.Post(srv1.URL+"/api/client/quality", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /api/client/quality, got %d", httpResp.StatusCode)
	}
}




