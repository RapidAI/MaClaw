package guiapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// P2-1: 布宝派发层的执行并发上限与排队态。
//
// 队列只有一个入口（BubaoCreateTask / BubaoCreateRoutedTask），默认 FIFO，
// 不插队：确认、插需求只作用在已经运行的任务上，不会进入队列。
//
// 排队项是「预创建」的：入队时不创建任何任务目录、远端资源或 watcher 条目，
// 只返回一个合成的排队 project_path（bubao-queue-<n>）并把它登记到内存里的
// mcpRuns（不落盘，所以重启后自然消失）。轮到它时才真正派发，拿到真实路径
// 后发 bubao:queue-update 让前端把行从合成路径切到真实路径。取消排队直接
// 移除条目，因此不会留下空目录或汇报。
//
// 并发槽位只记「正在执行」的任务（真实路径集合 + 正在派发中的预留数）；
// watcher 的观察上限 64 不是执行并发：槽位满或观察名单满时新任务继续留在
// 队列里，并如实回报「排队中」。

const (
	// bubaoQueuePathPrefix marks the synthetic project path of a queued task.
	bubaoQueuePathPrefix = "bubao-queue-"
	// bubaoQueueRestartNotice is the explicit restart policy copy: queued
	// tasks that never started are not kept after a restart by default.
	bubaoQueueRestartNotice = "重启后未开始的排队任务不保留"
	bubaoQueueFileVersion   = 1
	bubaoQueueFileName      = "bubao_dispatch_queue.json"
)

var errMCPTaskQueued = errors.New("任务还在排队，等前面的任务结束后再发指令")

// bubaoQueueConfigPumpHook is wired in init. PatchConfigFields is reachable
// from package-level var initializers; calling the queue pump statically from
// there would close a package initialization cycle through bubaoSendCommandFn.
var bubaoQueueConfigPumpHook func(*App)

func init() {
	bubaoQueueConfigPumpHook = func(a *App) {
		a.bubaoQueuePump()
	}
}

// bubaoPeekConfigForQueue reads the published config snapshot without disk
// I/O. A bare test App with no data home falls back to defaults instead of
// touching the real user config.
func bubaoPeekConfigForQueue(a *App) (corelib.AppConfig, bool) {
	if a == nil {
		return corelib.AppConfig{}, false
	}
	if cfg := a.PeekConfig(); cfg != nil {
		return *cfg, true
	}
	if strings.TrimSpace(a.testHomeDir) == "" {
		return corelib.AppConfig{}, false
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.AppConfig{}, false
	}
	return cfg, true
}

// bubaoMaxConcurrentTasksFn resolves the execution cap. Tests replace it to
// pin a cap without writing config. It reads config outside the queue lock.
var bubaoMaxConcurrentTasksFn = func(a *App) int {
	cfg, ok := bubaoPeekConfigForQueue(a)
	if !ok {
		return corelib.DefaultBubaoMaxConcurrentTasks
	}
	return corelib.BubaoMaxConcurrentTasksValue(cfg)
}

// bubaoQueueRestoreOnRestartFn decides the restart policy: false (default)
// cancels not-yet-started queued tasks explicitly; true restores them from
// the small local queue file.
var bubaoQueueRestoreOnRestartFn = func(a *App) bool {
	cfg, ok := bubaoPeekConfigForQueue(a)
	if !ok {
		return false
	}
	return corelib.BubaoQueueRestoreOnRestartValue(cfg)
}

// bubaoDispatchJob is one dispatch request waiting to run. It carries only
// what BubaoCreateTask / BubaoCreateRoutedTask already received (no secrets):
// model selection is resolved at dispatch time so a queued task does not
// change its model while it waits.
type bubaoDispatchJob struct {
	Legacy         bool               `json:"legacy,omitempty"`
	Name           string             `json:"name,omitempty"`
	Prompt         string             `json:"prompt,omitempty"`
	Mode           string             `json:"mode,omitempty"`
	WorkingDir     string             `json:"working_dir,omitempty"`
	Location       string             `json:"location,omitempty"`
	GrantID        string             `json:"grant_id,omitempty"`
	CloudAgentID   string             `json:"cloud_agent_id,omitempty"`
	Attachments    []string           `json:"attachments,omitempty"`
	Provider       string             `json:"provider,omitempty"`
	Model          string             `json:"model,omitempty"`
	PermissionMode string             `json:"permission_mode,omitempty"`
	Pick           bubaoTaskModelPick `json:"pick,omitempty"`
	Goal           string             `json:"goal,omitempty"`
}

