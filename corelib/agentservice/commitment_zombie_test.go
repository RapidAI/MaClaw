package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newCommitmentZombieService(t *testing.T) (*Service, *SQLiteStore) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc, store
}

func zombieTestRun(c Commitment, runID string) Run {
	return Run{
		ID:         runID,
		TenantID:   c.TenantID,
		UserID:     c.UserID,
		SessionID:  c.SessionID,
		InstanceID: "instance",
		Status:     RunStatusSucceeded,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeDone},
	}
}

// A run that finished after its execution lease lapsed must still land the
// terminal projection. Without it the commitment stays open forever: its row
// never leaves the bot's task list and the forward-path scan re-runs work that
// already completed.
func TestFinishedRunProjectsCommitmentAfterLeaseExpired(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-finished-after-lease-expiry"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-finished", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	// The executor outlived its lease: the lease expired before the run ended.
	if _, err := store.db.Exec(`UPDATE worker_leases SET status='expired' WHERE commitment_id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	run := zombieTestRun(c, "run-finished")
	svc.finishCommitmentForRun(&run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted {
		t.Fatalf("commitment=%#v", got)
	}
	items, err := store.ListCommitmentsMissingForwardPath(ctx, time.Now().UTC(), 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == c.ID {
			t.Fatalf("completed commitment still reported as missing forward path: %#v", item)
		}
	}
}

// A stale receipt must not close a duty another attempt already owns.
func TestStaleFinishLeavesTakenOverDutyToItsNewOwner(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-taken-over-duty"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-old", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-new", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	run := zombieTestRun(c, "run-old")
	svc.finishCommitmentForRun(&run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == CommitmentStatusCompleted || got.Status == CommitmentStatusClosed {
		t.Fatalf("stale receipt closed a duty another attempt owns: %#v", got)
	}
	if got.ExecutionEpoch != 2 {
		t.Fatalf("commitment=%#v", got)
	}
}

// The same fence applies when the old lease is expired rather than taken
// over: the commitment already moved to a newer epoch, so the expired lease
// must not be reopened to project the stale outcome.
func TestExpiredLeaseDoesNotProjectOverTakenOverDuty(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-expired-then-taken-over"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-old", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE worker_leases SET status='expired' WHERE commitment_id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-new", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	run := zombieTestRun(c, "run-old")
	svc.finishCommitmentForRun(&run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == CommitmentStatusCompleted || got.Status == CommitmentStatusClosed {
		t.Fatalf("expired lease of an older attempt closed a taken-over duty: %#v", got)
	}
}

// A wakeup that is due but was never claimed is not a forward edge. The
// periodic scan has to re-arm the edge instead of leaving the row behind.
func TestForwardPathRecoveryRearmsDeadWakeupEdge(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	dead, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-dead-wakeup"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, dead.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, dead.ID, dead.ID+":dead", "external_job", `{}`, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	live, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-live-wakeup"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, live.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, live.ID, live.ID+":live", "external_job", `{}`, time.Now().UTC().Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}

	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 1 {
		t.Fatalf("actions=%d", actions)
	}
	var deadEdges int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND status='pending' AND wake_at>=?`, dead.ID, time.Now().UTC().Add(-time.Minute).Unix()).Scan(&deadEdges); err != nil {
		t.Fatal(err)
	}
	if deadEdges < 1 {
		t.Fatalf("dead wakeup edge was not re-armed: edges=%d", deadEdges)
	}
	var liveEdges int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE commitment_id=?`, live.ID).Scan(&liveEdges); err != nil {
		t.Fatal(err)
	}
	if liveEdges != 1 {
		t.Fatalf("live wakeup edge was re-armed: edges=%d", liveEdges)
	}
}

// An external job that left no forward edge behind must not keep its row in
// the bot's task list forever: the bounded wait closes it and tells the
// person once.
func TestExpiredExternalJobCommitmentIsClosedAndNotified(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-expired-external-job"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, c.ID); err != nil {
		t.Fatal(err)
	}
	watched, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-watched-external-job"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, watched.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, watched.ID, watched.ID+":live", "external_job", `{}`, time.Now().UTC().Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}

	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 1 {
		t.Fatalf("actions=%d", actions)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "expired_waiting" {
		t.Fatalf("commitment=%#v", got)
	}
	var notices int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM notification_outbox WHERE commitment_id=? AND kind='closed'`, c.ID).Scan(&notices); err != nil {
		t.Fatal(err)
	}
	if notices != 1 {
		t.Fatalf("notices=%d", notices)
	}
	watchedGot, err := store.GetCommitment(ctx, watched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if watchedGot.Status != CommitmentStatusWaiting {
		t.Fatalf("watched external job was closed: %#v", watchedGot)
	}
}

