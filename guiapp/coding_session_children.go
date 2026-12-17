package guiapp

import (
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
)

// codingSessionChildView is one durable read-only child of the open coding
// session's latest runtime ledger task, for the workbench subagent chip.
// Timestamps come straight from the ledger; Status reuses the MCP public
// vocabulary (admitted/running/waiting_review/completed/failed/cancelled/
// interrupted) so the chip never invents a second status language. The
// step/file detail is the in-memory trail snapshot (coding_session_child_trail.go)
// — absent for a finished child after an app restart, matching the ledger's
// summary-only durability.
type codingSessionChildView struct {
	ChildTaskID   string                   `json:"child_task_id"`
	Work          string                   `json:"work,omitempty"`
	Status        string                   `json:"status"`
	CreatedAt     string                   `json:"created_at,omitempty"`
	StartedAt     string                   `json:"started_at,omitempty"`
	FinishedAt    string                   `json:"finished_at,omitempty"`
	Summary       string                   `json:"summary,omitempty"`
	Steps         []codingSessionChildStep `json:"steps,omitempty"`
	FilesRead     []string                 `json:"files_read,omitempty"`
	FilesModified []string                 `json:"files_modified,omitempty"`
	FilesCreated  []string                 `json:"files_created,omitempty"`
	SearchCount   int                      `json:"search_count,omitempty"`
	CommandCount  int                      `json:"command_count,omitempty"`
	ReadCount     int                      `json:"read_count,omitempty"`
}

// GetCodingSessionChildren enumerates the read-only children the coding
// session's spawn_coding_agent admissions created. Synchronous nested agents
// (worker children in worktrees) never enter the ledger and are intentionally
// absent here.
func (a *App) GetCodingSessionChildren(projectPath string) []codingSessionChildView {
	ctx := a.codingSessionChildrenContext(projectPath)
	if ctx == nil {
		return nil
	}
	return codingSessionChildrenWithTrails(codingSessionChildrenFromStore(ctx.store, ctx.parentTaskID))
}

// codingSessionChildrenWithTrails folds the in-memory trail snapshots into the
// ledger rows. Children with no trail (never run in this process, or a run
// that finished before the app started) keep the summary-only view.
func codingSessionChildrenWithTrails(views []codingSessionChildView) []codingSessionChildView {
	for i := range views {
		trail, ok := codingChildTrailFor(views[i].ChildTaskID)
		if !ok {
			continue
		}
		views[i].Steps = trail.Steps
		views[i].FilesRead = trail.FilesRead
		views[i].FilesModified = trail.FilesModified
		views[i].FilesCreated = trail.FilesCreated
		views[i].SearchCount = trail.SearchCount
		views[i].CommandCount = trail.CommandCount
		views[i].ReadCount = trail.ReadCount
	}
	return views
}

// StopCodingSessionChild cancels one read-only child of the coding session's
// current runtime task: the live execution context first, then the durable
// ledger record. Unknown child ids fail closed, so a stale popover row can
// never cancel an unrelated task.
func (a *App) StopCodingSessionChild(projectPath, childTaskID string) error {
	childTaskID = strings.TrimSpace(childTaskID)
	if childTaskID == "" {
		return fmt.Errorf("child task id is required")
	}
	ctx := a.codingSessionChildrenContext(projectPath)
	if ctx == nil || ctx.store == nil || ctx.parentTaskID == "" {
		return fmt.Errorf("coding session children are unavailable")
	}
	tasks, err := ctx.store.ListChildTasks(ctx.parentTaskID)
	if err != nil {
		return err
	}
	found := false
	for _, task := range tasks {
		if task != nil && task.TaskID == childTaskID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("unknown child task for this coding session")
	}
	guiAdmittedChildExecutions.CancelChild(ctx.parentTaskID, childTaskID)
	_, err = ctx.store.CancelTask(childTaskID, time.Now())
	return err
}

// codingSessionChildrenContext resolves the sticky runtime ledger task the
// admissions recorded for this project session.
type codingSessionChildrenContext struct {
	handler      *IMMessageHandler
	userID       string
	parentTaskID string
	store        codingruntime.Store
}

func (a *App) codingSessionChildrenContext(projectPath string) *codingSessionChildrenContext {
	if a == nil {
		return nil
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return nil
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return nil
	}
	userID := projectSessionOwnerID(projectPath)
	mem := handler.getStickyCodingWorkbenchMemory(userID)
	return &codingSessionChildrenContext{
		handler:      handler,
		userID:       userID,
		parentTaskID: strings.TrimSpace(mem.RuntimeTaskID),
		store:        a.ensureCodingRuntimeStore(),
	}
}

// codingSessionChildrenFromStore is the pure enumeration the binding serves:
// ledger rows + durable results + attempt timestamps. The role label from the
// admission handle is process-local and not durable, so Work (RequestedWork)
// is the display text.
func codingSessionChildrenFromStore(store codingruntime.Store, parentTaskID string) []codingSessionChildView {
	parentTaskID = strings.TrimSpace(parentTaskID)
	if store == nil || parentTaskID == "" {
		return nil
	}
	tasks, err := store.ListChildTasks(parentTaskID)
	if err != nil || len(tasks) == 0 {
		return nil
	}
	results, _ := store.ListChildResults(parentTaskID)
	summaries := make(map[string]string, len(results))
	completedAt := make(map[string]time.Time, len(results))
	for _, result := range results {
		summaries[result.TaskID] = strings.TrimSpace(result.Summary)
		completedAt[result.TaskID] = result.CompletedAt
	}
	out := make([]codingSessionChildView, 0, len(tasks))
	taskIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if task == nil || strings.TrimSpace(task.TaskID) == "" {
			continue
		}
		taskIDs = append(taskIDs, task.TaskID)
	}
	// One query for every child's attempts when the store supports the bulk
	// reader; the per-task ListAttempts fallback keeps simple stores working.
	var attemptsByTask map[string][]*codingruntime.Attempt
	bulkOK := false
	if bulk, ok := store.(interface {
		ListAttemptsByTask([]string) (map[string][]*codingruntime.Attempt, error)
	}); ok {
		if loaded, err := bulk.ListAttemptsByTask(taskIDs); err == nil {
			attemptsByTask = loaded
			bulkOK = true
		}
	}
	for _, task := range tasks {
		if task == nil || strings.TrimSpace(task.TaskID) == "" {
			continue
		}
		view := codingSessionChildView{
			ChildTaskID: task.TaskID,
			Work:        strings.TrimSpace(task.RequestedWork),
			Status:      codingChildPublicStatus(task.Status),
			CreatedAt:   codingSessionChildTimestamp(task.CreatedAt),
			Summary:     summaries[task.TaskID],
		}
		// Elapsed time is attempt-borne; the latest attempt wins.
		var started, finished time.Time
		var attempts []*codingruntime.Attempt
		if bulkOK {
			attempts = attemptsByTask[task.TaskID]
		} else if loaded, err := store.ListAttempts(task.TaskID); err == nil {
			attempts = loaded
		}
		for _, attempt := range attempts {
			if attempt == nil {
				continue
			}
			if attempt.StartedAt.After(started) {
				started = attempt.StartedAt
			}
			if attempt.FinishedAt.After(finished) {
				finished = attempt.FinishedAt
			}
		}
		if finished.IsZero() {
			finished = completedAt[task.TaskID]
		}
		view.StartedAt = codingSessionChildTimestamp(started)
		view.FinishedAt = codingSessionChildTimestamp(finished)
		out = append(out, view)
	}
	return out
}

func codingSessionChildTimestamp(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
