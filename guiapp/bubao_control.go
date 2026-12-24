package guiapp

import (
	"errors"
	"strings"
	"sync"
	"time"
)

// Milestone 1: 统一任务控制能力位 + 步骤边界暂停/恢复 + 全部暂停闸门。
//
// 对齐 corelib/agentservice/run_pause.go 的双态语义：
//   - Paused: 已请求暂停（当前步骤可能还在收尾）
//   - Held:   已真正停在迭代边界等待恢复
// 恢复（Resume）继续同一个 run_id 与完整对话上下文；超时后自动取消防止占槽。
// MBot 任务（projectPath 形如 mbot/<botID>/<runID>）直接桥接到
// PauseDesktopBotRun / ResumeDesktopBotRun / CancelDesktopBotRun。

const (
	bubaoDefaultPauseTimeout = 30 * time.Minute
	bubaoMaxPauseTimeout     = 6 * time.Hour
	bubaoMbotPathPrefix      = "mbot/"
)

// BubaoTaskControls 声明一件任务当前真实支持的控制动作。
// 前端按能力位渲染按钮，不再按 location 硬编码。
type BubaoTaskControls struct {
	Stop          bool   `json:"stop"`
	Pause         bool   `json:"pause"`
	Resume        bool   `json:"resume"`
	SteerAppend   bool   `json:"steer_append"`
	SteerRedirect bool   `json:"steer_redirect"`
	SteerNext     bool   `json:"steer_next"`
	Preempt       bool   `json:"preempt"`
	QueueReorder  bool   `json:"queue_reorder"`
	QueueEdit     bool   `json:"queue_edit"`
	Note          string `json:"note,omitempty"`
}

