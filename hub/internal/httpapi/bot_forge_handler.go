package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

const botForgePermissionBodyLimit = 1 << 20

// GetBotForgePermissionsHandler GET /api/v1/forge-permissions returns the
// redacted team-wide forge permission rows. Secrets never leave Hub here.
func GetBotForgePermissionsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.OwnerForgeView(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PutBotForgePermissionHandler PUT /api/v1/forge-permissions/{service}
// grants or repairs one forge credential. This is the only bot user endpoint
// whose body carries a forge token; Hub relays it to MaClawSrv and stores
// only metadata.
func PutBotForgePermissionHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in botforge.SyncRequest
		dec := json.NewDecoder(io.LimitReader(r.Body, botForgePermissionBodyLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid forge permission")
			return
		}
		service := strings.TrimSpace(r.PathValue("service"))
		if service == "" || service != strings.TrimSpace(in.Service) {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "forge service mismatch")
			return
		}
		view, err := svc.GrantOwnerForge(r.Context(), principal.TenantID, principal.UserID, in)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteBotForgePermissionHandler DELETE /api/v1/forge-permissions/{service}
// revokes one forge credential and deletes the execution-plane secret
// before the Hub row is removed.
func DeleteBotForgePermissionHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.RevokeOwnerForge(r.Context(), principal.TenantID, principal.UserID, r.PathValue("service"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}