func (j bubaoDispatchJob) routedOptions() BubaoCreateTaskOptions {
	return BubaoCreateTaskOptions{
		Name:           j.Name,
		Prompt:         j.Prompt,
		Mode:           j.Mode,
		WorkingDir:     j.WorkingDir,
		Location:       j.Location,
		GrantID:        j.GrantID,
		CloudAgentID:   j.CloudAgentID,
		Attachments:    append([]string(nil), j.Attachments...),
		Provider:       j.Provider,
		Model:          j.Model,
		PermissionMode: j.PermissionMode,
	}
}

// bubaoDispatchEntry is one queued task.
type bubaoDispatchEntry struct {
	ID        string           `json:"id"`
	CreatedAt time.Time        `json:"created_at"`
	Limit     int              `json:"-"`
	Job       bubaoDispatchJob `json:"job"`
}

// bubaoQueuePathIsQueued reports whether path is a synthetic queued-task path.
func bubaoQueuePathIsQueued(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(trimmed), bubaoQueuePathPrefix)
}

func bubaoQueueIDNumber(id string) int64 {
	rest := strings.TrimSpace(id)
	if !strings.HasPrefix(strings.ToLower(rest), bubaoQueuePathPrefix) {
		return 0
	}
	rest = rest[len(bubaoQueuePathPrefix):]
	n, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// bubaoQueueJobName derives the display name a queued row shows.
func bubaoQueueJobName(job bubaoDispatchJob) string {
	if name := taskNameForCreate(job.Name, true); name != "" {
		return name
	}
	if name := taskNameForCreate(recentTaskDisplayTitle(job.Prompt), false); name != "" {
		return name
	}
	return "排队任务"
}

// bubaoQueueEntryView builds the synthetic MCP view of one queued entry.
func bubaoQueueEntryView(entry *bubaoDispatchEntry, position, limit int) mcpTaskView {
	if entry == nil {
		return mcpTaskView{}
	}
	job := entry.Job
	location := strings.TrimSpace(job.Location)
	if normalized, err := mcpNormalizeLocation(mcpCreateArgs{Location: job.Location, GrantID: job.GrantID}); err == nil {
		location = normalized
	}
	view := mcpTaskView{
		ProjectPath:   entry.ID,
		TaskID:        entry.ID,
		Name:          bubaoQueueJobName(job),
		Mode:          strings.TrimSpace(job.Mode),
		Status:        mcpStatusQueued,
		Location:      location,
		GrantID:       strings.TrimSpace(job.GrantID),
		WorkingDir:    strings.TrimSpace(job.WorkingDir),
		QueuePosition: position,
		QueueLimit:    limit,
		Permission:    bubaoExplicitTaskPermissionSnapshot(strings.TrimSpace(job.PermissionMode)),
	}
	pick := job.Pick
	if pick.Provider != "" || pick.Model != "" {
		view.Provider = pick.Provider
		view.Model = pick.Model
		view.ProviderEffective = pick.Provider
		view.ModelEffective = pick.Model
	}
	view.ProviderRequested = pick.RequestedProvider
	view.ModelRequested = pick.RequestedModel
	return view
}

// bubaoQueueRegisterQueuedRecord stores the synthetic queued view in the
// in-memory MCP registry so get_task / list_tasks / progress / patrol can see
// it. It is never persisted.
func (a *App) bubaoQueueRegisterQueuedRecord(view mcpTaskView) {
	if a == nil || strings.TrimSpace(view.ProjectPath) == "" {
		return
	}
	rec := mcpRunRecordFromView(view)
	if rec == nil {
		return
	}
	a.mcpRunsMu.Lock()
	if a.mcpRuns == nil {
		a.mcpRuns = map[string]*mcpRunRecord{}
	}
	a.mcpRuns[view.ProjectPath] = rec
	a.mcpRunsMu.Unlock()
}

// bubaoQueueDropRecord removes the synthetic queued record once the entry is
// promoted or cancelled. It only touches a still-queued record.
func (a *App) bubaoQueueDropRecord(id string) {
	if a == nil || strings.TrimSpace(id) == "" {
		return
	}
	a.mcpRunsMu.Lock()
	if rec := a.mcpRuns[id]; rec != nil && rec.Status == mcpStatusQueued {
		delete(a.mcpRuns, id)
	}
	a.mcpRunsMu.Unlock()
}

// bubaoQueueRow is one queued task as the patrol / reporters see it.
type bubaoQueueRow struct {
	ID         string
	Name       string
	Mode       string
	WorkingDir string
	Position   int
	Limit      int
	CreatedAt  time.Time
}

// bubaoQueueSnapshot copies the queued entries in FIFO order.
func (a *App) bubaoQueueSnapshot() []bubaoQueueRow {
	if a == nil {
		return nil
	}
	a.bubaoQueueMu.Lock()
	defer a.bubaoQueueMu.Unlock()
	out := make([]bubaoQueueRow, 0, len(a.bubaoQueueEntries))
	for i, entry := range a.bubaoQueueEntries {
		if entry == nil {
			continue
		}
		out = append(out, bubaoQueueRow{
			ID:         entry.ID,
			Name:       bubaoQueueJobName(entry.Job),
			Mode:       strings.TrimSpace(entry.Job.Mode),
			WorkingDir: strings.TrimSpace(entry.Job.WorkingDir),
			Position:   i + 1,
			Limit:      entry.Limit,
			CreatedAt:  entry.CreatedAt,
		})
	}
	return out
}

// bubaoQueueOverlay keeps a queued view's position and current limit fresh.
func (a *App) bubaoQueueOverlay(view mcpTaskView) mcpTaskView {
	if a == nil || strings.TrimSpace(view.Status) != mcpStatusQueued {
		return view
	}
	if !bubaoQueuePathIsQueued(view.ProjectPath) {
		return view
	}
	a.bubaoQueueMu.Lock()
	defer a.bubaoQueueMu.Unlock()
	for i, entry := range a.bubaoQueueEntries {
		if entry == nil {
			continue
		}
		if strings.EqualFold(entry.ID, view.ProjectPath) {
			view.QueuePosition = i + 1
			if entry.Limit > 0 {
				view.QueueLimit = entry.Limit
			}
			break
		}
	}
	return view
}

// bubaoDispatchTerminalStatus reports whether a task status ends the
// execution: only then does a task give its concurrency slot back. Parked
// states (waiting for confirmation/review, unknown) still occupy their slot
// so the number of in-progress tasks never exceeds the cap.
func bubaoDispatchTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case mcpStatusCompleted, mcpStatusFailed, mcpStatusCancelled, mcpStatusIdle:
		return true
	}
	return false
}

