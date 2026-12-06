package agentservice

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// ErrSSHResourceNotFound marks a close/kill target that this principal does
// not own or that no longer exists. Handlers map it to 404; any other error
// from these operations is an operational failure (the remote kill itself
// failed, the session died mid-command), which must surface as such rather
// than being misreported as a missing resource.
var ErrSSHResourceNotFound = errors.New("ssh resource not found")

// SSHSessionView is the owner-safe projection of one live SSH session. It
// intentionally excludes authentication material, local filesystem paths, and
// the full terminal scrollback.
type SSHSessionView struct {
	SessionID  string `json:"session_id"`
	HostID     string `json:"host_id"`
	HostLabel  string `json:"host_label,omitempty"`
	Status     string `json:"status"`
	LastOutput string `json:"last_output,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	UpdatedAt  int64  `json:"updated_at,omitempty"`
}

// SSHBackgroundTaskView is the owner-safe projection of one remote background
// task. The command is included because this surface is the owner's management
// console, matching the existing local GUI task manager.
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

// SSHStateView is the complete owner-scoped SSH management snapshot.
type SSHStateView struct {
	Sessions        []SSHSessionView        `json:"sessions"`
	BackgroundTasks []SSHBackgroundTaskView `json:"background_tasks"`
}

// sanitizeSSHOutputLine prepares one raw terminal line for display outside
// the terminal: ANSI escape sequences and control characters are meaningless
// in the management panel (and ugly to render), so they are stripped here
// rather than in every client.
func sanitizeSSHOutputLine(line string) string {
	line = remote.StripANSI(line)
	line = strings.TrimSpace(line)
	const maxRunes = 400
	runes := []rune(line)
	if len(runes) > maxRunes {
		line = string(runes[:maxRunes])
	}
	return line
}

func formatSSHTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	// Fixed-width fractional seconds: the task list is sorted lexicographically
	// by this string, and RFC3339Nano's trimmed fraction (".5" vs ".12") does
	// not order like time does. With a fixed width, string order IS time order.
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
}

func (e *CoreAgentExecutor) existingSSHResourcesForUser(tenantID, userID string) *coreAgentSSHResources {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.userSSH == nil {
		return nil
	}
	return e.userSSH[strings.TrimSpace(tenantID)+":"+strings.TrimSpace(userID)]
}

// SSHStateForUser returns every SSH resource owned by this tenant:user pair.
// The executor already keeps a separate manager per principal, so no other
// tenant or user can appear in this projection.
func (e *CoreAgentExecutor) SSHStateForUser(tenantID, userID string) SSHStateView {
	resources := e.existingSSHResourcesForUser(tenantID, userID)
	if resources == nil {
		return SSHStateView{Sessions: []SSHSessionView{}, BackgroundTasks: []SSHBackgroundTaskView{}}
	}
	out := SSHStateView{Sessions: []SSHSessionView{}, BackgroundTasks: []SSHBackgroundTaskView{}}
	if resources.mgr != nil {
		for _, session := range resources.mgr.List() {
			if session == nil {
				continue
			}
			summary := session.GetSummary()
			createdAt := session.CreatedAtCopy()
			out.Sessions = append(out.Sessions, SSHSessionView{
				SessionID:  summary.SessionID,
				HostID:     summary.HostID,
				HostLabel:  summary.HostLabel,
				Status:     summary.Status,
				LastOutput: sanitizeSSHOutputLine(summary.LastOutput),
				CreatedAt:  formatSSHTime(createdAt),
				UpdatedAt:  summary.UpdatedAt,
			})
		}
	}
	ownerID := memoryOwnerIDForPrincipal(Principal{TenantID: tenantID, UserID: userID})
	if resources.bg != nil {
		for _, task := range resources.bg.ListTasksForOwner(ownerID) {
			if task == nil {
				continue
			}
			// Refresh at most once per 15s per task — the same staleness
			// budget the GUI's own SSH task list uses. Without it, a panel
			// polling every 5s starts one remote SSH check round trip per
			// task per poll, multiplying churn on the owner's servers for
			// no freshness the person can use.
			if task.Status.IsActive() && (task.LastCheck.IsZero() || time.Since(task.LastCheck) > 15*time.Second) {
				resources.bg.RefreshTaskStatusAsyncForOwner(task.TaskID, 20, ownerID)
			}
			out.BackgroundTasks = append(out.BackgroundTasks, SSHBackgroundTaskView{
				TaskID:    task.TaskID,
				SessionID: task.SessionID,
				Command:   task.Command,
				TaskRole:  task.TaskRole,
				Status:    task.Status.String(),
				PID:       task.PID,
				StartedAt: formatSSHTime(task.StartedAt),
				LastCheck: formatSSHTime(task.LastCheck),
			})
		}
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].SessionID < out.Sessions[j].SessionID })
	sort.Slice(out.BackgroundTasks, func(i, j int) bool { return out.BackgroundTasks[i].StartedAt > out.BackgroundTasks[j].StartedAt })
	return out
}

// CloseSSHSessionForUser closes one terminal session in the caller's own
// per-principal manager. Background tasks are intentionally not killed: they
// are designed to survive SSH disconnects and have their own explicit kill
// operation.
func (e *CoreAgentExecutor) CloseSSHSessionForUser(tenantID, userID, sessionID string) error {
	resources := e.existingSSHResourcesForUser(tenantID, userID)
	sessionID = strings.TrimSpace(sessionID)
	if resources == nil || resources.mgr == nil || sessionID == "" {
		return fmt.Errorf("%w: session %s", ErrSSHResourceNotFound, sessionID)
	}
	if _, ok := resources.mgr.Get(sessionID); !ok {
		return fmt.Errorf("%w: session %s", ErrSSHResourceNotFound, sessionID)
	}
	resources.mgr.RemoveSession(sessionID)
	return nil
}

// KillSSHBackgroundTaskForUser terminates one remote background task with the
// same owner authorization the ssh tool uses.
func (e *CoreAgentExecutor) KillSSHBackgroundTaskForUser(tenantID, userID, taskID string) error {
	resources := e.existingSSHResourcesForUser(tenantID, userID)
	taskID = strings.TrimSpace(taskID)
	if resources == nil || resources.bg == nil || taskID == "" {
		return fmt.Errorf("%w: task %s", ErrSSHResourceNotFound, taskID)
	}
	ownerID := memoryOwnerIDForPrincipal(Principal{TenantID: tenantID, UserID: userID})
	if err := resources.bg.AuthorizeTaskOwner(taskID, ownerID); err != nil {
		return fmt.Errorf("%w: task %s", ErrSSHResourceNotFound, taskID)
	}
	return resources.bg.KillTaskForOwner(taskID, ownerID)
}
