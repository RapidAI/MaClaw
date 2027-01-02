package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/rdprelaymgr"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type rdpRelayHandler struct {
	mgr      *rdprelaymgr.Service
	rc       *remotecontrol.Service
	identity *auth.IdentityService
}

func registerRDPRelays(
	mux *http.ServeMux,
	db *sql.DB,
	requireAdmin func(http.HandlerFunc) http.HandlerFunc,
	identity *auth.IdentityService,
	rc *remotecontrol.Service,
) *rdprelaymgr.Service {
	if db == nil {
		return nil
	}
	mgr, err := rdprelaymgr.New(db, nil)
	if err != nil {
		return nil
	}
	mgr.StartBackgroundLoop(context.Background())
	registerHubBusRDPRelayMgr(mgr)

	// Mount Hub built-in MRDP/3 relay data plane & health endpoint using the shared corelib/rdprelay.Engine.
	mgr.BuiltinEngine().RegisterDataRoutes(mux, "/api/v1/rdp-relay")
	mux.HandleFunc("GET /api/v1/rdp-relay/healthz", mgr.BuiltinEngine().HealthHandler(nil))

	h := rdpRelayHandler{mgr: mgr, rc: rc, identity: identity}

	// User-facing APIs (authenticated via user/machine bearer token).
	mux.HandleFunc("GET /api/remote-control/relays/mine", h.userListMine)
	mux.HandleFunc("POST /api/remote-control/relays/register", h.userRegister)
	mux.HandleFunc("DELETE /api/remote-control/relays/{id}/bind", h.userUnbind)
	mux.HandleFunc("PUT /api/remote-control/relays/{id}/primary", h.userSetPrimary)
	mux.HandleFunc("GET /api/remote-control/relays/{id}/password", h.userRevealPassword)
	mux.HandleFunc("PUT /api/remote-control/relays/{id}/password", h.userRotatePassword)
	mux.HandleFunc("POST /api/remote-control/relays/{id}/resync", h.userResync)
	mux.HandleFunc("POST /api/remote-control/relays/{id}/probe", h.userProbe)
	if rc != nil {
		rc.OnRevoke = func(ctx context.Context, g remotecontrol.Grant) {
			go mgr.KickGrantRemote(context.Background(), g.ID)
		}
		mux.HandleFunc("POST /api/remote-control/grants/{id}/relay-session", h.userPlanSession)
		mux.HandleFunc("POST /api/remote-control/grants/{id}/relay-session/{sid}/dial", h.userDialSession)
	}

	// Admin-facing APIs (Hub Admin "RDP 服务" tab).
	if requireAdmin != nil {
		mux.HandleFunc("GET /api/admin/rdp-relays", requireAdmin(h.adminList))
		mux.HandleFunc("POST /api/admin/rdp-relays/public", requireAdmin(h.adminRegisterPublic))
		mux.HandleFunc("PUT /api/admin/rdp-relays/public/default", requireAdmin(h.adminSetDefaultPublic))
		mux.HandleFunc("PUT /api/admin/rdp-relays/{id}", requireAdmin(h.adminUpdate))
		mux.HandleFunc("DELETE /api/admin/rdp-relays/{id}", requireAdmin(h.adminDelete))
		mux.HandleFunc("GET /api/admin/rdp-relays/{id}/password", requireAdmin(h.adminRevealPassword))
		mux.HandleFunc("PUT /api/admin/rdp-relays/{id}/password", requireAdmin(h.adminRotatePassword))
		mux.HandleFunc("POST /api/admin/rdp-relays/{id}/resync", requireAdmin(h.adminResync))
		mux.HandleFunc("POST /api/admin/rdp-relays/{id}/probe", requireAdmin(h.adminProbe))
		mux.HandleFunc("DELETE /api/admin/rdp-relays/{id}/bindings/{user_id}", requireAdmin(h.adminUnbindUser))
	}
	return mgr
}

func (h rdpRelayHandler) viewer(w http.ResponseWriter, r *http.Request) (*auth.ViewerPrincipal, string, bool) {
	principal, err := authenticateViewerRequest(r, h.identity)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return nil, "", false
	}
	machineID := strings.TrimSpace(r.Header.Get("X-Machine-Id"))
	if machineID == "" {
		machineID = strings.TrimSpace(r.URL.Query().Get("machine_id"))
	}
	return principal, machineID, true
}

