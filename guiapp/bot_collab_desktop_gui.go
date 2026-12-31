package guiapp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// BotCollabDesktopViewResult mirrors Hub GET /api/v1/bot-collab/invites/{id}/desktop-view.
type BotCollabDesktopViewResult struct {
	Status           string `json:"status"`
	DesktopKind      string `json:"desktop_kind"`
	AccessLevel      string `json:"access_level"`
	NoVNCURL         string `json:"novnc_url,omitempty"`
	CanTakeover      bool   `json:"can_takeover"`
	TakeoverHolder   string `json:"takeover_holder,omitempty"`
	TakeoverHolderMe bool   `json:"takeover_holder_me,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// BotCollabDesktopTakeoverResult mirrors Hub POST /api/v1/bot-collab/invites/{id}/desktop-takeover.
type BotCollabDesktopTakeoverResult struct {
	OK             bool   `json:"ok"`
	Action         string `json:"action"`
	DesktopKind    string `json:"desktop_kind"`
	NoVNCURL       string `json:"novnc_url,omitempty"`
	LeaseExpiresAt string `json:"lease_expires_at,omitempty"`
	LeaseMaxUntil  string `json:"lease_max_until,omitempty"`
	Active         bool   `json:"active"`
}

// BotCollabDesktopAuditEntry mirrors one row of GET /api/v1/bot-collab/invites/{id}/desktop-audit.
type BotCollabDesktopAuditEntry struct {
	ID           int64  `json:"id"`
	CollabID     string `json:"collab_id"`
	GuestBotID   string `json:"guest_bot_id"`
	OwnerUserID  string `json:"owner_user_id"`
	ViewerUserID string `json:"viewer_user_id"`
	Action       string `json:"action"`
	DesktopKind  string `json:"desktop_kind"`
	Result       string `json:"result"`
	Reason       string `json:"reason,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

func resolveCollabHubRelativeURL(hub, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return strings.TrimRight(hub, "/") + raw
	}
	return raw
}

