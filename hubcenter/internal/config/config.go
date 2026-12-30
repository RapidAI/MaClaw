package config

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/dbmaint"
)

type Config struct {
	ConfigPath string `yaml:"-"`

	Server struct {
		ListenHost    string `yaml:"listen_host"`
		ListenPort    int    `yaml:"listen_port"`
		PublicBaseURL string `yaml:"public_base_url"`
	} `yaml:"server"`

	HA HAConfig `yaml:"ha"`

	// Cluster configures the unified corelib/cluster capability base shared with Hub.
	Cluster cluster.Config `yaml:"cluster"`

	Database struct {
		Driver                  string `yaml:"driver"`
		DSN                     string `yaml:"dsn"`
		WAL                     bool   `yaml:"wal"`
		BusyTimeoutMS           int    `yaml:"busy_timeout_ms"`
		MaxReadOpenConns        int    `yaml:"max_read_open_conns"`
		MaxReadIdleConns        int    `yaml:"max_read_idle_conns"`
		ReportReadOpenConns     int    `yaml:"report_read_open_conns"`
		ReportReadIdleConns     int    `yaml:"report_read_idle_conns"`
		MaxWriteOpenConns       int    `yaml:"max_write_open_conns"`
		MaxWriteIdleConns       int    `yaml:"max_write_idle_conns"`
		BatchFlushMS            int    `yaml:"batch_flush_ms"`
		BatchMaxSize            int    `yaml:"batch_max_size"`
		BatchQueueSize          int    `yaml:"batch_queue_size"`
		CacheSizeKB             int    `yaml:"cache_size_kb"`
		MmapSizeBytes           int64  `yaml:"mmap_size_bytes"`
		CheckpointIntervalSec   int    `yaml:"checkpoint_interval_sec"`
		CheckpointTruncateEvery int    `yaml:"checkpoint_truncate_every"`
		CoalesceFlushMS         int    `yaml:"coalesce_flush_ms"`
		CoalesceMaxBatch        int    `yaml:"coalesce_max_batch"`
		AutoVacuum              string `yaml:"auto_vacuum"`
		// Maintenance is the built-in replacement for an external VACUUM timer.
		Maintenance DatabaseMaintenanceConfig `yaml:"maintenance"`
	} `yaml:"database"`

	Mail struct {
		Enabled    bool   `yaml:"enabled"`
		Provider   string `yaml:"provider"`
		SMTPHost   string `yaml:"smtp_host"`
		SMTPPort   int    `yaml:"smtp_port"`
		Encryption string `yaml:"smtp_encryption"`
		Username   string `yaml:"smtp_username"`
		Password   string `yaml:"smtp_password"`
		FromName   string `yaml:"from_name"`
		FromEmail  string `yaml:"from_email"`
	} `yaml:"mail"`

	Logging struct {
		Level string `yaml:"level"`
		Dir   string `yaml:"dir"`
	} `yaml:"logging"`

	// Runtime bounds process memory. SoftMemoryLimitMB is applied with
	// debug.SetMemoryLimit (the same mechanism as GOMEMLIMIT). Zero uses
	// the default. Negative disables the limit.
	Runtime struct {
		SoftMemoryLimitMB int `yaml:"soft_memory_limit_mb"`
	} `yaml:"runtime"`
}

// DatabaseMaintenanceConfig controls automatic SQLite maintenance.
// The window is process-local time. Set enabled to false to keep the
// manual maintenance commands and skip incremental vacuum, conversion,
// and the periodic size log.
type DatabaseMaintenanceConfig struct {
	Enabled                bool   `yaml:"enabled"`
	IncrementalVacuumPages int    `yaml:"incremental_vacuum_pages"`
	WindowStart            string `yaml:"window_start"`
	WindowEnd              string `yaml:"window_end"`
	FreeHeadroomBytes      int64  `yaml:"free_headroom_bytes"`
	MetricsIntervalMinutes int    `yaml:"metrics_interval_minutes"`
	WarnPendingOps         int64  `yaml:"warn_pending_ops"`
	WarnDBBytes            int64  `yaml:"warn_db_bytes"`
}

