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
	// Simulate an interrupted restart blocker left on the row.
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,blocker=?,next_action=?,last_progress_at=0 WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitWorkerOffline, "interrupted: service restarted while the run was in progress", "waiting for the worker to come back", c.ID); err != nil {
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
		if !svc.ensureManualReviewRecovery(ctx, store, c, 0) {
			t.Fatalf("expected transient manual-review retry attempt %d to be scheduled", attempt)
		}
		if _, err := store.db.Exec(`UPDATE wakeups SET status='fired' WHERE commitment_id=?`, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if svc.ensureManualReviewRecovery(ctx, store, c, 0) {
		t.Fatalf("expected transient manual-review retry to stop after %d attempts", commitmentTransientManualMaxRetries)
	}
}
