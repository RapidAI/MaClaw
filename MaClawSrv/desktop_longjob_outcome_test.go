package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestLongJobOutcomeHidesTheRawTail(t *testing.T) {
	d100Env(t)
	dir := t.TempDir()
	tail := "epoch 3/3 [██████████] 100%\nBEST_VAL_METRICS {\"f1\": 0.81, \"auc\": 0.77}\n"
	var said []map[string]any
	prevSay := desktopLongJobSayFunc
	t.Cleanup(func() { desktopLongJobSayFunc = prevSay })
	desktopLongJobSayFunc = func(_ context.Context, body map[string]any) error {
		said = append(said, body)
		return nil
	}
	var prompts []string
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "run_sum", nil
	}
	j := &desktopLongJob{
		ID: "job_done", InstanceID: "inst", SessionID: "sess", Status: "done", Alive: false,
		Dir: dir, LastTail: tail, Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobTalkDefault(context.Background(), j, longJobResume); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "BEST_VAL_METRICS") || !strings.Contains(prompts[0], "不要把日志原文") {
		t.Fatalf("prompt %v", prompts)
	}
	for _, body := range said {
		text, _ := body["text"].(string)
		if strings.Contains(text, "BEST_VAL_METRICS") || strings.Contains(text, "████") || strings.Contains(text, "下面是最后的输出") {
			t.Fatalf("a finished job was shown: %q", text)
		}
	}
	if len(desktopProcessOf(j.ID)) == 0 {
		t.Fatal("the exit was not kept for the loop")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "completion.json"))
	if err != nil || !strings.Contains(string(raw), "BEST_VAL_METRICS") {
		t.Fatalf("record %s %v", raw, err)
	}
}

func TestLongJobOutcomeOneSummaryPerGoal(t *testing.T) {
	d100Env(t)
	var prompts []string
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "run_one", nil
	}
	a := &desktopLongJob{ID: "job_a", InstanceID: "inst", SessionID: "same", Status: "done", LastTail: "TAIL_ALPHA_METRIC 0.81", Started: time.Now().Add(-2 * time.Hour)}
	b := &desktopLongJob{ID: "job_b", InstanceID: "inst", SessionID: "same", Status: "failed", Alive: false, PID: "4242", LastTail: "TAIL_BETA_METRIC boom", Started: time.Now().Add(-time.Hour)}
	if err := desktopLongJobSave(a); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobSave(b); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 {
		t.Fatalf("summaries %d", len(prompts))
	}
	if !strings.Contains(prompts[0], "TAIL_ALPHA_METRIC") || !strings.Contains(prompts[0], "TAIL_BETA_METRIC") || !strings.Contains(prompts[0], "exit_kind=no_exit") {
		t.Fatalf("prompt %s", prompts[0])
	}
	if got := desktopLongJobGet(b.ID); got.OutcomeRun != "run_one" {
		t.Fatalf("second job %+v", got)
	}
}

func TestLongJobOutcomeDoesNotFoldIntoFinishedSiblingOutcomeRun(t *testing.T) {
	d100Env(t)
	svc, store, p, inst := longJobOwnerService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc

	// Save a historical finished outcome run for an earlier job in the same session.
	if err := store.SaveRun(agentservice.Run{
		ID: "run_old_finished", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		SessionID: "sess", Status: agentservice.RunStatusSucceeded, StartedAt: time.Now().Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	oldJob := &desktopLongJob{
		ID: "job_old", InstanceID: inst.ID, SessionID: "sess", Status: "done", Alive: false,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID,
		OutcomeState: "sent", OutcomeRun: "run_old_finished", Started: time.Now().Add(-2 * time.Hour),
	}
	if err := desktopLongJobSave(oldJob); err != nil {
		t.Fatal(err)
	}

	var prompts []string
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "run_new_outcome", nil
	}

	newJob := &desktopLongJob{
		ID: "job_new", InstanceID: inst.ID, SessionID: "sess", Status: "done", Alive: false,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID,
		LastTail: "APK_BUILT_OK 1.0.4", Started: time.Now().Add(-10 * time.Minute),
	}
	if err := desktopLongJobSave(newJob); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), newJob); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "APK_BUILT_OK 1.0.4") {
		t.Fatalf("expected new outcome turn for newJob, got prompts=%v", prompts)
	}
	got := desktopLongJobGet(newJob.ID)
	if got.OutcomeRun != "run_new_outcome" || got.OutcomeState != "sent" {
		t.Fatalf("newJob should have its own outcome run, got state=%q run=%q", got.OutcomeState, got.OutcomeRun)
	}
	// Historical sibling must remain untouched.
	gotOld := desktopLongJobGet(oldJob.ID)
	if gotOld.OutcomeState != "sent" || gotOld.OutcomeRun != "run_old_finished" {
		t.Fatalf("oldJob mutated: state=%q run=%q", gotOld.OutcomeState, gotOld.OutcomeRun)
	}
}

