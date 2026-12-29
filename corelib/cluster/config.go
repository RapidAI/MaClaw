package cluster

import (
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
)

// Config is the unified cluster configuration shared by both Hub and Hub Center.
// Supports both static FQDN node catalogs and dynamic Seed-Join scaling.
type Config struct {
	Enabled            bool         `yaml:"enabled" json:"enabled"`
	ClusterID          string       `yaml:"cluster_id" json:"cluster_id"`
	SelfFQDN           string       `yaml:"self_fqdn" json:"self_fqdn"`
	NodeID             string       `yaml:"node_id" json:"node_id"`
	NodeName           string       `yaml:"node_name" json:"node_name"`
	ShardID            string       `yaml:"shard_id" json:"shard_id"`
	Role               string       `yaml:"role" json:"role"` // active | standby | gateway_edge | worker | witness
	AdvertiseURL       string       `yaml:"advertise_url" json:"advertise_url"`
	PublicURL          string       `yaml:"public_url" json:"public_url"`
	CanonicalPublicURL string       `yaml:"canonical_public_url" json:"canonical_public_url"`
	PrivateKeyPath     string       `yaml:"private_key_path" json:"private_key_path"`
	ClusterSecret      string       `yaml:"cluster_secret" json:"cluster_secret"`
	PrevClusterSecret  string       `yaml:"prev_cluster_secret" json:"prev_cluster_secret"`
	SeedURLs           []string     `yaml:"seed_urls" json:"seed_urls"`
	PublicDomains      []string     `yaml:"public_domains" json:"public_domains"`
	MaxConnections     int          `yaml:"max_connections" json:"max_connections"`
	Lease              LeaseConfig  `yaml:"lease" json:"lease"`
	Sync               SyncConfig   `yaml:"sync" json:"sync"`
	Blob               BlobConfig   `yaml:"blob" json:"blob"`
	Nodes              []NodeConfig `yaml:"nodes" json:"nodes"`
}

// LeaseConfig tunes synchronous Quorum Lease timing and optional 2-node Witness.
type LeaseConfig struct {
	TTLMs            int64  `yaml:"ttl_ms" json:"ttl_ms"`
	RenewIntervalMs  int64  `yaml:"renew_interval_ms" json:"renew_interval_ms"`
	GuardMs          int64  `yaml:"guard_ms" json:"guard_ms"`
	WitnessURL       string `yaml:"witness_url" json:"witness_url"`
	WitnessAuthToken string `yaml:"witness_auth_token" json:"witness_auth_token"`
}

// SyncConfig tunes CDC promotion, push/pull cadence, and log retention.
type SyncConfig struct {
	PushDebounceMs       int64 `yaml:"push_debounce_ms" json:"push_debounce_ms"`
	PullIntervalMs       int64 `yaml:"pull_interval_ms" json:"pull_interval_ms"`
	PullBatchSize        int   `yaml:"pull_batch_size" json:"pull_batch_size"`
	MaxRetainedOps       int64 `yaml:"max_retained_ops" json:"max_retained_ops"`
	PeerLagGraceMinutes  int64 `yaml:"peer_lag_grace_minutes" json:"peer_lag_grace_minutes"`
	OffloadThresholdByte int   `yaml:"offload_threshold_bytes" json:"offload_threshold_bytes"`
}

// BlobConfig configures content-addressed binary object replication.
type BlobConfig struct {
	Mode                 string `yaml:"mode" json:"mode"` // peer_replicated | s3
	RootDir              string `yaml:"root_dir" json:"root_dir"`
	ReplicationFactor    int    `yaml:"replication_factor" json:"replication_factor"`
	MaxSyncBandwidthMbps int    `yaml:"max_sync_bandwidth_mbps" json:"max_sync_bandwidth_mbps"`
}

// NodeConfig represents one static seed entry in the shared FQDN node catalog.
type NodeConfig struct {
	FQDN         string `yaml:"fqdn" json:"fqdn"`
	NodeID       string `yaml:"node_id" json:"node_id"`
	NodeName     string `yaml:"node_name" json:"node_name"`
	ShardID      string `yaml:"shard_id" json:"shard_id"`
	AdvertiseURL string `yaml:"advertise_url" json:"advertise_url"`
	PublicURL    string `yaml:"public_url" json:"public_url"`
	Role         string `yaml:"role" json:"role"`
	Priority     int    `yaml:"priority" json:"priority"`
	Enabled      bool   `yaml:"enabled" json:"enabled"`
}

