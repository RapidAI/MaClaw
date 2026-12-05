package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

const botMailboxPermissionBodyLimit = 1 << 20

// GetBotMailboxPermissionsHandler GET /api/v1/bots/mailbox-permissions returns
// the redacted team-wide mailbox permission rows. Secrets never leave Hub here.
func GetBotMailboxPermissionsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.OwnerMailboxView(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PutBotMailboxPermissionHandler PUT /api/v1/bots/mailbox-permissions/{id}
// grants or repairs one mailbox. This is the only bot user endpoint whose body
// carries mailbox secrets; Hub relays it to MaClawSrv and stores only metadata.
func PutBotMailboxPermissionHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in botmailbox.SyncRequest
		dec := json.NewDecoder(io.LimitReader(r.Body, botMailboxPermissionBodyLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid mailbox permission")
			return
		}
		accountID := strings.TrimSpace(r.PathValue("accountID"))
		if accountID == "" || strings.TrimSpace(in.Account.ID) != accountID {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "mailbox account id mismatch")
			return
		}
		view, err := svc.GrantOwnerMailbox(r.Context(), principal.TenantID, principal.UserID, in)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteBotMailboxPermissionHandler DELETE /api/v1/bots/mailbox-permissions/{id}
// revokes one mailbox and deletes the execution-plane secret before the Hub row
// is removed.
func DeleteBotMailboxPermissionHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.RevokeOwnerMailbox(r.Context(), principal.TenantID, principal.UserID, r.PathValue("accountID"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}
