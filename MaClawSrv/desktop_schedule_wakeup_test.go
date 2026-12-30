package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func newDesktopScheduleWakeupTestManager(t *testing.T) *scheduler.Manager {
	t.Helper()
	mgr, err := scheduler.NewManager(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	return mgr
}

// addDesktopWakeupTestRow builds a daily row whose slot is the given local
// minute, so tests control exactly how the wall clock relates to the due.
func addDesktopWakeupTestRow(t *testing.T, mgr *scheduler.Manager, hour, minute int) string {
	t.Helper()
	id, err := mgr.Add(scheduler.ScheduledTask{
		Name: "早报", Action: "生成早报", Hour: hour, Minute: minute, DayOfWeek: -1, DayOfMonth: -1,
		DesktopBotID: "bot-1", InstanceID: "inst-1", OwnerTenantID: "tenant", OwnerUserID: "user",
		TaskType: scheduler.TaskTypeReminder,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func desktopScheduleWakeupForTest(t *testing.T, taskID string, due time.Time) agentservice.Wakeup {
	t.Helper()
	payload, err := json.Marshal(map[string]interface{}{"task_id": taskID, "due_unix": due.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return agentservice.Wakeup{ID: "wake-test", Reason: desktopScheduleTimerWakeupReason, Payload: string(payload)}
}

func stubDesktopScheduleAdmission(t *testing.T) *[]time.Time {
	t.Helper()
	var mu sync.Mutex
	admitted := &[]time.Time{}
	prev := admitDesktopScheduleOccurrence
	admitDesktopScheduleOccurrence = func(_ context.Context, _ *agentservice.Service, _ *scheduler.ScheduledTask, _ agentservice.Commitment, due time.Time) error {
		mu.Lock()
		*admitted = append(*admitted, due)
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { admitDesktopScheduleOccurrence = prev })
	return admitted
}

// recentSlot picks the row's slot that fired delta ago: the spec minute is
// now-delta, so the occurrence is a valid in-window slot of the spec.
func recentSlotSpec(delta time.Duration) (hour, minute int, due time.Time) {
	at := time.Now().Add(-delta).Truncate(time.Minute)
	return at.Hour(), at.Minute(), time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, time.Local).UTC()
}

func waitingTimerCommitment(taskID string) agentservice.Commitment {
	return agentservice.Commitment{ID: agentservice.ScheduleCommitmentID(taskID), Status: agentservice.CommitmentStatusWaiting, WaitReason: agentservice.CommitmentWaitTimer}
}

func TestScheduleTimerWakeupAdmitsTheOccurrenceAndChains(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	hour, minute, due := recentSlotSpec(30 * time.Second)
	mgr := newDesktopScheduleWakeupTestManager(t)
	taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
	admitted := stubDesktopScheduleAdmission(t)

	err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due))
	if err != nil {
		t.Fatal(err)
	}
	if len(*admitted) != 1 || !(*admitted)[0].Equal(due) {
		t.Fatalf("admitted=%v want due=%s", *admitted, due)
	}
	got := mgr.Get(taskID)
	if got.RunCount != 1 || got.LastRunAt == nil || !got.LastRunAt.Equal(due) {
		t.Fatalf("bookkeeping=%+v", got)
	}
	if got.NextRunAt == nil || !got.NextRunAt.After(due) {
		t.Fatalf("next not advanced: %+v", got)
	}
}

func TestScheduleTimerWakeupDiscardsStalePausedClosedAndLateEdges(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	hour, minute, due := recentSlotSpec(30 * time.Second)
	mgr := newDesktopScheduleWakeupTestManager(t)
	taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
	admitted := stubDesktopScheduleAdmission(t)

	wake := desktopScheduleWakeupForTest(t, taskID, due)
	// Closed commitment consumes the edge.
	closed := agentservice.Commitment{ID: "c", Status: agentservice.CommitmentStatusClosed}
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, closed, wake); err != nil {
		t.Fatal(err)
	}
	// User pause consumes the edge.
	paused := agentservice.Commitment{ID: "c", Status: agentservice.CommitmentStatusWaiting, WaitReason: agentservice.CommitmentWaitUserPause}
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, paused, wake); err != nil {
		t.Fatal(err)
	}
	// A running series skips the slot.
	running := agentservice.Commitment{ID: "c", Status: agentservice.CommitmentStatusInProgress, ActiveRunID: "run-x"}
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, running, wake); err != nil {
		t.Fatal(err)
	}
	// Off-spec times are stale edges from before an edit.
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due.Add(17*time.Minute))); err != nil {
		t.Fatal(err)
	}
	// Missed slots are never caught up.
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due.AddDate(0, 0, -1))); err != nil {
		t.Fatal(err)
	}
	// A due older than the row's last fire is a leftover.
	if err := mgr.RecordFired(taskID, due); err != nil {
		t.Fatal(err)
	}
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due.AddDate(0, 0, -1).Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if len(*admitted) != 0 {
		t.Fatalf("discarded edges admitted: %v", *admitted)
	}
	if got := mgr.Get(taskID); got.RunCount != 1 {
		t.Fatalf("only the manual RecordFired may count: %+v", got)
	}
}

