package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// edgeSelfDesktopEnabled is HUB_EDGE_NODES plus HUB_EDGE_SELF_DESKTOP not
// "off": users may register their own intranet desktopd from the GUI.
func edgeSelfDesktopEnabled() bool {
	if !edgenode.Enabled() {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("HUB_EDGE_SELF_DESKTOP")), "off")
}

// selfDesktopNode is one desktopd the caller registered. AccessToken is that
// desktopd's own API token: the machine is the caller's, so it is shown to
// them (and only them) for backup.
type selfDesktopNode struct {
	ServerID    string `json:"server_id"`
	NodeID      string `json:"node_id"`
	Name        string `json:"name"`
	Online      bool   `json:"online"`
	Active      bool   `json:"active"`
	AccessToken string `json:"access_token,omitempty"`
	Memory      string `json:"memory,omitempty"`
	CPUs        string `json:"cpus,omitempty"`
	// WithSrv lets clients offer this node as a bot computer without a
	// second lookup; the registry knows it even for nodes installed from
	// another machine. Nil means the registry could not be read, so a
	// client keeps its own flag. False is sent: omitempty on a bool would
	// drop it, and the client would keep treating the machine as having
	// MaClawSrv.
	WithSrv *bool `json:"with_srv,omitempty"`
	// DeviceKind names what the node drives: "macos" for the host desktop
	// of a GUI machine, "ios_simulator" for an iOS simulator on that
	// machine. Empty is a container node.
	DeviceKind string `json:"device_kind,omitempty"`
	// Platform is the host OS reported by a desktop-environment computer
	// (e.g. "windows", "darwin", "linux"), letting clients distinguish a
	// physical Windows machine from a PocketNT Windows container.
	Platform string `json:"platform,omitempty"`
	// NoDesktop marks a private service that runs bots but shows no screen:
	// it has no desktop service of its own, so it cannot be picked as the
	// computer a bot drives. It is still the account's own service.
	NoDesktop bool `json:"no_desktop,omitempty"`
	// Reach is how the owner updates this desktop. It is stored on Hub so
	// another computer signed in to the same account can see it. Online is
	// the live tunnel, not the client's last install job.
	ReachMode    string `json:"reach_mode,omitempty"`
	ReachHost    string `json:"reach_host,omitempty"`
	ReachPort    int    `json:"reach_port,omitempty"`
	ReachUser    string `json:"reach_user,omitempty"`
	ReachHostKey string `json:"reach_host_key,omitempty"`
	DeployDir    string `json:"deploy_dir,omitempty"`
	DesktopdAddr string `json:"desktopd_addr,omitempty"`
	DesktopdPort int    `json:"desktopd_port,omitempty"`
	DesktopdURL  string `json:"desktopd_url,omitempty"`
}

type selfDesktopView struct {
	Enabled bool              `json:"enabled"`
	Nodes   []selfDesktopNode `json:"nodes"`
}

func selfDesktopList(ctx context.Context, pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, tenantID, userID string) (selfDesktopView, error) {
	servers, active, withDesktop, err := pool.OwnedServersWithDesktopNodes(ctx, tenantID, userID)
	if err != nil {
		return selfDesktopView{}, err
	}
	view := selfDesktopView{Enabled: true, Nodes: []selfDesktopNode{}}
	for _, server := range servers {
		entry := selfDesktopNode{
			ServerID:     server.ID,
			NodeID:       server.NodeID,
			Name:         server.Name,
			Online:       broker.Online(server.NodeID),
			Active:       server.ID == active,
			AccessToken:  server.AccessToken,
			Memory:       server.Memory,
			CPUs:         server.CPUs,
			ReachMode:    server.ReachMode,
			ReachHost:    server.ReachHost,
			ReachPort:    server.ReachPort,
			ReachUser:    server.ReachUser,
			ReachHostKey: server.ReachHostKey,
			DeployDir:    server.DeployDir,
			DesktopdAddr: server.DesktopdAddr,
			DesktopdPort: server.DesktopdPort,
			DesktopdURL:  server.DesktopdURL,
		}
		if node, err := reg.Lookup(ctx, server.NodeID); err == nil {
			hasSrv := node.HasSrv
			entry.WithSrv = &hasSrv
			entry.DeviceKind = node.DeviceKind
			entry.Platform = node.Platform
		}
		view.Nodes = append(view.Nodes, entry)
	}
	// A private service without a desktop (私有云端服务) has no desktop
	// service row, so the loop above never sees it. The owner must still
	// find it here: without it the account looks empty even though the node
	// is registered, online and theirs.
	if err := appendOwnServiceNodes(ctx, reg, broker, tenantID, userID, withDesktop, &view); err != nil {
		return selfDesktopView{}, err
	}
	return view, nil
}