// bubaoDispatchResultRunning reports the real path of a dispatch result that
// is actually running and therefore takes a concurrency slot.
func bubaoDispatchResultRunning(result map[string]any, err error) (string, bool) {
	if err != nil || result == nil {
		return "", false
	}
	if failed, _ := result["failed"].(bool); failed {
		return "", false
	}
	status, _ := result["status"].(string)
	path, _ := result["project_path"].(string)
	path = normalizeProjectSessionPath(path)
	if strings.TrimSpace(status) != mcpStatusRunning || path == "" || bubaoQueuePathIsQueued(path) {
		return "", false
	}
	return path, true
}

// BubaoCreateTask creates a task through the same function the MCP host tool
// uses. It does not speak JSON-RPC, and it does not set dry-run.
//
// The task goes through the single dispatch queue: when the concurrency cap
// or the watcher roster is full it is reported as queued instead of pretend-
// running.
func (a *App) BubaoCreateTask(name, prompt, mode, workingDir, location string) (map[string]any, error) {
	return a.bubaoQueueSubmit(bubaoDispatchJob{
		Legacy:     true,
		Name:       name,
		Prompt:     prompt,
		Mode:       mode,
		WorkingDir: workingDir,
		Location:   location,
		Goal:       prompt,
	})
}

// BubaoCreateRoutedTask creates a task on the chosen target. It shares the
// old path's queue and watch registration, so cloud and remote tasks are
// reported the same way local ones are.
func (a *App) BubaoCreateRoutedTask(opts BubaoCreateTaskOptions) (map[string]any, error) {
	// 这件活自己挑的模型（只对下一件活）；没挑时用设置里保存的模型搭配
	// 任务半。挑不动就回落，并把回落写进结果里 —— 板面要能说清「你选的
	// 那个没赶上，它跑的是哪个」。排队的活也在派发这一该把模型定死。
	pick := a.bubaoResolveDispatchTaskModel(opts.Provider, opts.Model)
	return a.bubaoQueueSubmit(bubaoDispatchJob{
		Name:           opts.Name,
		Prompt:         opts.Prompt,
		Mode:           opts.Mode,
		WorkingDir:     opts.WorkingDir,
		Location:       opts.Location,
		GrantID:        opts.GrantID,
		CloudAgentID:   opts.CloudAgentID,
		Attachments:    append([]string(nil), opts.Attachments...),
		Provider:       opts.Provider,
		Model:          opts.Model,
		PermissionMode: opts.PermissionMode,
		Pick:           pick,
		Goal:           opts.Prompt,
	})
}

