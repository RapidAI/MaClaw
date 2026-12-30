package hubcluster

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

const (
	// DefaultEndpointStaleAfterMs marks a node endpoint offline if it misses heartbeats for 90s.
	DefaultEndpointStaleAfterMs int64 = 90_000
)

// ClusterRegistrationBinding carries multi-domain cluster metadata sent by a Hub during registration.
type ClusterRegistrationBinding struct {
	HubID              string
	ClusterID          string
	NodeID             string
	ShardID            string
	FQDN               string
	BaseURL            string
	CanonicalPublicURL string
	ClusterDomains     []string
	Role               string
	Region             string
	Priority           int
	Weight             int
	AppVersion         string
}

// NodeHeartbeatInput is the per-node dual-layer heartbeat payload (independent of cluster-level aggregate sync).
type NodeHeartbeatInput struct {
	ClusterID    string `json:"cluster_id,omitempty"`
	NodeID       string `json:"node_id"`
	ShardID      string `json:"shard_id,omitempty"`
	FQDN         string `json:"fqdn,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	Role         string `json:"role,omitempty"`
	Region       string `json:"region,omitempty"`
	Weight       int    `json:"weight,omitempty"`
	Priority     int    `json:"priority,omitempty"`
	Status       string `json:"status,omitempty"` // online | degraded | offline
	Draining     bool   `json:"draining,omitempty"`
	QualityScore int    `json:"quality_score,omitempty"`
	ActiveConns  int    `json:"active_conns,omitempty"`
	MaxConns     int    `json:"max_conns,omitempty"`
	AppVersion   string `json:"app_version,omitempty"`
}

// EndpointRecord represents one physical node bound under a logical Hub cluster.
type EndpointRecord struct {
	HubID        string `json:"hub_id"`
	ClusterID    string `json:"cluster_id"`
	NodeID       string `json:"node_id"`
	ShardID      string `json:"shard_id"`
	FQDN         string `json:"fqdn"`
	BaseURL      string `json:"base_url"`
	Region       string `json:"region,omitempty"`
	Role         string `json:"role"`
	Weight       int    `json:"weight"`
	Priority     int    `json:"priority"`
	Status       string `json:"status"`
	Draining     bool   `json:"draining"`
	QualityScore int    `json:"quality_score"`
	ActiveConns  int    `json:"active_conns"`
	MaxConns     int    `json:"max_conns"`
	AppVersion   string `json:"app_version,omitempty"`
	LastSeenAtMs int64  `json:"last_seen_at_ms"`
	Routable     bool   `json:"routable"`
}

// DomainRecord represents one access domain bound to a logical Hub cluster.
type DomainRecord struct {
	HubID     string `json:"hub_id"`
	Domain    string `json:"domain"`
	BaseURL   string `json:"base_url"`
	ShardID   string `json:"shard_id,omitempty"`
	NodeID    string `json:"node_id,omitempty"`
	IsPrimary bool   `json:"is_primary"`
	Enabled   bool   `json:"enabled"`
}

// Store manages strongly-typed normalized hub_cluster_endpoints and hub_cluster_domains tables (zero JSON).
type Store struct {
	writeDB *sql.DB
	readDB  *sql.DB
	clock   wire.Clock
}

// NewStore initializes schema and returns a Hub cluster multi-domain registry store.
func NewStore(ctx context.Context, writeDB, readDB *sql.DB, clk wire.Clock) (*Store, error) {
	if writeDB == nil {
		return nil, errors.New("writeDB is required")
	}
	if readDB == nil {
		readDB = writeDB
	}
	if clk == nil {
		clk = wire.NewRealClock()
	}
	s := &Store{writeDB: writeDB, readDB: readDB, clock: clk}
	if err := s.initSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) initSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS hub_cluster_endpoints (
			hub_id          TEXT NOT NULL,
			cluster_id      TEXT NOT NULL DEFAULT '',
			node_id         TEXT NOT NULL,
			shard_id        TEXT NOT NULL DEFAULT 'shard-0',
			fqdn            TEXT NOT NULL DEFAULT '',
			base_url        TEXT NOT NULL,
			region          TEXT NOT NULL DEFAULT '',
			role            TEXT NOT NULL DEFAULT 'active',
			weight          INTEGER NOT NULL DEFAULT 100,
			priority        INTEGER NOT NULL DEFAULT 100,
			status          TEXT NOT NULL DEFAULT 'online',
			draining        INTEGER NOT NULL DEFAULT 0,
			admin_draining  INTEGER NOT NULL DEFAULT 0,
			quality_score   INTEGER NOT NULL DEFAULT 100,
			active_conns    INTEGER NOT NULL DEFAULT 0,
			max_conns       INTEGER NOT NULL DEFAULT 10000,
			app_version     TEXT NOT NULL DEFAULT '',
			last_seen_at_ms INTEGER NOT NULL DEFAULT 0,
			created_at_ms   INTEGER NOT NULL DEFAULT 0,
			updated_at_ms   INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (hub_id, node_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hce_hub_status ON hub_cluster_endpoints (hub_id, status, draining)`,
		`CREATE INDEX IF NOT EXISTS idx_hce_cluster_id ON hub_cluster_endpoints (cluster_id)`,
		`CREATE INDEX IF NOT EXISTS idx_hce_fqdn ON hub_cluster_endpoints (fqdn)`,

		`CREATE TABLE IF NOT EXISTS hub_cluster_domains (
			hub_id        TEXT NOT NULL,
			domain        TEXT NOT NULL,
			base_url      TEXT NOT NULL,
			shard_id      TEXT NOT NULL DEFAULT '',
			node_id       TEXT NOT NULL DEFAULT '',
			is_primary    INTEGER NOT NULL DEFAULT 0,
			enabled       INTEGER NOT NULL DEFAULT 1,
			created_at_ms INTEGER NOT NULL DEFAULT 0,
			updated_at_ms INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (hub_id, domain)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hcd_domain ON hub_cluster_domains (domain)`,
	}
	for _, stmt := range stmts {
		if _, err := s.writeDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init hubcluster schema: %w", err)
		}
	}
	// Idempotent column migration for existing DBs created before admin_draining was added.
	if _, err := s.writeDB.ExecContext(ctx, `ALTER TABLE hub_cluster_endpoints ADD COLUMN admin_draining INTEGER NOT NULL DEFAULT 0`); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("migrate hub_cluster_endpoints.admin_draining: %w", err)
		}
	}
	return nil
}

func normalizeEndpointBaseURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return ""
	}
	if !strings.Contains(u, "://") {
		u = "https://" + strings.TrimLeft(u, "/")
	}
	return u
}

func isNonTrafficRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return r == "witness" || r == "worker"
}

// BindClusterRegistration idempotently binds a Hub node endpoint and all declared cluster
// domains under a single logical hub_id.
func (s *Store) BindClusterRegistration(ctx context.Context, in ClusterRegistrationBinding) error {
	hubID := strings.TrimSpace(in.HubID)
	if hubID == "" {
		return errors.New("hub_id is required")
	}
	baseURL := normalizeEndpointBaseURL(in.BaseURL)
	if baseURL == "" {
		return errors.New("base_url is required")
	}
	nodeID := strings.TrimSpace(in.NodeID)
	if nodeID == "" {
		nodeID = extractHost(baseURL)
		if nodeID == "" {
			nodeID = "default"
		}
	}
	shardID := strings.TrimSpace(in.ShardID)
	if shardID == "" {
		shardID = "shard-0"
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role == "" {
		role = "active"
	}
	fqdn := strings.ToLower(strings.TrimSpace(in.FQDN))
	if fqdn == "" {
		fqdn = extractHost(baseURL)
	}
	prio := in.Priority
	if prio <= 0 {
		if role == "standby" {
			prio = 50
		} else {
			prio = 100
		}
	}
	weight := in.Weight
	if weight <= 0 {
		weight = 100
	}
	initScore := 100
	if isNonTrafficRole(role) {
		initScore = 0
	}
	nowMs := s.clock.NowMilli()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO hub_cluster_endpoints (
			hub_id, cluster_id, node_id, shard_id, fqdn, base_url, region, role,
			weight, priority, status, draining, admin_draining, quality_score, active_conns, max_conns,
			app_version, last_seen_at_ms, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', 0, 0, ?, 0, 10000, ?, ?, ?, ?)
		ON CONFLICT(hub_id, node_id) DO UPDATE SET
			cluster_id = CASE WHEN excluded.cluster_id <> '' THEN excluded.cluster_id ELSE hub_cluster_endpoints.cluster_id END,
			shard_id = excluded.shard_id,
			fqdn = excluded.fqdn,
			base_url = excluded.base_url,
			region = CASE WHEN excluded.region <> '' THEN excluded.region ELSE hub_cluster_endpoints.region END,
			role = excluded.role,
			weight = excluded.weight,
			priority = excluded.priority,
			status = 'online',
			draining = 0,
			quality_score = excluded.quality_score,
			app_version = CASE WHEN excluded.app_version <> '' THEN excluded.app_version ELSE hub_cluster_endpoints.app_version END,
			last_seen_at_ms = excluded.last_seen_at_ms,
			updated_at_ms = excluded.updated_at_ms
	`, hubID, strings.TrimSpace(in.ClusterID), nodeID, shardID, fqdn, baseURL, strings.TrimSpace(in.Region), role,
		weight, prio, initScore, strings.TrimSpace(in.AppVersion), nowMs, nowMs, nowMs); err != nil {
		return err
	}

	// Bind canonical public URL as primary domain if provided.
	upsertDomain := func(rawURL, domainShard, domainNode string, primary bool) error {
		u := normalizeEndpointBaseURL(rawURL)
		if u == "" {
			return nil
		}
		dom := extractHost(u)
		if dom == "" {
			dom = strings.ToLower(strings.TrimSpace(rawURL))
		}
		p := 0
		if primary {
			p = 1
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO hub_cluster_domains (hub_id, domain, base_url, shard_id, node_id, is_primary, enabled, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(hub_id, domain) DO UPDATE SET
				base_url = excluded.base_url,
				shard_id = CASE WHEN excluded.shard_id <> '' THEN excluded.shard_id ELSE hub_cluster_domains.shard_id END,
				node_id = CASE WHEN excluded.node_id <> '' THEN excluded.node_id ELSE hub_cluster_domains.node_id END,
				is_primary = MAX(hub_cluster_domains.is_primary, excluded.is_primary),
				enabled = 1,
				updated_at_ms = excluded.updated_at_ms
		`, hubID, dom, u, domainShard, domainNode, p, nowMs, nowMs)
		return err
	}

	if in.CanonicalPublicURL != "" {
		if err := upsertDomain(in.CanonicalPublicURL, "", "", true); err != nil {
			return err
		}
	}
	if !isNonTrafficRole(role) {
		if err := upsertDomain(baseURL, shardID, nodeID, in.CanonicalPublicURL == ""); err != nil {
			return err
		}
	}
	for _, extra := range in.ClusterDomains {
		if err := upsertDomain(extra, "", "", false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecordNodeHeartbeat updates a single physical node's liveness and load metrics inside a logical Hub cluster.
func (s *Store) RecordNodeHeartbeat(ctx context.Context, hubID string, in NodeHeartbeatInput) error {
	hubID = strings.TrimSpace(hubID)
	nodeID := strings.TrimSpace(in.NodeID)
	if hubID == "" || nodeID == "" {
		return errors.New("hub_id and node_id are required")
	}
	nowMs := s.clock.NowMilli()
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = "online"
	}
	rawShard := strings.TrimSpace(in.ShardID)
	shardID := rawShard
	if shardID == "" {
		shardID = "shard-0"
	}
	rawRole := strings.ToLower(strings.TrimSpace(in.Role))
	role := rawRole
	if role == "" {
		role = "active"
	}
	baseURL := normalizeEndpointBaseURL(in.BaseURL)
	fqdn := strings.ToLower(strings.TrimSpace(in.FQDN))
	if fqdn == "" && baseURL != "" {
		fqdn = extractHost(baseURL)
	}
	weight := in.Weight
	if weight <= 0 {
		weight = 100
	}
	prio := in.Priority
	if prio <= 0 {
		if role == "standby" {
			prio = 50
		} else {
			prio = 100
		}
	}
	maxConns := in.MaxConns
	if maxConns <= 0 {
		maxConns = 10000
	}
	activeConns := in.ActiveConns
	if activeConns < 0 {
		activeConns = 0
	}
	qScore := in.QualityScore
	if qScore > 100 {
		qScore = 100
	}
	if isNonTrafficRole(role) || in.Draining || (status != "online" && status != "active" && status != "degraded") {
		qScore = 0
	} else if qScore <= 0 && (status == "online" || status == "active") {
		qScore = 100
	} else if qScore < 0 {
		qScore = 0
	}
	draining := 0
	if in.Draining {
		draining = 1
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO hub_cluster_endpoints (
			hub_id, cluster_id, node_id, shard_id, fqdn, base_url, region, role,
			weight, priority, status, draining, admin_draining, quality_score, active_conns, max_conns,
			app_version, last_seen_at_ms, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(hub_id, node_id) DO UPDATE SET
			cluster_id = CASE WHEN excluded.cluster_id <> '' THEN excluded.cluster_id ELSE hub_cluster_endpoints.cluster_id END,
			shard_id = CASE WHEN ? <> '' THEN excluded.shard_id ELSE hub_cluster_endpoints.shard_id END,
			fqdn = CASE WHEN excluded.fqdn <> '' THEN excluded.fqdn ELSE hub_cluster_endpoints.fqdn END,
			base_url = CASE WHEN excluded.base_url <> '' THEN excluded.base_url ELSE hub_cluster_endpoints.base_url END,
			region = CASE WHEN excluded.region <> '' THEN excluded.region ELSE hub_cluster_endpoints.region END,
			role = CASE WHEN ? <> '' THEN excluded.role ELSE hub_cluster_endpoints.role END,
			weight = CASE WHEN ? > 0 THEN excluded.weight ELSE hub_cluster_endpoints.weight END,
			priority = CASE
				WHEN ? > 0 THEN excluded.priority
				WHEN ? = 'standby' AND hub_cluster_endpoints.priority = 100 THEN 50
				WHEN ? = 'active' AND hub_cluster_endpoints.priority = 50 THEN 100
				ELSE hub_cluster_endpoints.priority
			END,
			status = excluded.status,
			draining = excluded.draining,
			quality_score = CASE
				WHEN (CASE WHEN ? <> '' THEN excluded.role ELSE hub_cluster_endpoints.role END) IN ('witness', 'worker') THEN 0
				ELSE excluded.quality_score
			END,
			active_conns = excluded.active_conns,
			max_conns = excluded.max_conns,
			app_version = CASE WHEN excluded.app_version <> '' THEN excluded.app_version ELSE hub_cluster_endpoints.app_version END,
			last_seen_at_ms = excluded.last_seen_at_ms,
			updated_at_ms = excluded.updated_at_ms
	`, hubID, strings.TrimSpace(in.ClusterID), nodeID, shardID, fqdn, baseURL, strings.TrimSpace(in.Region), role,
		weight, prio, status, draining, qScore, activeConns, maxConns, strings.TrimSpace(in.AppVersion), nowMs, nowMs, nowMs,
		rawShard, rawRole, in.Weight, in.Priority, rawRole, rawRole, rawRole); err != nil {
		return err
	}

	// Keep hub_cluster_domains in sync automatically for dynamically Seed-Joined Hub nodes.
	// When rawRole is omitted on an existing witness/worker node, check its persisted role first.
	effectiveRole := role
	if rawRole == "" {
		_ = tx.QueryRowContext(ctx, `SELECT role FROM hub_cluster_endpoints WHERE hub_id = ? AND node_id = ?`, hubID, nodeID).Scan(&effectiveRole)
	}
	if baseURL != "" && fqdn != "" && !isNonTrafficRole(effectiveRole) {
		domShard := rawShard
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO hub_cluster_domains (hub_id, domain, base_url, shard_id, node_id, is_primary, enabled, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 0, 1, ?, ?)
			ON CONFLICT(hub_id, domain) DO UPDATE SET
				base_url = excluded.base_url,
				shard_id = CASE WHEN excluded.shard_id <> '' THEN excluded.shard_id ELSE hub_cluster_domains.shard_id END,
				node_id = CASE WHEN excluded.node_id <> '' THEN excluded.node_id ELSE hub_cluster_domains.node_id END,
				enabled = 1,
				updated_at_ms = excluded.updated_at_ms
		`, hubID, fqdn, baseURL, domShard, nodeID, nowMs, nowMs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetNodeDraining lets a HubCenter admin toggle admin drain/undrain on a single physical Hub node.
// Admin drain persists across heartbeats and node restarts until explicitly cleared; clearing
// admin drain also clears any stale self-draining flag.
func (s *Store) SetNodeDraining(ctx context.Context, hubID, nodeID string, draining bool) error {
	var (
		res sql.Result
		err error
	)
	if draining {
		res, err = s.writeDB.ExecContext(ctx, `
			UPDATE hub_cluster_endpoints SET admin_draining = 1, updated_at_ms = ?
			WHERE hub_id = ? AND node_id = ?
		`, s.clock.NowMilli(), strings.TrimSpace(hubID), strings.TrimSpace(nodeID))
	} else {
		res, err = s.writeDB.ExecContext(ctx, `
			UPDATE hub_cluster_endpoints SET admin_draining = 0, draining = 0, updated_at_ms = ?
			WHERE hub_id = ? AND node_id = ?
		`, s.clock.NowMilli(), strings.TrimSpace(hubID), strings.TrimSpace(nodeID))
	}
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListEndpoints returns all endpoints bound to hubID with computed live Routable status,
// ordered with live routable nodes first.
func (s *Store) ListEndpoints(ctx context.Context, hubID string) ([]EndpointRecord, error) {
	nowMs := s.clock.NowMilli()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT hub_id, cluster_id, node_id, shard_id, fqdn, base_url, region, role,
		       weight, priority, status, draining, admin_draining, quality_score, active_conns, max_conns,
		       app_version, last_seen_at_ms
		FROM hub_cluster_endpoints
		WHERE hub_id = ?
		ORDER BY priority DESC, quality_score DESC, active_conns ASC, node_id ASC
	`, strings.TrimSpace(hubID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EndpointRecord
	for rows.Next() {
		var r EndpointRecord
		var dr, adminDr int
		if err := rows.Scan(&r.HubID, &r.ClusterID, &r.NodeID, &r.ShardID, &r.FQDN, &r.BaseURL, &r.Region, &r.Role,
			&r.Weight, &r.Priority, &r.Status, &dr, &adminDr, &r.QualityScore, &r.ActiveConns, &r.MaxConns, &r.AppVersion, &r.LastSeenAtMs); err != nil {
			return nil, err
		}
		r.Draining = dr != 0 || adminDr != 0
		stale := r.LastSeenAtMs > 0 && nowMs-r.LastSeenAtMs > DefaultEndpointStaleAfterMs
		if stale {
			r.Status = "offline"
		}
		st := strings.ToLower(strings.TrimSpace(r.Status))
		liveStatus := st == "online" || st == "active" || st == "degraded"
		r.Routable = !stale && !r.Draining && liveStatus && !isNonTrafficRole(r.Role) && r.BaseURL != ""
		if !r.Routable {
			r.QualityScore = 0
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Routable != out[j].Routable {
			return out[i].Routable
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		if out[i].QualityScore != out[j].QualityScore {
			return out[i].QualityScore > out[j].QualityScore
		}
		if out[i].ActiveConns != out[j].ActiveConns {
			return out[i].ActiveConns < out[j].ActiveConns
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out, nil
}

// ListDomains returns all access domains bound to hubID.
func (s *Store) ListDomains(ctx context.Context, hubID string) ([]DomainRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT hub_id, domain, base_url, shard_id, node_id, is_primary, enabled
		FROM hub_cluster_domains
		WHERE hub_id = ? AND enabled = 1
		ORDER BY is_primary DESC, domain ASC
	`, strings.TrimSpace(hubID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DomainRecord
	for rows.Next() {
		var r DomainRecord
		var prim, en int
		if err := rows.Scan(&r.HubID, &r.Domain, &r.BaseURL, &r.ShardID, &r.NodeID, &prim, &en); err != nil {
			return nil, err
		}
		r.IsPrimary = prim != 0
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResolveHubIDByClusterID finds the logical hub_id already bound to clusterID (prevents cluster split on register).
func (s *Store) ResolveHubIDByClusterID(ctx context.Context, clusterID string) (string, error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return "", nil
	}
	var hubID string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT hub_id FROM hub_cluster_endpoints WHERE cluster_id = ? LIMIT 1
	`, clusterID).Scan(&hubID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hubID, err
}

// ClientEndpointsForHub implements the entry-service enrichment contract: returns
// (clusterID, bestHealthyBaseURL, allClientEndpoints) for a logical Hub cluster,
// excluding non-traffic witness/worker nodes.
func (s *Store) ClientEndpointsForHub(ctx context.Context, hubID string) (clusterID string, bestBaseURL string, endpoints []remote.ClusterEndpoint, err error) {
	eps, err := s.ListEndpoints(ctx, hubID)
	if err != nil || len(eps) == 0 {
		return "", "", nil, err
	}
	endpoints = make([]remote.ClusterEndpoint, 0, len(eps))
	for _, ep := range eps {
		if clusterID == "" && ep.ClusterID != "" {
			clusterID = ep.ClusterID
		}
		if isNonTrafficRole(ep.Role) {
			continue
		}
		if bestBaseURL == "" && ep.Routable {
			bestBaseURL = ep.BaseURL
		}
		endpoints = append(endpoints, remote.ClusterEndpoint{
			NodeID:       ep.NodeID,
			ShardID:      ep.ShardID,
			Role:         ep.Role,
			BaseURL:      ep.BaseURL,
			Priority:     ep.Priority,
			Weight:       ep.Weight,
			QualityScore: ep.QualityScore,
			Routable:     ep.Routable,
			ActiveConns:  ep.ActiveConns,
			MaxConns:     ep.MaxConns,
		})
	}
	return clusterID, bestBaseURL, endpoints, nil
}

// ResolveHubIDByOrigin matches an HTTP(S) origin (exact scheme + host + normalized port)
// against enabled hub_cluster_domains and hub_cluster_endpoints so secondary domains
// bound to a logical Hub cluster are trusted identically to hub_instances.base_url.
func (s *Store) ResolveHubIDByOrigin(ctx context.Context, rawOrigin string) (string, error) {
	normOrigin, host := normalizeOriginURL(rawOrigin)
	if normOrigin == "" || host == "" {
		return "", nil
	}

	rows, err := s.readDB.QueryContext(ctx, `
		SELECT hub_id, base_url FROM hub_cluster_domains
		WHERE domain = ? AND enabled = 1
	`, host)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var hubID, baseURL string
		if err := rows.Scan(&hubID, &baseURL); err != nil {
			rows.Close()
			return "", err
		}
		if cand, _ := normalizeOriginURL(baseURL); cand == normOrigin {
			rows.Close()
			return hubID, nil
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()

	epRows, err := s.readDB.QueryContext(ctx, `
		SELECT hub_id, base_url FROM hub_cluster_endpoints
		WHERE fqdn = ?
	`, host)
	if err != nil {
		return "", err
	}
	defer epRows.Close()
	for epRows.Next() {
		var hubID, baseURL string
		if err := epRows.Scan(&hubID, &baseURL); err != nil {
			return "", err
		}
		if cand, _ := normalizeOriginURL(baseURL); cand == normOrigin {
			return hubID, nil
		}
	}
	return "", epRows.Err()
}

func normalizeOriginURL(raw string) (origin string, host string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", ""
	}
	host = strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", ""
	}
	port := strings.TrimSpace(u.Port())
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), host
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", host
	}
	return scheme + "://" + host, host
}

func extractHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}