// SetBotCollabDesktopGrant configures per-(invite, bot) desktop access level
// (none | view | takeover). Only the invitee (bot owner) may call it.
func (a *App) SetBotCollabDesktopGrant(inviteID, botID, accessLevel string, confirmHostRisk bool) error {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	accessLevel = strings.ToLower(strings.TrimSpace(accessLevel))
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return errors.New("无效的协作桌面授权请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-grants"
	rawBody, _ := json.Marshal(map[string]any{
		"bot_id":            botID,
		"access_level":      accessLevel,
		"confirm_host_risk": confirmHostRisk,
	})
	_, err = a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// GetBotCollabDesktopView peeks a shared bot's desktop (read-only T_view).
func (a *App) GetBotCollabDesktopView(inviteID, botID string) (BotCollabDesktopViewResult, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return BotCollabDesktopViewResult{}, errors.New("无效的协作桌面查看请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return BotCollabDesktopViewResult{}, err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-view?bot_id=" + url.QueryEscape(botID)
	body, err := a.fileCompanionHubJSON(http.MethodGet, endpoint, viewer, nil)
	if err != nil {
		return BotCollabDesktopViewResult{}, botCollabCallError(err)
	}
	var out BotCollabDesktopViewResult
	if json.Unmarshal(body, &out) != nil {
		return BotCollabDesktopViewResult{}, errors.New("解析协作桌面状态失败")
	}
	out.NoVNCURL = resolveCollabHubRelativeURL(hub, out.NoVNCURL)
	return out, nil
}

// BotCollabDesktopTakeover runs begin / heartbeat / end on a shared bot's desktop.
func (a *App) BotCollabDesktopTakeover(inviteID, botID, action string) (BotCollabDesktopTakeoverResult, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	action = strings.ToLower(strings.TrimSpace(action))
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) || (action != "begin" && action != "heartbeat" && action != "end") {
		return BotCollabDesktopTakeoverResult{}, errors.New("无效的协作接管请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return BotCollabDesktopTakeoverResult{}, err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-takeover"
	rawBody, _ := json.Marshal(map[string]any{
		"bot_id": botID,
		"action": action,
	})
	body, err := a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody)
	if err != nil {
		return BotCollabDesktopTakeoverResult{}, botCollabCallError(err)
	}
	var out BotCollabDesktopTakeoverResult
	if json.Unmarshal(body, &out) != nil {
		return BotCollabDesktopTakeoverResult{}, errors.New("解析协作接管响应失败")
	}
	out.NoVNCURL = resolveCollabHubRelativeURL(hub, out.NoVNCURL)
	return out, nil
}

// DisconnectBotCollabDesktop disconnects active desktop sessions for one collab bot.
func (a *App) DisconnectBotCollabDesktop(inviteID, botID string) error {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return errors.New("无效的断开请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-disconnect"
	rawBody, _ := json.Marshal(map[string]any{"bot_id": botID})
	if _, err := a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody); err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// OwnerDisconnectBotCollabDesktops lets a bot owner one-click disconnect all
// (or one specific) collaborator desktop sessions on their bot.
func (a *App) OwnerDisconnectBotCollabDesktops(botID, collabID string) error {
	botID = strings.TrimSpace(botID)
	if !botCollabValidBotID(botID) {
		return errors.New("无效的 Bot ID")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	endpoint := hub + "/api/v1/bots/" + url.PathEscape(botID) + "/desktop/collab-disconnect"
	rawBody, _ := json.Marshal(map[string]any{"collab_id": strings.TrimSpace(collabID)})
	if _, err := a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody); err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// GetBotCollabDesktopAudit lists recent desktop access audit entries (owner-only).
func (a *App) GetBotCollabDesktopAudit(inviteID, botID string, limit int) ([]BotCollabDesktopAuditEntry, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) {
		return nil, errors.New("无效的审计查询请求")
	}
	if limit <= 0 {
		limit = 50
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return nil, err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-audit?bot_id=" + url.QueryEscape(botID) + "&limit=" + strconv.Itoa(limit)
	body, err := a.fileCompanionHubJSON(http.MethodGet, endpoint, viewer, nil)
	if err != nil {
		return nil, botCollabCallError(err)
	}
	var payload struct {
		Entries []BotCollabDesktopAuditEntry `json:"entries"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("解析审计记录失败")
	}
	return payload.Entries, nil
}

// BotCollabDesktopFrame fetches a read-only Android frame for a shared bot.
func (a *App) BotCollabDesktopFrame(inviteID, botID, frameToken string) (map[string]any, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return nil, errors.New("无效的协作画面请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return nil, err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-frame"
	rawBody, _ := json.Marshal(map[string]any{
		"bot_id":      botID,
		"frame_token": strings.TrimSpace(frameToken),
	})
	body, err := a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody)
	if err != nil {
		return nil, botCollabCallError(err)
	}
	var out map[string]any
	if json.Unmarshal(body, &out) != nil {
		return nil, errors.New("解析协作画面失败")
	}
	return out, nil
}

// BotCollabDesktopInput forwards an Android touch/key event for a collaborator
// holding an active takeover lease.
func (a *App) BotCollabDesktopInput(inviteID, botID string, input map[string]any) (map[string]any, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return nil, errors.New("无效的协作输入请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return nil, err
	}
	reqBody := map[string]any{"bot_id": botID}
	for k, v := range input {
		reqBody[k] = v
	}
	rawBody, _ := json.Marshal(reqBody)
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) + "/desktop-input"
	body, err := a.fileCompanionHubJSON(http.MethodPost, endpoint, viewer, rawBody)
	if err != nil {
		return nil, botCollabCallError(err)
	}
	var out map[string]any
	if json.Unmarshal(body, &out) != nil {
		return nil, errors.New("解析协作输入响应失败")
	}
	return out, nil
}
