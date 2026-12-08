package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The maclawsrv of a tenant each carry a Hub identity: the Hub address they
// must call and the desktop token that Hub issued. A node that enrolls with
// this Hub leaves its identity here and the Hub hands it to the srv once the
// tunnel is up. An operator can also set it here.
//
// The desktop token never travels through the browser: the admin console
// sends an address, or the name of a node whose token the Hub already
// holds, and the Hub copies it on the server side.

// GetBotSrvHubIdentityAdminHandler GET /api/admin/bots/srv-identity
// lists the maclawsrv of this tenant and the Hub identity each one has.
// With a key in the query it asks that one srv instead: the answer is the
// srv's own, not the Hub's record of it, so a wrong pairing shows up here.
func GetBotSrvHubIdentityAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		if key := strings.TrimSpace(r.URL.Query().Get("key")); key != "" {
			view, err := svc.ReportHubIdentity(r.Context(), botTenantID(r), key)
			if err != nil {
				writeSrvHubIdentityError(w, err, view)
				return
			}
			writeJSON(w, http.StatusOK, view)
			return
		}
		views, err := svc.HubIdentityViews(r.Context(), botTenantID(r))
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": views})
	}
}

// PutBotSrvHubIdentityAdminHandler PUT /api/admin/bots/srv-identity
// stores the operator's change for the named srv and hands it to the srv
// right away.
func PutBotSrvHubIdentityAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in botmgmt.HubIdentityInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid maclawsrv hub identity")
			return
		}
		key := strings.TrimSpace(in.Key)
		view, err := svc.SaveHubIdentity(r.Context(), botTenantID(r), key, in)
		if err != nil {
			writeSrvHubIdentityError(w, err, view)
			return
		}
		// The record holds a desktop token. Only whether one is set is
		// written down.
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.srv_hub_identity.update", map[string]any{
			"key":               view.Key,
			"hub_url":           view.HubURL,
			"desktop_token_set": view.DesktopTokenSet,
			"state":             view.State,
		})
		writeJSON(w, http.StatusOK, view)
	}
}

// writeSrvHubIdentityError reports a failed hub-identity write. The stored
// state travels with the error, so the page can show what was saved next to
// what the srv answered.
func writeSrvHubIdentityError(w http.ResponseWriter, err error, view botmgmt.SrvHubIdentityView) {
	fields := map[string]any{
		"key":        view.Key,
		"state":      view.State,
		"last_error": view.LastError,
	}
	switch {
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeErrorWithFields(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error(), fields)
	case errors.Is(err, botmgmt.ErrAdminSecretMissing), errors.Is(err, botmgmt.ErrNotConfigured):
		writeErrorWithFields(w, http.StatusConflict, "MACLAWSRV_NOT_CONFIGURED", botmgmt.AdminSecretHint, fields)
	case errors.Is(err, botmgmt.ErrSettingsUnavailable):
		writeErrorWithFields(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable", fields)
	case errors.Is(err, botmgmt.ErrSrv), errors.Is(err, botmgmt.ErrSrvNotFound):
		writeErrorWithFields(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err), fields)
	default:
		writeErrorWithFields(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", "MaClawSrv rejected the instance request", fields)
	}
}
