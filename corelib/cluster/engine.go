package cluster

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/blob"
	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/mesh"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// ClientQualityView is the unified /api/client/quality payload served by both Hub and Hub Center.
type ClientQualityView struct {
	OK            bool      `json:"ok"`
	ClusterID     string    `json:"cluster_id"`
	ShardID       string    `json:"shard_id"`
	NodeID        string    `json:"node_id"`
	NodeName      string    `json:"node_name"`
	Role          string    `json:"role"`
	ServiceStatus string    `json:"service_status"`
	QualityScore  int       `json:"quality_score"`
	Routable      bool      `json:"routable"`
	ActiveConns   int       `json:"active_conns"`
	MaxConns      int       `json:"max_conns"`
	ServerTime    time.Time `json:"server_time"`
	TTLSeconds    int       `json:"ttl_seconds"`
}

// ClientEndpointItem describes one routable endpoint in /api/client/endpoints.
type ClientEndpointItem struct {
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name"`
	ShardID      string `json:"shard_id"`
	Role         string `json:"role"`
	BaseURL      string `json:"base_url"`
	Priority     int    `json:"priority"`
	QualityScore int    `json:"quality_score"`
	Routable     bool   `json:"routable"`
}

// ClientEndpointsView is the unified /api/client/endpoints response.
type ClientEndpointsView struct {
	OK                 bool                 `json:"ok"`
	ClusterID          string               `json:"cluster_id"`
	CanonicalPublicURL string               `json:"canonical_public_url,omitempty"`
	Nodes              []ClientEndpointItem `json:"nodes"`
	TTLSeconds         int                  `json:"ttl_seconds"`
	ServerTime         time.Time            `json:"server_time"`
}

// AdminStatusView powers /api/admin/cluster/status on both Hub and Hub Center admin consoles.
type AdminStatusView struct {
	Enabled         bool                 `json:"enabled"`
	ClusterID       string               `json:"cluster_id"`
	ShardID         string               `json:"shard_id"`
	NodeID          string               `json:"node_id"`
	Role            string               `json:"role"`
	State           coord.NodeState      `json:"state"`
	Routable        bool                 `json:"routable"`
	QualityScore    int                  `json:"quality_score"`
	ActiveConns     int                  `json:"active_conns"`
	HeldLeases      []coord.HeldLease    `json:"held_leases"`
	Nodes           []coord.NodeRecord   `json:"nodes"`
	PeerCircuits    map[string]string    `json:"peer_circuits"`
	PeerSyncGaps    map[string]string    `json:"peer_sync_gaps,omitempty"`
	DBIncarnations  map[string]int64     `json:"db_incarnations"`
	GeneratedAt     time.Time            `json:"generated_at"`
}

// EngineOptions allows injecting custom Clock, Transport, KeyMaterial, or LoadReporter (for tests or custom TLS).
type EngineOptions struct {
	Clock        wire.Clock
	Transport    wire.Transport
	Keys         *wire.NodeKeyMaterial
	BlobDriver   blob.Driver
	ActiveConns  func() int
}

// Engine is the thin top-level Facade assembling all 5 acyclic sub-packages
// (wire, cdc, coord, mesh, blob) into one unified capability base for Hub & Hub Center.
type Engine struct {
	cfg       Config
	clock     wire.Clock
	keys      *wire.NodeKeyMaterial
	signer    *wire.Signer
	transport wire.Transport

	lifecycle  *coord.LifecycleController
	membership *coord.MembershipStore
	leases     *coord.LeaseManager
	softState  *mesh.SoftStateStore
	relay      *mesh.TopicRelay
	blobs      *blob.PeerReplicatedStore

	coordWriteDB *sql.DB
	coordReadDB  *sql.DB

	activeConnsFn func() int

	domMu   sync.RWMutex
	domains map[string]*cdc.Domain

	peerHealthMu sync.RWMutex
	peerHealthy  map[string]bool
	peerSyncGaps map[string]string

	peerURLMu sync.RWMutex
	peerURLs  map[string]string

	runMu     sync.Mutex
	runCancel context.CancelFunc
	wg        sync.WaitGroup
}

type sqlBlobReplicaIndex struct {
	writeDB *sql.DB
	readDB  *sql.DB
	clock   wire.Clock
}

