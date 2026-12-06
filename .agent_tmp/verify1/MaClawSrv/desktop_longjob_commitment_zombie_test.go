package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// longJobZombieOutcomeRun stores the terminal receipt of an outcome turn that
// said the work is still running. Such a receipt maps the duty back to
// waiting/external_job, which is exactly what kept the row in the bot's task
// list while every scan adopted the same receipt again.
func longJobZombieOutcomeRun(t *testing.T, store *agentservice.SQLiteStore, p agentservice.Principal, inst *agentservice.Instance, sessionID, runID string) {
	t.Helper()
	finished := time.Now().UTC().Add(-time.Minute)
	if err := store.SaveRun(agentservice.Run{
		ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sessionID,
		Status: agentservice.RunStatusSucceeded, StartedAt: finished.Add(-time.Minute), CompletedAt: &finished,
		Metadata: map[string]string{agentservice.TaskOutcomeKey: agentservice.TaskOutcomeRunning},
	}); err != nil {
		t.Fatal(err)
	}
}

// longJobZombieJob records a finished background job whose outcome turn is
// already over.
func longJobZombieJob(t *testing.T, id, sourceRun, outcomeRun, instanceID, sessionID string, p agentservice.Principal) *desktopLongJob {
	t.Helper()
	j := &desktopLongJob{
		ID: id, InstanceID: instanceID, SessionID: sessionID, BotID: "bot", SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID,
		Status: "done", Alive: false, OutcomeRun: outcomeRun, Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	return j
}

// longJobZombiePendingWakes lists the pending wakeups of a commitment.
func longJobZombiePendingWakes(t *testing.T, store *agentservice.SQLiteStore, commitmentID string) []agentservice.Wakeup {
	t.Helper()
	items, err := store.ClaimDueWakeups(context.Background(), "long-job-zombie-test", time.Now().UTC().Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []agentservice.Wakeup
	for _, w := range items {
		if w.CommitmentID == commitmentID {
			out = append(out, w)
		}
	}
	return out
}

// A terminal outcome receipt that leaves the duty waiting on an external job
// has no forward path: the turn that said "still running" is over and nothing
// else took the duty over. The row must leave the task list instead of being
// adopted again by every scan.
func TestLongJobReconcileClosesTheDutyWhenTheTerminalReceiptLeavesItWaiting(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	ctx := context.Background()
	sourceRun := "run_source_zombie"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitExternalJob {
		t.Fatalf("commitment=%#v", c)
	}
	const jobID = "job_zombie"
	svc.RecordCommitmentExternalJob(ctx, sourceRun, jobID, time.Now().UTC().Add(time.Minute),
		`{"job_id":"`+jobID+`","run_id":"`+sourceRun+`"}`)
	outcomeRun := "run_outcome_zombie"
	longJobZombieOutcomeRun(t, store, p, inst, sess.ID, outcomeRun)
	j := longJobZombieJob(t, jobID, sourceRun, outcomeRun, inst.ID, sess.ID, p)

	if err := desktopLongJobReconcileWaitingCommitment(ctx, svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusClosed || got.CloseReason != "failed_unrecoverable" {
		t.Fatalf("the zombie duty stayed open: %#v", got)
	}
	if !strings.Contains(got.Blocker, "没有新的后台任务接手") {
		t.Fatalf("close detail=%q", got.Blocker)
	}
	// The person is told once, so the row does not just vanish.
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	notified := false
	for _, m := range msgs {
		if m.Metadata == nil || strings.TrimSpace(m.Metadata["commitment_notification_id"]) == "" {
			continue
		}
		notified = true
		if !strings.Contains(m.Content, "关闭") {
			t.Fatalf("close notice=%q", m.Content)
		}
	}
	if !notified {
		t.Fatal("the close was silent")
	}
}

// A continuation that registered its own background job owns the duty: the
// wait follows that job instead of closing the row.
func TestLongJobReconcileKeepsTheDutyWhenAContinuationRegisteredANewJob(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	ctx := context.Background()
	sourceRun := "run_source_continuation"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	const oldJob = "job_old"
	const newJob = "job_continuation"
	svc.RecordCommitmentExternalJob(ctx, sourceRun, oldJob, time.Now().UTC().Add(time.Minute),
		`{"job_id":"`+oldJob+`","run_id":"`+sourceRun+`"}`)
	svc.RecordCommitmentExternalJob(ctx, sourceRun, newJob, time.Now().UTC().Add(time.Minute),
		`{"job_id":"`+newJob+`","run_id":"`+sourceRun+`"}`)
	outcomeRun := "run_outcome_continuation"
	longJobZombieOutcomeRun(t, store, p, inst, sess.ID, outcomeRun)
	j := longJobZombieJob(t, oldJob, sourceRun, outcomeRun, inst.ID, sess.ID, p)

	if err := desktopLongJobReconcileWaitingCommitment(ctx, svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusWaiting || got.WaitReason != agentservice.CommitmentWaitExternalJob {
		t.Fatalf("a duty owned by the continuation was closed: %#v", got)
	}
	// The wait follows the newer job.
	rescan := false
	for _, w := range longJobZombiePendingWakes(t, store, c.ID) {
		if strings.Contains(w.FireKey, ":external-job-scan:") && strings.Contains(w.FireKey, newJob) {
			rescan = true
		}
	}
	if !rescan {
		t.Fatal("the wait was not moved to the continuation job")
	}
}

// A live owner is stronger evidence than a dead-end signal: the duty stays
// open and keeps one sparse edge while the lease is held.
func TestLongJobReconcileKeepsTheDutyWhileALeaseIsHeld(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	ctx := context.Background()
	sourceRun := "run_source_leased"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, agentservice.CreateCommitmentInput{
		MessageID: "msg-" + sourceRun, TenantID: p.TenantID, UserID: p.UserID, BotID: "bot", SessionID: sess.ID,
		Request: "运行后台任务并在结束后汇报",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	// Another attempt owns the duty, and the duty already waits on an
	// external job: the lease is live, so the row may not be closed.
	epoch, err := store.BeginExecution(ctx, c.ID, "run_live_attempt", "maclawsrv", "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProjectRecoveredRunOutcomeWithVerification(ctx, c.ID, epoch, string(agentservice.RunStatusSucceeded), agentservice.TaskOutcomeRunning, "", agentservice.CommitmentVerificationInput{}); err != nil {
		t.Fatal(err)
	}
	const jobID = "job_leased"
	svc.RecordCommitmentExternalJob(ctx, sourceRun, jobID, time.Now().UTC().Add(time.Minute),
		`{"job_id":"`+jobID+`","run_id":"`+sourceRun+`"}`)
	outcomeRun := "run_outcome_leased"
	longJobZombieOutcomeRun(t, store, p, inst, sess.ID, outcomeRun)
	j := longJobZombieJob(t, jobID, sourceRun, outcomeRun, inst.ID, sess.ID, p)

	if err := desktopLongJobReconcileWaitingCommitment(ctx, svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusWaiting || got.WaitReason != agentservice.CommitmentWaitExternalJob {
		t.Fatalf("a leased duty was closed: %#v", got)
	}
	// The lease is the forward edge while it is held, so the reconcile
	// must not schedule another scan: that would re-project the same
	// terminal receipt every two minutes for as long as the lease lives.
	for _, w := range longJobZombiePendingWakes(t, store, c.ID) {
		if strings.Contains(w.FireKey, ":external-job-scan:") {
			t.Fatalf("a leased duty scheduled another scan: %s", w.FireKey)
		}
	}
}
