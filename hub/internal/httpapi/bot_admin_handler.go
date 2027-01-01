package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/eventnotify"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func principalTenant(p *auth.MachinePrincipal) string {
	if p == nil {
		return ""
	}
	return p.TenantID
}

func principalUser(p *auth.MachinePrincipal) string {
	if p == nil {
		return ""
	}
	return p.UserID
}

func botTenantID(r *http.Request) string {
	if t := AdminTenantID(r.Context()); t != "" {
		return t
	}
	return store.DefaultTenantID
}

func writeBotError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, botmgmt.ErrSettingsUnavailable):
		writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
	case errors.Is(err, botmgmt.ErrAdminSecretMissing):
		writeError(w, http.StatusConflict, "MACLAWSRV_NOT_CONFIGURED", botmgmt.AdminSecretHint)
	case errors.Is(err, botmgmt.ErrNotConfigured):
		writeError(w, http.StatusConflict, "MACLAWSRV_NOT_CONFIGURED", "save the MaClawSrv URL and admin secret first")
	case errors.Is(err, botmgmt.ErrNameTaken):
		writeError(w, http.StatusConflict, "BOT_NAME_TAKEN", err.Error())
	case errors.Is(err, botmgmt.ErrNotFound):
		writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "MBot not found")
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
	case errors.Is(err, botmgmt.ErrDisabled):
		writeError(w, http.StatusForbidden, "BOT_DISABLED", botmgmt.DisabledMessage)
	case errors.Is(err, botmgmt.ErrNoDesktop):
		writeError(w, http.StatusConflict, "NO_DESKTOP", botmgmt.ErrNoDesktop.Error())
	case errors.Is(err, botmgmt.ErrDesktopQuota):
		writeError(w, http.StatusConflict, "DESKTOP_QUOTA_EXCEEDED", botmgmt.ErrDesktopQuota.Error())
	case errors.Is(err, botmgmt.ErrCloudDesktopUnassigned):
		writeError(w, http.StatusForbidden, "CLOUD_DESKTOP_NOT_ASSIGNED", botmgmt.ErrCloudDesktopUnassigned.Error())
	case errors.Is(err, botmgmt.ErrSrv), errors.Is(err, botmgmt.ErrSrvNotFound):
		writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err))
	default:
		writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", "MaClawSrv rejected the instance request")
	}
}

