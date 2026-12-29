package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
)

func adminLLMProviderCatalog() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, http.StatusOK, map[string]any{
			"presets": providerauth.Catalog(),
		})
	}
}

func adminStartUnifiedOAuthLogin(svc *llmservice.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req providerauth.StartLoginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		view, err := svc.StartOAuthLogin(r.Context(), req)
		if err != nil {
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSONResp(w, http.StatusOK, view)
	}
}

func adminUnifiedOAuthLoginStatus(svc *llmservice.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		view, err := svc.OAuthLoginStatus(r.PathValue("id"))
		if err != nil {
			if errors.Is(err, providerauth.ErrLoginSessionNotFound) {
				writeJSONResp(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSONResp(w, http.StatusOK, view)
	}
}

func adminSubmitUnifiedOAuthLoginCode(svc *llmservice.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code        string `json:"code"`
			CallbackURL string `json:"callback_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		raw := strings.TrimSpace(body.CallbackURL)
		if raw == "" {
			raw = strings.TrimSpace(body.Code)
		}
		view, err := svc.SubmitOAuthLoginCode(r.Context(), r.PathValue("id"), raw)
		if err != nil {
			if errors.Is(err, providerauth.ErrLoginSessionNotFound) {
				writeJSONResp(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSONResp(w, http.StatusOK, view)
	}
}

func adminCancelUnifiedOAuthLogin(svc *llmservice.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svc.CancelOAuthLogin(r.PathValue("id"))
		writeJSONResp(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func adminRefreshLLMProviderToken(svc *llmservice.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeJSONResp(w, http.StatusBadRequest, map[string]string{"error": "provider id required"})
			return
		}
		updated, rotated, err := svc.RefreshProviderToken(r.Context(), id, true, "")
		if err != nil {
			writeJSONResp(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		cred := llmservice.ProviderToCredential(*updated)
		var expiresAt int64
		if cred != nil {
			expiresAt = cred.ExpiresAt
		}
		writeJSONResp(w, http.StatusOK, map[string]any{
			"status":     "ok",
			"rotated":    rotated,
			"expires_at": expiresAt,
		})
	}
}
