package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// desktopTurnSettleFailExecutor breaks every turn. A non-HTTP turn that
// ends badly still has to leave a trace, so the failure path needs a turn
// that really fails.
type desktopTurnSettleFailExecutor struct{}

func (desktopTurnSettleFailExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	return nil, errors.New("settle executor failed")
}

// desktopTurnSettleEnv is one isolated desktop: its own service, its own
// ledger directory and its own bot log directory.
type desktopTurnSettleEnv struct {
	svc    *agentservice.Service
	p      agentservice.Principal
	inst   *agentservice.Instance
	task   *scheduler.ScheduledTask
	scope  string
	logDir string
}

func newDesktopTurnSettleEnv(t *testing.T, ex agentservice.Executor) *desktopTurnSettleEnv {
	t.Helper()
	ledgerDir := t.TempDir()
	logDir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = old })
	t.Setenv("MACLAW_BOT_LOG_DIR", logDir)
	svc, err := agentservice.NewService(agentservice.Config{
		DataRoot:    t.TempDir(),
		TokenSecret: "test-token-secret-0123456789012345",
	}, agentservice.NewMemoryStore(), ex)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "settle-tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "settle-user"})
	if err != nil {
		t.Fatal(err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	// The turn needs a model configuration of its own; no request ever
	// leaves the test.
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "test-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{Name: "settle-bot"})
	if err != nil {
		t.Fatal(err)
	}
	task := &scheduler.ScheduledTask{
		ID:            "task_settle_1",
		Name:          "settle",
		Action:        "看一眼桌面",
		InstanceID:    inst.ID,
		OwnerTenantID: p.TenantID,
		OwnerUserID:   p.UserID,
		DesktopBotID:  "bot_settle",
		Hour:          3,
		Minute:        0,
		DayOfWeek:     -1,
		DayOfMonth:    -1,
		Status:        "active",
	}
	return &desktopTurnSettleEnv{
		svc:    svc,
		p:      p,
		inst:   inst,
		task:   task,
		scope:  desktopLedgerKey(desktopTurnSettleScope(p.TenantID, p.UserID, inst.ID)),
		logDir: logDir,
	}
}

// desktopTurnSettleTrace is the bot's log so far.
func desktopTurnSettleTrace(t *testing.T, env *desktopTurnSettleEnv) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(env.logDir, env.task.DesktopBotID+".log"))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(raw)
}