// writeBotUserError reports a bot failure to an end user. MaClawSrv status
// codes and response bodies are admin diagnostics only, and a user cannot act
// on "save the admin secret", so those collapse into one unavailable message.
// The real cause goes to the hub log instead: without it a 502 here is
// undiagnosable because nothing else records the underlying error.
//
// clientMessageID is echoed back on every failure. The echo is what lets the
// client tell a hub that received this turn's key from one that never saw
// the request: only the former may be asked again, because MaClawSrv answers
// a repeated key with the run it already started.
func writeBotUserError(w http.ResponseWriter, r *http.Request, principal *auth.MachinePrincipal, err error, clientMessageID string) {
	log.Printf("[hub-bot] user bot request failed method=%s path=%s tenant=%q user=%q err=%v",
		r.Method, r.URL.Path, principalTenant(principal), principalUser(principal), err)
	if r != nil {
		botlog.Write(r.PathValue("id"), "hub.user_error", err,
			"method", r.Method,
			"path", r.URL.Path,
			"tenant", principalTenant(principal),
			"user", principalUser(principal),
			"client_message_id", clientMessageID,
		)
	}
	status, code, message := http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", "MBot service is unavailable, contact the administrator"
	switch {
	case desktopbot.IsDesktopAsleep(err):
		status, code, message = http.StatusConflict, desktopbot.CodeDesktopAsleep, "桌面在休眠"
	case errors.Is(err, botmgmt.ErrNotConfigured):
		// Also covers ErrAdminSecretMissing, which wraps ErrNotConfigured. No
		// turn could have reached MaClawSrv because the tenant never saved a
		// connection; say what the admin must do instead of a bare
		// "unavailable" that reads like a crash.
		message = "bot 服务还没有对接 MaClawSrv，请联系管理员在系统设置里完成配置"
	case errors.Is(err, botmgmt.ErrNodeOffline):
		status, code, message = http.StatusBadGateway, "NODE_OFFLINE", botmgmt.ErrNodeOffline.Error()
	case errors.Is(err, botmgmt.ErrSettingsUnavailable),
		errors.Is(err, botmgmt.ErrSrv),
		errors.Is(err, botmgmt.ErrSrvNotFound):
		// 502: the turn may or may not have reached MaClawSrv.
	case errors.Is(err, botmgmt.ErrNotFound):
		status, code, message = http.StatusNotFound, "BOT_NOT_FOUND", "MBot not found"
	case errors.Is(err, botmgmt.ErrMaterialTooLarge):
		status, code, message = http.StatusRequestEntityTooLarge, "MATERIAL_TOO_LARGE", err.Error()
	case errors.Is(err, botmgmt.ErrInvalidInput):
		status, code, message = http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings"
	case errors.Is(err, botmgmt.ErrDisabled):
		status, code, message = http.StatusForbidden, "BOT_DISABLED", botmgmt.DisabledMessage
	case errors.Is(err, botmgmt.ErrRunNotRunning):
		status, code, message = http.StatusConflict, "RUN_NOT_RUNNING", botmgmt.ErrRunNotRunning.Error()
	case errors.Is(err, botmgmt.ErrCommitmentClosed):
		status, code, message = http.StatusConflict, "COMMITMENT_CLOSED", botmgmt.ErrCommitmentClosed.Error()
	case errors.Is(err, botmgmt.ErrPauseUnsupported):
		status, code, message = http.StatusNotImplemented, "PAUSE_UNSUPPORTED", botmgmt.ErrPauseUnsupported.Error()
	case errors.Is(err, botmgmt.ErrBotBusy):
		status, code, message = http.StatusConflict, "BOT_HAS_RUNNING_TASK", botmgmt.ErrBotBusy.Error()
	case errors.Is(err, botmgmt.ErrDesktopBusy):
		status, code, message = http.StatusConflict, "DESKTOP_BUSY", botmgmt.ErrDesktopBusy.Error()
	case errors.Is(err, botmgmt.ErrDesktopNotRunning):
		status, code, message = http.StatusConflict, "DESKTOP_NOT_RUNNING", botmgmt.ErrDesktopNotRunning.Error()
	case errors.Is(err, botmgmt.ErrNoDesktop):
		status, code, message = http.StatusConflict, "NO_DESKTOP", botmgmt.ErrNoDesktop.Error()
	case errors.Is(err, botmgmt.ErrNoDesktopTurn):
		status, code, message = http.StatusConflict, "BOT_TURN_BUSY", botmgmt.ErrNoDesktopTurn.Error()
	case errors.Is(err, botmgmt.ErrDesktopQuota):
		status, code, message = http.StatusConflict, "DESKTOP_QUOTA_EXCEEDED", botmgmt.ErrDesktopQuota.Error()
	case errors.Is(err, botmgmt.ErrNodeDesktopUnavailable):
		status, code, message = http.StatusConflict, "NODE_DESKTOP_UNAVAILABLE", botmgmt.ErrNodeDesktopUnavailable.Error()
	case errors.Is(err, botmgmt.ErrBotComputerUnavailable):
		status, code, message = http.StatusConflict, "BOT_COMPUTER_UNAVAILABLE", botmgmt.ErrBotComputerUnavailable.Error()
	case errors.Is(err, botmgmt.ErrCloudDesktopUnassigned):
		status, code, message = http.StatusForbidden, "CLOUD_DESKTOP_NOT_ASSIGNED", botmgmt.ErrCloudDesktopUnassigned.Error()
	case errors.Is(err, botmgmt.ErrNotPrimary):
		status, code, message = http.StatusForbidden, "NOT_PRIMARY", botmgmt.ErrNotPrimary.Error()
	case errors.Is(err, botmgmt.ErrCollabIsolation):
		status, code, message = http.StatusForbidden, "COLLAB_ISOLATION", "被邀请的 MBot 只能在本协作内通信，不能转发给未被邀请的 MBot"
	case errors.Is(err, botmgmt.ErrNoSuchBot):
		status, code, message = http.StatusNotFound, "BOT_NOT_FOUND", err.Error()
	case errors.Is(err, botmgmt.ErrAmbiguousBot):
		status, code, message = http.StatusConflict, "BOT_AMBIGUOUS", err.Error()
	case errors.Is(err, botmgmt.ErrNameTaken):
		status, code, message = http.StatusConflict, "BOT_NAME_TAKEN", err.Error()
	case errors.Is(err, botmgmt.ErrRateLimited):
		status, code, message = http.StatusTooManyRequests, "RATE_LIMITED", botmgmt.ErrRateLimited.Error()
	default:
		// 502: unknown, treat as unreachable.
	}
	fields := map[string]any{}
	if strings.TrimSpace(clientMessageID) != "" {
		fields["client_message_id"] = clientMessageID
	}
	writeErrorWithFields(w, status, code, message, fields)
}

