package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Task type constants.
const (
	TaskTypeReminder = "reminder" // 提醒类：错过就跳过，等下次
	TaskTypeProcess  = "process"  // 处理类：错过且距下次>1h则补做
)

// missedRunCatchUpThreshold is the minimum gap between a missed run and the
// next scheduled run that triggers a catch-up execution for "process" tasks.
const missedRunCatchUpThreshold = 1 * time.Hour

// defaultExecutionTimeout is the maximum time a single task execution is
// allowed to run before being forcefully cancelled. This prevents runaway
// agent loops from permanently blocking the scheduled slot.
const defaultExecutionTimeout = 30 * time.Minute

// ScheduledTask represents a single scheduled task.
type ScheduledTask struct {
	ID string `json:"id"`
	// BotProfileID owns a task created by a profile-bound Lansenger agent.
	// It scopes task execution and management; empty is a legacy/desktop task.
	BotProfileID string `json:"bot_profile_id,omitempty"`
	// InstanceID binds a MaClawSrv task to one agent instance. Instances of
	// the same user do not share tasks. Empty is a legacy unbound task.
	InstanceID string `json:"instance_id,omitempty"`
	// OwnerTenantID and OwnerUserID identify the instance owner used when
	// the task fires. They are not chosen by the model.
	OwnerTenantID string `json:"owner_tenant_id,omitempty"`
	OwnerUserID   string `json:"owner_user_id,omitempty"`
	// DesktopBotID is the Bot workspace that owns this task. Empty is a
	// legacy scheduled task. A desktop bot task runs on that bot and the
	// result is reported in its chat. DesktopBotOwner is the account key.
	DesktopBotID    string `json:"desktop_bot_id,omitempty"`
	DesktopBotOwner string `json:"desktop_bot_owner,omitempty"`
	Name            string `json:"name"`
	Action          string `json:"action"`                     // what the agent should do (natural language)
	Hour            int    `json:"hour"`                       // 0-23
	Minute          int    `json:"minute"`                     // 0-59
	DayOfWeek       int    `json:"day_of_week"`                // -1=every day, 0=Sun..6=Sat
	DayOfMonth      int    `json:"day_of_month"`               // -1=any, 1-31
	IntervalMinutes int    `json:"interval_minutes,omitempty"` // >0: repeat every N minutes on a grid anchored at Hour:Minute
	StartDate       string `json:"start_date,omitempty"`       // "2006-01-02", empty=no limit
	EndDate         string `json:"end_date,omitempty"`         // "2006-01-02", empty=no limit
	TaskType        string `json:"task_type,omitempty"`        // "reminder" (default) or "process"
	// Kind separates a host-owned task pipeline from a free-form agent
	// action. Empty is an ordinary scheduled task (the legacy behavior);
	// "bubao_patrol" routes to the patrol pipeline without building a
	// "[自动执行定时任务]" prompt. TaskType still owns the catch-up policy.
	Kind string `json:"kind,omitempty"`
	// AutoPay indicates this scheduled shopping task was pre-authorized by the
	// user for automatic checkout and payment password fill without prompting
	// at execution time.
	AutoPay bool `json:"auto_pay,omitempty"`
	// Delivery optionally pushes the agent result to an IM channel target
	// (e.g. Lansenger group or user). Nil/disabled = no structured push.
	Delivery   *TaskDelivery `json:"delivery,omitempty"`
	Status     string        `json:"status"` // "active", "paused", "expired"
	CreatedAt  time.Time     `json:"created_at"`
	LastRunAt  *time.Time    `json:"last_run_at,omitempty"`
	NextRunAt  *time.Time    `json:"next_run_at,omitempty"`
	RunCount   int           `json:"run_count"`
	LastResult string        `json:"last_result,omitempty"`
	LastError  string        `json:"last_error,omitempty"`
}

// TaskExecutor is called when a task fires. It receives a context (cancelled
// on timeout or shutdown) and the task action. Implementations MUST respect
// ctx.Done() to allow graceful cancellation of long-running tasks.
type TaskExecutor func(ctx context.Context, task *ScheduledTask) (result string, err error)

// TaskStore is the service database the worker already has open.
// scheduled_tasks.json is the file from before that migration.
type TaskStore interface {
	LoadScheduledTasks() ([]ScheduledTask, error)
	SaveScheduledTasks([]ScheduledTask) error
}

// TaskImportMarker records that the pre-migration JSON file has been copied.
// An empty task table is not that record. The file stays on disk, so a later
// restart would otherwise fill the table again after the user cleared it.
type TaskImportMarker interface {
	LegacyTaskImportDone() (bool, error)
	MarkLegacyTaskImportDone() error
}

// Manager manages scheduled tasks and a background ticker that fires due tasks.
// store is the SQLite database. path is the pre-migration JSON file, kept so a
// later import can still find it. NewManager always sets store.
type Manager struct {
	mu              sync.RWMutex
	tasks           []ScheduledTask
	path            string
	store           TaskStore
	stopCh          chan struct{}
	running         bool
	executor        TaskExecutor
	onChange        func()   // optional callback after task state changes (fire/expire)
	pendingCatchUps []string // task IDs that need catch-up fire on Start()

	// runningTasks tracks in-flight executor goroutines so they can be
	// cancelled on Stop(). Key is task ID, value is the cancel function.
	runningTasks map[string]context.CancelFunc
	// externalHold is a lease that is not an executor goroutine. A schedule
	// turn continued after a restart runs outside fireByID, so the next slot
	// would start a second turn on the same file. The token makes a late
	// release a no-op after a newer hold replaced it.
	externalHold map[string]uint64
	holdSeq      uint64

	// eligible, when set, is the only rows the clock may start. Nil means
	// every due row. TriggerNow is not filtered: an operator can still run
	// one row by hand. The function must not lock the manager.
	eligible func(*ScheduledTask) bool

	// onRunStart, when set, fires when a row claims its execution lease
	// (manual trigger or due fire). Unlike onChange it reports a RUN-STATE
	// change, not a persisted-task change: a claim writes no task field, so
	// listeners that project task rows (e.g. MaClawSrv commitment sync) must
	// not be triggered by it. The GUI subscribes here to refresh "running"
	// badges while a task executes.
	onRunStart func()
}

// NewManager creates a manager that stores tasks in SQLite next to path.
// path is the pre-migration JSON file. That file is copied in once and left
// in place. A later empty task list is not filled from the JSON again.
func NewManager(path string) (*Manager, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("scheduler: resolve path: %w", err)
	}
	store, err := OpenSQLiteTaskStore(scheduleDBPath(absPath))
	if err != nil {
		return nil, err
	}
	if _, err := ImportLegacyTasksOnce(absPath, store); err != nil {
		store.close()
		return nil, err
	}
	m, err := NewManagerFromStore(store)
	if err != nil {
		store.close()
		return nil, err
	}
	m.path = absPath
	return m, nil
}

