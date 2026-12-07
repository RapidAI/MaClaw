package desktoppool

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// ServiceCapabilities is what one desktop service reports about itself: the
// device kinds a bot can have there, the images it needs, and the host
// prerequisites - adb and binderfs - that are missing.
//
// The desktopd produces this document (GET /v1/capabilities) and pushes it
// here. The Hub reads it live for the admin panel and keeps the last report
// a service pushed, so an operator still sees what a service said while it
// is unreachable.
//
// The document is the shared one from corelib/desktop: the Hub decodes
// exactly what the service sends, and there is no second schema to drift.
type ServiceCapabilities = desktop.Capabilities

// The parts of the document, under the names the Hub uses.
type (
	ServiceDockerCapability    = desktop.DockerCapability
	ServiceDesktopType         = desktop.DesktopTypeCapability
	ServiceImageCapability     = desktop.ImageCapability
	ServiceADBCapability       = desktop.ADBCapability
	ServiceBinderCapability    = desktop.BinderCapability
	ServiceIsolationCapability = desktop.IsolationCapability
)

// CapabilitiesSettingsKey is where the pushed reports are kept. It is a key
// of its own: the desktop service list stays the list of services.
const CapabilitiesSettingsKey = "desktop_service_capabilities"

type capabilitiesRecord struct {
	Reports map[string]ServiceCapabilities `json:"reports"`
}

func capabilitiesStorageKey(tenantID string) string {
	return storageKey(tenantID) + ":" + CapabilitiesSettingsKey
}

// Capabilities reads one desktop service's report from the service itself.
// The read travels the same way the picture does, so a service behind a node
// tunnel is read through that tunnel.
func (p *Pool) Capabilities(ctx context.Context, tenantID, serverID string) (ServiceCapabilities, error) {
	if p == nil {
		return ServiceCapabilities{}, ErrSettingsUnavailable
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return ServiceCapabilities{}, err
	}
	server, err := serverByID(rec.Servers, serverID)
	if err != nil {
		return ServiceCapabilities{}, err
	}
	server, err = p.stamp(tenantID, server, nil)
	if err != nil {
		return ServiceCapabilities{}, err
	}
	var out ServiceCapabilities
	probeCtx, cancel := context.WithTimeout(ctx, desktopProbeTimeout)
	defer cancel()
	if err := p.call(probeCtx, server, http.MethodGet, "/v1/capabilities", nil, &out); err != nil {
		return ServiceCapabilities{}, err
	}
	return out, nil
}

// ReportCapabilities stores the report one desktop service pushed.
func (p *Pool) ReportCapabilities(ctx context.Context, tenantID, serverID string, caps ServiceCapabilities) error {
	if p == nil || p.System == nil {
		return ErrSettingsUnavailable
	}
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := capabilitiesRecord{Reports: map[string]ServiceCapabilities{}}
	if raw, err := p.System.Get(ctx, capabilitiesStorageKey(tenantID)); err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rec)
	}
	if rec.Reports == nil {
		rec.Reports = map[string]ServiceCapabilities{}
	}
	if caps.At == "" {
		caps.At = time.Now().UTC().Format(time.RFC3339)
	}
	rec.Reports[serverID] = caps
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return p.System.Set(ctx, capabilitiesStorageKey(tenantID), string(raw))
}

// ReportCapabilitiesForNode stores one report for every desktop service
// that runs on that node. A node pushes for its own services; the Hub does
// not have to know which service id belongs to which node.
func (p *Pool) ReportCapabilitiesForNode(ctx context.Context, tenantID, nodeID string, caps ServiceCapabilities) (int, error) {
	if p == nil || p.System == nil {
		return 0, ErrSettingsUnavailable
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return 0, ErrNotFound
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return 0, err
	}
	stored := 0
	for _, server := range rec.Servers {
		if strings.TrimSpace(server.NodeID) != nodeID {
			continue
		}
		if err := p.ReportCapabilities(ctx, tenantID, server.ID, caps); err != nil {
			return stored, err
		}
		stored++
	}
	return stored, nil
}

// StoredCapabilities is the last report a service pushed.
func (p *Pool) StoredCapabilities(ctx context.Context, tenantID, serverID string) (ServiceCapabilities, bool) {
	if p == nil || p.System == nil {
		return ServiceCapabilities{}, false
	}
	raw, err := p.System.Get(ctx, capabilitiesStorageKey(tenantID))
	if err != nil || strings.TrimSpace(raw) == "" {
		return ServiceCapabilities{}, false
	}
	var rec capabilitiesRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ServiceCapabilities{}, false
	}
	caps, ok := rec.Reports[strings.TrimSpace(serverID)]
	return caps, ok
}

// ServiceTokenMatches reports whether token is the API token of that
// desktop service. A service pushes its own report with the token the Hub
// already knows it by.
func (p *Pool) ServiceTokenMatches(ctx context.Context, tenantID, serverID, token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return false
	}
	server, err := serverByID(rec.Servers, serverID)
	if err != nil {
		return false
	}
	stored := strings.TrimSpace(server.AccessToken)
	if stored == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(token)) == 1
}

// CapabilitySummary is the one line an admin reads: what the service can do,
// and what stands in the way.
func CapabilitySummary(caps ServiceCapabilities) string {
	supported := make([]string, 0, len(caps.DesktopTypes))
	missing := make([]string, 0, len(caps.DesktopTypes))
	for _, item := range caps.DesktopTypes {
		if item.Supported {
			supported = append(supported, item.Type)
			continue
		}
		missing = append(missing, fmt.Sprintf("%s: %s", item.Type, item.Reason))
	}
	out := "支持：" + strings.Join(supported, "、")
	if len(missing) > 0 {
		out += "；不可用：" + strings.Join(missing, "；")
	}
	return out
}