// bubaoQueueSubmit is the single dispatcher entry: start immediately when the
// queue is empty and a slot is free, otherwise enqueue at the tail (FIFO).
func (a *App) bubaoQueueSubmit(job bubaoDispatchJob) (map[string]any, error) {
	if a == nil {
		return bubaoRunDispatchJob(nil, job)
	}
	limit := bubaoMaxConcurrentTasksFn(a)
	a.bubaoQueueMu.Lock()
	if a.bubaoQueueActive == nil {
		a.bubaoQueueActive = map[string]bool{}
	}
	canStart := len(a.bubaoQueueEntries) == 0 &&
		len(a.bubaoQueueActive)+a.bubaoQueueInFlight < limit &&
		bubaoWatchHasRoom()
	if canStart {
		a.bubaoQueueInFlight++
		a.bubaoQueueMu.Unlock()
		result, err := bubaoRunDispatchJob(a, job)
		path, active := bubaoDispatchResultRunning(result, err)
		a.bubaoQueueMu.Lock()
		if a.bubaoQueueInFlight > 0 {
			a.bubaoQueueInFlight--
		}
		if active {
			a.bubaoQueueActive[path] = true
		}
		a.bubaoQueueMu.Unlock()
		a.bubaoQueuePump()
		return result, err
	}
	a.bubaoQueueSeq++
	id := bubaoQueuePathPrefix + strconv.FormatInt(a.bubaoQueueSeq, 10)
	entry := &bubaoDispatchEntry{ID: id, CreatedAt: time.Now(), Limit: limit, Job: job}
	a.bubaoQueueEntries = append(a.bubaoQueueEntries, entry)
	position := len(a.bubaoQueueEntries)
	a.bubaoQueueMu.Unlock()

	view := bubaoQueueEntryView(entry, position, limit)
	a.bubaoQueueRegisterQueuedRecord(view)
	a.bubaoQueuePersist()
	result := bubaoTaskMap(view)
	result["queue_position"] = position
	result["queue_limit"] = limit
	result["queue_notice"] = bubaoQueueRestartNotice
	return result, nil
}

// bubaoQueuePump starts queued entries in FIFO order while a slot and a
// watcher roster place are free. Re-entrant calls (a release triggered by a
// job that is itself running inside the pump) only flag another pass; the
// loop re-checks capacity after each job finishes.
func (a *App) bubaoQueuePump() {
	if a == nil {
		return
	}
	a.bubaoQueueMu.Lock()
	if a.bubaoQueuePumping {
		a.bubaoQueuePumpAgain = true
		a.bubaoQueueMu.Unlock()
		return
	}
	a.bubaoQueuePumping = true
	a.bubaoQueueMu.Unlock()
	defer func() {
		a.bubaoQueueMu.Lock()
		a.bubaoQueuePumping = false
		a.bubaoQueueMu.Unlock()
	}()
	for {
		limit := bubaoMaxConcurrentTasksFn(a)
		a.bubaoQueueMu.Lock()
		a.bubaoQueuePumpAgain = false
		eligible := len(a.bubaoQueueEntries) > 0 &&
			len(a.bubaoQueueActive)+a.bubaoQueueInFlight < limit
		if eligible && !bubaoWatchHasRoom() {
			eligible = false
		}
		if !eligible {
			a.bubaoQueueMu.Unlock()
			return
		}
		entry := a.bubaoQueueEntries[0]
		a.bubaoQueueEntries = a.bubaoQueueEntries[1:]
		a.bubaoQueueInFlight++
		for _, queued := range a.bubaoQueueEntries {
			if queued != nil {
				queued.Limit = limit
			}
		}
		a.bubaoQueueMu.Unlock()
		a.bubaoQueueRunEntry(entry)
	}
}