type HAPeerConfig struct {
	NodeID       string `yaml:"node_id"`
	Name         string `yaml:"name"`
	BaseURL      string `yaml:"base_url"`
	PublicURL    string `yaml:"public_url,omitempty"`
	PublicKeyPEM string `yaml:"public_key"`
	Enabled      bool   `yaml:"enabled"`
}

type HANodeConfig struct {
	FQDN         string `yaml:"fqdn"`
	NodeID       string `yaml:"node_id"`
	NodeName     string `yaml:"node_name"`
	AdvertiseURL string `yaml:"advertise_url"`
	PublicURL    string `yaml:"public_url,omitempty"`
	PublicKeyPEM string `yaml:"public_key"`
	Enabled      bool   `yaml:"enabled"`
}

// ClientFacingURL returns the URL that should be exposed to external clients.
// It prefers PublicURL (HTTPS domain) over AdvertiseURL (internal HTTP IP).
func (n HANodeConfig) ClientFacingURL() string {
	if u := strings.TrimSpace(n.PublicURL); u != "" {
		return u
	}
	return n.AdvertiseURL
}

type HAConfig struct {
	Enabled                         bool    `yaml:"enabled"`
	SelfFQDN                        string  `yaml:"self_fqdn"`
	PrivateKeyPath                  string  `yaml:"private_key_path"`
	NodeID                          string  `yaml:"node_id"`
	NodeName                        string  `yaml:"node_name"`
	AdvertiseURL                    string  `yaml:"advertise_url"`
	ClusterSecret                   string  `yaml:"cluster_secret"`
	SyncIntervalSeconds             int     `yaml:"sync_interval_seconds"`
	PushDebounceSeconds             int     `yaml:"push_debounce_seconds"`
	PullBatchSize                   int     `yaml:"pull_batch_size"`
	HeartbeatSyncMinIntervalSeconds int     `yaml:"heartbeat_sync_min_interval_seconds"`
	HistoryRetentionDays            float64 `yaml:"history_retention_days"`
	HistoryMaxRetainedOps           int     `yaml:"history_max_retained_ops"`
	HistoryPruneIntervalMinutes     int     `yaml:"history_prune_interval_minutes"`
	HistoryPruneBatchSize           int     `yaml:"history_prune_batch_size"`
	// HistoryPeerLagGraceMinutes is how long a protocol-2 peer may stay
	// silent before it stops pinning the op log. It can catch up from
	// snapshot heads. Protocol-1 peers always pin. Zero uses the default.
	HistoryPeerLagGraceMinutes int            `yaml:"history_peer_lag_grace_minutes"`
	Nodes                      []HANodeConfig `yaml:"nodes"`
	Peers                      []HAPeerConfig `yaml:"peers"`
}

