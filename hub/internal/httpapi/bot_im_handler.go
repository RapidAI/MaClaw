package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

const botIMSettingsBodyLimit = 256 << 10

// GetBotIMSettingsHandler reads the cloud MBot account's redacted IM binding
// settings and runtime status. Secret fields never leave this endpoint.
func GetBotIMSettingsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view, err := svc.OwnerIMSettings(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PutBotIMSettingsHandler patches the cloud MBot account's IM bindings. Empty
// secret strings preserve the saved secret, so the UI can use write-only
// password boxes exactly like the local IM settings.
func PutBotIMSettingsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Patch map[string]any `json:"patch"`
		}
		dec := json.NewDecoder(io.LimitReader(r.Body, botIMSettingsBodyLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || in.Patch == nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid IM settings")
			return
		}
		view, err := svc.UpdateOwnerIMSettings(r.Context(), principal.TenantID, principal.UserID, in.Patch)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

func PostBotIMWeixinQRStartHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		out, err := svc.OwnerIMWeixinQRStart(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func PostBotIMWeixinQRPollHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			QRCodeToken string `json:"qrcode_token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || strings.TrimSpace(in.QRCodeToken) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "qrcode token is required")
			return
		}
		out, err := svc.OwnerIMWeixinQRPoll(r.Context(), principal.TenantID, principal.UserID, in.QRCodeToken)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func PostBotIMQQBotQRStartHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		out, err := svc.OwnerIMQQBotQRStart(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func PostBotIMQQBotQRPollHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			QRCodeToken string `json:"qrcode_token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || strings.TrimSpace(in.QRCodeToken) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "qrcode token is required")
			return
		}
		out, err := svc.OwnerIMQQBotQRPoll(r.Context(), principal.TenantID, principal.UserID, in.QRCodeToken)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
