package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/hub/internal/center"
	"github.com/RapidAI/CodeClaw/hub/internal/clusterbridge"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
)

// ClusterAdminHandlers serves global-admin cluster configuration, onboarding
// join-bundle generation, live Seed-Join, status inspection, and graceful drain.
// All endpoints stay available even when cluster.enabled is false so operators
// can configure and join a brand-new Hub machine directly from the admin UI.
type ClusterAdminHandlers struct {
	mu         sync.RWMutex
	saveMu     sync.Mutex
	restarting atomic.Bool
	cfg        *config.Config
	bootCfg    cluster.Config
	savedCfg   cluster.Config
	configPath string
	centerSvc  *center.Service
	bridge     *clusterbridge.Bridge
	onDrainWS  func()
}

func cloneClusterConfig(c cluster.Config) cluster.Config {
	out := c
	if c.PublicDomains != nil {
		out.PublicDomains = append([]string(nil), c.PublicDomains...)
	}
	if c.SeedURLs != nil {
		out.SeedURLs = append([]string(nil), c.SeedURLs...)
	}
	if c.Nodes != nil {
		out.Nodes = append([]cluster.NodeConfig(nil), c.Nodes...)
	}
	return out
}

// NewClusterAdminHandlers constructs the Hub cluster admin handler group.
func NewClusterAdminHandlers(
	cfg *config.Config,
	configPath string,
	centerSvc *center.Service,
	bridge *clusterbridge.Bridge,
	onDrainWS func(),
) *ClusterAdminHandlers {
	var initial cluster.Config
	if cfg != nil {
		initial = cloneClusterConfig(cfg.Cluster)
	}
	return &ClusterAdminHandlers{
		cfg:        cfg,
		bootCfg:    cloneClusterConfig(initial),
		savedCfg:   cloneClusterConfig(initial),
		configPath: strings.TrimSpace(configPath),
		centerSvc:  centerSvc,
		bridge:     bridge,
		onDrainWS:  onDrainWS,
	}
}

// MountRoutes registers /api/admin/cluster/* endpoints under wrapGlobalAdmin.
func (h *ClusterAdminHandlers) MountRoutes(mux *http.ServeMux, wrapGlobalAdmin func(http.HandlerFunc) http.HandlerFunc) {
	if h == nil || mux == nil {
		return
	}
	wrap := func(fn http.HandlerFunc) http.HandlerFunc {
		if wrapGlobalAdmin != nil {
			return wrapGlobalAdmin(fn)
		}
		return fn
	}
	mux.HandleFunc("GET /api/admin/cluster/config", wrap(h.HandleGetConfig))
	mux.HandleFunc("POST /api/admin/cluster/config", wrap(h.HandleUpdateConfig))
	mux.HandleFunc("POST /api/admin/cluster/join-bundle", wrap(h.HandleJoinBundle))
	mux.HandleFunc("POST /api/admin/cluster/join", wrap(h.HandleLiveJoin))
	mux.HandleFunc("GET /api/admin/cluster/status", wrap(h.HandleStatus))
	mux.HandleFunc("POST /api/admin/cluster/drain", wrap(h.HandleDrain))
}

type clusterConfigView struct {
	Enabled                    bool                 `json:"enabled"`
	ClusterID                  string               `json:"cluster_id"`
	ShardID                    string               `json:"shard_id"`
	NodeID                     string               `json:"node_id"`
	NodeName                   string               `json:"node_name"`
	Role                       string               `json:"role"`
	SelfFQDN                   string               `json:"self_fqdn"`
	AdvertiseURL               string               `json:"advertise_url"`
	PublicURL                  string               `json:"public_url"`
	CanonicalPublicURL         string               `json:"canonical_public_url"`
	PublicDomains              []string             `json:"public_domains"`
	MaxConnections             int                  `json:"max_connections"`
	SeedURLs                   []string             `json:"seed_urls"`
	WitnessURL                 string               `json:"witness_url"`
	WitnessAuthTokenConfigured bool                 `json:"witness_auth_token_configured"`
	ClusterSecretConfigured    bool                 `json:"cluster_secret_configured"`
	PrevSecretConfigured       bool                 `json:"prev_cluster_secret_configured"`
	Nodes                      []cluster.NodeConfig `json:"nodes"`
	PullIntervalMs             int64                `json:"pull_interval_ms"`
	PullBatchSize              int                  `json:"pull_batch_size"`
	LeaseTTLMs                 int64                `json:"lease_ttl_ms"`
	ReplicationFactor          int                  `json:"replication_factor"`
}