func TestScheduleTimerWakeupRetryAfterCrashDoesNotDoubleCount(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	hour, minute, due := recentSlotSpec(30 * time.Second)
	mgr := newDesktopScheduleWakeupTestManager(t)
	taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
	admitted := stubDesktopScheduleAdmission(t)

	c := waitingTimerCommitment(taskID)
	wake := desktopScheduleWakeupForTest(t, taskID, due)
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, c, wake); err != nil {
		t.Fatal(err)
	}
	// The process crashed before MarkWakeupFired; the reclaim refires the row.
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, c, wake); err != nil {
		t.Fatal(err)
	}
	// The admission seam runs twice — the dedup is the client message id's
	// job, enforced in the service layer — but the bookkeeping must not.
	if got := mgr.Get(taskID); got.RunCount != 1 {
		t.Fatalf("retry double counted: %+v", got)
	}
	if len(*admitted) != 2 {
		t.Fatalf("admission should retry idempotently, got %d", len(*admitted))
	}
}

func TestScheduleTimerWakeupDisabledClockConsumesEdges(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "false")
	hour, minute, due := recentSlotSpec(30 * time.Second)
	mgr := newDesktopScheduleWakeupTestManager(t)
	taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
	admitted := stubDesktopScheduleAdmission(t)
	err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due))
	if err != nil {
		t.Fatal(err)
	}
	if len(*admitted) != 0 {
		t.Fatal("rollback mode admitted an occurrence")
	}
}

func newDesktopScheduleWakeupTestService(t *testing.T) (*agentservice.Service, *agentservice.SQLiteStore) {
	t.Helper()
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, store
}

