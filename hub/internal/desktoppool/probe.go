package desktoppool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Picture reasons an administrator reads in the panel. They are codes, not
// sentences: the admin page turns them into localized text.
const (
	// PictureReasonOK means the picture address can be fetched now.
	PictureReasonOK = "ok"
	// PictureReasonNodeOffline means the node's tunnel is down.
	PictureReasonNodeOffline = "node_offline"
	// PictureReasonNoNode means the service is direct: whether the picture
	// works depends on the address its desktopd publishes.
	PictureReasonNoNode = "no_node"
	// PictureReasonBaseUndiallable means the service's own address is a
	// loopback one, so the Hub cannot even call the desktopd.
	PictureReasonBaseUndiallable = "base_undialable"
	// PictureReasonUnreachable means the desktopd did not answer.
	PictureReasonUnreachable = "unreachable"
	// PictureReasonPublishedUndiallable means the desktopd publishes a
	// loopback address and nothing rewrites it onto a node tunnel.
	PictureReasonPublishedUndiallable = "published_undialable"
	// PictureReasonOldDesktopd means the desktopd answered but does not
	// report which address it publishes.
	PictureReasonOldDesktopd = "old_desktopd"
)

// Where a service's picture address comes from.
const (
	// PictureOriginNode is a node tunnel: the Hub rewrites the desktopd's
	// address onto the node's virtual host.
	PictureOriginNode = "node"
	// PictureOriginDirect is a plain address the Hub dials as it is.
	PictureOriginDirect = "direct"
)

// desktopProbeTimeout bounds one status read. The admin waits for it, and
// a desktop that never answers must not hold the page open.
const desktopProbeTimeout = 8 * time.Second

// ServerHealth is one desktop service's live state.
type ServerHealth struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	// Reachable reports whether the desktopd answered.
	Reachable bool `json:"reachable"`
	// Detail explains an answer that was not a healthy one.
	Detail string `json:"detail,omitempty"`
	// Version, Commit, and BuiltAt are the desktopd build.
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	BuiltAt string `json:"built_at,omitempty"`
	// PublishedBase is the address the desktopd hands out for a picture.
	PublishedBase string `json:"published_base,omitempty"`
	// PublishIntranet marks a desktop the user installed from the GUI.
	PublishIntranet bool `json:"publish_intranet"`
	// OriginKind says where the picture address comes from.
	OriginKind string `json:"origin_kind"`
	// OriginDialable reports whether the Hub can dial the address.
	OriginDialable bool `json:"origin_dialable"`
	// EffectiveOrigin is the address the picture really travels through.
	EffectiveOrigin string `json:"effective_origin,omitempty"`
	// PictureReady reports whether the picture can be fetched now.
	PictureReady bool `json:"picture_ready"`
	// Reason is one of the picture reason codes.
	Reason string `json:"reason"`
}

// desktopHealth is the part of the desktopd health this pool reads.
type desktopHealth struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	BuiltAt string `json:"built_at"`
	Publish *struct {
		AdvertiseHost string `json:"advertise_host"`
		PublicBase    string `json:"public_base"`
		Intranet      bool   `json:"intranet"`
		Publishable   bool   `json:"publishable"`
		Detail        string `json:"detail"`
	} `json:"publish"`
}

// originDialableURL reports whether the Hub can dial this address.
func originDialableURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	return desktop.DialableOrigin(parsed.Host)
}

// ServiceAddressIsDirect reports whether an address is a plain one the Hub
// can dial, not a node's virtual host. A service that leaves its node needs
// one: the virtual host belongs to the node and never resolves on its own.
func ServiceAddressIsDirect(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return !virtualNodeHost(parsed.Hostname())
}

// ServiceAddressIsDialable reports whether the Hub can call this address.
// A loopback address is the dialer itself: calling it reaches the Hub's own
// port, not the desktop. An unbound service needs an address that answers,
// otherwise the picture stays away for the same reason it did before.
func ServiceAddressIsDialable(raw string) bool {
	return originDialableURL(raw)
}

// baseHost is the host part of an address, without the port.
func baseHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// pictureDiagnosis is the answer without asking the desktop: where the
// picture address comes from, and whether the Hub can fetch it now.
//
// A node-backed service is ready while its tunnel is up: the Hub rewrites
// whatever the desktopd published onto the node virtual host. A direct
// service depends on the address its desktopd publishes, which only a probe
// can tell - an intranet desktopd publishes a loopback address on purpose,
// and nothing rewrites that one.
func pictureDiagnosis(nodeID, baseURL string, nodeOnline bool) (kind string, ready bool, reason string) {
	if strings.TrimSpace(nodeID) != "" {
		if !nodeOnline {
			return PictureOriginNode, false, PictureReasonNodeOffline
		}
		return PictureOriginNode, true, PictureReasonOK
	}
	if !originDialableURL(baseURL) {
		return PictureOriginDirect, false, PictureReasonBaseUndiallable
	}
	return PictureOriginDirect, false, PictureReasonNoNode
}