func writeRDPRelayError(w http.ResponseWriter, err error) {
	msg := strings.TrimSpace(err.Error())
	switch {
	case errors.Is(err, rdprelaymgr.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该 RDP Relay")
	case errors.Is(err, rdprelaymgr.ErrForbidden):
		writeError(w, http.StatusForbidden, "FORBIDDEN", "无权操作该 RDP Relay")
	case errors.Is(err, rdprelaymgr.ErrInvalidURL):
		writeError(w, http.StatusBadRequest, "INVALID_URL", "Relay 地址格式无效")
	case errors.Is(err, rdprelaymgr.ErrLimitReached):
		writeError(w, http.StatusConflict, "LIMIT_REACHED", "已达到私有 Relay 绑定数量上限")
	case strings.Contains(msg, rdprelay.ErrCodeWeakPassword):
		writeError(w, http.StatusBadRequest, rdprelay.ErrCodeWeakPassword, "注册密码长度至少需要 12 位")
	case strings.Contains(msg, rdprelay.ErrCodeUnauthorized):
		writeError(w, http.StatusUnauthorized, rdprelay.ErrCodeUnauthorized, "注册密码校验失败")
	case strings.Contains(msg, rdprelay.ErrCodeAlreadyPublic):
		writeError(w, http.StatusConflict, rdprelay.ErrCodeAlreadyPublic, "该节点已注册为公有 Relay")
	case strings.Contains(msg, rdprelay.ErrCodeVersionConflict):
		writeError(w, http.StatusConflict, rdprelay.ErrCodeVersionConflict, "注册密码已被并发修改，请刷新后重试")
	case strings.Contains(msg, rdprelay.ErrCodeUnreachable):
		writeError(w, http.StatusBadGateway, rdprelay.ErrCodeUnreachable, "无法连接目标 Relay 服务")
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}

func (h rdpRelayHandler) userListMine(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	relays, pubMode, pubLabel, err := h.mgr.ListForUser(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"relays":             relays,
		"public_mode":        pubMode,
		"public_label":       pubLabel,
		"default_hub_origin": requestOrigin(r),
	})
}

func (h rdpRelayHandler) userRegister(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	var req struct {
		EndpointURL      string `json:"endpoint_url"`
		Name             string `json:"name"`
		RegisterPassword string `json:"register_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	v, err := h.mgr.RegisterPrivate(r.Context(), p.TenantID, p.UserID, req.EndpointURL, req.Name, req.RegisterPassword)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) userUnbind(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	deleteIfOwner := r.URL.Query().Get("delete_if_owner") == "1" || r.URL.Query().Get("delete_if_owner") == "true"
	if err := h.mgr.UnbindUser(r.Context(), p.TenantID, p.UserID, r.PathValue("id"), deleteIfOwner); err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h rdpRelayHandler) userSetPrimary(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	if err := h.mgr.SetPrimary(r.Context(), p.TenantID, p.UserID, r.PathValue("id")); err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h rdpRelayHandler) userRevealPassword(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	pwd, err := h.mgr.RevealPassword(r.Context(), p.TenantID, p.UserID, r.PathValue("id"), false)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"register_password": pwd})
}

func (h rdpRelayHandler) userRotatePassword(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	var req struct {
		NewPassword        string `json:"new_password"`
		RevokeOtherMembers bool   `json:"revoke_other_members"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	ver, err := h.mgr.RotatePassword(r.Context(), p.TenantID, p.UserID, r.PathValue("id"), req.NewPassword, req.RevokeOtherMembers, false)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password_version": ver})
}

func (h rdpRelayHandler) userResync(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	var req struct {
		RegisterPassword string `json:"register_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	v, err := h.mgr.Resync(r.Context(), p.TenantID, p.UserID, r.PathValue("id"), req.RegisterPassword, false)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) userProbe(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.viewer(w, r)
	if !ok {
		return
	}
	v, err := h.mgr.ProbeForUser(r.Context(), p.TenantID, p.UserID, r.PathValue("id"))
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) userPlanSession(w http.ResponseWriter, r *http.Request) {
	p, machineID, ok := h.viewer(w, r)
	if !ok {
		return
	}
	grant, err := h.rc.ActiveGrantForController(r.Context(), p.UserID, machineID, r.PathValue("id"))
	if err != nil {
		writeRemoteControlError(w, err)
		return
	}
	plan, err := h.mgr.PlanSession(r.Context(), p.TenantID, grant.ID, grant.Permission, grant.ControllerUserID, grant.TargetUserID, grant.TargetMachineID, requestOrigin(r))
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	// Cross-Hub: ask the peer Hub via HubBus for its user's private relay candidate
	// (signed locally by the peer Hub; no passwords or keys ever cross Hub boundaries).
	if strings.TrimSpace(grant.TargetHub) != "" {
		if remoteCand, ok := requestRemotePrivateRelayViaHubBus(r.Context(), grant); ok {
			dup := false
			for _, c := range plan.Candidates {
				if strings.EqualFold(strings.TrimRight(c.RelayURL, "/"), strings.TrimRight(remoteCand.RelayURL, "/")) {
					dup = true
					break
				}
			}
			if !dup {
				merged := make([]rdprelaymgr.RouteCandidate, 0, len(plan.Candidates)+1)
				inserted := false
				for _, c := range plan.Candidates {
					if !inserted && c.Mode != "private_relay" {
						merged = append(merged, remoteCand)
						inserted = true
					}
					merged = append(merged, c)
				}
				if !inserted {
					merged = append(merged, remoteCand)
				}
				for i := range merged {
					merged[i].AttemptIdx = i
				}
				plan.Candidates = merged
			}
		}
	}
	writeJSON(w, http.StatusOK, plan)
}

func (h rdpRelayHandler) userDialSession(w http.ResponseWriter, r *http.Request) {
	p, machineID, ok := h.viewer(w, r)
	if !ok {
		return
	}
	grant, err := h.rc.ActiveGrantForController(r.Context(), p.UserID, machineID, r.PathValue("id"))
	if err != nil {
		writeRemoteControlError(w, err)
		return
	}
	var req struct {
		AttemptIdx         int    `json:"attempt_idx"`
		Epoch              int64  `json:"epoch"`
		RelayURL           string `json:"relay_url"`
		TLSCertSHA256      string `json:"tls_cert_sha256"`
		RoomID             string `json:"room_id"`
		HostTicket         string `json:"host_ticket"`
		FallbackReasonCode string `json:"fallback_reason_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	if req.FallbackReasonCode != "" && req.RoomID != "" {
		h.mgr.RecordFallback(r.Context(), req.RoomID, req.FallbackReasonCode)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if req.RelayURL == "" || req.RoomID == "" || req.HostTicket == "" {
		writeError(w, http.StatusBadRequest, "INVALID", "缺少中继拨号参数")
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"grant_id":        grant.ID,
		"epoch":           req.Epoch,
		"relay_url":       req.RelayURL,
		"tls_cert_sha256": req.TLSCertSHA256,
		"room_id":         req.RoomID,
		"host_ticket":     req.HostTicket,
		"permission":      grant.Permission,
	})
	rawRes, err := h.rc.Exec(r.Context(), p.TenantID, p.UserID, machineID, grant.ID, "desktop_relay_dial", payload)
	if err != nil {
		writeRemoteControlError(w, err)
		return
	}
	var targetResp struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if len(rawRes) > 0 {
		_ = json.Unmarshal(rawRes, &targetResp)
	}
	if !targetResp.OK {
		h.mgr.RecordFallback(r.Context(), req.RoomID, targetResp.Reason)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "target_reason": targetResp.Reason})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Admin handlers ---

func adminTenant(r *http.Request) string {
	return store.NormalizeTenantID(strings.TrimSpace(r.URL.Query().Get("tenant_id")))
}

func (h rdpRelayHandler) adminList(w http.ResponseWriter, r *http.Request) {
	tenantID := adminTenant(r)
	pubMode, publicList, privateList, activeSessions, err := h.mgr.ListAdmin(r.Context(), tenantID)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"public_mode":      pubMode,
		"builtin_active":   pubMode == rdprelaymgr.PublicModeHubBuiltin,
		"builtin_rooms":    h.mgr.BuiltinEngine().Stats().ActiveRooms,
		"builtin_max":      h.mgr.BuiltinEngine().Stats().MaxRooms,
		"active_sessions":  activeSessions,
		"public_relays":    publicList,
		"private_relays":   privateList,
	})
}