func pendingScheduleWakeupsForTest(t *testing.T, store *agentservice.SQLiteStore, commitmentID string) []agentservice.Wakeup {
	t.Helper()
	items, err := store.ClaimDueWakeups(context.Background(), "probe", time.Now().UTC().Add(72*time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []agentservice.Wakeup
	for _, item := range items {
		if item.CommitmentID == commitmentID && item.Reason == desktopScheduleTimerWakeupReason {
			out = append(out, item)
		}
	}
	return out
}

// A skipped occurrence must never end the series: both the overlap skip and
// the missed-slot skip consume the durable edge, so they also have to plan
// the next future slot themselves. Otherwise the timetable silently stops
// until a restart or an edit happens to re-arm it.
func TestScheduleTimerWakeupSkipsChainTheNextOccurrence(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")

	t.Run("series still running", func(t *testing.T) {
		svc, store := newDesktopScheduleWakeupTestService(t)
		mgr := newDesktopScheduleWakeupTestManager(t)
		hour, minute, due := recentSlotSpec(30 * time.Second)
		taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
		admitted := stubDesktopScheduleAdmission(t)
		commitmentID := agentservice.ScheduleCommitmentID(taskID)

		running := agentservice.Commitment{ID: commitmentID, Status: agentservice.CommitmentStatusInProgress, ActiveRunID: "run-x"}
		if err := handleDesktopScheduleTimerWakeup(context.Background(), svc, mgr, running, desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
			t.Fatal(err)
		}
		if len(*admitted) != 0 {
			t.Fatalf("overlap skip admitted: %v", *admitted)
		}
		if got := mgr.Get(taskID); got.RunCount != 0 {
			t.Fatalf("overlap skip counted a fire: %+v", got)
		}
		planned := pendingScheduleWakeupsForTest(t, store, commitmentID)
		if len(planned) != 1 {
			t.Fatalf("overlap skip planned %d wakeups, want exactly 1 chained", len(planned))
		}
		if !planned[0].WakeAt.After(time.Now()) {
			t.Fatalf("chained wakeup is not a future slot: %+v", planned[0])
		}
	})

	t.Run("missed slot beyond lateness", func(t *testing.T) {
		svc, store := newDesktopScheduleWakeupTestService(t)
		mgr := newDesktopScheduleWakeupTestManager(t)
		hour, minute, due := recentSlotSpec(10 * time.Minute)
		taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
		admitted := stubDesktopScheduleAdmission(t)
		commitmentID := agentservice.ScheduleCommitmentID(taskID)

		if err := handleDesktopScheduleTimerWakeup(context.Background(), svc, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
			t.Fatal(err)
		}
		if len(*admitted) != 0 {
			t.Fatalf("missed slot admitted: %v", *admitted)
		}
		if got := mgr.Get(taskID); got.RunCount != 0 {
			t.Fatalf("missed slot counted a fire: %+v", got)
		}
		planned := pendingScheduleWakeupsForTest(t, store, commitmentID)
		if len(planned) != 1 {
			t.Fatalf("missed slot planned %d wakeups, want exactly 1 chained", len(planned))
		}
		if !planned[0].WakeAt.After(due) {
			t.Fatalf("chained wakeup does not advance past the missed slot: %+v", planned[0])
		}
	})
}

func TestDesktopScheduleWakeupEligibleNeverFiresBotTimers(t *testing.T) {
	botRow := &scheduler.ScheduledTask{DesktopBotID: "bot-1", Name: "早报", Action: "生成早报"}
	longjobRow := &scheduler.ScheduledTask{DesktopBotID: "bot-1", Name: desktopLongJobTaskPrefix + "job-1", Action: "watch"}
	plainRow := &scheduler.ScheduledTask{Name: "mail", Action: "读邮件"}

	for _, enabled := range []bool{true, false} {
		eligible := desktopScheduleWakeupEligible(enabled)
		if eligible(botRow) {
			t.Fatalf("enabled=%v: wakeup-driven bot row must never fire from the manager", enabled)
		}
		if !eligible(longjobRow) {
			t.Fatalf("enabled=%v: long-job watch rows stay on the manager clock", enabled)
		}
	}
	if !desktopScheduleWakeupEligible(true)(plainRow) {
		t.Fatal("general scheduler on: plain rows fire")
	}
	if desktopScheduleWakeupEligible(false)(plainRow) {
		t.Fatal("general scheduler off: plain rows stay idle")
	}
}

func TestDesktopScheduleWakeupDrivenRowExcludesLongJobWatches(t *testing.T) {
	if !desktopScheduleWakeupDrivenRow(&scheduler.ScheduledTask{DesktopBotID: "bot-1", Name: "x", Action: "a"}) {
		t.Fatal("plain desktop-bot timer must be wakeup-driven")
	}
	longjob := scheduler.ScheduledTask{DesktopBotID: "bot-1", Name: desktopLongJobTaskPrefix + "j", Action: "a"}
	if desktopScheduleWakeupDrivenRow(&longjob) {
		t.Fatal("long-job watch row must not be wakeup-driven")
	}
	if desktopScheduleWakeupDrivenRow(&scheduler.ScheduledTask{Name: "x", Action: "a"}) {
		t.Fatal("row without a bot id must not be wakeup-driven")
	}
	// A nil service never panics the planning path.
	ensureDesktopScheduleWakeup(nil, scheduler.ScheduledTask{DesktopBotID: "bot-1", Name: "x", Action: "a", Status: "active"})
}

func TestSyncDesktopScheduleCommitmentPlansTheWakeupClock(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	mgr := newDesktopScheduleWakeupTestManager(t)
	prevSvc := desktopScheduleService
	desktopScheduleService = svc
	t.Cleanup(func() { desktopScheduleService = prevSvc })
	svc.CommitmentControlHandler = desktopScheduleCommitmentControl(mgr)

	taskID, err := mgr.Add(scheduler.ScheduledTask{
		Name: "timer", Action: "每小时巡检", DesktopBotID: "bot_1", DesktopBotOwner: "alice", InstanceID: "inst_1",
		OwnerTenantID: "tenant-a", OwnerUserID: "alice", Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1,
		TaskType: scheduler.TaskTypeReminder, Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	task := mgr.Get(taskID)
	syncDesktopScheduleCommitmentTask(svc, *task)
	commitmentID := agentservice.ScheduleCommitmentID(taskID)
	ctx := context.Background()
	if !store.HasPendingWakeupForCommitment(ctx, commitmentID, desktopScheduleTimerWakeupReason) {
		t.Fatal("arming the projection did not plan an occurrence wakeup")
	}
	// User pause halts the clock row; resume re-plans through the same path.
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "alice"}
	if _, err := svc.PauseCommitment(ctx, p, commitmentID, "user_pause", 0); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Get(taskID); got == nil || got.Status != "paused" {
		t.Fatalf("paused task=%+v", got)
	}
	if _, err := svc.ResumeCommitment(ctx, p, commitmentID); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Get(taskID); got == nil || got.Status != "active" {
		t.Fatalf("resumed task=%+v", got)
	}
	if !store.HasPendingWakeupForCommitment(ctx, commitmentID, desktopScheduleTimerWakeupReason) {
		t.Fatal("resume did not re-plan the occurrence wakeup")
	}
	// Re-planning is idempotent across the whole lifecycle: arm, a repeated
	// sync, pause and resume all converge on exactly one pending occurrence.
	syncDesktopScheduleCommitmentTask(svc, *mgr.Get(taskID))
	items, err := store.ClaimDueWakeups(ctx, "probe", time.Now().UTC().Add(48*time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, item := range items {
		if item.CommitmentID == commitmentID && item.Reason == desktopScheduleTimerWakeupReason {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("planned wakeups=%d want exactly 1", count)
	}
}

func TestDeleteDesktopBotScheduleClosesTheSeriesCommitment(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	mgr := newDesktopScheduleWakeupTestManager(t)
	prevSvc := desktopScheduleService
	desktopScheduleService = svc
	t.Cleanup(func() { desktopScheduleService = prevSvc })

	taskID, err := mgr.Add(scheduler.ScheduledTask{
		Name: "timer", Action: "每小时巡检", DesktopBotID: "bot_1", DesktopBotOwner: "alice", InstanceID: "inst_1",
		OwnerTenantID: "tenant-a", OwnerUserID: "alice", Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1,
		TaskType: scheduler.TaskTypeReminder, Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	syncDesktopScheduleCommitmentTask(svc, *mgr.Get(taskID))
	ctx := context.Background()
	commitmentID := agentservice.ScheduleCommitmentID(taskID)
	if c, err := svc.GetCommitment(ctx, commitmentID); err != nil || c.Status != agentservice.CommitmentStatusWaiting {
		t.Fatalf("pre-delete commitment=%+v err=%v", c, err)
	}
	if err := deleteDesktopBotSchedule(mgr, "inst_1", "bot_1", "alice", taskID); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Get(taskID); got != nil {
		t.Fatalf("row survived delete: %+v", got)
	}
	c, err := svc.GetCommitment(ctx, commitmentID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != agentservice.CommitmentStatusClosed {
		t.Fatalf("delete left the series commitment open: %+v", c)
	}
}

func TestDeleteDesktopBotScheduleWithoutServiceStillDeletes(t *testing.T) {
	mgr := newDesktopScheduleWakeupTestManager(t)
	prevSvc := desktopScheduleService
	desktopScheduleService = nil
	t.Cleanup(func() { desktopScheduleService = prevSvc })
	taskID, err := mgr.Add(scheduler.ScheduledTask{
		Name: "timer", Action: "巡检", DesktopBotID: "bot_1", DesktopBotOwner: "alice", InstanceID: "inst_1",
		OwnerTenantID: "tenant-a", OwnerUserID: "alice", Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1,
		TaskType: scheduler.TaskTypeReminder, Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	// With no service database there is no commitment to close; the row delete
	// must not be blocked by the ordering rule.
	if err := deleteDesktopBotSchedule(mgr, "inst_1", "bot_1", "alice", taskID); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Get(taskID); got != nil {
		t.Fatalf("row survived delete: %+v", got)
	}
}

func TestScheduleTimerWakeupSelfHealsRestartManualReview(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")

	t.Run("restart blocker self-heals and fires", func(t *testing.T) {
		svc, _ := newDesktopScheduleWakeupTestService(t)
		mgr := newDesktopScheduleWakeupTestManager(t)
		hour, minute, due := recentSlotSpec(30 * time.Second)
		taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
		admitted := stubDesktopScheduleAdmission(t)
		commitmentID := agentservice.ScheduleCommitmentID(taskID)

		stuck := agentservice.Commitment{
			ID:         commitmentID,
			Status:     agentservice.CommitmentStatusWaiting,
			WaitReason: agentservice.CommitmentWaitManualReview,
			Blocker:    "interrupted by restart",
		}
		if err := handleDesktopScheduleTimerWakeup(context.Background(), svc, mgr, stuck, desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
			t.Fatal(err)
		}
		if len(*admitted) != 1 {
			t.Fatalf("expected restart manual_review schedule to self-heal and fire, admitted=%v", *admitted)
		}
	})

	t.Run("non-restart manual_review still skips", func(t *testing.T) {
		svc, _ := newDesktopScheduleWakeupTestService(t)
		mgr := newDesktopScheduleWakeupTestManager(t)
		hour, minute, due := recentSlotSpec(30 * time.Second)
		taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
		admitted := stubDesktopScheduleAdmission(t)
		commitmentID := agentservice.ScheduleCommitmentID(taskID)

		realReview := agentservice.Commitment{
			ID:         commitmentID,
			Status:     agentservice.CommitmentStatusWaiting,
			WaitReason: agentservice.CommitmentWaitManualReview,
			Blocker:    "awaiting human approval",
		}
		if err := handleDesktopScheduleTimerWakeup(context.Background(), svc, mgr, realReview, desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
			t.Fatal(err)
		}
		if len(*admitted) != 0 {
			t.Fatalf("expected genuine manual_review schedule to stay skipped, admitted=%v", *admitted)
		}
	})
}

func TestDesktopScheduleTimerWakeupRetiresOrphanedInstance(t *testing.T) {
	svc, db := newDesktopScheduleWakeupTestService(t)
	mgr := newDesktopScheduleWakeupTestManager(t)
	hour, minute, due := recentSlotSpec(30 * time.Second)
	taskID := addDesktopWakeupTestRow(t, mgr, hour, minute)
	commitmentID := agentservice.ScheduleCommitmentID(taskID)

	if _, err := svc.EnsureScheduleCommitment(context.Background(), scheduleCommitmentInputForTask(*mgr.Get(taskID))); err != nil {
		t.Fatalf("EnsureScheduleCommitment: %v", err)
	}

	orig := admitDesktopScheduleOccurrence
	admitDesktopScheduleOccurrence = func(context.Context, *agentservice.Service, *scheduler.ScheduledTask, agentservice.Commitment, time.Time) error {
		return fmt.Errorf("admit scheduled bot message: %w", agentservice.ErrInstanceNotFound)
	}
	t.Cleanup(func() { admitDesktopScheduleOccurrence = orig })

	c, err := db.GetCommitment(context.Background(), commitmentID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if err := handleDesktopScheduleTimerWakeup(context.Background(), svc, mgr, c, desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
		t.Fatalf("expected orphaned wakeup to be consumed cleanly, got err=%v", err)
	}
	if got := mgr.Get(taskID); got != nil {
		t.Fatalf("expected orphaned scheduler row to be deleted, still got %+v", got)
	}
	updated, err := db.GetCommitment(context.Background(), commitmentID)
	if err != nil {
		t.Fatalf("GetCommitment after retire: %v", err)
	}
	if updated.Status != agentservice.CommitmentStatusClosed {
		t.Fatalf("expected orphaned commitment status=closed, got %q", updated.Status)
	}
}