// NewManagerFromStore keeps task rows in the service database. One manager
// on the host watches every row. It does not start a loop per user.
func NewManagerFromStore(store TaskStore) (*Manager, error) {
	if store == nil {
		return nil, fmt.Errorf("scheduler: task store is required")
	}
	m := &Manager{
		tasks:        make([]ScheduledTask, 0),
		store:        store,
		stopCh:       make(chan struct{}),
		runningTasks: make(map[string]context.CancelFunc),
		externalHold: make(map[string]uint64),
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	m.finishNew()
	return m, nil
}

func (m *Manager) finishNew() {
	now := time.Now()
	var active []ScheduledTask
	for i := range m.tasks {
		if m.closedWindow(&m.tasks[i], now) {
			continue
		}
		if m.tasks[i].Status == "active" {
			next := m.calcNext(&m.tasks[i], now)
			m.tasks[i].NextRunAt = next
		}
		active = append(active, m.tasks[i])
	}
	m.tasks = active
	_ = m.save()
	m.pendingCatchUps = m.detectMissedRuns(now)
}

// ImportLegacyTasksOnce copies scheduled_tasks.json a single time when the
// store can remember that copy. A later empty table stays empty. A store
// without that memory still imports only while it has no rows.
func ImportLegacyTasksOnce(path string, store TaskStore) (int, error) {
	marker, ok := store.(TaskImportMarker)
	if !ok {
		return ImportLegacyTasks(path, store)
	}
	done, err := marker.LegacyTaskImportDone()
	if err != nil || done {
		return 0, err
	}
	n, err := ImportLegacyTasks(path, store)
	if err != nil {
		return 0, err
	}
	if err := marker.MarkLegacyTaskImportDone(); err != nil {
		return n, err
	}
	return n, nil
}

// ImportLegacyTasks copies scheduled_tasks.json when the store has no rows.
// The file stays where it is. Callers that can restart after a clear use
// ImportLegacyTasksOnce.
func ImportLegacyTasks(path string, store TaskStore) (int, error) {
	if store == nil {
		return 0, fmt.Errorf("scheduler: task store is required")
	}
	existing, err := store.LoadScheduledTasks()
	if err != nil || len(existing) > 0 {
		return 0, err
	}
	tasks, err := LoadTaskFile(path)
	if err != nil || len(tasks) == 0 {
		return 0, err
	}
	if err := store.SaveScheduledTasks(tasks); err != nil {
		return 0, err
	}
	return len(tasks), nil
}

// LoadTaskFile reads the pre-migration JSON file. A missing file is empty.
func LoadTaskFile(path string) ([]ScheduledTask, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("scheduler: read %s: %w", path, err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	var tasks []ScheduledTask
	if err := json.Unmarshal(data, &tasks); err != nil {
		return nil, fmt.Errorf("scheduler: decode %s: %w", path, err)
	}
	return tasks, nil
}

// SetExecutor sets the callback invoked when a task fires.
func (m *Manager) SetExecutor(fn TaskExecutor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.executor = fn
}

// StartWithExecutor atomically sets the executor and starts the background
// scheduler. This is the recommended initialization method — it eliminates
// the race between Start() and SetExecutor() where catch-up runs fire with
// a nil executor because Start() was called before SetExecutor().
//
// Usage:
//
//	mgr, _ := scheduler.NewManager(path)
//	mgr.StartWithExecutor(myExecutor)
func (m *Manager) StartWithExecutor(fn TaskExecutor) {
	m.SetExecutor(fn)
	m.Start()
}

// RefreshCatchUps rebuilds the missed-run list from the rows still stored.
// Call it after a startup reconcile deletes rows, and before Start, so a
// deleted watch is not fired as a catch-up.
func (m *Manager) RefreshCatchUps(now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingCatchUps = m.detectMissedRuns(now)
}

// SetEligible limits which rows the clock starts. Nil allows every due row.
// Set it before Start. A row the clock skips keeps its next-run time, so a
// later clock that allows it can still fire that occurrence.
func (m *Manager) SetEligible(fn func(*ScheduledTask) bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.eligible = fn
	m.mu.Unlock()
}

// SetOnChange sets an optional callback invoked after task state changes
// (e.g. after a task fires or expires), useful for notifying the frontend.
func (m *Manager) SetOnChange(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = fn
}

// SetOnRunStart sets an optional callback invoked when a run claims its
// lease (see the onRunStart field comment). Callers that only need persisted
// task changes should keep using SetOnChange.
func (m *Manager) SetOnRunStart(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onRunStart = fn
}

// Start begins the background scheduler (checks every 30s).
func (m *Manager) Start() {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	catchUps := m.allowedCatchUps(m.pendingCatchUps)
	m.pendingCatchUps = nil
	executor := m.executor
	m.mu.Unlock()

	// Fire catch-up runs for process-type tasks that missed execution.
	for _, id := range catchUps {
		go m.fireByID(id, executor, time.Now())
	}

	go m.loop()
}

// Stop halts the scheduler and cancels all in-flight task executions.
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.running {
		close(m.stopCh)
		m.running = false
	}
	// Cancel active executions, but leave their lease entries in place until the
	// goroutines finish their state writes. Otherwise a manual TriggerNow can
	// start a duplicate task while the cancelled execution is still unwinding.
	for _, cancel := range m.runningTasks {
		cancel()
	}
	m.mu.Unlock()
}

func (m *Manager) loop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.tick()
		}
	}
}

func (m *Manager) tick() {
	m.fireDue(time.Now())
}

// FireDue starts one worker for each task that is due at now. Each worker
// runs one round and then leaves. Tests pass the clock; the host loop passes
// time.Now every 30 seconds.
func (m *Manager) FireDue(now time.Time) {
	m.fireDue(now)
}

// Inflight is the number of workers still inside a round.
func (m *Manager) Inflight() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.runningTasks)
}