func (h rdpRelayHandler) adminRegisterPublic(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EndpointURL      string `json:"endpoint_url"`
		Name             string `json:"name"`
		RegisterPassword string `json:"register_password"`
		Priority         int    `json:"priority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	v, err := h.mgr.RegisterPublic(r.Context(), adminTenant(r), "admin", req.EndpointURL, req.Name, req.RegisterPassword, req.Priority)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) adminSetDefaultPublic(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode    string `json:"mode"`
		RelayID string `json:"relay_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	if err := h.mgr.SetDefaultPublic(r.Context(), adminTenant(r), req.Mode, req.RelayID); err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h rdpRelayHandler) adminUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Enabled  *bool  `json:"enabled"`
		Priority *int   `json:"priority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	v, err := h.mgr.UpdateRelay(r.Context(), adminTenant(r), r.PathValue("id"), req.Name, req.Enabled, req.Priority)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) adminDelete(w http.ResponseWriter, r *http.Request) {
	if err := h.mgr.DeleteRelay(r.Context(), adminTenant(r), r.PathValue("id")); err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h rdpRelayHandler) adminRevealPassword(w http.ResponseWriter, r *http.Request) {
	pwd, err := h.mgr.RevealPassword(r.Context(), adminTenant(r), "admin", r.PathValue("id"), true)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"register_password": pwd})
}

func (h rdpRelayHandler) adminRotatePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NewPassword        string `json:"new_password"`
		RevokeOtherMembers bool   `json:"revoke_other_members"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	ver, err := h.mgr.RotatePassword(r.Context(), adminTenant(r), "admin", r.PathValue("id"), req.NewPassword, req.RevokeOtherMembers, true)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password_version": ver})
}

func (h rdpRelayHandler) adminResync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegisterPassword string `json:"register_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID", "请求参数无效")
		return
	}
	v, err := h.mgr.Resync(r.Context(), adminTenant(r), "admin", r.PathValue("id"), req.RegisterPassword, true)
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) adminProbe(w http.ResponseWriter, r *http.Request) {
	v, err := h.mgr.Probe(r.Context(), adminTenant(r), r.PathValue("id"))
	if err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h rdpRelayHandler) adminUnbindUser(w http.ResponseWriter, r *http.Request) {
	if err := h.mgr.AdminUnbindUser(r.Context(), adminTenant(r), r.PathValue("id"), r.PathValue("user_id")); err != nil {
		writeRDPRelayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
