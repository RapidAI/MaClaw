package clusterbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/mesh"
)

const (
	// PresenceNamespaceDevice tracks which Hub node currently holds a desktop/edge WS connection.
	PresenceNamespaceDevice = "device_presence"
	// TopicMachineSend delivers a message to a machine connected on a peer Hub node.
	TopicMachineSend = "ws.machine.send"
	// TopicIMAgentResponse routes a desktop im.agent_response back to the originating Hub node.
	TopicIMAgentResponse = "im.agent_response"
	// TopicIMAgentProgress routes a desktop im.agent_progress back to the originating Hub node.
	TopicIMAgentProgress = "im.agent_progress"
	// TopicIMOutboundDeliver routes a proactive/reply IM delivery to the node holding that IM lease.
	TopicIMOutboundDeliver = "im.outbound.deliver"
	// LeaseCenterReporter elects a single Hub node per cluster to send aggregate HubCenter syncs.
	LeaseCenterReporter = "cluster:center_reporter"
)

// MachineSendPayload is carried over TopicMachineSend.
type MachineSendPayload struct {
	MachineID string          `json:"machine_id"`
	Message   json.RawMessage `json:"message"`
}

// IMProgressPayload is carried over TopicIMAgentProgress.
type IMProgressPayload struct {
	RequestID string `json:"request_id"`
	Text      string `json:"text"`
}

// IMDeliverPayload is carried over TopicIMOutboundDeliver.
type IMDeliverPayload struct {
	TenantID    string `json:"tenant_id"`
	Platform    string `json:"platform"`
	UserID      string `json:"user_id"`
	PlatformUID string `json:"platform_uid"`
	Text        string `json:"text"`
}

// RelayHandlers connects incoming cluster mesh RPC topics to local Hub subsystems.
type RelayHandlers struct {
	// DeliverLocalMachine delivers a decoded JSON WS message to a locally connected machine only.
	DeliverLocalMachine func(machineID string, msg any) error
	// HandleLocalAgentResponse handles an im.agent_response routed back to this originating node.
	HandleLocalAgentResponse func(requestID string, raw json.RawMessage)
	// HandleLocalAgentProgress handles an im.agent_progress routed back to this originating node.
	HandleLocalAgentProgress func(requestID string, text string)
	// DeliverLocalIMOutbound delivers an outbound IM message on the node holding that IM lease.
	DeliverLocalIMOutbound func(ctx context.Context, p IMDeliverPayload) error
}

// Bridge connects the business-agnostic corelib/cluster Engine to Hub subsystems
// (WS device runtime, IM router/proactive sender, HubCenter reporter, HTTP routes)
// without intruding on upper business SQL repositories.
type Bridge struct {
	engine *cluster.Engine
}

// NewBridge initializes the Hub cluster Engine, ensures sync_uid columns, registers Hub's
// main SQLite database with the Strict Coverage Gate, and returns a ready Bridge.
// When cfg.Enabled is false, returns (nil, nil) with zero overhead.
func NewBridge(ctx context.Context, writeDB, readDB *sql.DB, cfg cluster.Config, opts cluster.EngineOptions) (*Bridge, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	eng, err := cluster.NewEngine(ctx, writeDB, readDB, cfg, opts)
	if err != nil {
		return nil, err
	}
	if err := cdc.InitClusterSchema(ctx, writeDB); err != nil {
		eng.Stop()
		return nil, fmt.Errorf("init hub cdc schema: %w", err)
	}
	if err := EnsureHubSyncUIDColumns(ctx, writeDB); err != nil {
		eng.Stop()
		return nil, err
	}
	policies, err := filterExistingHubPolicies(ctx, writeDB, HubMainDBPolicies())
	if err != nil {
		eng.Stop()
		return nil, fmt.Errorf("inspect hub tables: %w", err)
	}
	if _, err := eng.RegisterDatabase(ctx, "main", writeDB, readDB, policies, true); err != nil {
		eng.Stop()
		return nil, fmt.Errorf("register hub main cdc domain: %w", err)
	}
	return &Bridge{engine: eng}, nil
}

