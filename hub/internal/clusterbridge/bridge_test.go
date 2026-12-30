package clusterbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/hub/internal/chat"
	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/industryexpert"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

// TestHubStrictCoverageGateAgainstRealSchema runs EVERY Hub schema initializer
// (sqlite.RunMigrations + chat + security + industryexpert + im content_audit_logs)
// and proves our declarative HubMainDBPolicies() covers 100% of Hub tables with
// zero unclassified tables and valid SQLite Triggers!
func TestHubStrictCoverageGateAgainstRealSchema(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	prov, err := sqlite.NewProvider(sqlite.Config{
		DSN:                 filepath.Join(dir, "hub-full.db"),
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	defer prov.Close()

	// Run every schema initializer that Hub bootstrap.go runs!
	if err := sqlite.RunMigrations(prov.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	if _, err := chat.NewStore(prov.Write); err != nil {
		t.Fatalf("chat.NewStore: %v", err)
	}
	secStore := security.NewSecurityStore(prov.Write)
	if err := secStore.InitSchema(ctx); err != nil {
		t.Fatalf("security.InitSchema: %v", err)
	}
	indStore := industryexpert.NewStore(prov.Write)
	if err := indStore.InitSchema(ctx); err != nil {
		t.Fatalf("industryexpert.InitSchema: %v", err)
	}
	_ = im.NewSQLiteAuditLogStore(prov.Write)

	cfg := cluster.Config{
		Enabled:       true,
		ClusterID:     "hub-test",
		NodeID:        "hub-n1",
		ShardID:       "shard-0",
		AdvertiseURL:  "https://hub1.example.com",
		PublicURL:     "https://hub1.example.com",
		ClusterSecret: "test-secret",
		Blob:          cluster.BlobConfig{RootDir: filepath.Join(dir, "blobs")},
	}
	br, err := NewBridge(ctx, prov.Write, prov.Read, cfg, cluster.EngineOptions{
		Clock: wire.NewFakeClock(1_700_000_000_000),
	})
	if err != nil {
		t.Fatalf("NewBridge StrictCoverage Gate failed: %v", err)
	}
	defer br.Stop()

	// Smoke-test inserting into an AUTOINCREMENT table (llm_usage_records) and verifying
	// the sync_uid trigger + CDC promotion work seamlessly without modifying business SQL!
	if _, err := prov.Write.Exec(`
		INSERT INTO llm_usage_records (tenant_id, user_id, email, provider_id, model, created_at)
		VALUES ('tenant_default', 'u1', 'a@b.com', 'p1', 'gpt-4o', '2026-12-28T00:00:00Z')
	`); err != nil {
		t.Fatalf("insert llm_usage_records: %v", err)
	}
	promoted, err := br.Engine().Domain("main").PromoteDirty(ctx)
	if err != nil || promoted < 1 {
		t.Fatalf("expected >=1 promoted op for llm_usage_records, got %d err=%v", promoted, err)
	}
}

func setupFullHubNode(t *testing.T, nodeID, clusterSecret, seedURL string) (*Bridge, *sqlite.Provider, *store.Store, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	prov, err := sqlite.NewProvider(sqlite.Config{
		DSN:                 filepath.Join(dir, nodeID+".db"),
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatalf("new provider %s: %v", nodeID, err)
	}
	t.Cleanup(func() { _ = prov.Close() })

	if err := sqlite.RunMigrations(prov.Write); err != nil {
		t.Fatalf("RunMigrations %s: %v", nodeID, err)
	}
	if _, err := chat.NewStore(prov.Write); err != nil {
		t.Fatalf("chat.NewStore %s: %v", nodeID, err)
	}
	if err := security.NewSecurityStore(prov.Write).InitSchema(ctx); err != nil {
		t.Fatalf("security.InitSchema %s: %v", nodeID, err)
	}
	if err := industryexpert.NewStore(prov.Write).InitSchema(ctx); err != nil {
		t.Fatalf("industryexpert.InitSchema %s: %v", nodeID, err)
	}
	_ = im.NewSQLiteAuditLogStore(prov.Write)
	st := sqlite.NewStore(prov)

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := cluster.Config{
		Enabled:       true,
		ClusterID:     "hub-relay-e2e",
		NodeID:        nodeID,
		ShardID:       "shard-0",
		AdvertiseURL:  srv.URL,
		PublicURL:     srv.URL,
		ClusterSecret: clusterSecret,
		Blob:          cluster.BlobConfig{RootDir: filepath.Join(dir, "blobs")},
	}
	if seedURL != "" {
		cfg.SeedURLs = []string{seedURL}
	}
	br, err := NewBridge(ctx, prov.Write, prov.Read, cfg, cluster.EngineOptions{})
	if err != nil {
		t.Fatalf("NewBridge %s: %v", nodeID, err)
	}
	t.Cleanup(br.Stop)
	br.RegisterHTTPRoutes(mux, nil, nil)
	if seedURL != "" {
		if _, err := br.Engine().JoinViaSeed(ctx, seedURL); err != nil {
			t.Fatalf("JoinViaSeed %s -> %s: %v", nodeID, seedURL, err)
		}
	}
	return br, prov, st, srv
}

// TestHubCrossNodeIMToDesktopAndBack proves the full bidirectional Hub cluster relay loop:
// Node A receives an IM message for user u1 whose desktop m-remote-1 is connected to Node B ->
// Node A relays im.user_message (with origin-tagged request_id) to Node B ->
// Node B delivers locally to desktop -> desktop replies with progress + final response on Node B ->
// Node B relays progress and response back to Node A's MessageRouter -> IM caller gets reply!
func TestHubCrossNodeIMToDesktopAndBack(t *testing.T) {
	brA, provA, stA, srvA := setupFullHubNode(t, "hub-a", "relay-secret-123", "")
	brB, provB, stB, _ := setupFullHubNode(t, "hub-b", "relay-secret-123", srvA.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Insert user + machine on Node B; CDC will sync them to Node A.
	now := time.Now().UTC()
	if err := stB.Users.Create(ctx, &store.User{
		ID: "u-1", Email: "u1@example.com", Status: "active", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := stB.Machines.Create(ctx, &store.Machine{
		ID: "m-remote-1", UserID: "u-1", Name: "DevBox-B", Platform: "linux",
		Hostname: "devbox-b", Status: "online", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create machine: %v", err)
	}

	// Wire Node A subsystems (no local desktop connected!).
	devA := device.NewService(stA.Machines, device.NewRuntime())
	devA.SetClusterHooks(device.ClusterHooks{
		OnOnline:       brA.MarkMachineOnlineLocal,
		OnOffline:      brA.MarkMachineOfflineLocal,
		IsRemoteOnline: brA.IsRemoteMachineOnline,
		SendRemote:     brA.SendToRemoteMachine,
	})
	routerA := im.NewMessageRouter(&im.DeviceServiceFinder{Svc: devA})
	defer routerA.Stop()
	routerA.SetRequestIDTagger(brA.TagRequestID)
	var progressMu sync.Mutex
	var receivedProgress []string
	routerA.SetProgressDelivery(func(_ context.Context, _, _, _, text string) {
		progressMu.Lock()
		receivedProgress = append(receivedProgress, text)
		progressMu.Unlock()
	})
	respA := &im.WSAgentResponder{
		Router:              routerA,
		RemoteResponseRelay: brA.RouteAgentResponseBack,
		RemoteProgressRelay: brA.RouteAgentProgressBack,
	}
	brA.WireRelayHandlers(RelayHandlers{
		DeliverLocalMachine:      devA.SendLocalOnlineMachine,
		HandleLocalAgentResponse: respA.HandleLocalAgentResponse,
		HandleLocalAgentProgress: respA.HandleLocalAgentProgress,
	})

	// Wire Node B subsystems (desktop m-remote-1 is connected locally on Node B).
	devB := device.NewService(stB.Machines, device.NewRuntime())
	routerB := im.NewMessageRouter(&im.DeviceServiceFinder{Svc: devB})
	defer routerB.Stop()
	respB := &im.WSAgentResponder{
		Router:              routerB,
		RemoteResponseRelay: brB.RouteAgentResponseBack,
		RemoteProgressRelay: brB.RouteAgentProgressBack,
	}
	deliveredToDesktop := make(chan map[string]any, 4)
	brB.WireRelayHandlers(RelayHandlers{
		DeliverLocalMachine: func(machineID string, msg any) error {
			if machineID != "m-remote-1" {
				return device.ErrMachineOffline
			}
			m, _ := msg.(map[string]any)
			deliveredToDesktop <- m
			return nil
		},
		HandleLocalAgentResponse: respB.HandleLocalAgentResponse,
		HandleLocalAgentProgress: respB.HandleLocalAgentProgress,
	})
	brB.MarkMachineOnlineLocal("m-remote-1", time.Now().UnixNano(), true)

	// Concurrently insert into INTEGER PRIMARY KEY table llm_service_billing_ledger on BOTH
	// nodes (both get local seq=1) and verify natural key (tenant_id, request_id) merges both rows!
	if _, err := provA.Write.Exec(`INSERT INTO llm_service_billing_ledger (tenant_id, request_id, user_id, email) VALUES ('tenant_default', 'req-node-a', 'u1', 'a@b.com')`); err != nil {
		t.Fatalf("insert ledger on A: %v", err)
	}
	if _, err := provB.Write.Exec(`INSERT INTO llm_service_billing_ledger (tenant_id, request_id, user_id, email) VALUES ('tenant_default', 'req-node-b', 'u2', 'b@b.com')`); err != nil {
		t.Fatalf("insert ledger on B: %v", err)
	}

	// Run 2 sync rounds so membership, DB rows (users/machines/billing), and SoftState presence converge.
	for i := 0; i < 2; i++ {
		_ = brA.Engine().SyncOnce(ctx)
		_ = brB.Engine().SyncOnce(ctx)
	}

	for _, tc := range []struct {
		name string
		db   *sqlite.Provider
	}{{"A", provA}, {"B", provB}} {
		var cnt int
		if err := tc.db.Read.QueryRow(`SELECT COUNT(*) FROM llm_service_billing_ledger WHERE request_id IN ('req-node-a', 'req-node-b')`).Scan(&cnt); err != nil || cnt != 2 {
			t.Fatalf("expected both billing ledger rows on Node %s (no seq=1 PK collision), got %d err=%v", tc.name, cnt, err)
		}
	}

	if !devA.IsMachineOnline("m-remote-1") {
		t.Fatalf("expected Node A to observe m-remote-1 as remotely online via SoftState mesh")
	}

	// Simulate desktop connected to Node B: read relayed im.user_message, emit progress + final reply to Node B's WSAgentResponder.
	go func() {
		msg := <-deliveredToDesktop
		reqID, _ := msg["request_id"].(string)
		respB.HandleAgentProgress(reqID, "step 1 running on Node B")
		raw, _ := json.Marshal(map[string]any{
			"response": im.AgentResponse{
				Text: "hello from desktop on Node B!",
			},
		})
		respB.HandleAgentResponse(reqID, raw)
	}()

	// Invoke MessageRouter on Node A — it must transparently dispatch to Node B and receive the reply back!
	reply, err := routerA.RouteToAgent(ctx, "u-1", "feishu", "ou_123", "ping from IM on Node A")
	if err != nil {
		t.Fatalf("RouteToAgent cross-node failed: %v", err)
	}
	if reply == nil || !strings.Contains(reply.Body, "hello from desktop on Node B!") {
		t.Fatalf("unexpected cross-node reply: %+v", reply)
	}
	progressMu.Lock()
	gotProg := append([]string(nil), receivedProgress...)
	progressMu.Unlock()
	if len(gotProg) == 0 || !strings.Contains(gotProg[0], "step 1 running on Node B") {
		t.Fatalf("expected cross-node progress update on Node A, got %v", gotProg)
	}
}

func TestNewBridgeInvalidConfigLeavesBusinessTablesClean(t *testing.T) {
	ctx := context.Background()
	prov, err := sqlite.NewProvider(sqlite.Config{
		DSN:                 filepath.Join(t.TempDir(), "hub-badcfg.db"),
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
	defer prov.Close()
	if err := sqlite.RunMigrations(prov.Write); err != nil {
		t.Fatal(err)
	}

	// NewBridge with invalid role must fail BEFORE installing trg_syncuid_* on llm_usage_records!
	if _, err := NewBridge(ctx, prov.Write, prov.Read, cluster.Config{
		Enabled: true, ClusterID: "cls", NodeID: "n1", Role: "invalid-role",
	}, cluster.EngineOptions{}); err == nil {
		t.Fatalf("expected NewBridge to fail for invalid role")
	}

	// Standalone insert into llm_usage_records MUST still succeed (no dangling cluster_dirty_log trigger).
	if _, err := prov.Write.ExecContext(ctx, `
		INSERT INTO llm_usage_records (tenant_id, user_id, model, input_tokens, output_tokens, created_at)
		VALUES ('t1', 'u1', 'gpt-4o', 10, 5, ?)
	`, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("standalone insert failed after failed NewBridge: %v", err)
	}
}