type clusterConfigUpdateRequest struct {
	Enabled                bool                 `json:"enabled"`
	ClusterID              string               `json:"cluster_id"`
	ShardID                string               `json:"shard_id"`
	NodeID                 string               `json:"node_id"`
	NodeName               string               `json:"node_name"`
	Role                   string               `json:"role"`
	SelfFQDN               string               `json:"self_fqdn"`
	AdvertiseURL           string               `json:"advertise_url"`
	PublicURL              string               `json:"public_url"`
	CanonicalPublicURL     string               `json:"canonical_public_url"`
	PublicDomains          []string             `json:"public_domains"`
	MaxConnections         int                  `json:"max_connections"`
	SeedURLs               []string             `json:"seed_urls"`
	ClusterSecret          string               `json:"cluster_secret"`
	PrevClusterSecret      string               `json:"prev_cluster_secret"`
	ClearPrevClusterSecret bool                 `json:"clear_prev_cluster_secret"`
	GenerateSecret         bool                 `json:"generate_secret"`
	WitnessURL             string               `json:"witness_url"`
	WitnessAuthToken       string               `json:"witness_auth_token"`
	ClearWitnessAuthToken  bool                  `json:"clear_witness_auth_token"`
	Nodes                  *[]cluster.NodeConfig `json:"nodes"`
	PullIntervalMs         int64                 `json:"pull_interval_ms"`
	PullBatchSize          int                  `json:"pull_batch_size"`
	LeaseTTLMs             int64                `json:"lease_ttl_ms"`
	ReplicationFactor      int                  `json:"replication_factor"`
	Restart                bool                 `json:"restart"`
}

// ClusterJoinBundle is the copy-paste onboarding payload generated by an existing
// cluster node so a brand-new machine can join the cluster in one click.
type ClusterJoinBundle struct {
	Version            int      `json:"version"`
	ClusterID          string   `json:"cluster_id"`
	ClusterSecret      string   `json:"cluster_secret"`
	SeedURLs           []string `json:"seed_urls"`
	CanonicalPublicURL string   `json:"canonical_public_url,omitempty"`
	PublicDomains      []string `json:"public_domains,omitempty"`
	WitnessURL         string   `json:"witness_url,omitempty"`
	WitnessAuthToken   string   `json:"witness_auth_token,omitempty"`
	DefaultShardID     string   `json:"default_shard_id,omitempty"`
}

func buildClusterConfigView(c cluster.Config) clusterConfigView {
	domains := append([]string(nil), c.PublicDomains...)
	if domains == nil {
		domains = []string{}
	}
	seeds := append([]string(nil), c.SeedURLs...)
	if seeds == nil {
		seeds = []string{}
	}
	nodes := append([]cluster.NodeConfig(nil), c.Nodes...)
	if nodes == nil {
		nodes = []cluster.NodeConfig{}
	}
	return clusterConfigView{
		Enabled:                    c.Enabled,
		ClusterID:                  c.ClusterID,
		ShardID:                    c.ShardID,
		NodeID:                     c.NodeID,
		NodeName:                   c.NodeName,
		Role:                       c.Role,
		SelfFQDN:                   c.SelfFQDN,
		AdvertiseURL:               c.AdvertiseURL,
		PublicURL:                  c.PublicURL,
		CanonicalPublicURL:         c.CanonicalPublicURL,
		PublicDomains:              domains,
		MaxConnections:             c.MaxConnections,
		SeedURLs:                   seeds,
		WitnessURL:                 c.Lease.WitnessURL,
		WitnessAuthTokenConfigured: strings.TrimSpace(c.Lease.WitnessAuthToken) != "",
		ClusterSecretConfigured:    strings.TrimSpace(c.ClusterSecret) != "",
		PrevSecretConfigured:       strings.TrimSpace(c.PrevClusterSecret) != "",
		Nodes:                      nodes,
		PullIntervalMs:             c.Sync.PullIntervalMs,
		PullBatchSize:              c.Sync.PullBatchSize,
		LeaseTTLMs:                 c.Lease.TTLMs,
		ReplicationFactor:          c.Blob.ReplicationFactor,
	}
}

