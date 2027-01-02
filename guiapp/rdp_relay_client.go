package guiapp

import (
	"errors"
	"log"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
)

// RDPRelayView mirrors hub/internal/rdprelaymgr.RelayView for Wails bindings.
type RDPRelayView struct {
	ID              string `json:"id"`
	Scope           string `json:"scope"`
	Name            string `json:"name"`
	EndpointURL     string `json:"endpoint_url"`
	EndpointHost    string `json:"endpoint_host"`
	RelayNodeID     string `json:"relay_node_id"`
	TLSCertSHA256   string `json:"tls_cert_sha256,omitempty"`
	OwnerUserID     string `json:"owner_user_id,omitempty"`
	PasswordMasked  string `json:"password_masked"`
	HasPassword     bool   `json:"has_password"`
	PasswordVersion int    `json:"password_version"`
	Enabled         bool   `json:"enabled"`
	HealthStatus    string `json:"health_status"`
	LastRTTMS       int64  `json:"last_rtt_ms"`
	ActiveRooms     int    `json:"active_rooms"`
	MaxRooms        int    `json:"max_rooms"`
	RelayVersion    string `json:"relay_version,omitempty"`
	LastCheckedAt   int64  `json:"last_checked_at"`
	LastErrorCode   string `json:"last_error_code,omitempty"`
	BindingCount    int    `json:"binding_count"`
	MyRole          string `json:"my_role,omitempty"`
	IsPrimary       bool   `json:"is_primary,omitempty"`
}

// RDPRelayMineResponse is returned by ListMyRDPRelays.
type RDPRelayMineResponse struct {
	Relays           []RDPRelayView `json:"relays"`
	PublicMode       string         `json:"public_mode"`
	PublicLabel      string         `json:"public_label"`
	DefaultHubOrigin string         `json:"default_hub_origin"`
}

// RDPRelayCandidate is one ordered transport candidate from Hub.
type RDPRelayCandidate struct {
	AttemptIdx    int    `json:"attempt_idx"`
	Mode          string `json:"mode"`
	RelayID       string `json:"relay_id,omitempty"`
	RelayName     string `json:"relay_name,omitempty"`
	RelayURL      string `json:"relay_url,omitempty"`
	TLSCertSHA256 string `json:"tls_cert_sha256,omitempty"`
	RoomID        string `json:"room_id"`
	ViewerTicket  string `json:"viewer_ticket,omitempty"`
	HostTicket    string `json:"host_ticket,omitempty"`
	Permission    string `json:"permission"`
}

// RDPRelaySessionPlan is returned by PlanRDPRelaySession.
type RDPRelaySessionPlan struct {
	SessionID  string              `json:"session_id"`
	GrantID    string              `json:"grant_id"`
	Permission string              `json:"permission"`
	Candidates []RDPRelayCandidate `json:"candidates"`
}

// ListMyRDPRelays returns the user's bound private relays and active public channel info.
func (a *App) ListMyRDPRelays() (*RDPRelayMineResponse, error) {
	var out RDPRelayMineResponse
	if err := a.remoteControlJSON("GET", "/api/remote-control/relays/mine", nil, &out); err != nil {
		return nil, err
	}
	if out.Relays == nil {
		out.Relays = []RDPRelayView{}
	}
	return &out, nil
}