func filterExistingHubPolicies(ctx context.Context, db *sql.DB, all []cdc.TableSyncPolicy) ([]cdc.TableSyncPolicy, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	existing := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]cdc.TableSyncPolicy, 0, len(all))
	for _, p := range all {
		if existing[p.Table] {
			out = append(out, p)
		}
	}
	return out, nil
}

// Engine returns the underlying unified cluster.Engine.
func (b *Bridge) Engine() *cluster.Engine {
	if b == nil {
		return nil
	}
	return b.engine
}

// Start launches background CDC sync, presence gossip, and async Seed-Join retry if SeedURLs are configured.
func (b *Bridge) Start(ctx context.Context) {
	if b == nil || b.engine == nil {
		return
	}
	b.engine.Start(ctx)
}

// Stop shuts down background cluster loops cleanly.
func (b *Bridge) Stop() {
	if b == nil || b.engine == nil {
		return
	}
	b.engine.Stop()
}

// RegisterHTTPRoutes mounts /api/internal/cluster/*, /api/client/{quality,endpoints}, and /api/admin/cluster/*.
func (b *Bridge) RegisterHTTPRoutes(mux *http.ServeMux, adminAuth func(http.Handler) http.Handler, onDrainWS func()) {
	if b == nil || b.engine == nil || mux == nil {
		return
	}
	b.engine.RegisterRoutes(mux, adminAuth, onDrainWS)
}

// WireRelayHandlers registers the Hub WS/IM cross-node RPC handlers on the cluster TopicRelay.
func (b *Bridge) WireRelayHandlers(h RelayHandlers) {
	if b == nil || b.engine == nil {
		return
	}
	relay := b.engine.Relay()
	if h.DeliverLocalMachine != nil {
		relay.HandleRPC(TopicMachineSend, func(_ context.Context, req mesh.RelayRequest) ([]byte, error) {
			var p MachineSendPayload
			if err := json.Unmarshal(req.Payload, &p); err != nil {
				return nil, fmt.Errorf("decode machine send payload: %w", err)
			}
			p.MachineID = strings.TrimSpace(p.MachineID)
			if p.MachineID == "" {
				return nil, errors.New("machine_id is required")
			}
			var decoded any
			if err := json.Unmarshal(p.Message, &decoded); err != nil {
				return nil, fmt.Errorf("decode ws message: %w", err)
			}
			if err := h.DeliverLocalMachine(p.MachineID, decoded); err != nil {
				return nil, err
			}
			return []byte(`{"ok":true}`), nil
		})
	}
	if h.HandleLocalAgentResponse != nil {
		relay.HandleRPC(TopicIMAgentResponse, func(_ context.Context, req mesh.RelayRequest) ([]byte, error) {
			h.HandleLocalAgentResponse(req.RequestID, json.RawMessage(req.Payload))
			return []byte(`{"ok":true}`), nil
		})
	}
	if h.HandleLocalAgentProgress != nil {
		relay.HandleRPC(TopicIMAgentProgress, func(_ context.Context, req mesh.RelayRequest) ([]byte, error) {
			var p IMProgressPayload
			if err := json.Unmarshal(req.Payload, &p); err != nil {
				return nil, fmt.Errorf("decode progress payload: %w", err)
			}
			rid := p.RequestID
			if rid == "" {
				rid = req.RequestID
			}
			h.HandleLocalAgentProgress(rid, p.Text)
			return []byte(`{"ok":true}`), nil
		})
	}
	if h.DeliverLocalIMOutbound != nil {
		relay.HandleRPC(TopicIMOutboundDeliver, func(ctx context.Context, req mesh.RelayRequest) ([]byte, error) {
			var p IMDeliverPayload
			if err := json.Unmarshal(req.Payload, &p); err != nil {
				return nil, fmt.Errorf("decode im outbound payload: %w", err)
			}
			if err := h.DeliverLocalIMOutbound(ctx, p); err != nil {
				return nil, err
			}
			return []byte(`{"ok":true}`), nil
		})
	}
}

