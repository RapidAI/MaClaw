package agentservice

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// A wait reason names one thing the duty waits for, so every reason has
// its own line. The mapping used to be covered by the reason one test
// happened to hit, so a new reason could fall through to the
// creation-time placeholder without anything failing.
func TestCommitmentNextActionNamesEveryWaitReason(t *testing.T) {
	want := map[string]string{
		CommitmentWaitUserInput:     "waiting for your answer",
		CommitmentWaitManualReview:  "waiting for manual review",
		CommitmentWaitUserPause:     "paused by you",
		CommitmentWaitExternalJob:   "waiting for the external job",
		CommitmentWaitTimer:         "waiting for the next scheduled timer",
		CommitmentWaitResource:      "waiting for execution resource",
		CommitmentWaitWorkerOffline: "waiting for the worker to come back",
	}
	seen := map[string]string{}
	for wait, line := range want {
		got := commitmentNextActionForProjection(CommitmentStatusWaiting, wait)
		if got != line {
			t.Fatalf("waiting/%s next action = %q, want %q", wait, got, line)
		}
		if other, dup := seen[got]; dup {
			t.Fatalf("waiting/%s and waiting/%s share the line %q", other, wait, got)
		}
		seen[got] = wait
	}
	// A duty that waits on nothing keeps the placeholder: for it the
	// placeholder is the honest line.
	if got := commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitNone); got != commitmentNextActionAwaitingExecution {
		t.Fatalf("waiting/none next action = %q", got)
	}
	// The other statuses keep their own lines.
	for status, line := range map[string]string{
		CommitmentStatusCompleted:  "",
		CommitmentStatusClosed:     "",
		CommitmentStatusInProgress: "running",
		CommitmentStatusVerifying:  "verifying the result",
	} {
		if got := commitmentNextActionForProjection(status, CommitmentWaitUserInput); got != line {
			t.Fatalf("%s next action = %q, want %q", status, got, line)
		}
	}
}

// The wait reasons are declared as constants. One that nobody added a line
// for would keep the creation-time placeholder, so the declarations in the
// package are read and every one of them is checked.
func TestCommitmentNextActionCoversEveryDeclaredWaitReason(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range waitReasonConstPattern.FindAllStringSubmatch(string(data), -1) {
			declared[m[2]] = "CommitmentWait" + m[1]
		}
	}
	if len(declared) == 0 {
		t.Fatal("no wait reason constant was found in the package")
	}
	for value, name := range declared {
		if value == CommitmentWaitNone {
			continue
		}
		got := commitmentNextActionForProjection(CommitmentStatusWaiting, value)
		if got == commitmentNextActionAwaitingExecution || strings.TrimSpace(got) == "" {
			t.Fatalf("%s (%s) has no next action line: %q", name, value, got)
		}
	}
}

var waitReasonConstPattern = regexp.MustCompile("CommitmentWait([A-Za-z0-9_]*)[ \t]*=[ \t]*\"([a-z_]+)\"")

// A row written before the projection existed kept the creation-time
// placeholder. The repair gives it the line its own wait reason names and
// leaves every other row alone.
func TestRepairStaleNextActionFixesParkedRowsOnly(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	parked, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-repair-parked"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,next_action=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, commitmentNextActionAwaitingExecution, parked.ID); err != nil {
		t.Fatal(err)
	}
	// A duty that waits on nothing keeps the placeholder: for it that line
	// is the projection.
	idle, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-repair-idle"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,next_action=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitNone, commitmentNextActionAwaitingExecution, idle.ID); err != nil {
		t.Fatal(err)
	}
	// A duty that has not started yet is not parked, so its line stays.
	fresh, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-repair-fresh"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}

	var updatedAt int64
	if err := store.db.QueryRowContext(ctx, `SELECT updated_at FROM commitments WHERE id=?`, parked.ID).Scan(&updatedAt); err != nil {
		t.Fatal(err)
	}

	n, err := store.RepairStaleNextAction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("repaired=%d want 1", n)
	}
	got, err := store.GetCommitment(ctx, parked.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NextAction != "waiting for your answer" {
		t.Fatalf("next action = %q", got.NextAction)
	}
	// The repair changes what the row says, not when it was last worked on.
	var after int64
	if err := store.db.QueryRowContext(ctx, `SELECT updated_at FROM commitments WHERE id=?`, parked.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != updatedAt {
		t.Fatalf("the repair moved updated_at: %d -> %d", updatedAt, after)
	}
	// The other two rows are untouched.
	if idleGot, err := store.GetCommitment(ctx, idle.ID); err != nil || idleGot.NextAction != commitmentNextActionAwaitingExecution {
		t.Fatalf("idle row = %#v err=%v", idleGot, err)
	}
	if freshGot, err := store.GetCommitment(ctx, fresh.ID); err != nil || freshGot.NextAction != commitmentNextActionAwaitingExecution {
		t.Fatalf("fresh row = %#v err=%v", freshGot, err)
	}
	// Running it again repairs nothing.
	if n, err := store.RepairStaleNextAction(ctx); err != nil || n != 0 {
		t.Fatalf("second repair n=%d err=%v", n, err)
	}
}
