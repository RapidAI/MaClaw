package agentservice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The context the classifier reads has to name the question that is open.
//
// Without it the classifier sees only "waiting for your answer" and has to
// guess what the answer is for, so the person's reply to that question
// looks like a new job (2026-12-13: 「已经在电脑 前面了」 answered 「你到
// Windows 前跟我说一声，我再开隧道」 and was filed as a task of its own).
func TestIntakePromptNamesTheQuestionThatIsOpen(t *testing.T) {
	if !strings.Contains(botIntakeSystem, "waiting_for") {
		t.Fatal("the classifier prompt never explains the waiting_for line")
	}
	c := Commitment{
		ID:           "c1",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "你到 Windows 前跟我说一声，我再开隧道",
		Title:        "在 Mac mini 上训练",
	}
	prompt := intakeUserPromptClean("已经在电脑 前面了", BotIntakeInput{Lang: "zh", Phase: "execute"}, nil, []Commitment{c})
	if !strings.Contains(prompt, "waiting_for: 你到 Windows 前跟我说一声，我再开隧道") {
		t.Fatalf("the prompt does not carry the question:\n%s", prompt)
	}
}

// A decision model that is confident and wrong must not open a task for a
// reply to the question that is open. The local table decides this, and it
// is only allowed to speak because the question is on the record.
func TestPendingAnswerKeepsTheAnswerWithItsQuestion(t *testing.T) {
	commitments := []Commitment{{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "你到 Windows 前跟我说一声，我再开隧道",
	}}
	out := BotIntake{Kind: "new", Instruction: "已经在电脑 前面了", Ack: "我先按你准备开始用电脑来处理", Pace: "direct", Phase: "execute"}
	got := pendingAnswerKeepsTheAnswerWithItsQuestion("已经在电脑 前面了", out, commitments)
	if got.Kind != "continue" {
		t.Fatalf("kind = %q, want continue: the reply answers the question that is open", got.Kind)
	}
	if got.CommitmentID != "commitment_open_question" {
		t.Fatalf("commitment = %q, want the open one", got.CommitmentID)
	}
	if got.Instruction != "" {
		t.Fatalf("instruction = %q, want empty: the words are the answer, not a work order", got.Instruction)
	}
	if got.Ack == "" || got.Ack == out.Ack {
		t.Fatalf("ack = %q, want the line of an answer, not the line of a task", got.Ack)
	}
}

// A new order stays a new order while a question is open. The person can
// order something else while waiting, and swallowing that order is worse
// than the mistake this table is here to stop.
func TestPendingAnswerKeepsANewOrderWhileAQuestionIsOpen(t *testing.T) {
	commitments := []Commitment{{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "你到 Windows 前跟我说一声，我再开隧道",
	}}
	for _, content := range []string{"帮我把桌面上那个文件删了", "另外帮我查一下天气"} {
		out := BotIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute"}
		got := pendingAnswerKeepsTheAnswerWithItsQuestion(content, out, commitments)
		if got.Kind != "new" {
			t.Fatalf("%q: kind = %q, want new: a real request must not be swallowed", content, got.Kind)
		}
	}
}

// Without the question on the record the table has nothing to go by, so the
// decision model stands. A reply and a new short order look the same
// without it, and a swallowed request is the worse mistake.
func TestPendingAnswerNeedsTheQuestionOnRecord(t *testing.T) {
	commitments := []Commitment{{
		ID:         "commitment_open_question",
		Status:     CommitmentStatusWaiting,
		WaitReason: CommitmentWaitUserInput,
	}}
	out := BotIntake{Kind: "new", Instruction: "已经在电脑 前面了", Pace: "direct", Phase: "execute"}
	got := pendingAnswerKeepsTheAnswerWithItsQuestion("已经在电脑 前面了", out, commitments)
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new: without the question the decision stands", got.Kind)
	}
}

// The whole path: the classifier answers "new" for a reply to the open
// question, and the message still lands on the duty that was waiting.
func TestIntakeKeepsAConfidentNewOnTheOpenQuestion(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const bot = "bot_open_question"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-open-question",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     bot,
		SessionID: sess.ID,
		Title:     "在 Mac mini 上训练",
		Request:   "在 Mac mini 上训练一个模型",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, "你到 Windows 前跟我说一声，我再开隧道", c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	// A classifier that is confident and wrong: it reads the reply as work.
	confident := func(context.Context, string, string) (string, error) {
		return `{"kind":"new","ack":"我先按你准备开始用电脑来处理，具体要做什么你直接说一句就行。","instruction":"已经在电脑 前面了","pace":"direct","phase":"execute"}`, nil
	}
	out, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{
		BotID:   bot,
		Content: "已经在电脑 前面了",
		Phase:   "execute",
	}, confident)
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if out.Kind != "continue" {
		t.Fatalf("kind = %q, want continue: the answer belongs to the duty that asked", out.Kind)
	}
	if out.CommitmentID != c.ID {
		t.Fatalf("commitment = %q, want %q", out.CommitmentID, c.ID)
	}
	if out.Instruction != "" {
		t.Fatalf("instruction = %q, want empty", out.Instruction)
	}
}