// bubaoQueueRunEntry runs one promoted entry and reports the outcome to the
// frontend (synthetic path -> real path, or failure).
func (a *App) bubaoQueueRunEntry(entry *bubaoDispatchEntry) {
	if a == nil || entry == nil {
		return
	}
	result, err := bubaoRunDispatchJob(a, entry.Job)
	a.bubaoQueueDropRecord(entry.ID)
	path, active := bubaoDispatchResultRunning(result, err)
	a.bubaoQueueMu.Lock()
	if a.bubaoQueueInFlight > 0 {
		a.bubaoQueueInFlight--
	}
	if active {
		if a.bubaoQueueActive == nil {
			a.bubaoQueueActive = map[string]bool{}
		}
		a.bubaoQueueActive[path] = true
	}
	a.bubaoQueueMu.Unlock()

	payload := map[string]any{
		"queue_id":       entry.ID,
		"project_path":   entry.ID,
		"name":           bubaoQueueJobName(entry.Job),
		"queue_position": 0,
		"queue_limit":    0,
	}
	if result != nil {
		for key, value := range result {
			payload[key] = value
		}
	}
	// 晋升重绑定钩子（Milestone 3）：把工作线归属、依赖关系等从合成路径迁移到真实路径。
	if realPath, _ := payload["project_path"].(string); strings.TrimSpace(realPath) != "" && !strings.EqualFold(realPath, entry.ID) {
		a.fireBubaoQueuePromoteHooks(entry.ID, realPath)
	}
	if err != nil {
		payload["status"] = mcpStatusFailed
		payload["failed"] = true
		payload["error"] = err.Error()
	} else if result == nil {
		payload["status"] = mcpStatusFailed
		payload["failed"] = true
		payload["error"] = "派发失败"
	}
	a.emitEvent(EventBubaoQueueUpdate, payload)
	a.bubaoQueuePersist()
}

// bubaoQueueCancelQueuedView removes a queued entry without creating
// anything. It reports false when path is not a queued synthetic path or the
// entry is no longer queued.
func (a *App) bubaoQueueCancelQueuedView(projectPath string) (mcpTaskView, bool) {
	if a == nil {
		return mcpTaskView{}, false
	}
	path := normalizeProjectSessionPath(projectPath)
	if !bubaoQueuePathIsQueued(path) {
		return mcpTaskView{}, false
	}
	a.bubaoQueueMu.Lock()
	idx := -1
	var entry *bubaoDispatchEntry
	for i, candidate := range a.bubaoQueueEntries {
		if candidate == nil {
			continue
		}
		if strings.EqualFold(candidate.ID, path) {
			idx = i
			entry = candidate
			break
		}
	}
	if idx >= 0 {
		a.bubaoQueueEntries = append(a.bubaoQueueEntries[:idx], a.bubaoQueueEntries[idx+1:]...)
	}
	a.bubaoQueueMu.Unlock()
	if entry == nil {
		return mcpTaskView{}, false
	}
	a.bubaoQueueDropRecord(entry.ID)
	a.bubaoQueuePersist()
	now := time.Now()
	view := bubaoQueueEntryView(entry, 0, 0)
	view.Status = mcpStatusCancelled
	view.FinishedAt = mcpFormatTime(now)
	view.EndReason = mcpStatusCancelled
	a.emitEvent(EventBubaoQueueUpdate, map[string]any{
		"queue_id":       entry.ID,
		"project_path":   entry.ID,
		"name":           view.Name,
		"status":         mcpStatusCancelled,
		"cancelled":      true,
		"queue_position": 0,
		"queue_limit":    0,
	})
	return view, true
}

