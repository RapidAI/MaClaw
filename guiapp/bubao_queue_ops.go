package guiapp

import (
	"errors"
	"strings"
	"sync"
)

// Milestone 3: 排队管控（置顶/重排/编辑指令）、本机 working_dir 互斥检测、
// 以及排队合成路径 (bubao-queue-<n>) 晋升为真实路径时的统一重绑定钩子。

// BubaoQueueItemView 是前端队列管理列表中的一行视图。
type BubaoQueueItemView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prompt     string `json:"prompt"`
	Mode       string `json:"mode,omitempty"`
	WorkingDir string `json:"working_dir,omitempty"`
	Location   string `json:"location,omitempty"`
	Position   int    `json:"position"`
	Limit      int    `json:"limit"`
	CreatedAt  string `json:"created_at,omitempty"`
	Notice     string `json:"notice,omitempty"`
}

// BubaoDirConflict 描述本机 working_dir 并发冲突检测结果。
type BubaoDirConflict struct {
	HasConflict bool     `json:"has_conflict"`
	WorkingDir  string   `json:"working_dir,omitempty"`
	Running     []string `json:"running,omitempty"`
	Queued      []string `json:"queued,omitempty"`
	Suggestion  string   `json:"suggestion,omitempty"`
}

// bubaoQueuePromoteHook 在排队项晋升为真实任务路径时触发（oldID -> newPath）。
type bubaoQueuePromoteHook func(a *App, oldQueueID, newProjectPath string)

var bubaoQueuePromoteHooks struct {
	mu    sync.RWMutex
	hooks []bubaoQueuePromoteHook
}

// registerBubaoQueuePromoteHook 注册一个排队晋升重绑定钩子（供工作线/依赖/协作层使用）。
func registerBubaoQueuePromoteHook(fn bubaoQueuePromoteHook) {
	if fn == nil {
		return
	}
	bubaoQueuePromoteHooks.mu.Lock()
	bubaoQueuePromoteHooks.hooks = append(bubaoQueuePromoteHooks.hooks, fn)
	bubaoQueuePromoteHooks.mu.Unlock()
}

func (a *App) fireBubaoQueuePromoteHooks(oldQueueID, newProjectPath string) {
	oldID := strings.TrimSpace(oldQueueID)
	newPath := normalizeProjectSessionPath(newProjectPath)
	if oldID == "" || newPath == "" || strings.EqualFold(oldID, newPath) {
		return
	}
	bubaoQueuePromoteHooks.mu.RLock()
	hooks := append([]bubaoQueuePromoteHook(nil), bubaoQueuePromoteHooks.hooks...)
	bubaoQueuePromoteHooks.mu.RUnlock()
	for _, fn := range hooks {
		fn(a, oldID, newPath)
	}
}

func (a *App) bubaoQueueListLocked() []BubaoQueueItemView {
	out := make([]BubaoQueueItemView, 0, len(a.bubaoQueueEntries))
	for i, entry := range a.bubaoQueueEntries {
		if entry == nil {
			continue
		}
		out = append(out, BubaoQueueItemView{
			ID:         entry.ID,
			Name:       bubaoQueueJobName(entry.Job),
			Prompt:     entry.Job.Prompt,
			Mode:       strings.TrimSpace(entry.Job.Mode),
			WorkingDir: strings.TrimSpace(entry.Job.WorkingDir),
			Location:   strings.TrimSpace(entry.Job.Location),
			Position:   i + 1,
			Limit:      entry.Limit,
			CreatedAt:  entry.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
			Notice:     bubaoQueueRestartNotice,
		})
	}
	return out
}

// BubaoQueueList 返回当前所有排队中的任务项。
func (a *App) BubaoQueueList() []BubaoQueueItemView {
	if a == nil {
		return nil
	}
	a.bubaoQueueMu.Lock()
	defer a.bubaoQueueMu.Unlock()
	return a.bubaoQueueListLocked()
}

// BubaoQueueReorder 调整排队项顺序（targetIndex 从 0 开始，0 表示置顶插队）。
func (a *App) BubaoQueueReorder(queueID string, targetIndex int) ([]BubaoQueueItemView, error) {
	if a == nil {
		return nil, errors.New("助手还没准备好")
	}
	id := strings.TrimSpace(queueID)
	if !bubaoQueuePathIsQueued(id) {
		return nil, errors.New("只能调整排队中的任务顺序")
	}

	a.bubaoQueueMu.Lock()
	curIdx := -1
	for i, entry := range a.bubaoQueueEntries {
		if entry != nil && strings.EqualFold(entry.ID, id) {
			curIdx = i
			break
		}
	}
	if curIdx < 0 {
		a.bubaoQueueMu.Unlock()
		return nil, errors.New("该排队任务不存在或已开始执行")
	}
	if targetIndex < 0 {
		targetIndex = 0
	}
	if targetIndex >= len(a.bubaoQueueEntries) {
		targetIndex = len(a.bubaoQueueEntries) - 1
	}
	if curIdx != targetIndex {
		item := a.bubaoQueueEntries[curIdx]
		reordered := make([]*bubaoDispatchEntry, 0, len(a.bubaoQueueEntries))
		for i, e := range a.bubaoQueueEntries {
			if i == curIdx {
				continue
			}
			reordered = append(reordered, e)
		}
		final := make([]*bubaoDispatchEntry, 0, len(reordered)+1)
		final = append(final, reordered[:targetIndex]...)
		final = append(final, item)
		final = append(final, reordered[targetIndex:]...)
		a.bubaoQueueEntries = final
	}
	// 同步内存 MCP 注册表里的 QueuePosition。
	limit := bubaoMaxConcurrentTasksFn(a)
	views := make([]mcpTaskView, 0, len(a.bubaoQueueEntries))
	for i, entry := range a.bubaoQueueEntries {
		if entry == nil {
			continue
		}
		entry.Limit = limit
		views = append(views, bubaoQueueEntryView(entry, i+1, limit))
	}
	list := a.bubaoQueueListLocked()
	a.bubaoQueueMu.Unlock()

	for _, v := range views {
		a.bubaoQueueRegisterQueuedRecord(v)
	}
	a.bubaoQueuePersist()
	a.emitEvent(EventBubaoQueueUpdate, map[string]any{
		"reordered": true,
		"queue_id":  id,
		"position":  targetIndex + 1,
	})
	return list, nil
}