// RunningIDs lists the task IDs that cannot start a new run right now:
// in-flight executor goroutines plus external holds (schedule turns continued
// after a restart). TriggerNow rejects exactly these IDs. The list is a
// snapshot for UI state (e.g. disabling a run button), sorted for stable output.
func (m *Manager) RunningIDs() []string {
	m.mu.RLock()
	ids := make([]string, 0, len(m.runningTasks)+len(m.externalHold))
	for id := range m.runningTasks {
		ids = append(ids, id)
	}
	for id := range m.externalHold {
		if _, dup := m.runningTasks[id]; !dup {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	sort.Strings(ids)
	return ids
}

// dueTaskIDs is the ticker's selection. A row fires only when it is active,
// it has a next run, that run is due, and its end date has not passed.
// Paused rows store a nil next run, so they are not selectable. An active
// row can still show a due time after the clock has moved past its end
// date; that row is closed and must not start. fireDue and tests share
// this function.
func dueTaskIDs(tasks []ScheduledTask, now time.Time) []string {
	var ids []string
	for _, t := range tasks {
		if t.Status == "active" && t.NextRunAt != nil && !now.Before(*t.NextRunAt) && !endDatePassed(t.EndDate, now) {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

func (m *Manager) fireDue(now time.Time) {
	// Drop a closed window before selecting. The same tick must not start
	// the row it is about to remove.
	m.purgeExpired(now)
	m.mu.RLock()
	dueIDs := dueTaskIDs(m.tasks, now)
	executor := m.executor
	allow := m.eligible
	var snapshot []ScheduledTask
	if allow != nil {
		snapshot = append([]ScheduledTask(nil), m.tasks...)
	}
	m.mu.RUnlock()

	for _, id := range dueIDs {
		if allow != nil && !idAllowed(allow, snapshot, id) {
			continue
		}
		go m.fireByID(id, executor, now)
	}
}

// allowedCatchUps drops catch-up ids the clock is not allowed to start.
// Caller holds m.mu.
func (m *Manager) allowedCatchUps(ids []string) []string {
	if m.eligible == nil || len(ids) == 0 {
		return append([]string(nil), ids...)
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if idAllowed(m.eligible, m.tasks, id) {
			out = append(out, id)
		}
	}
	return out
}

func idAllowed(allow func(*ScheduledTask) bool, tasks []ScheduledTask, id string) bool {
	if allow == nil {
		return true
	}
	for i := range tasks {
		if tasks[i].ID == id {
			return allow(&tasks[i])
		}
	}
	return false
}

// purgeExpired drops rows closedWindow rejects. A paused row with a passed
// end_date stays. A failed save leaves the previous list in place.
// Returns true when a removal was saved. The 30s tick takes this path when
// nothing has closed, so it looks first and copies prompts only when a row
// is actually leaving.
func (m *Manager) purgeExpired(now time.Time) bool {
	m.mu.Lock()
	closed := false
	for i := range m.tasks {
		if m.closedWindow(&m.tasks[i], now) {
			closed = true
			break
		}
	}
	if !closed {
		m.mu.Unlock()
		return false
	}
	next := make([]ScheduledTask, 0, len(m.tasks))
	for i := range m.tasks {
		if m.closedWindow(&m.tasks[i], now) {
			continue
		}
		next = append(next, m.tasks[i])
	}
	if len(next) == len(m.tasks) {
		m.mu.Unlock()
		return false
	}
	if err := m.replaceTasks(next); err != nil {
		m.mu.Unlock()
		return false
	}
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
	return true
}

// computeExecutionTimeout returns the timeout for a task execution.
// Strategy: 80% of the interval (so the task finishes before the next run),
// clamped to [defaultExecutionTimeout, 2h].
func computeExecutionTimeout(task *ScheduledTask) time.Duration {
	timeout := defaultExecutionTimeout
	if task.IntervalMinutes > 0 {
		intervalTimeout := time.Duration(float64(task.IntervalMinutes)*0.8) * time.Minute
		if intervalTimeout > timeout {
			timeout = intervalTimeout
		}
	}
	const maxTimeout = 2 * time.Hour
	if timeout > maxTimeout {
		return maxTimeout
	}
	return timeout
}

func (m *Manager) fireByID(id string, executor TaskExecutor, now time.Time) {
	// Atomically claim the task. The lease is runningTasks, held until this
	// call returns. NextRunAt stays at the saved time through the run: clearing
	// it here would be published by the next save, and a failed completion
	// save would leave an active row the ticker can never select. A nil
	// NextRunAt is a row that is not due.
	m.mu.Lock()
	var taskCopy *ScheduledTask
	for _, t := range m.tasks {
		if t.ID == id {
			if _, running := m.runningTasks[id]; running {
				m.mu.Unlock()
				return
			}
			if _, held := m.externalHold[id]; held {
				m.mu.Unlock()
				return
			}
			if t.NextRunAt == nil || endDatePassed(t.EndDate, now) {
				m.mu.Unlock()
				return
			}
			cp := t // copy the struct
			// Delivery is a pointer — deep-copy so fire-time Normalize cannot
			// mutate the persisted task (and concurrent Update stays isolated).
			cp.Delivery = CloneTaskDelivery(t.Delivery)
			taskCopy = &cp
			break
		}
	}
	if taskCopy == nil {
		m.mu.Unlock()
		return
	}

	timeout := computeExecutionTimeout(taskCopy)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	// Register before releasing the task lock, closing the window where a
	// manual run or another due tick could start the same task concurrently.
	m.runningTasks[id] = cancel
	cb := m.onRunStart
	m.mu.Unlock()

	// Ensure cleanup of the running task entry and context. Registered before
	// the start notification: a panicking listener unwinds through this defer,
	// so the lease is always released.
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.runningTasks, id)
		m.mu.Unlock()
	}()

	// Same start notification as TriggerNow: the lease is live, so listeners
	// refreshing run state see this row as running before the executor returns.
	if cb != nil {
		cb()
	}

	// Execute outside lock (with panic recovery).
	var result, errStr string
	if executor != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					errStr = fmt.Sprintf("panic: %v", r)
				}
			}()
			res, err := executor(ctx, taskCopy)
			result = res
			if err != nil {
				errStr = err.Error()
			}
		}()
	} else {
		result = "no executor configured"
	}

	// If the context was cancelled (timeout or shutdown), annotate when missing.
	errStr = annotateExecErrStr(ctx, errStr, timeout)

	// The next run is after the clock that discovered this one was due.
	// Edit after a snapshot. A failed save puts that snapshot back, including
	// the due time the claim left in place, so the ticker can select it again.
	m.mu.Lock()
	prev := append([]ScheduledTask(nil), m.tasks...)
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		m.tasks[i].LastRunAt = &now
		m.tasks[i].RunCount++
		m.tasks[i].LastResult = TruncateLastResult(result)
		m.tasks[i].LastError = errStr

		if m.tasks[i].Status == "paused" {
			// A paused row keeps a passed end_date until an active transition.
			// Completion records the result and must not delete or revive it.
			m.tasks[i].NextRunAt = nil
		} else if m.tasks[i].Status == "expired" || m.isExpired(&m.tasks[i], now) {
			m.tasks = withoutTask(m.tasks, i)
		} else if m.tasks[i].Status == "active" {
			m.tasks[i].NextRunAt = m.calcNext(&m.tasks[i], now)
		} else {
			m.tasks[i].NextRunAt = nil
		}
		break
	}
	if err := m.save(); err != nil {
		m.tasks = prev
	}
	cb = m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// ---------------------------------------------------------------------------
// CRUD
// ---------------------------------------------------------------------------