// GetBotSettingsAdminHandler GET /api/admin/bots/settings
func GetBotSettingsAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		view, err := svc.View(r.Context(), botTenantID(r))
		if err != nil {
			writeBotError(w, err)
			return
		}
		writeBotSettings(w, r, svc, view)
	}
}

// PutBotSettingsAdminHandler PUT /api/admin/bots/settings
func PutBotSettingsAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository, issuers ...onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in struct {
			BaseURL     string  `json:"base_url"`
			AccessToken *string `json:"access_token"`
			AdminSecret *string `json:"admin_secret"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings")
			return
		}
		token := ""
		if in.AccessToken != nil {
			token = *in.AccessToken
		}
		view, err := svc.SaveConnection(r.Context(), botTenantID(r), in.BaseURL, token, in.AccessToken != nil)
		if err != nil {
			writeBotError(w, err)
			return
		}
		if in.AdminSecret != nil {
			view, err = svc.SaveAdminSecret(r.Context(), botTenantID(r), *in.AdminSecret)
			if err != nil {
				writeBotError(w, err)
				return
			}
		}
		// The first saved MaClawSrv address hangs this tenant's own help
		// employee on the shared tree. A server that is down does not fail
		// the connection save, and this does not clone.
		AttachOnlineHelpEmployee(r.Context(), svc.System, botTenantID(r), issuers...)
		// This record holds a MaClawSrv bearer token and the root admin
		// secret. Only whether they are set is ever written down.
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.settings.update", map[string]any{
			"base_url":             view.BaseURL,
			"token_set":            view.TokenSet,
			"admin_secret_set":     view.AdminSecretSet,
			"token_changed":        in.AccessToken != nil,
			"admin_secret_changed": in.AdminSecret != nil,
		})
		writeBotSettings(w, r, svc, view)
	}
}

// writeBotSettings sends an admin settings payload with the over-quota mark
// and the usage figures (电脑使用 / bot 使用时长) filled in. Saving the
// connection or the LLM settings returns the same shape the page renders, so
// those responses have to carry the marks too.
func writeBotSettings(w http.ResponseWriter, r *http.Request, svc *botmgmt.Service, view botmgmt.SettingsView) {
	if svc != nil {
		view.Bots = svc.MarkDesktopOver(r.Context(), botTenantID(r), view.Bots, view.Grants, view.DefaultDesktopBotLimit)
		view.Bots = svc.MarkBotUsage(r.Context(), botTenantID(r), view.Bots)
	}
	writeJSON(w, http.StatusOK, view)
}

// PatchBotSettingsAdminHandler PATCH /api/admin/bots/settings
// {"default_desktop_bot_limit": n} sets the tenant-wide fallback cap used
// when no covering grant sets a limit; null clears it.
// {"desktop_keepalive_minutes": n} sets how long a pending handoff keeps the
// cloud desktop awake (0 disables, null restores the compiled-in default).
// At least one field is required so a partial patch cannot clear either.
func PatchBotSettingsAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings")
			return
		}
		var view botmgmt.SettingsView
		auditFields := map[string]any{}
		touched := false
		if bytes.Contains(raw, []byte("desktop_keepalive_minutes")) {
			minutes, kerr := optionalLimitPatch(raw, "desktop_keepalive_minutes")
			if kerr != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", kerr.Error())
				return
			}
			view, err = svc.SaveDesktopKeepaliveMinutes(r.Context(), botTenantID(r), minutes)
			if err != nil {
				writeBotError(w, err)
				return
			}
			auditFields["desktop_keepalive_minutes"] = minutes
			auditFields["desktop_keepalive_minutes_set"] = minutes != nil
			touched = true
		}
		if bytes.Contains(raw, []byte("default_desktop_bot_limit")) {
			limit, lerr := optionalLimitPatch(raw, "default_desktop_bot_limit")
			if lerr != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", lerr.Error())
				return
			}
			view, err = svc.SaveDefaultDesktopBotLimit(r.Context(), botTenantID(r), limit)
			if err != nil {
				writeBotError(w, err)
				return
			}
			auditFields["default_desktop_bot_limit"] = limit
			auditFields["default_desktop_bot_limit_set"] = limit != nil
			touched = true
		}
		if !touched {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "default_desktop_bot_limit or desktop_keepalive_minutes is required")
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.settings.update", auditFields)
		writeBotSettings(w, r, svc, view)
	}
}

// PutBotSrvLinkAdminHandler PUT /api/admin/bots/srv-links registers or
// updates one extra maclawsrv. The admin secret is write-only: omit it to
// keep the stored one.
func PutBotSrvLinkAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in botmgmt.SrvLinkInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid srv link")
			return
		}
		view, err := svc.SaveSrvLink(r.Context(), botTenantID(r), in)
		if err != nil {
			writeBotError(w, err)
			return
		}
		// The secret is never written to the audit log — only its presence.
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.srv_link.update", map[string]any{
			"srv_link_id":        view.ID,
			"name":               view.Name,
			"base_url":           view.BaseURL,
			"admin_secret_set":   view.AdminSecretSet,
			"admin_secret_saved": in.AdminSecret != nil,
		})
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteBotSrvLinkAdminHandler DELETE /api/admin/bots/srv-links/{id}
// unregisters one extra maclawsrv. Scope pins that still name it fail
// closed on the next provision.
func DeleteBotSrvLinkAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		if err := svc.DeleteSrvLink(r.Context(), botTenantID(r), id); err != nil {
			writeBotError(w, err)
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.srv_link.delete", map[string]any{
			"srv_link_id": id,
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// PutBotLLMSettingsAdminHandler PUT /api/admin/bots/llm
func PutBotLLMSettingsAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in struct {
			Current                string                     `json:"current"`
			Providers              []botmgmt.LLMProviderInput `json:"providers"`
			SystemFreeCreditsLimit *float64                   `json:"system_free_credits_limit"`
			Roles                  *botmgmt.LLMRoles          `json:"roles"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings")
			return
		}
		view, err := svc.SaveLLMSettings(r.Context(), botTenantID(r), in.Current, in.Providers, in.SystemFreeCreditsLimit, in.Roles)
		if err != nil {
			writeBotError(w, err)
			return
		}
		providers := make([]map[string]any, 0, len(view.LLM.Providers))
		for _, item := range view.LLM.Providers {
			providers = append(providers, map[string]any{
				"id":        item.ID,
				"name":      item.Name,
				"protocol":  item.Protocol,
				"url":       item.URL,
				"model":     item.Model,
				"key_set":   item.KeySet,
				"auth_kind": item.AuthKind,
			})
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.llm.update", map[string]any{
			"current":                   view.LLM.Current,
			"providers":                 providers,
			"system_free_credits_limit": view.LLM.SystemFreeCreditsLimit,
			"roles":                     view.LLM.Roles,
		})
		writeBotSettings(w, r, svc, view)
	}
}

