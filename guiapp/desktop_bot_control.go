package guiapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The team-wide MBot settings (the 完全控制/询问 switch and the material
// upload limit) and the person's approve/reject answer to a held cross-bot
// delegate. All live on the Hub: the switch gates server-side dispatch, Hub
// enforces the upload limit, and an approved delegate is dispatched by Hub
// itself, so none of these depends on this GUI staying open.

// GetBotControlMode reads the team's control mode: "ask" or "full".
func (a *App) GetBotControlMode() (string, error) {
	if a == nil {
		return "", errDesktopBotUnavailable
	}
	var out struct {
		ControlMode string `json:"control_mode"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/control-mode", nil, &out, 15*time.Second); err != nil {
		return "", err
	}
	mode := strings.ToLower(strings.TrimSpace(out.ControlMode))
	if mode != "full" {
		mode = "ask"
	}
	return mode, nil
}

// SetBotControlMode flips the team's control mode. "full" is 完全控制: no
// bot-to-bot delegate is person-gated any more, payment class included.
func (a *App) SetBotControlMode(mode string) (string, error) {
	if a == nil {
		return "", errDesktopBotUnavailable
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "full" && mode != "ask" {
		mode = "ask"
	}
	var out struct {
		ControlMode string `json:"control_mode"`
	}
	body := map[string]string{"control_mode": mode}
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/control-mode", body, &out, 15*time.Second); err != nil {
		return "", err
	}
	saved := strings.ToLower(strings.TrimSpace(out.ControlMode))
	if saved != "full" {
		saved = "ask"
	}
	return saved, nil
}

// GetBotUploadLimit reads the team-wide material upload limit in MB. An
// older Hub has no such route; callers then keep the 200 MB fallback so a
// new GUI never promises a size that Hub would refuse.
func (a *App) GetBotUploadLimit() (int64, error) {
	if a == nil {
		return 0, errDesktopBotUnavailable
	}
	var out struct {
		MaxMB int64 `json:"max_mb"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/upload-limit", nil, &out, 15*time.Second); err != nil {
		return 0, err
	}
	return desktop.ClampUploadMB(out.MaxMB), nil
}

// SetBotUploadLimit writes the team-wide material upload limit in MB.
func (a *App) SetBotUploadLimit(maxMB int64) (int64, error) {
	if a == nil {
		return 0, errDesktopBotUnavailable
	}
	if maxMB < desktop.UploadMinMB || maxMB > desktop.UploadDefaultMB {
		return 0, fmt.Errorf("upload limit must be %d to %d MB", desktop.UploadMinMB, desktop.UploadDefaultMB)
	}
	var out struct {
		MaxMB int64 `json:"max_mb"`
	}
	body := map[string]int64{"max_mb": maxMB}
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/upload-limit", body, &out, 15*time.Second); err != nil {
		return 0, err
	}
	return desktop.ClampUploadMB(out.MaxMB), nil
}

// ApproveDesktopBotCrossNote is the person's 允许 on a held delegate. Hub
// dispatches the order itself afterwards.
func (a *App) ApproveDesktopBotCrossNote(botID, noteID string) error {
	return a.decideDesktopBotCrossNote(botID, noteID, "approve")
}

// RejectDesktopBotCrossNote is the person's 拒绝 on a held delegate. The
// order never runs and the sender is told once.
func (a *App) RejectDesktopBotCrossNote(botID, noteID string) error {
	return a.decideDesktopBotCrossNote(botID, noteID, "reject")
}

func (a *App) decideDesktopBotCrossNote(botID, noteID, action string) error {
	if a == nil {
		return errDesktopBotUnavailable
	}
	botID = strings.TrimSpace(botID)
	noteID = strings.TrimSpace(noteID)
	if botID == "" || noteID == "" {
		return errDesktopBotID
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/cross-notes/" + url.PathEscape(noteID) + "/" + action
	return a.desktopBotCall(context.Background(), http.MethodPost, path, nil, nil, 30*time.Second)
}
