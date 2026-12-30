package cluster

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/mesh"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// RegisterRoutes mounts all unified internal cluster endpoints, public client discovery
// endpoints (/api/client/quality, /api/client/endpoints), and admin control endpoints.
// adminAuth wraps /api/admin/cluster/* (optional in unit tests if nil).
func (e *Engine) RegisterRoutes(mux *http.ServeMux, adminAuth func(http.Handler) http.Handler, onDrainWS func()) {
	// Internal peer-to-peer endpoints (authenticated via Ed25519 V2 body-bound signature + Nonce).
	mux.Handle("/api/internal/cluster/cdc/push", e.peerAuth(false, http.HandlerFunc(e.handleCDCPush)))
	mux.Handle("/api/internal/cluster/cdc/pull", e.peerAuth(false, http.HandlerFunc(e.handleCDCPull)))
	mux.Handle("/api/internal/cluster/cdc/snapshot", e.peerAuth(false, http.HandlerFunc(e.handleCDCSnapshot)))
	mux.Handle("/api/internal/cluster/lease/vote", e.peerAuth(true, http.HandlerFunc(e.leases.HandleHTTP)))
	mux.Handle("/api/internal/cluster/relay/rpc", e.peerAuth(false, http.HandlerFunc(e.relay.HandleHTTP)))
	mux.Handle("/api/internal/cluster/mesh/gossip", e.peerAuth(false, http.HandlerFunc(e.handleMeshGossip)))
	mux.Handle("/api/internal/cluster/blob", e.peerAuth(false, http.HandlerFunc(e.blobs.HandleHTTP)))
	// Join allows unknown or rotated peer Ed25519 key (still strictly verified by ClusterSecret HMAC + Nonce + key proof-of-possession).
	mux.Handle("/api/internal/cluster/membership/join", e.peerAuthJoin(http.HandlerFunc(e.handleMembershipJoin)))
	mux.Handle("/api/internal/cluster/membership/leave", e.peerAuth(false, http.HandlerFunc(e.handleMembershipLeave)))

	// Public client discovery & load-aware health endpoints (shared protocol for Hub & Hub Center).
	mux.HandleFunc("/api/client/quality", e.handleClientQuality)
	mux.HandleFunc("/api/client/endpoints", e.handleClientEndpoints)

	// Admin control plane endpoints.
	wrapAdmin := func(h http.HandlerFunc) http.Handler {
		if adminAuth != nil {
			return adminAuth(h)
		}
		return h
	}
	mux.Handle("/api/admin/cluster/status", wrapAdmin(e.handleAdminStatus))
	mux.Handle("/api/admin/cluster/drain", wrapAdmin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := e.Drain(r.Context(), onDrainWS); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "state": e.lifecycle.State()})
	}))
}