// Normalize resolves FQDN catalog identity and populates production defaults.
func (c *Config) Normalize() error {
	c.ClusterID = strings.TrimSpace(c.ClusterID)
	c.SelfFQDN = strings.ToLower(strings.TrimSpace(c.SelfFQDN))
	c.NodeID = strings.TrimSpace(c.NodeID)
	c.ShardID = strings.TrimSpace(c.ShardID)
	c.AdvertiseURL = strings.TrimRight(strings.TrimSpace(c.AdvertiseURL), "/")
	c.PublicURL = strings.TrimRight(strings.TrimSpace(c.PublicURL), "/")
	c.CanonicalPublicURL = strings.TrimRight(strings.TrimSpace(c.CanonicalPublicURL), "/")

	if c.SelfFQDN != "" {
		for _, n := range c.Nodes {
			if strings.EqualFold(strings.TrimSpace(n.FQDN), c.SelfFQDN) {
				if c.NodeID == "" {
					c.NodeID = strings.TrimSpace(n.NodeID)
				}
				if c.NodeName == "" {
					c.NodeName = strings.TrimSpace(n.NodeName)
				}
				if c.ShardID == "" {
					c.ShardID = strings.TrimSpace(n.ShardID)
				}
				if c.Role == "" {
					c.Role = strings.TrimSpace(n.Role)
				}
				if c.AdvertiseURL == "" {
					c.AdvertiseURL = strings.TrimRight(strings.TrimSpace(n.AdvertiseURL), "/")
				}
				if c.PublicURL == "" {
					c.PublicURL = strings.TrimRight(strings.TrimSpace(n.PublicURL), "/")
				}
				break
			}
		}
	}

	if c.NodeID == "" && c.SelfFQDN != "" {
		c.NodeID = c.SelfFQDN
	}
	if c.NodeName == "" {
		c.NodeName = c.NodeID
	}
	if c.ShardID == "" {
		c.ShardID = "shard-0"
	}
	if c.Role == "" {
		c.Role = string(coord.RoleActive)
	}
	if c.PublicURL == "" {
		c.PublicURL = c.AdvertiseURL
	}
	if c.AdvertiseURL == "" {
		c.AdvertiseURL = c.PublicURL
	}
	if c.MaxConnections <= 0 {
		c.MaxConnections = 10000
	}
	if c.Lease.TTLMs <= 0 {
		c.Lease.TTLMs = (15 * time.Second).Milliseconds()
	}
	if c.Lease.RenewIntervalMs <= 0 {
		c.Lease.RenewIntervalMs = c.Lease.TTLMs / 3
	}
	if c.Lease.GuardMs <= 0 {
		c.Lease.GuardMs = (2 * time.Second).Milliseconds()
	}
	if c.Sync.PushDebounceMs <= 0 {
		c.Sync.PushDebounceMs = 300
	}
	if c.Sync.PullIntervalMs <= 0 {
		c.Sync.PullIntervalMs = 3000
	}
	if c.Sync.PullBatchSize <= 0 {
		c.Sync.PullBatchSize = 500
	}
	if c.Sync.MaxRetainedOps <= 0 {
		c.Sync.MaxRetainedOps = 8000
	}
	if c.Sync.PeerLagGraceMinutes <= 0 {
		c.Sync.PeerLagGraceMinutes = 360
	}
	if c.Blob.ReplicationFactor <= 0 {
		c.Blob.ReplicationFactor = 2
	}
	if c.Enabled {
		if c.ClusterID == "" {
			return fmt.Errorf("cluster.cluster_id is required when cluster.enabled=true")
		}
		if c.NodeID == "" {
			return fmt.Errorf("cluster.node_id or matching cluster.self_fqdn is required")
		}
		if !isValidNodeRole(c.Role) {
			return fmt.Errorf("invalid cluster.role %q (want active|standby|gateway_edge|worker|witness)", c.Role)
		}
		if c.Lease.GuardMs >= c.Lease.TTLMs {
			return fmt.Errorf("cluster.lease.guard_ms (%d) must be less than ttl_ms (%d)", c.Lease.GuardMs, c.Lease.TTLMs)
		}
		if c.Lease.RenewIntervalMs >= c.Lease.TTLMs-c.Lease.GuardMs {
			return fmt.Errorf("cluster.lease.renew_interval_ms (%d) must be less than ttl_ms - guard_ms (%d)", c.Lease.RenewIntervalMs, c.Lease.TTLMs-c.Lease.GuardMs)
		}
		seenNodeIDs := make(map[string]bool, len(c.Nodes))
		for _, n := range c.Nodes {
			if !n.Enabled {
				continue
			}
			nid := strings.TrimSpace(n.NodeID)
			if nid != "" {
				if seenNodeIDs[nid] {
					return fmt.Errorf("duplicate enabled cluster.nodes node_id %q", nid)
				}
				seenNodeIDs[nid] = true
			}
			if r := strings.TrimSpace(n.Role); r != "" && !isValidNodeRole(r) {
				return fmt.Errorf("invalid role %q for cluster node %q", r, nid)
			}
		}
	}
	return nil
}

func isValidNodeRole(role string) bool {
	switch coord.NodeRole(strings.TrimSpace(role)) {
	case coord.RoleActive, coord.RoleStandby, coord.RoleGatewayEdge, coord.RoleWorker, coord.RoleWitness:
		return true
	default:
		return false
	}
}