func Default() *Config {
	cfg := &Config{}
	cfg.Server.ListenHost = "0.0.0.0"
	cfg.Server.ListenPort = 9388
	cfg.Server.PublicBaseURL = "http://127.0.0.1:9388"
	cfg.HA.SyncIntervalSeconds = 15
	cfg.HA.PushDebounceSeconds = 3
	cfg.HA.PullBatchSize = 200
	cfg.HA.HeartbeatSyncMinIntervalSeconds = 600
	cfg.HA.HistoryRetentionDays = 0.5
	// Ack-based pruning deletes ops every peer has applied, then keeps this
	// many newest ops as a rewind window. 4000 is about twenty pull batches
	// and is small enough that an 8GB host is not stuck holding a multi-GB
	// op log of already-replicated entity heads.
	cfg.HA.HistoryMaxRetainedOps = 4000
	cfg.HA.HistoryPruneIntervalMinutes = 10
	// Each DELETE is capped at 2000 rows in the store so a larger configured
	// batch still releases the writer lock between statements.
	cfg.HA.HistoryPruneBatchSize = 1000
	cfg.HA.HistoryPeerLagGraceMinutes = 360
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = "./data/MaClaw-hubcenter.db"
	cfg.Database.WAL = true
	cfg.Database.BusyTimeoutMS = 10000
	cfg.Database.MaxReadOpenConns = 8
	cfg.Database.MaxReadIdleConns = 4
	cfg.Database.ReportReadOpenConns = 2
	cfg.Database.ReportReadIdleConns = 1
	// 1 is not just a default: Validate rejects any other value. The token
	// bank's deferred-BeginTx money paths need a single serialized writer
	// (F3, see the Validate comment).
	cfg.Database.MaxWriteOpenConns = 1
	cfg.Database.MaxWriteIdleConns = 1
	cfg.Database.BatchFlushMS = 100
	cfg.Database.BatchMaxSize = 128
	cfg.Database.BatchQueueSize = 4096
	// cache_size is per connection. 8MiB * (readers + writer) stays well
	// under the soft memory limit on an 8GB host. mmap is capped at 64MiB
	// so startup does not map a multi-GB database into the process.
	cfg.Database.CacheSizeKB = 8192
	cfg.Database.MmapSizeBytes = 64 << 20
	cfg.Database.CheckpointIntervalSec = 60
	cfg.Database.CheckpointTruncateEvery = 10
	cfg.Database.CoalesceFlushMS = 5000
	cfg.Database.CoalesceMaxBatch = 512
	// Incremental auto-vacuum lets prune batches and the background
	// checkpointer hand freed pages back to the OS without an exclusive lock.
	// Takes effect immediately on an empty database. A legacy file with
	// auto_vacuum=NONE is converted by one VACUUM during the maintenance
	// window (see DatabaseMaintenanceConfig). Offline `maintenance vacuum`
	// still does the same rebuild on demand.
	cfg.Database.AutoVacuum = "incremental"
	cfg.Database.Maintenance.Enabled = true
	cfg.Database.Maintenance.IncrementalVacuumPages = dbmaint.DefaultIncrementalVacuumPages
	cfg.Database.Maintenance.WindowStart = dbmaint.DefaultWindowStart
	cfg.Database.Maintenance.WindowEnd = dbmaint.DefaultWindowEnd
	cfg.Database.Maintenance.FreeHeadroomBytes = dbmaint.DefaultFreeHeadroomBytes
	cfg.Database.Maintenance.MetricsIntervalMinutes = int(dbmaint.DefaultMetricsInterval / time.Minute)
	cfg.Database.Maintenance.WarnPendingOps = dbmaint.DefaultWarnPendingOps
	cfg.Database.Maintenance.WarnDBBytes = dbmaint.DefaultWarnDBBytes
	cfg.Mail.Provider = "smtp"
	cfg.Mail.FromName = "MaClaw Hub Center"
	cfg.Logging.Level = "info"
	cfg.Logging.Dir = "./data/logs"
	// 1.5GiB Go heap limit on an 8GB host: the kernel still needs RAM for
	// the page cache of the SQLite file, and the cgroup teardown of a
	// multi-GB cache is what froze the machine. Negative disables it.
	cfg.Runtime.SoftMemoryLimitMB = 1536
	return cfg
}

func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is required")
	}
	if err := normalizeDatabaseMaintenance(&c.Database.Maintenance); err != nil {
		return err
	}
	switch mode := strings.ToLower(strings.TrimSpace(c.Database.AutoVacuum)); mode {
	case "", "none", "off", "full", "incremental":
	default:
		return fmt.Errorf("database.auto_vacuum must be one of: none, full, incremental")
	}
	// F3 (docs/design/token-bank-design-zh.md §18.4): the token bank's money
	// paths use deferred BEGIN and re-read the balance inside the transaction
	// (ledgerBalance → debit). That pattern is single-node safe only while at
	// most one write transaction can be open at a time; with a wider write
	// pool, two interleaved transactions can both pass the same balance check
	// and both debit — the single-node twin of the F1 cross-node overdraw.
	// Skillmarket's money paths use BeginImmediate and would tolerate a wider
	// pool, but the token bank does not. If write throughput ever demands
	// more, migrate the token bank paths to BeginImmediate first — do not
	// widen this pool.
	if c.Database.MaxWriteOpenConns != 1 {
		return fmt.Errorf("database.max_write_open_conns must be 1 (got %d): token bank money paths require a single serialized writer; see docs/design/token-bank-design-zh.md §18.4 F3", c.Database.MaxWriteOpenConns)
	}
	if !c.HA.Enabled {
		return nil
	}
	resolved, err := ResolveHAConfig(c.HA)
	if err != nil {
		return err
	}
	c.HA = resolved
	return nil
}

