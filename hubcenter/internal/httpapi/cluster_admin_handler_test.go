package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/config"
)

func TestHubCenterClusterAdminHandlersConfigAndJoinBundle(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "hubcenter.yaml")
	cfg := config.Default()
	cfg.Server.PublicBaseURL = "https://hc1.example.com"
	cfg.ConfigPath = cfgPath
	cfg.Cluster.Nodes = []cluster.NodeConfig{
		{NodeID: "hc-static-peer", AdvertiseURL: "https://10.0.2.20:9398", Role: "active", Enabled: true},
	}

	h := NewClusterAdminHandlers(cfg, cfgPath, nil)
	mux := http.NewServeMux()
	h.MountRoutes(mux, nil)

	// 1. Disabled node returns 200 status with enabled=false.
	stReq := httptest.NewRequest(http.MethodGet, "/api/admin/cluster/status", nil)
	stRec := httptest.NewRecorder()
	mux.ServeHTTP(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("status expected 200, got %d: %s", stRec.Code, stRec.Body.String())
	}
	var stBody map[string]any
	if err := json.Unmarshal(stRec.Body.Bytes(), &stBody); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if stBody["enabled"] != false || stBody["state"] != "disabled" {
		t.Fatalf("unexpected disabled status: %+v", stBody)
	}

	// 2. Save cluster config omitting "nodes" and leaving "public_url" blank:
	//    preserves static nodes, does not overwrite blank public_url with private advertise_url,
	//    and does not mutate shared cfg.Cluster in-place.
	savePayload := map[string]any{
		"enabled":              true,
		"cluster_id":           "hc-prod-1",
		"shard_id":             "shard-0",
		"node_id":              "hc-node-a",
		"role":                 "active",
		"advertise_url":        "https://hc1.internal:9398",
		"public_url":           "",
		"canonical_public_url": "https://center.example.com",
		"public_domains":       []string{"https://center.example.com", "https://hc1.example.com"},
		"seed_urls":            []string{"https://hc0.internal:9398"},
		"generate_secret":      true,
	}
	bodyBytes, _ := json.Marshal(savePayload)
	saveReq := httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(bodyBytes))
	saveRec := httptest.NewRecorder()
	mux.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("save expected 200, got %d: %s", saveRec.Code, saveRec.Body.String())
	}
	if cfg.Cluster.Enabled {
		t.Fatalf("HandleUpdateConfig must not mutate shared cfg.Cluster in-place")
	}
	var saveResp struct {
		OK              bool   `json:"ok"`
		GeneratedSecret string `json:"generated_secret"`
		RestartPending  bool   `json:"restart_pending"`
		Config          struct {
			ClusterSecretConfigured bool                 `json:"cluster_secret_configured"`
			Nodes                   []cluster.NodeConfig `json:"nodes"`
		} `json:"config"`
	}
	if err := json.Unmarshal(saveRec.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("decode save resp: %v", err)
	}
	if !saveResp.OK || !saveResp.RestartPending || len(saveResp.GeneratedSecret) != 64 || !saveResp.Config.ClusterSecretConfigured {
		t.Fatalf("unexpected save resp: %+v", saveResp)
	}
	if len(saveResp.Config.Nodes) != 1 || saveResp.Config.Nodes[0].NodeID != "hc-static-peer" {
		t.Fatalf("expected static nodes preserved, got %+v", saveResp.Config.Nodes)
	}

	// 3. Reload YAML file and confirm cluster settings survived atomically without poisoning public_url.
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if !reloaded.Cluster.Enabled || reloaded.Cluster.ClusterID != "hc-prod-1" || reloaded.Cluster.NodeID != "hc-node-a" {
		t.Fatalf("unexpected reloaded cluster config: %+v", reloaded.Cluster)
	}
	if reloaded.Cluster.ClusterSecret != saveResp.GeneratedSecret {
		t.Fatalf("secret mismatch after reload")
	}
	if reloaded.Cluster.PublicURL != "" {
		t.Fatalf("expected blank public_url to stay empty in YAML, got %q", reloaded.Cluster.PublicURL)
	}
	if len(reloaded.Cluster.Nodes) != 1 || reloaded.Cluster.Nodes[0].NodeID != "hc-static-peer" {
		t.Fatalf("static nodes lost in YAML: %+v", reloaded.Cluster.Nodes)
	}

	// 4. Subsequent save omitting cluster_secret preserves existing secret.
	savePayload["generate_secret"] = false
	savePayload["node_name"] = "HC Node A"
	savePayload["advertise_url"] = "http://localhost:9398"
	savePayload["public_url"] = "https://hc1.example.com"
	bodyBytes2, _ := json.Marshal(savePayload)
	saveReq2 := httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(bodyBytes2))
	saveRec2 := httptest.NewRecorder()
	mux.ServeHTTP(saveRec2, saveReq2)
	if saveRec2.Code != http.StatusOK {
		t.Fatalf("second save expected 200, got %d: %s", saveRec2.Code, saveRec2.Body.String())
	}
	reloaded2, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after second save: %v", err)
	}
	if reloaded2.Cluster.ClusterSecret != saveResp.GeneratedSecret {
		t.Fatalf("existing secret must be preserved when omitted on update")
	}

	// 5. GET config must mask secrets and never leak cluster_secret.
	getReq := httptest.NewRequest(http.MethodGet, "/api/admin/cluster/config", nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get config expected 200, got %d", getRec.Code)
	}
	if bytes.Contains(getRec.Body.Bytes(), []byte(saveResp.GeneratedSecret)) {
		t.Fatalf("GET /api/admin/cluster/config leaked raw cluster_secret!")
	}

	// 6. Export Join Bundle includes cluster_id, secret, domains, and filters loopback seed when routable URL exists.
	jbReq := httptest.NewRequest(http.MethodPost, "/api/admin/cluster/join-bundle", nil)
	jbRec := httptest.NewRecorder()
	mux.ServeHTTP(jbRec, jbReq)
	if jbRec.Code != http.StatusOK {
		t.Fatalf("join-bundle expected 200, got %d: %s", jbRec.Code, jbRec.Body.String())
	}
	var jbResp struct {
		OK     bool                       `json:"ok"`
		Bundle HubCenterClusterJoinBundle `json:"bundle"`
	}
	if err := json.Unmarshal(jbRec.Body.Bytes(), &jbResp); err != nil {
		t.Fatalf("decode join bundle: %v", err)
	}
	if !jbResp.OK || jbResp.Bundle.ClusterID != "hc-prod-1" || jbResp.Bundle.ClusterSecret != saveResp.GeneratedSecret {
		t.Fatalf("unexpected join bundle: %+v", jbResp)
	}
	if len(jbResp.Bundle.SeedURLs) != 1 || jbResp.Bundle.SeedURLs[0] != "https://hc1.example.com" {
		t.Fatalf("expected loopback seed filtered out, got %+v", jbResp.Bundle.SeedURLs)
	}

	// 7. Malformed seed URL without http(s) scheme is rejected with 400.
	badPayload := map[string]any{
		"enabled":    true,
		"cluster_id": "hc-prod-1",
		"node_id":    "hc-node-a",
		"seed_urls":  []string{"hc0.internal:9398"},
	}
	badBody, _ := json.Marshal(badPayload)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/api/admin/cluster/config", bytes.NewReader(badBody)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for scheme-less seed_url, got %d (%s)", badRec.Code, badRec.Body.String())
	}

	// 8. IPv6 listen host produces valid bracketed URL and falls back to PublicBaseURL when loopback.
	cfgV6 := &config.Config{}
	cfgV6.Server.ListenHost = "fd00::1"
	cfgV6.Server.ListenPort = 9398
	hV6 := NewClusterAdminHandlers(cfgV6, cfgPath, nil)
	if _, adv := hV6.suggestedURLs(); adv != "http://[fd00::1]:9398" {
		t.Fatalf("expected bracketed IPv6 suggested advertiseURL http://[fd00::1]:9398, got %q", adv)
	}
	cfgV6Loop := &config.Config{}
	cfgV6Loop.Server.ListenHost = "::1"
	cfgV6Loop.Server.ListenPort = 9398
	cfgV6Loop.Server.PublicBaseURL = "https://hc.example.com"
	hV6Loop := NewClusterAdminHandlers(cfgV6Loop, cfgPath, nil)
	if _, adv := hV6Loop.suggestedURLs(); adv != "https://hc.example.com" {
		t.Fatalf("expected IPv6 loopback advertiseURL to prefer PublicBaseURL, got %q", adv)
	}
}
