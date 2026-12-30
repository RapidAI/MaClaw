package coord

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// NodeRecord is one member in the strongly-typed cluster_nodes directory.
type NodeRecord struct {
	ClusterID    string   `json:"cluster_id"`
	ShardID      string   `json:"shard_id"`
	NodeID       string   `json:"node_id"`
	NodeName     string   `json:"node_name"`
	FQDN         string   `json:"fqdn"`
	AdvertiseURL string   `json:"advertise_url"`
	PublicURL    string   `json:"public_url"`
	Role         NodeRole `json:"role"`
	State        NodeState `json:"state"`
	Priority     int      `json:"priority"`
	PublicKeyDER []byte   `json:"public_key_der,omitempty"`
	Enabled      bool     `json:"enabled"`
	Draining     bool     `json:"draining"`
	UpdatedAtMs  int64    `json:"updated_at_ms"`
}

// ShardRoute maps a tenant (or large-tenant user bucket) to a horizontal shard.
type ShardRoute struct {
	RouteScope  string // "tenant" | "user_bucket"
	TenantID    string
	BucketID    int // -1 for tenant-wide route
	ShardID     string
	State       string // "active" | "dual_copy" | "tail_catchup" | "quiesce_cutover"
	Version     int64
	UpdatedAtMs int64
}