func normalizeDatabaseMaintenance(cfg *DatabaseMaintenanceConfig) error {
	if cfg == nil {
		return fmt.Errorf("database.maintenance is required")
	}
	normalized, err := dbmaint.Normalize(dbmaint.Config{
		Enabled:                cfg.Enabled,
		IncrementalVacuumPages: cfg.IncrementalVacuumPages,
		WindowStart:            cfg.WindowStart,
		WindowEnd:              cfg.WindowEnd,
		FreeHeadroomBytes:      cfg.FreeHeadroomBytes,
		MetricsInterval:        time.Duration(cfg.MetricsIntervalMinutes) * time.Minute,
		WarnPendingOps:         cfg.WarnPendingOps,
		WarnDBBytes:            cfg.WarnDBBytes,
	})
	if err != nil {
		return fmt.Errorf("database.maintenance: %w", err)
	}
	cfg.Enabled = normalized.Enabled
	cfg.IncrementalVacuumPages = normalized.IncrementalVacuumPages
	cfg.WindowStart = normalized.WindowStart
	cfg.WindowEnd = normalized.WindowEnd
	cfg.FreeHeadroomBytes = normalized.FreeHeadroomBytes
	cfg.MetricsIntervalMinutes = int(normalized.MetricsInterval / time.Minute)
	cfg.WarnPendingOps = normalized.WarnPendingOps
	cfg.WarnDBBytes = normalized.WarnDBBytes
	return nil
}

func ResolveHAConfig(cfg HAConfig) (HAConfig, error) {
	resolved := normalizeResolvedHAConfig(cfg)
	if usesHANodeCatalog(resolved) {
		return resolveHANodeCatalog(resolved)
	}
	if err := validateResolvedLegacyHAConfig(resolved); err != nil {
		return HAConfig{}, err
	}
	return resolved, nil
}

func usesHANodeCatalog(cfg HAConfig) bool {
	return strings.TrimSpace(cfg.SelfFQDN) != "" || len(cfg.Nodes) > 0
}

