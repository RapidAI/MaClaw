package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrSSHUnsupported marks a bot whose srv predates the SSH management
// endpoints. The state read is the only probe: it returns 200 even when the
// owner has no SSH resources, so a 404 there can only mean the route itself
// is missing — a version problem the owner can act on, not an empty account.
var ErrSSHUnsupported = errors.New("the srv hosting this bot is too old for SSH management; upgrade it first")

// SSHSessionView is MaClawSrv's owner-safe terminal-session projection.
type SSHSessionView struct {
	SessionID  string `json:"session_id"`
	HostID     string `json:"host_id"`
	HostLabel  string `json:"host_label,omitempty"`
	Status     string `json:"status"`
	LastOutput string `json:"last_output,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	UpdatedAt  int64  `json:"updated_at,omitempty"`
}

// SSHBackgroundTaskView is MaClawSrv's owner-safe remote task projection.
type SSHBackgroundTaskView struct {
	TaskID    string `json:"task_id"`
	SessionID string `json:"session_id"`
	Command   string `json:"command"`
	TaskRole  string `json:"task_role,omitempty"`
	Status    string `json:"status"`
	PID       string `json:"pid,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	LastCheck string `json:"last_check,omitempty"`
}

// SSHState is the SSH management snapshot for the owner's MaClawSrv account.
// Desktop bots share that account-scoped SSH pool; validating the bot id is
// still required because this route must not become an unauthenticated owner
// control surface.
type SSHState struct {
	Scope           string                  `json:"scope"`
	Sessions        []SSHSessionView        `json:"sessions"`
	BackgroundTasks []SSHBackgroundTaskView `json:"background_tasks"`
}

func (s *Service) loadOwnedBotForSSH(ctx context.Context, tenantID, userID, botID string) (Bot, error) {
	if s == nil {
		return Bot{}, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return Bot{}, err
	}
	// ownedBot is the canonical ownership rule for every other bot surface:
	// it also accepts the MaClawSrv instance id as an alias and applies the
	// same owner comparison. Duplicating a narrower check here would make the
	// SSH routes answer differently from the rest of the bot API.
	bot, ok := ownedBot(rec, userID, botID)
	if !ok {
		return Bot{}, ErrNotFound
	}
	return bot, nil
}

func (s *Service) botSSHOwnerAuth(ctx context.Context, tenantID, userID, botID string) (record, string, error) {
	bot, err := s.loadOwnedBotForSSH(ctx, tenantID, userID, botID)
	if err != nil {
		return record{}, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.ownerTokenOn(ctx, tenantID, userID, bot.NodeID)
}

// BotSSHState lists the owner-scoped SSH sessions and remote background tasks
// on the srv that hosts this bot.
func (s *Service) BotSSHState(ctx context.Context, tenantID, userID, botID string) (SSHState, error) {
	fresh, token, err := s.botSSHOwnerAuth(ctx, tenantID, userID, botID)
	if err != nil {
		return SSHState{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out SSHState
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, "/api/v1/ssh/state", nil, &out); err != nil {
		if errors.Is(err, ErrSrvNotFound) {
			return SSHState{}, fmt.Errorf("%w", ErrSSHUnsupported)
		}
		return SSHState{}, err
	}
	out.Scope = "owner"
	if out.Sessions == nil {
		out.Sessions = []SSHSessionView{}
	}
	if out.BackgroundTasks == nil {
		out.BackgroundTasks = []SSHBackgroundTaskView{}
	}
	if s.LocalRelaySSHState != nil {
		out.Sessions = append(out.Sessions, s.LocalRelaySSHState(tenantID, userID, botID)...)
	}
	return out, nil
}

// CloseBotSSHSession closes one owner-scoped terminal session on the srv that
// hosts this bot. Remote nohup tasks are deliberately left running.
func (s *Service) CloseBotSSHSession(ctx context.Context, tenantID, userID, botID, sessionID string) error {
	fresh, token, err := s.botSSHOwnerAuth(ctx, tenantID, userID, botID)
	if err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ErrNotFound
	}
	if strings.HasPrefix(sessionID, "relay:") {
		if s.CloseLocalRelaySSH == nil {
			return ErrNotFound
		}
		return s.CloseLocalRelaySSH(tenantID, userID, botID, sessionID)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	path := "/api/v1/ssh/sessions/" + url.PathEscape(sessionID) + "/close"
	return s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, path, map[string]any{}, nil)
}

// KillBotSSHBackgroundTask terminates one owner-scoped remote background task.
func (s *Service) KillBotSSHBackgroundTask(ctx context.Context, tenantID, userID, botID, taskID string) error {
	fresh, token, err := s.botSSHOwnerAuth(ctx, tenantID, userID, botID)
	if err != nil {
		return err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	path := "/api/v1/ssh/background-tasks/" + url.PathEscape(taskID) + "/kill"
	return s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, path, map[string]any{}, nil)
}
