package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func newScheduleRecoveryTestService(t *testing.T) (*Service, *SQLiteStore, Principal, string, string) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{
		DataRoot:    t.TempDir(),
		TokenSecret: "test-token-secret-0123456789012345",
	}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant 1"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User 1"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "initial-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{
		Name:     "paper-bot",
		Metadata: map[string]string{"hub_bot": "1", "hub_desktop_bot": "bot-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "sched"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, store, p, inst.ID, sess.ID
}

func TestUpsertScheduleCommitmentPreservesActiveOccurrenceWaits(t *testing.T) {
	_, store, p, _, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()
	taskID := "task-daily-paper"
	in := ScheduleCommitmentProjectionInput{
		TaskID:     taskID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "daily-paper-publish",
		Request:    "每天 08:00 发布热门论文",
		NextAction: "waiting for timer daily-paper-publish",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	}
	c, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an occurrence parking on CommitmentWaitRecheck (e.g. desktop offline).
	if err := store.SetCommitmentWait(ctx, c.ID, c.ExecutionEpoch, CommitmentWaitRecheck, "waiting for the machine to come back", "远程桌面暂时连不上"); err != nil {
		t.Fatal(err)
	}

	// A passive sync (triggered when any other timer fires) must NOT wipe recheck back to timer.
	after, err := store.UpsertScheduleCommitment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != CommitmentStatusWaiting || after.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("passive sync overwrote recheck wait: status=%s wait=%s", after.Status, after.WaitReason)
	}
	if after.OpenQuestion != "远程桌面暂时连不上" {
		t.Fatalf("passive sync wiped open_question: %q", after.OpenQuestion)
	}

	// Explicit pause must still transition to user_pause.
	inPaused := in
	inPaused.Paused = true
	paused, err := store.UpsertScheduleCommitment(ctx, inPaused)
	if err != nil {
		t.Fatal(err)
	}
	if paused.WaitReason != CommitmentWaitUserPause {
		t.Fatalf("explicit pause did not apply: wait=%s", paused.WaitReason)
	}
}

func TestLLMCredentialFailureParksAndResumesOnUpdateUserConfig(t *testing.T) {
	svc, store, p, instID, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()

	taskID := "task-llm-401"
	c, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     taskID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "daily-paper-publish",
		Request:    "每天发布论文",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	run := Run{
		ID:         "run-401",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusFailed,
		Error:      "LLM call failed: 模型服务 认证失败，API Key 无效或已过期，请重新登录 (HTTP 401)：invalid access token",
		Metadata:   map[string]string{"schedule_task": taskID},
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	svc.finishCommitmentForRun(&run)

	parked, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if parked.Status != CommitmentStatusWaiting || parked.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("expected waiting+recheck after 401, got status=%s wait=%s", parked.Status, parked.WaitReason)
	}
	hasWake, err := store.HasPendingConditionRecheckWakeup(ctx, c.ID, CommitmentConditionLLMCredential)
	if err != nil || !hasWake {
		t.Fatalf("expected pending llm_credential recheck wakeup, has=%v err=%v", hasWake, err)
	}

	// An unrelated config update (same LLM credentials) must NOT spuriously resume.
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "initial-key",
		MaclawLLMModel: "test-model",
		Language:       "en",
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("unrelated config update should not resume llm_credential commitment, got count=%d", count)
	}

	// Simulate GUI syncing recovered LLM credentials via UpdateUserConfig.
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "fresh-valid-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}

	// Verify recovery_started event was emitted for the parked commitment.
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("expected UpdateUserConfig to trigger recovery_started for parked llm_credential commitment")
	}
}

func TestDesktopOfflineFailureParksAndReopensScheduleAfterRecovery(t *testing.T) {
	svc, store, p, instID, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()

	taskID := "task-desktop-offline"
	c, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     taskID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "daily-paper-publish",
		Request:    "每天发布论文",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	run := Run{
		ID:         "run-offline",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusPaused,
		Metadata: map[string]string{
			"schedule_task":   taskID,
			TaskOutcomeKey:    TaskOutcomeBlocked,
			"outcome_blocker": "desktop_offline",
		},
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	svc.finishCommitmentForRun(&run)

	parked, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if parked.Status != CommitmentStatusWaiting || parked.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("expected waiting+recheck after desktop_offline, got status=%s wait=%s", parked.Status, parked.WaitReason)
	}
	hasWake, err := store.HasPendingConditionRecheckWakeup(ctx, c.ID, CommitmentConditionDesktopOffline)
	if err != nil || !hasWake {
		t.Fatalf("expected pending desktop_offline recheck wakeup, has=%v err=%v", hasWake, err)
	}

	// Simulate a recovery run finishing with RunStatusSucceeded even without schedule_task in metadata.
	recRun := Run{
		ID:         "run-recovered",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusSucceeded,
		Metadata:   map[string]string{},
	}
	if err := store.SaveRun(recRun); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, recRun.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	svc.finishCommitmentForRun(&recRun)

	reopened, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status != CommitmentStatusWaiting || reopened.WaitReason != CommitmentWaitTimer {
		t.Fatalf("expected recovered schedule commitment to return to waiting+timer, got status=%s wait=%s", reopened.Status, reopened.WaitReason)
	}
}

