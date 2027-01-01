package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestBeginExecutionAndCheckpointMaintainProgressAndClearStaleBlocker(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-progress-continuity"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	// Simulate an interrupted restart blocker and stale open_question left on the row.
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,blocker=?,open_question=?,next_action=?,last_progress_at=0 WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitWorkerOffline, "interrupted: service restarted while the run was in progress", "模型服务凭证暂时失效，恢复后会自动继续。", "waiting for the worker to come back", c.ID); err != nil {
		t.Fatal(err)
	}

	epoch, err := store.BeginExecution(ctx, c.ID, "run_resumed_1", "maclawsrv", "worker-1", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	afterStart, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterStart.Blocker != "" {
		t.Fatalf("expected BeginExecution to clear stale blocker, got %q", afterStart.Blocker)
	}
	if afterStart.OpenQuestion != "" {
		t.Fatalf("expected BeginExecution to clear stale open_question, got %q", afterStart.OpenQuestion)
	}
	if afterStart.NextAction != "running" {
		t.Fatalf("expected BeginExecution next_action=running, got %q", afterStart.NextAction)
	}
	if afterStart.LastProgressAt.IsZero() {
		t.Fatalf("expected BeginExecution to stamp last_progress_at")
	}

	// Save a checkpoint and verify last_progress_at updates without polluting
	// user-facing progress_summary with internal checkpoint diagnostics.
	if err := store.SaveCheckpoint(ctx, CommitmentCheckpoint{
		CommitmentID:   c.ID,
		ExecutionEpoch: epoch,
		SpecVersion:    1,
		WhereWeAre:     "run paused while waiting for user input",
	}); err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	afterCP, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterCP.ProgressSummary != "" {
		t.Fatalf("expected SaveCheckpoint not to pollute progress_summary, got %q", afterCP.ProgressSummary)
	}
	if afterCP.LastProgressAt.Before(afterStart.LastProgressAt) {
		t.Fatalf("expected last_progress_at non-decreasing across checkpoints")
	}
}

func TestTransientManualReviewBlockerRetriesWithBoundedBackoff(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	svc := &Service{store: store}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-transient-retry"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	// Even if an earlier recovery_started event exists (e.g. from a prior
	// service restart), a transient 429 rate-limit blocker must still schedule
	// up to commitmentTransientManualMaxRetries bounded retries.
	if err := store.AppendCommitmentEvent(ctx, c.ID, "recovery_started", "maclawsrv", `{"kind":"open_recovery"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,open_question='',blocker=? WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitManualReview, "llm call failed: status=429 rate_limit exceeded", c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}

	for attempt := 1; attempt <= commitmentTransientManualMaxRetries; attempt++ {
		before := time.Now().UTC()
		if !svc.ensureManualReviewRecovery(ctx, store, c, 0) {
			t.Fatalf("expected transient manual-review retry attempt %d to be scheduled", attempt)
		}
		if attempt == 1 {
			var wakeAtUnix int64
			if err := store.db.QueryRow(`SELECT wake_at FROM wakeups WHERE commitment_id=? AND status='pending' ORDER BY created_at DESC LIMIT 1`, c.ID).Scan(&wakeAtUnix); err != nil {
				t.Fatalf("query first retry wakeup: %v", err)
			}
			if time.Unix(wakeAtUnix, 0).Sub(before) < 90*time.Second {
				t.Fatalf("expected first non-restart transient retry to apply 2m cooldown, got wake_at=%v (before=%v)", time.Unix(wakeAtUnix, 0), before)
			}
		}
		if _, err := store.db.Exec(`UPDATE wakeups SET status='fired' WHERE commitment_id=?`, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if svc.ensureManualReviewRecovery(ctx, store, c, 0) {
		t.Fatalf("expected transient manual-review retry to stop after %d attempts", commitmentTransientManualMaxRetries)
	}
}

func TestReconcileLeasesSettlesExpiredScheduleCommitmentToWaitingTimer(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().UTC()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-sched-expired-lease"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	schedID := "commitment_schedule_test_expired_lease"
	if _, err := store.db.Exec(`UPDATE commitments SET id=?,title='maclaw-pr-review',status=?,wait_reason=?,execution_health=?,active_run_id='run_stale_1',next_action='running',execution_epoch=1,updated_at=? WHERE id=?`,
		schedID, CommitmentStatusInProgress, CommitmentWaitNone, CommitmentHealthHealthy, now.Add(-10*time.Minute).Unix(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO worker_leases(lease_id,commitment_id,run_id,execution_epoch,worker_type,worker_id,heartbeat_at,expires_at,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"lease_stale_1", schedID, "run_stale_1", 1, "maclawsrv", "w1", now.Add(-5*time.Minute).Unix(), now.Add(-1*time.Minute).Unix(), "active", now.Add(-5*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, schedID, schedID+":schedule:next", "schedule_timer", `{}`, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.ReconcileCommitmentLeasesPeriodic(ctx, now); err != nil {
		t.Fatalf("ReconcileCommitmentLeasesPeriodic: %v", err)
	}
	got, err := store.GetCommitment(ctx, schedID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitTimer || got.ExecutionHealth != CommitmentHealthHealthy || got.ActiveRunID != "" {
		t.Fatalf("expected expired schedule commitment to settle back to waiting/timer/healthy, got status=%q wait=%q health=%q active_run=%q", got.Status, got.WaitReason, got.ExecutionHealth, got.ActiveRunID)
	}
}