// bubaoDispatchObserve releases the concurrency slot when a task reaches a
// terminal status, settles unconsumed steer tickets, drains any queued
// next-round steer, and resolves downstream line dependencies.
func (a *App) bubaoDispatchObserve(view mcpTaskView) {
	if a == nil {
		return
	}
	path := normalizeProjectSessionPath(view.ProjectPath)
	if path == "" || bubaoQueuePathIsQueued(path) {
		return
	}
	if !bubaoDispatchTerminalStatus(view.Status) {
		return
	}
	released := a.bubaoDispatchRelease(path)
	bubaoSettleUnconsumedSteers(path)
	if !released {
		return
	}
	// 仅在刚从活跃槽位释放（即本次确实是从运行落入终态）时触发后续动作，
	// 避免对已终结任务重复轮询反复触发下一轮或重复解锁通知。
	normStatus := strings.ToLower(strings.TrimSpace(view.Status))
	if normStatus == mcpStatusCompleted || normStatus == "done" {
		if _, drained := a.bubaoDrainNextRoundSteer(path); drained {
			return
		}
	}
	if depRes, err := a.BubaoLineOnUpstreamSettled(path, view.Status); err == nil {
		for _, unlocked := range depRes.UnlockedTasks {
			text := "前置任务已完成，已自动解锁该任务"
			if unlocked.HandoffSummary != "" {
				text += "。\n" + unlocked.HandoffSummary
			}
			_, _ = a.BubaoLineAppendFeed(BubaoLineFeedItem{
				LineID:         unlocked.LineID,
				TaskPath:       unlocked.TaskPath,
				Speaker:        "system",
				Kind:           "report",
				Text:           text,
				SourceTaskPath: path,
			})
		}
		for _, blocked := range depRes.BlockedItems {
			_, _ = a.BubaoLineAppendFeed(BubaoLineFeedItem{
				LineID:         blocked.LineID,
				TaskPath:       blocked.TaskPath,
				Speaker:        "system",
				Kind:           "report",
				Text:           "前置任务失败或已取消，已暂停解锁该下游任务，请决策重试或跳过",
				SourceTaskPath: path,
			})
		}
	}
}

// bubaoDispatchRelease frees one task path's slot, pumps the queue, and
// reports whether the task was actively holding a slot before release.
func (a *App) bubaoDispatchRelease(path string) bool {
	if a == nil {
		return false
	}
	path = normalizeProjectSessionPath(path)
	if path == "" || bubaoQueuePathIsQueued(path) {
		return false
	}
	a.bubaoQueueMu.Lock()
	released := false
	if a.bubaoQueueActive != nil && a.bubaoQueueActive[path] {
		delete(a.bubaoQueueActive, path)
		released = true
	}
	a.bubaoQueueMu.Unlock()
	if released {
		a.bubaoQueuePump()
	}
	return released
}

// runDispatchJob executes one job exactly as the old direct paths did.
func bubaoRunDispatchJob(a *App, job bubaoDispatchJob) (map[string]any, error) {
	if job.Legacy {
		// 工作线：派发前自动归入并注入简报（失败不阻断派发）。
		linePlan := a.bubaoLinePlanDispatch(job.Name, job.Prompt, job.WorkingDir)
		view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
			Name:       strings.TrimSpace(job.Name),
			Prompt:     linePlan.Prompt,
			Mode:       job.Mode,
			WorkingDir: job.WorkingDir,
			Location:   job.Location,
		}, job.Goal)
		if err != nil {
			return nil, err
		}
		result := bubaoTaskMap(view)
		a.bubaoLineFinishDispatch(linePlan, view.ProjectPath, result)
		return result, nil
	}
	opts := job.routedOptions()
	location := strings.ToLower(strings.TrimSpace(opts.Location))
	if normalized, normalizeErr := mcpNormalizeLocation(mcpCreateArgs{
		Location: opts.Location,
		GrantID:  opts.GrantID,
	}); normalizeErr == nil {
		location = normalized
	}
	if location == mcpLocationCloud || location == mcpLocationRemoteDevice {
		if len(opts.Attachments) > 0 {
			files, warnings := bubaoCleanAttachmentPaths(opts.Attachments)
			return a.bubaoCreateRoutedTaskWithAttachments(opts, job.Pick, files, warnings)
		}
	}
	// 工作线：派发前自动归入并注入简报（失败不阻断派发）。
	linePlan := a.bubaoLinePlanDispatch(opts.Name, opts.Prompt, strings.TrimSpace(opts.WorkingDir))
	view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
		Name:           strings.TrimSpace(opts.Name),
		Prompt:         linePlan.Prompt,
		Mode:           opts.Mode,
		WorkingDir:     strings.TrimSpace(opts.WorkingDir),
		Location:       strings.TrimSpace(opts.Location),
		GrantID:        strings.TrimSpace(opts.GrantID),
		CloudAgentID:   strings.TrimSpace(opts.CloudAgentID),
		Provider:       job.Pick.Provider,
		Model:          job.Pick.Model,
		PermissionMode: strings.TrimSpace(opts.PermissionMode),
	}, job.Goal)
	if err != nil {
		return nil, err
	}
	result := bubaoTaskMap(view)
	a.bubaoLineFinishDispatch(linePlan, view.ProjectPath, result)
	bubaoStampTaskModel(result, job.Pick)
	if id := strings.TrimSpace(opts.CloudAgentID); id != "" {
		result["cloud_agent_id"] = id
	}
	return result, nil
}