func (h *ClusterAdminHandlers) suggestedURLs(ctx context.Context) (publicURL, advertiseURL string) {
	if h.centerSvc != nil {
		publicURL = strings.TrimRight(strings.TrimSpace(h.centerSvc.GetPublicBaseURL(ctx)), "/")
	}
	h.mu.RLock()
	cfg := h.cfg
	h.mu.RUnlock()
	if cfg != nil {
		if publicURL == "" {
			publicURL = strings.TrimRight(strings.TrimSpace(cfg.Server.PublicBaseURL), "/")
		}
		if advertiseURL == "" {
			scheme := "http"
			if cfg.TLS.Enabled {
				scheme = "https"
			}
			host := strings.TrimSpace(cfg.Server.ListenHost)
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			port := cfg.Server.ListenPort
			if port <= 0 {
				port = 9388
			}
			advertiseURL = scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	if publicURL != "" && (advertiseURL == "" || isLoopbackSeedURL(advertiseURL)) {
		advertiseURL = publicURL
	}
	return publicURL, advertiseURL
}

func (h *ClusterAdminHandlers) isRestartPendingLocked(runtimeEnabled bool) bool {
	if h.savedCfg.Enabled != runtimeEnabled {
		return true
	}
	return !reflect.DeepEqual(h.savedCfg, h.bootCfg)
}

func isLoopbackSeedURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "0.0.0.0"
}

func preferNonLoopbackSeeds(seeds []string) []string {
	if len(seeds) <= 1 {
		return seeds
	}
	nonLoopback := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if !isLoopbackSeedURL(s) {
			nonLoopback = append(nonLoopback, s)
		}
	}
	if len(nonLoopback) > 0 {
		return nonLoopback
	}
	return seeds
}

func (h *ClusterAdminHandlers) HandleGetConfig(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	c := cloneClusterConfig(h.savedCfg)
	cfgPath := h.configPath
	runtimeEnabled := h.bridge != nil && h.bridge.Engine() != nil
	restartPending := h.isRestartPendingLocked(runtimeEnabled)
	h.mu.RUnlock()

	pubSuggest, advSuggest := h.suggestedURLs(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                      true,
		"runtime_enabled":         runtimeEnabled,
		"restart_pending":         restartPending,
		"config_path":             cfgPath,
		"suggested_public_url":    pubSuggest,
		"suggested_advertise_url": advSuggest,
		"config":                  buildClusterConfigView(c),
	})
}

func cleanStringList(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimRight(strings.TrimSpace(raw), "/")
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func randomClusterSecretHex() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (h *ClusterAdminHandlers) resolveWritableConfigPath() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.configPath != "" {
		return h.configPath, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot determine executable path for config.yaml: %w", err)
	}
	h.configPath = filepath.Join(filepath.Dir(exe), "config.yaml")
	return h.configPath, nil
}