// BubaoPauseState 是暂停/恢复动作与状态查询的统一回报结构。
type BubaoPauseState struct {
	ProjectPath string `json:"project_path"`
	RunID       string `json:"run_id,omitempty"`
	Paused      bool   `json:"paused"`
	Held        bool   `json:"held"`
	Reason      string `json:"reason,omitempty"`
	PausedAt    string `json:"paused_at,omitempty"`
	HeldAt      string `json:"held_at,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	TimeoutSec  int64  `json:"timeout_sec,omitempty"`
	Outcome     string `json:"outcome,omitempty"` // paused | resumed | cancelled | timed_out
}

// BubaoPauseAllItem 是「全部暂停」中单件任务的结果。
type BubaoPauseAllItem struct {
	ProjectPath string `json:"project_path"`
	Name        string `json:"name,omitempty"`
	OK          bool   `json:"ok"`
	Held        bool   `json:"held,omitempty"`
	Error       string `json:"error,omitempty"`
}

// BubaoPauseAllResult 是「全部暂停」的聚合结果。
type BubaoPauseAllResult struct {
	Total   int                 `json:"total"`
	Paused  int                 `json:"paused"`
	Failed  int                 `json:"failed"`
	Items   []BubaoPauseAllItem `json:"items"`
	Summary string              `json:"summary"`
}

// bubaoLocalPauseGate 保存一个本机 userID 的步骤边界暂停门。
type bubaoLocalPauseGate struct {
	runID    string
	reason   string
	pausedAt time.Time
	heldAt   time.Time
	expires  time.Time
	timeout  time.Duration
	wake     chan struct{}
	woken    bool
}

var bubaoPauseStore = struct {
	mu    sync.Mutex
	gates map[string]*bubaoLocalPauseGate
	last  map[string]string // userID -> last outcome
}{
	gates: map[string]*bubaoLocalPauseGate{},
	last:  map[string]string{},
}

var bubaoPauseNow = time.Now

// parseBubaoMbotPath 解析 mbot/<botID> 或 mbot/<botID>/<runID>。
func parseBubaoMbotPath(path string) (botID, runID string, ok bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(path, "\\", "/"))
	if !strings.HasPrefix(strings.ToLower(trimmed), bubaoMbotPathPrefix) {
		return "", "", false
	}
	rest := strings.Trim(trimmed[len(bubaoMbotPathPrefix):], "/")
	if rest == "" {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	botID = strings.TrimSpace(parts[0])
	if botID == "" {
		return "", "", false
	}
	if len(parts) >= 2 {
		runID = strings.TrimSpace(parts[1])
	}
	return botID, runID, true
}

// bubaoControlsForView 按执行端与实时状态计算任务的控制能力位。
func bubaoControlsForView(a *App, view mcpTaskView) BubaoTaskControls {
	status := strings.ToLower(strings.TrimSpace(view.Status))
	loc := strings.ToLower(strings.TrimSpace(view.Location))
	if _, _, isMbot := parseBubaoMbotPath(view.ProjectPath); isMbot {
		loc = "mbot"
	}
	if loc == "" {
		loc = "local"
	}

	// 排队中：统一支持改序、改词、取消排队。
	if status == mcpStatusQueued || bubaoQueuePathIsQueued(view.ProjectPath) {
		return BubaoTaskControls{
			Stop:         true,
			QueueReorder: true,
			QueueEdit:    true,
			Note:         "排队中，可调整顺序、修改指令或取消排队",
		}
	}

	// 检查本机是否处于步骤边界暂停。
	localPause := bubaoLocalPauseStateForPath(view.ProjectPath)
	isPaused := localPause.Paused || status == "paused"

	switch loc {
	case "mbot":
		if isPaused {
			return BubaoTaskControls{
				Stop:        true,
				Resume:      true,
				SteerNext:   true,
				Note:        "MBot 任务已暂停，可恢复或发下一轮消息",
			}
		}
		if status == mcpStatusRunning {
			return BubaoTaskControls{
				Stop:        true,
				Pause:       true,
				SteerAppend: true,
				SteerNext:   true,
				Note:        "MBot 任务支持暂停/恢复/中止，插话将投递到 Bot 邮箱并于下一轮生效",
			}
		}
		return BubaoTaskControls{
			SteerNext: true,
		}

	case "cloud", "remote_device":
		if status == mcpStatusRunning {
			return BubaoTaskControls{
				Stop:      true,
				SteerNext: true,
				Note:      "远端/云端任务支持中止；补充指令将在本轮结束后排队生效",
			}
		}
		return BubaoTaskControls{
			SteerNext: true,
		}

	default: // local / cloud_workspace / remote_coding (由本机 agent loop 驱动)
		if isPaused {
			return BubaoTaskControls{
				Stop:          true,
				Resume:        true,
				SteerAppend:   true,
				SteerRedirect: true,
				SteerNext:     true,
				Note:          "任务已暂停在步骤边界，可恢复继续或先注入补充再恢复",
			}
		}
		if status == mcpStatusRunning {
			return BubaoTaskControls{
				Stop:          true,
				Pause:         true,
				SteerAppend:   true,
				SteerRedirect: true,
				SteerNext:     true,
				Preempt:       true,
			}
		}
		return BubaoTaskControls{
			SteerNext: true,
		}
	}
}

func bubaoPauseStateFromGate(path string, g *bubaoLocalPauseGate, lastOutcome string) BubaoPauseState {
	if g == nil {
		return BubaoPauseState{
			ProjectPath: path,
			Outcome:     lastOutcome,
		}
	}
	st := BubaoPauseState{
		ProjectPath: path,
		RunID:       g.runID,
		Paused:      true,
		Held:        !g.heldAt.IsZero(),
		Reason:      g.reason,
		PausedAt:    g.pausedAt.UTC().Format(time.RFC3339),
		TimeoutSec:  int64(g.timeout / time.Second),
		Outcome:     "paused",
	}
	if !g.heldAt.IsZero() {
		st.HeldAt = g.heldAt.UTC().Format(time.RFC3339)
	}
	if !g.expires.IsZero() {
		st.ExpiresAt = g.expires.UTC().Format(time.RFC3339)
	}
	return st
}

func bubaoLocalPauseStateForPath(projectPath string) BubaoPauseState {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return BubaoPauseState{}
	}
	userID := desktopAIAssistantUserIDForProjectPath(path)
	bubaoPauseStore.mu.Lock()
	defer bubaoPauseStore.mu.Unlock()
	return bubaoPauseStateFromGate(path, bubaoPauseStore.gates[userID], bubaoPauseStore.last[userID])
}

func bubaoRequestLocalPause(path, runID, reason string, timeoutSec int) BubaoPauseState {
	userID := desktopAIAssistantUserIDForProjectPath(path)
	timeout := bubaoDefaultPauseTimeout
	if timeoutSec > 0 {
		timeout = time.Duration(timeoutSec) * time.Second
		if timeout > bubaoMaxPauseTimeout {
			timeout = bubaoMaxPauseTimeout
		}
	}
	now := bubaoPauseNow()
	bubaoPauseStore.mu.Lock()
	defer bubaoPauseStore.mu.Unlock()
	if existing := bubaoPauseStore.gates[userID]; existing != nil {
		return bubaoPauseStateFromGate(path, existing, "")
	}
	g := &bubaoLocalPauseGate{
		runID:    strings.TrimSpace(runID),
		reason:   strings.TrimSpace(reason),
		pausedAt: now,
		expires:  now.Add(timeout),
		timeout:  timeout,
		wake:     make(chan struct{}),
	}
	bubaoPauseStore.gates[userID] = g
	delete(bubaoPauseStore.last, userID)
	return bubaoPauseStateFromGate(path, g, "")
}

func bubaoReleaseLocalPause(path, outcome string) (BubaoPauseState, bool) {
	userID := desktopAIAssistantUserIDForProjectPath(path)
	bubaoPauseStore.mu.Lock()
	defer bubaoPauseStore.mu.Unlock()
	g := bubaoPauseStore.gates[userID]
	if g == nil {
		return BubaoPauseState{
			ProjectPath: path,
			Outcome:     bubaoPauseStore.last[userID],
		}, false
	}
	runID := g.runID
	if !g.woken {
		g.woken = true
		close(g.wake)
	}
	delete(bubaoPauseStore.gates, userID)
	if len(bubaoPauseStore.last) > 200 {
		bubaoPauseStore.last = map[string]string{}
	}
	bubaoPauseStore.last[userID] = outcome
	return BubaoPauseState{
		ProjectPath: path,
		RunID:       runID,
		Paused:      false,
		Held:        false,
		Outcome:     outcome,
	}, true
}

// waitIfBubaoPaused 在本机 agent loop 的迭代边界检查暂停门。
// 若处于暂停态则标记 held=true 并等待恢复、取消或超时。
// 返回 true 表示应终止本轮（用户取消或暂停超时）。
func (h *IMMessageHandler) waitIfBubaoPaused(ctx *LoopContext, userID string) bool {
	if strings.TrimSpace(userID) == "" {
		return false
	}
	bubaoPauseStore.mu.Lock()
	g := bubaoPauseStore.gates[userID]
	if g == nil {
		bubaoPauseStore.mu.Unlock()
		return false
	}
	if g.heldAt.IsZero() {
		g.heldAt = bubaoPauseNow()
	}
	wake := g.wake
	expires := g.expires
	bubaoPauseStore.mu.Unlock()

	if ctx != nil {
		ctx.SetLoopState(LoopStatePaused)
	}

	var timer *time.Timer
	var timeoutC <-chan time.Time
	if !expires.IsZero() {
		rem := time.Until(expires)
		if rem <= 0 {
			rem = time.Millisecond
		}
		timer = time.NewTimer(rem)
		defer timer.Stop()
		timeoutC = timer.C
	}

	var cancelC <-chan struct{}
	if ctx != nil {
		cancelC = ctx.CancelC
	}

	select {
	case <-wake:
		if ctx != nil && !ctx.IsCancelled() {
			ctx.SetLoopState(LoopStateRunning)
		}
		return ctx != nil && ctx.IsCancelled()
	case <-cancelC:
		bubaoPauseStore.mu.Lock()
		if bubaoPauseStore.gates[userID] == g {
			delete(bubaoPauseStore.gates, userID)
			bubaoPauseStore.last[userID] = "cancelled"
		}
		bubaoPauseStore.mu.Unlock()
		return true
	case <-timeoutC:
		bubaoPauseStore.mu.Lock()
		if bubaoPauseStore.gates[userID] == g {
			if !g.woken {
				g.woken = true
				close(g.wake)
			}
			delete(bubaoPauseStore.gates, userID)
			bubaoPauseStore.last[userID] = "timed_out"
		}
		bubaoPauseStore.mu.Unlock()
		if ctx != nil {
			ctx.CancelWithSource("pause_timeout")
		}
		return true
	}
}

// BubaoTaskCapabilities 查询一件任务当前真实支持的控制能力位。
func (a *App) BubaoTaskCapabilities(projectPath string) BubaoTaskControls {
	path := strings.TrimSpace(projectPath)
	if path == "" {
		return BubaoTaskControls{}
	}
	if _, _, isMbot := parseBubaoMbotPath(path); isMbot {
		return bubaoControlsForView(a, mcpTaskView{
			ProjectPath: path,
			Location:    "mbot",
			Status:      mcpStatusRunning,
		})
	}
	if a != nil {
		if view, ok := a.mcpViewFromRegistry(normalizeProjectSessionPath(path)); ok {
			return bubaoControlsForView(a, view)
		}
		if bubaoQueuePathIsQueued(path) {
			return bubaoControlsForView(a, mcpTaskView{
				ProjectPath: path,
				Status:      mcpStatusQueued,
			})
		}
	}
	return bubaoControlsForView(a, mcpTaskView{ProjectPath: path})
}

// BubaoTaskPauseState 查询一件任务当前的暂停态。
func (a *App) BubaoTaskPauseState(projectPath string) BubaoPauseState {
	return bubaoLocalPauseStateForPath(projectPath)
}

// BubaoPauseTask 在步骤边界暂停一件正在运行的任务（本机或 MBot）。
func (a *App) BubaoPauseTask(projectPath, reason string, timeoutSec int) (BubaoPauseState, error) {
	rawPath := strings.TrimSpace(projectPath)
	if a == nil || rawPath == "" {
		return BubaoPauseState{}, errors.New("没有找到这个任务")
	}

	// MBot 任务：走 Hub/MaClawSrv 的真暂停接口。
	if botID, runID, isMbot := parseBubaoMbotPath(rawPath); isMbot {
		if runID == "" {
			return BubaoPauseState{}, errors.New("MBot 任务缺少 run_id，无法暂停")
		}
		res, err := a.PauseDesktopBotRun(botID, runID, reason, timeoutSec)
		if err != nil {
			return BubaoPauseState{}, err
		}
		return BubaoPauseState{
			ProjectPath: rawPath,
			RunID:       res.RunID,
			Paused:      res.Paused,
			Held:        res.Held,
			Reason:      reason,
			PausedAt:    res.PausedAt,
			ExpiresAt:   res.ExpiresAt,
			TimeoutSec:  res.TimeoutSec,
			Outcome:     "paused",
		}, nil
	}

	path := normalizeProjectSessionPath(rawPath)
	view, known := a.mcpViewFromRegistry(path)
	if !known {
		return BubaoPauseState{}, errors.New("没有找到这个任务")
	}
	controls := bubaoControlsForView(a, view)
	if !controls.Pause {
		if controls.Note != "" {
			return BubaoPauseState{}, errors.New(controls.Note)
		}
		return BubaoPauseState{}, errors.New("这件任务当前不支持暂停")
	}

	st := bubaoRequestLocalPause(path, view.RunID, reason, timeoutSec)
	return st, nil
}

// BubaoResumeTask 恢复一件已暂停的任务（继续同一个 run_id）。
func (a *App) BubaoResumeTask(projectPath string) (BubaoPauseState, error) {
	rawPath := strings.TrimSpace(projectPath)
	if a == nil || rawPath == "" {
		return BubaoPauseState{}, errors.New("没有找到这个任务")
	}

	// MBot 任务：走 Hub/MaClawSrv 的恢复接口。
	if botID, runID, isMbot := parseBubaoMbotPath(rawPath); isMbot {
		if runID == "" {
			return BubaoPauseState{}, errors.New("MBot 任务缺少 run_id，无法恢复")
		}
		res, err := a.ResumeDesktopBotRun(botID, runID)
		if err != nil {
			return BubaoPauseState{}, err
		}
		return BubaoPauseState{
			ProjectPath: rawPath,
			RunID:       res.RunID,
			Paused:      res.Paused,
			Held:        res.Held,
			Outcome:     "resumed",
		}, nil
	}

	path := normalizeProjectSessionPath(rawPath)
	st, ok := bubaoReleaseLocalPause(path, "resumed")
	if !ok {
		return st, errors.New("这件任务当前没有暂停")
	}
	return st, nil
}

// BubaoPauseAllTasks 工作台级紧急闸门：暂停所有正在运行的本机任务。
func (a *App) BubaoPauseAllTasks(reason string) (BubaoPauseAllResult, error) {
	if a == nil {
		return BubaoPauseAllResult{}, errors.New("助手还没准备好")
	}
	if strings.TrimSpace(reason) == "" {
		reason = "用户一键全部暂停"
	}

	type target struct {
		path string
		name string
	}
	var targets []target
	seen := map[string]bool{}

	a.mcpRunsMu.Lock()
	for p, rec := range a.mcpRuns {
		if rec == nil || rec.Status != mcpStatusRunning || bubaoQueuePathIsQueued(p) {
			continue
		}
		norm := normalizeProjectSessionPath(p)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		targets = append(targets, target{path: norm, name: rec.Name})
	}
	a.mcpRunsMu.Unlock()

	res := BubaoPauseAllResult{
		Total: len(targets),
		Items: make([]BubaoPauseAllItem, 0, len(targets)),
	}
	for _, t := range targets {
		st, err := a.BubaoPauseTask(t.path, reason, 0)
		item := BubaoPauseAllItem{
			ProjectPath: t.path,
			Name:        t.name,
		}
		if err != nil {
			item.Error = err.Error()
			res.Failed++
		} else {
			item.OK = true
			item.Held = st.Held
			res.Paused++
		}
		res.Items = append(res.Items, item)
	}
	if res.Total == 0 {
		res.Summary = "当前没有正在运行的任务需要暂停"
	} else if res.Failed == 0 {
		res.Summary = "已请求暂停全部运行中任务"
	} else {
		res.Summary = "部分任务暂停失败，请查看明细"
	}
	return res, nil
}

// bubaoResetPauseStoreForTest 仅供测试清理全局暂停门。
func bubaoResetPauseStoreForTest() {
	bubaoPauseStore.mu.Lock()
	for k, g := range bubaoPauseStore.gates {
		if g != nil && !g.woken {
			g.woken = true
			close(g.wake)
		}
		delete(bubaoPauseStore.gates, k)
	}
	bubaoPauseStore.last = map[string]string{}
	bubaoPauseStore.mu.Unlock()
}