func (e *Engine) peerAuth(allowUnknownKey bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, wire.MaxBatchDecodeBytes+1))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		if int64(len(body)) > wire.MaxBatchDecodeBytes {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if e.signer != nil {
			if _, err := e.signer.VerifyRequest(r, body, allowUnknownKey); err != nil {
				http.Error(w, "cluster peer auth failed: "+err.Error(), http.StatusUnauthorized)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

func (e *Engine) peerAuthJoin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, wire.MaxBatchDecodeBytes+1))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		if int64(len(body)) > wire.MaxBatchDecodeBytes {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if e.signer != nil {
			if _, err := e.signer.VerifyJoinRequest(r, body); err != nil {
				http.Error(w, "cluster join auth failed: "+err.Error(), http.StatusUnauthorized)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

func (e *Engine) handleCDCPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dbID := strings.TrimSpace(r.URL.Query().Get("db_id"))
	if dbID == "" {
		dbID = "main"
	}
	dom := e.Domain(dbID)
	if dom == nil {
		http.Error(w, "unknown db_id", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	batch, err := wire.DecodeBatch(body)
	if err != nil {
		http.Error(w, "decode batch: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Promote any unpromoted local dirty writes first so Causal Dirty-vs-Apply
	// compares against real HLC row clocks before remote push frames land.
	_, _ = dom.PromoteDirty(r.Context())
	prio := cdc.P2IncrementalApply
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("priority")), "p1") {
		prio = cdc.P1ForegroundWrite
	}
	res, err := dom.ApplyBatch(r.Context(), batch, prio)
	if err != nil {
		http.Error(w, "apply batch: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (e *Engine) handleCDCPull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	dbID := strings.TrimSpace(q.Get("db_id"))
	if dbID == "" {
		dbID = "main"
	}
	dom := e.Domain(dbID)
	if dom == nil {
		http.Error(w, "unknown db_id", http.StatusNotFound)
		return
	}
	plane := cdc.Plane(strings.ToLower(strings.TrimSpace(q.Get("plane"))))
	if plane == "" {
		plane = cdc.PlaneShard
	}
	if plane != cdc.PlaneGlobal && plane != cdc.PlaneShard {
		http.Error(w, "invalid plane", http.StatusBadRequest)
		return
	}
	shardID := strings.TrimSpace(q.Get("shard_id"))
	if shardID == "" {
		shardID = e.cfg.ShardID
	}
	afterSeq := parseInt64Query(q, "after_seq")
	if afterSeq < 0 {
		afterSeq = 0
	}
	ackSeq := parseInt64Query(q, "ack_seq")
	if ackSeq < 0 {
		ackSeq = 0
	}
	limit := int(parseInt64Query(q, "limit"))
	if limit <= 0 {
		limit = e.cfg.Sync.PullBatchSize
	}
	maxLimit := e.cfg.Sync.PullBatchSize * 4
	if maxLimit < 5000 {
		maxLimit = 5000
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	if peerID := strings.TrimSpace(r.Header.Get(wire.HeaderNodeID)); peerID != "" && ackSeq > 0 {
		_ = dom.RecordPeerAck(r.Context(), peerID, plane, shardID, ackSeq, int(wire.WireProtocolVersion))
	}

	_, _ = dom.PromoteDirty(r.Context())
	batch, err := dom.ReadPullBatch(r.Context(), plane, shardID, afterSeq, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raw, err := wire.EncodeBatch(batch, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (e *Engine) handleCDCSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dbID := strings.TrimSpace(r.URL.Query().Get("db_id"))
	if dbID == "" {
		dbID = "main"
	}
	dom := e.Domain(dbID)
	if dom == nil {
		http.Error(w, "unknown db_id", http.StatusNotFound)
		return
	}
	tmpDir, err := os.MkdirTemp("", "cluster-snap-*")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(tmpDir)

	snapPath := filepath.Join(tmpDir, "snapshot.db")
	info, err := dom.ExportOnlineSnapshot(r.Context(), snapPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	f, err := os.Open(info.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Cluster-Snapshot-Cut-Seq", strconv.FormatInt(info.CutSeq, 10))
	w.Header().Set("X-Cluster-DB-Incarnation", strconv.FormatInt(info.DBIncarnationID, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (e *Engine) handleMeshGossip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var remote []mesh.SoftEntry
	if err := json.NewDecoder(r.Body).Decode(&remote); err != nil {
		http.Error(w, "invalid gossip payload", http.StatusBadRequest)
		return
	}
	// Bind soft-state ownership to the authenticated peer sender (direct peer ExportLocal
	// gossip) so a faulty/rogue peer cannot forge or delete another node's device presence.
	if authNode := strings.TrimSpace(r.Header.Get(wire.HeaderNodeID)); authNode != "" && len(remote) > 0 {
		filtered := remote[:0]
		for _, entry := range remote {
			if entry.OwnerNodeID == authNode {
				filtered = append(filtered, entry)
			}
		}
		remote = filtered
	}
	e.softState.MergeRemote(remote)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(e.softState.ExportLocal())
}

func (e *Engine) handleMembershipJoin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read join body failed", http.StatusBadRequest)
		return
	}
	var rec coord.NodeRecord
	if err := json.Unmarshal(rawBody, &rec); err != nil {
		http.Error(w, "invalid join payload", http.StatusBadRequest)
		return
	}
	rec.ClusterID = strings.TrimSpace(rec.ClusterID)
	rec.NodeID = strings.TrimSpace(rec.NodeID)
	rec.NodeName = strings.TrimSpace(rec.NodeName)
	rec.ShardID = strings.TrimSpace(rec.ShardID)
	rec.FQDN = strings.ToLower(strings.TrimSpace(rec.FQDN))
	rec.AdvertiseURL = strings.TrimRight(strings.TrimSpace(rec.AdvertiseURL), "/")
	rec.PublicURL = strings.TrimRight(strings.TrimSpace(rec.PublicURL), "/")
	rec.Role = coord.NodeRole(strings.ToLower(strings.TrimSpace(string(rec.Role))))
	rec.State = coord.NodeState(strings.ToLower(strings.TrimSpace(string(rec.State))))
	if rec.ClusterID != e.cfg.ClusterID || rec.NodeID == "" {
		http.Error(w, "invalid cluster_id or node_id", http.StatusBadRequest)
		return
	}
	if authNode := strings.TrimSpace(r.Header.Get(wire.HeaderNodeID)); authNode != "" && authNode != rec.NodeID {
		http.Error(w, "node_id does not match authenticated sender", http.StatusForbidden)
		return
	}
	if rec.Role != "" {
		switch rec.Role {
		case coord.RoleActive, coord.RoleStandby, coord.RoleGatewayEdge, coord.RoleWorker, coord.RoleWitness:
		default:
			http.Error(w, "invalid node role", http.StatusBadRequest)
			return
		}
	}
	if rec.State != "" {
		switch rec.State {
		case coord.StateBootstrapping, coord.StateJoining, coord.StateActive, coord.StateDegraded, coord.StateIsolated, coord.StateDraining:
		default:
			http.Error(w, "invalid node state", http.StatusBadRequest)
			return
		}
	}
	var parsedPub []byte
	if len(rec.PublicKeyDER) > 0 {
		pub, err := wire.ParsePublicKeyDER(rec.PublicKeyDER)
		if err != nil {
			http.Error(w, "invalid public_key_der: "+err.Error(), http.StatusBadRequest)
			return
		}
		if e.signer != nil && strings.TrimSpace(r.Header.Get(wire.HeaderSignatureV2)) != "" {
			if err := e.signer.VerifyKeyProofOfPossession(r, rawBody, pub); err != nil {
				http.Error(w, "public_key_der proof-of-possession failed: "+err.Error(), http.StatusUnauthorized)
				return
			}
		} else if e.signer != nil && e.signer.ClusterSecret != "" {
			http.Error(w, "missing ed25519 signature proving possession of public_key_der", http.StatusUnauthorized)
			return
		}
		parsedPub = pub
	}
	rec.Enabled = true
	if rec.Role == "" {
		rec.Role = coord.RoleActive
	}
	if rec.ShardID == "" {
		rec.ShardID = "shard-0"
	}
	if rec.NodeName == "" {
		rec.NodeName = rec.NodeID
	}
	if rec.PublicURL == "" {
		rec.PublicURL = rec.AdvertiseURL
	}
	if rec.AdvertiseURL == "" {
		rec.AdvertiseURL = rec.PublicURL
	}
	if rec.State == "" {
		rec.State = coord.StateJoining
	}
	if rec.State == coord.StateDraining {
		rec.Draining = true
	}
	if rec.Priority <= 0 {
		rec.Priority = defaultRolePriority(rec.Role)
	}
	if err := e.membership.UpsertNode(r.Context(), rec); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(parsedPub) > 0 && e.signer != nil {
		e.signer.SetPeerPublicKey(rec.NodeID, parsedPub)
	}
	e.refreshPeerKeys(r.Context())
	nodes, err := e.membership.ListNodes(r.Context(), e.cfg.ClusterID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if nodes == nil {
		nodes = []coord.NodeRecord{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(nodes)
}

func (e *Engine) handleMembershipLeave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		NodeID string `json:"node_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid leave payload", http.StatusBadRequest)
		return
	}
	req.NodeID = strings.TrimSpace(req.NodeID)
	if req.NodeID == "" {
		http.Error(w, "invalid leave payload", http.StatusBadRequest)
		return
	}
	if authNode := strings.TrimSpace(r.Header.Get(wire.HeaderNodeID)); authNode != "" && authNode != req.NodeID {
		http.Error(w, "node_id does not match authenticated sender", http.StatusForbidden)
		return
	}
	if err := e.membership.SetNodeState(r.Context(), e.cfg.ClusterID, req.NodeID, coord.StateDraining, true, false); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	e.refreshPeerKeys(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (e *Engine) handleClientQuality(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(e.QualityView())
}

func (e *Engine) handleClientEndpoints(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(e.EndpointsView(r.Context()))
}

func (e *Engine) handleAdminStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(e.AdminStatusView(r.Context()))
}