// PostBotLLMVisionAdminHandler POST /api/admin/bots/llm/vision
// re-probes one saved provider model and stores the detected image capability.
func PostBotLLMVisionAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot vision probe")
			return
		}
		view, err := svc.ProbeOneLLMProvider(r.Context(), botTenantID(r), in.ID, in.Model)
		if err != nil {
			writeBotError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PostBotLLMModelsAdminHandler POST /api/admin/bots/llm/models
//
// Lists one provider's models so the administrator picks from the catalog
// instead of copying an id out of the provider console. The browser cannot
// call the provider directly (CORS), so the hub performs the fetch, and the
// key the settings already store stays server-side: the card being edited
// sends its typed key once here, which is the same trip a save would make.
func PostBotLLMModelsAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in botmgmt.LLMModelsInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot model list request")
			return
		}
		items, err := svc.FetchLLMProviderModels(r.Context(), botTenantID(r), in)
		if err != nil {
			switch {
			case errors.Is(err, botmgmt.ErrSettingsUnavailable):
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			case errors.Is(err, botmgmt.ErrInvalidInput):
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
			default:
				log.Printf("[hub-bot] llm model list failed tenant=%q provider=%q err=%v", botTenantID(r), in.ProviderID, err)
				writeError(w, http.StatusBadGateway, "LLM_PROVIDER_MODELS_FAILED", err.Error())
			}
			return
		}
		if items == nil {
			items = []botmgmt.LLMModelItem{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": items})
	}
}

// TestBotConnectionAdminHandler POST /api/admin/bots/connection/test
func TestBotConnectionAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		count, err := svc.TestConnection(r.Context(), botTenantID(r))
		if err != nil {
			writeBotError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instance_count": count})
	}
}

// PostBotGrantAdminHandler POST /api/admin/bots/grants
const botAccessUpdatedTopic = "bot_access.updated"

func PostBotGrantAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository, publishers ...*eventnotify.Publisher) http.HandlerFunc {
	var publisher *eventnotify.Publisher
	if len(publishers) > 0 {
		publisher = publishers[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in botmgmt.Grant
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings")
			return
		}
		grant, err := svc.CreateGrant(r.Context(), botTenantID(r), in)
		if err != nil {
			writeBotError(w, err)
			return
		}
		publisher.PublishTenant(botTenantID(r), botAccessUpdatedTopic)
		// A grant decides who may use bots, so who got access is part of the
		// record of what this admin did.
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.grant.create", map[string]any{
			"grant_id":  grant.ID,
			"scope":     grant.Scope,
			"target_id": grant.TargetID,
		})
		writeJSON(w, http.StatusCreated, grant)
	}
}

