package agentservice

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

type verificationTestExecutor struct{ metadata map[string]string }

func (e *verificationTestExecutor) Execute(_ context.Context, _ ExecuteRequest) (*ExecuteResult, error) {
	return &ExecuteResult{Content: "已经发布好了", OutputType: "text/plain", Metadata: cloneMap(e.metadata)}, nil
}

func setupCommitmentVerificationService(t *testing.T, executor Executor) (*Service, *SQLiteStore, Principal, *Instance, *Session) {
	t.Helper()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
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
	return svc, store, p, inst, sess
}

func TestCommitmentVerificationAssessmentEvidenceClasses(t *testing.T) {
	external := Commitment{OriginalRequest: "发布一篇文章到知乎", CurrentSpec: "发布一篇文章到知乎"}
	direct := []VerificationFact{{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 https://example.test/1"}}
	run := &Run{Metadata: map[string]string{VerificationFactsKey: MarshalVerificationFacts(direct)}}
	got := assessCommitmentVerification(run, external, true)
	if got.EvidenceClass != VerificationEvidenceHostObserved || !strings.Contains(got.Evidence, "publish_confirmed") {
		t.Fatalf("direct fact assessment=%#v", got)
	}

	inferred := []VerificationFact{{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "steps succeeded"}}
	run.Metadata[VerificationFactsKey] = MarshalVerificationFacts(inferred)
	got = assessCommitmentVerification(run, external, true)
	if got.EvidenceClass != VerificationEvidenceHostInferred {
		t.Fatalf("inferred fact assessment=%#v", got)
	}

	run = &Run{Metadata: map[string]string{TaskOutcomeEvidenceKey: "verified post: https://example.test/1"}}
	got = assessCommitmentVerification(run, external, true)
	if got.EvidenceClass != VerificationEvidenceHostObserved {
		t.Fatalf("positive outcome evidence assessment=%#v", got)
	}

	run = &Run{Metadata: map[string]string{TaskOutcomeEvidenceKey: "undeclared"}}
	got = assessCommitmentVerification(run, external, true)
	if got.EvidenceClass != VerificationEvidenceNone || got.Evidence != "" || got.UnverifiedReason == "" {
		t.Fatalf("weak evidence must not verify external completion: %#v", got)
	}

	responseOnly := Commitment{OriginalRequest: "解释一下这个报错", CurrentSpec: "解释一下这个报错"}
	run = &Run{AssistantMessageID: "msg-1", Metadata: map[string]string{}}
	got = assessCommitmentVerification(run, responseOnly, commitmentRequiresExternalEvidence(responseOnly))
	if got.EvidenceClass != VerificationEvidenceResponseDelivery || !strings.Contains(got.Evidence, "msg-1") {
		t.Fatalf("response delivery assessment=%#v", got)
	}

	negated := Commitment{OriginalRequest: "整理一份报告，不要发布到外部平台", CurrentSpec: "整理一份报告，不要发布到外部平台"}
	if commitmentRequiresExternalEvidence(negated) {
		t.Fatalf("negated publish constraint must not require publish evidence")
	}
	selfDelivery := Commitment{OriginalRequest: "整理好结果发给我", CurrentSpec: "整理好结果发给我"}
	if commitmentRequiresExternalEvidence(selfDelivery) {
		t.Fatalf("ordinary delivery to the user must not require external-send evidence")
	}
}

func TestExternalCompletionSelfReportDowngradedBeforeCommitmentCompletion(t *testing.T) {
	ctx := context.Background()
	executor := &verificationTestExecutor{metadata: map[string]string{TaskOutcomeKey: TaskOutcomeDone}}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "发布一篇文章到知乎", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusPaused || run.Metadata[TaskOutcomeKey] != TaskOutcomeUnverified {
		t.Fatalf("self-reported external completion was not downgraded: run=%#v", run)
	}
	if run.Metadata[CommitmentVerificationDowngradedKey] != TaskOutcomeDone {
		t.Fatalf("downgrade marker missing: %#v", run.Metadata)
	}
	if msg == nil || !strings.Contains(msg.Content, "系统没有拿到可核验的结果证据") || !strings.Contains(msg.Metadata["send_to_user"], "系统没有拿到可核验的结果证据") {
		t.Fatalf("receipt did not carry the verification warning: %#v", msg)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	c := commitments[0]
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput || !c.CompletedAt.IsZero() {
		t.Fatalf("commitment completed on self-report: %#v", c)
	}
	var passed int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='verification_passed'`, c.ID).Scan(&passed); err != nil {
		t.Fatal(err)
	}
	if passed != 0 {
		t.Fatalf("verification_passed events=%d", passed)
	}
}

func TestHostVerificationFactsCompleteCommitmentWithStructuredEvidence(t *testing.T) {
	ctx := context.Background()
	facts := []VerificationFact{{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 https://example.test/article/1"}}
	executor := &verificationTestExecutor{metadata: map[string]string{
		TaskOutcomeKey:       TaskOutcomeDone,
		VerificationFactsKey: MarshalVerificationFacts(facts),
	}}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	run, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "发布一篇文章到知乎", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded || run.Metadata[TaskOutcomeKey] != TaskOutcomeDone {
		t.Fatalf("host-verified completion downgraded unexpectedly: %#v", run)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	c := commitments[0]
	if c.Status != CommitmentStatusCompleted || c.UnverifiedReason != "" {
		t.Fatalf("host-verified commitment=%#v", c)
	}
	var verification struct {
		Evidence        string   `json:"evidence"`
		EvidenceClass   string   `json:"evidence_class"`
		AcceptanceScope string   `json:"acceptance_scope"`
		Facts           []string `json:"facts"`
	}
	if err := json.Unmarshal([]byte(c.Verification), &verification); err != nil {
		t.Fatalf("verification json=%q err=%v", c.Verification, err)
	}
	if verification.EvidenceClass != VerificationEvidenceHostObserved || verification.AcceptanceScope != "not_criterion_specific" || len(verification.Facts) != 1 || !strings.Contains(verification.Evidence, "publish_confirmed") {
		t.Fatalf("structured verification=%#v raw=%s", verification, c.Verification)
	}
	var eventPayload string
	if err := store.db.QueryRow(`SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='verification_passed'`, c.ID).Scan(&eventPayload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eventPayload, VerificationEvidenceHostObserved) || !strings.Contains(eventPayload, "not_criterion_specific") {
		t.Fatalf("verification event payload=%s", eventPayload)
	}
	projections, err := svc.ListCommitmentProjections(ctx, 10)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections=%#v err=%v", projections, err)
	}
	if projections[0].VerificationEvidenceClass != VerificationEvidenceHostObserved || projections[0].VerificationAcceptanceScope != "not_criterion_specific" || len(projections[0].VerificationFacts) != 1 {
		t.Fatalf("projection verification=%#v", projections[0])
	}
}

func TestHostInferredCompletionIsMarkedAsIndirectEvidence(t *testing.T) {
	ctx := context.Background()
	facts := []VerificationFact{{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "桌面执行器观察到工具步骤成功结束"}}
	executor := &verificationTestExecutor{metadata: map[string]string{
		TaskOutcomeKey:       TaskOutcomeDone,
		VerificationFactsKey: MarshalVerificationFacts(facts),
	}}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "下载这个文件", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded || run.Metadata[VerificationEvidenceClassKey] != VerificationEvidenceHostInferred {
		t.Fatalf("inferred completion run=%#v", run)
	}
	if msg == nil || !strings.Contains(msg.Metadata["send_to_user"], "还没有逐项核验最终结果") {
		t.Fatalf("inferred evidence receipt lacks caveat: %#v", msg)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	if !strings.Contains(commitments[0].Verification, VerificationEvidenceHostInferred) {
		t.Fatalf("commitment verification=%s", commitments[0].Verification)
	}
}