func (idx *sqlBlobReplicaIndex) RecordReplica(ctx context.Context, ns string, hash [32]byte, nodeID string, sizeBytes int64) error {
	_, err := idx.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_blob_replicas (sha256, namespace, node_id, size_bytes, stored_at_ms)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(sha256, namespace, node_id) DO UPDATE SET size_bytes = excluded.size_bytes, stored_at_ms = excluded.stored_at_ms
	`, hash[:], ns, nodeID, sizeBytes, idx.clock.NowMilli())
	return err
}

func (idx *sqlBlobReplicaIndex) ListHolders(ctx context.Context, ns string, hash [32]byte) ([]string, error) {
	rows, err := idx.readDB.QueryContext(ctx, `SELECT node_id FROM cluster_blob_replicas WHERE sha256 = ? AND namespace = ?`, hash[:], ns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type engineBlobOffloader struct {
	store *blob.PeerReplicatedStore
}

func (o *engineBlobOffloader) PutOffload(ns string, data []byte) ([32]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return o.store.Put(ctx, ns, data)
}

func (o *engineBlobOffloader) GetOffload(ns string, hash [32]byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return o.store.Get(ctx, ns, hash)
}

// NewEngine initializes the unified cluster Engine on the primary coordination database.
func NewEngine(ctx context.Context, coordWriteDB, coordReadDB *sql.DB, cfg Config, opts EngineOptions) (*Engine, error) {
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	if coordWriteDB == nil {
		return nil, errors.New("coordWriteDB is required")
	}
	if coordReadDB == nil {
		coordReadDB = coordWriteDB
	}
	clk := opts.Clock
	if clk == nil {
		clk = wire.NewRealClock()
	}

	keys := opts.Keys
	if keys == nil {
		var err error
		if strings.TrimSpace(cfg.PrivateKeyPath) != "" {
			keys, err = wire.EnsureNodeKeyPair(cfg.PrivateKeyPath)
		} else {
			keys, err = wire.GenerateEphemeralKeyPair()
		}
		if err != nil {
			return nil, fmt.Errorf("init cluster node keypair: %w", err)
		}
	}

	signer := wire.NewSigner(cfg.ClusterID, cfg.NodeID, cfg.ClusterSecret, keys, clk)
	signer.PrevClusterSecret = cfg.PrevClusterSecret
	tr := opts.Transport
	if tr == nil {
		tr = wire.NewHTTPTransport(signer, nil, clk)
	}

	if err := coord.InitCoordSchema(ctx, coordWriteDB); err != nil {
		return nil, err
	}

	lc := coord.NewLifecycleController()
	ms := coord.NewMembershipStore(coordWriteDB, coordReadDB, clk)

	// Seed static nodes from config into cluster_nodes table.
	selfPriority := defaultRolePriority(coord.NodeRole(cfg.Role))
	initialState := coord.StateActive
	if cfg.Enabled {
		for _, nc := range cfg.Nodes {
			if !nc.Enabled {
				continue
			}
			sh := strings.TrimSpace(nc.ShardID)
			if sh == "" {
				sh = "shard-0"
			}
			role := coord.NodeRole(strings.TrimSpace(nc.Role))
			if role == "" {
				role = coord.RoleActive
			}
			prio := nc.Priority
			if prio <= 0 {
				prio = defaultRolePriority(role)
			}
			rec := coord.NodeRecord{
				ClusterID:    cfg.ClusterID,
				ShardID:      sh,
				NodeID:       strings.TrimSpace(nc.NodeID),
				NodeName:     strings.TrimSpace(nc.NodeName),
				FQDN:         strings.ToLower(strings.TrimSpace(nc.FQDN)),
				AdvertiseURL: strings.TrimRight(strings.TrimSpace(nc.AdvertiseURL), "/"),
				PublicURL:    strings.TrimRight(strings.TrimSpace(nc.PublicURL), "/"),
				Role:         role,
				State:        coord.StateActive,
				Priority:     prio,
				Enabled:      true,
			}
			if rec.NodeID == "" {
				rec.NodeID = rec.FQDN
			}
			if rec.NodeName == "" {
				rec.NodeName = rec.NodeID
			}
			if rec.NodeID == cfg.NodeID {
				rec.PublicKeyDER = keys.PublicKeyDER
				selfPriority = prio
			}
			if rec.PublicURL == "" {
				rec.PublicURL = rec.AdvertiseURL
			}
			if rec.AdvertiseURL == "" {
				rec.AdvertiseURL = rec.PublicURL
			}
			if rec.NodeID != "" {
				if rec.NodeID == cfg.NodeID {
					_ = ms.UpsertNode(ctx, rec)
				} else {
					_ = ms.SeedNodeIfAbsent(ctx, rec)
				}
			}
		}
		// Cold Seed-Join nodes without any persisted remote peers stay in StateJoining
		// (non-routable, non-voting) until JoinViaSeed completes initial backlog sync.
		if len(cfg.SeedURLs) > 0 {
			existingNodes, _ := ms.ListNodes(ctx, cfg.ClusterID)
			hasRemotePeer := false
			for _, n := range existingNodes {
				if n.NodeID != cfg.NodeID && n.AdvertiseURL != "" {
					hasRemotePeer = true
					break
				}
			}
			if !hasRemotePeer {
				initialState = coord.StateJoining
			}
		}
		// Ensure self is always registered in cluster_nodes (preserving configured Priority).
		_ = ms.UpsertNode(ctx, coord.NodeRecord{
			ClusterID:    cfg.ClusterID,
			ShardID:      cfg.ShardID,
			NodeID:       cfg.NodeID,
			NodeName:     cfg.NodeName,
			FQDN:         cfg.SelfFQDN,
			AdvertiseURL: cfg.AdvertiseURL,
			PublicURL:    cfg.PublicURL,
			Role:         coord.NodeRole(cfg.Role),
			State:        initialState,
			Priority:     selfPriority,
			PublicKeyDER: keys.PublicKeyDER,
			Enabled:      true,
		})
	}

	e := &Engine{
		cfg:           cfg,
		clock:         clk,
		keys:          keys,
		signer:        signer,
		transport:     tr,
		lifecycle:     lc,
		membership:    ms,
		softState:     mesh.NewSoftStateStore(cfg.NodeID, clk),
		relay:         mesh.NewTopicRelay(cfg.NodeID, tr, clk),
		coordWriteDB:  coordWriteDB,
		coordReadDB:   coordReadDB,
		activeConnsFn: opts.ActiveConns,
		domains:       make(map[string]*cdc.Domain),
		peerHealthy:   make(map[string]bool),
		peerSyncGaps:  make(map[string]string),
		peerURLs:      make(map[string]string),
	}

	// Wire Quorum LeaseManager with shard voters + optional 2-node Witness.
	e.leases = coord.NewLeaseManager(coordWriteDB, coordReadDB, coord.LeaseConfig{
		ClusterID:     cfg.ClusterID,
		SelfNodeID:    cfg.NodeID,
		TTL:           time.Duration(cfg.Lease.TTLMs) * time.Millisecond,
		RenewInterval: time.Duration(cfg.Lease.RenewIntervalMs) * time.Millisecond,
		GuardWindow:   time.Duration(cfg.Lease.GuardMs) * time.Millisecond,
		Clock:         clk,
		Transport:     tr,
		Lifecycle:     lc,
		Voters:        e.shardVoters,
	})

	// Wire BlobStore SPI.
	drv := opts.BlobDriver
	if drv == nil {
		rootDir := cfg.Blob.RootDir
		if strings.TrimSpace(rootDir) == "" {
			rootDir = filepath.Join(".", "data", "cluster_blobs")
		}
		var err error
		drv, err = blob.NewLocalFSDriver(rootDir)
		if err != nil {
			return nil, fmt.Errorf("init blob driver: %w", err)
		}
	}
	bwBPS := int64(cfg.Blob.MaxSyncBandwidthMbps) * 1024 * 1024 / 8
	e.blobs = blob.NewPeerReplicatedStore(
		drv,
		tr,
		&sqlBlobReplicaIndex{writeDB: coordWriteDB, readDB: coordReadDB, clock: clk},
		e.blobPeers,
		blob.Config{
			SelfNodeID:          cfg.NodeID,
			ReplicationFactor:   cfg.Blob.ReplicationFactor,
			MaxSyncBandwidthBPS: bwBPS,
		},
	)

	// Load known peer public keys into Signer.
	e.refreshPeerKeys(ctx)
	lc.SetState(initialState)
	return e, nil
}

// RegisterDatabase attaches a SQLite database (main or secondary DB like mobile_state / skillhub)
// to the unified CDC Engine, installing triggers and optionally enforcing the Strict Coverage Gate.
func (e *Engine) RegisterDatabase(ctx context.Context, dbID string, writeDB, readDB *sql.DB, policies []cdc.TableSyncPolicy, strictCoverage bool) (*cdc.Domain, error) {
	dom, err := cdc.NewDomain(ctx, writeDB, readDB, cdc.DomainConfig{
		DBID:             dbID,
		NodeID:           e.cfg.NodeID,
		ShardID:          e.cfg.ShardID,
		Policies:         policies,
		Clock:            e.clock,
		Offloader:        &engineBlobOffloader{store: e.blobs},
		OffloadThreshold: e.cfg.Sync.OffloadThresholdByte,
		StrictCoverage:   strictCoverage,
	})
	if err != nil {
		return nil, err
	}
	dom.OnTableApplied("cluster_nodes", func(_ cdc.AppliedEvent) {
		e.refreshPeerKeys(context.Background())
	})
	e.domMu.Lock()
	e.domains[dbID] = dom
	e.domMu.Unlock()
	return dom, nil
}

// Domain returns a registered CDC Domain by dbID ("main", "mobile_state", ...).
func (e *Engine) Domain(dbID string) *cdc.Domain {
	e.domMu.RLock()
	d := e.domains[dbID]
	e.domMu.RUnlock()
	return d
}

// Accessors for upper Hub / HubCenter modules (zero intrusion).
func (e *Engine) Config() Config                        { return e.cfg }
func (e *Engine) Lifecycle() *coord.LifecycleController { return e.lifecycle }
func (e *Engine) Membership() *coord.MembershipStore    { return e.membership }
func (e *Engine) Leases() *coord.LeaseManager           { return e.leases }
func (e *Engine) SoftState() *mesh.SoftStateStore       { return e.softState }
func (e *Engine) Relay() *mesh.TopicRelay               { return e.relay }
func (e *Engine) Blobs() *blob.PeerReplicatedStore      { return e.blobs }
func (e *Engine) Signer() *wire.Signer                  { return e.signer }

// PeerAdvertiseURL returns the cached advertise URL for an enabled peer nodeID in O(1),
// refreshing from membership storage only on cache miss (hot-path safe for WS/IM relays).
func (e *Engine) PeerAdvertiseURL(ctx context.Context, nodeID string) string {
	if e == nil || nodeID == "" {
		return ""
	}
	e.peerURLMu.RLock()
	u := e.peerURLs[nodeID]
	e.peerURLMu.RUnlock()
	if u != "" {
		return u
	}
	e.refreshPeerKeys(ctx)
	e.peerURLMu.RLock()
	u = e.peerURLs[nodeID]
	e.peerURLMu.RUnlock()
	return u
}

func (e *Engine) refreshPeerKeys(ctx context.Context) {
	nodes, err := e.membership.ListNodes(ctx, e.cfg.ClusterID)
	if err != nil {
		return
	}
	urls := make(map[string]string, len(nodes))
	for _, n := range nodes {
		if n.Enabled && n.AdvertiseURL != "" {
			urls[n.NodeID] = n.AdvertiseURL
		}
		if len(n.PublicKeyDER) > 0 {
			if pub, err := wire.ParsePublicKeyDER(n.PublicKeyDER); err == nil {
				e.signer.SetPeerPublicKey(n.NodeID, pub)
			}
		}
	}
	e.peerURLMu.Lock()
	e.peerURLs = urls
	e.peerURLMu.Unlock()
}

func (e *Engine) exchangeKeyWithPeer(ctx context.Context, peer coord.NodeRecord) {
	if peer.AdvertiseURL == "" || peer.NodeID == "" || peer.NodeID == e.cfg.NodeID {
		return
	}
	selfRec := coord.NodeRecord{
		ClusterID:    e.cfg.ClusterID,
		ShardID:      e.cfg.ShardID,
		NodeID:       e.cfg.NodeID,
		NodeName:     e.cfg.NodeName,
		FQDN:         e.cfg.SelfFQDN,
		AdvertiseURL: e.cfg.AdvertiseURL,
		PublicURL:    e.cfg.PublicURL,
		Role:         coord.NodeRole(e.cfg.Role),
		State:        e.lifecycle.State(),
		Priority:     e.selfPriority(),
		PublicKeyDER: e.keys.PublicKeyDER,
		Enabled:      true,
	}
	body, err := json.Marshal(selfRec)
	if err != nil {
		return
	}
	resp, err := e.transport.Do(ctx, peer.NodeID, peer.AdvertiseURL, http.MethodPost, "/api/internal/cluster/membership/join", body, "application/json")
	if err != nil || resp.StatusCode != http.StatusOK {
		return
	}
	var nodes []coord.NodeRecord
	if err := json.Unmarshal(resp.Body, &nodes); err != nil {
		return
	}
	for _, n := range nodes {
		n.NodeID = strings.TrimSpace(n.NodeID)
		if n.NodeID == "" || n.NodeID == e.cfg.NodeID {
			continue
		}
		if n.ClusterID != "" && n.ClusterID != e.cfg.ClusterID {
			continue
		}
		if len(n.PublicKeyDER) > 0 {
			if _, err := wire.ParsePublicKeyDER(n.PublicKeyDER); err != nil {
				continue
			}
			n.ClusterID = e.cfg.ClusterID
			_ = e.membership.UpsertNode(ctx, n)
		}
	}
	e.refreshPeerKeys(ctx)
}

func splitWitnessURL(raw string) (origin string, votePath string) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw, ""
	}
	origin = u.Scheme + "://" + u.Host
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		votePath = u.RequestURI()
	}
	return origin, votePath
}

func (e *Engine) shardVoters() []coord.VoterEndpoint {
	nodes, _ := e.membership.ListNodes(context.Background(), e.cfg.ClusterID)
	var out []coord.VoterEndpoint
	for _, n := range nodes {
		if n.ShardID == e.cfg.ShardID && n.Role.IsVoter() && n.State != coord.StateJoining {
			out = append(out, coord.VoterEndpoint{
				NodeID:       n.NodeID,
				AdvertiseURL: n.AdvertiseURL,
				IsWitness:    n.Role == coord.RoleWitness,
			})
		}
	}
	if wOrigin, wPath := splitWitnessURL(e.cfg.Lease.WitnessURL); wOrigin != "" {
		out = append(out, coord.VoterEndpoint{
			NodeID:       "witness",
			AdvertiseURL: wOrigin,
			VotePath:     wPath,
			AuthToken:    strings.TrimSpace(e.cfg.Lease.WitnessAuthToken),
			IsWitness:    true,
		})
	}
	return out
}

func (e *Engine) blobPeers() []blob.PeerEndpoint {
	nodes, _ := e.membership.ListNodes(context.Background(), e.cfg.ClusterID)
	var out []blob.PeerEndpoint
	for _, n := range nodes {
		if n.NodeID != e.cfg.NodeID && n.ShardID == e.cfg.ShardID && n.AdvertiseURL != "" && n.Role != coord.RoleWitness {
			out = append(out, blob.PeerEndpoint{NodeID: n.NodeID, AdvertiseURL: n.AdvertiseURL})
		}
	}
	return out
}

func (e *Engine) allPeers(ctx context.Context) []coord.NodeRecord {
	nodes, _ := e.membership.ListNodes(ctx, e.cfg.ClusterID)
	var out []coord.NodeRecord
	for _, n := range nodes {
		if n.NodeID != e.cfg.NodeID && n.AdvertiseURL != "" {
			out = append(out, n)
		}
	}
	return out
}

// SyncOnce promotes local dirty writes across all registered databases, pulls deltas
// concurrently from peers (handling incarnation resets and multi-page catch-up),
// replays deferred FKs, and gossips soft-state.
func (e *Engine) SyncOnce(ctx context.Context) error {
	return e.syncWithPageBudget(ctx, 20)
}

func (e *Engine) probeWitnessHealth(ctx context.Context, peerID, baseURL string) bool {
	resp, err := e.transport.Do(ctx, peerID, baseURL, http.MethodGet, "/api/client/quality", nil, "")
	if err == nil && resp.StatusCode == http.StatusOK {
		return true
	}
	if err == nil && resp.StatusCode == http.StatusNotFound {
		if resp2, err2 := e.transport.Do(ctx, peerID, baseURL, http.MethodGet, "/healthz", nil, ""); err2 == nil && resp2.StatusCode == http.StatusOK {
			return true
		}
	}
	return false
}

func (e *Engine) syncWithPageBudget(ctx context.Context, maxPages int) error {
	e.refreshPeerKeys(ctx)
	peers := e.allPeers(ctx)

	e.domMu.RLock()
	domList := make([]*cdc.Domain, 0, len(e.domains))
	for _, d := range e.domains {
		domList = append(domList, d)
	}
	e.domMu.RUnlock()

	for _, dom := range domList {
		_, _ = dom.PromoteDirty(ctx)
		_, _, _ = dom.ReplayPendingFK(ctx)
	}

	// Count shard voters (self only if voter + deduplicated remote shard voters + optional witness).
	var reachableVoters atomic.Int32
	seenVoters := make(map[string]struct{})
	if coord.NodeRole(e.cfg.Role).IsVoter() && e.lifecycle.State() != coord.StateJoining {
		reachableVoters.Store(1)
		seenVoters[e.cfg.NodeID] = struct{}{}
	}
	for _, v := range e.shardVoters() {
		if v.NodeID == "" || v.NodeID == e.cfg.NodeID {
			continue
		}
		seenVoters[v.NodeID] = struct{}{}
	}
	totalVoters := len(seenVoters)

	// Sync peers concurrently so one slow/unreachable peer never stalls healthy peers.
	var peerWG sync.WaitGroup
	for _, peer := range peers {
		peer := peer
		peerWG.Add(1)
		go func() {
			defer peerWG.Done()
			// Static YAML cluster cold-boot handshake: if we have not pinned this peer's
			// Ed25519 public key yet, exchange keys over ClusterSecret-authenticated
			// /api/internal/cluster/membership/join before the first CDC pull.
			if len(peer.PublicKeyDER) == 0 {
				e.exchangeKeyWithPeer(ctx, peer)
			}
			peerOK := true
			if peer.Role == coord.RoleWitness {
				// Witness nodes are lightweight lease voters without business CDC domains.
				peerOK = e.probeWitnessHealth(ctx, peer.NodeID, peer.AdvertiseURL)
			} else {
				for _, dom := range domList {
					planes := []cdc.Plane{cdc.PlaneGlobal}
					if peer.ShardID == e.cfg.ShardID {
						planes = append(planes, cdc.PlaneShard)
					}
					for _, plane := range planes {
						if err := e.pullFromPeer(ctx, dom, peer, plane, maxPages); err != nil {
							peerOK = false
						}
					}
				}
				// Gossip soft-state (presence / viewer subs) over memory mesh.
				if err := e.gossipSoftState(ctx, peer); err != nil {
					peerOK = false
				}
			}
			e.peerHealthMu.Lock()
			e.peerHealthy[peer.NodeID] = peerOK
			e.peerHealthMu.Unlock()

			if peerOK && peer.ShardID == e.cfg.ShardID && peer.Role.IsVoter() && peer.State != coord.StateJoining {
				reachableVoters.Add(1)
			}
		}()
	}

	// Check Witness reachability in parallel if configured (2-node cluster tie-breaker).
	// Probe /api/client/quality first (HubCenter / cluster Witness), falling back to /healthz
	// for lightweight standalone Witness deployments.
	if wOrigin, _ := splitWitnessURL(e.cfg.Lease.WitnessURL); wOrigin != "" {
		peerWG.Add(1)
		go func() {
			defer peerWG.Done()
			if e.probeWitnessHealth(ctx, "witness", wOrigin) {
				reachableVoters.Add(1)
			}
		}()
	}

	peerWG.Wait()
	if totalVoters > 0 {
		e.lifecycle.EvaluateQuorum(int(reachableVoters.Load()), totalVoters)
	}
	return nil
}

func (e *Engine) pullFromPeer(ctx context.Context, dom *cdc.Domain, peer coord.NodeRecord, plane cdc.Plane, maxPages int) error {
	if maxPages <= 0 {
		maxPages = 1000
	}
	for page := 0; page < maxPages; page++ {
		prevInc, afterSeq, err := dom.GetPeerCursor(ctx, peer.NodeID, plane, peer.ShardID)
		if err != nil {
			return err
		}
		path := fmt.Sprintf("/api/internal/cluster/cdc/pull?db_id=%s&plane=%s&shard_id=%s&after_seq=%d&limit=%d&ack_seq=%d",
			url.QueryEscape(dom.DBID()), url.QueryEscape(string(plane)), url.QueryEscape(peer.ShardID),
			afterSeq, e.cfg.Sync.PullBatchSize, afterSeq)

		resp, err := e.transport.Do(ctx, peer.NodeID, peer.AdvertiseURL, http.MethodGet, path, nil, "")
		if err != nil {
			_, _ = dom.UpdatePeerCursor(ctx, peer.NodeID, plane, peer.ShardID, prevInc, afterSeq, err.Error())
			return err
		}
		if resp.StatusCode != http.StatusOK {
			errMsg := fmt.Sprintf("pull status %d", resp.StatusCode)
			_, _ = dom.UpdatePeerCursor(ctx, peer.NodeID, plane, peer.ShardID, prevInc, afterSeq, errMsg)
			return errors.New(errMsg)
		}
		batch, err := wire.DecodeBatch(resp.Body)
		if err != nil {
			_, _ = dom.UpdatePeerCursor(ctx, peer.NodeID, plane, peer.ShardID, prevInc, afterSeq, "decode batch: "+err.Error())
			return err
		}
		// Detect peer backup/restore incarnation reset: rewind cursor to 0 and continue loop!
		gapKey := dom.DBID() + ":" + peer.NodeID + ":" + string(plane)
		if prevInc > 0 && batch.DBIncarnationID > 0 && prevInc != batch.DBIncarnationID {
			e.peerHealthMu.Lock()
			delete(e.peerSyncGaps, gapKey)
			e.peerHealthMu.Unlock()
			if afterSeq > 0 {
				_, _ = dom.UpdatePeerCursor(ctx, peer.NodeID, plane, peer.ShardID, batch.DBIncarnationID, 0, "")
				continue
			}
		}
		gapMsg := ""
		if afterSeq > 0 && batch.MinSeq > afterSeq+1 {
			gapMsg = fmt.Sprintf("cdc_log_gap: after_seq=%d < peer_min_seq=%d (snapshot resync recommended)", afterSeq, batch.MinSeq)
			e.peerHealthMu.Lock()
			e.peerSyncGaps[gapKey] = gapMsg
			e.peerHealthMu.Unlock()
		}
		newAfterSeq := afterSeq
		if len(batch.Frames) > 0 {
			if _, err := dom.ApplyBatch(ctx, batch, cdc.P2IncrementalApply); err != nil {
				return err
			}
			lastSeq := batch.Frames[len(batch.Frames)-1].LocalSeq
			if lastSeq > newAfterSeq {
				newAfterSeq = lastSeq
			}
		}
		if !batch.HasMore && batch.MaxSeq > newAfterSeq {
			// Trailing skipped entries (e.g. retired tables) reached EOF: advance cursor cleanly.
			newAfterSeq = batch.MaxSeq
		}
		if _, err := dom.UpdatePeerCursor(ctx, peer.NodeID, plane, peer.ShardID, batch.DBIncarnationID, newAfterSeq, gapMsg); err != nil {
			return err
		}
		if afterSeq == 0 && gapMsg == "" {
			// Full catch-up / cursor reset from 0 succeeded cleanly: clear any prior gap alert.
			e.peerHealthMu.Lock()
			delete(e.peerSyncGaps, gapKey)
			e.peerHealthMu.Unlock()
		}
		if !batch.HasMore || newAfterSeq == afterSeq {
			return nil
		}
	}
	return nil
}

func (e *Engine) gossipSoftState(ctx context.Context, peer coord.NodeRecord) error {
	local := e.softState.ExportLocal()
	body, err := json.Marshal(local)
	if err != nil {
		return err
	}
	resp, err := e.transport.Do(ctx, peer.NodeID, peer.AdvertiseURL, http.MethodPost, "/api/internal/cluster/mesh/gossip", body, "application/json")
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("gossip status %d", resp.StatusCode)
	}
	var remote []mesh.SoftEntry
	if err := json.Unmarshal(resp.Body, &remote); err != nil {
		return fmt.Errorf("decode gossip response: %w", err)
	}
	if len(remote) > 0 {
		filtered := remote[:0]
		for _, entry := range remote {
			if entry.OwnerNodeID == peer.NodeID {
				filtered = append(filtered, entry)
			}
		}
		if len(filtered) > 0 {
			e.softState.MergeRemote(filtered)
		}
	}
	return nil
}

// CommitQuorumSync executes a Lock-Free Pre-Commit Quorum Sync (RPO=0, zero ghost commits)
// for high-value tables (orders, billing ledger, grants, credentials).
func (e *Engine) CommitQuorumSync(ctx context.Context, dbID string, fr wire.RowFrame) error {
	if !e.lifecycle.CanAcceptSensitiveWrite() {
		return fmt.Errorf("node in state %s cannot accept QuorumSync write", e.lifecycle.State())
	}
	dom := e.Domain(dbID)
	if dom == nil {
		return fmt.Errorf("unknown cdc domain %q", dbID)
	}
	return dom.PrepareAndCommitQuorumSync(ctx, fr, func(qCtx context.Context, batch *wire.BatchWireFrame) error {
		return e.replicateBatchToShardQuorum(qCtx, dbID, batch)
	})
}

func (e *Engine) replicateBatchToShardQuorum(ctx context.Context, dbID string, batch *wire.BatchWireFrame) error {
	peers := e.allPeers(ctx)
	var shardPeers []coord.NodeRecord
	for _, p := range peers {
		// Only full data replicas (active/standby) store replicated rows; Witness/Worker/Edge do not.
		if p.ShardID == e.cfg.ShardID && (p.Role == coord.RoleActive || p.Role == coord.RoleStandby) && p.State != coord.StateJoining {
			shardPeers = append(shardPeers, p)
		}
	}
	total := len(shardPeers) + 1 // self + shard data replica peers
	quorum := total/2 + 1
	neededPeers := quorum - 1
	if neededPeers <= 0 {
		return nil
	}

	raw, err := wire.EncodeBatch(batch, true)
	if err != nil {
		return err
	}
	path := "/api/internal/cluster/cdc/push?db_id=" + url.QueryEscape(dbID) + "&priority=p1"
	pushCtx, cancelPush := context.WithCancel(ctx)
	defer cancelPush()
	ackCh := make(chan error, len(shardPeers))
	for _, p := range shardPeers {
		p := p
		go func() {
			resp, err := e.transport.Do(pushCtx, p.NodeID, p.AdvertiseURL, http.MethodPost, path, raw, "application/octet-stream")
			if err != nil {
				ackCh <- err
				return
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				ackCh <- fmt.Errorf("peer %s push status %d", p.NodeID, resp.StatusCode)
				return
			}
			if len(resp.Body) > 0 {
				var applyRes cdc.ApplyResult
				if err := json.Unmarshal(resp.Body, &applyRes); err != nil {
					ackCh <- fmt.Errorf("peer %s invalid quorum ack body: %w", p.NodeID, err)
					return
				}
				if applyRes.DLQ > 0 || applyRes.Quarantined > 0 {
					ackCh <- fmt.Errorf("peer %s rejected quorum frame (dlq=%d quarantined=%d)", p.NodeID, applyRes.DLQ, applyRes.Quarantined)
					return
				}
			}
			ackCh <- nil
		}()
	}

	acks := 0
	var lastErr error
	for i := 0; i < len(shardPeers); i++ {
		if err := <-ackCh; err == nil {
			acks++
			if acks >= neededPeers {
				return nil
			}
		} else {
			lastErr = err
		}
		remaining := len(shardPeers) - 1 - i
		if acks+remaining < neededPeers {
			break
		}
	}
	return fmt.Errorf("quorum acks %d/%d insufficient (last=%v)", acks+1, quorum, lastErr)
}

func defaultRolePriority(role coord.NodeRole) int {
	if role == coord.RoleStandby {
		return 50
	}
	return 100
}

func (e *Engine) selfPriority() int {
	prio := defaultRolePriority(coord.NodeRole(e.cfg.Role))
	for _, nc := range e.cfg.Nodes {
		if strings.TrimSpace(nc.NodeID) == e.cfg.NodeID && nc.Priority > 0 {
			return nc.Priority
		}
	}
	return prio
}

// JoinViaSeed dynamically joins this node into a running cluster via any healthy seed URL
// (zero cluster-wide YAML edits or restarts required).
func (e *Engine) JoinViaSeed(ctx context.Context, seedURL string) ([]coord.NodeRecord, error) {
	prevState := e.lifecycle.State()
	if prevState == coord.StateDraining {
		return nil, errors.New("cannot join cluster while node is draining")
	}
	initialState := prevState
	if prevState == coord.StateBootstrapping || prevState == coord.StateJoining {
		initialState = coord.StateJoining
		e.lifecycle.SetState(coord.StateJoining)
	}
	reqRec := coord.NodeRecord{
		ClusterID:    e.cfg.ClusterID,
		ShardID:      e.cfg.ShardID,
		NodeID:       e.cfg.NodeID,
		NodeName:     e.cfg.NodeName,
		FQDN:         e.cfg.SelfFQDN,
		AdvertiseURL: e.cfg.AdvertiseURL,
		PublicURL:    e.cfg.PublicURL,
		Role:         coord.NodeRole(e.cfg.Role),
		State:        initialState,
		Priority:     e.selfPriority(),
		PublicKeyDER: e.keys.PublicKeyDER,
		Enabled:      true,
	}
	body, err := json.Marshal(reqRec)
	if err != nil {
		return nil, err
	}
	seedKey := "seed:" + strings.TrimRight(strings.TrimSpace(seedURL), "/")
	resp, err := e.transport.Do(ctx, seedKey, seedURL, http.MethodPost, "/api/internal/cluster/membership/join", body, "application/json")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("seed join rejected with status %d: %s", resp.StatusCode, string(resp.Body))
	}
	var nodes []coord.NodeRecord
	if err := json.Unmarshal(resp.Body, &nodes); err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if strings.TrimSpace(n.NodeID) == "" || n.NodeID == e.cfg.NodeID {
			continue
		}
		if n.ClusterID != "" && n.ClusterID != e.cfg.ClusterID {
			continue
		}
		n.ClusterID = e.cfg.ClusterID
		_ = e.membership.UpsertNode(ctx, n)
	}
	e.refreshPeerKeys(ctx)

	// Drain full backlog from peers before promoting to Active.
	if err := e.syncWithPageBudget(ctx, 1000); err != nil {
		return nodes, err
	}
	// If this node owns CDC domains and remote data peers exist, require at least one
	// remote data peer to have synced cleanly before promoting Joining -> Active so a
	// failed initial pull never advertises an empty node as StateActive.
	e.domMu.RLock()
	hasDomains := len(e.domains) > 0
	e.domMu.RUnlock()
	if hasDomains && coord.NodeRole(e.cfg.Role) != coord.RoleWitness {
		remoteDataPeers := 0
		syncedDataPeers := 0
		e.peerHealthMu.RLock()
		for _, n := range nodes {
			if n.NodeID != "" && n.NodeID != e.cfg.NodeID && n.AdvertiseURL != "" && n.Role != coord.RoleWitness {
				remoteDataPeers++
				if e.peerHealthy[n.NodeID] {
					syncedDataPeers++
				}
			}
		}
		e.peerHealthMu.RUnlock()
		if remoteDataPeers > 0 && syncedDataPeers == 0 {
			return nodes, fmt.Errorf("initial backlog sync failed across all %d remote data peers", remoteDataPeers)
		}
	}
	if initialState == coord.StateJoining {
		e.lifecycle.SetState(coord.StateActive)
	}
	finalState := e.lifecycle.State()
	_ = e.membership.SetNodeState(ctx, e.cfg.ClusterID, e.cfg.NodeID, finalState, finalState == coord.StateDraining, true)

	// Announce current healthy state back to the seed and all discovered peers so they
	// immediately upgrade this node from joining -> active for quorum voting & client routing.
	reqRec.State = finalState
	if activeBody, mErr := json.Marshal(reqRec); mErr == nil {
		announced := make(map[string]bool)
		normSeed := strings.TrimRight(strings.TrimSpace(seedURL), "/")
		if normSeed != "" {
			announced[normSeed] = true
			_, _ = e.transport.Do(ctx, seedKey, seedURL, http.MethodPost, "/api/internal/cluster/membership/join", activeBody, "application/json")
		}
		for _, n := range nodes {
			adv := strings.TrimRight(strings.TrimSpace(n.AdvertiseURL), "/")
			if n.NodeID == e.cfg.NodeID || adv == "" || announced[adv] {
				continue
			}
			announced[adv] = true
			_, _ = e.transport.Do(ctx, n.NodeID, adv, http.MethodPost, "/api/internal/cluster/membership/join", activeBody, "application/json")
		}
	}
	return nodes, nil
}

// Drain executes the 4-step zero-downtime Graceful Drain sequence:
//  1. Mark node draining & routable=false (stop new client traffic)
//  2. Release all held Quorum Leases immediately (<100ms handoff to siblings)
//  3. Promote & flush the unacked local CDC tail up to MaxSeq to healthy peers
//  4. Invoke onCloseClientSockets so connected WS clients receive close(1001) and switch in <500ms
func (e *Engine) Drain(ctx context.Context, onCloseClientSockets func()) error {
	e.lifecycle.SetState(coord.StateDraining)
	_ = e.membership.SetNodeState(ctx, e.cfg.ClusterID, e.cfg.NodeID, coord.StateDraining, true, true)
	e.leases.DropAllLocalLeases()

	// Flush pending dirty writes (unacked tail up to MaxSeq) to at least one healthy peer.
	e.domMu.RLock()
	domList := make([]*cdc.Domain, 0, len(e.domains))
	for _, d := range e.domains {
		domList = append(domList, d)
	}
	e.domMu.RUnlock()

	peers := e.allPeers(ctx)
	globalPeerIDs := make([]string, 0, len(peers))
	shardPeerIDs := make([]string, 0, len(peers))
	for _, p := range peers {
		if p.Role == coord.RoleWitness {
			continue
		}
		globalPeerIDs = append(globalPeerIDs, p.NodeID)
		if p.ShardID == e.cfg.ShardID {
			shardPeerIDs = append(shardPeerIDs, p.NodeID)
		}
	}
	drainSpan := int64(e.cfg.Sync.PullBatchSize) * 10
	if drainSpan < 500 {
		drainSpan = 500
	}
	for _, dom := range domList {
		_, _ = dom.PromoteDirty(ctx)
		for _, plane := range []cdc.Plane{cdc.PlaneGlobal, cdc.PlaneShard} {
			targetPeerIDs := globalPeerIDs
			if plane == cdc.PlaneShard {
				targetPeerIDs = shardPeerIDs
			}
			afterSeq := dom.MinUnackedSeq(ctx, plane, e.cfg.ShardID, targetPeerIDs, drainSpan)
			for page := 0; page < 50; page++ {
				batch, err := dom.ReadPullBatch(ctx, plane, e.cfg.ShardID, afterSeq, e.cfg.Sync.PullBatchSize)
				if err != nil || len(batch.Frames) == 0 {
					break
				}
				raw, err := wire.EncodeBatch(batch, true)
				if err != nil {
					break
				}
				path := "/api/internal/cluster/cdc/push?db_id=" + url.QueryEscape(dom.DBID())
				// Push concurrently to ALL eligible data peers because remote ApplyBatch suppresses
				// CDC triggers — pushing to only one peer would leave other siblings missing
				// this draining node's final tail if it stays down or is decommissioned.
				var targets []coord.NodeRecord
				for _, p := range peers {
					if p.Role == coord.RoleWitness {
						continue
					}
					if plane == cdc.PlaneShard && p.ShardID != e.cfg.ShardID {
						continue
					}
					targets = append(targets, p)
				}
				if len(targets) == 0 {
					break
				}
				pushCtx, cancelPush := context.WithTimeout(ctx, 3*time.Second)
				var pushOK atomic.Bool
				var pushWG sync.WaitGroup
				for _, p := range targets {
					p := p
					pushWG.Add(1)
					go func() {
						defer pushWG.Done()
						resp, err := e.transport.Do(pushCtx, p.NodeID, p.AdvertiseURL, http.MethodPost, path, raw, "application/octet-stream")
						if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
							pushOK.Store(true)
						}
					}()
				}
				pushWG.Wait()
				cancelPush()
				if !pushOK.Load() {
					break
				}
				lastSeq := batch.Frames[len(batch.Frames)-1].LocalSeq
				if !batch.HasMore || lastSeq <= afterSeq {
					break
				}
				afterSeq = lastSeq
			}
		}
	}

	if onCloseClientSockets != nil {
		onCloseClientSockets()
	}
	return nil
}

// runMaintenanceOnce prunes acked CDC change-log entries beyond the retained window
// and garbage-collects expired tombstones (advancing tombstone_horizon_ms).
func (e *Engine) runMaintenanceOnce(ctx context.Context) {
	peers := e.allPeers(ctx)
	globalPeers := make([]string, 0, len(peers))
	shardPeers := make([]string, 0, len(peers))
	for _, p := range peers {
		if p.Role == coord.RoleWitness {
			continue
		}
		globalPeers = append(globalPeers, p.NodeID)
		if p.ShardID == e.cfg.ShardID {
			shardPeers = append(shardPeers, p.NodeID)
		}
	}
	lagGraceMs := e.cfg.Sync.PeerLagGraceMinutes * 60 * 1000

	e.domMu.RLock()
	domList := make([]*cdc.Domain, 0, len(e.domains))
	for _, d := range e.domains {
		domList = append(domList, d)
	}
	e.domMu.RUnlock()

	for _, dom := range domList {
		_, _, _ = dom.PruneChangeLog(ctx, cdc.PlaneGlobal, e.cfg.ShardID, globalPeers, e.cfg.Sync.MaxRetainedOps, lagGraceMs, cdc.DefaultTombstoneRetentionMs)
		_, _, _ = dom.PruneChangeLog(ctx, cdc.PlaneShard, e.cfg.ShardID, shardPeers, e.cfg.Sync.MaxRetainedOps, lagGraceMs, cdc.DefaultTombstoneRetentionMs)
	}
}

// Start launches the background periodic CDC sync, soft-state sweep, history pruning,
// and non-blocking Seed-Join retry loop (when SeedURLs are configured).
func (e *Engine) Start(ctx context.Context) {
	if !e.cfg.Enabled {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.runMu.Lock()
	if e.runCancel != nil {
		e.runMu.Unlock()
		return
	}
	runCtx, runCancel := context.WithCancel(ctx)
	e.runCancel = runCancel
	e.runMu.Unlock()

	if len(e.cfg.SeedURLs) > 0 {
		seeds := append([]string(nil), e.cfg.SeedURLs...)
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			backoff := time.Second
			for {
				for _, seed := range seeds {
					if runCtx.Err() != nil || e.lifecycle.State() == coord.StateDraining {
						return
					}
					joinCtx, cancel := context.WithTimeout(runCtx, 10*time.Second)
					_, err := e.JoinViaSeed(joinCtx, seed)
					cancel()
					if err == nil {
						return
					}
				}
				timer := time.NewTimer(backoff)
				select {
				case <-runCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if backoff < 10*time.Second {
					backoff *= 2
					if backoff > 10*time.Second {
						backoff = 10 * time.Second
					}
				}
			}
		}()
	}
	interval := time.Duration(e.cfg.Sync.PullIntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = 3 * time.Second
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		pruneTicker := time.NewTicker(5 * time.Minute)
		defer pruneTicker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				syncCtx, cancel := context.WithTimeout(runCtx, interval*2)
				_ = e.SyncOnce(syncCtx)
				e.softState.SweepExpired()
				cancel()
			case <-pruneTicker.C:
				pruneCtx, cancel := context.WithTimeout(runCtx, 30*time.Second)
				e.runMaintenanceOnce(pruneCtx)
				cancel()
			}
		}
	}()
}

// Stop cancels all in-flight background sync/seed-join workers immediately, releases any
// held Quorum Leases for fast sibling handoff, and closes async blob replicators.
// Safe to call multiple times.
func (e *Engine) Stop() {
	e.runMu.Lock()
	cancel := e.runCancel
	e.runCancel = nil
	e.runMu.Unlock()
	if cancel != nil {
		cancel()
		e.wg.Wait()
	}
	if e.leases != nil {
		e.leases.DropAllLocalLeases()
	}
	if e.blobs != nil {
		e.blobs.Close()
	}
}

// QualityView builds the load-aware /api/client/quality response.
func (e *Engine) QualityView() ClientQualityView {
	activeConns := 0
	if e.activeConnsFn != nil {
		activeConns = e.activeConnsFn()
	}
	if activeConns < 0 {
		activeConns = 0
	}
	maxConns := e.cfg.MaxConnections
	if maxConns <= 0 {
		maxConns = 10000
	}
	state := e.lifecycle.State()
	role := coord.NodeRole(e.cfg.Role)
	routable := e.lifecycle.IsRoutable() && role != coord.RoleWitness && role != coord.RoleWorker
	score := 100
	if !routable {
		score = 0
	} else {
		if state == coord.StateDegraded {
			score -= 10
		}
		loadPenalty := (activeConns * 40) / maxConns
		if loadPenalty > 40 {
			loadPenalty = 40
		}
		score -= loadPenalty
		if score < 1 {
			score = 1
		}
	}
	return ClientQualityView{
		OK:            routable,
		ClusterID:     e.cfg.ClusterID,
		ShardID:       e.cfg.ShardID,
		NodeID:        e.cfg.NodeID,
		NodeName:      e.cfg.NodeName,
		Role:          e.cfg.Role,
		ServiceStatus: string(state),
		QualityScore:  score,
		Routable:      routable,
		ActiveConns:   activeConns,
		MaxConns:      maxConns,
		ServerTime:    e.clock.Now().UTC(),
		TTLSeconds:    30,
	}
}

// EndpointsView builds the unified /api/client/endpoints discovery list.
func (e *Engine) EndpointsView(ctx context.Context) ClientEndpointsView {
	nodes, _ := e.membership.ListNodes(ctx, e.cfg.ClusterID)
	selfQ := e.QualityView()
	items := make([]ClientEndpointItem, 0, len(nodes))
	for _, n := range nodes {
		if n.Role == coord.RoleWitness || n.Role == coord.RoleWorker {
			continue
		}
		baseURL := strings.TrimRight(strings.TrimSpace(n.PublicURL), "/")
		routable := baseURL != "" && n.Enabled && !n.Draining && (n.State == coord.StateActive || n.State == coord.StateDegraded)
		score := 90
		if n.NodeID == e.cfg.NodeID {
			routable = baseURL != "" && selfQ.Routable
			score = selfQ.QualityScore
		} else {
			e.peerHealthMu.RLock()
			if ok, known := e.peerHealthy[n.NodeID]; known && !ok {
				routable = false
			}
			e.peerHealthMu.RUnlock()
			if routable && e.transport != nil && e.transport.CircuitState(n.NodeID) == wire.CircuitOpen {
				routable = false
			}
		}
		if !routable {
			score = 0
		}
		items = append(items, ClientEndpointItem{
			NodeID:       n.NodeID,
			NodeName:     n.NodeName,
			ShardID:      n.ShardID,
			Role:         string(n.Role),
			BaseURL:      baseURL,
			Priority:     n.Priority,
			QualityScore: score,
			Routable:     routable,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Routable != items[j].Routable {
			return items[i].Routable
		}
		if items[i].Priority != items[j].Priority {
			return items[i].Priority > items[j].Priority
		}
		if items[i].QualityScore != items[j].QualityScore {
			return items[i].QualityScore > items[j].QualityScore
		}
		return items[i].NodeID < items[j].NodeID
	})
	return ClientEndpointsView{
		OK:                 true,
		ClusterID:          e.cfg.ClusterID,
		CanonicalPublicURL: e.cfg.CanonicalPublicURL,
		Nodes:              items,
		TTLSeconds:         30,
		ServerTime:         e.clock.Now().UTC(),
	}
}

// AdminStatusView builds the unified cluster control-plane diagnostics snapshot.
func (e *Engine) AdminStatusView(ctx context.Context) AdminStatusView {
	nodes, _ := e.membership.ListNodes(ctx, e.cfg.ClusterID)
	if nodes == nil {
		nodes = []coord.NodeRecord{}
	}
	q := e.QualityView()
	circuits := make(map[string]string, len(nodes))
	for _, n := range nodes {
		if n.NodeID != e.cfg.NodeID && e.transport != nil {
			circuits[n.NodeID] = e.transport.CircuitState(n.NodeID).String()
		}
	}
	incarnations := make(map[string]int64)
	e.domMu.RLock()
	for id, d := range e.domains {
		incarnations[id] = d.IncarnationID()
	}
	e.domMu.RUnlock()

	var syncGaps map[string]string
	e.peerHealthMu.RLock()
	if len(e.peerSyncGaps) > 0 {
		syncGaps = make(map[string]string, len(e.peerSyncGaps))
		for k, v := range e.peerSyncGaps {
			syncGaps[k] = v
		}
	}
	e.peerHealthMu.RUnlock()

	held := e.leases.SnapshotHeld()
	if held == nil {
		held = []coord.HeldLease{}
	}

	return AdminStatusView{
		Enabled:        e.cfg.Enabled,
		ClusterID:      e.cfg.ClusterID,
		ShardID:        e.cfg.ShardID,
		NodeID:         e.cfg.NodeID,
		Role:           e.cfg.Role,
		State:          e.lifecycle.State(),
		Routable:       q.Routable,
		QualityScore:   q.QualityScore,
		ActiveConns:    q.ActiveConns,
		HeldLeases:     held,
		Nodes:          nodes,
		PeerCircuits:   circuits,
		PeerSyncGaps:   syncGaps,
		DBIncarnations: incarnations,
		GeneratedAt:    e.clock.Now().UTC(),
	}
}

func parseInt64Query(q url.Values, key string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(q.Get(key)), 10, 64)
	return v
}
