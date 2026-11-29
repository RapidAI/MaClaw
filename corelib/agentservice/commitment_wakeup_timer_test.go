package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureWakeupNeverRevivesAFiredRow(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := ScheduleCommitmentProjectionInput{TaskID: "task-ensure", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "t", Request: "r", NextWakeAt: time.Now().UTC().Add(time.Hour)}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	fireKey := c.ID + ":schedule:task-ensure:1"
	w, inserted, err := store.EnsureWakeup(ctx, c.ID, fireKey, "schedule_timer", `{"task_id":"task-ensure"}`, due)
	if err != nil || !inserted || w.ID == "" {
		t.Fatalf("first ensure inserted=%v err=%v", inserted, err)
	}
	// The same occurrence re-planned is a no-op.
	_, inserted, err = store.EnsureWakeup(ctx, c.ID, fireKey, "schedule_timer", `{"task_id":"task-ensure"}`, due)
	if err != nil || inserted {
		t.Fatalf("second ensure inserted=%v err=%v", inserted, err)
	}
	// Even after the row fired, re-planning must not reopen the occurrence.
	claimAt := time.Now().UTC().Add(2 * time.Hour)
	claimed, err := store.ClaimDueWakeups(ctx, "worker", claimAt, 10)
	if err != nil {
		t.Fatal(err)
	}
	claimedThis := false
	for _, item := range claimed {
		if item.ID == w.ID {
			claimedThis = true
		}
	}
	if !claimedThis {
		t.Fatalf("row not claimed: %#v", claimed)
	}
	_ = claimAt
	if err := store.MarkWakeupFired(ctx, w.ID, "worker"); err != nil {
		t.Fatal(err)
	}
	_, inserted, err = store.EnsureWakeup(ctx, c.ID, fireKey, "schedule_timer", `{"task_id":"task-ensure"}`, due)
	if err != nil || inserted {
		t.Fatalf("fired ensure inserted=%v err=%v", inserted, err)
	}
	items, err := store.ClaimDueWakeups(ctx, "worker", time.Now().UTC().Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.FireKey == fireKey {
			t.Fatalf("fired occurrence reclaimed: %#v", item)
		}
	}
}

func TestWakePendingCommitmentWakeupsLeavesCalendarTimersAlone(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := ScheduleCommitmentProjectionInput{TaskID: "task-pull", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "t", Request: "r", NextWakeAt: time.Now().UTC().Add(time.Hour)}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(45 * time.Minute).Truncate(time.Second)
	if _, _, err := store.EnsureWakeup(ctx, c.ID, c.ID+":schedule:task-pull:1", "schedule_timer", `{}`, future); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":longjob:j1:1", "external_job", `{}`, future); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.WakePendingCommitmentWakeups(ctx, c.ID, now); err != nil {
		t.Fatal(err)
	}
	// The calendar row keeps its wall-clock slot; the recovery row is pulled.
	items, err := store.ClaimDueWakeups(ctx, "worker", now, 10)
	if err != nil {
		t.Fatal(err)
	}
	var timerPulled, jobPulled bool
	for _, item := range items {
		switch item.Reason {
		case "schedule_timer":
			timerPulled = true
		case "external_job":
			jobPulled = true
		}
	}
	if timerPulled {
		t.Fatal("calendar timer pulled to now: would fire ahead of its slot")
	}
	if !jobPulled {
		t.Fatal("recovery wakeup not pulled to now")
	}
}

func TestHasPendingWakeupForCommitment(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := ScheduleCommitmentProjectionInput{TaskID: "task-pending", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "t", Request: "r", NextWakeAt: time.Now().UTC().Add(time.Hour)}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if store.HasPendingWakeupForCommitment(ctx, c.ID, "schedule_timer") {
		t.Fatal("no row yet")
	}
	w, _, err := store.EnsureWakeup(ctx, c.ID, c.ID+":schedule:x:1", "schedule_timer", `{}`, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !store.HasPendingWakeupForCommitment(ctx, c.ID, "schedule_timer") {
		t.Fatal("pending row not seen")
	}
	if _, err := store.ClaimDueWakeups(ctx, "worker", time.Now().UTC().Add(2*time.Hour), 10); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkWakeupFired(ctx, w.ID, "worker"); err != nil {
		t.Fatal(err)
	}
	if store.HasPendingWakeupForCommitment(ctx, c.ID, "schedule_timer") {
		t.Fatal("fired row still counts as pending")
	}
}

func TestPausedScheduleTimerWakeupReachesTheHostHandler(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newCommitmentControlPlaneTestService(t)
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-timer-pause", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "早报", Request: "每天早报"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PauseCommitment(ctx, p, c.ID, "暂停", 0); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	wake, _, err := store.EnsureWakeup(ctx, c.ID, c.ID+":schedule:t:1", "schedule_timer", `{}`, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	handlerCalled := make(chan struct{}, 1)
	svc.CommitmentWakeupHandler = func(context.Context, Commitment, Wakeup) error {
		handlerCalled <- struct{}{}
		return nil
	}
	// Unlike recovery/external wakeups, a calendar timer wakeup must reach the
	// host even while paused: the host consumes it as a no-op so the missed
	// slot never retries, and resume re-plans the next future slot.
	if err := svc.handleCommitmentWakeup(ctx, store, got, wake); err != nil {
		t.Fatalf("schedule_timer wakeup err=%v", err)
	}
	select {
	case <-handlerCalled:
	default:
		t.Fatal("paused schedule_timer wakeup never reached its host handler")
	}
}
