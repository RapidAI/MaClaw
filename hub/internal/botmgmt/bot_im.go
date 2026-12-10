package botmgmt

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Bot IM settings are the cloud MBot account's own IM bindings. Unlike the
// GUI's local IM settings, they live in the MaClawSrv user config so a cloud
// bot can notify the owner while the GUI is closed. Secret values are write
// only through this API surface: reads return presence flags instead.

type OwnerIMSettingsView struct {
	Config     map[string]any  `json:"config"`
	Configured map[string]bool `json:"configured"`
	Status     map[string]any  `json:"status"`
	Warning    string          `json:"warning,omitempty"`
}

var ownerIMSettingKeys = map[string]bool{
	"im_progress_nudge_enabled": true,

	"telegram_bot_enabled":   true,
	"telegram_bot_token":     true,
	"telegram_owner_chat_id": true,

	"qqbot_enabled":      true,
	"qqbot_app_id":       true,
	"qqbot_app_secret":   true,
	"qqbot_owner_openid": true,

	"lansenger_enabled":              true,
	"lansenger_app_id":               true,
	"lansenger_app_secret":           true,
	"lansenger_gateway_url":          true,
	"lansenger_wss_url":              true,
	"lansenger_ignored_group_ids":    true,
	"lansenger_group_policy":         true,
	"lansenger_allowed_group_ids":    true,
	"lansenger_require_mention":      true,
	"lansenger_respond_to_at_all":    true,
	"lansenger_auto_mention_reply":   true,
	"lansenger_auto_quote_reply":     true,
	"lansenger_group_file_max_bytes": true,

	"weixin_enabled":    true,
	"weixin_token":      true,
	"weixin_base_url":   true,
	"weixin_cdn_url":    true,
	"weixin_account_id": true,

	"slack_enabled":     true,
	"slack_bot_token":   true,
	"slack_team_id":     true,
	"slack_team_name":   true,
	"slack_bot_user_id": true,
}

var ownerIMSecretKeys = map[string]string{
	"telegram_bot_token":   "telegram",
	"qqbot_app_secret":     "qq",
	"lansenger_app_secret": "lansenger",
	"weixin_token":         "weixin",
	"slack_bot_token":      "slack",
}