// InitCoordSchema creates strongly-typed coordination tables (zero JSON).
func InitCoordSchema(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS cluster_nodes (
			cluster_id TEXT NOT NULL,
			shard_id TEXT NOT NULL,
			node_id TEXT NOT NULL,
			node_name TEXT NOT NULL,
			fqdn TEXT NOT NULL,
			advertise_url TEXT NOT NULL,
			public_url TEXT NOT NULL,
			role TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'active',
			priority INTEGER NOT NULL DEFAULT 100,
			public_key_der BLOB,
			enabled INTEGER NOT NULL DEFAULT 1,
			draining INTEGER NOT NULL DEFAULT 0,
			updated_at_ms INTEGER NOT NULL,
			PRIMARY KEY (cluster_id, node_id)
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_lease_votes (
			lease_key TEXT PRIMARY KEY,
			owner_node_id TEXT NOT NULL,
			fencing_token INTEGER NOT NULL,
			ttl_ms INTEGER NOT NULL,
			boot_epoch INTEGER NOT NULL,
			granted_mono_ms INTEGER NOT NULL,
			granted_wall_ms INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_shard_routes (
			route_scope TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			bucket_id INTEGER NOT NULL DEFAULT -1,
			shard_id TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'active',
			version INTEGER NOT NULL DEFAULT 1,
			updated_at_ms INTEGER NOT NULL,
			PRIMARY KEY (route_scope, tenant_id, bucket_id)
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_blob_replicas (
			sha256 BLOB NOT NULL,
			namespace TEXT NOT NULL,
			node_id TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			stored_at_ms INTEGER NOT NULL,
			PRIMARY KEY (sha256, namespace, node_id)
		)`,
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("init coord schema: %w", err)
		}
	}
	return nil
}

// MembershipStore manages dynamic cluster membership (Seed-Join / Promote / Drain / Leave)
// and shard routing backed by strongly-typed SQLite tables.
type MembershipStore struct {
	writeDB *sql.DB
	readDB  *sql.DB
	clock   wire.Clock
}

// NewMembershipStore constructs a MembershipStore.
func NewMembershipStore(writeDB, readDB *sql.DB, clk wire.Clock) *MembershipStore {
	if readDB == nil {
		readDB = writeDB
	}
	if clk == nil {
		clk = wire.NewRealClock()
	}
	return &MembershipStore{writeDB: writeDB, readDB: readDB, clock: clk}
}

// UpsertNode inserts or updates a node record in cluster_nodes.
func (m *MembershipStore) UpsertNode(ctx context.Context, n NodeRecord) error {
	n.ClusterID = strings.TrimSpace(n.ClusterID)
	n.NodeID = strings.TrimSpace(n.NodeID)
	if n.ClusterID == "" || n.NodeID == "" {
		return errors.New("cluster_id and node_id are required")
	}
	n.ShardID = strings.TrimSpace(n.ShardID)
	n.NodeName = strings.TrimSpace(n.NodeName)
	n.FQDN = strings.TrimSpace(n.FQDN)
	n.AdvertiseURL = strings.TrimSpace(n.AdvertiseURL)
	n.PublicURL = strings.TrimSpace(n.PublicURL)
	if n.UpdatedAtMs == 0 {
		n.UpdatedAtMs = m.clock.NowMilli()
	}
	if n.State == "" {
		n.State = StateActive
	}
	if n.Role == "" {
		n.Role = RoleActive
	}
	if n.ShardID == "" {
		n.ShardID = "shard-0"
	}
	en := 0
	if n.Enabled {
		en = 1
	}
	dr := 0
	if n.Draining {
		dr = 1
	}
	_, err := m.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_nodes (
			cluster_id, shard_id, node_id, node_name, fqdn, advertise_url, public_url,
			role, state, priority, public_key_der, enabled, draining, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cluster_id, node_id) DO UPDATE SET
			shard_id = excluded.shard_id,
			node_name = excluded.node_name,
			fqdn = excluded.fqdn,
			advertise_url = excluded.advertise_url,
			public_url = excluded.public_url,
			role = excluded.role,
			state = excluded.state,
			priority = excluded.priority,
			public_key_der = CASE WHEN excluded.public_key_der IS NOT NULL AND length(excluded.public_key_der) > 0 THEN excluded.public_key_der ELSE cluster_nodes.public_key_der END,
			enabled = excluded.enabled,
			draining = excluded.draining,
			updated_at_ms = excluded.updated_at_ms
	`, n.ClusterID, n.ShardID, n.NodeID, n.NodeName, n.FQDN, n.AdvertiseURL, n.PublicURL,
		string(n.Role), string(n.State), n.Priority, n.PublicKeyDER, en, dr, n.UpdatedAtMs)
	return err
}

// SeedNodeIfAbsent inserts a static catalog node ONLY if (cluster_id, node_id) does not
// already exist in cluster_nodes, preventing warm restarts from clobbering replicated
// peer states (e.g. draining/disabled/rotated keys) or firing spurious CDC updates.
func (m *MembershipStore) SeedNodeIfAbsent(ctx context.Context, n NodeRecord) error {
	n.ClusterID = strings.TrimSpace(n.ClusterID)
	n.NodeID = strings.TrimSpace(n.NodeID)
	if n.ClusterID == "" || n.NodeID == "" {
		return errors.New("cluster_id and node_id are required")
	}
	n.ShardID = strings.TrimSpace(n.ShardID)
	n.NodeName = strings.TrimSpace(n.NodeName)
	n.FQDN = strings.TrimSpace(n.FQDN)
	n.AdvertiseURL = strings.TrimSpace(n.AdvertiseURL)
	n.PublicURL = strings.TrimSpace(n.PublicURL)
	if n.UpdatedAtMs == 0 {
		n.UpdatedAtMs = m.clock.NowMilli()
	}
	if n.State == "" {
		n.State = StateActive
	}
	if n.Role == "" {
		n.Role = RoleActive
	}
	if n.ShardID == "" {
		n.ShardID = "shard-0"
	}
	en := 0
	if n.Enabled {
		en = 1
	}
	dr := 0
	if n.Draining {
		dr = 1
	}
	_, err := m.writeDB.ExecContext(ctx, `
		INSERT OR IGNORE INTO cluster_nodes (
			cluster_id, shard_id, node_id, node_name, fqdn, advertise_url, public_url,
			role, state, priority, public_key_der, enabled, draining, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, n.ClusterID, n.ShardID, n.NodeID, n.NodeName, n.FQDN, n.AdvertiseURL, n.PublicURL,
		string(n.Role), string(n.State), n.Priority, n.PublicKeyDER, en, dr, n.UpdatedAtMs)
	return err
}

// ListNodes returns all enabled nodes in clusterID.
func (m *MembershipStore) ListNodes(ctx context.Context, clusterID string) ([]NodeRecord, error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return nil, nil
	}
	rows, err := m.readDB.QueryContext(ctx, `
		SELECT cluster_id, shard_id, node_id, node_name, fqdn, advertise_url, public_url,
		       role, state, priority, public_key_der, enabled, draining, updated_at_ms
		FROM cluster_nodes
		WHERE cluster_id = ? AND enabled = 1
		ORDER BY shard_id ASC, priority DESC, node_id ASC
	`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []NodeRecord
	for rows.Next() {
		var n NodeRecord
		var role, state string
		var en, dr int
		if err := rows.Scan(&n.ClusterID, &n.ShardID, &n.NodeID, &n.NodeName, &n.FQDN,
			&n.AdvertiseURL, &n.PublicURL, &role, &state, &n.Priority, &n.PublicKeyDER, &en, &dr, &n.UpdatedAtMs); err != nil {
			return nil, err
		}
		n.Role = NodeRole(role)
		n.State = NodeState(state)
		n.Enabled = en != 0
		n.Draining = dr != 0
		out = append(out, n)
	}
	return out, rows.Err()
}

// SetNodeState updates a node's lifecycle state and draining flag (used by Seed-Join / Drain / Leave).
func (m *MembershipStore) SetNodeState(ctx context.Context, clusterID, nodeID string, state NodeState, draining, enabled bool) error {
	clusterID = strings.TrimSpace(clusterID)
	nodeID = strings.TrimSpace(nodeID)
	if clusterID == "" || nodeID == "" {
		return errors.New("cluster_id and node_id are required")
	}
	en, dr := 0, 0
	if enabled {
		en = 1
	}
	if draining {
		dr = 1
	}
	_, err := m.writeDB.ExecContext(ctx, `
		UPDATE cluster_nodes SET state = ?, draining = ?, enabled = ?, updated_at_ms = ?
		WHERE cluster_id = ? AND node_id = ?
	`, string(state), dr, en, m.clock.NowMilli(), clusterID, nodeID)
	return err
}

// UpsertShardRoute updates a tenant or user-bucket shard routing entry (Online Tenant Migration FSM).
func (m *MembershipStore) UpsertShardRoute(ctx context.Context, r ShardRoute) error {
	r.RouteScope = strings.TrimSpace(r.RouteScope)
	r.TenantID = strings.TrimSpace(r.TenantID)
	r.ShardID = strings.TrimSpace(r.ShardID)
	r.State = strings.TrimSpace(r.State)
	if r.TenantID == "" || r.ShardID == "" {
		return errors.New("tenant_id and shard_id are required")
	}
	if r.RouteScope == "" {
		r.RouteScope = "tenant"
	}
	if r.RouteScope == "tenant" {
		r.BucketID = -1
	}
	if r.State == "" {
		r.State = "active"
	}
	if r.Version <= 0 {
		r.Version = 1
	}
	if r.UpdatedAtMs == 0 {
		r.UpdatedAtMs = m.clock.NowMilli()
	}
	_, err := m.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_shard_routes (route_scope, tenant_id, bucket_id, shard_id, state, version, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(route_scope, tenant_id, bucket_id) DO UPDATE SET
			shard_id = excluded.shard_id,
			state = excluded.state,
			version = MAX(cluster_shard_routes.version + 1, excluded.version),
			updated_at_ms = excluded.updated_at_ms
	`, r.RouteScope, r.TenantID, r.BucketID, r.ShardID, r.State, r.Version, r.UpdatedAtMs)
	return err
}

// ResolveShard locates the owning shard for (tenantID, optional userID) with user_bucket override.
func (m *MembershipStore) ResolveShard(ctx context.Context, tenantID, userID string, bucketCount int) (string, error) {
	if bucketCount > 0 && userID != "" {
		bucket := int(HashBucket(tenantID+":"+userID, uint32(bucketCount)))
		var shardID string
		err := m.readDB.QueryRowContext(ctx, `
			SELECT shard_id FROM cluster_shard_routes
			WHERE route_scope = 'user_bucket' AND tenant_id = ? AND bucket_id = ?
		`, tenantID, bucket).Scan(&shardID)
		if err == nil && shardID != "" {
			return shardID, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	var shardID string
	err := m.readDB.QueryRowContext(ctx, `
		SELECT shard_id FROM cluster_shard_routes
		WHERE route_scope = 'tenant' AND tenant_id = ? AND bucket_id = -1
	`, tenantID).Scan(&shardID)
	if err == nil && shardID != "" {
		return shardID, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return "shard-0", nil
}

// HashBucket returns a deterministic bucket in [0, buckets).
func HashBucket(key string, buckets uint32) uint32 {
	if buckets == 0 {
		return 0
	}
	sum := sha256.Sum256([]byte(key))
	return binary.LittleEndian.Uint32(sum[:4]) % buckets
}

// RendezvousOwner selects the deterministic highest-random-weight (HRW) node for leaseKey
// among candidate node IDs, spreading IM bot leases evenly across healthy replicas.
func RendezvousOwner(leaseKey string, candidateNodeIDs []string) string {
	if len(candidateNodeIDs) == 0 {
		return ""
	}
	sorted := make([]string, 0, len(candidateNodeIDs))
	for _, id := range candidateNodeIDs {
		if id != "" {
			sorted = append(sorted, id)
		}
	}
	if len(sorted) == 0 {
		return ""
	}
	sort.Strings(sorted)
	var bestNode string
	var bestScore uint64
	hasBest := false
	for _, id := range sorted {
		sum := sha256.Sum256([]byte(leaseKey + "\x00" + id))
		score := binary.LittleEndian.Uint64(sum[:8])
		if !hasBest || score > bestScore {
			hasBest = true
			bestScore = score
			bestNode = id
		}
	}
	return bestNode
}
