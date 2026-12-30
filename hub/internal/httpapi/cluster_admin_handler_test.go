package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
)

func TestHubClusterAdminConfigSaveMaskAndJoinBundle(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Default()
	cfg.Server.PublicBaseURL = "https://hub1.example.com"
	cfg.Server.ListenPort = 9388
	cfg.Cluster.Nodes = []cluster.NodeConfig{
		{NodeID: "static-peer-1", AdvertiseURL: "https://10.0.1.12:9388", Role: "active", Enabled: true},
	}

	h := NewClusterAdminHandlers(cfg, cfgPath, nil, nil, nil)
	mux := http.NewServeMux()
	h.MountRoutes(mux, nil)

	// 1. Status while cluster disabled returns 200 JSON (not 404).
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/cluster/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status while disabled: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st["enabled"] != false {
		t.Fatalf("unexpected disabled status payload: %s", rec.Body.String())
	}

	// 2. Save cluster config omitting "nodes" and leaving "public_url" blank:
	//    must preserve static Nodes, NOT copy private AdvertiseURL into YAML public_url,
	//    and NOT mutate shared cfg.Cluster in-place.
	savePayload := map[string]any{
		"enabled":              true,
		"cluster_id":           "hub-prod-cls",
		"shard_id":             "shard-0",
		"node_id":              "hub-n1",
		"node_name":            "Primary Node",
		"role":                 "active",
		"advertise_url":        "https://10.0.1.10:9388",
		"public_url":           "",
		"canonical_public_url": "https://hub.example.com",
		"public_domains":       []string{"https://hub1.example.com", "https://hub2.example.com"},
		"generate_secret":      true,
		"witness_url":          "https://center.example.com/api/hubs/h1/cluster/witness/vote",
		"witness_auth_token":   "witness-tok-1",
	}
	body, _ := json.Marshal(savePayload)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("save cluster config failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if cfg.Cluster.Enabled {
		t.Fatalf("HandleUpdateConfig must not mutate shared cfg.Cluster in-place (avoids data race with background goroutines)")
	}
	var saveResp struct {
		OK              bool   `json:"ok"`
		GeneratedSecret string `json:"generated_secret"`
		RestartPending  bool   `json:"restart_pending"`
		Config          struct {
			ClusterSecretConfigured    bool                 `json:"cluster_secret_configured"`
			WitnessAuthTokenConfigured bool                 `json:"witness_auth_token_configured"`
			Nodes                      []cluster.NodeConfig `json:"nodes"`
		} `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("decode save resp: %v", err)
	}
	if !saveResp.OK || !saveResp.RestartPending || len(saveResp.GeneratedSecret) != 64 || !saveResp.Config.ClusterSecretConfigured || !saveResp.Config.WitnessAuthTokenConfigured {
		t.Fatalf("unexpected save resp: %+v", saveResp)
	}
	if len(saveResp.Config.Nodes) != 1 || saveResp.Config.Nodes[0].NodeID != "static-peer-1" {
		t.Fatalf("expected static cluster.nodes to be preserved when omitted, got %+v", saveResp.Config.Nodes)
	}

	// Verify config.yaml round-trips cleanly and did not poison blank public_url with private advertise_url.
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config.yaml: %v", err)
	}
	if !reloaded.Cluster.Enabled || reloaded.Cluster.ClusterID != "hub-prod-cls" || reloaded.Cluster.ClusterSecret != saveResp.GeneratedSecret {
		t.Fatalf("reloaded cluster config mismatch: %+v", reloaded.Cluster)
	}
	if reloaded.Cluster.PublicURL != "" {
		t.Fatalf("expected blank public_url to stay empty in YAML, got %q", reloaded.Cluster.PublicURL)
	}
	if len(reloaded.Cluster.Nodes) != 1 || reloaded.Cluster.Nodes[0].NodeID != "static-peer-1" {
		t.Fatalf("static nodes lost on YAML save: %+v", reloaded.Cluster.Nodes)
	}

	// 3. Subsequent update omitting cluster_secret MUST preserve existing secret!
	savePayload["generate_secret"] = false
	savePayload["node_name"] = "Primary Node Renamed"
	savePayload["advertise_url"] = "http://127.0.0.1:9388"
	savePayload["public_url"] = "https://hub1.example.com"
	delete(savePayload, "witness_auth_token")
	body2, _ := json.Marshal(savePayload)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(body2)))
	if rec.Code != http.StatusOK {
		t.Fatalf("second save failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	reloaded2, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded2.Cluster.ClusterSecret != saveResp.GeneratedSecret || reloaded2.Cluster.Lease.WitnessAuthToken != "witness-tok-1" {
		t.Fatalf("secret or witness token was lost on update without re-entry")
	}

	// 4. GET /api/admin/cluster/config MUST NOT leak raw cluster_secret and must report restart_pending=true!
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/cluster/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config failed: %d", rec.Code)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(saveResp.GeneratedSecret)) {
		t.Fatalf("GET /api/admin/cluster/config leaked raw cluster_secret!")
	}

	// 5. POST /api/admin/cluster/join-bundle returns onboarding bundle and filters out loopback seed when public URL exists!
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/join-bundle", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST join-bundle failed: %d %s", rec.Code, rec.Body.String())
	}
	var bundleResp struct {
		OK     bool              `json:"ok"`
		Bundle ClusterJoinBundle `json:"bundle"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bundleResp); err != nil {
		t.Fatal(err)
	}
	if !bundleResp.OK || bundleResp.Bundle.ClusterID != "hub-prod-cls" || bundleResp.Bundle.ClusterSecret != saveResp.GeneratedSecret {
		t.Fatalf("unexpected join bundle: %+v", bundleResp.Bundle)
	}
	if len(bundleResp.Bundle.SeedURLs) != 1 || bundleResp.Bundle.SeedURLs[0] != "https://hub1.example.com" {
		t.Fatalf("expected loopback seed to be dropped in favor of routable URL, got %+v", bundleResp.Bundle.SeedURLs)
	}

	// 6. Malformed URL without http(s) scheme is rejected with 400 before writing config.yaml.
	badPayload := map[string]any{
		"enabled":       true,
		"cluster_id":    "hub-prod-cls",
		"node_id":       "hub-n1",
		"advertise_url": "hub1.example.com:9388",
	}
	badBody, _ := json.Marshal(badPayload)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(badBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for scheme-less advertise_url, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 7. Malformed URL inside nodes[*] catalog is also rejected with 400.
	badNodePayload := map[string]any{
		"enabled":       true,
		"cluster_id":    "hub-prod-cls",
		"node_id":       "hub-n1",
		"advertise_url": "https://hub1.example.com",
		"nodes": []map[string]any{{
			"node_id":       "hub-n2",
			"advertise_url": "ftp://bad-node.example.com:9388",
			"enabled":       true,
		}},
	}
	badNodeBody, _ := json.Marshal(badNodePayload)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(badNodeBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid nodes[0].advertise_url, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 8. SaveClusterConfig preserves explicit existing file permissions (0o640) via Chmod + Sync.
	if err := os.Chmod(cfgPath, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveClusterConfig(cfgPath, reloaded2.Cluster); err != nil {
		t.Fatalf("SaveClusterConfig: %v", err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if gotPerm := fi.Mode().Perm(); gotPerm != 0o640 {
		t.Fatalf("expected SaveClusterConfig to preserve 0640 permissions, got %#o", gotPerm)
	}

	// 9. Uppercase role & whitespace-padded nodes[*] fields are canonicalized before persisting.
	normPayload := map[string]any{
		"enabled":       true,
		"cluster_id":    "hub-prod-cls",
		"node_id":       "hub-n1",
		"role":          "  ACTIVE ",
		"advertise_url": "https://hub1.example.com/",
		"nodes": []map[string]any{{
			"node_id":       " hub-n2 ",
			"node_name":     " Hub-2 ",
			"shard_id":      " shard-0 ",
			"fqdn":          " Hub2.Example.COM ",
			"advertise_url": " https://hub2.example.com/ ",
			"public_url":    " https://hub2.example.com/ ",
			"role":          " STANDBY ",
			"enabled":       true,
		}},
	}
	normBody, _ := json.Marshal(normPayload)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(normBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST canonicalized config status=%d body=%s", rec.Code, rec.Body.String())
	}
	reloaded3, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload normalized config: %v", err)
	}
	if reloaded3.Cluster.Role != "active" {
		t.Fatalf("expected canonical role=active, got %q", reloaded3.Cluster.Role)
	}
	if len(reloaded3.Cluster.Nodes) != 1 || reloaded3.Cluster.Nodes[0].NodeID != "hub-n2" ||
		reloaded3.Cluster.Nodes[0].FQDN != "hub2.example.com" ||
		reloaded3.Cluster.Nodes[0].AdvertiseURL != "https://hub2.example.com" ||
		reloaded3.Cluster.Nodes[0].Role != "standby" {
		t.Fatalf("expected canonicalized nodes[0], got %+v", reloaded3.Cluster.Nodes)
	}

	// 10. Reject URLs with missing hostname (e.g. "https://:9388").
	badHostBody, _ := json.Marshal(map[string]any{
		"enabled":       true,
		"cluster_id":    "hub-prod-cluster",
		"node_id":       "hub-n1",
		"advertise_url": "https://:9388",
	})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(badHostBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty-hostname advertise_url, got %d body=%s", rec.Code, rec.Body.String())
	}
}
