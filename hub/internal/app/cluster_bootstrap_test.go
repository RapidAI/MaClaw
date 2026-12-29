package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
)

// TestHubBootstrapWithClusterEnabledPassesStrictCoverageGate boots the real Hub
// application with Cluster.Enabled=true, verifying that EVERY SQLite table created
// across all Hub subsystems (migrations, chat, security, industryexpert, audit,
// notifications, cloudagent, survey, expert, agentshare, etc.) is covered by
// HubMainDBPolicies() and that cluster client discovery endpoints serve HTTP 200.
func TestHubBootstrapWithClusterEnabledPassesStrictCoverageGate(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "hub.db")
	cfg.Center.Enabled = false
	cfg.Cluster = cluster.Config{
		Enabled:       true,
		ClusterID:     "cls-hub-bootstrap-test",
		ShardID:       "shard-0",
		NodeID:        "hub-n1",
		NodeName:      "Hub-1",
		SelfFQDN:      "hub1.example.com",
		AdvertiseURL:  "http://127.0.0.1:19399",
		PublicURL:     "https://hub1.example.com",
		Role:          "active",
		ClusterSecret: "bootstrap-test-secret",
	}

	a, err := Bootstrap(cfg, filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("Hub Bootstrap with Cluster.Enabled=true failed (check StrictCoverage Gate): %v", err)
	}
	defer func() {
		_ = a.Close()
		if a.Provider != nil {
			_ = a.Provider.Close()
		}
	}()

	if a.ClusterBridge == nil || a.ClusterBridge.Engine() == nil {
		t.Fatalf("expected ClusterBridge initialized on Hub App")
	}

	for _, path := range []string{"/api/client/quality", "/api/client/endpoints"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		a.HTTPHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}
