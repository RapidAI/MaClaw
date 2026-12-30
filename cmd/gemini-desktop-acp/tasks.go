package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Task lifecycle states. A TaskManager owns one task queue per process and
// executes tasks strictly one at a time on a single worker goroutine, because
// the Gemini for Windows desktop window is shared by every caller.
const (
	taskStatusQueued    = "queued"
	taskStatusRunning   = "running"
	taskStatusSucceeded = "succeeded"
	taskStatusFailed    = "failed"
	taskStatusCancelled = "cancelled"
)

const (
	defaultQueueCapacity = 64
	defaultMaxRetained   = 200
	defaultListLimit     = 20
	maxListLimit         = 100
	promptPreviewRunes   = 80
)

// Task errors surfaced to protocol callers.
var (
	ErrTaskNotFound  = errors.New("任务不存在")
	ErrTaskQueueFull = errors.New("任务队列已满，请稍后重试")

	errNewChatTasksActive = errors.New("本服务有任务正在执行或排队，无法新建对话；请等待完成或先取消任务")
	errNewChatWindowBusy  = errors.New("Gemini 桌面端正忙于生成，无法新建对话（请先停止生成或等待完成）")
)

// TaskRequest is one unit of work submitted to the Gemini desktop app. All
// task state lives in memory only: nothing is persisted to disk.
type TaskRequest struct {
	Prompt string `json:"prompt"`
	Mode   string `json:"mode,omitempty"`   // "task" (default) or "chat"
	Folder string `json:"folder,omitempty"` // working folder for task mode (falls back to -folder)
	Model  string `json:"model,omitempty"`  // "", "keep", "auto", "helium", "neon", "carbon"
}

// TaskSnapshot is the externally visible state of a task.
type TaskSnapshot struct {
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	Stage         string `json:"stage,omitempty"`
	Mode          string `json:"mode,omitempty"`
	Folder        string `json:"folder,omitempty"`
	Model         string `json:"model,omitempty"`
	PromptPreview string `json:"promptPreview,omitempty"`
	CreatedAt     string `json:"createdAt"`
	StartedAt     string `json:"startedAt,omitempty"`
	FinishedAt    string `json:"finishedAt,omitempty"`
	ElapsedMs     int64  `json:"elapsedMs"`
	QueuePosition int    `json:"queuePosition,omitempty"`
	Result        string `json:"result,omitempty"`
	Error         string `json:"error,omitempty"`
}