// Add creates a new scheduled task and returns its ID.
func (m *Manager) Add(t ScheduledTask) (string, error) {
	if t.Name == "" {
		return "", fmt.Errorf("scheduler: name is required")
	}
	if t.Action == "" {
		return "", fmt.Errorf("scheduler: action is required")
	}
	if t.Hour < 0 || t.Hour > 23 {
		return "", fmt.Errorf("scheduler: hour must be 0-23")
	}
	if t.Minute < 0 || t.Minute > 59 {
		return "", fmt.Errorf("scheduler: minute must be 0-59")
	}
	if t.TaskType != "" && t.TaskType != TaskTypeReminder && t.TaskType != TaskTypeProcess {
		return "", fmt.Errorf("scheduler: task_type must be %q or %q", TaskTypeReminder, TaskTypeProcess)
	}
	if t.IntervalMinutes < 0 {
		return "", fmt.Errorf("scheduler: interval_minutes must be >= 0")
	}
	t.StartDate = strings.TrimSpace(t.StartDate)
	t.EndDate = strings.TrimSpace(t.EndDate)
	if !scheduleDateOK(t.StartDate) {
		return "", fmt.Errorf("scheduler: start_date must be YYYY-MM-DD")
	}
	if !scheduleDateOK(t.EndDate) {
		return "", fmt.Errorf("scheduler: end_date must be YYYY-MM-DD")
	}
	if t.StartDate != "" && t.EndDate != "" && t.StartDate > t.EndDate {
		return "", fmt.Errorf("scheduler: start_date must be on or before end_date")
	}
	if t.Delivery != nil {
		t.Delivery.Normalize()
		if err := t.Delivery.Validate(); err != nil {
			return "", err
		}
		if err := t.Delivery.EnsureResolved(); err != nil {
			return "", err
		}
		// Persist nil when disabled so old clients stay clean.
		if !t.Delivery.Enabled {
			t.Delivery = nil
		}
	}
	switch t.Status {
	case "", "active", "paused":
	default:
		return "", fmt.Errorf("scheduler: status must be active or paused")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	t.ID = generateID()
	t.CreatedAt = now
	// The row becomes visible to the ticker only after this save succeeds and
	// releases the lock. Initial status is part of that save: publishing an
	// active NextRunAt and clearing it afterwards lets a due tick fire first.
	// A failed save drops the row again.
	if t.Status == "paused" {
		t.NextRunAt = nil
	} else {
		t.Status = "active"
		t.NextRunAt = m.calcNext(&t, now)
	}

	if m.isExpired(&t, now) {
		return "", fmt.Errorf("scheduler: end_date is already in the past")
	}

	m.tasks = append(m.tasks, t)
	if err := m.save(); err != nil {
		m.tasks = m.tasks[:len(m.tasks)-1]
		return "", err
	}
	return t.ID, nil
}

// List returns all tasks.
func (m *Manager) List() []ScheduledTask {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ScheduledTask, len(m.tasks))
	for i, t := range m.tasks {
		cp := t
		// Isolate Delivery pointer so callers cannot mutate the store via Normalize.
		cp.Delivery = CloneTaskDelivery(t.Delivery)
		out[i] = cp
	}
	return out
}

// CountMatching counts rows the predicate accepts. The walk does not copy
// prompts or delivery. match must not call back into the manager.
func (m *Manager) CountMatching(match func(*ScheduledTask) bool) int {
	if m == nil || match == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for i := range m.tasks {
		if match(&m.tasks[i]) {
			n++
		}
	}
	return n
}

// Running reports an executor that has claimed this id and has not finished.
func (m *Manager) Running(id string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	id = strings.TrimSpace(id)
	if _, ok := m.runningTasks[id]; ok {
		return true
	}
	_, held := m.externalHold[id]
	return held
}

// Hold keeps the clock from starting this id until release. A resumed
// schedule turn is not the executor that fireByID registered, and the next
// interval would otherwise start while that turn is still writing. Unknown
// ids and ids that already have a lease are refused. release is safe to call
// twice; a newer hold is left in place.
func (m *Manager) Hold(id string) (release func(), ok bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" || m.getLocked(id) == nil {
		return nil, false
	}
	if _, running := m.runningTasks[id]; running {
		return nil, false
	}
	if _, held := m.externalHold[id]; held {
		return nil, false
	}
	if m.externalHold == nil {
		m.externalHold = map[string]uint64{}
	}
	m.holdSeq++
	token := m.holdSeq
	m.externalHold[id] = token
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.externalHold[id] == token {
			delete(m.externalHold, id)
		}
	}, true
}

func (m *Manager) getLocked(id string) *ScheduledTask {
	for i := range m.tasks {
		if m.tasks[i].ID == id {
			return &m.tasks[i]
		}
	}
	return nil
}

// RecordFired writes the bookkeeping for an occurrence the manager did not
// start itself. The commitment wakeup clock fires desktop-bot rows through
// durable wakeups; the row still needs LastRunAt/RunCount/NextRunAt to stay
// the read model the UI and the projection sync rely on. The write is
// retry-safe: a row already stamped with this firedAt (a reclaimed wakeup
// retrying after a crash) is left unchanged, so RunCount is never double
// counted for one occurrence.
func (m *Manager) RecordFired(id string, firedAt time.Time) error {
	m.mu.Lock()
	changed := false
	found := false
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		found = true
		t := &m.tasks[i]
		if t.LastRunAt != nil && t.LastRunAt.Equal(firedAt) {
			break
		}
		stamp := firedAt
		prev := append([]ScheduledTask(nil), m.tasks...)
		t.LastRunAt = &stamp
		t.RunCount++
		if t.Status == "active" {
			t.NextRunAt = m.calcNext(t, firedAt)
		}
		if err := m.save(); err != nil {
			m.tasks = prev
		} else {
			changed = true
		}
		break
	}
	cb := m.onChange
	m.mu.Unlock()
	if !found {
		return fmt.Errorf("scheduler: task %q not found", id)
	}
	if changed && cb != nil {
		cb()
	}
	return nil
}

// Get returns a task by ID, or nil if not found.
func (m *Manager) Get(id string) *ScheduledTask {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.tasks {
		if t.ID == id {
			cp := t
			cp.Delivery = CloneTaskDelivery(t.Delivery)
			return &cp
		}
	}
	return nil
}