func (h *ClusterAdminHandlers) HandleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var req clusterConfigUpdateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid cluster config JSON: "+err.Error())
		return
	}

	h.saveMu.Lock()
	defer h.saveMu.Unlock()

	h.mu.RLock()
	prev := cloneClusterConfig(h.savedCfg)
	runtimeEnabled := h.bridge != nil && h.bridge.Engine() != nil
	h.mu.RUnlock()

	next := cloneClusterConfig(prev)
	next.Enabled = req.Enabled
	next.ClusterID = strings.TrimSpace(req.ClusterID)
	next.ShardID = strings.TrimSpace(req.ShardID)
	next.NodeID = strings.TrimSpace(req.NodeID)
	next.NodeName = strings.TrimSpace(req.NodeName)
	next.Role = strings.ToLower(strings.TrimSpace(req.Role))
	next.SelfFQDN = strings.ToLower(strings.TrimSpace(req.SelfFQDN))
	next.AdvertiseURL = strings.TrimRight(strings.TrimSpace(req.AdvertiseURL), "/")
	next.PublicURL = strings.TrimRight(strings.TrimSpace(req.PublicURL), "/")
	next.CanonicalPublicURL = strings.TrimRight(strings.TrimSpace(req.CanonicalPublicURL), "/")
	next.PublicDomains = cleanStringList(req.PublicDomains)
	next.SeedURLs = cleanStringList(req.SeedURLs)
	if req.Nodes != nil {
		cleanedNodes := make([]cluster.NodeConfig, 0, len(*req.Nodes))
		for _, n := range *req.Nodes {
			n.NodeID = strings.TrimSpace(n.NodeID)
			n.NodeName = strings.TrimSpace(n.NodeName)
			n.ShardID = strings.TrimSpace(n.ShardID)
			n.FQDN = strings.ToLower(strings.TrimSpace(n.FQDN))
			n.AdvertiseURL = strings.TrimRight(strings.TrimSpace(n.AdvertiseURL), "/")
			n.PublicURL = strings.TrimRight(strings.TrimSpace(n.PublicURL), "/")
			n.Role = strings.ToLower(strings.TrimSpace(n.Role))
			cleanedNodes = append(cleanedNodes, n)
		}
		next.Nodes = cleanedNodes
	}
	if req.MaxConnections > 0 {
		next.MaxConnections = req.MaxConnections
	}
	if req.PullIntervalMs > 0 {
		next.Sync.PullIntervalMs = req.PullIntervalMs
	}
	if req.PullBatchSize > 0 {
		next.Sync.PullBatchSize = req.PullBatchSize
	}
	if req.LeaseTTLMs > 0 {
		next.Lease.TTLMs = req.LeaseTTLMs
	}
	if req.ReplicationFactor > 0 {
		next.Blob.ReplicationFactor = req.ReplicationFactor
	}

	next.Lease.WitnessURL = strings.TrimRight(strings.TrimSpace(req.WitnessURL), "/")
	if req.ClearWitnessAuthToken {
		next.Lease.WitnessAuthToken = ""
	} else if tok := strings.TrimSpace(req.WitnessAuthToken); tok != "" {
		next.Lease.WitnessAuthToken = tok
	}

	generatedSecret := ""
	if sec := strings.TrimSpace(req.ClusterSecret); sec != "" {
		next.ClusterSecret = sec
	} else if req.GenerateSecret && strings.TrimSpace(next.ClusterSecret) == "" {
		gen, err := randomClusterSecretHex()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SECRET_GEN_FAILED", err.Error())
			return
		}
		next.ClusterSecret = gen
		generatedSecret = gen
	}
	if req.ClearPrevClusterSecret {
		next.PrevClusterSecret = ""
	} else if prevSec := strings.TrimSpace(req.PrevClusterSecret); prevSec != "" {
		next.PrevClusterSecret = prevSec
	}

	if next.Enabled {
		if next.ClusterID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CLUSTER_CONFIG", "cluster_id is required when cluster is enabled")
			return
		}
		if next.NodeID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CLUSTER_CONFIG", "node_id is required when cluster is enabled")
			return
		}
		if strings.TrimSpace(next.ClusterSecret) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CLUSTER_CONFIG", "cluster_secret is required when cluster is enabled")
			return
		}
	}
	if err := validateClusterURLFields(next); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_CLUSTER_CONFIG", err.Error())
		return
	}
	// Validate on a copy so Normalize()'s runtime fallbacks (such as filling
	// PublicURL = AdvertiseURL) do not overwrite explicit empty values on disk.
	validated := cloneClusterConfig(next)
	if err := validated.Normalize(); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_CLUSTER_CONFIG", err.Error())
		return
	}

	cfgPath, err := h.resolveWritableConfigPath()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NO_CONFIG_PATH", err.Error())
		return
	}
	if err := config.SaveClusterConfig(cfgPath, next); err != nil {
		writeError(w, http.StatusInternalServerError, "CLUSTER_CONFIG_SAVE_FAILED", err.Error())
		return
	}

	h.mu.Lock()
	h.savedCfg = cloneClusterConfig(next)
	restartPending := h.isRestartPendingLocked(runtimeEnabled)
	br := h.bridge
	onDrain := h.onDrainWS
	h.mu.Unlock()

	willRestart := false
	if req.Restart {
		willRestart = h.restarting.CompareAndSwap(false, true)
	}

	resp := map[string]any{
		"ok":               true,
		"config_path":      cfgPath,
		"runtime_enabled":  runtimeEnabled,
		"restart_pending":  restartPending,
		"restart_required": restartPending,
		"restarting":       req.Restart,
		"config":           buildClusterConfigView(next),
	}
	if generatedSecret != "" {
		resp["generated_secret"] = generatedSecret
	}
	writeJSON(w, http.StatusOK, resp)
	if willRestart {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go func() {
			time.Sleep(800 * time.Millisecond)
			if br != nil {
				if eng := br.Engine(); eng != nil {
					drainCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
					_ = eng.Drain(drainCtx, onDrain)
					cancel()
				}
				br.Stop()
			}
			log.Printf("[cluster] cluster config updated via admin UI, restarting Hub process...")
			execSelf()
		}()
	}
}

