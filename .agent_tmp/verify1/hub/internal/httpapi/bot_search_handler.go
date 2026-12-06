package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// The search-engine setting is team-wide, like the 完全控制 switch and the
// material upload limit: one value for every bot of the owner, stored in the
// MBot settings dialog.

// botSearchEngineInput is one engine row of a PUT body. Transport and base
// URL are accepted but ignored: the Hub owns them so a crafted request cannot
// point a paid key at another endpoint.
type botSearchEngineInput struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Priority  int    `json:"priority"`
	APIKey    string `json:"api_key"`
	Transport string `json:"transport"`
	BaseURL   string `json:"base_url"`
}

// GetBotSearchEnginesHandler GET /api/v1/bots/search-engines reads the
// team-wide search-engine setting. The stored API keys are never returned:
// an engine only reports whether it has one.
func GetBotSearchEnginesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.OwnerWebSearchSettings(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PostBotSearchEngineTestHandler POST /api/v1/bots/search-engines/test
// {"engine_id":"brave","api_key":"sk-…","query":"…"} probes one
// engine so the person can prove the key works before a bot relies on it.
//
// The probe runs on the Hub because the Hub is where the key lives: the
// frontend only learns whether a key exists, so it cannot test a saved key
// by itself. A typed key wins over the stored one; an empty api_key tests
// the stored key.
//
// A rejected key is not a failed request: the answer is HTTP 200 with
// ok=false and the redacted reason, so the settings can show what the
// provider said.
func PostBotSearchEngineTestHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			EngineID string `json:"engine_id"`
			APIKey   string `json:"api_key"`
			Query    string `json:"query"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, botPreferenceBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		result, err := svc.TestOwnerWebSearchEngine(r.Context(), principal.TenantID, principal.UserID, in.EngineID, in.APIKey, in.Query)
		if err != nil {
			// The reason names the engine that was refused. It never
			// carries a key.
			if errors.Is(err, botmgmt.ErrInvalidInput) {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
				return
			}
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// PutBotSearchEnginesHandler PUT /api/v1/bots/search-engines saves the
// team-wide search-engine setting and pushes it into the bot runtime.
//
// The body names the engines, their enabled flags, their order and the keys
// to store:
//
//	{"engines":[{"id":"brave","enabled":true,"priority":1,"api_key":"sk-secret"}],
//	 "clear_api_key_engine_ids":["tavily"]}
//
// An empty api_key keeps the stored key, an api_key replaces it, and the
// clear list removes it. An engine the body omits keeps its stored key and is
// disabled.
func PutBotSearchEnginesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Preset               string                 `json:"preset"`
			Mode                 string                 `json:"mode"`
			Engines              []botSearchEngineInput `json:"engines"`
			ClearAPIKeyEngineIDs []string               `json:"clear_api_key_engine_ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, botPreferenceBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		// The stored strategy is the base: the client only names the engines
		// and their keys, so the fallback settings stay as the owner chose.
		strategy, err := svc.OwnerWebSearchStrategy(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if preset := strings.TrimSpace(in.Preset); preset != "" {
			strategy.Preset = preset
		}
		if mode := strings.TrimSpace(in.Mode); mode != "" {
			strategy.Mode = mode
		}
		strategy.Engines = nil
		for _, engine := range in.Engines {
			strategy.Engines = append(strategy.Engines, corelib.WebSearchEngineConfig{
				ID:        engine.ID,
				Enabled:   engine.Enabled,
				Priority:  engine.Priority,
				APIKey:    engine.APIKey,
				Transport: engine.Transport,
				BaseURL:   engine.BaseURL,
			})
		}
		if _, err := svc.SetOwnerWebSearchStrategy(r.Context(), principal.TenantID, principal.UserID, strategy, in.ClearAPIKeyEngineIDs); err != nil {
			// The reason matters here: it names the engine that was refused.
			// It never carries a key.
			if errors.Is(err, botmgmt.ErrInvalidInput) {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
				return
			}
			writeBotUserError(w, r, principal, err, "")
			return
		}
		view, err := svc.OwnerWebSearchSettings(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}