// PatchBotGrantAdminHandler PATCH /api/admin/bots/grants/{id}
// {"desktop_bot_limit": n} sets the cap. {"desktop_bot_limit": null} clears it.
// A body that omits the field is rejected, so a partial patch cannot clear it.
func PatchBotGrantAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository, publishers ...*eventnotify.Publisher) http.HandlerFunc {
	var publisher *eventnotify.Publisher
	if len(publishers) > 0 {
		publisher = publishers[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid MBot settings")
			return
		}
		limit, err := desktopBotLimitPatch(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
			return
		}
		grant, err := svc.UpdateGrant(r.Context(), botTenantID(r), r.PathValue("id"), limit)
		if err != nil {
			writeBotError(w, err)
			return
		}
		publisher.PublishTenant(botTenantID(r), botAccessUpdatedTopic)
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.grant.update", map[string]any{
			"grant_id": grant.ID,
		})
		writeJSON(w, http.StatusOK, grant)
	}
}

// desktopBotLimitPatch reads a grant patch. The field must be present.
// Null clears the cap. A missing field is an error, not a clear.
func desktopBotLimitPatch(raw []byte) (*int, error) {
	return optionalLimitPatch(raw, "desktop_bot_limit")
}

// optionalLimitPatch reads one tri-state integer field: absent is an
// error, null clears, a non-negative integer sets.
func optionalLimitPatch(raw []byte, field string) (*int, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	val, ok := body[field]
	if !ok {
		return nil, errors.New(field + " is required")
	}
	if string(bytes.TrimSpace(val)) == "null" {
		return nil, nil
	}
	var n int
	if err := json.Unmarshal(val, &n); err != nil {
		return nil, errors.New(field + " must be an integer")
	}
	if n < 0 {
		return nil, errors.New(field + " must be zero or greater")
	}
	return &n, nil
}

// GetBotTasksAdminHandler GET /api/admin/bots/{id}/tasks?page=&page_size=&status=
// returns a paginated list of ongoing and historical tasks for one MBot.
func GetBotTasksAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "bot id is required")
			return
		}
		page := 1
		if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 {
				writeError(w, http.StatusBadRequest, "INVALID_PAGE", "page must be a positive integer")
				return
			}
			page = v
		}
		pageSize := 20
		if raw := strings.TrimSpace(r.URL.Query().Get("page_size")); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 || v > 100 {
				writeError(w, http.StatusBadRequest, "INVALID_PAGE_SIZE", "page_size must be between 1 and 100")
				return
			}
			pageSize = v
		}
		statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
		out, err := svc.ListBotTasksAdmin(r.Context(), botTenantID(r), id, page, pageSize, statusFilter)
		if err != nil {
			writeBotError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ForceDeleteBotAdminHandler POST /api/admin/bots/{id}/force-delete
// removes the bot and its hub-side data even when MaClawSrv cannot delete
// the instance. instance_removed is false in that case.
func ForceDeleteBotAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "bot id is required")
			return
		}
		var notesByOwner map[string][]string
		if n := botCollabNotifierFor(); n != nil {
			notesByOwner, _ = svc.CollabSharedBotNotes(r.Context(), botTenantID(r), id)
		}
		result, err := svc.ForceDeleteBot(r.Context(), botTenantID(r), id)
		if err != nil {
			writeBotError(w, err)
			return
		}
		if n := botCollabNotifierFor(); n != nil {
			n.settleCollabMessages(r.Context(), notesByOwner)
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.force_delete", map[string]any{
			"bot_id":           id,
			"instance_removed": result.InstanceRemoved,
		})
		if botFiles != nil {
			botFiles.DeleteByBot(botTenantID(r), id)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "deleted",
			"instance_removed": result.InstanceRemoved,
		})
	}
}

// DeleteBotGrantAdminHandler DELETE /api/admin/bots/grants/{id}
func DeleteBotGrantAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository, publishers ...*eventnotify.Publisher) http.HandlerFunc {
	var publisher *eventnotify.Publisher
	if len(publishers) > 0 {
		publisher = publishers[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		grantID := r.PathValue("id")
		if err := svc.DeleteGrant(r.Context(), botTenantID(r), grantID); err != nil {
			writeBotError(w, err)
			return
		}
		publisher.PublishTenant(botTenantID(r), botAccessUpdatedTopic)
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.grant.delete", map[string]any{
			"grant_id": grantID,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}