// BubaoQueueEdit 修改排队中任务的标题或指令（不改变其在队列中的位置）。
func (a *App) BubaoQueueEdit(queueID, name, prompt string) (BubaoQueueItemView, error) {
	if a == nil {
		return BubaoQueueItemView{}, errors.New("助手还没准备好")
	}
	id := strings.TrimSpace(queueID)
	if !bubaoQueuePathIsQueued(id) {
		return BubaoQueueItemView{}, errors.New("只能编辑排队中的任务")
	}
	trimmedName := strings.TrimSpace(name)
	trimmedPrompt := strings.TrimSpace(prompt)
	if trimmedName == "" && trimmedPrompt == "" {
		return BubaoQueueItemView{}, errors.New("标题和指令不能同时为空")
	}

	a.bubaoQueueMu.Lock()
	var updated *bubaoDispatchEntry
	pos := 0
	for i, entry := range a.bubaoQueueEntries {
		if entry != nil && strings.EqualFold(entry.ID, id) {
			if trimmedName != "" {
				entry.Job.Name = trimmedName
			}
			if trimmedPrompt != "" {
				entry.Job.Prompt = trimmedPrompt
				entry.Job.Goal = trimmedPrompt
			}
			updated = entry
			pos = i + 1
			break
		}
	}
	if updated == nil {
		a.bubaoQueueMu.Unlock()
		return BubaoQueueItemView{}, errors.New("该排队任务不存在或已开始执行")
	}
	limit := updated.Limit
	if limit <= 0 {
		limit = bubaoMaxConcurrentTasksFn(a)
	}
	view := bubaoQueueEntryView(updated, pos, limit)
	item := BubaoQueueItemView{
		ID:         updated.ID,
		Name:       bubaoQueueJobName(updated.Job),
		Prompt:     updated.Job.Prompt,
		Mode:       strings.TrimSpace(updated.Job.Mode),
		WorkingDir: strings.TrimSpace(updated.Job.WorkingDir),
		Location:   strings.TrimSpace(updated.Job.Location),
		Position:   pos,
		Limit:      limit,
		CreatedAt:  updated.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		Notice:     bubaoQueueRestartNotice,
	}
	a.bubaoQueueMu.Unlock()

	a.bubaoQueueRegisterQueuedRecord(view)
	a.bubaoQueuePersist()
	a.emitEvent(EventBubaoQueueUpdate, map[string]any{
		"edited":       true,
		"queue_id":     id,
		"project_path": id,
		"name":         item.Name,
		"status":       mcpStatusQueued,
	})
	return item, nil
}

// BubaoCheckWorkingDirConflict 检查本机 working_dir 是否与正在运行或排队中的任务冲突。
func (a *App) BubaoCheckWorkingDirConflict(workingDir string) BubaoDirConflict {
	normDir := normalizeProjectSessionPath(workingDir)
	if a == nil || normDir == "" {
		return BubaoDirConflict{}
	}
	res := BubaoDirConflict{WorkingDir: normDir}

	a.mcpRunsMu.Lock()
	for p, rec := range a.mcpRuns {
		if rec == nil || rec.Status != mcpStatusRunning || bubaoQueuePathIsQueued(p) {
			continue
		}
		dir := normalizeProjectSessionPath(rec.Workspace)
		if dir == "" {
			dir = normalizeProjectSessionPath(rec.ProjectPath)
		}
		if dir != "" && strings.EqualFold(dir, normDir) {
			label := strings.TrimSpace(rec.Name)
			if label == "" {
				label = p
			}
			res.Running = append(res.Running, label)
		}
	}
	a.mcpRunsMu.Unlock()

	a.bubaoQueueMu.Lock()
	for _, entry := range a.bubaoQueueEntries {
		if entry == nil {
			continue
		}
		dir := normalizeProjectSessionPath(entry.Job.WorkingDir)
		if dir != "" && strings.EqualFold(dir, normDir) {
			res.Queued = append(res.Queued, bubaoQueueJobName(entry.Job))
		}
	}
	a.bubaoQueueMu.Unlock()

	if len(res.Running) > 0 || len(res.Queued) > 0 {
		res.HasConflict = true
		res.Suggestion = "同一工作目录已有运行或排队中的任务，建议改为串行排队或指定隔离目录"
	}
	return res
}
