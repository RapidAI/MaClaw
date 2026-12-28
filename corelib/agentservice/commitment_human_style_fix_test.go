package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestWorkerDelegateSessionSuppressesDirectFinalNotification(t *testing.T) {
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

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Bot"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "worker",
		Metadata: map[string]string{"client_session_key": "bot_worker#xdel-note_123"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_xdel_1",
		TenantID:  tenant.ID,
		UserID:    user.ID,
		BotID:     "bot_worker",
		SessionID: sess.ID,
		Title:     "转发主人通知",
		Request:   "转发主人通知：桌面恢复了（你是这件事的执行者：不要用 action=say）",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=? WHERE id=?`, CommitmentStatusCompleted, c.ID); err != nil {
		t.Fatal(err)
	}
	run := &Run{
		ID:         "run_worker_1",
		TenantID:   tenant.ID,
		UserID:     user.ID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusSucceeded,
	}
	svc.queueCommitmentRunNotification(store, WorkerLease{CommitmentID: c.ID}, run)

	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM notification_outbox WHERE commitment_id=?`, c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 direct notifications for xdel worker session, got %d", count)
	}
}

func TestExecuteUserInputReminderNeverSendsZeroInfoFiller(t *testing.T) {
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

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Bot"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "dm"})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_wait_1",
		TenantID:  tenant.ID,
		UserID:    user.ID,
		BotID:     "bot_1",
		SessionID: sess.ID,
		Title:     "更新 v1.0.0 发布页说明",
		Request:   "更新 v1.0.0 发布页说明",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeUserInputReminder(ctx, store, c, Wakeup{ID: "wake_1"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM notification_outbox WHERE commitment_id=?`, c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 reminder notifications when no OpenQuestion and no PendingAsk, got %d", count)
	}
}

func TestExpiredUnaskedHubDispatchDoesNotSend72hClosureNotice(t *testing.T) {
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

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Bot"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "xdel",
		Metadata: map[string]string{"client_session_key": "bot_2#xdel-note_old"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_old_xdel",
		TenantID:  tenant.ID,
		UserID:    user.ID,
		BotID:     "bot_2",
		SessionID: sess.ID,
		Title:     "内部转发",
		Request:   "内部转发",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().UTC().Add(-80 * time.Hour).Unix()
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=?, updated_at=?, created_at=? WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitUserInput, oldTS, oldTS, c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeUserInputReminder(ctx, store, c, Wakeup{ID: "wake_old"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM notification_outbox WHERE commitment_id=?`, c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 expiry notifications for unasked xdel commitment, got %d", count)
	}
}