// appendOwnServiceNodes adds the caller's own nodes that have no desktop
// service row. Such a node runs bots but shows no screen, so it is marked
// NoDesktop: a client must not offer it as the computer a bot drives, and
// the admin must know that an owner change on it moves the private service
// only.
func appendOwnServiceNodes(ctx context.Context, reg *edgenode.Registry, broker *edgenode.Broker, tenantID, userID string, withDesktop map[string]bool, view *selfDesktopView) error {
	if reg == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	nodes, err := reg.List(ctx, tenantID)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if strings.TrimSpace(node.OwnerUserID) != userID {
			continue
		}
		if withDesktop[node.ID] {
			// The desktop row above already lists this node.
			continue
		}
		hasSrv := node.HasSrv
		view.Nodes = append(view.Nodes, selfDesktopNode{
			NodeID:    node.ID,
			Name:      node.Name,
			Online:    broker.Online(node.ID),
			NoDesktop: true,
			WithSrv:   &hasSrv,
			Platform:  node.Platform,
		})
	}
	return nil
}

// GetSelfDesktopNodesHandler GET /api/v1/bots/desktop-node
func GetSelfDesktopNodesHandler(pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if pool == nil || reg == nil || !edgeSelfDesktopEnabled() {
			writeJSON(w, http.StatusOK, selfDesktopView{Nodes: []selfDesktopNode{}})
			return
		}
		view, err := selfDesktopList(r.Context(), pool, reg, broker, principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PostSelfDesktopCodeHandler POST /api/v1/bots/desktop-node/code {"name"}
// issues a one-time code that registers a desktopd for the caller only.
func PostSelfDesktopCodeHandler(reg *edgenode.Registry, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if reg == nil || !edgeSelfDesktopEnabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "desktop registration is disabled on this hub")
			return
		}
		var in struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid desktop registration")
			return
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = "My desktop"
		}
		code, err := reg.IssueOwnedCode(r.Context(), principal.TenantID, principal.UserID, name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"code": code.Code, "node_id": code.NodeID, "until": code.Until})
	}
}

