package desktopd

import (
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// registerMRDPLeaseRoutes mounts desktopd's authoritative MRDP/2 lease query
// and transition endpoints behind the existing bearer authentication check.
func registerMRDPLeaseRoutes(mux *http.ServeMux, svc *Service, authOK func(*http.Request) bool) {
	if mux == nil || svc == nil {
		return
	}
	coord := svc.mrdpLeaseCoordinator()

	mux.HandleFunc("GET /v1/mrdp/lease", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
		botKey := strings.TrimSpace(r.URL.Query().Get("bot_key"))
		if tenantID == "" || userID == "" {
			writeErr(w, http.StatusBadRequest, "tenant_id and user_id are required")
			return
		}
		writeJSON(w, http.StatusOK, coord.Snapshot(r.Context(), tenantID, userID, botKey))
	})

	mux.HandleFunc("POST /v1/mrdp/lease", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			Action   string `json:"action"` // claim_bot | takeover | handback | release
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			BotKey   string `json:"bot_key"`
			ActorID  string `json:"actor_id"`
			BotID    string `json:"bot_id"`
			Reason   string `json:"reason"`
			TTLSec   int    `json:"ttl_sec"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if strings.TrimSpace(in.TenantID) == "" || strings.TrimSpace(in.UserID) == "" {
			writeErr(w, http.StatusBadRequest, "tenant_id and user_id are required")
			return
		}
		ttl := time.Duration(in.TTLSec) * time.Second
		var (
			rec mrdp.LeaseRecord
			err error
		)
		switch strings.TrimSpace(in.Action) {
		case "claim_bot":
			rec, err = coord.ClaimBot(r.Context(), in.TenantID, in.UserID, in.BotKey, in.BotID, ttl)
		case "takeover":
			rec, err = coord.TakeoverHuman(r.Context(), in.TenantID, in.UserID, in.BotKey, in.ActorID, ttl, in.Reason)
		case "handback":
			rec, err = coord.HandbackToBot(r.Context(), in.TenantID, in.UserID, in.BotKey, in.ActorID, in.BotID, ttl)
		case "release":
			rec, err = coord.Release(r.Context(), in.TenantID, in.UserID, in.BotKey, mrdp.RoleHuman, in.ActorID, in.Reason)
		default:
			writeErr(w, http.StatusBadRequest, "unknown lease action")
			return
		}
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})

	// WebRTC single-port signaling endpoints (HubBus control plane forwards offers/revokes here).
	mux.HandleFunc("POST /v1/mrdp/webrtc/offer", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if svc.MRDPWebRTC == nil {
			writeErr(w, http.StatusServiceUnavailable, mrdp.ErrCodecUnsupported)
			return
		}
		var offer mrdp.SignalMessage
		if !decodeBody(w, r, &offer) {
			return
		}
		ans, err := svc.MRDPWebRTC.HandleOffer(r.Context(), offer, nil)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ans)
	})

	mux.HandleFunc("DELETE /v1/mrdp/webrtc/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if svc.MRDPWebRTC != nil {
			svc.MRDPWebRTC.CloseSession(strings.TrimSpace(r.PathValue("id")))
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// HubBus real-time revocation endpoint: atomically releases the SQLite lease
	// and closes any live WebRTC PeerConnection.
	mux.HandleFunc("POST /v1/mrdp/revoke", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID  string `json:"tenant_id"`
			UserID    string `json:"user_id"`
			BotKey    string `json:"bot_key"`
			SessionID string `json:"session_id"`
			ActorID   string `json:"actor_id"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if strings.TrimSpace(in.TenantID) == "" || strings.TrimSpace(in.UserID) == "" {
			writeErr(w, http.StatusBadRequest, "tenant_id and user_id are required")
			return
		}
		rec, err := svc.RevokeMRDPSession(r.Context(), in.TenantID, in.UserID, in.BotKey, in.SessionID, in.ActorID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})
}

var defaultMRDPLeases = NewMRDPLeaseCoordinator(nil)

func (s *Service) mrdpLeaseCoordinator() *MRDPLeaseCoordinator {
	if s != nil && s.MRDPLeases != nil {
		return s.MRDPLeases
	}
	return defaultMRDPLeases
}
