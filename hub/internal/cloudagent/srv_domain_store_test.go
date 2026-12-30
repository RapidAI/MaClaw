package cloudagent

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

// TestSrvConnReadsMigratedDomainSplitBotManagement verifies the production
// SQLite path after SYS-01/03 migrates bot_management out of system_settings
// into bot_management_meta + encrypted bot_management_secrets and deletes the
// legacy system_settings row.
func TestSrvConnReadsMigratedDomainSplitBotManagement(t *testing.T) {
	ctx := context.Background()
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:           filepath.Join(t.TempDir(), "cloudagent_domain.db"),
		WAL:           true,
		BusyTimeoutMS: 5000,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	st := sqlite.NewStore(provider)

	// Seed legacy system_settings row with public conn, node link, srv link,
	// and owner cloud node pin — then trigger botmgmt's lazy migration.
	legacyJSON := `{
		"base_url": "https://maclawsrv.example.com",
		"admin_secret": "pub-secret-123",
		"owner_cloud_node": {"user-node": "node-7"},
		"node_links": [
			{"node_id": "node-7", "base_url": "http://srv.node-7.node.invalid", "admin_secret": "node-secret-7"}
		],
		"srv_links": [
			{"id": "srv-east", "name": "East", "base_url": "https://east.example.com", "admin_secret": "srv-secret-east"}
		]
	}`
	if err := st.System.Set(ctx, SrvSettingsKey(store.DefaultTenantID), legacyJSON); err != nil {
		t.Fatalf("seed legacy system_settings: %v", err)
	}

	bots := botmgmt.NewService(st.System)
	if _, err := bots.View(ctx, store.DefaultTenantID); err != nil {
		t.Fatalf("botmgmt.View (triggers migration): %v", err)
	}

	// Confirm the legacy system_settings row was deleted by migration.
	rawAfter, err := st.System.Get(ctx, SrvSettingsKey(store.DefaultTenantID))
	if err != nil {
		t.Fatalf("st.System.Get after migration: %v", err)
	}
	if rawAfter != "" {
		t.Fatalf("expected legacy system_settings key to be deleted, got %q", rawAfter)
	}

	svc := New(provider.Write, st.System)
	if svc == nil {
		t.Fatal("cloudagent.New returned nil")
	}

	// 1. Public connection for default tenant.
	pub, err := svc.srvConn(ctx, store.DefaultTenantID, "user-public")
	if err != nil {
		t.Fatalf("srvConn(public) error = %v (%s)", err, logDetail(err))
	}
	if pub.BaseURL != "https://maclawsrv.example.com" || pub.AdminSecret != "pub-secret-123" || pub.LinkID != "" {
		t.Fatalf("srvConn(public) = %+v", pub)
	}

	// 2. Owner-pinned private node link with decrypted admin_secret.
	nodeConn, err := svc.srvConn(ctx, store.DefaultTenantID, "user-node")
	if err != nil {
		t.Fatalf("srvConn(user-node) error = %v (%s)", err, logDetail(err))
	}
	if nodeConn.BaseURL != "http://srv.node-7.node.invalid" || nodeConn.AdminSecret != "node-secret-7" || nodeConn.NodeID != "node-7" {
		t.Fatalf("srvConn(user-node) = %+v", nodeConn)
	}

	// 3. Direct registered srv link with decrypted admin_secret.
	srvLinkConn, err := svc.srvConnForNode(ctx, store.DefaultTenantID, "srv-east")
	if err != nil {
		t.Fatalf("srvConnForNode(srv-east) error = %v (%s)", err, logDetail(err))
	}
	if srvLinkConn.BaseURL != "https://east.example.com" || srvLinkConn.AdminSecret != "srv-secret-east" || srvLinkConn.LinkID != "srv-east" {
		t.Fatalf("srvConnForNode(srv-east) = %+v", srvLinkConn)
	}

	// 4. Unmigrated tenant still falls back to legacy system_settings.
	if err := st.System.Set(ctx, SrvSettingsKey("tenant-legacy"), `{"base_url":"https://legacy.example.com","admin_secret":"legacy-sec"}`); err != nil {
		t.Fatalf("seed tenant-legacy: %v", err)
	}
	legacyConn, err := svc.srvConn(ctx, "tenant-legacy", "user-1")
	if err != nil {
		t.Fatalf("srvConn(tenant-legacy) error = %v (%s)", err, logDetail(err))
	}
	if legacyConn.BaseURL != "https://legacy.example.com" || legacyConn.AdminSecret != "legacy-sec" {
		t.Fatalf("srvConn(tenant-legacy) = %+v", legacyConn)
	}

	// 5. Fast-path BotManagementSrvLoader is implemented by the SQLite repo and
	// ignores unrelated corrupt desktop_state / unrelated secrets.
	repoProvider, ok := st.System.(store.BotManagementRepositoryProvider)
	if !ok {
		t.Fatal("st.System does not implement BotManagementRepositoryProvider")
	}
	if _, ok := repoProvider.BotManagementRepository().(store.BotManagementSrvLoader); !ok {
		t.Fatal("sqlite BotManagementRepository does not implement BotManagementSrvLoader fast path")
	}
	if _, err := provider.Write.ExecContext(ctx, `
		INSERT OR REPLACE INTO bot_management_desktop_state
			(tenant_id, version, pins_json, views_json, viewed_json, userviewed_json, tasks_json, queues_json, ask_json, server_run_claims_json, updated_at)
		VALUES (?, 1, '{not-json', '{}', '{}', '{}', '{}', '{}', '{}', '{}', '2026-12-31T00:00:00Z')
	`, store.DefaultTenantID); err != nil {
		t.Fatalf("seed corrupt desktop_state: %v", err)
	}
	pubAfterCorruptDesktop, err := svc.srvConn(ctx, store.DefaultTenantID, "user-public")
	if err != nil {
		t.Fatalf("srvConn should ignore unrelated desktop_state, got err=%v (%s)", err, logDetail(err))
	}
	if pubAfterCorruptDesktop.BaseURL != "https://maclawsrv.example.com" || pubAfterCorruptDesktop.AdminSecret != "pub-secret-123" {
		t.Fatalf("srvConn after corrupt desktop_state = %+v", pubAfterCorruptDesktop)
	}
}

