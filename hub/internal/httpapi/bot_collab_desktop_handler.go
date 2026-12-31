package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// PostBotCollabDesktopGrantsHandler POST /api/v1/bot-collab/invites/{id}/desktop-grants
func PostBotCollabDesktopGrantsHandler(svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		var in botmgmt.CollabDesktopGrantInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid desktop grant request")
			return
		}
		if err := svc.SetCollabBotDesktopGrant(r.Context(), principal.TenantID, principal.UserID, inviteID, in.BotID, in.AccessLevel, in.ConfirmHostRisk); err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		// Sync cross-Hub grant via HubBus when applicable.
		if inv, gerr := svc.GetCollabInvite(r.Context(), principal.TenantID, inviteID); gerr == nil && inv.IsCrossHub() {
			_ = emitCrossHubCollabDesktopGrantSync(r.Context(), principal.TenantID, inv, in.BotID, in.AccessLevel)
		}
		normLevel := strings.ToLower(strings.TrimSpace(in.AccessLevel))
		if normLevel == "" {
			normLevel = botmgmt.CollabDesktopAccessNone
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"invite_id":    inviteID,
			"bot_id":       strings.TrimSpace(in.BotID),
			"access_level": normLevel,
		})
	}
}

// GetBotCollabDesktopViewHandler GET /api/v1/bot-collab/invites/{id}/desktop-view?bot_id=
func GetBotCollabDesktopViewHandler(svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
		if inv, gerr := svc.GetCollabInvite(r.Context(), principal.TenantID, inviteID); gerr == nil && inv.IsCrossHub() {
			res, err := requestCrossHubCollabDesktopView(r.Context(), principal.TenantID, inv, principal.UserID, botID)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		res, err := svc.GetCollabDesktopView(r.Context(), principal.TenantID, principal.UserID, inviteID, botID)
		if err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// PostBotCollabDesktopTakeoverHandler POST /api/v1/bot-collab/invites/{id}/desktop-takeover
func PostBotCollabDesktopTakeoverHandler(svc *botmgmt.Service, ident botAuthenticator, idSvc *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		var in struct {
			BotID  string `json:"bot_id"`
			Action string `json:"action"` // begin | heartbeat | end
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid desktop takeover request")
			return
		}
		contact := botCollabContact(r.Context(), idSvc, principal.UserID)
		if inv, gerr := svc.GetCollabInvite(r.Context(), principal.TenantID, inviteID); gerr == nil && inv.IsCrossHub() {
			res, err := requestCrossHubCollabDesktopTakeover(r.Context(), principal.TenantID, inv, principal.UserID, contact, in.BotID, in.Action)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		res, err := svc.CollabDesktopTakeover(r.Context(), principal.TenantID, principal.UserID, contact, inviteID, in.BotID, in.Action)
		if err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// PostBotCollabDesktopDisconnectHandler POST /api/v1/bot-collab/invites/{id}/desktop-disconnect
func PostBotCollabDesktopDisconnectHandler(svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		var in struct {
			BotID string `json:"bot_id"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
		}
		if inv, gerr := svc.GetCollabInvite(r.Context(), principal.TenantID, inviteID); gerr == nil && inv.IsCrossHub() {
			_ = emitCrossHubCollabDesktopDisconnect(r.Context(), principal.TenantID, inv, principal.UserID, in.BotID)
		}
		if err := svc.DisconnectCollabDesktop(r.Context(), principal.TenantID, principal.UserID, inviteID, in.BotID); err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// PostBotOwnerCollabDesktopDisconnectHandler POST /api/v1/bots/{id}/desktop/collab-disconnect
func PostBotOwnerCollabDesktopDisconnectHandler(svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		var in struct {
			CollabID string `json:"collab_id"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
		}
		if err := svc.OwnerDisconnectAllCollabDesktops(r.Context(), principal.TenantID, principal.UserID, botID, in.CollabID); err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// GetBotCollabDesktopAuditHandler GET /api/v1/bot-collab/invites/{id}/desktop-audit?bot_id=&limit=50
func GetBotCollabDesktopAuditHandler(svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		rows, err := svc.ListCollabDesktopAudit(r.Context(), principal.TenantID, principal.UserID, inviteID, botID, limit)
		if err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": rows})
	}
}

// PostBotCollabDesktopFrameHandler POST /api/v1/bot-collab/invites/{id}/desktop-frame
// Android read-only frame poll for collaborators with view/takeover access.
func PostBotCollabDesktopFrameHandler(pool *desktoppool.Pool, svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || pool == nil || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		var in struct {
			BotID      string `json:"bot_id"`
			FrameToken string `json:"frame_token"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in)
		}
		botID := strings.TrimSpace(in.BotID)
		if botID == "" {
			botID = strings.TrimSpace(r.URL.Query().Get("bot_id"))
		}
		ownerUserID, _, err := svc.ValidateCollabAndroidAccess(r.Context(), principal.TenantID, principal.UserID, inviteID, botID, false)
		if err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		started := time.Now()
		desktopUser, kind, orientation, err := svc.DesktopUserForScreenView(r.Context(), principal.TenantID, ownerUserID, botID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		ctx := r.Context()
		if kind != "" {
			ctx = desktoppool.WithDesktopKind(ctx, kind)
		}
		if orientation != "" {
			ctx = desktoppool.WithDesktopOrientation(ctx, orientation)
		}
		// Pure peek: never wake a sleeping container from a collaborator frame poll.
		state, _, err := pool.DesktopViewState(ctx, principal.TenantID, desktopUser)
		if err != nil {
			failDesktopFrame(w, botID, started, err)
			return
		}
		body := map[string]any{"desktop_state": state, "desktop_type": kind}
		if state != botmgmt.DesktopStateRunning {
			writeJSON(w, http.StatusOK, body)
			return
		}
		ctlReq := map[string]any{"op": desktop.CtlScreen, "capture": true}
		if tok := strings.TrimSpace(in.FrameToken); tok != "" {
			ctlReq["frame_token"] = tok
		}
		out, err := pool.Ctl(ctx, principal.TenantID, desktopUser, "", ctlReq)
		if err != nil {
			if desktopbot.IsDesktopAsleep(err) {
				body["desktop_state"] = botmgmt.DesktopStateAsleep
				writeJSON(w, http.StatusOK, body)
				return
			}
			failDesktopFrame(w, botID, started, err)
			return
		}
		for k, v := range out {
			body[k] = v
		}
		writeJSON(w, http.StatusOK, body)
	}
}

// PostBotCollabDesktopInputHandler POST /api/v1/bot-collab/invites/{id}/desktop-input
// Android touch/key input for collaborators holding an active takeover lease.
func PostBotCollabDesktopInputHandler(pool *desktoppool.Pool, svc *botmgmt.Service, ident botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || pool == nil || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		inviteID := strings.TrimSpace(r.PathValue("id"))
		var in map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil || in == nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid android input request")
			return
		}
		botID, _ := in["bot_id"].(string)
		botID = strings.TrimSpace(botID)
		if botID == "" {
			botID = strings.TrimSpace(r.URL.Query().Get("bot_id"))
		}
		ownerUserID, _, err := svc.ValidateCollabAndroidAccess(r.Context(), principal.TenantID, principal.UserID, inviteID, botID, true)
		if err != nil {
			writeBotCollabError(w, r, principal, err)
			return
		}
		desktopUser, kind, orientation, err := svc.DesktopUserForScreenView(r.Context(), principal.TenantID, ownerUserID, botID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		ctx := r.Context()
		if kind != "" {
			ctx = desktoppool.WithDesktopKind(ctx, kind)
		}
		if orientation != "" {
			ctx = desktoppool.WithDesktopOrientation(ctx, orientation)
		}
		req := desktopInputRequest(in)
		req["op"] = desktop.CtlAndroidInput
		out, err := pool.Ctl(ctx, principal.TenantID, desktopUser, "", req)
		if err != nil {
			if desktopbot.IsDesktopAsleep(err) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "desktop_state": botmgmt.DesktopStateAsleep})
				return
			}
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func wireCollabDesktopNotifier(svc *botmgmt.Service) {
	if svc == nil {
		return
	}
	svc.OnCollabDesktopEvent = func(ctx context.Context, ev botmgmt.CollabDesktopEvent) {
		if n := botCollabNotifierFor(); n != nil {
			n.notifyDesktopEvent(ctx, ev)
		}
	}
}