func (s *Service) ownerUserJSON(ctx context.Context, tenantID, ownerUserID, method, path string, body any, dest any) error {
	rec, token, err := s.ownerTokenPublic(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	return s.authAsOwner(ctx, tenantID, ownerUserID, &rec, &token, method, path, body, dest)
}

// OwnerIMSettings returns the redacted cloud IM settings plus runtime status.
func (s *Service) OwnerIMSettings(ctx context.Context, tenantID, ownerUserID string) (OwnerIMSettingsView, error) {
	if s == nil || s.System == nil {
		return OwnerIMSettingsView{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return OwnerIMSettingsView{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	var envelope struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodGet, "/api/v1/config", nil, &envelope); err != nil {
		return OwnerIMSettingsView{}, fmt.Errorf("%w: read bot IM config: %s", ErrSrv, err.Error())
	}
	out := OwnerIMSettingsView{
		Config:     map[string]any{},
		Configured: map[string]bool{},
		Status:     map[string]any{},
	}
	for key := range ownerIMSettingKeys {
		value, ok := envelope.AppConfig[key]
		if !ok {
			continue
		}
		if channel, secret := ownerIMSecretKeys[key]; secret {
			if strings.TrimSpace(fmt.Sprint(value)) != "" {
				out.Configured[channel] = true
			}
			continue
		}
		out.Config[key] = value
	}
	var warnings []string
	var imStatus struct {
		Items map[string]any `json:"items"`
	}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodGet, "/api/v1/im/status", nil, &imStatus); err == nil {
		for platform, item := range imStatus.Items {
			out.Status[platform] = item
		}
	} else {
		warnings = append(warnings, err.Error())
	}
	var weixinStatus map[string]any
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodGet, "/api/v1/im/weixin/status", nil, &weixinStatus); err == nil {
		out.Status["weixin"] = weixinStatus
	} else {
		// Dropping the error silently left the panel with no state for
		// this channel, and a missing state reads as "not connected".
		// Say that the cloud did not answer instead.
		warnings = append(warnings, err.Error())
	}
	out.Warning = strings.Join(warnings, "; ")
	return out, nil
}

// UpdateOwnerIMSettings applies one allowlisted patch to the cloud account's
// IM config. Empty secret values mean "keep the saved secret", matching the
// local settings password-box behavior; non-empty values replace it.
func (s *Service) UpdateOwnerIMSettings(ctx context.Context, tenantID, ownerUserID string, patch map[string]any) (OwnerIMSettingsView, error) {
	if s == nil || s.System == nil {
		return OwnerIMSettingsView{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return OwnerIMSettingsView{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	if len(patch) == 0 {
		return s.OwnerIMSettings(ctx, tenantID, ownerUserID)
	}
	for key := range patch {
		if !ownerIMSettingKeys[key] {
			return OwnerIMSettingsView{}, fmt.Errorf("%w: unsupported IM setting %q", ErrInvalidInput, key)
		}
	}
	var envelope struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodGet, "/api/v1/config", nil, &envelope); err != nil {
		return OwnerIMSettingsView{}, fmt.Errorf("%w: read bot IM config: %s", ErrSrv, err.Error())
	}
	if envelope.AppConfig == nil {
		envelope.AppConfig = map[string]any{}
	}
	for key, value := range patch {
		if value == nil {
			envelope.AppConfig[key] = ""
			continue
		}
		if _, secret := ownerIMSecretKeys[key]; secret {
			text, _ := value.(string)
			if strings.TrimSpace(text) == "" {
				continue
			}
			value = strings.TrimSpace(text)
		}
		envelope.AppConfig[key] = value
	}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodPut, "/api/v1/config", map[string]any{"app_config": envelope.AppConfig}, nil); err != nil {
		return OwnerIMSettingsView{}, fmt.Errorf("%w: write bot IM config: %s", ErrSrv, err.Error())
	}
	return s.OwnerIMSettings(ctx, tenantID, ownerUserID)
}

// OwnerIMWeixinQRStart and OwnerIMWeixinQRPoll proxy the cloud account's
// existing WeChat QR login flow. Hub never interprets the QR credential.
func (s *Service) OwnerIMWeixinQRStart(ctx context.Context, tenantID, ownerUserID string) (map[string]any, error) {
	var out map[string]any
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodPost, "/api/v1/im/weixin/qr/start", map[string]any{}, &out); err != nil {
		return nil, fmt.Errorf("%w: start WeChat QR login: %s", ErrSrv, err.Error())
	}
	return out, nil
}

func (s *Service) OwnerIMWeixinQRPoll(ctx context.Context, tenantID, ownerUserID, qrToken string) (map[string]any, error) {
	var out map[string]any
	body := map[string]string{"qrcode_token": strings.TrimSpace(qrToken)}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodPost, "/api/v1/im/weixin/qr/poll", body, &out); err != nil {
		return nil, fmt.Errorf("%w: poll WeChat QR login: %s", ErrSrv, err.Error())
	}
	return out, nil
}

// QQ Bot binding has the same scan-to-bind shape as the local settings page.
func (s *Service) OwnerIMQQBotQRStart(ctx context.Context, tenantID, ownerUserID string) (map[string]any, error) {
	var out map[string]any
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodPost, "/api/v1/im/qqbot/qr/start", map[string]any{}, &out); err != nil {
		return nil, fmt.Errorf("%w: start QQ Bot QR login: %s", ErrSrv, err.Error())
	}
	return out, nil
}

func (s *Service) OwnerIMQQBotQRPoll(ctx context.Context, tenantID, ownerUserID, qrToken string) (map[string]any, error) {
	var out map[string]any
	body := map[string]string{"qrcode_token": strings.TrimSpace(qrToken)}
	if err := s.ownerUserJSON(ctx, tenantID, ownerUserID, http.MethodPost, "/api/v1/im/qqbot/qr/poll", body, &out); err != nil {
		return nil, fmt.Errorf("%w: poll QQ Bot QR login: %s", ErrSrv, err.Error())
	}
	return out, nil
}