func resolveHANodeCatalog(cfg HAConfig) (HAConfig, error) {
	selfFQDN := NormalizeHAFQDN(cfg.SelfFQDN)
	if selfFQDN == "" {
		return HAConfig{}, fmt.Errorf("ha.self_fqdn is required when ha.nodes is configured")
	}
	if len(cfg.Nodes) == 0 {
		return HAConfig{}, fmt.Errorf("ha.nodes is required when ha.self_fqdn is configured")
	}
	seenFQDNs := map[string]struct{}{}
	seenNodeIDs := map[string]struct{}{}
	seenURLs := map[string]struct{}{}
	peers := make([]HAPeerConfig, 0, len(cfg.Nodes))
	var self *HANodeConfig

	for i := range cfg.Nodes {
		node := cfg.Nodes[i]
		if !node.Enabled {
			continue
		}
		if node.FQDN == "" {
			return HAConfig{}, fmt.Errorf("ha.nodes[%d].fqdn is required for enabled node", i)
		}
		if node.NodeID == "" {
			return HAConfig{}, fmt.Errorf("ha.nodes[%d].node_id is required for enabled node %s", i, node.FQDN)
		}
		if node.AdvertiseURL == "" {
			return HAConfig{}, fmt.Errorf("ha.nodes[%d].advertise_url is required for enabled node %s", i, node.NodeID)
		}
		if !isValidHAURL(node.AdvertiseURL) {
			return HAConfig{}, fmt.Errorf("ha.nodes[%d].advertise_url is invalid for enabled node %s", i, node.NodeID)
		}
		if node.PublicURL != "" && !isValidHAURL(node.PublicURL) {
			return HAConfig{}, fmt.Errorf("ha.nodes[%d].public_url is invalid for enabled node %s", i, node.NodeID)
		}
		if _, ok := seenFQDNs[node.FQDN]; ok {
			return HAConfig{}, fmt.Errorf("duplicate ha node fqdn: %s", node.FQDN)
		}
		if _, ok := seenNodeIDs[node.NodeID]; ok {
			return HAConfig{}, fmt.Errorf("duplicate ha node node_id: %s", node.NodeID)
		}
		if _, ok := seenURLs[node.AdvertiseURL]; ok {
			return HAConfig{}, fmt.Errorf("duplicate ha node advertise_url: %s", node.AdvertiseURL)
		}
		seenFQDNs[node.FQDN] = struct{}{}
		seenNodeIDs[node.NodeID] = struct{}{}
		seenURLs[node.AdvertiseURL] = struct{}{}

		if node.FQDN == selfFQDN {
			if self != nil {
				return HAConfig{}, fmt.Errorf("ha.self_fqdn matches multiple ha.nodes entries: %s", selfFQDN)
			}
			copy := node
			self = &copy
			continue
		}
		peers = append(peers, HAPeerConfig{NodeID: node.NodeID, Name: node.NodeName, BaseURL: node.AdvertiseURL, PublicURL: node.ClientFacingURL(), PublicKeyPEM: node.PublicKeyPEM, Enabled: true})
	}

	if self == nil {
		return HAConfig{}, fmt.Errorf("ha.self_fqdn %q does not match any enabled ha.nodes entry", selfFQDN)
	}
	resolved := cfg
	resolved.SelfFQDN = selfFQDN
	resolved.NodeID = self.NodeID
	resolved.NodeName = self.NodeName
	resolved.AdvertiseURL = self.AdvertiseURL
	resolved.Peers = peers
	if err := validateResolvedLegacyHAConfig(resolved); err != nil {
		return HAConfig{}, err
	}
	return resolved, nil
}

func validateResolvedLegacyHAConfig(cfg HAConfig) error {
	nodeID := strings.TrimSpace(cfg.NodeID)
	if nodeID == "" {
		return fmt.Errorf("ha.node_id is required when ha.enabled=true")
	}
	if strings.TrimSpace(cfg.AdvertiseURL) == "" {
		return fmt.Errorf("ha.advertise_url is required when ha.enabled=true")
	}
	if !isValidHAURL(cfg.AdvertiseURL) {
		return fmt.Errorf("ha.advertise_url is invalid when ha.enabled=true")
	}
	if strings.TrimSpace(cfg.ClusterSecret) == "" {
		return fmt.Errorf("ha.cluster_secret is required when ha.enabled=true")
	}
	seenPeerIDs := map[string]struct{}{}
	seenPeerURLs := map[string]struct{}{}
	enabledPeers := 0
	for i, peer := range cfg.Peers {
		if !peer.Enabled {
			continue
		}
		enabledPeers++
		peerID := strings.TrimSpace(peer.NodeID)
		peerURL := strings.TrimSpace(peer.BaseURL)
		if peerID == "" {
			return fmt.Errorf("ha.peers[%d].node_id is required for enabled peer", i)
		}
		if peerID == nodeID {
			return fmt.Errorf("ha.peers[%d].node_id must not equal ha.node_id (%s)", i, nodeID)
		}
		if peerURL == "" {
			return fmt.Errorf("ha.peers[%d].base_url is required for enabled peer %s", i, peerID)
		}
		if !isValidHAURL(peerURL) {
			return fmt.Errorf("ha.peers[%d].base_url is invalid for enabled peer %s", i, peerID)
		}
		if publicURL := strings.TrimSpace(peer.PublicURL); publicURL != "" && !isValidHAURL(publicURL) {
			return fmt.Errorf("ha.peers[%d].public_url is invalid for enabled peer %s", i, peerID)
		}
		if _, ok := seenPeerIDs[peerID]; ok {
			return fmt.Errorf("duplicate ha peer node_id: %s", peerID)
		}
		if _, ok := seenPeerURLs[peerURL]; ok {
			return fmt.Errorf("duplicate ha peer base_url: %s", peerURL)
		}
		seenPeerIDs[peerID] = struct{}{}
		seenPeerURLs[peerURL] = struct{}{}
	}
	if enabledPeers == 0 {
		return fmt.Errorf("at least one enabled ha.peers entry is required when ha.enabled=true")
	}
	return nil
}