// PutSelfDesktopActiveHandler PUT /api/v1/bots/desktop-node/{server_id}/active
func PutSelfDesktopActiveHandler(pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || reg == nil || !edgeSelfDesktopEnabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "desktop registration is disabled on this hub")
			return
		}
		before := pool.ResolvedServerID(r.Context(), principal.TenantID, principal.UserID)
		serverID := strings.TrimSpace(r.PathValue("server_id"))
		if err := pool.ActivateOwnedServer(r.Context(), principal.TenantID, principal.UserID, serverID); err != nil {
			writeDesktopError(w, err)
			return
		}
		if before != serverID {
			pool.StopUserOnLater(principal.TenantID, before, principal.UserID)
		}
		pinDesktopChoice(r.Context(), bots, reg, principal.TenantID, principal.UserID, ownedNodeID(r.Context(), pool, principal.TenantID, principal.UserID, serverID))
		view, err := selfDesktopList(r.Context(), pool, reg, broker, principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PutCloudDesktopHandler PUT /api/v1/bots/desktop-node/cloud
// leaves the caller's own desktopd registered and points their desktop at
// the computer they used before it.
func PutCloudDesktopHandler(pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || reg == nil || !edgeSelfDesktopEnabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "desktop registration is disabled on this hub")
			return
		}
		left, err := pool.ReleaseOwnedDesktop(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		if left != "" {
			pool.StopUserOnLater(principal.TenantID, left, principal.UserID)
		}
		pinDesktopChoice(r.Context(), bots, reg, principal.TenantID, principal.UserID, "")
		view, err := selfDesktopList(r.Context(), pool, reg, broker, principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// ownedNodeID is the node behind one of this user's own desktop services.
func ownedNodeID(ctx context.Context, pool *desktoppool.Pool, tenantID, userID, serverID string) string {
	if pool == nil {
		return ""
	}
	servers, _, err := pool.OwnedServers(ctx, tenantID, userID)
	if err != nil {
		return ""
	}
	for _, server := range servers {
		if server.ID == serverID {
			return server.NodeID
		}
	}
	return ""
}

// pinDesktopChoice sends new bots to the node srv when that node has one,
// and back to the public connection when the desktop is the cloud computer
// or a desktopd without srv.
func pinDesktopChoice(ctx context.Context, bots *botmgmt.Service, reg *edgenode.Registry, tenantID, userID, nodeID string) {
	if bots == nil {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID != "" && reg != nil {
		if node, err := reg.Lookup(ctx, nodeID); err == nil && node.HasSrv && !edgeTenantMismatch(node.TenantID, tenantID) {
			if pinErr := bots.PinOwnerNode(ctx, tenantID, userID, nodeID); pinErr == nil {
				return
			}
		}
	}
	// The new desktop cannot host bots. Drop the previous pin so new bots
	// do not keep running on the machine the user just left.
	_ = bots.PinOwnerNode(ctx, tenantID, userID, "")
}

// PutSelfDesktopReachHandler PUT /api/v1/bots/desktop-node/{server_id}/reach
// saves how the owner reaches this desktop, so the same account sees it on
// every computer. The SSH password is not accepted.
func PutSelfDesktopReachHandler(pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || reg == nil || !edgeSelfDesktopEnabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "desktop registration is disabled on this hub")
			return
		}
		var reach desktoppool.DesktopReach
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&reach); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop reach")
			return
		}
		if err := pool.SetOwnedReach(r.Context(), principal.TenantID, principal.UserID, r.PathValue("server_id"), reach); err != nil {
			writeDesktopError(w, err)
			return
		}
		view, err := selfDesktopList(r.Context(), pool, reg, broker, principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteSelfDesktopNodeHandler DELETE /api/v1/self-desktop-nodes/{server_id}
func DeleteSelfDesktopNodeHandler(pool *desktoppool.Pool, reg *edgenode.Registry, broker *edgenode.Broker, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || reg == nil || !edgeSelfDesktopEnabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "desktop registration is disabled on this hub")
			return
		}
		nodeID, err := pool.DetachOwnedServer(r.Context(), principal.TenantID, principal.UserID, r.PathValue("server_id"))
		if err != nil && !errors.Is(err, desktoppool.ErrNotFound) {
			writeDesktopError(w, err)
			return
		}
		if nodeID != "" {
			retireEdgeNodes(r.Context(), reg, broker, bots, principal.TenantID, []string{nodeID})
		}
		view, err := selfDesktopList(r.Context(), pool, reg, broker, principal.TenantID, principal.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// retireEdgeNodes removes nodes of this tenant and closes their links. The
// srv connection and any pins die with the node, as the admin delete path
// does, so nothing is left pointing at a node that no longer exists.
func retireEdgeNodes(ctx context.Context, reg *edgenode.Registry, broker *edgenode.Broker, bots *botmgmt.Service, tenantID string, nodes []string) {
	for _, id := range nodes {
		node, err := reg.Lookup(ctx, id)
		if err != nil || edgeTenantMismatch(node.TenantID, tenantID) || edgeTenantMismatch(tenantID, node.TenantID) {
			continue
		}
		_ = reg.Remove(ctx, id)
		if broker != nil {
			broker.Drop(id)
		}
		if bots != nil {
			_ = bots.ForgetNodeSrv(ctx, node.TenantID, id)
		}
		dropCDPTickets(id)
	}
}

// attachOwnedNode records an enrolled personal node as one more desktop of
// its owner and makes it the active one. The owner's desktop on the service
// they used before is stopped in the background, as an assignment move does.
// ramBytes and logicalCPUs size that desktop from the machine it was
// installed on. Zero keeps the standard size.
func attachOwnedNode(ctx context.Context, pool *desktoppool.Pool, node edgenode.Node, key string, ramBytes uint64, logicalCPUs int) error {
	before := pool.ResolvedServerID(ctx, node.TenantID, node.OwnerUserID)
	server, err := desktoppool.PrepareOwnedResources(desktoppool.Server{
		Name:        node.Name,
		BaseURL:     desktoppool.NodeBaseURL(node.ID),
		AccessToken: strings.TrimSpace(key),
		NodeID:      node.ID,
	}, ramBytes, logicalCPUs)
	if err != nil {
		return err
	}
	view, err := pool.AttachOwnedServer(ctx, node.TenantID, node.OwnerUserID, server)
	if err != nil {
		return err
	}
	if before != view.ID {
		pool.StopUserOnLater(node.TenantID, before, node.OwnerUserID)
	}
	return nil
}