type countingSrvSettings struct {
	base store.SystemSettingsRepository
	repo *countingSrvRepo
}

func (c countingSrvSettings) Get(ctx context.Context, key string) (string, error) {
	return c.base.Get(ctx, key)
}

func (c countingSrvSettings) BotManagementRepository() store.BotManagementRepository {
	return c.repo
}

type countingSrvRepo struct {
	store.BotManagementRepository
	loader       store.BotManagementSrvLoader
	versionCalls atomic.Int32
	stateCalls   atomic.Int32
}

func (r *countingSrvRepo) LoadSrvVersion(ctx context.Context, tenantID string) (int64, bool, error) {
	r.versionCalls.Add(1)
	return r.loader.LoadSrvVersion(ctx, tenantID)
}

func (r *countingSrvRepo) LoadSrvState(ctx context.Context, tenantID string) (*store.BotManagementSrvState, bool, error) {
	r.stateCalls.Add(1)
	return r.loader.LoadSrvState(ctx, tenantID)
}

// TestSrvRecordVersionCacheAndStaleExtraJSONSecret verifies:
//   - repeated calls reuse the cached srvRecord (no extra LoadSrvState calls)
//   - bumping bot_management_meta.version invalidates immediately
//   - advancing past srvRecordCacheTTL refreshes even at the same version (CDC safety)
//   - stale plaintext admin_secret inside extra_json for node_links/srv_links is
//     never trusted when absent from bot_management_secrets
func TestSrvRecordVersionCacheAndStaleExtraJSONSecret(t *testing.T) {
	ctx := context.Background()
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:           filepath.Join(t.TempDir(), "cloudagent_cache.db"),
		WAL:           true,
		BusyTimeoutMS: 5000,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	st := sqlite.NewStore(provider)
	baseRepo := st.System.(store.BotManagementRepositoryProvider).BotManagementRepository()
	repo := &countingSrvRepo{
		BotManagementRepository: baseRepo,
		loader:                  baseRepo.(store.BotManagementSrvLoader),
	}

	// Seed domain row directly with a stale plaintext admin_secret inside extra_json
	// for srv_links and node_links, but only store admin_secret in bot_management_secrets.
	_, err = baseRepo.SaveCAS(ctx, store.DefaultTenantID, 0, &store.BotManagementState{
		Meta: store.BotManagementMeta{
			TenantID: store.DefaultTenantID,
			BaseURL:  "https://pub.example.com",
			ExtraJSON: `{
				"node_links": [{"node_id": "node-stale", "base_url": "http://srv.node-stale.node.invalid", "admin_secret": "stale-node-secret"}],
				"srv_links": [{"id": "srv-stale", "base_url": "https://stale.example.com", "admin_secret": "stale-srv-secret"}]
			}`,
		},
		Secrets: []store.BotManagementSecretRow{
			{SecretKind: store.BotSecretKindAdminSecret, SecretKey: "", Plaintext: "pub-v1"},
		},
	})
	if err != nil {
		t.Fatalf("SaveCAS v1: %v", err)
	}

	now := time.Date(2026, 12, 31, 7, 0, 0, 0, time.UTC)
	svc := New(provider.Write, countingSrvSettings{base: st.System, repo: repo})
	svc.now = func() time.Time { return now }

	// First call: version check + full LoadSrvState.
	conn1, err := svc.srvConn(ctx, store.DefaultTenantID, "u1")
	if err != nil || conn1.AdminSecret != "pub-v1" {
		t.Fatalf("first srvConn = %+v err=%v", conn1, err)
	}
	if repo.stateCalls.Load() != 1 {
		t.Fatalf("expected 1 LoadSrvState call, got %d", repo.stateCalls.Load())
	}

	// Stale plaintext secrets in extra_json must NOT be trusted.
	if _, err := svc.srvConnForNode(ctx, store.DefaultTenantID, "node-stale"); err == nil {
		t.Fatal("expected node-stale without secret row to fail closed")
	}
	if _, err := svc.srvConnForNode(ctx, store.DefaultTenantID, "srv-stale"); err == nil {
		t.Fatal("expected srv-stale without secret row to fail closed")
	}

	// Both calls above should have hit the version-validated cache!
	if repo.stateCalls.Load() != 1 {
		t.Fatalf("expected cache hit with still 1 LoadSrvState call, got %d", repo.stateCalls.Load())
	}
	if repo.versionCalls.Load() != 3 {
		t.Fatalf("expected 3 LoadSrvVersion calls, got %d", repo.versionCalls.Load())
	}

	// Rotate secret via SaveCAS (bumps version 1 -> 2): must invalidate immediately.
	_, err = baseRepo.SaveCAS(ctx, store.DefaultTenantID, 1, &store.BotManagementState{
		Meta: store.BotManagementMeta{
			TenantID:  store.DefaultTenantID,
			BaseURL:   "https://pub.example.com",
			ExtraJSON: `{}`,
		},
		Secrets: []store.BotManagementSecretRow{
			{SecretKind: store.BotSecretKindAdminSecret, SecretKey: "", Plaintext: "pub-v2"},
		},
	})
	if err != nil {
		t.Fatalf("SaveCAS v2: %v", err)
	}
	conn2, err := svc.srvConn(ctx, store.DefaultTenantID, "u1")
	if err != nil || conn2.AdminSecret != "pub-v2" {
		t.Fatalf("rotated srvConn = %+v err=%v", conn2, err)
	}
	if repo.stateCalls.Load() != 2 {
		t.Fatalf("expected 2 LoadSrvState calls after version bump, got %d", repo.stateCalls.Load())
	}

	// Advance clock past TTL without bumping version (CDC safety refresh).
	now = now.Add(srvRecordCacheTTL + time.Second)
	conn3, err := svc.srvConn(ctx, store.DefaultTenantID, "u1")
	if err != nil || conn3.AdminSecret != "pub-v2" {
		t.Fatalf("post-TTL srvConn = %+v err=%v", conn3, err)
	}
	if repo.stateCalls.Load() != 3 {
		t.Fatalf("expected 3 LoadSrvState calls after TTL expiry, got %d", repo.stateCalls.Load())
	}
}
