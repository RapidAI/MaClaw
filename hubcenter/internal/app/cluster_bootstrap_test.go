package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/config"
)

// TestHubCenterBootstrapWithClusterEnabledPassesStrictCoverageGate boots the real
// Hub Center application with Cluster.Enabled=true, verifying that EVERY SQLite
// table created across all Hub Center subsystems passes the StrictCoverage Gate
// and that cluster client discovery endpoints serve HTTP 200.
func TestHubCenterBootstrapWithClusterEnabledPassesStrictCoverageGate(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "hubcenter.db")
	cfg.Server.PublicBaseURL = "https://center1.example.com"
	cfg.Cluster = cluster.Config{
		Enabled:       true,
		ClusterID:     "cls-hc-bootstrap-test",
		ShardID:       "shard-0",
		NodeID:        "hc-n1",
		NodeName:      "HubCenter-1",
		SelfFQDN:      "center1.example.com",
		AdvertiseURL:  "http://127.0.0.1:19388",
		PublicURL:     "https://center1.example.com",
		Role:          "active",
		ClusterSecret: "hc-bootstrap-test-secret",
	}

	a, err := Bootstrap(cfg)
	if err != nil {
		t.Fatalf("HubCenter Bootstrap with Cluster.Enabled=true failed (check StrictCoverage Gate): %v", err)
	}
	defer func() {
		_ = a.Close()
		if a.Provider != nil {
			_ = a.Provider.Close()
		}
	}()

	if a.ClusterBridge == nil || a.ClusterBridge.Engine() == nil {
		t.Fatalf("expected ClusterBridge initialized on HubCenter App")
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