// Delete removes a task by ID. The shorter list is visible to the ticker
// only after save succeeds. A failed save leaves the previous list.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tasks {
		if t.ID == id {
			if cancel, running := m.runningTasks[id]; running {
				cancel()
				return fmt.Errorf("scheduler: task %q is running; cancellation requested", id)
			}
			return m.replaceTasks(withoutTask(m.tasks, i))
		}
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// ForceDelete removes a task even while it is running. The running call is
// cancelled only after that removal is saved. A failed save leaves the run
// going and the row in place. Delete leaves a running task in place; this
// is the path that still takes it off the list.
func (m *Manager) ForceDelete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tasks {
		if t.ID != id {
			continue
		}
		if err := m.replaceTasks(withoutTask(m.tasks, i)); err != nil {
			return err
		}
		if cancel, running := m.runningTasks[id]; running {
			cancel()
		}
		return nil
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// Unschedule removes a task row from the persisted schedule so no future
// occurrences will fire, without cancelling an already in-flight execution.
// A watch-until-done scheduled turn uses this to retire its own timer once
// the watched work completes without aborting its own context mid-reply.
func (m *Manager) Unschedule(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tasks {
		if t.ID != id {
			continue
		}
		return m.replaceTasks(withoutTask(m.tasks, i))
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// DeleteByName removes a task by name (first match).
func (m *Manager) DeleteByName(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tasks {
		if t.Name == name {
			return m.replaceTasks(withoutTask(m.tasks, i))
		}
	}
	return fmt.Errorf("scheduler: task named %q not found", name)
}

// Pause pauses a task. It is the status write with an empty field patch:
// an in-flight run is cancelled and NextRunAt is cleared in the same save
// the ticker observes.
func (m *Manager) Pause(id string) error {
	return m.UpdateState(id, nil, "paused")
}

// Resume resumes a paused task. It is the status write with an empty field
// patch. A row whose end_date has passed is removed instead of scheduled.
func (m *Manager) Resume(id string) error {
	return m.UpdateState(id, nil, "active")
}

// ClearAll removes all tasks.
func (m *Manager) ClearAll() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks = m.tasks[:0]
	return m.save()
}

// Update patches fields and leaves the stored status unchanged. Callers that
// pass a whole tool-argument map, including a status key, keep that key as
// data. UpdateState is the write that changes fields and status together.
func (m *Manager) Update(id string, args map[string]interface{}) error {
	return m.writeTask(id, args, "")
}

// UpdateState writes a field patch and the record status in one save.
// status is "", "active", or "paused". Empty leaves the stored status.
// The ticker sees the new row only after that save succeeds. A rejected
// edit or a failed save leaves the previous row in place. Pause cancels an
// in-flight run only after the paused row is saved. Making a row active
// schedules the next run, or removes it when end_date has passed. A paused
// row keeps a passed end_date. An active row whose window has already
// closed is removed in this same save.
func (m *Manager) UpdateState(id string, args map[string]interface{}, status string) error {
	switch status {
	case "", "active", "paused":
	default:
		return fmt.Errorf("scheduler: status must be active or paused")
	}
	return m.writeTask(id, args, status)
}

func (m *Manager) writeTask(id string, args map[string]interface{}, status string) error {
	if args == nil {
		args = map[string]interface{}{}
	}
	if iv, ok := coerceInt(args["interval_minutes"]); ok && iv < 0 {
		return fmt.Errorf("scheduler: interval_minutes must be >= 0")
	}
	if v, ok := args["task_type"].(string); ok && v != "" && v != TaskTypeReminder && v != TaskTypeProcess {
		return fmt.Errorf("scheduler: task_type must be %q or %q", TaskTypeReminder, TaskTypeProcess)
	}
	if v, ok := args["start_date"].(string); ok && !scheduleDateOK(v) {
		return fmt.Errorf("scheduler: start_date must be YYYY-MM-DD")
	}
	if v, ok := args["end_date"].(string); ok && !scheduleDateOK(v) {
		return fmt.Errorf("scheduler: end_date must be YYYY-MM-DD")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		// Edit a copy. The slice the ticker reads changes only after save.
		prev := m.tasks[i]
		next := prev
		if v, ok := args["name"].(string); ok && v != "" {
			next.Name = v
		}
		if v, ok := args["action"].(string); ok && v != "" {
			next.Action = v
		}
		// Accept float64 (JSON) and int (Go tooling / re-marshaled maps).
		if h, ok := coerceInt(args["hour"]); ok && h >= 0 && h <= 23 {
			next.Hour = h
		}
		if mn, ok := coerceInt(args["minute"]); ok && mn >= 0 && mn <= 59 {
			next.Minute = mn
		}
		if dow, ok := coerceInt(args["day_of_week"]); ok {
			next.DayOfWeek = dow
		}
		if dom, ok := coerceInt(args["day_of_month"]); ok {
			next.DayOfMonth = dom
		}
		if iv, ok := coerceInt(args["interval_minutes"]); ok {
			next.IntervalMinutes = iv
		}
		if v, ok := args["start_date"].(string); ok {
			next.StartDate = strings.TrimSpace(v)
		}
		if v, ok := args["end_date"].(string); ok {
			next.EndDate = strings.TrimSpace(v)
		}
		if v, ok := args["task_type"].(string); ok {
			next.TaskType = v
		}
		if v, ok := args["kind"].(string); ok {
			next.Kind = strings.TrimSpace(v)
		}
		if v, ok := args["auto_pay"].(bool); ok {
			next.AutoPay = v
		}
		if raw, ok := args["delivery"]; ok {
			// Explicit null / empty clears delivery.
			if raw == nil {
				next.Delivery = nil
			} else {
				d, err := ParseDeliveryFromAny(raw)
				if err != nil {
					return err
				}
				if d == nil || !d.Enabled {
					next.Delivery = nil
				} else {
					if err := d.EnsureResolved(); err != nil {
						return err
					}
					next.Delivery = d
				}
			}
		}
		if next.StartDate != "" && next.EndDate != "" && next.StartDate > next.EndDate {
			return fmt.Errorf("scheduler: start_date must be on or before end_date")
		}
		switch status {
		case "paused":
			next.Status = "paused"
			next.NextRunAt = nil
		case "active":
			next.Status = "active"
		}
		// A paused row keeps a passed end_date until this transition. An
		// active row does not stay stored once the window has closed.
		// Check before calcNext so a closed window does not scan for a run.
		if next.Status != "paused" && m.isExpired(&next, now) {
			return m.removeSaved(i, id)
		}
		if next.Status == "active" {
			// The next fire follows the clock. Rewriting the order leaves a
			// future slot where it is; a new period or an empty slot is calculated.
			if scheduleClockChanged(prev, next) || next.NextRunAt == nil {
				next.NextRunAt = m.calcNext(&next, now)
			}
		}
		m.tasks[i] = next
		if err := m.save(); err != nil {
			m.tasks[i] = prev
			return err
		}
		if status == "paused" {
			if cancel, running := m.runningTasks[id]; running {
				cancel()
			}
		}
		return nil
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// ClearDeliveryWarning removes a stored push failure from this row. The run
// text before that note stays. A missing row or a result with no note is a no-op.
func (m *Manager) ClearDeliveryWarning(id string) error {
	if m == nil {
		return fmt.Errorf("scheduler: task %q not found", id)
	}
	id = strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		if !HasDeliveryWarning(m.tasks[i].LastResult) {
			return nil
		}
		prev := m.tasks[i]
		m.tasks[i].LastResult = StripDeliveryWarning(m.tasks[i].LastResult)
		if err := m.save(); err != nil {
			m.tasks[i] = prev
			return err
		}
		return nil
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// BindDesktopBot fills a timer that was stored without a bot. A row that
// already names a bot is left as it is.
func (m *Manager) BindDesktopBot(id, botID, owner string) error {
	id = strings.TrimSpace(id)
	botID = strings.TrimSpace(botID)
	owner = strings.TrimSpace(owner)
	if id == "" || botID == "" {
		return fmt.Errorf("scheduler: desktop bot id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		if strings.TrimSpace(m.tasks[i].DesktopBotID) != "" {
			return nil
		}
		prev := m.tasks[i]
		m.tasks[i].DesktopBotID = botID
		if strings.TrimSpace(m.tasks[i].DesktopBotOwner) == "" && owner != "" {
			m.tasks[i].DesktopBotOwner = owner
		}
		if strings.TrimSpace(m.tasks[i].TaskType) == "" {
			m.tasks[i].TaskType = TaskTypeReminder
		}
		if err := m.save(); err != nil {
			m.tasks[i] = prev
			return err
		}
		return nil
	}
	return fmt.Errorf("scheduler: task %q not found", id)
}

// scheduleClockChanged reports a patch that moves when the task runs.
// The order text and the name do not.
func scheduleClockChanged(prev, next ScheduledTask) bool {
	return prev.IntervalMinutes != next.IntervalMinutes ||
		prev.Hour != next.Hour ||
		prev.Minute != next.Minute ||
		prev.DayOfWeek != next.DayOfWeek ||
		prev.DayOfMonth != next.DayOfMonth ||
		prev.StartDate != next.StartDate ||
		prev.EndDate != next.EndDate ||
		prev.Status != next.Status
}

// ---------------------------------------------------------------------------
// TriggerNow / fireManual
// ---------------------------------------------------------------------------

// TriggerNow immediately executes a task regardless of its schedule.
// The task must be in "active" status. Execution happens asynchronously
// in a goroutine (same as scheduled fires); the method returns immediately.
func (m *Manager) TriggerNow(id string) error {
	m.mu.Lock()
	var taskCopy *ScheduledTask
	for _, t := range m.tasks {
		if t.ID == id {
			cp := t
			cp.Delivery = CloneTaskDelivery(t.Delivery)
			taskCopy = &cp
			break
		}
	}
	executor := m.executor
	if taskCopy == nil {
		m.mu.Unlock()
		return fmt.Errorf("task %s not found", id)
	}
	if taskCopy.Status != "active" {
		m.mu.Unlock()
		return fmt.Errorf("task %s is not active (status=%s)", id, taskCopy.Status)
	}
	if _, running := m.runningTasks[id]; running {
		m.mu.Unlock()
		return fmt.Errorf("task %s is already running", id)
	}
	if _, held := m.externalHold[id]; held {
		m.mu.Unlock()
		return fmt.Errorf("task %s is already running", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), computeExecutionTimeout(taskCopy))
	// Claim before starting the goroutine. A second IM command can arrive before
	// the first goroutine begins, so registering inside fireManual is too late.
	m.runningTasks[id] = cancel
	cb := m.onRunStart
	m.mu.Unlock()

	// Fire asynchronously so the UI gets an immediate response. Started BEFORE
	// the notification: fireManual owns the lease cleanup, so a panicking
	// listener cannot strand the lease and lock the task forever.
	go m.fireManual(taskCopy, executor, ctx, cancel)

	if cb != nil {
		cb()
	}
	return nil
}

// fireManual executes a task triggered manually. Unlike fireByID it does not
// check NextRunAt (the task may not be due yet).
func (m *Manager) fireManual(taskCopy *ScheduledTask, executor TaskExecutor, ctx context.Context, cancel context.CancelFunc) {
	if taskCopy == nil {
		return
	}
	id := taskCopy.ID
	timeout := computeExecutionTimeout(taskCopy)
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.runningTasks, id)
		m.mu.Unlock()
	}()

	var result, errStr string
	if executor != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					errStr = fmt.Sprintf("panic: %v", r)
				}
			}()
			res, err := executor(ctx, taskCopy)
			result = res
			if err != nil {
				errStr = err.Error()
			}
		}()
	} else {
		result = "no executor configured"
	}

	errStr = annotateExecErrStr(ctx, errStr, timeout)

	now := time.Now()
	m.mu.Lock()
	prev := append([]ScheduledTask(nil), m.tasks...)
	for i := range m.tasks {
		if m.tasks[i].ID != id {
			continue
		}
		m.tasks[i].LastRunAt = &now
		m.tasks[i].RunCount++
		m.tasks[i].LastResult = TruncateLastResult(result)
		m.tasks[i].LastError = errStr
		break
	}
	if err := m.save(); err != nil {
		m.tasks = prev
	}
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// annotateExecErrStr fills or augments LastError when the scheduler aborted
// (timeout/cancel). If the executor already returned an error string that does
// not mention the abort, append a short marker so operators still see the timeout.
func annotateExecErrStr(ctx context.Context, errStr string, timeout time.Duration) string {
	if ctx == nil {
		return errStr
	}
	cerr := ctx.Err()
	if cerr == nil {
		return errStr
	}
	var mark string
	switch {
	case errors.Is(cerr, context.DeadlineExceeded):
		mark = fmt.Sprintf("execution timed out after %v", timeout)
	case errors.Is(cerr, context.Canceled):
		mark = "execution cancelled (shutdown)"
	default:
		return errStr
	}
	if errStr == "" {
		return mark
	}
	// Avoid duplicating common abort phrases already present in executor errors.
	lower := strings.ToLower(errStr)
	if strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "deadline exceeded") || // errors.Is → Error() text
		strings.Contains(lower, "deadlineexceeded") ||
		strings.Contains(lower, "canceled") ||
		strings.Contains(lower, "cancelled") ||
		strings.Contains(errStr, "超时") ||
		strings.Contains(errStr, "中断") {
		return errStr
	}
	return errStr + "; " + mark
}