// RegisterRDPRelay registers a new private relay or joins an existing one shared by password.
func (a *App) RegisterRDPRelay(endpointURL, name, registerPassword string) (*RDPRelayView, error) {
	endpointURL = strings.TrimSpace(endpointURL)
	registerPassword = strings.TrimSpace(registerPassword)
	if endpointURL == "" || registerPassword == "" {
		return nil, errors.New("请填写 Relay 地址和注册密码")
	}
	var out RDPRelayView
	err := a.remoteControlJSON("POST", "/api/remote-control/relays/register", map[string]any{
		"endpoint_url":      endpointURL,
		"name":              strings.TrimSpace(name),
		"register_password": registerPassword,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UnbindRDPRelay unbinds the current user from relayID.
func (a *App) UnbindRDPRelay(relayID string, deleteIfOwner bool) error {
	id := strings.TrimSpace(relayID)
	if id == "" {
		return errors.New("Relay ID 不能为空")
	}
	path := "/api/remote-control/relays/" + url.PathEscape(id) + "/bind"
	if deleteIfOwner {
		path += "?delete_if_owner=1"
	}
	return a.remoteControlJSON("DELETE", path, nil, nil)
}

// SetPrimaryRDPRelay switches the user's active primary private relay.
func (a *App) SetPrimaryRDPRelay(relayID string) error {
	id := strings.TrimSpace(relayID)
	if id == "" {
		return errors.New("Relay ID 不能为空")
	}
	return a.remoteControlJSON("PUT", "/api/remote-control/relays/"+url.PathEscape(id)+"/primary", map[string]any{}, nil)
}

// RevealRDPRelayPassword fetches the plaintext register password for a bound relay.
func (a *App) RevealRDPRelayPassword(relayID string) (string, error) {
	id := strings.TrimSpace(relayID)
	if id == "" {
		return "", errors.New("Relay ID 不能为空")
	}
	var out struct {
		RegisterPassword string `json:"register_password"`
	}
	if err := a.remoteControlJSON("GET", "/api/remote-control/relays/"+url.PathEscape(id)+"/password", nil, &out); err != nil {
		return "", err
	}
	return out.RegisterPassword, nil
}

// RotateRDPRelayPassword updates the register password on the remote relay and Hub (Owner only).
func (a *App) RotateRDPRelayPassword(relayID, newPassword string, revokeOtherMembers bool) (int, error) {
	id := strings.TrimSpace(relayID)
	newPassword = strings.TrimSpace(newPassword)
	if id == "" || len(newPassword) < 12 {
		return 0, errors.New("新注册密码长度至少需要 12 位")
	}
	var out struct {
		PasswordVersion int `json:"password_version"`
	}
	err := a.remoteControlJSON("PUT", "/api/remote-control/relays/"+url.PathEscape(id)+"/password", map[string]any{
		"new_password":         newPassword,
		"revoke_other_members": revokeOtherMembers,
	}, &out)
	if err != nil {
		return 0, err
	}
	return out.PasswordVersion, nil
}

// ResyncRDPRelay re-verifies a relay whose password or cert was manually reset.
func (a *App) ResyncRDPRelay(relayID, registerPassword string) (*RDPRelayView, error) {
	id := strings.TrimSpace(relayID)
	registerPassword = strings.TrimSpace(registerPassword)
	if id == "" || registerPassword == "" {
		return nil, errors.New("请填写节点当前的注册密码")
	}
	var out RDPRelayView
	err := a.remoteControlJSON("POST", "/api/remote-control/relays/"+url.PathEscape(id)+"/resync", map[string]any{
		"register_password": registerPassword,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ProbeRDPRelay triggers an immediate Hub-to-relay health check.
func (a *App) ProbeRDPRelay(relayID string) (*RDPRelayView, error) {
	id := strings.TrimSpace(relayID)
	if id == "" {
		return nil, errors.New("Relay ID 不能为空")
	}
	var out RDPRelayView
	if err := a.remoteControlJSON("POST", "/api/remote-control/relays/"+url.PathEscape(id)+"/probe", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PlanRDPRelaySession asks Hub for the ordered relay fallback route list and tickets.
func (a *App) PlanRDPRelaySession(grantID string) (*RDPRelaySessionPlan, error) {
	id := strings.TrimSpace(grantID)
	if id == "" {
		return nil, errors.New("授权 ID 不能为空")
	}
	var out RDPRelaySessionPlan
	if err := a.remoteControlJSON("POST", "/api/remote-control/grants/"+url.PathEscape(id)+"/relay-session", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RDPRelaySessionStartResult is returned to RemoteDesktopViewport when opening a session.
type RDPRelaySessionStartResult struct {
	OK           bool   `json:"ok"`
	LocalURL     string `json:"local_url,omitempty"`
	Mode         string `json:"mode,omitempty"`
	RelayName    string `json:"relay_name,omitempty"`
	RoomID       string `json:"room_id,omitempty"`
	FallbackFrom string `json:"fallback_from,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

var (
	ctrlRelayMu      sync.Mutex
	ctrlRelayProxies = make(map[string]*LocalRelayProxy)
	ctrlRelayEpoch   atomic.Int64
)

// CloseRDPRelaySession shuts down the local loopback relay proxy for grantID.
func (a *App) CloseRDPRelaySession(grantID string) {
	id := strings.TrimSpace(grantID)
	ctrlRelayMu.Lock()
	p := ctrlRelayProxies[id]
	delete(ctrlRelayProxies, id)
	ctrlRelayMu.Unlock()
	if p != nil {
		p.Close()
	}
}

// StartRDPRelaySession executes controller-driven multi-tier relay selection
// (private_relay -> public_relay -> hub_builtin) with short-circuit fallback
// when the controlled desktop reports rdpd_unavailable.
func (a *App) StartRDPRelaySession(grantID string) (*RDPRelaySessionStartResult, error) {
	id := strings.TrimSpace(grantID)
	if id == "" {
		return &RDPRelaySessionStartResult{OK: false, Reason: "missing_grant_id"}, nil
	}
	plan, err := a.PlanRDPRelaySession(id)
	if err != nil || plan == nil || len(plan.Candidates) == 0 {
		reason := "plan_failed"
		if err != nil {
			reason = err.Error()
		}
		return &RDPRelaySessionStartResult{OK: false, Reason: reason}, nil
	}
	dialPath := "/api/remote-control/grants/" + url.PathEscape(id) + "/relay-session/" + url.PathEscape(plan.SessionID) + "/dial"
	var firstFailedMode string
	for _, cand := range plan.Candidates {
		if cand.RelayURL == "" || cand.RoomID == "" || cand.ViewerTicket == "" || cand.HostTicket == "" {
			continue
		}
		epoch := ctrlRelayEpoch.Add(1)
		proxy, localURL, pErr := StartLocalRelayProxy(cand.RelayURL, cand.TLSCertSHA256, cand.RoomID, cand.ViewerTicket)
		if pErr != nil {
			if firstFailedMode == "" {
				firstFailedMode = cand.Mode
			}
			_ = a.remoteControlJSON("POST", dialPath, map[string]any{
				"attempt_idx":          cand.AttemptIdx,
				"room_id":              cand.RoomID,
				"fallback_reason_code": "ERR_RELAY_UNREACHABLE",
			}, nil)
			continue
		}
		var dialResp struct {
			OK           bool   `json:"ok"`
			TargetReason string `json:"target_reason"`
		}
		dErr := a.remoteControlJSON("POST", dialPath, map[string]any{
			"attempt_idx":     cand.AttemptIdx,
			"epoch":           epoch,
			"relay_url":       cand.RelayURL,
			"tls_cert_sha256": cand.TLSCertSHA256,
			"room_id":         cand.RoomID,
			"host_ticket":     cand.HostTicket,
		}, &dialResp)
		if dErr != nil || !dialResp.OK {
			proxy.Close()
			log.Printf("[rdp-relay-ctrl] dial failed grant=%s mode=%s room=%s target_reason=%s err=%v", id, cand.Mode, cand.RoomID, dialResp.TargetReason, dErr)
			if dialResp.TargetReason == "rdpd_unavailable" {
				// Short-circuit all remaining MRDP/3 relay candidates immediately.
				return &RDPRelaySessionStartResult{OK: false, Reason: "rdpd_unavailable"}, nil
			}
			if firstFailedMode == "" {
				firstFailedMode = cand.Mode
			}
			continue
		}
		a.CloseRDPRelaySession(id)
		ctrlRelayMu.Lock()
		ctrlRelayProxies[id] = proxy
		ctrlRelayMu.Unlock()
		log.Printf("[rdp-relay-ctrl] session started grant=%s mode=%s relay=%s room=%s fallback_from=%s", id, cand.Mode, cand.RelayName, cand.RoomID, firstFailedMode)
		return &RDPRelaySessionStartResult{
			OK:           true,
			LocalURL:     localURL,
			Mode:         cand.Mode,
			RelayName:    cand.RelayName,
			RoomID:       cand.RoomID,
			FallbackFrom: firstFailedMode,
		}, nil
	}
	return &RDPRelaySessionStartResult{OK: false, Reason: "all_relays_unavailable"}, nil
}