func TestSucceededSiblingRunResumesParkedLLMCredentialCommitment(t *testing.T) {
	svc, store, p, instID, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()

	// Park commitment A on llm_credential after a 401 failure.
	cA, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     "task-parked-401",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "daily-paper-publish",
		Request:    "每天发布论文",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	run401 := Run{
		ID:         "run-sibling-401",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusFailed,
		Error:      "LLM call failed: HTTP 401 invalid access token",
		Metadata:   map[string]string{"schedule_task": "task-parked-401"},
	}
	if err := store.SaveRun(run401); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, cA.ID, run401.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	svc.finishCommitmentForRun(&run401)

	// Now a sibling commitment B for the same user succeeds (proving LLM credentials work again).
	cB, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-sibling-ok",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot-2",
		SessionID: sessID,
		Title:     "other task",
		Request:   "do something",
	})
	if err != nil || !ok {
		t.Fatalf("create sibling commitment ok=%v err=%v", ok, err)
	}
	runOK := Run{
		ID:         "run-sibling-ok",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusSucceeded,
		Metadata:   map[string]string{},
	}
	if err := store.SaveRun(runOK); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, cB.ID, runOK.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	svc.finishCommitmentForRun(&runOK)

	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, cA.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("expected sibling succeeded run to auto-resume parked llm_credential commitment")
	}
}

func TestScheduledRunInterruptedByRestartStaysSilentAndReturnsToTimerWait(t *testing.T) {
	svc, store, p, instID, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()

	taskID := "task-verify-online-update"
	c, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     taskID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "verify-online-update",
		Request:    "例行检查在线更新",
		NextWakeAt: time.Now().UTC().Add(30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	run := Run{
		ID:         "run-sched-restart",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: instID,
		SessionID:  sessID,
		Status:     RunStatusInterrupted,
		Error:      runInterruptedError,
		Metadata: map[string]string{
			"bot_origin":    "schedule",
			"schedule_task": taskID,
		},
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", "worker-1", 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	svc.endInterrupted(p, run, restartNoticeStopped)

	msgs, err := store.ListMessages(sessID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Role == MessageRoleAssistant {
			t.Fatalf("scheduled restart interruption must not spam user chat, got: %q", m.Content)
		}
	}

	after, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != CommitmentStatusWaiting || after.WaitReason != CommitmentWaitTimer {
		t.Fatalf("expected recurring schedule to return to waiting/timer after restart, got status=%s wait=%s", after.Status, after.WaitReason)
	}
}

func TestUserInputReminderSelfHealsRestartStuckScheduleAndHumanizesBlocker(t *testing.T) {
	svc, store, p, _, sessID := newScheduleRecoveryTestService(t)
	ctx := context.Background()

	taskID := "task-stuck-restart"
	c, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     taskID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sessID,
		Title:      "verify-online-update",
		Request:    "例行检查在线更新",
		NextWakeAt: time.Now().UTC().Add(30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentWait(ctx, c.ID, c.ExecutionEpoch, CommitmentWaitManualReview, "waiting for review", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET blocker=? WHERE id=?`, "interrupted by restart", c.ID); err != nil {
		t.Fatal(err)
	}
	stuck, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.executeUserInputReminder(ctx, store, stuck, Wakeup{ID: "wk-1"}); err != nil {
		t.Fatal(err)
	}
	healed, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if healed.Status != CommitmentStatusWaiting || healed.WaitReason != CommitmentWaitTimer {
		t.Fatalf("expected stuck schedule to self-heal to waiting/timer, got status=%s wait=%s", healed.Status, healed.WaitReason)
	}
	if got := humanizeManualReviewBlocker("interrupted by restart"); got != "服务重启导致上次执行中断" {
		t.Fatalf("humanizeManualReviewBlocker = %q, want Chinese explanation", got)
	}
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{
			raw:  `LLM call failed: [https://hub.mypapers.top/api/llm/v1/chat/completions] stream provider gbf-orcarouter-z-ai-glm-5-3-flash-free failed: {"code":"free_rate_limited"}`,
			want: "模型接口触发限流或额度不足",
		},
		{
			raw:  `LLM call failed: [https://hub.mypapers.top/api/llm/v1/chat/completions] stream provider foo failed for loop`,
			want: "模型服务暂时返回异常",
		},
		{
			raw:  `LLM call failed: context deadline exceeded`,
			want: "模型或网络请求超时/连接中断",
		},
		{
			raw:  `需要确认是否删除旧仓库`,
			want: "需要确认是否删除旧仓库",
		},
	} {
		if got := humanizeManualReviewBlocker(tc.raw); got != tc.want {
			t.Fatalf("humanizeManualReviewBlocker(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