// ---------------------------------------------------------------------------
// Missed-run detection (catch-up for "process" tasks)
// ---------------------------------------------------------------------------

// detectMissedRuns checks active tasks for missed executions. For "process"
// type tasks, if the gap between now and the next scheduled run exceeds
// missedRunCatchUpThreshold (1 hour), the task ID is returned for catch-up.
// "reminder" tasks (or empty TaskType) are always skipped — miss is OK.
func (m *Manager) detectMissedRuns(now time.Time) []string {
	var ids []string
	for i := range m.tasks {
		t := &m.tasks[i]
		if t.Status != "active" || t.TaskType != TaskTypeProcess {
			continue
		}
		// Determine the most recent time this task should have run before now.
		missed := m.lastScheduledBefore(t, now)
		if missed == nil {
			continue
		}
		// If the task already ran at or after that time, no miss.
		if t.LastRunAt != nil && !t.LastRunAt.Before(*missed) {
			continue
		}
		// Task never ran, or last run was before the missed slot → missed.
		// Check if the gap to the next run is large enough to warrant catch-up.
		if t.NextRunAt != nil && t.NextRunAt.Sub(now) > missedRunCatchUpThreshold {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// lastScheduledBefore returns the most recent scheduled execution time
// strictly before `before` for the given task, or nil if none exists.
func (m *Manager) lastScheduledBefore(t *ScheduledTask, before time.Time) *time.Time {
	// Interval mode: walk backwards from `before` in interval steps.
	if t.IntervalMinutes > 0 {
		interval := time.Duration(t.IntervalMinutes) * time.Minute
		anchor := time.Date(before.Year(), before.Month(), before.Day(), t.Hour, t.Minute, 0, 0, time.Local)
		if t.LastRunAt != nil {
			anchor = *t.LastRunAt
		}
		if !anchor.Before(before) {
			// anchor is in the future; walk back
			elapsed := anchor.Sub(before)
			steps := int(elapsed/interval) + 1
			anchor = anchor.Add(-time.Duration(steps) * interval)
		}
		// Now anchor <= before. Find the latest anchor + k*interval < before.
		candidate := anchor
		for candidate.Add(interval).Before(before) {
			candidate = candidate.Add(interval)
		}
		if candidate.Before(before) && m.matchesDay(t, candidate) && m.inDateRange(t, candidate) {
			return &candidate
		}
		return nil
	}

	// Fixed-time mode: walk backwards day by day (up to 400 days).
	for d := 0; d < 400; d++ {
		day := before.AddDate(0, 0, -d)
		candidate := time.Date(day.Year(), day.Month(), day.Day(), t.Hour, t.Minute, 0, 0, time.Local)
		if !candidate.Before(before) {
			continue
		}
		if m.matchesDay(t, candidate) && m.inDateRange(t, candidate) {
			return &candidate
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Schedule calculation
// ---------------------------------------------------------------------------

// NextRunAfter computes the next execution time after `after` for the given
// schedule spec. It is the exported pure form of the manager calendar so a
// non-manager clock (the commitment wakeup scheduler) can share the exact
// same calendar semantics without owning task rows.
func NextRunAfter(t *ScheduledTask, after time.Time) *time.Time {
	return calcNextForSpec(t, after)
}

// TaskSpecMatchesDue reports whether due is a valid slot of the schedule
// spec: the next slot computed right before due is due itself. A wakeup whose
// due time fails this check belongs to an older edited spec and must be
// discarded rather than fired.
func TaskSpecMatchesDue(t *ScheduledTask, due time.Time) bool {
	if t == nil {
		return false
	}
	next := calcNextForSpec(t, due.Add(-time.Second))
	if next == nil {
		return false
	}
	return next.Equal(due)
}

// calcNext computes the next execution time after `after`.
func (m *Manager) calcNext(t *ScheduledTask, after time.Time) *time.Time {
	return calcNextForSpec(t, after)
}

func calcNextForSpec(t *ScheduledTask, after time.Time) *time.Time {
	// A slot is named by the wall clock of the machine that runs it, so the
	// calendar day comes from the local zone. Taking it from `after`'s own
	// location mixed two calendars: a 04:18 slot in UTC+8 is 20:18 UTC of the
	// previous day, the candidate landed a day early, and the next run
	// collapsed onto the slot that had just fired.
	after = after.In(time.Local)
	// Interval mode: repeat every N minutes.
	if t.IntervalMinutes > 0 {
		return calcNextIntervalForSpec(t, after)
	}

	// Fixed-time mode: run once per matching day at Hour:Minute.
	candidate := time.Date(after.Year(), after.Month(), after.Day(), t.Hour, t.Minute, 0, 0, time.Local)

	// If candidate is not after `after`, move to tomorrow.
	if !candidate.After(after) {
		candidate = candidate.AddDate(0, 0, 1)
	}

	// Scan up to 400 days to find a matching day.
	for i := 0; i < 400; i++ {
		if taskSpecMatchesDay(t, candidate) && taskSpecInDateRange(t, candidate) {
			return &candidate
		}
		candidate = candidate.AddDate(0, 0, 1)
	}
	return nil // no future match found
}

// calcNextInterval computes the next execution time for interval-based tasks.
// The anchor is LastRunAt (if available) or today's Hour:Minute. The next run
// is the earliest anchor + k*interval that is strictly after `after` and falls
// on a matching day within the date range.
func calcNextIntervalForSpec(t *ScheduledTask, after time.Time) *time.Time {
	if t.IntervalMinutes <= 0 {
		return nil // defensive: should not reach here
	}
	interval := time.Duration(t.IntervalMinutes) * time.Minute

	// Determine anchor: last run, or today's start time.
	anchor := time.Date(after.Year(), after.Month(), after.Day(), t.Hour, t.Minute, 0, 0, time.Local)
	if t.LastRunAt != nil {
		anchor = *t.LastRunAt
	}

	// Fast-forward: find the first anchor + k*interval > after.
	candidate := anchor
	if !candidate.After(after) {
		// How many intervals to skip?
		elapsed := after.Sub(candidate)
		steps := int(elapsed/interval) + 1
		candidate = candidate.Add(time.Duration(steps) * interval)
	}

	// Scan up to 400 days worth of candidates.
	limit := after.AddDate(0, 0, 400)
	for candidate.Before(limit) {
		if taskSpecMatchesDay(t, candidate) && taskSpecInDateRange(t, candidate) {
			return &candidate
		}
		candidate = candidate.Add(interval)
	}
	return nil
}

func (m *Manager) matchesDay(t *ScheduledTask, d time.Time) bool {
	return taskSpecMatchesDay(t, d)
}

func taskSpecMatchesDay(t *ScheduledTask, d time.Time) bool {
	if t.DayOfMonth > 0 && d.Day() != t.DayOfMonth {
		return false
	}
	if t.DayOfWeek >= 0 && int(d.Weekday()) != t.DayOfWeek {
		return false
	}
	return true
}

func (m *Manager) inDateRange(t *ScheduledTask, d time.Time) bool {
	return taskSpecInDateRange(t, d)
}

func taskSpecInDateRange(t *ScheduledTask, d time.Time) bool {
	day := d.Format("2006-01-02")
	if t.StartDate != "" && day < t.StartDate {
		return false
	}
	if t.EndDate != "" && day > t.EndDate {
		return false
	}
	return true
}

func (m *Manager) isExpired(t *ScheduledTask, now time.Time) bool {
	return endDatePassed(t.EndDate, now)
}

// endDatePassed reports that the calendar day of now is after end.
// The end date itself is still a run day. An empty end does not pass.
func endDatePassed(end string, now time.Time) bool {
	if end == "" {
		return false
	}
	return now.Format("2006-01-02") > end
}

// closedWindow is the row a reload and the ticker drop. A legacy expired
// status is not a record. An active row whose end date has passed is not
// runnable. A paused row keeps that date until an active transition removes
// it, so a restart does not erase the record Resume is supposed to refuse.
func (m *Manager) closedWindow(t *ScheduledTask, now time.Time) bool {
	if t.Status == "expired" {
		return true
	}
	if t.Status == "paused" {
		return false
	}
	return m.isExpired(t, now)
}

// withoutTask omits tasks[i]. The result does not share the backing array,
// so restoring the previous header cannot see this edit.
func withoutTask(tasks []ScheduledTask, i int) []ScheduledTask {
	next := make([]ScheduledTask, 0, len(tasks)-1)
	next = append(next, tasks[:i]...)
	next = append(next, tasks[i+1:]...)
	return next
}

// replaceTasks publishes next. Caller holds m.mu. The ticker sees next only
// after save succeeds. next must not alias the current backing array.
func (m *Manager) replaceTasks(next []ScheduledTask) error {
	prev := m.tasks
	m.tasks = next
	if err := m.save(); err != nil {
		m.tasks = prev
		return err
	}
	return nil
}

// removeSaved drops one row because its window is closed. A failed save
// restores the list and returns that error. A successful save reports the
// removal, which is the outcome of the write.
func (m *Manager) removeSaved(i int, id string) error {
	if err := m.replaceTasks(withoutTask(m.tasks, i)); err != nil {
		return err
	}
	return fmt.Errorf("scheduler: task %q has expired (end_date passed) and was removed", id)
}

// ---------------------------------------------------------------------------
// Persistence
// ---------------------------------------------------------------------------

func (m *Manager) load() error {
	if m.store != nil {
		tasks, err := m.store.LoadScheduledTasks()
		if err != nil {
			return err
		}
		if tasks == nil {
			tasks = []ScheduledTask{}
		}
		m.tasks = tasks
		return nil
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("scheduler: read %s: %w", m.path, err)
	}
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, &m.tasks)
}

func (m *Manager) save() error {
	if m.store != nil {
		return m.store.SaveScheduledTasks(append([]ScheduledTask(nil), m.tasks...))
	}
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: mkdir: %w", err)
	}
	data, err := json.MarshalIndent(m.tasks, "", "  ")
	if err != nil {
		return fmt.Errorf("scheduler: marshal: %w", err)
	}
	// Atomic write: write to temp file then rename to avoid corruption on crash.
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("scheduler: write tmp: %w", err)
	}
	return os.Rename(tmp, m.path)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// generateID produces a unique ID from the current timestamp and a random suffix.
func generateID() string {
	var buf [2]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%d-%04x", time.Now().UnixNano(), int(buf[0])<<8|int(buf[1]))
}

// TruncateStr truncates s to at most maxLen runes (including "..." when shortened).
func TruncateStr(s string, maxLen int) string {
	return truncateRunes(s, maxLen)
}

// coerceInt accepts JSON float64, int, int64, and json.Number-like strings.
func coerceInt(v interface{}) (int, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float32:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(f), true
		}
		return 0, false
	case string:
		raw := strings.TrimSpace(n)
		if i, err := strconv.Atoi(raw); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return int(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// FormatInterval returns a human-readable string for IntervalMinutes.
// ≥1440 → "N天", ≥60 → "N小时", otherwise "N分钟".
// Fractional values are shown when not evenly divisible (e.g. "1.5小时").
func FormatInterval(minutes int) string {
	if minutes <= 0 {
		return ""
	}
	if minutes >= 1440 {
		days := minutes / 1440
		rem := minutes % 1440
		if rem == 0 {
			return fmt.Sprintf("%d天", days)
		}
		return fmt.Sprintf("%.1f天", float64(minutes)/1440.0)
	}
	if minutes >= 60 {
		hours := minutes / 60
		rem := minutes % 60
		if rem == 0 {
			return fmt.Sprintf("%d小时", hours)
		}
		return fmt.Sprintf("%.1f小时", float64(minutes)/60.0)
	}
	return fmt.Sprintf("%d分钟", minutes)
}

// FormatSchedule is the cadence calcNext will run. A positive interval repeats
// on a grid anchored at Hour:Minute. That anchor is not a first run, and it
// is not a separate fact when it lands on the same instants as midnight.
// Day of week, day of month, and the date window are the same filter
// matchesDay and inDateRange apply, so a Monday-only task cannot read as
// every day.
func FormatSchedule(t ScheduledTask) string {
	cadence := formatScheduleCadence(t)
	day := formatScheduleDay(t)
	date := formatScheduleDate(t)
	if t.IntervalMinutes > 0 {
		if day != "" {
			cadence += " " + day
		}
		if date != "" {
			cadence += " " + date
		}
		return cadence
	}
	if day != "" {
		cadence = day + " " + cadence
	}
	if date != "" {
		cadence += " " + date
	}
	return cadence
}

func formatScheduleCadence(t ScheduledTask) string {
	if t.IntervalMinutes <= 0 {
		return fmt.Sprintf("%02d:%02d", t.Hour, t.Minute)
	}
	cadence := "每" + FormatInterval(t.IntervalMinutes)
	if !intervalAnchorVisible(t.Hour, t.Minute, t.IntervalMinutes) {
		return cadence
	}
	clock := fmt.Sprintf("%02d:%02d", t.Hour, t.Minute)
	if t.IntervalMinutes%1440 == 0 {
		return cadence + " " + clock
	}
	return fmt.Sprintf("%s（从 %s 起）", cadence, clock)
}

func formatScheduleDay(t ScheduledTask) string {
	var parts []string
	if t.DayOfMonth > 0 {
		parts = append(parts, fmt.Sprintf("每月%d号", t.DayOfMonth))
	}
	if t.DayOfWeek >= 0 && t.DayOfWeek <= 6 {
		name := [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[t.DayOfWeek]
		if t.IntervalMinutes <= 0 && t.DayOfMonth <= 0 {
			name = "每" + name
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, " ")
}

func formatScheduleDate(t ScheduledTask) string {
	if t.StartDate == "" && t.EndDate == "" {
		return ""
	}
	start, end := t.StartDate, t.EndDate
	if start == "" {
		start = "..."
	}
	if end == "" {
		end = "..."
	}
	return start + "~" + end
}

// intervalAnchorVisible reports that Hour:Minute changes the instants
// calcNextInterval will choose. A sub-day interval hides an anchor that is a
// multiple of the interval away from midnight. A multiple of a day always
// shows the time of day.
func intervalAnchorVisible(hour, minute, interval int) bool {
	if interval <= 0 {
		return false
	}
	if interval%1440 == 0 {
		return true
	}
	minutes := hour*60 + minute
	if minutes < 0 {
		return true
	}
	return minutes%interval != 0
}