// TaskStats summarises the queue for status calls.
type TaskStats struct {
	Total     int `json:"total"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	Retained  int `json:"retained"`
	QueueCap  int `json:"queueCapacity"`
}

// taskEntry is the in-memory record behind one submitted task. Every field is
// guarded by TaskManager.mu; done is closed exactly once when the task reaches
// a terminal state.
type taskEntry struct {
	id         string
	req        TaskRequest
	preview    string
	status     string
	stage      string
	createdAt  time.Time
	startedAt  time.Time
	finishedAt time.Time
	result     string
	errMsg     string
	cancel     context.CancelFunc
	emit       func(string) error
	done       chan struct{}
	doneOnce   sync.Once
}

func (t *taskEntry) closeDone() {
	t.doneOnce.Do(func() { close(t.done) })
}

// TaskManager queues turns for one Gemini window and runs them one by one.
type TaskManager struct {
	cfg    Config
	driver UIDriver
	log    *log.Logger

	mu          sync.Mutex
	tasks       map[string]*taskEntry
	order       []string
	queueCap    int
	maxRetained int
	closed      bool

	queue chan *taskEntry
	ctx   context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup
}

// NewTaskManager starts a task manager with the default queue limits.
func NewTaskManager(cfg Config, driver UIDriver, logger *log.Logger) *TaskManager {
	return newTaskManager(cfg, driver, logger, defaultQueueCapacity, defaultMaxRetained)
}

func newTaskManager(cfg Config, driver UIDriver, logger *log.Logger, queueCap, maxRetained int) *TaskManager {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	if queueCap <= 0 {
		queueCap = defaultQueueCapacity
	}
	if maxRetained <= 0 {
		maxRetained = defaultMaxRetained
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &TaskManager{
		cfg:         cfg,
		driver:      driver,
		log:         logger,
		tasks:       map[string]*taskEntry{},
		queueCap:    queueCap,
		maxRetained: maxRetained,
		queue:       make(chan *taskEntry, queueCap),
		ctx:         ctx,
		stop:        cancel,
	}
	m.wg.Add(1)
	go m.worker()
	return m
}

// Submit enqueues a task and returns its initial snapshot. The task runs
// asynchronously; the caller polls Get/List, waits with Wait, or cancels it.
func (m *TaskManager) Submit(req TaskRequest) (TaskSnapshot, error) {
	return m.submit(req, nil)
}

func (m *TaskManager) submit(req TaskRequest, emit func(string) error) (TaskSnapshot, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return TaskSnapshot{}, errors.New("prompt 不能为空")
	}
	mode, err := m.resolveMode(req.Mode)
	if err != nil {
		return TaskSnapshot{}, err
	}
	model, err := m.resolveModel(req.Model)
	if err != nil {
		return TaskSnapshot{}, err
	}
	folder := strings.TrimSpace(req.Folder)
	if mode == "chat" {
		folder = ""
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return TaskSnapshot{}, errors.New("服务已关闭")
	}
	if len(m.queue) >= cap(m.queue) {
		return TaskSnapshot{}, ErrTaskQueueFull
	}
	t := &taskEntry{
		id:        "gtask_" + randomHex(10),
		req:       TaskRequest{Prompt: prompt, Mode: mode, Folder: folder, Model: model},
		preview:   previewPrompt(prompt),
		status:    taskStatusQueued,
		stage:     "queued",
		createdAt: time.Now(),
		emit:      emit,
		done:      make(chan struct{}),
	}
	m.tasks[t.id] = t
	m.order = append(m.order, t.id)
	m.queue <- t
	return m.snapshotLocked(t), nil
}

func (m *TaskManager) resolveMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(m.cfg.Mode))
	}
	if mode == "" {
		mode = "task"
	}
	if mode != "task" && mode != "chat" {
		return "", fmt.Errorf("无效模式 %q（仅支持 task / chat）", raw)
	}
	return mode, nil
}

func (m *TaskManager) resolveModel(raw string) (string, error) {
	model := normalizeModelID(raw)
	if model == "" {
		model = normalizeModelID(m.cfg.Model)
	}
	if model == "keep" {
		model = ""
	}
	if model != "" && !isKnownModel(model) {
		return "", fmt.Errorf("未知模型 %q（可选 auto / helium / neon / carbon / keep）", raw)
	}
	return model, nil
}

func (m *TaskManager) worker() {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case t := <-m.queue:
			if m.ctx.Err() != nil {
				m.cancelQueuedEntry(t, "服务关闭，任务已取消")
				continue
			}
			m.execute(t)
		}
	}
}

func (m *TaskManager) cancelQueuedEntry(t *taskEntry, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.status != taskStatusQueued {
		return
	}
	t.status = taskStatusCancelled
	t.stage = taskStatusCancelled
	t.finishedAt = time.Now()
	t.errMsg = reason
	t.req.Prompt = ""
	t.emit = nil
	t.closeDone()
	m.pruneLocked()
}

func (m *TaskManager) execute(t *taskEntry) {
	m.mu.Lock()
	if t.status != taskStatusQueued {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	t.status = taskStatusRunning
	t.stage = "starting"
	t.startedAt = time.Now()
	t.cancel = cancel
	req := t.req
	emit := t.emit
	m.mu.Unlock()
	defer cancel()

	in := TurnInput{SessionID: t.id, Cwd: req.Folder, Mode: req.Mode, Model: req.Model, Prompt: req.Prompt}
	progress := func(stage string) {
		m.mu.Lock()
		if t.status == taskStatusRunning {
			t.stage = stage
		}
		m.mu.Unlock()
	}
	reply, err := m.runTurnSafe(ctx, t, in, progress, emit)

	finished := time.Now()
	m.mu.Lock()
	t.finishedAt = finished
	t.cancel = nil
	t.emit = nil
	t.req.Prompt = ""
	switch {
	case err == nil:
		t.status = taskStatusSucceeded
		t.stage = taskStatusSucceeded
		t.result = reply
	case ctx.Err() != nil || errors.Is(err, errTurnCancelled):
		t.status = taskStatusCancelled
		t.stage = taskStatusCancelled
		t.errMsg = "任务已取消"
	default:
		t.status = taskStatusFailed
		t.stage = taskStatusFailed
		t.errMsg = err.Error()
	}
	t.closeDone()
	m.pruneLocked()
	status, errMsg := t.status, t.errMsg
	id := t.id
	m.mu.Unlock()

	elapsed := finished.Sub(t.startedAt).Round(time.Millisecond)
	if status == taskStatusFailed {
		m.log.Printf("task %s %s in %s: %s", id, status, elapsed, errMsg)
	} else {
		m.log.Printf("task %s %s in %s", id, status, elapsed)
	}
}

// refuseNewChatWhileTasksActive fails when this process has a running or queued
// task, because clicking new chat would wipe the conversation it is using.
func (m *TaskManager) refuseNewChatWhileTasksActive() error {
	if stats := m.Stats(); stats.Running > 0 || stats.Queued > 0 {
		return errNewChatTasksActive
	}
	return nil
}

// DesktopNewChat clicks "new chat" on the Gemini window without submitting a
// prompt. It refuses while tasks are active locally or the window is busy
// generating, and holds the cross-process turn lock for the click so it can
// never wipe a conversation another process is using.
func (m *TaskManager) DesktopNewChat(ctx context.Context) error {
	if err := m.refuseNewChatWhileTasksActive(); err != nil {
		return err
	}
	if m.cfg.LockName != "" {
		unlock, lerr := m.acquireTurnLock(ctx)
		if lerr != nil {
			return m.lockWaitError(ctx, lerr)
		}
		defer unlock()
	}
	// Re-check after taking the turn lock: a task submitted between the first
	// check and the lock acquisition must not have its chat wiped.
	if err := m.refuseNewChatWhileTasksActive(); err != nil {
		return err
	}
	st, err := m.driver.Status(ctx)
	if err != nil {
		return fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
	}
	if !st.Found {
		return errors.New("未找到 Gemini 桌面端窗口：请先启动 Gemini for Windows 并保持登录")
	}
	if st.Busy {
		return errNewChatWindowBusy
	}
	// Restore/raise even when the window is not minimized: Chromium stops
	// rendering an occluded window, so the fresh-chat page may never paint (and
	// UIA serves stale state) unless the window is brought up without focus.
	wasMinimized := st.Iconic
	if _, err := m.driver.RestoreNoActivate(ctx); err != nil {
		return fmt.Errorf("恢复 Gemini 窗口失败：%w", err)
	}
	if wasMinimized && m.cfg.MinimizeAfterTurn {
		defer func() {
			minCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.driver.Minimize(minCtx)
		}()
	}
	st, err = m.driver.Status(ctx)
	if err != nil {
		return fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
	}
	if !st.Found {
		return errors.New("Gemini 桌面端窗口已关闭")
	}
	if st.Busy {
		return errNewChatWindowBusy
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := m.driver.NewChat(ctx); err != nil {
			return fmt.Errorf("新建 Gemini 对话失败：%w", err)
		}
		wait := 5 * time.Second
		if attempt == 1 {
			wait = 10 * time.Second
		}
		lastErr = m.waitNewChatReadyFor(ctx, wait)
		if lastErr == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return errors.New("新建 Gemini 对话超时")
			}
			return errTurnCancelled
		}
	}
	return lastErr
}

// runTurnSafe runs one turn and converts a panic into a task error. A panic in
// a single turn must never kill the worker goroutine: that would leave every
// later queued task stuck forever and un-waitable.
func (m *TaskManager) runTurnSafe(ctx context.Context, t *taskEntry, in TurnInput, progress func(string), emit func(string) error) (reply string, err error) {
	defer func() {
		if r := recover(); r != nil {
			m.log.Printf("task %s panicked: %v\n%s", t.id, r, debug.Stack())
			reply = ""
			err = fmt.Errorf("内部错误：%v", r)
		}
	}()
	return m.runTurn(ctx, in, progress, emit)
}

// Get returns the current snapshot of one task.
func (m *TaskManager) Get(id string) (TaskSnapshot, bool) {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[id]
	if t == nil {
		return TaskSnapshot{}, false
	}
	return m.snapshotLocked(t), true
}

// List returns task snapshots newest first, optionally filtered by status.
func (m *TaskManager) List(limit int, status string) ([]TaskSnapshot, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status != "" && !isKnownTaskStatus(status) {
		return nil, fmt.Errorf("未知任务状态 %q（可选 queued / running / succeeded / failed / cancelled）", status)
	}
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TaskSnapshot, 0, limit)
	for i := len(m.order) - 1; i >= 0 && len(out) < limit; i-- {
		t := m.tasks[m.order[i]]
		if t == nil {
			continue
		}
		if status != "" && t.status != status {
			continue
		}
		out = append(out, m.snapshotLocked(t))
	}
	return out, nil
}

// Cancel asks a queued task to be dropped or a running task to stop
// generation. Cancelling an already finished task returns its snapshot
// unchanged, so callers can retry safely.
func (m *TaskManager) Cancel(id string) (TaskSnapshot, error) {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	t := m.tasks[id]
	if t == nil {
		m.mu.Unlock()
		return TaskSnapshot{}, ErrTaskNotFound
	}
	switch t.status {
	case taskStatusQueued:
		t.status = taskStatusCancelled
		t.stage = taskStatusCancelled
		t.finishedAt = time.Now()
		t.errMsg = "任务已取消"
		t.req.Prompt = ""
		t.emit = nil
		t.closeDone()
		m.pruneLocked()
		snap := m.snapshotLocked(t)
		m.mu.Unlock()
		return snap, nil
	case taskStatusRunning:
		cancel := t.cancel
		if cancel != nil {
			t.stage = "cancelling"
		}
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		m.mu.Lock()
		snap := m.snapshotLocked(t)
		m.mu.Unlock()
		return snap, nil
	default:
		snap := m.snapshotLocked(t)
		m.mu.Unlock()
		return snap, nil
	}
}

// Wait blocks until the task reaches a terminal state or ctx ends. It returns
// ctx.Err() when ctx ended first, together with the latest snapshot.
func (m *TaskManager) Wait(ctx context.Context, id string) (TaskSnapshot, error) {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	t := m.tasks[id]
	if t == nil {
		m.mu.Unlock()
		return TaskSnapshot{}, ErrTaskNotFound
	}
	done := t.done
	m.mu.Unlock()

	select {
	case <-done:
		m.mu.Lock()
		defer m.mu.Unlock()
		if cur := m.tasks[id]; cur != nil {
			return m.snapshotLocked(cur), nil
		}
		// The finished task may already have been pruned; its record is final.
		return m.snapshotLocked(t), nil
	case <-ctx.Done():
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshotLocked(t), ctx.Err()
	}
}

// WaitTimeout waits for a task up to timeout (0 = until ctx ends). timedOut
// reports that the timeout elapsed while the task was still active.
func (m *TaskManager) WaitTimeout(ctx context.Context, id string, timeout time.Duration) (snap TaskSnapshot, timedOut bool, err error) {
	waitCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	snap, err = m.Wait(waitCtx, id)
	if err == nil {
		return snap, false, nil
	}
	if errors.Is(err, ErrTaskNotFound) {
		return TaskSnapshot{}, false, err
	}
	if timeout > 0 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return snap, true, nil
	}
	return snap, false, err
}

// Stats counts tasks by state.
func (m *TaskManager) Stats() TaskStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := TaskStats{Retained: len(m.tasks), QueueCap: m.queueCap}
	for _, t := range m.tasks {
		st.Total++
		switch t.status {
		case taskStatusQueued:
			st.Queued++
		case taskStatusRunning:
			st.Running++
		case taskStatusSucceeded:
			st.Succeeded++
		case taskStatusFailed:
			st.Failed++
		case taskStatusCancelled:
			st.Cancelled++
		}
	}
	return st
}

// Close stops the worker, cancels running tasks and drops queued ones.
func (m *TaskManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	m.stop()

	m.mu.Lock()
	for _, id := range m.order {
		if t := m.tasks[id]; t != nil && t.status == taskStatusQueued {
			t.status = taskStatusCancelled
			t.stage = taskStatusCancelled
			t.finishedAt = time.Now()
			t.errMsg = "服务关闭，任务已取消"
			t.req.Prompt = ""
			t.emit = nil
			t.closeDone()
		}
	}
	m.mu.Unlock()

	stopped := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		m.log.Printf("task worker did not stop within 15s")
	}
}

func (m *TaskManager) snapshotLocked(t *taskEntry) TaskSnapshot {
	snap := TaskSnapshot{
		TaskID:        t.id,
		Status:        t.status,
		Stage:         t.stage,
		Mode:          t.req.Mode,
		Folder:        t.req.Folder,
		Model:         t.req.Model,
		PromptPreview: t.preview,
		CreatedAt:     formatTimestamp(t.createdAt),
		Result:        t.result,
		Error:         t.errMsg,
	}
	if !t.startedAt.IsZero() {
		snap.StartedAt = formatTimestamp(t.startedAt)
	}
	if !t.finishedAt.IsZero() {
		snap.FinishedAt = formatTimestamp(t.finishedAt)
	}
	switch t.status {
	case taskStatusQueued:
		snap.QueuePosition = m.queuePositionLocked(t.id)
	case taskStatusRunning:
		snap.ElapsedMs = time.Since(t.startedAt).Milliseconds()
	default:
		if !t.startedAt.IsZero() {
			snap.ElapsedMs = t.finishedAt.Sub(t.startedAt).Milliseconds()
		} else {
			snap.ElapsedMs = t.finishedAt.Sub(t.createdAt).Milliseconds()
		}
	}
	if snap.ElapsedMs < 0 {
		snap.ElapsedMs = 0
	}
	return snap
}

func (m *TaskManager) queuePositionLocked(id string) int {
	pos := 0
	for _, other := range m.order {
		t := m.tasks[other]
		if t == nil || t.status != taskStatusQueued {
			continue
		}
		pos++
		if other == id {
			return pos
		}
	}
	return 0
}

// pruneLocked evicts the oldest finished tasks once retention is exceeded.
func (m *TaskManager) pruneLocked() {
	for len(m.tasks) > m.maxRetained {
		idx := -1
		for i, id := range m.order {
			t := m.tasks[id]
			if t == nil || isTerminalTaskStatus(t.status) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		delete(m.tasks, m.order[idx])
		m.order = append(m.order[:idx], m.order[idx+1:]...)
	}
}

func isTerminalTaskStatus(status string) bool {
	switch status {
	case taskStatusSucceeded, taskStatusFailed, taskStatusCancelled:
		return true
	}
	return false
}

func isKnownTaskStatus(status string) bool {
	switch status {
	case taskStatusQueued, taskStatusRunning, taskStatusSucceeded, taskStatusFailed, taskStatusCancelled:
		return true
	}
	return false
}

func previewPrompt(prompt string) string {
	runes := []rune(prompt)
	if len(runes) <= promptPreviewRunes {
		return prompt
	}
	return string(runes[:promptPreviewRunes]) + "…"
}

// formatTimestamp renders UTC timestamps with millisecond precision, which
// every JSON client (including JavaScript Date.parse) understands.
func formatTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
