package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// GetBotLLMCatalogAdminHandler GET /api/admin/bots/llm/catalog
// Returns the unified MaClaw GUI-aligned LLM provider presets (API Key + OAuth).
func GetBotLLMCatalogAdminHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"presets": providerauth.Catalog(),
		})
	}
}

// PostBotLLMOAuthStartAdminHandler POST /api/admin/bots/llm/oauth/start
func PostBotLLMOAuthStartAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var req providerauth.StartLoginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid oauth login request")
			return
		}
		view, err := svc.StartLLMLogin(r.Context(), req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "OAUTH_START_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// GetBotLLMOAuthStatusAdminHandler GET /api/admin/bots/llm/oauth/status/{id}
func GetBotLLMOAuthStatusAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		view, err := svc.GetLLMLoginStatus(r.PathValue("id"))
		if err != nil {
			if errors.Is(err, providerauth.ErrLoginSessionNotFound) {
				writeError(w, http.StatusNotFound, "OAUTH_SESSION_NOT_FOUND", err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, "OAUTH_STATUS_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PostBotLLMOAuthSubmitAdminHandler POST /api/admin/bots/llm/oauth/submit/{id}
func PostBotLLMOAuthSubmitAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var body struct {
			Code        string `json:"code"`
			CallbackURL string `json:"callback_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid oauth code payload")
			return
		}
		raw := strings.TrimSpace(body.CallbackURL)
		if raw == "" {
			raw = strings.TrimSpace(body.Code)
		}
		view, err := svc.SubmitLLMLoginCode(r.Context(), r.PathValue("id"), raw)
		if err != nil {
			if errors.Is(err, providerauth.ErrLoginSessionNotFound) {
				writeError(w, http.StatusNotFound, "OAUTH_SESSION_NOT_FOUND", err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, "OAUTH_SUBMIT_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteBotLLMOAuthAdminHandler DELETE /api/admin/bots/llm/oauth/{id}
func DeleteBotLLMOAuthAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc != nil {
			svc.CancelLLMLogin(r.PathValue("id"))
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// PostBotLLMProviderRefreshAdminHandler POST /api/admin/bots/llm/providers/{id}/refresh
func PostBotLLMProviderRefreshAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		providerID := strings.TrimSpace(r.PathValue("id"))
		view, err := svc.RefreshLLMProviderNow(r.Context(), botTenantID(r), providerID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "OAUTH_REFRESH_FAILED", err.Error())
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.llm.oauth_refresh", map[string]any{
			"provider_id": providerID,
		})
		writeBotSettings(w, r, svc, view)
	}
}
