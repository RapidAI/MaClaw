package agentservice

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func commitmentTestInput(messageID string) CreateCommitmentInput {
	return CreateCommitmentInput{
		MessageID: messageID,
		TenantID:  "tenant",
		UserID:    "user",
		BotID:     "bot",
		SessionID: "session",
		Request:   "帮我整理一份报告",
	}
}

func TestCommitmentCreateIsIdempotentAndDurable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	in := commitmentTestInput("msg-1")
	created, ok, err := store.CreateCommitmentIdempotent(ctx, in)
	if err != nil || !ok || created.ID == "" {
		t.Fatalf("created=%#v ok=%v err=%v", created, ok, err)
	}
	again, ok, err := store.CreateCommitmentIdempotent(ctx, in)
	if err != nil || ok || again.ID != created.ID {
		t.Fatalf("retry=%#v ok=%v err=%v", again, ok, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	open, err := reopened.ListOpenCommitments(ctx, "tenant", "user", "bot")
	if err != nil || len(open) != 1 || open[0].ID != created.ID {
		t.Fatalf("open=%#v err=%v", open, err)
	}
	if open[0].Status != CommitmentStatusOpen || open[0].ExecutionEpoch != 0 {
		t.Fatalf("unexpected commitment state: %#v", open[0])
	}
}

func TestCommitmentExecutionLeaseEpochAndTakeover(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-lease"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-1", "maclawsrv", "worker-1", time.Hour)
	if err != nil || epoch != 1 {
		t.Fatalf("epoch=%d err=%v", epoch, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-2", "maclawsrv", "worker-2", time.Second); !errors.Is(err, ErrCommitmentLeaseHeld) {
		t.Fatalf("second worker err=%v", err)
	}
	if _, err := store.db.Exec(`UPDATE worker_leases SET expires_at=? WHERE run_id=?`, time.Now().Add(-time.Minute).Unix(), "run-1"); err != nil {
		t.Fatal(err)
	}
	epoch, err = store.BeginExecution(ctx, c.ID, "run-2", "maclawsrv", "worker-2", time.Second)
	if err != nil || epoch != 2 {
		t.Fatalf("takeover epoch=%d err=%v", epoch, err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutionEpoch != 2 || got.ActiveRunID != "run-2" || got.Status != CommitmentStatusInProgress {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestCommitmentCheckpointWakeupAndNotificationPersist(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-state"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if err := store.SaveCheckpoint(ctx, CommitmentCheckpoint{CommitmentID: c.ID, ExecutionEpoch: 0, SpecVersion: 1, WhereWeAre: "已整理大纲", NextSafeAction: "生成正文"}); err != nil {
		t.Fatal(err)
	}
	wakeAt := time.Now().UTC().Add(time.Minute)
	if _, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":check", "external_job", `{"job":"j1"}`, wakeAt); err != nil {
		t.Fatal(err)
	}
	notice, err := store.QueueNotification(ctx, NotificationOutbox{CommitmentID: c.ID, TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, Kind: "progress", Body: "已经开始处理"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkNotificationSent(ctx, notice.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetCommitment(ctx, c.ID)
	if err != nil || got.CheckpointVersion != 1 {
		t.Fatalf("checkpoint commitment=%#v err=%v", got, err)
	}
}

func TestCommitmentRunLifecycleProjection(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "做一个测试任务", Metadata: map[string]string{"bot_id": "bot_lifecycle", "client_message_id": "cm-lifecycle"}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded {
		t.Fatalf("run=%#v", run)
	}
	var status, wait, health string
	var epoch int
	if err := store.db.QueryRow(`SELECT status,wait_reason,execution_health,execution_epoch FROM commitments WHERE active_run_id='' AND bot_id=?`, "bot_lifecycle").Scan(&status, &wait, &health, &epoch); err != nil {
		t.Fatal(err)
	}
	if status != CommitmentStatusCompleted || wait != CommitmentWaitNone || health != CommitmentHealthHealthy || epoch != 1 {
		t.Fatalf("commitment projection status=%s wait=%s health=%s epoch=%d", status, wait, health, epoch)
	}
	var leaseStatus string
	if err := store.db.QueryRow(`SELECT status FROM worker_leases WHERE run_id=?`, run.ID).Scan(&leaseStatus); err != nil {
		t.Fatal(err)
	}
	if leaseStatus != "finished" {
		t.Fatalf("lease status=%s", leaseStatus)
	}
}

func TestCommitmentStaleWorkerCannotOverwriteTakeover(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-fencing"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch1, err := store.BeginExecution(ctx, c.ID, "run-old", "maclawsrv", "worker-old", time.Hour)
	if err != nil || epoch1 != 1 {
		t.Fatalf("begin old epoch=%d err=%v", epoch1, err)
	}
	oldLease, err := store.ActiveLeaseForRun(ctx, "run-old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE worker_leases SET expires_at=? WHERE lease_id=?`, time.Now().Add(-time.Minute).Unix(), oldLease.LeaseID); err != nil {
		t.Fatal(err)
	}
	epoch2, err := store.BeginExecution(ctx, c.ID, "run-new", "maclawsrv", "worker-new", time.Hour)
	if err != nil || epoch2 != 2 {
		t.Fatalf("begin new epoch=%d err=%v", epoch2, err)
	}
	if err := store.FinishExecutionLease(ctx, oldLease.LeaseID, epoch1, string(RunStatusSucceeded), "", "stale success"); !errors.Is(err, ErrStaleCommitmentEpoch) {
		t.Fatalf("stale finish err=%v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusInProgress || got.ActiveRunID != "run-new" || got.ExecutionEpoch != 2 {
		t.Fatalf("stale worker overwrote commitment: %#v", got)
	}
	if err := store.SaveCheckpoint(ctx, CommitmentCheckpoint{CommitmentID: c.ID, ExecutionEpoch: epoch1, GoalSummary: "stale"}); !errors.Is(err, ErrStaleCommitmentEpoch) {
		t.Fatalf("stale checkpoint err=%v", err)
	}
}

func TestCommitmentResumeUsesSameCommitmentAndNewEpoch(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-resume"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-resume", "maclawsrv", "worker-1", time.Hour)
	if err != nil || epoch != 1 {
		t.Fatalf("begin epoch=%d err=%v", epoch, err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-resume")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusInterrupted), "", "process interrupted"); err != nil {
		t.Fatal(err)
	}
	epoch, err = store.BeginExecution(ctx, c.ID, "run-resume", "maclawsrv", "worker-2", time.Hour)
	if err != nil || epoch != 2 {
		t.Fatalf("resume epoch=%d err=%v", epoch, err)
	}
	got, err := store.CommitmentForRun(ctx, "run-resume")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != c.ID || got.ExecutionEpoch != 2 || got.Status != CommitmentStatusInProgress {
		t.Fatalf("resumed commitment=%#v", got)
	}
}

func TestCommitmentRequirementVersionsSurviveReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-requirement"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-req", "maclawsrv", "worker-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCommitmentRequirement(ctx, c.ID, "sup-1", "只要前五条", "safe_point"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != 2 || !strings.Contains(got.CurrentSpec, "只要前五条") || !strings.Contains(got.CurrentSpec, "safe_point") {
		t.Fatalf("commitment spec=%q version=%d", got.CurrentSpec, got.SpecVersion)
	}
}

func TestCommitmentRequirementSameContentIsIdempotentAcrossIntakeAndLiveMirror(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-requirement-idempotent"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	content := "只要前五条，并补充数据来源"
	requirementID := commitmentRequirementIDForContent(content)
	if err := store.AppendCommitmentRequirement(ctx, c.ID, requirementID, content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCommitmentRequirement(ctx, c.ID, requirementID, content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != 2 {
		t.Fatalf("duplicate requirement advanced spec version: %#v", got)
	}
	var events int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='requirement_added'`, c.ID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("requirement_added events=%d", events)
	}
}

func TestRunSupplementOutcomeEventsProveSafePointWithoutDuplicatingText(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-requirement-proof"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-proof", "maclawsrv", "worker-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	content := "补充：不要发布，只保存草稿"
	if err := store.AppendCommitmentRequirement(ctx, c.ID, commitmentRequirementIDForContent(content), content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store}
	item := &RunSupplement{ID: "sup-proof", RunID: "run-proof", Content: content}
	svc.recordRunSupplementRequirementOutcome("run-proof", []*RunSupplement{item}, "requirement_applied", 3)
	var payload string
	if err := store.db.QueryRow(`SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='requirement_applied'`, c.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, commitmentRequirementIDForContent(content)) || !strings.Contains(payload, "sup-proof") || !strings.Contains(payload, `"iteration":3`) {
		t.Fatalf("applied proof payload=%q", payload)
	}
	if strings.Contains(payload, content) {
		t.Fatalf("proof payload duplicated supplement text: %q", payload)
	}
}

func TestMissedRequirementReopensCompletionAndSchedulesRecovery(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-requirement-missed"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-missed", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	content := "补充：改成只发给我，不要公开"
	if err := store.AppendCommitmentRequirement(ctx, c.ID, commitmentRequirementIDForContent(content), content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	payload := `{"requirement_id":` + quoteJSON(commitmentRequirementIDForContent(content)) + `,"supplement_id":"sup-missed","run_id":"run-missed"}`
	if err := store.AppendCommitmentEvent(ctx, c.ID, "requirement_missed", "maclawsrv", payload); err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-missed")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusOpen || got.WaitReason != CommitmentWaitNone || !got.CompletedAt.IsZero() {
		t.Fatalf("missed requirement was completed away: %#v", got)
	}
	var followups int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='requirement_followup_scheduled'`, c.ID).Scan(&followups); err != nil {
		t.Fatal(err)
	}
	if followups != 1 {
		t.Fatalf("requirement_followup_scheduled=%d", followups)
	}
	var reason, status, wakePayload string
	if err := store.db.QueryRow(`SELECT reason,status,payload_json FROM wakeups WHERE commitment_id=? AND fire_key=?`, c.ID, c.ID+":missed-requirement:run-missed").Scan(&reason, &status, &wakePayload); err != nil {
		t.Fatal(err)
	}
	if reason != "open_recovery" || status != "pending" || !strings.Contains(wakePayload, "missed_requirement") {
		t.Fatalf("recovery wakeup reason=%q status=%q payload=%q", reason, status, wakePayload)
	}
}

type captureExecuteRequestExecutor struct {
	requests chan ExecuteRequest
}

func (e *captureExecuteRequestExecutor) Execute(_ context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	e.requests <- req
	return &ExecuteResult{Content: "ok", OutputType: "text/plain"}, nil
}

func TestContinuationPresentsCurrentCommitmentSpecAndRecordsProof(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	executor := &captureExecuteRequestExecutor{requests: make(chan ExecuteRequest, 1)}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "continuation spec"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-continuation-spec", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "整理报告", Request: "整理一份报告"})
	if err != nil {
		t.Fatal(err)
	}
	supplement := "补充：只保留前五条"
	if err := store.AppendCommitmentRequirement(ctx, c.ID, commitmentRequirementIDForContent(supplement), supplement, "safe_point"); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeOpenCommitmentRecovery(ctx, store, c, Wakeup{ID: "wake_test_open"}); err != nil {
		t.Fatal(err)
	}
	var req ExecuteRequest
	select {
	case req = <-executor.requests:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not receive continuation")
	}
	run, err := store.GetRun(p.TenantID, p.UserID, inst.ID, req.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(req.Message.Content, "[durable commitment current specification]") || !strings.Contains(req.Message.Content, supplement) {
		t.Fatalf("continuation prompt did not carry current spec: %q", req.Message.Content)
	}
	userMsg, err := store.GetMessage(sess.ID, run.UserMessageID)
	if err != nil {
		t.Fatal(err)
	}
	if userMsg.Content != restartNoticeContinue || strings.Contains(userMsg.Content, supplement) {
		t.Fatalf("user-visible continuation message was rewritten: %q", userMsg.Content)
	}
	var payload string
	if err := store.db.QueryRow(`SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='requirements_presented' AND payload_json LIKE ?`, c.ID, "%"+req.RunID+"%").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `"spec_version":2`) || strings.Contains(payload, supplement) {
		t.Fatalf("requirements_presented payload=%q", payload)
	}
}

func TestMissedRequirementFromOldEpochDoesNotReopenRecoveredCompletion(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-requirement-missed-epoch"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch1, err := store.BeginExecution(ctx, c.ID, "run-missed-old", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	content := "补充：只要前五条"
	if err := store.AppendCommitmentRequirement(ctx, c.ID, commitmentRequirementIDForContent(content), content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCommitmentEvent(ctx, c.ID, "requirement_missed", "maclawsrv", `{"requirement_id":`+quoteJSON(commitmentRequirementIDForContent(content))+`,"supplement_id":"sup-old","run_id":"run-missed-old"}`); err != nil {
		t.Fatal(err)
	}
	lease1, err := store.ActiveLeaseForRun(ctx, "run-missed-old")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease1.LeaseID, epoch1, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	epoch2, err := store.BeginExecution(ctx, c.ID, "run-missed-recovered", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := store.ActiveLeaseForRun(ctx, "run-missed-recovered")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease2.LeaseID, epoch2, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted {
		t.Fatalf("old epoch miss reopened recovered completion: %#v", got)
	}
}

func TestLiveRunSupplementDoesNotDuplicateIntakeRequirement(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newCommitmentControlPlaneTestService(t)
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-live-dedupe", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "整理报告", Request: "整理一份报告"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-live-dedupe"
	if _, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusRunning, StartedAt: time.Now().UTC(), Metadata: map[string]string{"bot_id": inst.ID}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	content := "补充：只要前五条"
	requirementID := commitmentRequirementIDForContent(content)
	if err := store.AppendCommitmentRequirement(ctx, c.ID, requirementID, content, "safe_point"); err != nil {
		t.Fatal(err)
	}
	receipt, err := svc.AppendRunSupplement(ctx, p, inst.ID, runID, content)
	if err != nil {
		t.Fatal(err)
	}
	if receipt == nil || !receipt.Accepted {
		t.Fatalf("receipt=%+v", receipt)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != 2 {
		t.Fatalf("live mirror duplicated intake requirement: %#v", got)
	}
	var added int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='requirement_added'`, c.ID).Scan(&added); err != nil {
		t.Fatal(err)
	}
	if added != 1 {
		t.Fatalf("requirement_added events=%d", added)
	}
}

func TestLiveRunSupplementBackfillsMissingCommitmentBeforeAck(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newCommitmentControlPlaneTestService(t)
	runID := "run-live-backfill"
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusRunning, StartedAt: time.Now().UTC(), Metadata: map[string]string{"bot_id": inst.ID, botTaskMetaKey: "整理报告"}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	content := "补充：不要发布，只保存草稿"
	receipt, err := svc.AppendRunSupplement(ctx, p, inst.ID, runID, content)
	if err != nil {
		t.Fatal(err)
	}
	if receipt == nil || !receipt.Accepted {
		t.Fatalf("receipt=%+v", receipt)
	}
	c, err := store.CommitmentForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.CurrentSpec, content) || c.SpecVersion != 2 || c.ActiveRunID != runID {
		t.Fatalf("backfilled commitment=%#v", c)
	}
}

func TestIntakeSeesOpenCommitmentAndReturnsStableID(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-open", TenantID: p.TenantID, UserID: p.UserID, BotID: "bot_p", SessionID: "sess", Title: "整理周报", Request: "整理周报"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-open", "maclawsrv", "worker-test", time.Hour); err != nil {
		t.Fatal(err)
	}
	sawPrompt := false
	out, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "只要前五条"}, func(_ context.Context, _, userPrompt string) (string, error) {
		sawPrompt = strings.Contains(userPrompt, "open commitments") && strings.Contains(userPrompt, c.ID) && strings.Contains(userPrompt, "整理周报")
		return `{"kind":"supplement","run":0,"commitment":"` + c.ID + `","instruction":"整理周报，只要前五条","ack":"我补进去","pace":"direct","spec":false}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawPrompt {
		t.Fatalf("intake prompt did not include open commitment")
	}
	if out.Kind != "supplement" || out.CommitmentID != c.ID || out.RunID != "run-open" {
		t.Fatalf("intake out=%#v", out)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != 2 || !strings.Contains(got.CurrentSpec, "只要前五条") {
		t.Fatalf("supplement not durable: spec_version=%d spec=%q", got.SpecVersion, got.CurrentSpec)
	}
	if _, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "只要前五条"}, func(_ context.Context, _, _ string) (string, error) {
		return `{"kind":"supplement","run":0,"commitment":"` + c.ID + `","instruction":"整理周报，只要前五条","ack":"我补进去","pace":"direct","spec":false}`, nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != 2 {
		t.Fatalf("duplicate supplement reapplied: spec_version=%d", got.SpecVersion)
	}
}

func TestCommitmentWakeupClaimFireAndRetry(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-wakeup"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	due := time.Now().UTC().Add(-time.Second)
	w, err := store.ScheduleWakeup(ctx, c.ID, "wake-1", "external_job", `{"job_id":"j1"}`, due)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDueWakeups(ctx, "worker-a", time.Now().UTC(), 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != w.ID {
		t.Fatalf("claimed=%#v err=%v", claimed, err)
	}
	again, err := store.ClaimDueWakeups(ctx, "worker-b", time.Now().UTC(), 10)
	if err != nil || len(again) != 0 {
		t.Fatalf("double claim=%#v err=%v", again, err)
	}
	retryAt := time.Now().UTC().Add(-time.Second)
	if err := store.RetryWakeup(ctx, w.ID, "worker-a", retryAt); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimDueWakeups(ctx, "worker-b", time.Now().UTC(), 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("reclaimed=%#v err=%v", claimed, err)
	}
	if err := store.MarkWakeupFired(ctx, w.ID, "worker-b"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := store.db.QueryRow(`SELECT status FROM wakeups WHERE id=?`, w.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "fired" {
		t.Fatalf("wakeup status=%s", status)
	}
}

func TestCommitmentCompletionVerificationAndOutbox(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "完成一个可验证任务", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	var c Commitment
	var unverified, verification string
	if err := store.db.QueryRow(`SELECT id,unverified_reason,verification_json FROM commitments WHERE tenant_id=? AND user_id=?`, p.TenantID, p.UserID).Scan(&c.ID, &unverified, &verification); err != nil {
		t.Fatal(err)
	}
	if unverified != "" {
		t.Fatalf("response-only completion has durable delivery evidence, unverified=%q", unverified)
	}
	if !strings.Contains(verification, "response_delivery") {
		t.Fatalf("response-only completion verification=%s", verification)
	}
	var status, payload string
	if err := store.db.QueryRow(`SELECT status,payload_json FROM notification_outbox WHERE commitment_id=?`, c.ID).Scan(&status, &payload); err != nil {
		t.Fatal(err)
	}
	if status != "sent" || !strings.Contains(payload, run.AssistantMessageID) {
		t.Fatalf("notification status=%s payload=%s assistant=%s", status, payload, run.AssistantMessageID)
	}
}

func TestCommitmentNotificationOutboxCreatesMissingReceiptOnce(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-outbox", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "恢复通知", Request: "恢复通知"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.QueueNotification(ctx, NotificationOutbox{CommitmentID: c.ID, TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, Kind: "final", Body: "任务已完成。", Payload: `{"instance_id":"` + inst.ID + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	svc.processDueCommitmentNotifications(store)
	svc.processDueCommitmentNotifications(store)
	var status string
	if err := store.db.QueryRow(`SELECT status FROM notification_outbox WHERE id=?`, n.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "sent" {
		t.Fatalf("notification status=%s", status)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, msg := range msgs {
		if msg.Metadata["commitment_notification_id"] == n.ID {
			count++
			if msg.Metadata["send_to_user"] != "任务已完成。" {
				t.Fatalf("send_to_user=%q", msg.Metadata["send_to_user"])
			}
		}
	}
	if count != 1 {
		t.Fatalf("receipt copies=%d", count)
	}
}

func TestCommitmentStartupRecoverySchedulesWakeups(t *testing.T) {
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
	openCommitment, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-recover-open"))
	if err != nil {
		t.Fatal(err)
	}
	waiting, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-recover-waiting"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, waiting.ID); err != nil {
		t.Fatal(err)
	}
	if n := svc.RecoverCommitmentsAtStartup(ctx); n != 2 {
		t.Fatalf("recovery actions=%d", n)
	}
	var reasons []string
	rows, err := store.db.Query(`SELECT reason FROM wakeups WHERE commitment_id IN (?,?) ORDER BY reason`, openCommitment.ID, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var reason string
		if err := rows.Scan(&reason); err != nil {
			t.Fatal(err)
		}
		reasons = append(reasons, reason)
	}
	if len(reasons) != 2 || reasons[0] != "open_recovery" || reasons[1] != "user_input_reminder" {
		t.Fatalf("wake reasons=%v", reasons)
	}
}

func TestCommitmentOpenRecoveryExecutesSameCommitment(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-open-recovery", TenantID: p.TenantID, UserID: p.UserID, BotID: "bot_rec", SessionID: sess.ID, Title: "恢复任务", Request: "继续完成恢复任务"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeOpenCommitmentRecovery(ctx, store, c, Wakeup{ID: "wake_test_open2"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var got Commitment
	for time.Now().Before(deadline) {
		got, err = store.GetCommitment(ctx, c.ID)
		if err == nil && got.Status == CommitmentStatusCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.Status != CommitmentStatusCompleted || got.ExecutionEpoch != 1 {
		t.Fatalf("recovered commitment=%#v err=%v", got, err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitments WHERE tenant_id=? AND user_id=?`, p.TenantID, p.UserID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recovery created duplicate commitments: %d", count)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if msg.Metadata["commitment_id"] == c.ID && msg.Metadata["commitment_recovery"] == "1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("recovery continuation message missing")
	}
}

// A recovery post whose deterministic client key replays into a finished run
// must not be accepted as "already handled": the recovered commitment still
// needs a fresh turn, so the repost uses a new key.
func TestCommitmentRecoveryTurnRepostsWhenReplayHitsDeadRun(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	in := PostMessageInput{Content: "继续", ClientMessageID: "commitment-answer:c1:m1", Metadata: map[string]string{"bot_origin": "answer"}}
	first, err := svc.postCommitmentRecoveryTurn(ctx, p, inst.ID, sess.ID, in, "wake_same")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, err := store.GetRun(p.TenantID, p.UserID, inst.ID, first.ID)
		if err == nil && got.Status != RunStatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	second, err := svc.postCommitmentRecoveryTurn(ctx, p, inst.ID, sess.ID, in, "wake_same")
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || second.ID == first.ID {
		t.Fatalf("dead replay swallowed the recovery: first=%v second=%v", first.ID, second)
	}
}

func TestCommitmentAnswerRecoveryContinuesSameCommitment(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-answer-recovery", TenantID: p.TenantID, UserID: p.UserID, BotID: "bot_answer", SessionID: sess.ID, Title: "等待确认", Request: "确认后保存报告"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, "可以保存吗？", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.AnswerCommitmentQuestion(ctx, p, c.ID, "answer-1", "可以，保存为草稿"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var got Commitment
	for time.Now().Before(deadline) {
		got, err = store.GetCommitment(ctx, c.ID)
		if err == nil && got.Status == CommitmentStatusCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.Status != CommitmentStatusCompleted || got.ExecutionEpoch != 1 {
		t.Fatalf("answer-recovered commitment=%#v err=%v", got, err)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if msg.Metadata["commitment_id"] == c.ID && msg.Metadata["commitment_answer"] == "1" && strings.Contains(msg.Content, "可以，保存为草稿") {
			found = true
		}
	}
	if !found {
		t.Fatalf("answer continuation message missing")
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitments WHERE tenant_id=? AND user_id=?`, p.TenantID, p.UserID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("answer recovery duplicated commitments: %d", count)
	}
}

func TestCommitmentUserPauseProjection(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-pause"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-pause", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-pause")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, true, "用户要求暂停"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserPause || got.Blocker != "用户要求暂停" {
		t.Fatalf("paused commitment=%#v", got)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, false, ""); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusInProgress || got.WaitReason != CommitmentWaitNone {
		t.Fatalf("resumed commitment=%#v", got)
	}
}

func TestCommitmentPausedRunProjectsUserInput(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-paused-outcome"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-paused-outcome", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-paused-outcome")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusPaused), TaskOutcomeBlocked, "用户暂停"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("paused outcome commitment=%#v", got)
	}
}

func TestCommitmentCompletionEvidenceRecordedAtomically(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-evidence"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-evidence", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-evidence")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", CommitmentVerificationInput{
		Evidence:      "https://example.test/article/1",
		EvidenceClass: VerificationEvidenceHostObserved,
		Facts:         []string{"publish_confirmed: https://example.test/article/1"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted || got.UnverifiedReason != "" || !strings.Contains(got.Verification, "https://example.test/article/1") || !strings.Contains(got.Verification, VerificationEvidenceHostObserved) {
		t.Fatalf("verified commitment=%#v", got)
	}
	var verificationEvents int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='verification_passed'`, c.ID).Scan(&verificationEvents); err != nil {
		t.Fatal(err)
	}
	if verificationEvents != 1 {
		t.Fatalf("verification events=%d", verificationEvents)
	}
}

func TestCommitmentOpaqueEvidenceDoesNotCountAsHostVerification(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-opaque-evidence"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-opaque-evidence", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-opaque-evidence")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "模型说已经发好了", ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted || got.UnverifiedReason == "" || !strings.Contains(got.Verification, VerificationEvidenceUnscoped) {
		t.Fatalf("opaque evidence commitment=%#v", got)
	}
	var missing int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='verification_missing'`, c.ID).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 1 {
		t.Fatalf("verification missing events=%d", missing)
	}
}

func TestCommitmentNotificationSurvivesStoreReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-reopen-notice", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "补发通知", Request: "补发通知"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.QueueNotification(ctx, NotificationOutbox{CommitmentID: c.ID, TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, Kind: "final", Body: "任务已完成，重启后补发。", Payload: `{"instance_id":"` + inst.ID + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	svc2, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, reopened, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	svc2.processDueCommitmentNotifications(reopened)
	var status string
	if err := reopened.db.QueryRow(`SELECT status FROM notification_outbox WHERE id=?`, n.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "sent" {
		t.Fatalf("notification after reopen status=%s", status)
	}
	msgs, err := reopened.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if msg.Metadata["commitment_notification_id"] == n.ID && msg.Metadata["send_to_user"] == "任务已完成，重启后补发。" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reopened notification receipt missing")
	}
}

func TestCommitmentRecoveredFailureProjectionIsEpochFenced(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-recovery-failure"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch1, err := store.BeginExecution(ctx, c.ID, "run-interrupted", "maclawsrv", "worker-1", time.Hour)
	if err != nil || epoch1 != 1 {
		t.Fatalf("begin epoch=%d err=%v", epoch1, err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch1, string(RunStatusInterrupted), "", "process interrupted"); err != nil {
		t.Fatal(err)
	}
	if err := store.ProjectRecoveredRunOutcome(ctx, c.ID, epoch1, string(RunStatusFailed), TaskOutcomeBlocked, "interrupted by restart"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitManualReview || got.ExecutionHealth != CommitmentHealthDegraded {
		t.Fatalf("recovery projection=%#v", got)
	}
	if _, err := store.db.Exec(`UPDATE worker_leases SET expires_at=? WHERE commitment_id=? AND status='active'`, time.Now().Add(-time.Minute).Unix(), c.ID); err != nil {
		t.Fatal(err)
	}
	epoch2, err := store.BeginExecution(ctx, c.ID, "run-takeover", "maclawsrv", "worker-2", time.Hour)
	if err != nil || epoch2 != 2 {
		t.Fatalf("takeover epoch=%d err=%v", epoch2, err)
	}
	if err := store.ProjectRecoveredRunOutcome(ctx, c.ID, epoch1, string(RunStatusFailed), TaskOutcomeBlocked, "stale recovery"); !errors.Is(err, ErrStaleCommitmentEpoch) {
		t.Fatalf("stale recovery err=%v", err)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutionEpoch != 2 || got.Status != CommitmentStatusInProgress || got.ActiveRunID != "run-takeover" {
		t.Fatalf("stale recovery overwrote commitment=%#v", got)
	}
}

func TestResumeInterruptedRunBlocksOnUnknownDesktopSideEffect(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, p, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = updated
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "recover"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-unknown-side-effect"
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-unknown-side-effect", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "发布文章", Request: "发布文章"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute), Metadata: map[string]string{
		metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `"}`,
		metaRestartTrajectory: `{"entries":[{"role":"user","content":"发布文章"},{"role":"tool","content":"publish form open","tool_name":"desktop"}]}`,
	}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.FinishedDesktopStep("unused-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO desktop_step_journal(idempotency_key,run_id,step_no,tool,result,done) VALUES(?,?,?,?,?,?)`, runID+":publish", runID, 1, "desktop", "", 3); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(ctx); n != 0 {
		t.Fatalf("unknown side effect run resumed %d time(s)", n)
	}
	gotRun, err := store.GetRun(p.TenantID, p.UserID, inst.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.Status != RunStatusFailed {
		t.Fatalf("run after manual-review block=%#v", gotRun)
	}
	gotCommitment, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotCommitment.Status != CommitmentStatusWaiting || gotCommitment.WaitReason != CommitmentWaitManualReview {
		t.Fatalf("commitment after manual-review block=%#v", gotCommitment)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if strings.Contains(msg.Content, "结果不确定") {
			found = true
		}
	}
	if !found {
		t.Fatalf("manual-review notice missing")
	}
}

func TestExplicitCommitmentContinuationCanUseAnotherSessionSameBot(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-cross-session", TenantID: "tenant", UserID: "user", BotID: "bot", SessionID: "session-one", Request: "继续原任务"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{ID: "run-cross-session", TenantID: "tenant", UserID: "user", InstanceID: "inst", SessionID: "session-two", Metadata: map[string]string{"bot_id": "bot"}}
	svc := &Service{store: store}
	if !svc.shadowAttachCommitmentForContinuationRun(ctx, map[string]string{"commitment_id": c.ID, "bot_id": "bot"}, run) {
		t.Fatal("explicit commitment was not accepted")
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutionEpoch != 1 || got.ActiveRunID != run.ID {
		t.Fatalf("attached commitment=%#v", got)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("cross-session continuation duplicated commitments: %d", count)
	}
}

func TestDesktopStepWritesEpochFencedCheckpoint(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-step-checkpoint"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-step-checkpoint", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	store.checkpointFactProvider = func(ctx context.Context, runID string) map[string]string {
		return map[string]string{"browser_site": "CSDN", "session_token": "must-not-persist", "bad key": "drop"}
	}
	if _, _, err := store.RunDesktopStep(desktopbot.Step{RunID: "run-step-checkpoint", Tool: "email", Key: "publish-click"}, "publish", func() (string, error) {
		return "clicked", nil
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM checkpoints WHERE commitment_id=? AND execution_epoch=? AND last_completed_step=1`, c.ID, epoch).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("execution checkpoint count=%d", count)
	}
	var mustNotRepeat string
	if err := store.db.QueryRow(`SELECT must_not_repeat_json FROM checkpoints WHERE commitment_id=?`, c.ID).Scan(&mustNotRepeat); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustNotRepeat, "email:publish-click") {
		t.Fatalf("must_not_repeat=%q", mustNotRepeat)
	}
	var effectClass, stepStatus string
	if err := store.db.QueryRow(`SELECT effect_class,status FROM execution_steps WHERE run_id=? AND step_number=1`, "run-step-checkpoint").Scan(&effectClass, &stepStatus); err != nil {
		t.Fatal(err)
	}
	if effectClass != "non_idempotent" || stepStatus != "succeeded" {
		t.Fatalf("execution step class=%s status=%s", effectClass, stepStatus)
	}
	cp, err := store.LatestCommitmentCheckpoint(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.LastCompletedStep != 1 || !strings.Contains(cp.WhereWeAre, "email:publish-click") || !strings.Contains(commitmentRestartBrief(cp), "不得盲目重复") {
		t.Fatalf("latest checkpoint=%#v", cp)
	}
	if !strings.Contains(cp.ExternalRefs, `"browser_site":"CSDN"`) || strings.Contains(cp.ExternalRefs, "must-not-persist") || strings.Contains(cp.ExternalRefs, "bad key") {
		t.Fatalf("external refs=%q", cp.ExternalRefs)
	}
	if brief := commitmentRestartBrief(cp); !strings.Contains(brief, "browser_site=CSDN") {
		t.Fatalf("brief omitted external refs: %q", brief)
	}
}

func TestCommitmentResourceWaitProjection(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-resource-wait"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-resource-wait", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-resource-wait")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentResourceWait(ctx, lease.LeaseID, epoch, true, "screen busy; queue position 2"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusInProgress || got.WaitReason != CommitmentWaitResource || got.Blocker != "screen busy; queue position 2" {
		t.Fatalf("resource waiting commitment=%#v", got)
	}
	if err := store.SetCommitmentResourceWait(ctx, lease.LeaseID, epoch, false, "screen wait ended"); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WaitReason != CommitmentWaitNone || got.Blocker != "" {
		t.Fatalf("resource cleared commitment=%#v", got)
	}
	if err := store.SetCommitmentResourceWait(ctx, lease.LeaseID, epoch+1, true, "stale"); err != ErrStaleCommitmentEpoch {
		t.Fatalf("stale resource wait err=%v", err)
	}
	events, err := store.ListCommitmentEvents(ctx, c.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	types := []string{}
	for _, event := range events {
		types = append(types, event.Type)
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "resource_wait_started") || !strings.Contains(joined, "resource_wait_cleared") {
		t.Fatalf("resource events=%v", types)
	}
}

func TestCommitmentRestartBriefClassifiesEnvironmentRecovery(t *testing.T) {
	cp := CommitmentCheckpoint{CommitmentID: "commitment-env", ExternalRefs: `{"browser_login_page":"true","browser_site":"CSDN"}`}
	brief := commitmentRestartBrief(cp)
	if !strings.Contains(brief, "user_login_needed") || !strings.Contains(brief, "需要用户登录") {
		t.Fatalf("login recovery brief=%q", brief)
	}
	cp.ExternalRefs = `{"browser_site":"CSDN","browser_login_page":"false"}`
	brief = commitmentRestartBrief(cp)
	if !strings.Contains(brief, "recoverable") || !strings.Contains(brief, "重新 probe") {
		t.Fatalf("browser recovery brief=%q", brief)
	}
	cp.ExternalRefs = `{"longjob_id":"job-1","longjob_status":"running"}`
	brief = commitmentRestartBrief(cp)
	if !strings.Contains(brief, "longjob") || !strings.Contains(brief, "不要重新启动同一命令") {
		t.Fatalf("longjob recovery brief=%q", brief)
	}
	cp.ExternalRefs = `{}`
	brief = commitmentRestartBrief(cp)
	if !strings.Contains(brief, "rebuild_needed") {
		t.Fatalf("unknown environment brief=%q", brief)
	}
}

func TestCommitmentAcceptanceCriteriaGeneratedAndExtended(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := commitmentTestInput("msg-criteria")
	in.Request = "整理一份竞品分析报告\n必须包含价格和功能对比\n不要发布到外部平台"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, in)
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	var criteria []string
	if err := json.Unmarshal([]byte(c.AcceptanceCriteria), &criteria); err != nil {
		t.Fatalf("criteria json=%q err=%v", c.AcceptanceCriteria, err)
	}
	joined := strings.Join(criteria, "\n")
	if !strings.Contains(joined, "必须包含价格和功能对比") || !strings.Contains(joined, "不要发布到外部平台") {
		t.Fatalf("generated criteria=%v", criteria)
	}
	if err := store.AppendCommitmentRequirement(ctx, c.ID, "req-criteria-1", "补充：输出中文摘要", "safe_point"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	criteria = nil
	if err := json.Unmarshal([]byte(got.AcceptanceCriteria), &criteria); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(criteria, "\n")
	if !strings.Contains(joined, "用户补充要求：补充：输出中文摘要") {
		t.Fatalf("extended criteria=%v", criteria)
	}
}

func TestCommitmentAnswerReprioritizeAndCancelCommands(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-commands"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-commands", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReprioritizeCommitment(ctx, c.ID, 9, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, "确认发布吗？", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.AnswerCommitmentQuestion(ctx, c.ID, "msg-answer", "确认，但只发草稿"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != 9 || got.Status != CommitmentStatusInProgress || got.WaitReason != CommitmentWaitNone || got.OpenQuestion != "" {
		t.Fatalf("after answer/reprioritize=%#v", got)
	}
	if err := store.CancelCommitment(ctx, c.ID, "user", "用户改变主意"); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelCommitment(ctx, c.ID, "user", "用户改变主意"); err != nil {
		t.Fatalf("cancel should be idempotent: %v", err)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "cancelled" || got.ActiveRunID != "" {
		t.Fatalf("cancelled commitment=%#v", got)
	}
	var leaseStatus string
	if err := store.db.QueryRow(`SELECT status FROM worker_leases WHERE run_id=?`, "run-commands").Scan(&leaseStatus); err != nil {
		t.Fatal(err)
	}
	if leaseStatus != "cancelled" {
		t.Fatalf("lease status=%s", leaseStatus)
	}
	lease, err := store.LatestLeaseForRun(ctx, "run-commands")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), "", ""); !errors.Is(err, ErrStaleCommitmentEpoch) {
		t.Fatalf("late finish err=%v", err)
	}
}

func TestCompleteCommitmentMarksUnverifiedWaitingDone(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c, created, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-unverified-complete"))
	if err != nil || !created {
		t.Fatalf("CreateCommitmentIdempotent created=%v err=%v", created, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-unverified-1", "maclawsrv", "worker-1", 30*time.Second)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	lease, err := store.LatestLeaseForRun(ctx, "run-unverified-1")
	if err != nil {
		t.Fatalf("LatestLeaseForRun: %v", err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusPaused), TaskOutcomeUnverified, "payment result was not mechanically verified", "", "payment result was not mechanically verified"); err != nil {
		t.Fatalf("FinishExecutionLeaseWithVerification: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("expected waiting/user_input, got status=%s wait=%s", got.Status, got.WaitReason)
	}
	if got.UnverifiedReason != "payment result was not mechanically verified" {
		t.Fatalf("expected unverified_reason to be persisted on waiting commitment, got %q", got.UnverifiedReason)
	}
	if _, err := store.ScheduleWakeup(ctx, c.ID, "reminder-key-1", "waiting_reminder", `{}`, time.Now().Add(30*time.Minute)); err != nil {
		t.Fatalf("ScheduleWakeup: %v", err)
	}

	if err := store.CompleteCommitment(ctx, c.ID, "user", "confirmed_completed_by_user"); err != nil {
		t.Fatalf("CompleteCommitment: %v", err)
	}
	if err := store.CompleteCommitment(ctx, c.ID, "user", "confirmed_completed_by_user"); err != nil {
		t.Fatalf("CompleteCommitment should be idempotent: %v", err)
	}
	done, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment after complete: %v", err)
	}
	if done.Status != CommitmentStatusCompleted || done.WaitReason != CommitmentWaitNone || done.UnverifiedReason != "" || done.CompletedAt.IsZero() || !done.NextWakeAt.IsZero() {
		t.Fatalf("expected completed commitment with cleared unverified_reason and wakeups, got %#v", done)
	}
	var pendingWakeups int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND status IN ('pending','claimed')`, c.ID).Scan(&pendingWakeups); err != nil {
		t.Fatalf("count pending wakeups: %v", err)
	}
	if pendingWakeups != 0 {
		t.Fatalf("expected all pending wakeups cancelled on CompleteCommitment, got %d", pendingWakeups)
	}
}

func TestCommitmentMetricsSnapshotAndPriorityProjection(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := commitmentTestInput("msg-metrics")
	c, created, err := store.CreateCommitmentIdempotent(ctx, in)
	if err != nil || !created {
		t.Fatalf("create created=%v err=%v", created, err)
	}
	if _, created, err = store.CreateCommitmentIdempotent(ctx, in); err != nil || created {
		t.Fatalf("retry created=%v err=%v", created, err)
	}
	low, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-metrics-low", TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, SessionID: c.SessionID, Request: "低优先级任务", Priority: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReprioritizeCommitment(ctx, low.ID, 10, "admin"); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListCommitments(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 2 || items[0].ID != low.ID {
		t.Fatalf("priority projection order=%#v", items)
	}
	metrics, err := store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.CommitmentsCreatedTotal != 2 || metrics.IngressMessageRetriesTotal != 1 || metrics.OpenCommitments != 2 {
		t.Fatalf("metrics=%#v", metrics)
	}
	if metrics.ForgottenOpenCommitments != 2 {
		t.Fatalf("open commitments without wake/lease should be visible in metrics: %#v", metrics)
	}
	if _, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":metrics-wake", "open_recovery", `{}`, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	metrics, err = store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.PendingWakeups != 1 || metrics.ForgottenOpenCommitments != 1 {
		t.Fatalf("metrics after wake=%#v", metrics)
	}
}

func TestPausedCommitmentRestartDefersAndUserResumeRecovers(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	executor := &blockingAsyncExecutor{started: make(chan struct{})}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, p, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = updated
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "paused"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-paused-restart", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "暂停后继续", Request: "整理报告"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-paused-restart"
	epoch, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, true, "用户要求暂停"); err != nil {
		t.Fatal(err)
	}
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute), Metadata: map[string]string{
		metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `"}`,
		metaRestartTrajectory: `{"entries":[{"role":"user","content":"整理报告"},{"role":"tool","content":"资料已经收集","tool_name":"desktop"}]}`,
	}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileCommitmentLeasesAtStartup(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(ctx); n != 0 {
		t.Fatalf("user-paused run auto-resumed %d time(s)", n)
	}
	gotRun, err := store.GetRun(p.TenantID, p.UserID, inst.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.Status != RunStatusInterrupted {
		t.Fatalf("user-paused run changed before resume: %#v", gotRun)
	}
	gotCommitment, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotCommitment.Status != CommitmentStatusWaiting || gotCommitment.WaitReason != CommitmentWaitUserPause {
		t.Fatalf("user pause lost across restart: %#v", gotCommitment)
	}
	out, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatalf("resume paused commitment: %v", err)
	}
	if out.Outcome != "resumed" {
		t.Fatalf("resume outcome=%+v", out)
	}
	select {
	case <-executor.started:
	case <-time.After(2 * time.Second):
		t.Fatal("paused commitment recovery did not start execution")
	}
	gotRun, err = store.GetRun(p.TenantID, p.UserID, inst.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.Status != RunStatusRunning {
		t.Fatalf("resumed run status=%#v", gotRun)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		gotCommitment, err = store.GetCommitment(ctx, c.ID)
		if err == nil && gotCommitment.ExecutionEpoch == epoch+1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gotCommitment.Status != CommitmentStatusInProgress || gotCommitment.WaitReason != CommitmentWaitNone || gotCommitment.ExecutionEpoch != epoch+1 {
		t.Fatalf("commitment after user resume=%#v err=%v", gotCommitment, err)
	}
}

func TestPausedCommitmentResumeReportsInProgressWhenRestartAdmissionClaimed(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	executor := &blockingAsyncExecutor{started: make(chan struct{})}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateInstance(ctx, p, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = updated
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "paused"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-paused-restart-claimed", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "暂停后继续", Request: "整理报告"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-paused-restart-claimed"
	epoch, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, true, "用户要求暂停"); err != nil {
		t.Fatal(err)
	}
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute), Metadata: map[string]string{
		metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `"}`,
		metaRestartTrajectory: `{"entries":[{"role":"user","content":"整理报告"},{"role":"tool","content":"资料已经收集","tool_name":"desktop"}]}`,
	}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileCommitmentLeasesAtStartup(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// A startup recovery admission has already claimed this interrupted run. The
	// user's click must observe resume_in_progress rather than admit a second
	// continuation for the same run.
	svc.restartResumeClaims.Store(runID, struct{}{})
	defer svc.restartResumeClaims.Delete(runID)
	st, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Outcome != "resume_in_progress" {
		t.Fatalf("outcome=%q", st.Outcome)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusInProgress || got.WaitReason != CommitmentWaitNone {
		t.Fatalf("claimed resume projection=%#v", got)
	}
	select {
	case <-executor.started:
		t.Fatal("user resume admitted a duplicate execution while startup recovery held the claim")
	default:
	}
}

func TestPauseCommitmentDurableProjectionIsIdempotentAcrossLiveResume(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	executor := &blockingAsyncExecutor{started: make(chan struct{})}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "live pause"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.PostMessageAsync(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "整理报告", Metadata: map[string]string{"client_message_id": "msg-live-pause"}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-executor.started:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not start")
	}
	c, err := store.CommitmentForRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.PauseCommitment(ctx, p, c.ID, "用户要求暂停", 0)
	if err != nil {
		t.Fatalf("pause commitment: %v", err)
	}
	if !st.Paused || st.TimeoutSec != 0 || st.ExpiresAt != nil || st.OnTimeout != "hold" {
		t.Fatalf("commitment pause state=%+v", st)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserPause || got.Blocker != "用户要求暂停" {
		t.Fatalf("durable pause projection=%#v", got)
	}
	var pausedEvents int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='user_paused'`, c.ID).Scan(&pausedEvents); err != nil {
		t.Fatal(err)
	}
	if pausedEvents != 1 {
		t.Fatalf("duplicate user_paused events=%d", pausedEvents)
	}
	out, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatalf("resume commitment: %v", err)
	}
	if out.Outcome != "resumed" {
		t.Fatalf("live resume outcome=%+v", out)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusInProgress || got.WaitReason != CommitmentWaitNone || got.Blocker != "" {
		t.Fatalf("durable resume projection=%#v", got)
	}
	var resumedEvents int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='user_resumed'`, c.ID).Scan(&resumedEvents); err != nil {
		t.Fatal(err)
	}
	if resumedEvents != 1 {
		t.Fatalf("duplicate user_resumed events=%d", resumedEvents)
	}
}

func TestInterruptedFinishPreservesExplicitUserPause(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-paused-interrupted"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-paused-interrupted", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-paused-interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, true, "用户要求暂停"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusInterrupted), "", "interrupted: service restarted while the run was in progress"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserPause || got.Blocker != "用户要求暂停" || got.ActiveRunID != "run-paused-interrupted" {
		t.Fatalf("interrupted finish overwrote user pause=%#v", got)
	}
}

func newCommitmentControlPlaneTestService(t *testing.T) (*SQLiteStore, *Service, Principal, Instance, Session) {
	t.Helper()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	executor := &blockingAsyncExecutor{started: make(chan struct{})}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "control pause"})
	if err != nil {
		t.Fatal(err)
	}
	return store, svc, p, *inst, *sess
}

func TestExternalJobCommitmentCanPauseAndResumeWithoutActiveRun(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newCommitmentControlPlaneTestService(t)
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-external-pause", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "训练模型", Request: "训练模型并告诉我结果"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-external-pause"
	epoch, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeRunning, ""); err != nil {
		t.Fatal(err)
	}
	wakeAt := time.Now().UTC().Add(time.Hour)
	wake, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":external-pause-test", "external_job", `{"job_id":"job-1","run_id":"`+runID+`"}`, wakeAt)
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.PauseCommitment(ctx, p, c.ID, "先别继续", 0)
	if err != nil {
		t.Fatalf("pause external commitment: %v", err)
	}
	if !st.Paused || !st.Held || st.TimeoutSec != 0 || st.ExpiresAt != nil || st.OnTimeout != "hold" {
		t.Fatalf("control-plane pause state=%+v", st)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserPause || got.Blocker != "先别继续" {
		t.Fatalf("paused external projection=%#v", got)
	}
	if !svc.CommitmentUserPausedForRun(runID) {
		t.Fatal("external-job watcher read model did not observe user pause")
	}
	handlerCalled := make(chan struct{}, 1)
	svc.CommitmentWakeupHandler = func(context.Context, Commitment, Wakeup) error {
		handlerCalled <- struct{}{}
		return nil
	}
	if err := svc.handleCommitmentWakeup(ctx, store, got, wake); !errors.Is(err, errCommitmentUserPauseDeferred) {
		t.Fatalf("paused wakeup err=%v", err)
	}
	select {
	case <-handlerCalled:
		t.Fatal("paused external wakeup executed its host handler")
	default:
	}
	out, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatalf("resume external commitment: %v", err)
	}
	if out.Outcome != "resumed" {
		t.Fatalf("resume outcome=%+v", out)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitExternalJob || got.Blocker != "" {
		t.Fatalf("resumed external projection=%#v", got)
	}
	if svc.CommitmentUserPausedForRun(runID) {
		t.Fatal("external-job watcher read model still paused after resume")
	}
	select {
	case <-handlerCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("resume did not reactivate the durable external-job wakeup")
	}
}

func TestExternalJobFinishPreservesUserPauseAndResumeRestoresExternalWait(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newCommitmentControlPlaneTestService(t)
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-external-finish-pause", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "训练模型", Request: "训练模型并告诉我结果"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "run-external-finish-pause"
	epoch, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentUserPause(ctx, lease.LeaseID, epoch, true, "用户要求暂停"); err != nil {
		t.Fatal(err)
	}
	completed := time.Now()
	run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusSucceeded, StartedAt: completed.Add(-time.Minute), CompletedAt: &completed, Metadata: map[string]string{TaskOutcomeKey: TaskOutcomeRunning}}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":external-finish-pause", "external_job", `{"job_id":"job-2","run_id":"`+runID+`"}`, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeRunning, ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserPause || got.ActiveRunID != runID {
		t.Fatalf("external-job finish overwrote user pause=%#v", got)
	}
	out, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatalf("resume terminal external commitment: %v", err)
	}
	if out.Outcome != "resumed" {
		t.Fatalf("resume outcome=%+v", out)
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitExternalJob {
		t.Fatalf("terminal external resume projection=%#v", got)
	}
}

func TestScheduleCommitmentProjectionIsStableAndPauseAware(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	wake := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	in := ScheduleCommitmentProjectionInput{TaskID: "task-1", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "早报", Request: "每天早上生成早报", NextWakeAt: wake}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != ScheduleCommitmentID("task-1") || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitTimer {
		t.Fatalf("commitment=%#v", c)
	}
	if !c.NextWakeAt.Equal(wake) {
		t.Fatalf("wake=%s want %s", c.NextWakeAt, wake)
	}
	again, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil || again.ID != c.ID {
		t.Fatalf("upsert again=%#v err=%v", again, err)
	}
	if err := store.SetCommitmentUserPauseControl(ctx, c.ID, c.ExecutionEpoch, true, "user_pause"); err != nil {
		t.Fatal(err)
	}
	updated, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != CommitmentStatusWaiting || updated.WaitReason != CommitmentWaitUserPause {
		t.Fatalf("schedule update revoked user pause: %#v", updated)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	durable, err := reopened.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if durable.WaitReason != CommitmentWaitUserPause {
		t.Fatalf("durable=%#v", durable)
	}
}

func TestScheduleProjectionPreservesSupplementsUntilScheduleEdited(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	in := ScheduleCommitmentProjectionInput{TaskID: "task-spec", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "早报", Request: "每天早上生成早报", NextWakeAt: time.Now().UTC().Add(time.Hour)}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCommitmentRequirement(ctx, c.ID, "req-1", "只统计本月", "safe_point"); err != nil {
		t.Fatal(err)
	}
	again, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(again.CurrentSpec, "只统计本月") {
		t.Fatalf("passive projection erased supplement: %q", again.CurrentSpec)
	}
	in.Request = "每天早上生成销售早报"
	edited, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if edited.OriginalRequest != in.Request || edited.CurrentSpec != in.Request || strings.Contains(edited.CurrentSpec, "只统计本月") {
		t.Fatalf("edited schedule did not reset base spec: %#v", edited)
	}
}

func TestScheduleCommitmentSuccessfulOccurrenceReopensTimerWait(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{TaskID: "task-2", TenantID: "tenant", UserID: "user", BotID: "bot", Title: "巡检", Request: "每小时巡检", NextWakeAt: time.Now().UTC().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-sched-1", "maclawsrv", "worker-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-sched-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), "", "", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	finished, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != CommitmentStatusCompleted {
		t.Fatalf("finished=%#v", finished)
	}
	if err := store.ReopenScheduleCommitmentAfterRun(ctx, c.ID, epoch); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status != CommitmentStatusWaiting || reopened.WaitReason != CommitmentWaitTimer || reopened.ActiveRunID != "" || !reopened.CompletedAt.IsZero() {
		t.Fatalf("reopened=%#v", reopened)
	}
}

func TestScheduleOccurrencesAttachToOneSeriesCommitment(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	meta := map[string]string{"bot_id": "bot", "schedule_task": "task-9", botTaskMetaKey: "每小时巡检"}
	firstMsg := Message{ID: "msg-first"}
	firstRun := Run{ID: "run-first", Metadata: map[string]string{"bot_id": "bot"}}
	svc.shadowCreateCommitmentForRun(ctx, Principal{TenantID: "tenant", UserID: "user"}, "inst", "session-1", "每小时巡检", meta, firstMsg, firstRun)
	first, err := store.CommitmentForRun(ctx, "run-first")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != ScheduleCommitmentID("task-9") || first.SessionID != "session-1" {
		t.Fatalf("first=%#v", first)
	}
	secondMsg := Message{ID: "msg-second"}
	secondRun := Run{ID: "run-second", Metadata: map[string]string{"bot_id": "bot"}}
	svc.shadowCreateCommitmentForRun(ctx, Principal{TenantID: "tenant", UserID: "user"}, "inst", "session-2", "每小时巡检", meta, secondMsg, secondRun)
	second, err := store.CommitmentForRun(ctx, "run-second")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Fatalf("occurrences diverged first=%s second=%s", first.ID, second.ID)
	}
}

func TestProjectTerminalRunOutcomeForWaitingCommitment(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-external-adopt", TenantID: p.TenantID, UserID: p.UserID, BotID: "bot", SessionID: sess.ID, Request: "安装并验证工具"})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-source", "maclawsrv", "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-source")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeRunning, "", CommitmentVerificationInput{}); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	outcomeRun := Run{ID: "run-outcome", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusSucceeded, StartedAt: finished.Add(-time.Minute), CompletedAt: &finished, Metadata: map[string]string{TaskOutcomeKey: TaskOutcomeDone}}
	if err := store.SaveRun(outcomeRun); err != nil {
		t.Fatal(err)
	}
	projected, err := svc.ProjectTerminalRunOutcomeForWaitingCommitment(ctx, c.ID, outcomeRun.ID)
	if err != nil || !projected {
		t.Fatalf("projected=%v err=%v", projected, err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted || got.WaitReason != CommitmentWaitNone {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestOpenRecoveryClosesWhenInstanceIsGone(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-open-instance-gone", TenantID: p.TenantID, UserID: p.UserID, BotID: "bot", SessionID: sess.ID, Request: "继续任务"})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`DELETE FROM as_instances WHERE k=?`, inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.executeOpenCommitmentRecovery(ctx, store, c, Wakeup{ID: "wake-open-gone", CommitmentID: c.ID}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "failed_unrecoverable" {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestQuestionAnswerRecoveryClosesWhenSessionIsGone(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-answer-session-gone"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusInProgress, CommitmentWaitNone, c.ID); err != nil {
		t.Fatal(err)
	}
	c.Status = CommitmentStatusInProgress
	if err := svc.executeQuestionAnsweredRecovery(ctx, store, c, Wakeup{ID: "wake-answer-gone", CommitmentID: c.ID, Payload: `{"answer":"继续"}`}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "failed_unrecoverable" {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestForwardPathRecoverySchedulesWaitingAndExternalEdges(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	mk := func(id, wait string) Commitment {
		c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-" + id, TenantID: "tenant", UserID: "user", BotID: "bot", SessionID: "session", Request: "task " + id})
		if err != nil || !ok {
			t.Fatalf("create %s ok=%v err=%v", id, ok, err)
		}
		if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, wait, c.ID); err != nil {
			t.Fatal(err)
		}
		c.Status, c.WaitReason = CommitmentStatusWaiting, wait
		return c
	}
	mk("user", CommitmentWaitUserInput)
	mk("manual", CommitmentWaitManualReview)
	mk("external", CommitmentWaitExternalJob)
	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 3 {
		t.Fatalf("actions=%d", actions)
	}
	var reminders, external, recovery int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE reason='user_input_reminder' AND status='pending'`).Scan(&reminders); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE reason='external_job' AND status='pending'`).Scan(&external); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE reason='open_recovery' AND status='pending'`).Scan(&recovery); err != nil {
		t.Fatal(err)
	}
	if reminders != 1 || external != 1 || recovery != 1 {
		t.Fatalf("reminders=%d external=%d recovery=%d", reminders, external, recovery)
	}
}

func TestForwardPathRecoveryClosesExpiredWaitingDespiteFutureReminder(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-expired-with-future-reminder"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, old, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ScheduleWakeup(ctx, c.ID, c.ID+":future-reminder", "user_input_reminder", `{}`, time.Now().UTC().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// A contradictory waiting row that still has a live execution lease is not
	// person-only waiting yet; expiry must not cancel work underneath the owner.
	leased, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-expired-with-live-lease"))
	if err != nil || !ok {
		t.Fatalf("create leased ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, leased.ID, "run-expired-live-lease", "maclawsrv", "worker", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, old, leased.ID); err != nil {
		t.Fatal(err)
	}
	if actions := svc.recoverCommitmentsMissingForwardPath(ctx, store, time.Now().UTC(), 20); actions != 1 {
		t.Fatalf("actions=%d", actions)
	}
	leasedGot, err := store.GetCommitment(ctx, leased.ID)
	if err != nil {
		t.Fatal(err)
	}
	if leasedGot.Status != CommitmentStatusWaiting {
		t.Fatalf("leased commitment=%#v", leasedGot)
	}
	notice := NotificationOutbox{ID: "notice:lease-veto-test", CommitmentID: leased.ID, TenantID: leased.TenantID, UserID: leased.UserID, BotID: leased.BotID, Kind: "closed", Body: "should not be queued"}
	if err := store.CloseCommitmentExpiredWaiting(ctx, leased.ID, "maclawsrv", "test close", notice); !errors.Is(err, ErrCommitmentLeaseHeld) {
		t.Fatalf("close with live lease err=%v", err)
	}
	var vetoNotices int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM notification_outbox WHERE id='notice:lease-veto-test'`).Scan(&vetoNotices); err != nil {
		t.Fatal(err)
	}
	if vetoNotices != 0 {
		t.Fatalf("lease-vetoed close queued notice")
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "expired_waiting" {
		t.Fatalf("commitment=%#v", got)
	}
	var pending int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND status IN ('pending','claimed')`, c.ID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("future reminder still pending: %d", pending)
	}
}

func TestExpiredManualReviewWaitingClosesInsteadOfRemindingForever(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-expired-manual"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	old := time.Now().UTC().Add(-commitmentWaitingCloseAfter - time.Hour).Unix()
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,blocker=?,updated_at=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitManualReview, "相同参数已经执行成功，停止重复", old, c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeUserInputReminder(ctx, store, c, Wakeup{ID: "wake-expired", CommitmentID: c.ID}); err != nil {
		t.Fatal(err)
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
}

func TestContinuationRunAttachesThroughSourceRunLease(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c, _, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-source-continuation"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run-source-original", "maclawsrv", "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-source-original")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeRunning, "", CommitmentVerificationInput{}); err != nil {
		t.Fatal(err)
	}
	run := Run{ID: "run-outcome-continuation", TenantID: "tenant", UserID: "user", InstanceID: "inst", SessionID: "session", Metadata: map[string]string{"bot_id": "bot"}}
	svc := &Service{store: store}
	if !svc.shadowAttachCommitmentForContinuationRun(ctx, map[string]string{"source_run_id": "run-source-original", "bot_id": "bot"}, run) {
		t.Fatal("source-run continuation was not accepted")
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutionEpoch != 2 || got.ActiveRunID != run.ID {
		t.Fatalf("attached commitment=%#v", got)
	}
}

func TestManualReviewAutoRecoveryIsOneShotThenFallsBackToReminder(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, commitmentTestInput("msg-manual-one-shot"))
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,open_question='' WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitManualReview, c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.ensureManualReviewRecovery(ctx, store, c, 0) {
		t.Fatal("first manual-review recovery was not scheduled")
	}
	if _, err := store.db.Exec(`UPDATE wakeups SET status='fired' WHERE commitment_id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCommitmentEvent(ctx, c.ID, "recovery_started", "maclawsrv", `{}`); err != nil {
		t.Fatal(err)
	}
	if svc.ensureManualReviewRecovery(ctx, store, c, 0) {
		t.Fatal("manual-review recovery was scheduled a second time")
	}
	if !svc.ensureWaitingCommitmentReminder(ctx, store, c, 0) {
		t.Fatal("manual review did not fall back to a bounded user reminder")
	}
}

func TestManualReviewRecoveryStartsContinuation(t *testing.T) {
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
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-manual-recovery-run", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Request: "继续被中断的任务"})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=?,open_question='' WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitManualReview, c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeOpenCommitmentRecovery(ctx, store, c, Wakeup{ID: "wake-manual", CommitmentID: c.ID}); err != nil {
		t.Fatal(err)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if strings.Contains(msg.Content, "系统正在复核这项中断的任务") {
			found = true
		}
	}
	if !found {
		t.Fatal("manual-review recovery continuation message missing")
	}
	var events int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, c.ID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("recovery events=%d", events)
	}
}
