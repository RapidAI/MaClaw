package clusterbridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/notification"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func setupHubCenterNode(t *testing.T, nodeID, secret, seedURL string, hooks CacheHooks) (*Bridge, *sqlite.Provider, *hubcluster.Store, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	prov, err := sqlite.NewProvider(sqlite.Config{
		DSN:               filepath.Join(dir, nodeID+".db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
	})
	if err != nil {
		t.Fatalf("new provider %s: %v", nodeID, err)
	}
	t.Cleanup(func() { _ = prov.Close() })

	// Run Hub Center's real schema initializers!
	if err := sqlite.RunMigrations(prov.Write); err != nil {
		t.Fatalf("RunMigrations %s: %v", nodeID, err)
	}
	hcStore, err := hubcluster.NewStore(ctx, prov.Write, prov.Read, nil)
	if err != nil {
		t.Fatalf("hubcluster.NewStore %s: %v", nodeID, err)
	}
	if _, err := hubcluster.NewWitnessService(ctx, prov.Write, prov.Read, nil); err != nil {
		t.Fatalf("hubcluster.NewWitnessService %s: %v", nodeID, err)
	}
	smStore, err := skillmarket.NewStore(prov.Write, prov.Read)
	if err != nil {
		t.Fatalf("skillmarket.NewStore %s: %v", nodeID, err)
	}
	if _, err := skillmarket.NewAPIKeyPoolService(smStore, []byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("NewAPIKeyPoolService %s: %v", nodeID, err)
	}
	if _, err := skillmarket.NewNotificationService(smStore, nil); err != nil {
		t.Fatalf("NewNotificationService %s: %v", nodeID, err)
	}
	notifStore := notification.NewSQLiteStore(prov.Write)
	if err := notifStore.InitSchema(ctx); err != nil {
		t.Fatalf("notifStore.InitSchema %s: %v", nodeID, err)
	}
	if err := sqlite.EnsureLLMTables(prov.Write); err != nil {
		t.Fatalf("EnsureLLMTables %s: %v", nodeID, err)
	}

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := cluster.Config{
		Enabled:       true,
		ClusterID:     "hc-unified-test",
		NodeID:        nodeID,
		ShardID:       "shard-0",
		AdvertiseURL:  srv.URL,
		PublicURL:     srv.URL,
		ClusterSecret: secret,
		Blob:          cluster.BlobConfig{RootDir: filepath.Join(dir, "blobs")},
	}
	if seedURL != "" {
		cfg.SeedURLs = []string{seedURL}
	}
	br, err := NewBridge(ctx, prov.Write, prov.Read, cfg, cluster.EngineOptions{}, hooks)
	if err != nil {
		t.Fatalf("NewBridge StrictCoverage %s failed: %v", nodeID, err)
	}
	t.Cleanup(br.Stop)
	br.RegisterHTTPRoutes(mux, nil)
	if seedURL != "" {
		if _, err := br.Engine().JoinViaSeed(ctx, seedURL); err != nil {
			t.Fatalf("JoinViaSeed %s -> %s: %v", nodeID, seedURL, err)
		}
	}
	return br, prov, hcStore, srv
}