// MarkMachineOnlineLocal records in the zero-disk SoftState mesh that machineID is connected here.
// Byte 0 of the payload stores bitflags (bit 0 = llmConfigured) with zero JSON overhead.
func (b *Bridge) MarkMachineOnlineLocal(machineID string, connEpoch int64, llmConfigured bool) {
	if b == nil || b.engine == nil || machineID == "" {
		return
	}
	var flag byte
	if llmConfigured {
		flag = 1
	}
	b.engine.SoftState().SetLocal(PresenceNamespaceDevice, machineID, connEpoch, []byte{flag}, 90*time.Second)
}

// MarkMachineOfflineLocal clears local presence for machineID.
func (b *Bridge) MarkMachineOfflineLocal(machineID string) {
	if b == nil || b.engine == nil || machineID == "" {
		return
	}
	b.engine.SoftState().DeleteLocal(PresenceNamespaceDevice, machineID)
}

// IsRemoteMachineOnline reports whether machineID is currently known to be online on a peer Hub node
// along with its gossipped LLM readiness flag.
func (b *Bridge) IsRemoteMachineOnline(machineID string) (bool, bool) {
	if b == nil || b.engine == nil || machineID == "" {
		return false, false
	}
	entry, ok := b.engine.SoftState().Get(PresenceNamespaceDevice, machineID)
	if !ok || entry.OwnerNodeID == "" || entry.OwnerNodeID == b.engine.Config().NodeID {
		return false, false
	}
	llmReady := len(entry.Payload) > 0 && (entry.Payload[0]&1) != 0
	return true, llmReady
}

// TagRequestID prefixes rawID with this node's cluster origin tag ("cn:<nodeID>:<rawID>")
// unless it is already origin-tagged.
func (b *Bridge) TagRequestID(rawID string) string {
	if b == nil || b.engine == nil || rawID == "" {
		return rawID
	}
	if _, _, ok := mesh.ParseOriginNode(rawID); ok {
		return rawID
	}
	return mesh.TagRequestID(b.engine.Config().NodeID, rawID)
}

// SendToRemoteMachine forwards a message to the peer Hub node currently holding machineID's WS.
func (b *Bridge) SendToRemoteMachine(ctx context.Context, machineID, requestID string, msg any) error {
	if b == nil || b.engine == nil {
		return errors.New("cluster bridge not active")
	}
	ownerNode := b.engine.SoftState().OwnerNode(PresenceNamespaceDevice, machineID)
	if ownerNode == "" || ownerNode == b.engine.Config().NodeID {
		return errors.New("machine not found on remote cluster node")
	}
	advURL := b.peerAdvertiseURL(ctx, ownerNode)
	if advURL == "" {
		return fmt.Errorf("advertise URL unknown for peer %s", ownerNode)
	}
	rawMsg, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(MachineSendPayload{MachineID: machineID, Message: rawMsg})
	if err != nil {
		return err
	}
	relayReqID := requestID
	if relayReqID == "" {
		relayReqID = fmt.Sprintf("m_%s_%d", machineID, time.Now().UnixNano())
	}
	tagged := b.TagRequestID(relayReqID)
	_, err = b.engine.Relay().CallNode(ctx, ownerNode, advURL, mesh.RelayRequest{
		Topic:     TopicMachineSend,
		RequestID: tagged,
		Payload:   payload,
	})
	return err
}

// RouteAgentResponseBack forwards an im.agent_response back to the originating Hub node when
// requestID carries a remote origin tag ("cn:<nodeID>:<rawID>"). Returns handled=true if routed remotely.
func (b *Bridge) RouteAgentResponseBack(ctx context.Context, requestID string, rawPayload []byte) (handled bool, err error) {
	if b == nil || b.engine == nil {
		return false, nil
	}
	origNode, _, ok := mesh.ParseOriginNode(requestID)
	if !ok || origNode == "" || origNode == b.engine.Config().NodeID {
		return false, nil
	}
	advURL := b.peerAdvertiseURL(ctx, origNode)
	if advURL == "" {
		return true, fmt.Errorf("origin peer %s unreachable", origNode)
	}
	_, err = b.engine.Relay().CallNode(ctx, origNode, advURL, mesh.RelayRequest{
		Topic:     TopicIMAgentResponse,
		RequestID: requestID,
		Payload:   rawPayload,
	})
	return true, err
}

