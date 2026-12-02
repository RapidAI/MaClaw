package guiapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DesktopBotSSHSession is one owner-scoped SSH terminal session on the srv
// hosting this bot. LastOutput is a bounded status line, not scrollback.
type DesktopBotSSHSession struct {
	SessionID  string `json:"session_id"`
	HostID     string `json:"host_id"`
	HostLabel  string `json:"host_label,omitempty"`
	Status     string `json:"status"`
	LastOutput string `json:"last_output,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	UpdatedAt  int64  `json:"updated_at,omitempty"`
}

// DesktopBotSSHBackgroundTask is one remote nohup task managed through SSH.
type DesktopBotSSHBackgroundTask struct {
	TaskID    string `json:"task_id"`
	SessionID string `json:"session_id"`
	Command   string `json:"command"`
	TaskRole  string `json:"task_role,omitempty"`
	Status    string `json:"status"`
	PID       string `json:"pid,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	LastCheck string `json:"last_check,omitempty"`
}

// DesktopBotSSHState is Hub's owner-scoped SSH snapshot. Scope stays in the
// payload so the page can tell the person these connections may be shared by
// more than one of their bots.
type DesktopBotSSHState struct {
	Scope           string                        `json:"scope"`
	Sessions        []DesktopBotSSHSession        `json:"sessions"`
	BackgroundTasks []DesktopBotSSHBackgroundTask `json:"background_tasks"`
}

// ListDesktopBotSSHState reads SSH sessions and remote background tasks for
// the owner account behind this bot. Hub validates bot ownership and proxies
// to the MaClawSrv node hosting that bot.
func (a *App) ListDesktopBotSSHState(botID string) (DesktopBotSSHState, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return DesktopBotSSHState{}, fmt.Errorf("bot id is required")
	}
	var out DesktopBotSSHState
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/ssh/state"
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 15*time.Second); err != nil {
		return DesktopBotSSHState{}, err
	}
	if out.Sessions == nil {
		out.Sessions = []DesktopBotSSHSession{}
	}
	if out.BackgroundTasks == nil {
		out.BackgroundTasks = []DesktopBotSSHBackgroundTask{}
	}
	return out, nil
}

// CloseDesktopBotSSHSession disconnects one SSH terminal session. Remote
// background tasks survive by design; use KillDesktopBotSSHBackgroundTask for
// those.
func (a *App) CloseDesktopBotSSHSession(botID, sessionID string) error {
	botID = strings.TrimSpace(botID)
	sessionID = strings.TrimSpace(sessionID)
	if botID == "" || sessionID == "" {
		return fmt.Errorf("bot id and session id are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/ssh/sessions/" + url.PathEscape(sessionID) + "/close"
	return a.desktopBotCall(context.Background(), http.MethodPost, path, map[string]string{}, nil, 15*time.Second)
}

// KillDesktopBotSSHBackgroundTask terminates one remote background process.
func (a *App) KillDesktopBotSSHBackgroundTask(botID, taskID string) error {
	botID = strings.TrimSpace(botID)
	taskID = strings.TrimSpace(taskID)
	if botID == "" || taskID == "" {
		return fmt.Errorf("bot id and task id are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/ssh/background-tasks/" + url.PathEscape(taskID) + "/kill"
	return a.desktopBotCall(context.Background(), http.MethodPost, path, map[string]string{}, nil, 15*time.Second)
}