// TestHubCenterUnifiedClusterSyncAndCacheHooks verifies:
//  1. HubCenterMainDBPolicies() passes StrictCoverage Gate against Hub Center's real schema
//     (including migrations, hubcluster, witness, skillmarket, notification, and LLM/TokenBank).
//  2. Two Hub Center nodes replicate hub_instances, hub_cluster_endpoints, hub_cluster_domains,
//     and AUTOINCREMENT llm_usage_records (via sync_uid) using the unified corelib/cluster Engine.
//  3. Post-apply cache invalidation hooks (OnRouteChanged, OnHubAuthChanged, OnLLMRegistryChanged)
//     fire automatically on the peer node when replicated writes land.
func TestHubCenterUnifiedClusterSyncAndCacheHooks(t *testing.T) {
	var routeRefreshes atomic.Int32
	var hubAuthInvalidations atomic.Int32
	var llmInvalidations atomic.Int32

	brA, provA, hcA, srvA := setupHubCenterNode(t, "hc-a", "hc-secret-123", "", CacheHooks{})
	brB, provB, hcB, _ := setupHubCenterNode(t, "hc-b", "hc-secret-123", srvA.URL, CacheHooks{
		OnRouteChanged:       func(context.Context) { routeRefreshes.Add(1) },
		OnHubAuthChanged:     func(string) { hubAuthInvalidations.Add(1) },
		OnLLMRegistryChanged: func() { llmInvalidations.Add(1) },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Write a hub_instance, multi-domain cluster registration, and an AUTOINCREMENT llm_usage_records row on Node A.
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if _, err := provA.Write.ExecContext(ctx, `
		INSERT INTO hub_instances (
			id, owner_email, name, base_url, visibility, enrollment_mode, status,
			hub_secret_hash, invitation_code_required, created_at, updated_at
		) VALUES (
			'hub-1', 'owner@example.com', 'Prod Cluster', 'https://hub1.example.com',
			'public', 'open', 'online', 'hash1', 0, ?, ?
		)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("insert hub_instances on A: %v", err)
	}
	if err := hcA.BindClusterRegistration(ctx, hubcluster.ClusterRegistrationBinding{
		HubID:          "hub-1",
		ClusterID:      "cluster-hub-1",
		NodeID:         "h1",
		ShardID:        "shard-0",
		Role:           "full",
		BaseURL:        "https://hub1.example.com",
		ClusterDomains: []string{"https://hub1.example.com", "https://hub2.example.com"},
		Weight:         100,
	}); err != nil {
		t.Fatalf("BindClusterRegistration on A: %v", err)
	}
	if _, err := provA.Write.ExecContext(ctx, `
		INSERT INTO llm_usage_records (
			hub_id, tenant_id, request_id, model, provider_id,
			input_tokens, output_tokens, created_at
		) VALUES (
			'hub-1', 't1', 'req-1', 'gpt-4o', 'p1',
			100, 50, ?
		)
	`, nowStr); err != nil {
		t.Fatalf("insert llm_usage_records on A: %v", err)
	}

	// Sync A <-> B.
	for i := 0; i < 2; i++ {
		_ = brA.Engine().SyncOnce(ctx)
		_ = brB.Engine().SyncOnce(ctx)
	}

	// Verify Node B has the replicated hub_cluster_endpoints & hub_cluster_domains!
	clusterID, _, eps, err := hcB.ClientEndpointsForHub(ctx, "hub-1")
	if err != nil {
		t.Fatalf("ClientEndpointsForHub on B: %v", err)
	}
	if clusterID != "cluster-hub-1" || len(eps) != 1 || eps[0].BaseURL != "https://hub1.example.com" {
		t.Fatalf("expected replicated endpoint on Node B, got clusterID=%q eps=%+v", clusterID, eps)
	}
	// Verify Node B has the AUTOINCREMENT llm_usage_records row via sync_uid!
	var usageCount int
	if err := provB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM llm_usage_records WHERE hub_id='hub-1' AND request_id='req-1' AND input_tokens=100 AND output_tokens=50`).Scan(&usageCount); err != nil {
		t.Fatalf("count llm_usage_records on B: %v", err)
	}
	if usageCount != 1 {
		t.Fatalf("expected 1 replicated llm_usage_records row on B, got %d", usageCount)
	}

	// Verify all three post-apply cache invalidation hooks fired on Node B, and that
	// the multi-table route batch (hub_instances + hub_cluster_endpoints + 2 hub_cluster_domains)
	// coalesced into a single route refresh instead of 4 per-row reloads!
	if got := routeRefreshes.Load(); got != 1 {
		t.Fatalf("expected OnRouteChanged to coalesce multi-row batch into 1 reload, got %d", got)
	}
	if hubAuthInvalidations.Load() != 1 {
		t.Fatalf("expected OnHubAuthChanged hook to fire once for hub-1, got %d", hubAuthInvalidations.Load())
	}
	if llmInvalidations.Load() != 1 {
		t.Fatalf("expected OnLLMRegistryChanged hook to fire once on Node B, got %d", llmInvalidations.Load())
	}

	// Verify cluster control metadata (cluster_shard_routes + cluster_nodes) replicates via CDC
	// and immediately pins newly replicated peer Ed25519 public keys on Node B!
	if err := brA.Engine().Membership().UpsertShardRoute(ctx, coord.ShardRoute{
		RouteScope: "tenant", TenantID: "t-migrated", BucketID: -1, ShardID: "shard-2", State: "active", Version: 1,
	}); err != nil {
		t.Fatalf("UpsertShardRoute on A: %v", err)
	}
	kC, err := wire.GenerateEphemeralKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfgA := brA.Engine().Config()
	if err := brA.Engine().Membership().UpsertNode(ctx, coord.NodeRecord{
		ClusterID: cfgA.ClusterID, ShardID: "shard-0", NodeID: "hc-c", NodeName: "hc-c",
		AdvertiseURL: "http://127.0.0.1:19991", PublicURL: "http://127.0.0.1:19991",
		Role: coord.RoleActive, State: coord.StateActive, Priority: 100,
		PublicKeyDER: kC.PublicKeyDER, Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertNode hc-c on A: %v", err)
	}
	if err := brB.Engine().SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce B for cluster metadata: %v", err)
	}
	gotShard, err := brB.Engine().Membership().ResolveShard(ctx, "t-migrated", "", 0)
	if err != nil || gotShard != "shard-2" {
		t.Fatalf("expected replicated shard route shard-2 on B, got %q err=%v", gotShard, err)
	}
	// Verify Node B's Signer immediately trusts hc-c's replicated Ed25519 public key (allowUnknownPeerKey=false)!
	signerC := wire.NewSigner(cfgA.ClusterID, "hc-c", cfgA.ClusterSecret, kC, nil)
	probeReq := httptest.NewRequest(http.MethodGet, "http://hc-b/api/internal/cluster/cdc/pull", nil)
	if err := signerC.SignRequest(probeReq, nil); err != nil {
		t.Fatal(err)
	}
	if peerID, err := brB.Engine().Signer().VerifyRequest(probeReq, nil, false); err != nil || peerID != "hc-c" {
		t.Fatalf("expected Node B Signer to trust CDC-replicated hc-c public key, got peer=%q err=%v", peerID, err)
	}
}

func TestCoalescedTriggerRecoversAfterPanic(t *testing.T) {
	var runs atomic.Int32
	tr := newCoalescedTrigger(func() {
		if runs.Add(1) == 1 {
			panic("boom")
		}
	})
	func() {
		defer func() { _ = recover() }()
		tr.Fire()
	}()
	tr.Fire()
	if got := runs.Load(); got != 2 {
		t.Fatalf("expected coalescedTrigger to recover after panic and run again, got %d runs", got)
	}
}

func TestHubCenterNewBridgeInvalidConfigLeavesBusinessTablesClean(t *testing.T) {
	ctx := context.Background()
	prov, err := sqlite.NewProvider(sqlite.Config{
		DSN:               filepath.Join(t.TempDir(), "hc-badcfg.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prov.Close()
	if err := sqlite.RunMigrations(prov.Write); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.EnsureLLMTables(prov.Write); err != nil {
		t.Fatal(err)
	}

	if _, err := NewBridge(ctx, prov.Write, prov.Read, cluster.Config{
		Enabled: true, ClusterID: "cls", NodeID: "hc1", Role: "invalid-role",
	}, cluster.EngineOptions{}, CacheHooks{}); err == nil {
		t.Fatalf("expected NewBridge to fail for invalid role")
	}

	if _, err := prov.Write.ExecContext(ctx, `
		INSERT INTO llm_usage_records (hub_id, tenant_id, request_id, model, provider_id, input_tokens, output_tokens, created_at)
		VALUES ('hub-1', 't1', 'req-standalone', 'gpt-4o', 'p1', 10, 5, ?)
	`, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("standalone insert failed after failed HubCenter NewBridge: %v", err)
	}
}