func TestLongJobOutcomeContinuesAfterTheBlockingRun(t *testing.T) {
	d100Env(t)
	svc, store, p, inst := longJobOwnerService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	if err := store.SaveRun(agentservice.Run{
		ID: "run_busy", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		SessionID: "sess", Status: agentservice.RunStatusRunning, StartedAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "run_next", nil
	}
	metric := 0.81
	j := &desktopLongJob{
		ID: "job_go", InstanceID: inst.ID, SessionID: "sess", Status: "done", Alive: false,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID,
		Decision: "continue", DecisionReason: "再训一轮", RoundMetric: &metric, RoundMetricName: "f1",
		LastTail: "TAIL_CONTINUE_METRIC f1=0.81", Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 0 {
		t.Fatalf("started while a run was going: %d", len(prompts))
	}
	if got := desktopLongJobGet(j.ID); got.OutcomeState != "queued" || got.OutcomeWait != "run_busy" {
		t.Fatalf("queue %+v", got)
	}
	busy := agentservice.Run{
		ID: "run_busy", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		SessionID: "sess", Status: agentservice.RunStatusSucceeded, StartedAt: time.Now().Add(-time.Minute),
	}
	if err := store.SaveRun(busy); err != nil {
		t.Fatal(err)
	}
	desktopLongJobReleaseOutcomes("run_busy")
	if len(prompts) != 1 || !strings.Contains(prompts[0], "自己启动下一轮") || strings.Contains(prompts[0], "下面是最后的输出") {
		t.Fatalf("prompts %v", prompts)
	}
	if !strings.Contains(prompts[0], "TAIL_CONTINUE_METRIC") {
		t.Fatal("model context lost the log")
	}
	if _, refuse := desktopLongJobIterationGate(desktopLongJobGet(j.ID)); refuse != "" {
		t.Fatalf("continue refused: %s", refuse)
	}
}

func TestLongJobOutcomeAsksInsteadOfContinuing(t *testing.T) {
	d100Env(t)
	var prompts []string
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "run_ask", nil
	}
	var said []map[string]any
	prevSay := desktopLongJobSayFunc
	t.Cleanup(func() { desktopLongJobSayFunc = prevSay })
	desktopLongJobSayFunc = func(_ context.Context, body map[string]any) error {
		said = append(said, body)
		return nil
	}
	metric := 0.4
	j := &desktopLongJob{
		ID: "job_ask", InstanceID: "inst", SessionID: "sess", Status: "failed", Alive: false,
		Decision: "ask_user", DecisionReason: "换数据集要这个人定", RoundMetric: &metric, RoundMetricName: "f1",
		LastTail: "TAIL_ASK_LOG failed to read shard", Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobTalkDefault(context.Background(), j, longJobResume); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "不要自己开下一轮") || !strings.Contains(prompts[0], "TAIL_ASK_LOG") {
		t.Fatalf("prompt %v", prompts)
	}
	if _, refuse := desktopLongJobIterationGate(j); refuse == "" {
		t.Fatal("ask_user was allowed to start another round")
	}
	for _, body := range said {
		text, _ := body["text"].(string)
		kind, _ := body["message_kind"].(string)
		if kind == desktopMsgProcess {
			continue
		}
		if strings.Contains(text, "TAIL_ASK_LOG") {
			t.Fatalf("raw log was an outcome: %q", text)
		}
	}
}

func TestWatchFollowSaysTheStructuredSummaryNotTheLog(t *testing.T) {
	d100Env(t)
	prevSleep := desktopLongJobSleep
	desktopLongJobSleep = func(context.Context, time.Duration) bool { return true }
	t.Cleanup(func() { desktopLongJobSleep = prevSleep })
	runID := "run_struct_follow"
	desktopRecStateMu.Lock()
	desktopRecRunSteps[runID] = true
	desktopRecStateMu.Unlock()
	t.Cleanup(func() {
		desktopRecStateMu.Lock()
		delete(desktopRecRunSteps, runID)
		desktopRecStateMu.Unlock()
	})
	metric := 0.91
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_struct", SourceRun: runID, Status: "done",
		RoundMetric: &metric, RoundMetricName: "F1",
	}); err != nil {
		t.Fatal(err)
	}
	raw := "下面是最后的输出\nBEST_VAL_METRICS {\"f1\": 0.1}\n" + strings.Repeat("epoch log\n", 20)
	got := desktopLongJobDeliveredOutcome(runID, agentservice.Message{Content: raw})
	for _, bad := range []string{"BEST_VAL", "下面是最后的输出", "epoch log"} {
		if strings.Contains(got, bad) {
			t.Fatalf("process log became the result %q in %q", bad, got)
		}
	}
	if strings.HasPrefix(got, "做成了。") || !strings.Contains(got, "F1") || !strings.Contains(got, "0.91") {
		t.Fatalf("summary %q", got)
	}
	plain := "训练变慢，可能来不及完成。"
	if kept := desktopLongJobDeliveredOutcome("run_no_steps_follow", agentservice.Message{Content: plain}); kept != plain {
		t.Fatalf("a reply with no structured finish was replaced: %q", kept)
	}

	svc, store, p, inst := longJobOwnerService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	session, err := svc.CreateSession(context.Background(), p, inst.ID, agentservice.CreateSessionInput{Title: "watch"})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := session.ID
	if err := store.SaveMessage(agentservice.Message{
		ID: "msg_struct", SessionID: sessionID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: agentservice.MessageRoleAssistant, Content: raw, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	done := time.Now()
	if err := store.SaveRun(agentservice.Run{
		ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sessionID,
		AssistantMessageID: "msg_struct", Status: agentservice.RunStatusSucceeded,
		StartedAt: done.Add(-time.Minute), CompletedAt: &done,
	}); err != nil {
		t.Fatal(err)
	}
	status, reply, err := desktopLongJobRunGetter(context.Background(), p, inst.ID, sessionID, runID)
	if err != nil || status != agentservice.RunStatusSucceeded {
		t.Fatalf("getter %s %v", status, err)
	}
	for _, bad := range []string{"BEST_VAL", "下面是最后的输出", "epoch log"} {
		if strings.Contains(reply, bad) {
			t.Fatalf("the watch getter returned the process log %q in %q", bad, reply)
		}
	}
	if strings.HasPrefix(reply, "做成了。") || !strings.Contains(reply, "F1") || !strings.Contains(reply, "0.91") {
		t.Fatalf("getter reply %q", reply)
	}
	var sent []map[string]any
	oldSay := desktopLongJobSayFunc
	t.Cleanup(func() { desktopLongJobSayFunc = oldSay })
	desktopLongJobSayFunc = func(_ context.Context, body map[string]any) error {
		sent = append(sent, body)
		return nil
	}
	watch := &desktopLongJob{ID: "job_wstruct", InstanceID: inst.ID, SessionID: sessionID, UserID: p.UserID, TenantID: p.TenantID}
	desktopLongJobFollowRun(context.Background(), p, watch, runID, longJobResume)
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	text, _ := sent[0]["text"].(string)
	if sent[0]["message_kind"] != desktopMsgOutcome {
		t.Fatalf("kind %v", sent[0]["message_kind"])
	}
	for _, bad := range []string{"BEST_VAL", "下面是最后的输出", "epoch log"} {
		if strings.Contains(text, bad) {
			t.Fatalf("follow posted the process log %q in %q", bad, text)
		}
	}
	if strings.HasPrefix(text, "做成了。") || !strings.Contains(text, "F1") || !strings.Contains(text, "0.91") {
		t.Fatalf("follow text %q", text)
	}
}

func TestWatchFollowUsesTheLauncherFinishAfterReceiptCleanup(t *testing.T) {
	dir := t.TempDir()
	prevBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(dir)
	prevPath := desktopLongJobPath
	desktopLongJobPath = func() string { return filepath.Join(dir, "jobs.json") }
	desktopLongJobResetForTest()
	t.Cleanup(func() {
		corelib.SetMaclawBaseDir(prevBase)
		desktopLongJobPath = prevPath
		desktopLongJobResetForTest()
	})
	const launcher = "run_launcher"
	const watchRun = "run_watch"
	if launcher == watchRun {
		t.Fatal("the watch run must not be the launcher")
	}
	desktopRecStateMu.Lock()
	desktopRecRunSteps[launcher] = true
	desktopRecStateMu.Unlock()
	t.Cleanup(func() {
		desktopRecoveryEndRun(launcher)
		desktopRecoveryEndRun(watchRun)
	})
	metric := 0.91
	job := &desktopLongJob{
		ID: "job_launcher", SourceRun: launcher, Status: "done",
		RoundMetric: &metric, RoundMetricName: "F1",
	}
	if err := desktopLongJobSave(job); err != nil {
		t.Fatal(err)
	}
	raw := "下面是最后的输出\nBEST_VAL_METRICS {\"f1\": 0.1}\n" + strings.Repeat("epoch log\n", 8)
	meta := desktopTaskOutcomeMetadata(launcher, agentservice.Message{Content: raw})
	sentence := meta["send_to_user"]
	if strings.HasPrefix(sentence, "做成了。") || !strings.Contains(sentence, "F1") || !strings.Contains(sentence, "0.91") {
		t.Fatalf("completion hook did not store the measured finish: %#v", meta)
	}
	for _, bad := range []string{"BEST_VAL", "下面是最后的输出", "epoch log"} {
		if strings.Contains(sentence, bad) {
			t.Fatalf("stored finish contains the training log %q in %q", bad, sentence)
		}
	}
	desktopRecoveryEndRun(launcher)
	desktopRecStateMu.Lock()
	_, stepsLeft := desktopRecRunSteps[launcher]
	desktopRecStateMu.Unlock()
	if stepsLeft {
		t.Fatal("receipt cleanup left the ephemeral steps in place")
	}
	if again := desktopLongJobDeliveredOutcome(launcher, agentservice.Message{Content: raw}); again != sentence {
		t.Fatalf("after cleanup the stored finish was recomputed into %q", again)
	}

	svc, store, p, inst := longJobOwnerService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	session, err := svc.CreateSession(context.Background(), p, inst.ID, agentservice.CreateSessionInput{Title: "watch"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMessage(agentservice.Message{
		ID: "msg_watch", SessionID: session.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: agentservice.MessageRoleAssistant, Content: raw, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	done := time.Now()
	if err := store.SaveRun(agentservice.Run{
		ID: watchRun, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: session.ID,
		AssistantMessageID: "msg_watch", Status: agentservice.RunStatusSucceeded,
		StartedAt: done.Add(-time.Minute), CompletedAt: &done,
	}); err != nil {
		t.Fatal(err)
	}
	saved := desktopLongJobGet(job.ID)
	if saved == nil || saved.SourceRun != launcher {
		t.Fatalf("source run %+v", saved)
	}
	saved.InstanceID, saved.SessionID, saved.UserID, saved.TenantID = inst.ID, session.ID, p.UserID, p.TenantID
	if err := desktopLongJobSave(saved); err != nil {
		t.Fatal(err)
	}
	var sent []map[string]any
	oldSay := desktopLongJobSayFunc
	t.Cleanup(func() { desktopLongJobSayFunc = oldSay })
	desktopLongJobSayFunc = func(_ context.Context, body map[string]any) error {
		sent = append(sent, body)
		return nil
	}
	desktopLongJobFollowRun(context.Background(), p, saved, watchRun, longJobResume)
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	text, _ := sent[0]["text"].(string)
	if sent[0]["message_kind"] != desktopMsgOutcome {
		t.Fatalf("kind %v", sent[0])
	}
	if strings.HasPrefix(text, "做成了。") || !strings.Contains(text, "F1") || !strings.Contains(text, "0.91") {
		t.Fatalf("follow text %q", text)
	}
	for _, bad := range []string{"BEST_VAL", "下面是最后的输出", "epoch log"} {
		if strings.Contains(text, bad) {
			t.Fatalf("follow posted the training log %q in %q", bad, text)
		}
	}
}

func longJobSQLiteService(t *testing.T) (*agentservice.Service, *agentservice.SQLiteStore, agentservice.Principal, *agentservice.Instance, *agentservice.Session) {
	t.Helper()
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "user"})
	if err != nil {
		t.Fatal(err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "key", MaclawLLMModel: "model"}); err != nil {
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
	return svc, store, p, inst, sess
}

func longJobWaitingExternalCommitment(t *testing.T, store *agentservice.SQLiteStore, p agentservice.Principal, sessionID, sourceRun string) agentservice.Commitment {
	t.Helper()
	ctx := context.Background()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, agentservice.CreateCommitmentInput{
		MessageID: "msg-" + sourceRun, TenantID: p.TenantID, UserID: p.UserID, BotID: "bot", SessionID: sessionID,
		Request: "运行后台任务并在结束后汇报",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, sourceRun, "maclawsrv", "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, sourceRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease.LeaseID, epoch, string(agentservice.RunStatusSucceeded), agentservice.TaskOutcomeRunning, "", agentservice.CommitmentVerificationInput{}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestLongJobOutcomeRunAttachesToSourceCommitment(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	sourceRun := "run_source_longjob"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	j := &desktopLongJob{
		ID: "job_outcome_attach", InstanceID: inst.ID, SessionID: sess.ID, BotID: "bot", SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID, Status: "done", Started: time.Now().Add(-time.Hour),
	}
	runID, err := desktopLongJobOutcomeSendDefault(context.Background(), j, "summarize the finished job")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.LatestLeaseForRun(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.CommitmentID != c.ID {
		t.Fatalf("outcome lease commitment=%s want %s", lease.CommitmentID, c.ID)
	}
	run, err := store.GetRun(p.TenantID, p.UserID, inst.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Metadata["long_job_id"] != j.ID || run.Metadata["long_job_outcome"] == "" || run.Metadata["source_run_id"] != sourceRun || run.Metadata["commitment_id"] != c.ID {
		t.Fatalf("outcome run metadata=%#v", run.Metadata)
	}
}

func TestLongJobRecordOutcomeStillRunsWhenCommitmentWaits(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	sourceRun := "run_source_record"
	longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	var sends int
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, prompt string) (string, error) {
		sends++
		return "run_record_outcome", nil
	}
	j := &desktopLongJob{
		ID: "job_record_waiting", InstanceID: inst.ID, SessionID: sess.ID, BotID: "bot", SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID, Status: "done", OutcomeState: "record", Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("record outcome sends=%d", sends)
	}
}

func TestLongJobOutcomeStaleSentMarkReopensSummaryEdge(t *testing.T) {
	d100Env(t)
	var sends int
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, _ string) (string, error) {
		sends++
		return "run_revived_outcome", nil
	}
	stale := &desktopLongJob{
		ID: "job_stale_sent", InstanceID: "inst", SessionID: "sess-stale", Status: "done",
		OutcomeState: "sent", LastPoll: time.Now().Add(-11 * time.Minute), Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(stale); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("stale sends=%d", sends)
	}
	if got := desktopLongJobGet(stale.ID); got.OutcomeRun != "run_revived_outcome" {
		t.Fatalf("stale outcome %+v", got)
	}

	fresh := &desktopLongJob{
		ID: "job_fresh_sent", InstanceID: "inst", SessionID: "sess-fresh", Status: "done",
		OutcomeState: "sent", LastPoll: time.Now(), Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(fresh); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("fresh send was duplicated: %d", sends)
	}
}

func TestLongJobOutcomeAdoptsRunWhenOutcomeIDWasLost(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	j := &desktopLongJob{
		ID: "job_lost_outcome_id", InstanceID: inst.ID, SessionID: sess.ID, Status: "done",
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID,
		OutcomeState: "sent", LastPoll: time.Now(), Started: time.Now().Add(-time.Hour),
	}
	if err := store.SaveRun(agentservice.Run{
		ID: "run_already_admitted_outcome", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: agentservice.RunStatusRunning, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{"long_job_id": j.ID, "long_job_outcome": desktopLongJobGoalKey(j)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	var sends int
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, _ string) (string, error) {
		sends++
		return "run_duplicate", nil
	}
	if err := desktopLongJobScheduleOutcome(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if sends != 0 {
		t.Fatalf("duplicate outcome sends=%d", sends)
	}
	if got := desktopLongJobGet(j.ID); got.OutcomeRun != "run_already_admitted_outcome" {
		t.Fatalf("outcome %+v", got)
	}
}

func TestLongJobTerminalReconcileReopensStaleSentOutcome(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	sourceRun := "run_source_stale_sent"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	var sends int
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, _ string) (string, error) {
		sends++
		return "run_reconciled_outcome", nil
	}
	j := &desktopLongJob{
		ID: "job_reconcile_stale_sent", InstanceID: inst.ID, SessionID: sess.ID, SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID, Status: "done", OutcomeState: "sent",
		LastPoll: time.Now().Add(-11 * time.Minute), Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	if err := desktopLongJobReconcileWaitingCommitment(context.Background(), svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("sends=%d", sends)
	}
	if got := desktopLongJobGet(j.ID); got.OutcomeRun != "run_reconciled_outcome" {
		t.Fatalf("outcome %+v", got)
	}
}

func TestLongJobWakeupFallsBackToDurableExternalJobEvent(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	bindDesktopLongJobService(svc)
	sourceRun := "run_source_legacy_wakeup"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	finished := time.Now().UTC()
	outcomeRun := agentservice.Run{
		ID: "run_legacy_payload_outcome", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: agentservice.RunStatusSucceeded, StartedAt: finished.Add(-time.Minute), CompletedAt: &finished,
		Metadata: map[string]string{agentservice.TaskOutcomeKey: agentservice.TaskOutcomeDone},
	}
	if err := store.SaveRun(outcomeRun); err != nil {
		t.Fatal(err)
	}
	j := &desktopLongJob{
		ID: "job_legacy_payload", InstanceID: inst.ID, SessionID: sess.ID, SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID, Status: "done", ReportedStatus: "done",
		OutcomeState: "sent", OutcomeRun: outcomeRun.ID,
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	payload := `{"job_id":"` + j.ID + `","run_id":"` + sourceRun + `","command_kind":"longjob"}`
	if err := store.AppendCommitmentEvent(context.Background(), c.ID, "external_job_started", "maclawsrv", payload); err != nil {
		t.Fatal(err)
	}
	handler := svc.CommitmentWakeupHandler
	if handler == nil {
		t.Fatal("commitment wakeup handler is not bound")
	}
	// A pre-repair wakeup may lack the job identity. The durable event still has
	// it, so this must reconcile the job rather than closing the duty as dead.
	if err := handler(context.Background(), c, agentservice.Wakeup{ID: "wake-legacy", CommitmentID: c.ID, Reason: "external_job", Payload: `{}`}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusCompleted {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestLongJobTerminalReconcileClosesWhenOutcomeEnvironmentGone(t *testing.T) {
	d100Env(t)
	svc, store, p, _, sess := longJobSQLiteService(t)
	prevSvc := desktopLongJobService
	t.Cleanup(func() { desktopLongJobService = prevSvc })
	desktopLongJobService = svc
	sourceRun := "run_source_owner_gone"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	j := &desktopLongJob{
		ID: "job_owner_gone", InstanceID: "inst_deleted", SessionID: sess.ID, SourceRun: sourceRun,
		PrincipalTenant: p.TenantID, PrincipalUser: p.UserID, Status: "done", Started: time.Now().Add(-time.Hour),
	}
	if err := desktopLongJobReconcileWaitingCommitment(context.Background(), svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusClosed || got.CloseReason != "failed_unrecoverable" {
		t.Fatalf("commitment=%#v", got)
	}
	if !strings.Contains(got.Blocker, "执行环境已经删除") {
		t.Fatalf("blocker=%q", got.Blocker)
	}
}

func TestLongJobTerminalReconcileAdoptsFinishedOutcomeRun(t *testing.T) {
	d100Env(t)
	svc, store, p, inst, sess := longJobSQLiteService(t)
	sourceRun := "run_source_adopt"
	c := longJobWaitingExternalCommitment(t, store, p, sess.ID, sourceRun)
	finished := time.Now().UTC()
	outcomeRun := agentservice.Run{
		ID: "run_finished_outcome", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: agentservice.RunStatusSucceeded, StartedAt: finished.Add(-time.Minute), CompletedAt: &finished,
		Metadata: map[string]string{agentservice.TaskOutcomeKey: agentservice.TaskOutcomeDone},
	}
	if err := store.SaveRun(outcomeRun); err != nil {
		t.Fatal(err)
	}
	j := &desktopLongJob{ID: "job_adopt", InstanceID: inst.ID, SessionID: sess.ID, SourceRun: sourceRun, Status: "done", OutcomeState: "sent", OutcomeRun: outcomeRun.ID}
	if err := desktopLongJobReconcileWaitingCommitment(context.Background(), svc, c, j, sourceRun); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetCommitment(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusCompleted {
		t.Fatalf("commitment=%#v", got)
	}
}

func TestDesktopControlTaskLabelFollowsTheWorksLanguage(t *testing.T) {
	// The label sits next to the person's own task in the list, so it speaks
	// the language that task is written in. An empty reference — the lookup
	// failed — defaults to Chinese, the product's first language.
	if got := desktopControlTaskLabel("outcome", "帮我盯着训练跑完"); got != "后台任务完成汇报" {
		t.Fatalf("zh outcome = %q", got)
	}
	if got := desktopControlTaskLabel("watch", "帮我盯着训练跑完"); got != "后台长任务巡查" {
		t.Fatalf("zh watch = %q", got)
	}
	if got := desktopControlTaskLabel("continue", "把模型再练一轮"); got != "自动继续上一步" {
		t.Fatalf("zh continue = %q", got)
	}
	if got := desktopControlTaskLabel("outcome", "watch the training run"); got != "Background task report" {
		t.Fatalf("en outcome = %q", got)
	}
	if got := desktopControlTaskLabel("watch", "watch the training run"); got != "Background job check" {
		t.Fatalf("en watch = %q", got)
	}
	if got := desktopControlTaskLabel("continue", "train one more epoch"); got != "Resuming the previous step" {
		t.Fatalf("en continue = %q", got)
	}
	if got := desktopControlTaskLabel("outcome", ""); got != "后台任务完成汇报" {
		t.Fatalf("empty reference must default to Chinese, got %q", got)
	}
	// A mixed request with any Han at all is a Chinese speaker's request.
	if got := desktopControlTaskLabel("outcome", "train 模型 then report"); got != "后台任务完成汇报" {
		t.Fatalf("mixed reference = %q", got)
	}
}

func TestLongJobOutcomeConcurrentScheduleStartsAtMostOneRun(t *testing.T) {
	d100Env(t)
	var sends int32
	prevSend := desktopLongJobOutcomeSend
	t.Cleanup(func() { desktopLongJobOutcomeSend = prevSend })
	desktopLongJobOutcomeSend = func(_ context.Context, _ *desktopLongJob, _ string) (string, error) {
		atomic.AddInt32(&sends, 1)
		time.Sleep(30 * time.Millisecond)
		return "run_single", nil
	}
	j := &desktopLongJob{
		ID: "job_race", InstanceID: "inst", SessionID: "sess_race",
		Status: "done", LastTail: "APK built", Started: time.Now().Add(-time.Minute),
	}
	if err := desktopLongJobSave(j); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Pass a stale copy with empty OutcomeState to simulate poll + release racing.
			stale := *j
			_ = desktopLongJobScheduleOutcome(context.Background(), &stale)
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&sends); got != 1 {
		t.Fatalf("expected exactly 1 outcome run under concurrent scheduling, got %d", got)
	}
}