func normalizeResolvedHAConfig(cfg HAConfig) HAConfig {
	cfg.SelfFQDN = NormalizeHAFQDN(cfg.SelfFQDN)
	cfg.PrivateKeyPath = strings.TrimSpace(cfg.PrivateKeyPath)
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	cfg.NodeName = strings.TrimSpace(cfg.NodeName)
	cfg.AdvertiseURL = NormalizeHAURL(cfg.AdvertiseURL)
	cfg.ClusterSecret = strings.TrimSpace(cfg.ClusterSecret)

	peers := make([]HAPeerConfig, 0, len(cfg.Peers))
	for _, peer := range cfg.Peers {
		normalized := HAPeerConfig{
			NodeID:       strings.TrimSpace(peer.NodeID),
			Name:         strings.TrimSpace(peer.Name),
			BaseURL:      NormalizeHAURL(peer.BaseURL),
			PublicURL:    NormalizeHAURL(peer.PublicURL),
			PublicKeyPEM: strings.TrimSpace(peer.PublicKeyPEM),
			Enabled:      peer.Enabled,
		}
		if !normalized.Enabled && normalized.NodeID == "" && normalized.Name == "" && normalized.BaseURL == "" && normalized.PublicKeyPEM == "" {
			continue
		}
		peers = append(peers, normalized)
	}
	cfg.Peers = peers

	nodes := make([]HANodeConfig, 0, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
		normalized := HANodeConfig{
			FQDN:         NormalizeHAFQDN(node.FQDN),
			NodeID:       strings.TrimSpace(node.NodeID),
			NodeName:     strings.TrimSpace(node.NodeName),
			AdvertiseURL: NormalizeHAURL(node.AdvertiseURL),
			PublicURL:    NormalizeHAURL(node.PublicURL),
			PublicKeyPEM: strings.TrimSpace(node.PublicKeyPEM),
			Enabled:      node.Enabled || strings.TrimSpace(node.FQDN) != "" || strings.TrimSpace(node.NodeID) != "" || strings.TrimSpace(node.NodeName) != "" || strings.TrimSpace(node.AdvertiseURL) != "" || strings.TrimSpace(node.PublicKeyPEM) != "",
		}
		if !normalized.Enabled && normalized.FQDN == "" && normalized.NodeID == "" && normalized.NodeName == "" && normalized.AdvertiseURL == "" && normalized.PublicKeyPEM == "" {
			continue
		}
		nodes = append(nodes, normalized)
	}
	cfg.Nodes = nodes
	return cfg
}

func NormalizeHAURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if parsed, err := url.Parse(value); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		parsed.Host = strings.ToLower(parsed.Host)
		parsed.Fragment = ""
		return strings.TrimRight(parsed.String(), "/")
	}
	return strings.TrimRight(value, "/")
}

func isValidHAURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
}

func NormalizeHAFQDN(value string) string {
	value = strings.TrimSpace(strings.TrimRight(value, "/"))
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(value))
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		host = strings.TrimSpace(parsed.Host)
	}
	if host == "" {
		host = strings.TrimSpace(parsed.Path)
	}
	if hostOnly, _, err := net.SplitHostPort(host); err == nil {
		host = hostOnly
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}