// RouteAgentProgressBack forwards an im.agent_progress back to the originating Hub node when
// requestID carries a remote origin tag ("cn:<nodeID>:<rawID>"). Returns handled=true if routed remotely.
func (b *Bridge) RouteAgentProgressBack(ctx context.Context, requestID, text string) (handled bool, err error) {
	if b == nil || b.engine == nil {
		return false, nil
	}
	origNode, _, ok := mesh.ParseOriginNode(requestID)
	if !ok || origNode == "" || origNode == b.engine.Config().NodeID {
		return false, nil
	}
	advURL := b.peerAdvertiseURL(ctx, origNode)
	if advURL == "" {
		return true, fmt.Errorf("origin peer %s unreachable", origNode)
	}
	payload, err := json.Marshal(IMProgressPayload{RequestID: requestID, Text: text})
	if err != nil {
		return true, err
	}
	_, err = b.engine.Relay().CallNode(ctx, origNode, advURL, mesh.RelayRequest{
		Topic:     TopicIMAgentProgress,
		RequestID: fmt.Sprintf("prog_%s_%d", requestID, time.Now().UnixNano()),
		Payload:   payload,
	})
	return true, err
}

// RunManagedIMChannel runs an exclusive IM bot gateway (Feishu/QQBot/WeCom/DingTalk) under
// a synchronous Quorum Lease so it never double-connects and fails over in <=15s!
func (b *Bridge) RunManagedIMChannel(ctx context.Context, tenantID, platform string, run func(leaseCtx context.Context, fencingToken int64)) {
	if b == nil || b.engine == nil {
		run(ctx, 0)
		return
	}
	leaseKey := fmt.Sprintf("im:%s:%s", strings.TrimSpace(tenantID), strings.TrimSpace(platform))
	b.engine.Leases().RunManaged(ctx, leaseKey, run)
}

// IsCenterReporter reports whether this node currently holds the cluster-wide center_reporter Lease
// (protecting InventoryDigest, SyncUserUsage, and BackupDeviceCredentials from multi-node races),
// actively renewing the lease when held so leadership stays sticky instead of flapping on TTL expiry.
func (b *Bridge) IsCenterReporter(ctx context.Context) bool {
	if b == nil || b.engine == nil {
		return true // single-node mode always reports
	}
	if !b.engine.Lifecycle().CanAcceptSensitiveWrite() {
		return false
	}
	if _, err := b.engine.Leases().AcquireOrRenew(ctx, LeaseCenterReporter); err == nil {
		return true
	} else if errors.Is(err, coord.ErrLeaseBusy) {
		return false
	}
	if !b.engine.Lifecycle().CanAcceptSensitiveWrite() {
		return false
	}
	held, _ := b.engine.Leases().IsHeld(LeaseCenterReporter)
	return held
}

// ClusterDomainsForRegistration returns all unique domains configured for this Hub cluster
// (used when registering multiple domains under one logical hub_id at Hub Center).
func (b *Bridge) ClusterDomainsForRegistration(ctx context.Context) []string {
	if b == nil || b.engine == nil {
		return nil
	}
	cfg := b.engine.Config()
	seen := make(map[string]bool)
	var out []string
	add := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(cfg.CanonicalPublicURL)
	add(cfg.PublicURL)
	for _, d := range cfg.PublicDomains {
		add(d)
	}
	nodes, _ := b.engine.Membership().ListNodes(ctx, cfg.ClusterID)
	for _, n := range nodes {
		if n.Enabled && !n.Draining && n.Role != coord.RoleWitness && n.Role != coord.RoleWorker {
			add(n.PublicURL)
		}
	}
	return out
}

func (b *Bridge) peerAdvertiseURL(ctx context.Context, nodeID string) string {
	return b.engine.PeerAdvertiseURL(ctx, nodeID)
}