// ProbeServer asks one desktop service how it is doing. It reads the
// desktopd health through the same transport the picture uses, so a service
// behind a node tunnel is probed through that tunnel.
func (p *Pool) ProbeServer(ctx context.Context, tenantID, serverID string) (ServerHealth, error) {
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return ServerHealth{}, err
	}
	server, err := serverByID(rec.Servers, serverID)
	if err != nil {
		return ServerHealth{}, err
	}
	// The stored record carries no tenant, and the tunnel dialer needs one
	// to find the node. Without it a node of any other tenant reads as
	// offline.
	server, err = p.stamp(tenantID, server, nil)
	if err != nil {
		return ServerHealth{}, err
	}
	out := ServerHealth{ServerID: server.ID, Name: server.Name}
	nodeID := strings.TrimSpace(server.NodeID)
	online := nodeID != "" && p.nodeAvailable(ctx, tenantID, nodeID)
	out.OriginKind, out.PictureReady, out.Reason = pictureDiagnosis(nodeID, server.BaseURL, online)
	if nodeID != "" {
		out.EffectiveOrigin = NodeBaseURL(nodeID)
		out.OriginDialable = true
	}
	probeCtx, cancel := context.WithTimeout(ctx, desktopProbeTimeout)
	defer cancel()
	var health desktopHealth
	if err := p.call(probeCtx, server, http.MethodGet, "/v1/health", nil, &health); err != nil {
		out.Reachable = false
		out.Detail = err.Error()
		if errors.Is(err, ErrNodeOffline) {
			out.Reason = PictureReasonNodeOffline
		} else {
			out.Reason = PictureReasonUnreachable
		}
		return out, nil
	}
	out.Reachable = true
	out.Version = health.Version
	out.Commit = health.Commit
	out.BuiltAt = health.BuiltAt
	if health.Publish != nil {
		out.PublishedBase = health.Publish.PublicBase
		out.PublishIntranet = health.Publish.Intranet
	}
	switch {
	case nodeID != "":
		// The tunnel carries the picture, whatever the desktopd
		// published.
		out.EffectiveOrigin = NodeBaseURL(nodeID)
		out.OriginDialable = true
		out.PictureReady = online
		if out.PictureReady {
			out.Reason = PictureReasonOK
		} else {
			out.Reason = PictureReasonNodeOffline
		}
	case out.PublishedBase == "":
		// An older desktopd does not say which address it publishes.
		out.EffectiveOrigin = server.BaseURL
		out.OriginDialable = originDialableURL(server.BaseURL)
		out.Reason = PictureReasonOldDesktopd
	default:
		out.EffectiveOrigin = out.PublishedBase
		out.OriginDialable = originDialableURL(out.PublishedBase)
		out.PictureReady = out.OriginDialable
		if out.OriginDialable {
			out.Reason = PictureReasonOK
		} else {
			out.Reason = PictureReasonPublishedUndiallable
		}
	}
	return out, nil
}

// BindServerNode binds a desktop service to a node, or takes it off one. A
// bound service is reached through the node tunnel, so its address becomes
// the node virtual host and never a public one.
//
// Unbinding needs a real address: the virtual host belongs to the node, and
// a service that keeps it would point at a name that never resolves.
func (p *Pool) BindServerNode(ctx context.Context, tenantID, serverID, nodeID string) (ServerView, error) {
	nodeID = strings.TrimSpace(nodeID)
	p.mu.Lock()
	defer p.mu.Unlock()
	rec, err := p.load(ctx, tenantID)
	if err != nil {
		return ServerView{}, err
	}
	index := serverIndex(rec.Servers, serverID)
	if index < 0 {
		return ServerView{}, ErrNotFound
	}
	current := rec.Servers[index]
	server := current
	if nodeID == "" {
		if strings.TrimSpace(current.NodeID) == "" {
			return p.viewForServer(ctx, tenantID, current), nil
		}
		if virtualNodeHost(baseHost(current.BaseURL)) || !originDialableURL(current.BaseURL) {
			// The virtual host belongs to the node and never resolves,
			// and a loopback address is the Hub itself. Either one
			// leaves the service without an address it can be
			// reached on.
			return ServerView{}, fmt.Errorf("%w: unbinding a node needs a real service address", ErrInvalidInput)
		}
		server.NodeID = ""
		server.Intranet = false
	} else {
		server.NodeID = nodeID
		server.BaseURL = NodeBaseURL(nodeID)
		server.Intranet = true
	}
	normalized, err := normalizeServer(server, current.AccessToken)
	if err != nil {
		return ServerView{}, err
	}
	normalized.ID = current.ID
	normalized.OwnerUserID = current.OwnerUserID
	normalized.PrevServerID = current.PrevServerID
	// An admin edit does not carry the owner reach record. Keep it.
	normalized.ReachMode = current.ReachMode
	normalized.ReachHost = current.ReachHost
	normalized.ReachPort = current.ReachPort
	normalized.ReachUser = current.ReachUser
	normalized.ReachHostKey = current.ReachHostKey
	normalized.DeployDir = current.DeployDir
	normalized.DesktopdAddr = current.DesktopdAddr
	normalized.DesktopdPort = current.DesktopdPort
	normalized.DesktopdURL = current.DesktopdURL
	rec.Servers[index] = normalized
	if err := p.save(ctx, tenantID, rec); err != nil {
		return ServerView{}, err
	}
	return p.viewForServer(ctx, tenantID, normalized), nil
}

// viewForServer stamps the live tunnel state, the computer's identity, and
// the picture diagnosis onto one service.
func (p *Pool) viewForServer(ctx context.Context, tenantID string, server Server) ServerView {
	view := serverView(server)
	nodeID := strings.TrimSpace(server.NodeID)
	online := false
	if nodeID != "" {
		online = p.nodeAvailable(ctx, tenantID, nodeID)
		view.NodeOnline = online
		view.NodeName, view.HostKind, view.DeviceKind, view.Platform = p.nodeInfo(ctx, tenantID, nodeID)
	}
	view.OriginKind, view.PictureReady, view.PictureReason = pictureDiagnosis(nodeID, server.BaseURL, online)
	return view
}
