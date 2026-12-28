package main

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func TestDesktopErrorClassAndBlockerKindForNodeOffline(t *testing.T) {
	class := desktopErrorClass("", errors.New("这台内网电脑暂时连不上"))
	if class != "desktop_node_offline" {
		t.Fatalf("desktopErrorClass = %q, want desktop_node_offline", class)
	}
	kind, self := desktopBlockerKind(class)
	if kind != "desktop_offline" || self {
		t.Fatalf("desktopBlockerKind(%q) = (%q, %v), want (desktop_offline, false)", class, kind, self)
	}
	if q := desktopPersonBlockerQuestion(kind); q == "" || q == desktopPersonBlockerQuestion("") {
		t.Fatalf("desktopPersonBlockerQuestion(%q) fell back to generic takeover prompt: %q", kind, q)
	}
}

func TestDesktopOfflineRecheckResumesAndRetries(t *testing.T) {
	svc, store := newDesktopScheduleWakeupTestService(t)
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "T1"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "U1"})
	if err != nil {
		t.Fatal(err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "initial-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{Name: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, agentservice.CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.UpsertScheduleCommitment(ctx, agentservice.ScheduleCommitmentProjectionInput{
		TaskID:     "task-off",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sess.ID,
		Title:      "daily",
		Request:    "每天发论文",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitmentWait(ctx, c.ID, c.ExecutionEpoch, agentservice.CommitmentWaitRecheck, "waiting", "offline"); err != nil {
		t.Fatal(err)
	}
	c, _ = store.GetCommitment(ctx, c.ID)

	prevCleared := desktopOfflineConditionCleared
	t.Cleanup(func() { desktopOfflineConditionCleared = prevCleared })

	// First check: still offline -> schedules next retry wakeup.
	desktopOfflineConditionCleared = func(context.Context, agentservice.Commitment, desktopRecheckPayload) bool {
		return false
	}
	payload := desktopRecheckPayload{
		ConditionKind: agentservice.CommitmentConditionDesktopOffline,
		Blocker:       "desktop_offline",
		InstanceID:    inst.ID,
	}
	if err := desktopHandleDesktopOfflineRecheck(ctx, svc, c, payload); err != nil {
		t.Fatal(err)
	}
	hasWake, err := store.HasPendingConditionRecheckWakeup(ctx, c.ID, agentservice.CommitmentConditionDesktopOffline)
	if err != nil || !hasWake {
		t.Fatalf("expected next desktop_offline recheck wakeup, has=%v err=%v", hasWake, err)
	}

	// Second check: desktop is back -> resumes commitment.
	desktopOfflineConditionCleared = func(context.Context, agentservice.Commitment, desktopRecheckPayload) bool {
		return true
	}
	if err := desktopHandleDesktopOfflineRecheck(ctx, svc, c, payload); err != nil {
		t.Fatal(err)
	}
	hasRec, err := store.CountCommitmentEvents(ctx, c.ID, "recovery_started")
	if err != nil || hasRec == 0 {
		t.Fatalf("expected recovery_started after desktop came back, count=%d err=%v", hasRec, err)
	}
}

func TestLLMCredentialRecheckDetectsUpdatedConfig(t *testing.T) {
	svc, store := newDesktopScheduleWakeupTestService(t)
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "T1"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "U1"})
	if err != nil {
		t.Fatal(err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "initial-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{Name: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, agentservice.CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.UpsertScheduleCommitment(ctx, agentservice.ScheduleCommitmentProjectionInput{
		TaskID:     "task-llm",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      "bot-1",
		SessionID:  sess.ID,
		Title:      "daily",
		Request:    "每天发论文",
		NextWakeAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	parkedAt := time.Now().UTC().Add(-2 * time.Minute).Unix()
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "valid-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	payload := desktopRecheckPayload{
		ConditionKind: agentservice.CommitmentConditionLLMCredential,
		InstanceID:    inst.ID,
		ParkedAt:      strconv.FormatInt(parkedAt, 10),
	}
	if !desktopLLMCredentialConditionCleared(ctx, svc, c, payload) {
		t.Fatal("expected updated LLM config after parked_at to clear llm_credential condition")
	}
}

func TestScheduleTimerWakeupProcessTypeCatchesUpWithinWindow(t *testing.T) {
	t.Setenv("MACLAW_SCHED_WAKEUP_CLOCK", "true")
	hour, minute, due := recentSlotSpec(30 * time.Minute)
	mgr := newDesktopScheduleWakeupTestManager(t)
	taskID, err := mgr.Add(scheduler.ScheduledTask{
		Name: "论文日报", Action: "发布论文", Hour: hour, Minute: minute, DayOfWeek: -1, DayOfMonth: -1,
		DesktopBotID: "bot-1", InstanceID: "inst-1", OwnerTenantID: "tenant", OwnerUserID: "user",
		TaskType: scheduler.TaskTypeProcess,
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := stubDesktopScheduleAdmission(t)
	if err := handleDesktopScheduleTimerWakeup(context.Background(), nil, mgr, waitingTimerCommitment(taskID), desktopScheduleWakeupForTest(t, taskID, due)); err != nil {
		t.Fatal(err)
	}
	if len(*admitted) != 1 || !(*admitted)[0].Equal(due) {
		t.Fatalf("process task 30m late should catch up, admitted=%v want due=%s", *admitted, due)
	}
}
