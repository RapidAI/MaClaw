package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func proxyProjectNotesRequest(w http.ResponseWriter, r *http.Request, svc *botmgmt.Service, identity botAuthenticator, method, path string, decodeBody bool) {
	principal, ok := botMachine(w, r, identity)
	if !ok || svc == nil {
		if ok {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
		}
		return
	}
	var body any
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	if decodeBody {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid json body")
			return
		}
		if botID == "" {
			if s, _ := payload["bot_id"].(string); strings.TrimSpace(s) != "" {
				botID = strings.TrimSpace(s)
			}
		}
		body = payload
	}
	target := path
	if rawQuery := strings.TrimSpace(r.URL.RawQuery); rawQuery != "" {
		target += "?" + rawQuery
	}
	out, err := svc.ProxyProjectNotes(r.Context(), principal.TenantID, principal.UserID, botID, method, target, body)
	if err != nil {
		writeBotUserError(w, r, principal, err, "")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func GetProjectNotesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodGet, "/api/v1/project-notes", false)
	}
}

func PostProjectNotesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodPost, "/api/v1/project-notes", true)
	}
}

func PatchProjectNoteHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawID := strings.TrimSpace(r.PathValue("id"))
		if rawID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ID", "note id is required")
			return
		}
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodPatch, "/api/v1/project-notes/"+url.PathEscape(rawID), true)
	}
}

func DeleteProjectNoteHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawID := strings.TrimSpace(r.PathValue("id"))
		if rawID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ID", "note id is required")
			return
		}
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodDelete, "/api/v1/project-notes/"+url.PathEscape(rawID), false)
	}
}

func PostProjectNoteRestoreHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawID := strings.TrimSpace(r.PathValue("id"))
		if rawID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ID", "note id is required")
			return
		}
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodPost, "/api/v1/project-notes/"+url.PathEscape(rawID)+"/restore", false)
	}
}

func GetProjectsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodGet, "/api/v1/projects", false)
	}
}

func PostProjectAliasHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawID := strings.TrimSpace(r.PathValue("id"))
		if rawID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ID", "project id is required")
			return
		}
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodPost, "/api/v1/projects/"+url.PathEscape(rawID)+"/aliases", true)
	}
}

func PostProjectsMergeHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		proxyProjectNotesRequest(w, r, svc, identity, http.MethodPost, "/api/v1/projects/merge", true)
	}
}
