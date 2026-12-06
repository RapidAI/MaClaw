package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// writeBotSSHError surfaces the reason MaClawSrv gave for a failed SSH
// operation. The generic writeBotUserError collapses every unknown failure
// into "MBot service is unavailable, contact the administrator", which is
// actively misleading when the owner simply targeted a session that already
// exited or a remote kill that the server refused — the upstream detail is
// the owner's own error text (e.g. "task x not found"), not operator-internal
// diagnostics, so it is safe and much more useful to show.
func writeBotSSHError(w http.ResponseWriter, r *http.Request, principal *auth.MachinePrincipal, err error) {
	if errors.Is(err, botmgmt.ErrSSHUnsupported) {
		writeError(w, http.StatusNotImplemented, "SSH_UNSUPPORTED", botmgmt.ErrSSHUnsupported.Error())
		return
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) && strings.TrimSpace(statusErr.Detail) != "" {
		status := statusErr.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		writeError(w, status, "SSH_COMMAND_FAILED", statusErr.Detail)
		return
	}
	writeBotUserError(w, r, principal, err, "")
}

// GetBotSSHStateHandler GET /api/v1/bots/{id}/ssh/state
func GetBotSSHStateHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		state, err := svc.BotSSHState(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"))
		if err != nil {
			writeBotSSHError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	}
}

// PostBotSSHSessionCloseHandler POST /api/v1/bots/{id}/ssh/sessions/{sessionID}/close
func PostBotSSHSessionCloseHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.CloseBotSSHSession(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("sessionID")); err != nil {
			writeBotSSHError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// PostBotSSHBackgroundTaskKillHandler POST /api/v1/bots/{id}/ssh/background-tasks/{taskID}/kill
func PostBotSSHBackgroundTaskKillHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.KillBotSSHBackgroundTask(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("taskID")); err != nil {
			writeBotSSHError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
