package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The fallback has to see the open commitment that is waiting for this
// person. On 2026-12-12 the bot on hub3 asked how to reach a Mac mini, the
// person answered in their own words, and the decision model timed out
// twice (8s + 5s). The fallback had no idea a question was open, so it
// read the answer as a work order and opened a SECOND task for it, while
// the card stayed on 「等待回复 / waiting for your answer」 forever.
func TestIntakeFallbackAnswersAnOpenQuestionInsteadOfOpeningATask(t *testing.T) {
	pending := Commitment{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}
	got := intakeFallbackDecision("已经存入知识库，你检索下", "timeout", "", "", &pending)
	if got.Kind != "continue" {
		t.Fatalf("kind = %q, want continue: the reply answers the question that is open", got.Kind)
	}
	if got.CommitmentID != pending.ID {
		t.Fatalf("commitment = %q, want %q", got.CommitmentID, pending.ID)
	}
	if got.Instruction != "" {
		t.Fatalf("instruction = %q, want empty: the words are the answer, not a work order", got.Instruction)
	}
	if got.Ack == "" {
		t.Fatal("the person reads no line")
	}
}

// A work order that names a new target is still a work order while a
// question is open. The person can order something else while waiting.
func TestIntakeFallbackKeepsANewOrderWhileAQuestionIsOpen(t *testing.T) {
	pending := Commitment{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}
	got := intakeFallbackDecision("帮我把桌面上那个文件删了", "timeout", "", "", &pending)
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new: a new order must not be swallowed by the open question", got.Kind)
	}
	if got.CommitmentID != "" {
		t.Fatalf("commitment = %q, want empty", got.CommitmentID)
	}
}

// A refusal ends the wait, it does not answer it. Running the work on a
// refusal would be worse than leaving the card waiting.
func TestIntakeFallbackTreatsARefusalAsNotAnAnswer(t *testing.T) {
	pending := Commitment{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}
	got := intakeFallbackDecision("算了", "timeout", "", "", &pending)
	if got.Kind == "continue" {
		t.Fatalf("kind = %q, want something that is not an answer: the person refused", got.Kind)
	}
}

// With no open question the fallback is unchanged: a work order starts the
// work, a greeting stays a chat line.
func TestIntakeFallbackWithoutAnOpenQuestionIsUnchanged(t *testing.T) {
	if got := intakeFallbackDecision("帮我把桌面上那个文件删了", "timeout", "", "", nil); got.Kind != "new" {
		t.Fatalf("kind = %q, want new", got.Kind)
	}
	if got := intakeFallbackDecision("你好", "timeout", "", "", nil); got.Kind != "reply" {
		t.Fatalf("kind = %q, want reply", got.Kind)
	}
}

// Only a wait that is on the person is an answer. A timer wait, an
// external wait and a resource wait keep their own wakeup.
func TestPendingAnswerCommitmentOnlyPicksAWaitOnThePerson(t *testing.T) {
	cases := []struct {
		name string
		wait string
		want bool
	}{
		{"user input", CommitmentWaitUserInput, true},
		{"manual review", CommitmentWaitManualReview, true},
		{"timer", CommitmentWaitTimer, false},
		{"external job", CommitmentWaitExternalJob, false},
		{"resource", CommitmentWaitResource, false},
		{"none", CommitmentWaitNone, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pendingAnswerCommitment([]Commitment{{
				ID:         "c1",
				Status:     CommitmentStatusWaiting,
				WaitReason: tc.wait,
			}})
			if tc.want && got == nil {
				t.Fatal("pendingAnswerCommitment = nil, want the commitment")
			}
			if !tc.want && got != nil {
				t.Fatalf("pendingAnswerCommitment = %+v, want nil", got)
			}
		})
	}
}

// A commitment that is not waiting is not an answer either: it is running
// or already open, and a reply to it is an ordinary message.
func TestPendingAnswerCommitmentSkipsCommitmentsThatAreNotWaiting(t *testing.T) {
	got := pendingAnswerCommitment([]Commitment{{
		ID:         "c1",
		Status:     CommitmentStatusInProgress,
		WaitReason: CommitmentWaitUserInput,
	}})
	if got != nil {
		t.Fatalf("pendingAnswerCommitment = %+v, want nil", got)
	}
}

// The whole intake path has to land the reply on the open commitment. The
// classifier is the one that timed out in the field, so the fallback is
// what decides there. This runs the real service against a real store, so
// the commitment is read the way it is read in production.
func TestIntakeAnswersTheOpenQuestionWhenTheClassifierMisses(t *testing.T) {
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
	const bot = "bot_pending_answer"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-pending-answer",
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
		CommitmentStatusWaiting, CommitmentWaitUserInput, "Mac mini 现在够不到。你方便怎么给？", c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	miss := func(context.Context, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	out, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{
		BotID:   bot,
		Content: "已经存入知识库，你检索下",
		Phase:   "chat",
	}, miss)
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if out.Kind != "continue" {
		t.Fatalf("kind = %q, want continue", out.Kind)
	}
	if out.CommitmentID != c.ID {
		t.Fatalf("commitment = %q, want %q", out.CommitmentID, c.ID)
	}
	if out.Instruction != "" {
		t.Fatalf("instruction = %q, want empty", out.Instruction)
	}
}