// bubaoQueueFilePath locates the small queue persistence file under the data
// directory. Empty when there is no data directory (bare test App).
func (a *App) bubaoQueueFilePath() string {
	if a == nil {
		return ""
	}
	// A bare test App has no data home; never touch the real user data dir.
	if testing.Testing() && strings.TrimSpace(a.testHomeDir) == "" {
		return ""
	}
	dir := strings.TrimSpace(a.GetDataDir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, bubaoQueueFileName)
}

// bubaoQueuePersist writes the not-yet-started entries (or removes the file
// when the queue is empty). Jobs carry no credentials.
func (a *App) bubaoQueuePersist() {
	if a == nil {
		return
	}
	path := a.bubaoQueueFilePath()
	if path == "" {
		return
	}
	a.bubaoQueueMu.Lock()
	var data []byte
	var marshalErr error
	empty := true
	if len(a.bubaoQueueEntries) > 0 {
		entries := make([]*bubaoDispatchEntry, 0, len(a.bubaoQueueEntries))
		for _, entry := range a.bubaoQueueEntries {
			if entry != nil {
				entries = append(entries, entry)
			}
		}
		if len(entries) > 0 {
			empty = false
			doc := struct {
				Version int                   `json:"version"`
				Entries []*bubaoDispatchEntry `json:"entries"`
			}{Version: bubaoQueueFileVersion, Entries: entries}
			// Marshal while holding bubaoQueueMu so concurrent field mutations
			// on *bubaoDispatchEntry cannot race with json.Marshal.
			data, marshalErr = json.Marshal(doc)
		}
	}
	a.bubaoQueueMu.Unlock()
	if empty {
		_ = os.Remove(path)
		return
	}
	if marshalErr != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".bubao_queue_*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
	}
}

// bubaoQueueRestorePending applies the explicit restart policy at startup:
//   - cancel (default): queued tasks that never started are dropped, and the
//     stale queue file is removed. The UI states that they are not kept.
//   - restore (opt-in): not-yet-started entries are read back from the queue
//     file and continue waiting in FIFO order.
func (a *App) bubaoQueueRestorePending() {
	if a == nil {
		return
	}
	path := a.bubaoQueueFilePath()
	if path == "" {
		return
	}
	if !bubaoQueueRestoreOnRestartFn(a) {
		_ = os.Remove(path)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var doc struct {
		Version int                   `json:"version"`
		Entries []*bubaoDispatchEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		_ = os.Remove(path)
		return
	}
	limit := bubaoMaxConcurrentTasksFn(a)
	a.bubaoQueueMu.Lock()
	for _, entry := range doc.Entries {
		if entry == nil || strings.TrimSpace(entry.ID) == "" || !bubaoQueuePathIsQueued(entry.ID) {
			continue
		}
		duplicate := false
		for _, existing := range a.bubaoQueueEntries {
			if existing != nil && strings.EqualFold(existing.ID, entry.ID) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		entry.Limit = limit
		a.bubaoQueueEntries = append(a.bubaoQueueEntries, entry)
		if n := bubaoQueueIDNumber(entry.ID); n > a.bubaoQueueSeq {
			a.bubaoQueueSeq = n
		}
	}
	entries := append([]*bubaoDispatchEntry(nil), a.bubaoQueueEntries...)
	a.bubaoQueueMu.Unlock()
	for i, entry := range entries {
		a.bubaoQueueRegisterQueuedRecord(bubaoQueueEntryView(entry, i+1, limit))
	}
}