func validateHTTPURLField(field, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%s must be a valid http:// or https:// URL (got %q)", field, raw)
	}
	return nil
}

func validateClusterURLFields(c cluster.Config) error {
	if err := validateHTTPURLField("advertise_url", c.AdvertiseURL); err != nil {
		return err
	}
	if err := validateHTTPURLField("public_url", c.PublicURL); err != nil {
		return err
	}
	if err := validateHTTPURLField("canonical_public_url", c.CanonicalPublicURL); err != nil {
		return err
	}
	if err := validateHTTPURLField("witness_url", c.Lease.WitnessURL); err != nil {
		return err
	}
	for i, s := range c.SeedURLs {
		if err := validateHTTPURLField(fmt.Sprintf("seed_urls[%d]", i), s); err != nil {
			return err
		}
	}
	for i, n := range c.Nodes {
		if err := validateHTTPURLField(fmt.Sprintf("nodes[%d].advertise_url", i), n.AdvertiseURL); err != nil {
			return err
		}
		if err := validateHTTPURLField(fmt.Sprintf("nodes[%d].public_url", i), n.PublicURL); err != nil {
			return err
		}
	}
	return nil
}

func (h *ClusterAdminHandlers) HandleJoinBundle(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	c := cloneClusterConfig(h.savedCfg)
	br := h.bridge
	h.mu.RUnlock()

	if strings.TrimSpace(c.ClusterID) == "" || strings.TrimSpace(c.ClusterSecret) == "" {
		writeError(w, http.StatusBadRequest, "CLUSTER_NOT_CONFIGURED", "Configure cluster_id and cluster_secret before exporting a join bundle")
		return
	}

	seeds := make([]string, 0, 4)
	addSeed := func(raw string) {
		u := strings.TrimRight(strings.TrimSpace(raw), "/")
		if u == "" {
			return
		}
		for _, cur := range seeds {
			if cur == u {
				return
			}
		}
		seeds = append(seeds, u)
	}
	addSeed(c.AdvertiseURL)
	addSeed(c.PublicURL)
	if br != nil && br.Engine() != nil {
		if nodes, err := br.Engine().Membership().ListNodes(r.Context(), c.ClusterID); err == nil {
			for _, n := range nodes {
				if n.Enabled && !n.Draining {
					addSeed(n.AdvertiseURL)
				}
			}
		}
	}
	if len(seeds) == 0 {
		pub, adv := h.suggestedURLs(r.Context())
		addSeed(adv)
		addSeed(pub)
	}
	seeds = preferNonLoopbackSeeds(seeds)

	domains := cleanStringList(c.PublicDomains)
	if br != nil {
		if liveDomains := br.ClusterDomainsForRegistration(r.Context()); len(liveDomains) > 0 {
			domains = cleanStringList(append(domains, liveDomains...))
		}
	}
	defaultShard := strings.TrimSpace(c.ShardID)
	if defaultShard == "" {
		defaultShard = "shard-0"
	}

	bundle := ClusterJoinBundle{
		Version:            1,
		ClusterID:          strings.TrimSpace(c.ClusterID),
		ClusterSecret:      strings.TrimSpace(c.ClusterSecret),
		SeedURLs:           seeds,
		CanonicalPublicURL: strings.TrimRight(strings.TrimSpace(c.CanonicalPublicURL), "/"),
		PublicDomains:      domains,
		WitnessURL:         strings.TrimRight(strings.TrimSpace(c.Lease.WitnessURL), "/"),
		WitnessAuthToken:   strings.TrimSpace(c.Lease.WitnessAuthToken),
		DefaultShardID:     defaultShard,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"bundle": bundle,
	})
}

