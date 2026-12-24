package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// When the LLM classifier times out while an open commitment is waiting, the
// structural fallback does NOT guess via keyword tables and NEVER launches an
// unverified new task; it returns an Undecided non-task reply.
func TestIntakeFallbackFailsSafeWhileAQuestionIsOpen(t *testing.T) {
	pending := Commitment{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}
	for _, content := range []string{"已经存入知识库，你检索下", "帮我把桌面上那个文件删了", "算了", "already uploaded"} {
		got := intakeFallbackDecision(content, "timeout", "", "", &pending)
		if got.Kind != "reply" || !got.Undecided {
			t.Fatalf("intakeFallbackDecision(%q) = %+v, want Undecided non-task reply", content, got)
		}
		if got.Instruction != "" {
			t.Fatalf("intakeFallbackDecision(%q) carried instruction %q", content, got.Instruction)
		}
	}
}

// With no open question, worded messages still fail safe as Undecided non-task
// replies while pure punctuation/emoji settles structurally as a reaction.
func TestIntakeFallbackWithoutAnOpenQuestionIsStructural(t *testing.T) {
	if got := intakeFallbackDecision("帮我把桌面上那个文件删了", "timeout", "", "", nil); got.Kind != "reply" || !got.Undecided {
		t.Fatalf("got = %+v, want Undecided reply", got)
	}
	if got := intakeFallbackDecision("你好", "timeout", "", "", nil); got.Kind != "reply" || !got.Undecided {
		t.Fatalf("got = %+v, want Undecided reply", got)
	}
	if got := intakeFallbackDecision("👍", "timeout", "", "", nil); got.Kind != "reply" || got.Undecided || got.Reason != "reaction" {
		t.Fatalf("got = %+v, want structural reaction reply", got)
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

// When the classifier misses while a commitment is waiting, IntakeBotMessage
// fails safe (kind="ask", spec=true) and never starts a duplicate task.
func TestIntakeFailsSafeWhenClassifierMissesWithOpenQuestion(t *testing.T) {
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
	if out.Kind == "new" {
		t.Fatalf("classifier outage must not open a duplicate task: %+v", out)
	}
	if !(out.Kind == "continue" && out.CommitmentID == c.ID) && !(out.Kind == "ask" && out.Spec) {
		t.Fatalf("expected direct continue on %s or fail-safe ask/spec, got %+v", c.ID, out)
	}
}

// Shadow commitments stamped with the instance id (no hub bot_id at create
// time) must still surface under the hub bot that owns that instance, and a
// supplement against them must persist without a false scope mismatch.
func TestIntakeSeesShadowCommitmentsStampedWithInstanceID(t *testing.T) {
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
	const hubBot = "bot_shadow_owner"
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-shadow-instance",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID, // shadowCreateCommitmentForRun fallback
		SessionID: sess.ID,
		Title:     "整理报告",
		Request:   "整理一份报告",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run_shadow", "maclawsrv", "test", time.Hour); err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	open, runs := svc.intakeOpenCommitments(ctx, p, hubBot, inst.ID)
	if len(open) != 1 || open[0].ID != c.ID {
		t.Fatalf("intakeOpenCommitments = %+v runs=%v, want the instance-stamped commitment", open, runs)
	}
	if err := svc.persistIntakeCommitmentRequirement(ctx, p, hubBot, inst.ID, "只要前五条", BotIntake{
		Kind:         "supplement",
		CommitmentID: c.ID,
		Instruction:  "只要前五条",
	}); err != nil {
		t.Fatalf("persistIntakeCommitmentRequirement rejected shadow ownership: %v", err)
	}
	exists, err := store.CommitmentRequirementExists(ctx, c.ID, commitmentRequirementIDForContent("只要前五条"))
	if err != nil || !exists {
		t.Fatalf("requirement not durable: exists=%v err=%v", exists, err)
	}
}