// A card that parked before the question was recorded carries none, and the
// decision model is blind to it. The ask is in the chat, so it is recovered
// once, and the answer lands on the card that was waiting.
func TestIntakeRecoversTheQuestionOfACardThatParkedBefore(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const bot = "bot_legacy_card"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-legacy",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     bot,
		SessionID: sess.ID,
		Title:     "在 Mac mini 上训练",
		Request:   "在 Mac mini 上训练一个模型",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=?,open_question='' WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	if err := store.SaveMessage(Message{
		ID:         "msg_ask_legacy",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    "你到 Windows 前跟我说一声，我再开隧道",
		Metadata:   map[string]string{metaAskUserQuestion: "你到 Windows 前跟我说一声，我再开隧道"},
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	confident := func(context.Context, string, string) (string, error) {
		return `{"kind":"new","ack":"我先按你准备开始用电脑来处理。","instruction":"已经在电脑 前面了","pace":"direct","phase":"execute"}`, nil
	}
	out, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{
		BotID:   bot,
		Content: "已经在电脑 前面了",
		Phase:   "execute",
	}, confident)
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.OpenQuestion != "你到 Windows 前跟我说一声，我再开隧道" {
		t.Fatalf("open question = %q, want the question recovered from the chat", got.OpenQuestion)
	}
	if out.Kind != "continue" || out.CommitmentID != c.ID {
		t.Fatalf("kind=%q commitment=%q, want continue on %q", out.Kind, out.CommitmentID, c.ID)
	}
}

// The question a duty is waiting on belongs on the duty. The classifier can
// only tell a reply from a new job when it can read the question.
func TestCommitmentRecordsTheQuestionItWaitsOn(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-question",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_question",
		SessionID: sess.ID,
		Title:     "在 Mac mini 上训练",
		Request:   "在 Mac mini 上训练一个模型",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	msg := Message{
		ID:          "msg_ask",
		SessionID:   sess.ID,
		TenantID:    p.TenantID,
		UserID:      p.UserID,
		InstanceID:  inst.ID,
		Role:        MessageRoleAssistant,
		Content:     "你到 Windows 前跟我说一声，我再开隧道",
		Metadata:    map[string]string{metaAskUserQuestion: "你到 Windows 前跟我说一声，我再开隧道"},
		CreatedAt:   time.Now().UTC(),
	}
	if err := store.SaveMessage(msg); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	run := &Run{
		ID:                 "run_ask",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: msg.ID,
		Status:             RunStatusPaused,
		Metadata:           map[string]string{TaskOutcomeKey: TaskOutcomeAwaitingUser},
	}
	if err := store.SaveRun(*run); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_ask", CommitmentID: c.ID, RunID: run.ID, ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	svc.syncCommitmentOpenQuestion(store, lease, run)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.OpenQuestion != "你到 Windows 前跟我说一声，我再开隧道" {
		t.Fatalf("open question = %q, want the question the run asked", got.OpenQuestion)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("the duty must stay parked: status=%q wait=%q", got.Status, got.WaitReason)
	}
}

// A duty that leaves the waiting state must not keep the old question: the
// classifier would read it as the question that is open and send the
// person's next words after it.
func TestCommitmentDropsTheQuestionWhenTheWaitIsOver(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-done",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_question",
		SessionID: sess.ID,
		Title:     "在 Mac mini 上训练",
		Request:   "在 Mac mini 上训练一个模型",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, "你到 Windows 前跟我说一声，我再开隧道", c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	// The projection runs before the question is synced: the duty has
	// left the waiting state, so the question it carried is spent.
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusInProgress, CommitmentWaitNone, c.ID); err != nil {
		t.Fatalf("resume the commitment: %v", err)
	}
	run := &Run{ID: "run_done", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusSucceeded, Metadata: map[string]string{TaskOutcomeKey: TaskOutcomeDone}}
	lease := WorkerLease{LeaseID: "lease_done", CommitmentID: c.ID, RunID: run.ID, ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	svc.syncCommitmentOpenQuestion(store, lease, run)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.OpenQuestion != "" {
		t.Fatalf("open question = %q, want empty: the wait is over", got.OpenQuestion)
	}
}
