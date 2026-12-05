package agentservice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// restartDurableFixture is a desktop bot whose run was killed with the
// process: the run row says interrupted, the trajectory is gone, and the
// durable facts (commitment, checkpoint, the person's own request) are all
// that is left.
type restartDurableFixture struct {
	svc        *Service
	store      *SQLiteStore
	principal  Principal
	instance   Instance
	session    Session
	ask        string
	userMsgID  string
	run        Run
	commitment Commitment
}

func newRestartDurableFixture(t *testing.T, ask string, executor Executor) *restartDurableFixture {
	t.Helper()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	principal := Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}
	if _, err := svc.UpdateUserConfig(ctx, principal, cfg); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, principal, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, principal, updated.ID, CreateSessionInput{Title: "durable"})
	if err != nil {
		t.Fatal(err)
	}
	fixture := &restartDurableFixture{
		svc: svc, store: store, principal: principal, instance: *updated, session: *sess, ask: ask,
	}
	fixture.userMsgID = NewID("msg")
	if err := store.SaveMessage(Message{
		ID: fixture.userMsgID, SessionID: sess.ID, TenantID: principal.TenantID, UserID: principal.UserID,
		InstanceID: updated.ID, Role: MessageRoleUser, Content: ask, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	fixture.run = Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: updated.ID,
		SessionID: sess.ID, UserMessageID: fixture.userMsgID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
	}
	if err := store.SaveRun(fixture.run); err != nil {
		t.Fatal(err)
	}
	commitment, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: fixture.userMsgID, TenantID: principal.TenantID, UserID: principal.UserID,
		BotID: updated.ID, SessionID: sess.ID, Title: "日程", Request: ask,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.commitment = commitment
	if _, err := store.BeginExecution(ctx, commitment.ID, fixture.run.ID, "maclawsrv", "worker-test", time.Hour); err != nil {
		t.Fatal(err)
	}
	// The process died here. A new process reconciles the leases it finds:
	// the owner is gone, so the duty is unknown rather than running.
	if _, err := store.ReconcileCommitmentLeasesAtStartup(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// checkpoint writes the recovery projection the process would have written at
// its last committed step boundary.
func (f *restartDurableFixture) checkpoint(t *testing.T) {
	t.Helper()
	if err := f.store.SaveCheckpoint(context.Background(), CommitmentCheckpoint{
		CommitmentID:   f.commitment.ID,
		GoalSummary:    "发送今日日程",
		WhereWeAre:     "邮件正文已经写好",
		NextSafeAction: "核对收件人后发送",
		MustNotRepeat:  "[\"mail:compose\"]",
		UnknownEffects: "[]",
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *restartDurableFixture) continuation(t *testing.T) Message {
	t.Helper()
	msgs, err := f.store.ListMessages(f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		if msg.Metadata != nil && msg.Metadata["restart_from"] == f.run.ID {
			return msg
		}
	}
	t.Fatalf("no continuation message: %+v", msgs)
	return Message{}
}

// A hard kill takes the trajectory with the process. The run still continues:
// the durable facts are enough to pick the task up where it stopped.
func TestResumeWithoutTrajectoryContinuesFromDurableMaterial(t *testing.T) {
	executor := &captureExecuteRequestExecutor{requests: make(chan ExecuteRequest, 4)}
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", executor)
	fixture.checkpoint(t)
	// The call that was dispatched when the process died never returned.
	if err := fixture.svc.RecordInFlight(fixture.principal, fixture.instance.ID, fixture.run.ID,
		RestartInFlight{ID: "call_send", Name: "bash", Args: "{\"command\":\"send\"}"}); err != nil {
		t.Fatal(err)
	}
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 1 {
		t.Fatalf("resumed %d", n)
	}
	// The brief has to reach the model, not only the stored message.
	select {
	case req := <-executor.requests:
		if !strings.Contains(req.Message.Content, "[任务恢复检查点]") {
			t.Fatalf("the model did not get the recovery brief: %q", req.Message.Content)
		}
		if !strings.Contains(req.Message.Content, "崩溃时仍在执行") || !strings.Contains(req.Message.Content, "bash") {
			t.Fatalf("the model did not get the unknown call: %q", req.Message.Content)
		}
		var sawAsk bool
		for _, msg := range req.History {
			if msg.Content == fixture.ask {
				sawAsk = true
			}
		}
		if !sawAsk {
			t.Fatalf("the original request is not in the continuation history: %+v", req.History)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the continuation never reached the executor")
	}
	continuation := fixture.continuation(t)
	if continuation.Metadata["task_request"] != fixture.ask {
		t.Fatalf("task_request=%q", continuation.Metadata["task_request"])
	}
	if continuation.Metadata["restart_recovery_without_trajectory"] != "1" {
		t.Fatalf("metadata=%v", continuation.Metadata)
	}
	brief := continuation.Metadata["commitment_checkpoint_brief"]
	if !strings.Contains(brief, "发送今日日程") {
		t.Fatalf("brief lost the checkpoint: %q", brief)
	}
	if !strings.Contains(brief, "邮件正文已经写好") || !strings.Contains(brief, "mail:compose") {
		t.Fatalf("brief lost the recovery facts: %q", brief)
	}
	if !strings.Contains(brief, "崩溃时仍在执行") || !strings.Contains(brief, "bash") {
		t.Fatalf("brief did not name the unknown call: %q", brief)
	}
	if !strings.Contains(brief, "不要从头重做") {
		t.Fatalf("brief lost the closing rule: %q", brief)
	}
	// The one-shot claim holds: the second start does not run it again.
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 0 {
		t.Fatalf("resumed twice %d", n)
	}
}

// A duty another attempt already took over is not continued here: continuing
// it twice would run the same task twice.
func TestResumeWithoutTrajectoryStopsWhenAnotherRunOwnsTheDuty(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	fixture.checkpoint(t)
	other := NewID("run")
	if _, err := fixture.store.BeginExecution(context.Background(), fixture.commitment.ID, other, "maclawsrv", "worker-other", time.Hour); err != nil {
		t.Fatal(err)
	}
	// That attempt died too: the duty is unknown, but it belongs to the
	// other run now.
	if _, err := fixture.store.ReconcileCommitmentLeasesAtStartup(context.Background(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 0 {
		t.Fatalf("resumed a duty another run owns %d", n)
	}
	got, err := fixture.store.GetRun(fixture.principal.TenantID, fixture.principal.UserID, fixture.instance.ID, fixture.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusFailed || got.Metadata["task_outcome_evidence"] != "interrupted by restart" {
		t.Fatalf("got %+v", got)
	}
}

// A human review is the deliberate answer to an uncertain outcome. The restart
// does not answer for the reviewer: the run stays interrupted and nobody is
// told anything.
func TestResumeWithoutTrajectoryDefersToManualReview(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	fixture.checkpoint(t)
	if _, err := fixture.store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitManualReview, fixture.commitment.ID); err != nil {
		t.Fatal(err)
	}
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 0 {
		t.Fatalf("resumed a duty under manual review %d", n)
	}
	got, err := fixture.store.GetRun(fixture.principal.TenantID, fixture.principal.UserID, fixture.instance.ID, fixture.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusInterrupted {
		t.Fatalf("status %s, want the run left for the reviewer", got.Status)
	}
	msgs, err := fixture.store.ListMessages(fixture.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) || strings.Contains(msg.Content, restartNoticeContinue) {
			t.Fatalf("the restart spoke for the reviewer: %q", msg.Content)
		}
	}
}

// Without a trajectory and without any durable fact there is nothing to
// continue from, so the run ends the way an impossible resume ends.
func TestResumeWithoutTrajectoryAndWithoutMaterialIsTold(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	principal := Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}
	if _, err := svc.UpdateUserConfig(ctx, principal, cfg); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, principal, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, principal, updated.ID, CreateSessionInput{Title: "nothing"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: updated.ID,
		SessionID: sess.ID, Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(ctx); n != 0 {
		t.Fatalf("resumed without any durable material %d", n)
	}
	got, err := store.GetRun(principal.TenantID, principal.UserID, updated.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusFailed || got.Metadata["task_outcome_evidence"] != "interrupted by restart" {
		t.Fatalf("got %+v", got)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var told bool
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			told = true
		}
	}
	if !told {
		t.Fatalf("stop notice missing: %+v", msgs)
	}
}

// A run without a durable responsibility still has one fact left: the call
// that was dispatched when the process died. The continuation must name it,
// otherwise a side effect that is not in the desktop step journal could be
// repeated blindly.
func TestResumeWithoutTrajectoryNamesTheOpenCallWithoutACommitment(t *testing.T) {
	executor := &captureExecuteRequestExecutor{requests: make(chan ExecuteRequest, 4)}
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", executor)
	// The run never got a durable responsibility.
	if _, err := fixture.store.db.Exec("DELETE FROM worker_leases WHERE run_id=?", fixture.run.ID); err != nil {
		t.Fatal(err)
	}
	if err := fixture.svc.RecordInFlight(fixture.principal, fixture.instance.ID, fixture.run.ID,
		RestartInFlight{ID: "call_send", Name: "bash", Args: "{\"command\":\"send\"}"}); err != nil {
		t.Fatal(err)
	}
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 1 {
		t.Fatalf("resumed %d", n)
	}
	select {
	case req := <-executor.requests:
		if !strings.Contains(req.Message.Content, "崩溃时仍在执行") || !strings.Contains(req.Message.Content, "bash") {
			t.Fatalf("the unknown call was dropped: %q", req.Message.Content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the continuation never reached the executor")
	}
}

// A human review owns the duty on every path. The restart does not answer
// for the reviewer, not even when the conversation was checkpointed and the
// continuation would have been easy.
func TestResumeWithTrajectoryDefersToManualReview(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	fixture.checkpoint(t)
	// The run had a committed trajectory when the process died.
	run := fixture.run
	run.Metadata = map[string]string{metaRestartTrajectory: `{"entries":[{"role":"user","content":"把今天的日程发到邮箱"}]}`}
	if err := fixture.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitManualReview, fixture.commitment.ID); err != nil {
		t.Fatal(err)
	}
	if n := fixture.svc.ResumeInterruptedRuns(context.Background()); n != 0 {
		t.Fatalf("resumed a duty under manual review %d", n)
	}
	got, err := fixture.store.GetRun(fixture.principal.TenantID, fixture.principal.UserID, fixture.instance.ID, fixture.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusInterrupted {
		t.Fatalf("status %s, want the run left for the reviewer", got.Status)
	}
	msgs, err := fixture.store.ListMessages(fixture.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) || strings.Contains(msg.Content, restartNoticeContinue) {
			t.Fatalf("the restart spoke for the reviewer: %q", msg.Content)
		}
	}
}