func (h *ClusterAdminHandlers) HandleLiveJoin(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	br := h.bridge
	savedSeeds := append([]string(nil), h.savedCfg.SeedURLs...)
	h.mu.RUnlock()

	if br == nil || br.Engine() == nil {
		writeError(w, http.StatusConflict, "CLUSTER_NOT_RUNNING", "Cluster engine is not running yet; save cluster configuration and restart Hub to join")
		return
	}
	var req struct {
		SeedURL string `json:"seed_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid join request")
		return
	}
	seedURL := strings.TrimRight(strings.TrimSpace(req.SeedURL), "/")
	if seedURL == "" {
		for _, s := range savedSeeds {
			if candidate := strings.TrimRight(strings.TrimSpace(s), "/"); candidate != "" {
				seedURL = candidate
				break
			}
		}
	}
	if seedURL == "" {
		for _, s := range br.Engine().Config().SeedURLs {
			if candidate := strings.TrimRight(strings.TrimSpace(s), "/"); candidate != "" {
				seedURL = candidate
				break
			}
		}
	}
	if seedURL == "" {
		writeError(w, http.StatusBadRequest, "SEED_URL_REQUIRED", "seed_url is required")
		return
	}
	if err := validateHTTPURLField("seed_url", seedURL); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_SEED_URL", err.Error())
		return
	}

	joinCtx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	nodes, err := br.Engine().JoinViaSeed(joinCtx, seedURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "JOIN_FAILED", err.Error())
		return
	}
	if nodes == nil {
		nodes = []coord.NodeRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"state": br.Engine().Lifecycle().State(),
		"nodes": nodes,
	})
}

func (h *ClusterAdminHandlers) HandleStatus(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	br := h.bridge
	c := cloneClusterConfig(h.savedCfg)
	h.mu.RUnlock()

	if br != nil && br.Engine() != nil {
		writeJSON(w, http.StatusOK, br.Engine().AdminStatusView(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":            false,
		"configured_enabled": c.Enabled,
		"cluster_id":         c.ClusterID,
		"shard_id":           c.ShardID,
		"node_id":            c.NodeID,
		"role":               c.Role,
		"state":              "disabled",
		"routable":           true,
		"quality_score":      100,
		"active_conns":       0,
		"held_leases":        []any{},
		"nodes":              []any{},
		"peer_circuits":      map[string]string{},
		"generated_at":       time.Now().UTC(),
	})
}

func (h *ClusterAdminHandlers) HandleDrain(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	br := h.bridge
	onDrain := h.onDrainWS
	h.mu.RUnlock()

	if br == nil || br.Engine() == nil {
		writeError(w, http.StatusConflict, "CLUSTER_NOT_RUNNING", "Cluster engine is not enabled on this node")
		return
	}
	if err := br.Engine().Drain(r.Context(), onDrain); err != nil {
		writeError(w, http.StatusInternalServerError, "DRAIN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"state": br.Engine().Lifecycle().State(),
	})
}
