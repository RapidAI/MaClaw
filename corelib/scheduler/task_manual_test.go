package scheduler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTriggerNowRejectsDuplicateManualRun(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		select {
		case <-release:
			return "done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "daily report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("first TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first manual run did not start")
	}
	if err := manager.TriggerNow(id); err == nil {
		t.Fatal("second TriggerNow() error = nil, want already running error")
	}
	close(release)
	// Wait for the async execution to finish writing its state before TempDir
	// cleanup removes the scheduler's persistence directory on Windows.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		task := manager.Get(id)
		if task != nil && task.RunCount == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("manual run did not complete")
}

func TestScheduledRunSkipsTaskClaimedByManualRun(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		select {
		case <-release:
			return "done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "due report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual run did not start")
	}

	manager.mu.RLock()
	executor := manager.executor
	manager.mu.RUnlock()
	go manager.fireByID(id, executor, time.Now())
	time.Sleep(30 * time.Millisecond)
	select {
	case <-started:
		t.Fatal("scheduled path started a duplicate task while manual run was active")
	default:
	}

	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		task := manager.Get(id)
		if task != nil && task.RunCount == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("manual run did not complete")
}

func TestDeleteRunningTaskCancelsBeforeRemoval(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		return "", ctx.Err()
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "running report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual run did not start")
	}
	if err := manager.Delete(id); err == nil {
		t.Fatal("Delete() error = nil, want running-task cancellation error")
	}
	if task := manager.Get(id); task == nil {
		t.Fatal("Delete() removed a task while its executor was still running")
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("Delete() did not cancel the running task")
	}
	// The unwinding run still writes its final state into the temp dir; wait
	// for the lease so TempDir cleanup cannot race that write on Windows.
	awaitLeaseClear(t, manager, id)
}

func TestForceDeleteRemovesARunningTask(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		return "", ctx.Err()
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "running report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual run did not start")
	}
	if err := manager.ForceDelete(id); err != nil {
		t.Fatalf("ForceDelete() error = %v", err)
	}
	if task := manager.Get(id); task != nil {
		t.Fatalf("ForceDelete() left %#v", task)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("ForceDelete() did not cancel the running task")
	}
}

func TestStopKeepsExecutionLeaseUntilRunFinishes(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		return "", ctx.Err()
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "stoppable report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual run did not start")
	}
	manager.Stop()
	if err := manager.TriggerNow(id); err == nil {
		t.Fatal("TriggerNow() after Stop while run unwinds = nil, want already running error")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("Stop() did not cancel the running task")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		manager.mu.RLock()
		_, running := manager.runningTasks[id]
		manager.mu.RUnlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("execution lease was not released after cancelled run finished")
}

// awaitLeaseClear waits for the run's execution lease to be released. The
// lease delete is the last thing fireManual does, after its state save, so a
// cleared lease also means the temp dir stops seeing writes.
func awaitLeaseClear(t *testing.T, manager *Manager, id string) {
	t.Helper()
	// 15s: the unwinding run still saves state to SQLite; a full-suite run
	// loads the machine enough to push that write past 5s.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		manager.mu.RLock()
		_, running := manager.runningTasks[id]
		manager.mu.RUnlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("execution lease was not released after cancelled run finished")
}

func TestPauseRunningTaskCancelsAndKeepsTaskPaused(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(manager.Stop)

	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	manager.SetExecutor(func(ctx context.Context, _ *ScheduledTask) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		return "", ctx.Err()
	})
	id, err := manager.Add(ScheduledTask{
		Name:       "pausable report",
		Action:     "send report",
		Hour:       9,
		Minute:     0,
		DayOfWeek:  -1,
		DayOfMonth: -1,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := manager.TriggerNow(id); err != nil {
		t.Fatalf("TriggerNow() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual run did not start")
	}
	if err := manager.Pause(id); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("Pause() did not cancel the running task")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		task := manager.Get(id)
		if task != nil && task.RunCount == 1 {
			if task.Status != "paused" || task.NextRunAt != nil {
				t.Fatalf("task after paused execution = %#v, want paused with no next run", task)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("cancelled run did not persist completion state")
}

func TestCountMatchingReadsRowsInPlace(t *testing.T) {
	manager, err := NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Stop)
	if _, err := manager.Add(ScheduledTask{
		Name: "drink", Action: strings.Repeat("prompt", 200), Hour: 9, Minute: 0, DayOfWeek: -1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Add(ScheduledTask{
		Name: "hold", Action: "wait", Status: "paused", Hour: 9, Minute: 0, DayOfWeek: -1,
	}); err != nil {
		t.Fatal(err)
	}
	expired, err := manager.Add(ScheduledTask{
		Name: "old", Action: "done", Hour: 9, Minute: 0, DayOfWeek: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	for i := range manager.tasks {
		if manager.tasks[i].ID == expired {
			manager.tasks[i].Status = "expired"
		}
	}
	manager.mu.Unlock()
	got := manager.CountMatching(func(task *ScheduledTask) bool {
		return task != nil && !strings.EqualFold(strings.TrimSpace(task.Status), "expired")
	})
	if got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
	if manager.CountMatching(nil) != 0 {
		t.Fatal("nil predicate counted rows")
	}
	var none *Manager
	if none.CountMatching(func(*ScheduledTask) bool { return true }) != 0 {
		t.Fatal("nil manager counted rows")
	}
}