// desktopTurnSettleEntries are the ledger entries of one kind for one run.
func desktopTurnSettleEntries(env *desktopTurnSettleEnv, kind, runID string) []desktopLedgerEntry {
	out := []desktopLedgerEntry{}
	for _, entry := range desktopLedgerEntries(env.scope) {
		if entry.Kind != kind {
			continue
		}
		if runID != "" && entry.Run != runID {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// waitDesktopTurnSettleLedger waits for the settle of one run to land in the
// ledger.
func waitDesktopTurnSettleLedger(t *testing.T, env *desktopTurnSettleEnv, kind string) desktopLedgerEntry {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := env.svc.ListRuns(context.Background(), env.p, env.inst.ID, agentservice.ListRunsInput{})
		if err == nil {
			for _, run := range runs {
				for _, entry := range desktopTurnSettleEntries(env, kind, run.ID) {
					return entry
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the %s turn left no %s ledger entry", kind, kind)
	return desktopLedgerEntry{}
}

// waitDesktopTurnSettleTrace waits for the trace of one run to be written.
func waitDesktopTurnSettleTrace(t *testing.T, env *desktopTurnSettleEnv, runID string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		trace := desktopTurnSettleTrace(t, env)
		if strings.Contains(trace, "srv.desktop_finish") && strings.Contains(trace, runID) {
			return trace
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the turn %s left no trace:\n%s", runID, desktopTurnSettleTrace(t, env))
	return ""
}

// desktopTurnSettleRun returns the run of the settled turn.
func desktopTurnSettleRun(t *testing.T, env *desktopTurnSettleEnv) agentservice.Run {
	t.Helper()
	runs, err := env.svc.ListRuns(context.Background(), env.p, env.inst.ID, agentservice.ListRunsInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) == 0 {
		t.Fatal("the wakeup turn left no run")
	}
	return runs[len(runs)-1]
}

// A wakeup turn is not an HTTP turn, and it still ends with a receipt, one
// ledger entry and one trace.
func TestDesktopTurnSettleWakeupLeavesLedgerAndTrace(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, agentservice.EchoExecutor{})
	due := time.Now().Add(-time.Minute)
	if err := admitDesktopScheduleOccurrenceImpl(context.Background(), env.svc, env.task, agentservice.Commitment{}, due); err != nil {
		t.Fatal(err)
	}
	entry := waitDesktopTurnSettleLedger(t, env, desktopTurnSettleKindWakeup)
	run := desktopTurnSettleRun(t, env)
	if entry.Run != run.ID {
		t.Fatalf("the ledger entry names run %q, want %q", entry.Run, run.ID)
	}
	if strings.TrimSpace(entry.Detail) == "" {
		t.Fatal("the ledger entry carries no result summary")
	}
	trace := waitDesktopTurnSettleTrace(t, env, run.ID)
	if !strings.Contains(trace, "status=") || !strings.Contains(trace, "text_len=") {
		t.Fatalf("the trace does not carry the HTTP fields:\n%s", trace)
	}
	if !strings.Contains(trace, "handoff=") || !strings.Contains(trace, "attention=") {
		t.Fatalf("the trace does not carry the turn flags:\n%s", trace)
	}
}

// desktopTurnSettleTakeoverExecutor raises the takeover flags while the
// turn is still running: the settle that follows has to carry them.
type desktopTurnSettleTakeoverExecutor struct{}

func (desktopTurnSettleTakeoverExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	_ = ctx
	noteDesktopHandoff(req.Principal.TenantID, req.Principal.UserID, req.Instance.ID, req.RunID)
	noteDesktopAttention(req.Principal.TenantID, req.Principal.UserID, req.Instance.ID, "login_wall", req.RunID)
	return &agentservice.ExecuteResult{Content: "登录墙挡住了。", OutputType: "text/plain"}, nil
}

// A takeover raised for a turn is carried by THAT turn's receipt: the
// settle takes the flags for its own run and only for its own run, so the
// person gets the takeover and the next turn does not inherit it.
func TestDesktopTurnSettleCarriesTheTurnsOwnTakeover(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, desktopTurnSettleTakeoverExecutor{})
	due := time.Now().Add(-time.Minute)
	if err := admitDesktopScheduleOccurrenceImpl(context.Background(), env.svc, env.task, agentservice.Commitment{}, due); err != nil {
		t.Fatal(err)
	}
	waitDesktopTurnSettleLedger(t, env, desktopTurnSettleKindWakeup)
	run := desktopTurnSettleRun(t, env)
	trace := waitDesktopTurnSettleTrace(t, env, run.ID)
	if !strings.Contains(trace, "handoff=true") {
		t.Fatalf("the settle did not carry the takeover:\n%s", trace)
	}
	if !strings.Contains(trace, "login_wall") {
		t.Fatalf("the settle did not carry the attention reason:\n%s", trace)
	}
	// The flags are gone: they belonged to this run, and this run took them.
	if takeDesktopHandoff(env.p.TenantID, env.p.UserID, env.inst.ID) {
		t.Fatal("the settle left the takeover flag behind")
	}
	if reason := takeDesktopAttention(env.p.TenantID, env.p.UserID, env.inst.ID); reason != "" {
		t.Fatalf("the settle left the attention flag behind: %q", reason)
	}
}

// One turn, one receipt, one ledger entry, one trace. A repeated settle
// (a retry, a poll that sees the run twice) must not add a second one.
func TestDesktopTurnSettleRepeatLeavesOneEntryAndOneTrace(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, agentservice.EchoExecutor{})
	due := time.Now().Add(-time.Minute)
	if err := admitDesktopScheduleOccurrenceImpl(context.Background(), env.svc, env.task, agentservice.Commitment{}, due); err != nil {
		t.Fatal(err)
	}
	waitDesktopTurnSettleLedger(t, env, desktopTurnSettleKindWakeup)
	run := desktopTurnSettleRun(t, env)
	trace := waitDesktopTurnSettleTrace(t, env, run.ID)

	// The same turn settles again.
	stored, err := env.svc.GetRun(context.Background(), env.p, env.inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var msg *agentservice.Message
	if stored != nil && strings.TrimSpace(stored.AssistantMessageID) != "" {
		got, msgErr := env.svc.GetMessage(context.Background(), env.p, env.inst.ID, stored.SessionID, stored.AssistantMessageID)
		if msgErr != nil {
			t.Fatal(msgErr)
		}
		msg = got
	}
	desktopTurnSettleFinish(context.Background(), env.svc, desktopTurnSettleScope(env.p.TenantID, env.p.UserID, env.inst.ID), env.task.DesktopBotID, desktopTurnSettleKindWakeup, stored, msg, nil, false)

	entries := desktopTurnSettleEntries(env, desktopTurnSettleKindWakeup, run.ID)
	if len(entries) != 1 {
		t.Fatalf("the run settled twice: %d ledger entries", len(entries))
	}
	after := desktopTurnSettleTrace(t, env)
	if got := strings.Count(after, "stage=srv.desktop_finish"); got != 1 {
		t.Fatalf("the run traced twice: %d trace lines\n%s", got, after)
	}
	if !strings.Contains(trace, run.ID) {
		t.Fatalf("the trace does not name the run:\n%s", trace)
	}
}

// A turn that breaks still leaves a trace: that is the line an operator
// looks for afterwards.
func TestDesktopTurnSettleFailedTurnStillTraces(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, desktopTurnSettleFailExecutor{})
	due := time.Now().Add(-time.Minute)
	if err := admitDesktopScheduleOccurrenceImpl(context.Background(), env.svc, env.task, agentservice.Commitment{}, due); err != nil {
		t.Fatal(err)
	}
	run := desktopTurnSettleRun(t, env)
	trace := waitDesktopTurnSettleTrace(t, env, run.ID)
	if !strings.Contains(trace, "status=failed") {
		t.Fatalf("the failed turn left no failed status in its trace:\n%s", trace)
	}
	if !strings.Contains(trace, "settle executor failed") {
		t.Fatalf("the failed turn left no reason in its trace:\n%s", trace)
	}
}

// A background job's watch turn is not an HTTP turn either, and it ends with
// the same three facts.
func TestDesktopTurnSettleLongJobWatchLeavesLedgerAndTrace(t *testing.T) {
	d100Env(t)
	svc, _, p, inst := longJobOwnerService(t)
	prevSvc := desktopLongJobService
	prevSay := desktopLongJobSayFunc
	prevSleep := desktopLongJobSleep
	t.Cleanup(func() {
		desktopLongJobService = prevSvc
		desktopLongJobSayFunc = prevSay
		desktopLongJobSleep = prevSleep
	})
	desktopLongJobService = svc
	desktopLongJobSayFunc = func(context.Context, map[string]any) error { return nil }
	// The follower leaves the test at once: this test is about the turn, not
	// about the delivery.
	desktopLongJobSleep = func(context.Context, time.Duration) bool { return false }
	ledgerDir := t.TempDir()
	logDir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = old })
	t.Setenv("MACLAW_BOT_LOG_DIR", logDir)

	session, err := svc.CreateSession(context.Background(), p, inst.ID, agentservice.CreateSessionInput{Title: "watch"})
	if err != nil {
		t.Fatal(err)
	}
	j := &desktopLongJob{
		ID:              "job_settle",
		TenantID:        p.TenantID,
		UserID:          p.UserID,
		InstanceID:      inst.ID,
		SessionID:       session.ID,
		PrincipalTenant: p.TenantID,
		PrincipalUser:   p.UserID,
		BotID:           "bot_settle",
		Status:          "running",
	}
	scheduled, err := desktopLongJobResumeAs(context.Background(), j, longJobResume)
	if err != nil {
		t.Fatal(err)
	}
	if !scheduled {
		t.Fatal("the watch turn was not scheduled")
	}
	scope := desktopTurnSettleScope(p.TenantID, p.UserID, inst.ID)
	key := desktopLedgerKey(scope)
	deadline := time.Now().Add(15 * time.Second)
	entry := desktopLedgerEntry{}
	for time.Now().Before(deadline) {
		for _, candidate := range desktopLedgerEntries(key) {
			if candidate.Kind == desktopTurnSettleKindLongJob {
				entry = candidate
				break
			}
		}
		if entry.Run != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if entry.Run == "" {
		t.Fatalf("the watch turn left no %s ledger entry", desktopTurnSettleKindLongJob)
	}
	trace := ""
	for time.Now().Before(deadline) {
		raw, readErr := os.ReadFile(filepath.Join(logDir, "bot_settle.log"))
		if readErr == nil {
			trace = string(raw)
			if strings.Contains(trace, entry.Run) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(trace, "stage=srv.desktop_finish") || !strings.Contains(trace, entry.Run) {
		t.Fatalf("the watch turn left no trace:\n%s", trace)
	}
}

// The bot's own improvement round has no finish slot (its sender lives in a
// file this task may not change), so it is watched instead. The watched round
// ends with the same three facts.
func TestDesktopTurnSettleImproveRoundLeavesLedgerAndTrace(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, agentservice.EchoExecutor{})
	prevEvery := desktopTurnSettleImproveEvery
	desktopTurnSettleImproveEvery = 10 * time.Millisecond
	t.Cleanup(func() { desktopTurnSettleImproveEvery = prevEvery })
	session, err := env.svc.CreateSession(context.Background(), env.p, env.inst.ID, agentservice.CreateSessionInput{Title: "improve"})
	if err != nil {
		t.Fatal(err)
	}
	_, run, err := env.svc.SendMessageAsync(context.Background(), env.p, env.inst.ID, agentservice.SendMessageInput{
		Content:   "再改进一步",
		SessionID: session.ID,
		Metadata:  map[string]string{"bot_id": env.task.DesktopBotID},
	})
	if err != nil {
		t.Fatal(err)
	}
	desktopTurnSettleWatchImprove(context.Background(), env.svc, env.p, env.inst.ID, session.ID, run.ID)
	entry := waitDesktopTurnSettleLedger(t, env, desktopTurnSettleKindImprove)
	if entry.Run != run.ID {
		t.Fatalf("the ledger entry names run %q, want %q", entry.Run, run.ID)
	}
	trace := waitDesktopTurnSettleTrace(t, env, run.ID)
	if !strings.Contains(trace, "origin=improve_finished") {
		t.Fatalf("the trace does not name the origin:\n%s", trace)
	}
}

// The takeover and attention flags belong to the run that raised them. A
// settle of another run must not drain them.
func TestDesktopTurnSettleTakesOnlyItsOwnTurnFlags(t *testing.T) {
	env := newDesktopTurnSettleEnv(t, agentservice.EchoExecutor{})
	scope := desktopTurnSettleScope(env.p.TenantID, env.p.UserID, env.inst.ID)
	noteDesktopHandoff(env.p.TenantID, env.p.UserID, env.inst.ID, "run_owner")
	noteDesktopAttention(env.p.TenantID, env.p.UserID, env.inst.ID, "login_wall", "run_owner")

	// Another run settles first.
	other := &agentservice.Run{
		ID:         "run_other",
		TenantID:   env.p.TenantID,
		UserID:     env.p.UserID,
		InstanceID: env.inst.ID,
		SessionID:  "sess_other",
		Status:     agentservice.RunStatusSucceeded,
	}
	desktopTurnSettleFinish(context.Background(), env.svc, scope, env.task.DesktopBotID, desktopTurnSettleKindWakeup, other, &agentservice.Message{Content: "好了"}, nil, false)
	if takeDesktopHandoff(env.p.TenantID, env.p.UserID, env.inst.ID, "run_other") {
		t.Fatal("the settle of another run took the takeover flag")
	}
	if reason := takeDesktopAttention(env.p.TenantID, env.p.UserID, env.inst.ID, "run_other"); reason != "" {
		t.Fatalf("the settle of another run took the attention flag: %q", reason)
	}
	// The flags are still the ones the owning run raised.
	key := desktopHandoffKey(env.p.TenantID, env.p.UserID, env.inst.ID)
	if owner, ok := desktopHandoffRun.Load(key); !ok || owner != "run_owner" {
		t.Fatalf("the takeover flag changed owner: %v", owner)
	}
	if owner, ok := desktopAttentionRun.Load(key); !ok || owner != "run_owner" {
		t.Fatalf("the attention flag changed owner: %v", owner)
	}

	// The owning run settles and drains its own flags.
	owner := &agentservice.Run{
		ID:         "run_owner",
		TenantID:   env.p.TenantID,
		UserID:     env.p.UserID,
		InstanceID: env.inst.ID,
		SessionID:  "sess_other",
		Status:     agentservice.RunStatusSucceeded,
	}
	desktopTurnSettleFinish(context.Background(), env.svc, scope, env.task.DesktopBotID, desktopTurnSettleKindWakeup, owner, &agentservice.Message{Content: "好了"}, nil, false)
	if takeDesktopHandoff(env.p.TenantID, env.p.UserID, env.inst.ID) {
		t.Fatal("the owning run left its takeover flag behind")
	}
	if reason := takeDesktopAttention(env.p.TenantID, env.p.UserID, env.inst.ID); reason != "" {
		t.Fatalf("the owning run left its attention flag behind: %q", reason)
	}
}