// A duty that was already closed must not be resurrected by a late receipt.
// The expired-lease reopen exists to finish a duty that is still open; on a
// closed duty it would put the row back into the bot's task list after the
// person was already told that it was closed.
func TestClosedDutyIsNotResurrectedByALateReceipt(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-closed-then-late"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-late", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	// The executor outlived its lease.
	if _, err := store.db.Exec(`UPDATE worker_leases SET status='expired' WHERE commitment_id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	// The duty was closed while the receipt was still on its way.
	if err := svc.CloseCommitmentUnrecoverable(ctx, c.ID, "the external boundary is gone"); err != nil {
		t.Fatal(err)
	}
	run := zombieTestRun(c, "run-late")
	run.Metadata = map[string]string{TaskOutcomeKey: TaskOutcomeRunning}
	svc.finishCommitmentForRun(&run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed {
		t.Fatalf("a closed duty was resurrected: %#v", got)
	}
}

// The recovery scan's own edge is not evidence that someone will report: the
// scan re-arms it for every duty it sees. Counting it made the bounded wait
// for an external job unreachable, and the row stayed in the bot's task list
// exactly as long as the scan kept running.
func TestExpiredExternalJobCommitmentIsClosedDespiteTheRecoveryScanEdge(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	dead, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-external-job-scan-edge"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, dead.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, dead.ID, dead.ID+":external-job-scan", "external_job", `{"recovery_scan":true}`, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A job watch that was refreshed recently is still alive: the duty waits.
	watched, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-external-job-live-watch"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, watched.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, watched.ID, watched.ID+":longjob:job_alive:1", "external_job", `{}`, time.Now().UTC().Add(6*time.Hour)); err != nil {
		t.Fatal(err)
	}

	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 1 {
		t.Fatalf("actions=%d", actions)
	}
	got, err := store.GetCommitment(ctx, dead.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "expired_waiting" {
		t.Fatalf("the external job duty stayed open: %#v", got)
	}
	watchedGot, err := store.GetCommitment(ctx, watched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if watchedGot.Status != CommitmentStatusWaiting {
		t.Fatalf("a duty with a live job watch was closed: %#v", watchedGot)
	}
}

// A job watch that was refreshed inside the grace window is proof that
// someone is still looking at the job: the duty waits, even though the edge
// itself has already fired.
func TestExternalJobCommitmentWithRecentJobWatchIsKept(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-external-job-recent-watch"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, c.ID); err != nil {
		t.Fatal(err)
	}
	w, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":longjob:job_alive:1", "external_job", `{}`, time.Now().UTC().Add(6*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// The edge fired two hours ago and nothing replaced it since: the job
	// watch was alive then, so the duty is not a dead end yet.
	if _, err := store.db.Exec(`UPDATE wakeups SET status='fired',created_at=? WHERE id=?`, time.Now().UTC().Add(-2*time.Hour).Unix(), w.ID); err != nil {
		t.Fatal(err)
	}

	// The scan may re-arm the edge; what matters is that the duty itself
	// is not closed while the job watch was alive recently.
	svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting {
		t.Fatalf("a duty with a recent job watch was closed: %#v", got)
	}
}

// The per-commitment wakeup lookups and the per-run lease lookups are on the
// hot path of the per-minute recovery scan. Without the indexes every duty
// costs a full table scan of two tables that only ever grow.
func TestCommitmentScanIndexesExist(t *testing.T) {
	_, store := newCommitmentZombieService(t)
	for _, name := range []string{"wakeups_commitment", "worker_leases_run"} {
		var found int
		if err := store.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found != 1 {
			t.Fatalf("index %s is missing", name)
		}
	}
}

// A job watch that stopped a long time ago is no proof of life: the bound
// applies and the row leaves the bot's task list.
func TestExpiredExternalJobCommitmentIsClosedWithoutRecentJobWatch(t *testing.T) {
	ctx := context.Background()
	svc, store := newCommitmentZombieService(t)
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-external-job-stale-watch"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitExternalJob, old, c.ID); err != nil {
		t.Fatal(err)
	}
	w, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":longjob:job_dead:1", "external_job", `{}`, time.Now().UTC().Add(6*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE wakeups SET status='fired',created_at=? WHERE id=?`, time.Now().UTC().Add(-48*time.Hour).Unix(), w.ID); err != nil {
		t.Fatal(err)
	}

	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 1 {
		t.Fatalf("actions=%d", actions)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "expired_waiting" {
		t.Fatalf("the external job duty stayed open: %#v", got)
	}
}
