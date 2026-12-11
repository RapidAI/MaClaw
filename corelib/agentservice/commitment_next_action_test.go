package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A duty parked on a person has to say what it waits for. The placeholder
// written when the duty was created ("awaiting execution") used to survive
// into the row, so the task list showed 等待回复 next to "awaiting execution" —
// two lines that contradict each other about the same duty.
func TestCommitmentNextActionNamesTheWaitItIsIn(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-next-action"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if c.NextAction != "awaiting execution" {
		t.Fatalf("fresh duty next action = %q", c.NextAction)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-1", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusPaused), string(TaskOutcomeAwaitingUser), "asked the person"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("state = %s/%s", got.Status, got.WaitReason)
	}
	if got.NextAction != "waiting for your answer" {
		t.Fatalf("next action = %q", got.NextAction)
	}

	// A duty that finished says nothing about a next step: the row must not
	// keep the line of the wait it just left.
	c2, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-next-action-done"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch2, err := store.BeginExecution(ctx, c2.ID, "run-2", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := store.ActiveLeaseForRun(ctx, "run-2")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease2.LeaseID, epoch2, string(RunStatusSucceeded), string(TaskOutcomeDone), "done"); err != nil {
		t.Fatal(err)
	}
	got2, err := store.GetCommitment(ctx, c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != CommitmentStatusCompleted || got2.NextAction != "" {
		t.Fatalf("finished duty = %s next action %q", got2.Status, got2.NextAction)
	}
}

// The recovery projection writes the same line: a run that was interrupted and
// is projected later must not land on the creation-time placeholder either.
func TestRecoveredRunOutcomeNamesTheWaitItIsIn(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-recovered-next-action"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if err := store.ProjectRecoveredRunOutcome(ctx, c.ID, 0, string(RunStatusPaused), string(TaskOutcomeAwaitingUser), "recovered"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WaitReason != CommitmentWaitUserInput || got.NextAction != "waiting for your answer" {
		t.Fatalf("recovered duty = %s/%s next action %q", got.Status, got.WaitReason, got.NextAction)
	}
}
