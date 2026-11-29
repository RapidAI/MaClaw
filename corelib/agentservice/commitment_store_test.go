package agentservice

import (
	"context"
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
	var unverified string
	if err := store.db.QueryRow(`SELECT id,unverified_reason FROM commitments WHERE tenant_id=? AND user_id=?`, p.TenantID, p.UserID).Scan(&c.ID, &unverified); err != nil {
		t.Fatal(err)
	}
	if unverified == "" {
		t.Fatalf("completion without host evidence must record unverified_reason")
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
	if err := svc.executeOpenCommitmentRecovery(ctx, store, c); err != nil {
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
	if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "https://example.test/article/1", ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != CommitmentStatusCompleted || got.UnverifiedReason != "" || !strings.Contains(got.Verification, "https://example.test/article/1") {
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
	cp, err := store.LatestCommitmentCheckpoint(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.LastCompletedStep != 1 || !strings.Contains(cp.WhereWeAre, "email:publish-click") || !strings.Contains(commitmentRestartBrief(cp), "不得盲目重复") {
		t.Fatalf("latest checkpoint=%#v", cp)
	}
}
