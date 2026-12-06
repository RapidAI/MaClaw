package scheduler

import (
	"strings"
	"testing"
	"time"
)

// The run-start notification must never strand the execution lease it
// reports: TriggerNow starts fireManual (which owns the lease cleanup)
// before invoking the listener, so a panicking listener leaves the task
// runnable. fireByID relies on the same ordering via its cleanup defer.
func TestTriggerNowRunStartPanicDoesNotStrandTheLease(t *testing.T) {
	store := &countingTaskStore{}
	manager, err := NewManagerFromStore(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Stop)
	id, err := manager.Add(ScheduledTask{
		Name: "go", Action: "run", Hour: 0, Minute: 0, DayOfWeek: -1, DayOfMonth: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.SetOnRunStart(func() { panic("listener exploded") })

	// The first trigger surfaces the listener panic on the caller's goroutine.
	func() {
		defer func() { _ = recover() }()
		_ = manager.TriggerNow(id)
	}()

	// The fireManual goroutine must still own and release the lease: the id
	// becomes claimable again (no "already running") once the executor round
	// finishes, even though the listener never returned normally.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := func() (err error) {
			defer func() { _ = recover() }()
			err = manager.TriggerNow(id)
			return
		}()
		if err == nil || !strings.Contains(err.Error(), "already running") {
			if err != nil && strings.Contains(err.Error(), "not active") {
				t.Fatalf("task row left a bad status after a panicking listener: %v", err)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("lease stranded by the panicking run-start listener: running=%v", manager.RunningIDs())
}

// Run-start and persisted-state notifications stay separate: the clock fire
// notifies onRunStart when the lease is claimed and onChange only at
// completion bookkeeping (a claim writes no task field).
func TestFireDueNotifiesRunStartBeforeCompletionChange(t *testing.T) {
	store := &countingTaskStore{}
	manager, err := NewManagerFromStore(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Stop)
	id, err := manager.Add(ScheduledTask{
		Name: "go", Action: "run", Hour: 0, Minute: 0, DayOfWeek: -1, DayOfMonth: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	starts := make(chan string, 4)
	changes := make(chan struct{}, 4)
	manager.SetOnRunStart(func() { starts <- id })
	manager.SetOnChange(func() { changes <- struct{}{} })

	now := time.Now().Add(48 * time.Hour)
	manager.FireDue(now)

	select {
	case got := <-starts:
		if got != id {
			t.Fatalf("run-start notified for %s, want %s", got, id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("due fire did not notify onRunStart")
	}
	select {
	case <-changes:
	case <-time.After(2 * time.Second):
		t.Fatal("completion did not notify onChange")
	}
	// The claim happened before the completion we just received, so any
	// further start event for this round would be a duplicate.
	select {
	case extra := <-starts:
		t.Fatalf("onRunStart fired more than once for a single round: %s", extra)
	default:
	}
}
