package guiapp

import (
	"context"
	"net/http"
	"time"
)

// BotIMSettings reads the cloud MBot's redacted IM binding state. Secret
// values are write-only: the Hub response contains presence flags instead.
func (a *App) BotIMSettings() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/im-settings", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// SetBotIMSettings patches allowlisted cloud MBot IM settings. Empty secret
// strings are preserved server-side, matching local password-box semantics.
func (a *App) SetBotIMSettings(patch map[string]interface{}) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	body := map[string]interface{}{"patch": patch}
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/im-settings", body, &out, 35*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) StartBotIMWeixinQRLogin() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/weixin/qr/start", map[string]interface{}{}, &out, 25*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) PollBotIMWeixinQRLogin(qrToken string) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	body := map[string]interface{}{"qrcode_token": qrToken}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/weixin/qr/poll", body, &out, 70*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) StartBotIMQQBotQRLogin() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/qqbot/qr/start", map[string]interface{}{}, &out, 25*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) PollBotIMQQBotQRLogin(qrToken string) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	body := map[string]interface{}{"qrcode_token": qrToken}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/qqbot/qr/poll", body, &out, 70*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}
