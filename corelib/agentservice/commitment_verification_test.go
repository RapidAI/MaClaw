package agentservice

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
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
	if msg == nil || strings.Contains(msg.Content, "这件还不能确认已经完成") || strings.Contains(msg.Metadata["send_to_user"], "这件还不能确认已经完成") {
		t.Fatalf("receipt should not carry uncertain completion notice: %#v", msg)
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
	if verification.EvidenceClass != VerificationEvidenceHostObserved || verification.AcceptanceScope != "criterion_direct" || len(verification.Facts) != 1 || !strings.Contains(verification.Evidence, "publish_confirmed") {
		t.Fatalf("structured verification=%#v raw=%s", verification, c.Verification)
	}
	var eventPayload string
	if err := store.db.QueryRow(`SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='verification_passed'`, c.ID).Scan(&eventPayload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eventPayload, VerificationEvidenceHostObserved) || !strings.Contains(eventPayload, "criterion_direct") {
		t.Fatalf("verification event payload=%s", eventPayload)
	}
	projections, err := svc.ListCommitmentProjections(ctx, 10)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections=%#v err=%v", projections, err)
	}
	if projections[0].VerificationEvidenceClass != VerificationEvidenceHostObserved || projections[0].VerificationAcceptanceScope != "criterion_direct" || len(projections[0].VerificationFacts) != 1 {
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

// toolEmittingExecutor simulates a runtime whose tools really ran: it emits a
// successful tool.result event through the same service path the agent runtime
// uses, then returns a bare completion claim with no outcome metadata (the
// shape of hosts without a measurement hook, such as the interactive coding
// surface).
type toolEmittingExecutor struct {
	svc      *Service
	emitErr  bool
	toolName string
}

func (e *toolEmittingExecutor) Execute(_ context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	if e.svc != nil {
		name := strings.TrimSpace(e.toolName)
		if name == "" {
			name = "bash"
		}
		payload := map[string]any{"name": name}
		if e.emitErr {
			payload["error"] = true
		}
		_, _ = e.svc.AppendRunEvent(RunEvent{
			TenantID: req.Principal.TenantID, UserID: req.Principal.UserID,
			InstanceID: req.Instance.ID, SessionID: req.Session.ID, RunID: req.RunID,
			Type:    "tool.result",
			Payload: payload,
		})
	}
	return &ExecuteResult{Content: "已经部署好了", OutputType: "text/plain"}, nil
}

func TestMissingOutcomeHostKeepsLegacyCompletionButRecordsUnverified(t *testing.T) {
	ctx := context.Background()
	executor := &verificationTestExecutor{metadata: nil}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	// No outcome metadata and no tool activity: the interactive-coding shape.
	// The hard boundary must not rewrite this into a paused unverified run —
	// that would regress every ordinary run on hosts without outcome
	// measurement — but the completion must be honestly labeled unverified.
	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "部署这个服务到生产环境", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded {
		t.Fatalf("missing-outcome run must keep legacy success, got %#v", run)
	}
	if _, downgraded := run.Metadata[CommitmentVerificationDowngradedKey]; downgraded {
		t.Fatalf("missing outcome must not be treated as a false done claim: %#v", run.Metadata)
	}
	if msg == nil || strings.Contains(msg.Content, "不能只凭执行自述") {
		t.Fatalf("missing-outcome host must not get the downgrade notice: %#v", msg)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	c := commitments[0]
	if c.Status != CommitmentStatusCompleted || c.UnverifiedReason == "" {
		t.Fatalf("completion must persist with explicit unverified reason: %#v", c)
	}
}

func TestSuccessfulToolStepsProvideGenericInferenceEvidence(t *testing.T) {
	ctx := context.Background()
	executor := &toolEmittingExecutor{}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()
	executor.svc = svc

	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "部署这个服务到生产环境", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded {
		t.Fatalf("tool-backed completion must not be downgraded: %#v", run)
	}
	if run.Metadata[VerificationEvidenceClassKey] != VerificationEvidenceHostInferred {
		t.Fatalf("expected host_inferred evidence, metadata=%#v", run.Metadata)
	}
	if msg == nil || !strings.Contains(msg.Content, "还没有逐项核验最终结果") {
		t.Fatalf("inference caveat missing from receipt: %#v", msg)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	c := commitments[0]
	if c.Status != CommitmentStatusCompleted {
		t.Fatalf("commitment=%#v", c)
	}
	var payload string
	if err := store.db.QueryRow(`SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='verification_passed' ORDER BY created_at DESC LIMIT 1`, c.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, VerificationEvidenceHostInferred) || !strings.Contains(payload, "tool_steps_executed") {
		t.Fatalf("verification payload=%s", payload)
	}
}

func TestFailedToolStepsDoNotCountAsInferenceEvidence(t *testing.T) {
	ctx := context.Background()
	executor := &toolEmittingExecutor{emitErr: true}
	svc, _, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()
	executor.svc = svc

	run, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "部署这个服务到生产环境", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Metadata[VerificationEvidenceClassKey] == VerificationEvidenceHostInferred {
		t.Fatalf("failed tool steps must not become inference evidence: %#v", run.Metadata)
	}
}

func TestExternalEvidenceClassificationAvoidsAuthoringFalsePositives(t *testing.T) {
	cases := []struct {
		text     string
		external bool
	}{
		{"帮我写一封邮件回复客户", false},
		{"发邮件给客户确认报价", true},
		{"写一篇安装指南", false},
		{"安装这个依赖并验证", true},
		{"analyze the payload format", false},
		{"reorder the columns in the table", false},
		{"deploy the service", true},
		{"pay the invoice", true},
		{"整理一份报告发给我", false},
		{"把结果发送到群里", true},
		{"帮我写一篇发布稿", false},
	}
	for _, tc := range cases {
		c := Commitment{OriginalRequest: tc.text, CurrentSpec: tc.text}
		if got := commitmentRequiresExternalEvidence(c); got != tc.external {
			t.Fatalf("%q external=%v want %v", tc.text, got, tc.external)
		}
	}
}
func TestReadOnlyToolStepsDoNotCountAsInferenceEvidence(t *testing.T) {
	ctx := context.Background()
	// Research alone must not launder a pure narrative "I published it" claim
	// into inference evidence: read-only tools never change the world.
	executor := &toolEmittingExecutor{toolName: "web_search"}
	svc, _, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()
	executor.svc = svc

	run, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "部署这个服务到生产环境", Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Metadata[VerificationEvidenceClassKey] == VerificationEvidenceHostInferred {
		t.Fatalf("read-only research must not become inference evidence: %#v", run.Metadata)
	}
	if !toolResultCountsTowardVerification(map[string]any{"name": "bash"}) ||
		toolResultCountsTowardVerification(map[string]any{"name": "core:web_search"}) ||
		toolResultCountsTowardVerification(map[string]any{"name": "read_file"}) {
		t.Fatalf("tool classification wrong")
	}
}
func TestStrictPublishCriterionCannotBeSatisfiedByInference(t *testing.T) {
	ctx := context.Background()
	// Inference-grade steps prove work happened; they cannot prove an
	// irreversible publish. The strict publish criterion must demote the
	// completion back to unverified exactly like a no-evidence claim.
	facts := []VerificationFact{{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "steps ok"}}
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
	if run.Status != RunStatusPaused || run.Metadata[TaskOutcomeKey] != TaskOutcomeUnverified {
		t.Fatalf("inference-only publish completion must be demoted: %#v", run)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	if commitments[0].Status == CommitmentStatusCompleted {
		t.Fatalf("strict publish criterion completed on inference: %#v", commitments[0])
	}
}

func TestNonStrictCriterionInferredScopeRecorded(t *testing.T) {
	ctx := context.Background()
	executor := &toolEmittingExecutor{}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()
	executor.svc = svc

	if _, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "部署这个服务到生产环境", Metadata: map[string]string{"bot_id": inst.ID}}); err != nil {
		t.Fatal(err)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	c := commitments[0]
	if c.Status != CommitmentStatusCompleted {
		t.Fatalf("non-strict criterion must complete on inference: %#v", c)
	}
	if !strings.Contains(c.Verification, "criterion_inferred") || !strings.Contains(c.Verification, "criteria") {
		t.Fatalf("verification=%s", c.Verification)
	}
}
func TestCrossRunDirectMeasurementCountsTowardCompletion(t *testing.T) {
	ctx := context.Background()
	executor := &verificationTestExecutor{metadata: nil}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	// Seed a commitment whose earlier run measured the publish directly. The
	// reporting run under assessment executes nothing itself; the measurement
	// must still count because it belongs to the same commitment's lease chain.
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "m-seed", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID,
		Title: "发布一篇文章到知乎", Request: "发布一篇文章到知乎",
	})
	if err != nil {
		t.Fatal(err)
	}
	priorRun := Run{
		ID: "run_prior", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusSucceeded, StartedAt: time.Now(),
		Metadata: map[string]string{VerificationFactsKey: MarshalVerificationFacts([]VerificationFact{{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 https://example.test/1"}})},
	}
	if err := store.SaveRun(priorRun); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run_prior", "test", "worker-1", time.Minute); err != nil {
		t.Fatal(err)
	}

	reporting := &Run{ID: "run_reporting", Metadata: map[string]string{}}
	got := svc.assessRunVerificationEvidence(reporting, c, true)
	if got.EvidenceClass != VerificationEvidenceHostObserved {
		t.Fatalf("prior-run direct measurement must upgrade the assessment: %#v", got)
	}
	if gap := strictCriterionGap(got.Criteria); gap != nil {
		t.Fatalf("strict publish criterion must be covered across runs: %#v", gap)
	}

	// A different commitment must not borrow the measurement.
	other := c
	other.ID = "commitment-unrelated"
	got = svc.assessRunVerificationEvidence(reporting, other, true)
	if got.EvidenceClass == VerificationEvidenceHostObserved {
		t.Fatalf("measurement leaked across commitments: %#v", got)
	}
}

func TestMultiStrictCriterionRequiresEveryKind(t *testing.T) {
	criteria := `["用户要求：发布文章到知乎并支付会员订单"]`
	publishOnly := []VerificationFact{{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 x"}}
	cov := assessAcceptanceCriteriaCoverage(criteria, publishOnly)
	if len(cov) != 1 {
		t.Fatalf("coverage len=%d", len(cov))
	}
	if gap := strictCriterionGap(cov); gap == nil {
		t.Fatalf("publish-only facts must leave the payment strict gap open: %+v", cov[0])
	}
	if len(cov[0].MissingKinds) == 0 || cov[0].MissingKinds[0] != "payment_confirmed" {
		t.Fatalf("missing kinds must name payment_confirmed: %+v", cov[0].MissingKinds)
	}
	both := append(publishOnly, VerificationFact{Kind: "payment_confirmed", Source: "desktop_host", Summary: "已支付"})
	cov = assessAcceptanceCriteriaCoverage(criteria, both)
	if strictCriterionGap(cov) != nil || cov[0].Coverage != "direct" {
		t.Fatalf("both strict kinds present must be direct: %+v", cov[0])
	}
}

func TestNonStrictCriterionKindReconciliationRejectsMismatchedDirectFact(t *testing.T) {
	criteria := `["用户要求：下载季度报告"]`
	// A publish measurement is direct evidence of publishing, not of the
	// download: it must not launder the download criterion into direct.
	publishOnly := []VerificationFact{
		{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 x"},
		{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "steps"},
	}
	cov := assessAcceptanceCriteriaCoverage(criteria, publishOnly)
	if len(cov) != 1 || cov[0].Coverage == "direct" {
		t.Fatalf("mismatched direct fact must not cover download directly: %+v", cov)
	}
	// The same-kind measurement covers it directly.
	download := []VerificationFact{{Kind: "download_verified", Source: "agent_runtime", Summary: "已下载到: /tmp/r.pdf (100 bytes)"}}
	cov = assessAcceptanceCriteriaCoverage(criteria, download)
	if cov[0].Coverage != "direct" {
		t.Fatalf("download_verified must cover the download criterion directly: %+v", cov)
	}
	// A generic host measurement of the outcome covers non-strict effects too.
	generic := []VerificationFact{{Kind: "measurement", Source: "desktop_host", Summary: "verified by measurement"}}
	cov = assessAcceptanceCriteriaCoverage(criteria, generic)
	if cov[0].Coverage != "direct" {
		t.Fatalf("generic measurement must cover non-strict download: %+v", cov)
	}
}

func TestHostMeasuredDownloadLine(t *testing.T) {
	line := hostMeasuredDownloadLine(map[string]any{"name": "web_fetch", "result": "已下载到: /tmp/a.pdf (2048 bytes)"})
	if line == "" {
		t.Fatal("host download success line must be detected")
	}
	if hostMeasuredDownloadLine(map[string]any{"name": "web_fetch", "result": "已下载到: /tmp/a.pdf (1 bytes)", "error": true}) != "" {
		t.Fatal("error results must not count")
	}
	if hostMeasuredDownloadLine(map[string]any{"name": "web_fetch", "result": "模型声称已下载到: /tmp/a.pdf"}) != "" {
		t.Fatal("non-host-format text must not count")
	}
}

func TestMeasurementProjectionDoesNotLaunderTopicalMentions(t *testing.T) {
	// A longjob metric line that merely mentions orders is a generic
	// measurement, never a payment confirmation.
	if kind := measurementProjectionKind("已测得 订单处理准确率 0.91"); kind != "measurement" {
		t.Fatalf("topical order mention must stay generic measurement, got %s", kind)
	}
	if kind := measurementProjectionKind("verified post: https://example.com/p/1"); kind != "publish_confirmed" {
		t.Fatalf("explicit verified post must project publish_confirmed, got %s", kind)
	}
	if kind := measurementProjectionKind("verified payment order #123"); kind != "payment_confirmed" {
		t.Fatalf("explicit verified payment must project payment_confirmed, got %s", kind)
	}
}

func TestCrossRunFactsMeasuredBeforeSpecChangeDoNotValidate(t *testing.T) {
	ctx := context.Background()
	executor := &verificationTestExecutor{metadata: nil}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "m-spec", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID,
		Title: "发布一篇文章到知乎", Request: "发布一篇文章到知乎",
	})
	if err != nil {
		t.Fatal(err)
	}
	priorRun := Run{
		ID: "run_prior_spec", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusSucceeded, StartedAt: time.Now(),
		Metadata: map[string]string{VerificationFactsKey: MarshalVerificationFacts([]VerificationFact{{Kind: "publish_confirmed", Source: "desktop_host", Summary: "已发布 https://example.test/1"}})},
	}
	if err := store.SaveRun(priorRun); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run_prior_spec", "test", "worker-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	reporting := &Run{ID: "run_reporting_spec", Metadata: map[string]string{}}

	// A requirement added after the prior run started must exclude that run's
	// facts: the measurement predates the requirement it would validate.
	future := time.Now().Add(time.Minute).Unix()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO commitment_events(id,commitment_id,execution_epoch,type,actor,payload_json,created_at) VALUES(?,?,?,?,?,?,?)`, "ev_spec_future", c.ID, 1, "requirement_added", "user", `{"requirement_id":"r1"}`, future); err != nil {
		t.Fatal(err)
	}
	got := svc.assessRunVerificationEvidence(reporting, c, true)
	if got.EvidenceClass == VerificationEvidenceHostObserved {
		t.Fatalf("pre-spec-change measurement must not validate newer requirements: %#v", got)
	}

	// A requirement added before the prior run started keeps the measurement
	// eligible: the run executed under a spec already containing it.
	if _, err := store.db.ExecContext(ctx, `DELETE FROM commitment_events WHERE id=?`, "ev_spec_future"); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).Unix()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO commitment_events(id,commitment_id,execution_epoch,type,actor,payload_json,created_at) VALUES(?,?,?,?,?,?,?)`, "ev_spec_past", c.ID, 1, "requirement_added", "user", `{"requirement_id":"r1"}`, past); err != nil {
		t.Fatal(err)
	}
	got = svc.assessRunVerificationEvidence(reporting, c, true)
	if got.EvidenceClass != VerificationEvidenceHostObserved {
		t.Fatalf("post-spec-change measurement must still aggregate: %#v", got)
	}
}

func TestArtifactVerificationCoversOnlyMatchingWritingCriterion(t *testing.T) {
	criteria := `["用户要求：把分析报告写入 summary.md"]`
	facts := []VerificationFact{{Kind: "artifact_verified", Source: "agent_runtime", Summary: "已写入 /tmp/work/summary.md（120 字节）"}}
	cov := assessAcceptanceCriteriaCoverage(criteria, facts)
	if len(cov) != 1 || cov[0].Coverage != "direct" {
		t.Fatalf("matching artifact must cover the writing criterion directly: %+v", cov)
	}
	other := []VerificationFact{{Kind: "artifact_verified", Source: "agent_runtime", Summary: "已写入 /tmp/work/other.txt（9 字节）"}}
	cov = assessAcceptanceCriteriaCoverage(criteria, other)
	if cov[0].Coverage == "direct" {
		t.Fatalf("unrelated artifact must not cover the criterion: %+v", cov)
	}
	// An artifact is not generic outcome coverage: download criteria stay uncovered.
	dl := assessAcceptanceCriteriaCoverage(`["用户要求：下载季度报告"]`, facts)
	if dl[0].Coverage == "direct" {
		t.Fatalf("artifact must not launder a download criterion: %+v", dl)
	}
}

func TestHostMeasuredWriteLine(t *testing.T) {
	if hostMeasuredWriteLine(map[string]any{"name": "write_file", "result": "已写入 /tmp/a.md（42 字节）"}) == "" {
		t.Fatal("write success line must be detected")
	}
	if hostMeasuredWriteLine(map[string]any{"name": "write_file", "result": "已写入 /tmp/a.md（42 字节）", "error": true}) != "" {
		t.Fatal("error results must not count")
	}
	if hostMeasuredWriteLine(map[string]any{"name": "web_fetch", "result": "模型说已写入 /tmp/a.md（42 字节）"}) != "" {
		t.Fatal("non-host-format text must not count")
	}
}

func TestNegativeProbeEvidenceContradictsCompletion(t *testing.T) {
	criteria := `["用户要求：安装依赖并部署服务"]`
	facts := []VerificationFact{
		{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "steps ran"},
		{Kind: "install_failed", Source: "agent_runtime", Summary: "probe: command -v nginx exited 1"},
	}
	cov := assessAcceptanceCriteriaCoverage(criteria, facts)
	if contradictedCriterionGap(cov) == nil {
		t.Fatalf("failed install probe must contradict the install criterion: %+v", cov)
	}
	// Negative evidence blocks even non-strict criteria that inference would
	// otherwise cover.
	for _, c := range cov {
		if strings.Contains(c.Criterion, "安装") && c.Coverage != "contradicted" {
			t.Fatalf("install coverage=%s want contradicted", c.Coverage)
		}
	}
	// A positive measurement of the same kind contradicting nothing stays direct.
	ok := assessAcceptanceCriteriaCoverage(`["用户要求：下载报告"]`, []VerificationFact{{Kind: "download_verified", Source: "agent_runtime", Summary: "已下载到: /tmp/r.pdf (1 bytes)"}})
	if contradictedCriterionGap(ok) != nil {
		t.Fatal("no contradiction must be reported for a clean measurement")
	}
}

func TestProbeReconcileValidation(t *testing.T) {
	coverage := assessAcceptanceCriteriaCoverage(`["用户要求：安装 nginx 到服务器"]`, []VerificationFact{{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "s"}})
	if kind := ReconcileProbeSpec(VerificationProbeSpec{Effect: "install", Target: "nginx", Probe: "command -v nginx"}, coverage); kind != "install_verified" {
		t.Fatalf("valid install probe must reconcile, got %q", kind)
	}
	// Shell composition is rejected: the probe must not be able to perform
	// the effect it claims to observe.
	if ReconcileProbeSpec(VerificationProbeSpec{Effect: "install", Target: "nginx", Probe: "apt install nginx && echo ok"}, coverage) != "" {
		t.Fatal("composed probe must be void")
	}
	// A probe whose target the criterion never names measures something unrelated.
	if ReconcileProbeSpec(VerificationProbeSpec{Effect: "install", Target: "postgres", Probe: "command -v postgres"}, coverage) != "" {
		t.Fatal("unrelated target must be void")
	}
	// Strict effects are outside the probe domain.
	if ReconcileProbeSpec(VerificationProbeSpec{Effect: "publish", Target: "知乎", Probe: "curl -I https://x"}, coverage) != "" {
		t.Fatal("strict effect must be outside probe domain")
	}
}

func TestInterruptedDeliveredPDFCompletesCommitmentOnRecovery(t *testing.T) {
	ctx := context.Background()
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, EchoExecutor{})
	defer svc.Close()

	commitment, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_weather", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID,
		Title: "查询成都天气，生成PDF报告并发到聊天里", Request: "查询成都天气，生成PDF报告并发到聊天里",
		AcceptanceCriteria: `["用户要求：查询成都天气，生成PDF报告并发到聊天里"]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
	}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, commitment.ID, run.ID, "maclawsrv", "worker-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	// Runtime-module tool results can carry an empty body in the durable
	// outbox. A successful delivery-capable call is still the host measurement:
	// bot_generate_pdf returns an error unless the PDF was handed to chat.
	if _, err := svc.AppendRunEvent(RunEvent{
		ID: NewID("ev"), TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, RunID: run.ID,
		Type: agentruntime.EventToolResult, SchemaVersion: RunEventSchemaVersion,
		Payload: map[string]any{"name": "bot_generate_pdf", "result": ""},
	}); err != nil {
		t.Fatal(err)
	}

	svc.endInterrupted(p, run, restartNoticeStopped)
	got, err := store.GetRun(p.TenantID, p.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata[TaskOutcomeKey] != TaskOutcomeDone {
		t.Fatalf("delivered run recovered as %#v", got.Metadata)
	}
	var facts []VerificationFact
	if err := json.Unmarshal([]byte(got.Metadata[VerificationFactsKey]), &facts); err != nil || len(facts) == 0 || facts[0].Kind != "message_sent_confirmed" || !strings.Contains(facts[0].Summary, "bot_generate_pdf") {
		t.Fatalf("recovered verification facts=%q err=%v", got.Metadata[VerificationFactsKey], err)
	}
	commitment, err = store.GetCommitment(ctx, commitment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if commitment.Status != CommitmentStatusCompleted || commitment.WaitReason != CommitmentWaitNone || commitment.UnverifiedReason != "" {
		t.Fatalf("delivered commitment stayed open: %#v", commitment)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 || !strings.Contains(msgs[len(msgs)-1].Content, "重启前已经完成") {
		t.Fatalf("recovery notice does not explain the completed work: %#v", msgs)
	}
}

func TestRecoverCommitmentsAtStartupCompletesVerifiedWaitingRuns(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name        string
		runStatus   RunStatus
		taskOutcome string
		runError    string
		wait        string
	}{
		{name: "paused unverified", runStatus: RunStatusPaused, taskOutcome: TaskOutcomeUnverified, wait: CommitmentWaitUserInput},
		{name: "interrupted then blocked", runStatus: RunStatusFailed, taskOutcome: TaskOutcomeBlocked, runError: "interrupted by restart", wait: CommitmentWaitManualReview},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, p, inst, sess := setupCommitmentVerificationService(t, EchoExecutor{})
			defer svc.Close()

			commitment, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
				MessageID: "msg_" + tc.name, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID,
				Title: "查询成都天气，生成PDF报告并发到聊天里", Request: "查询成都天气，生成PDF报告并发到聊天里",
				AcceptanceCriteria: `["用户要求：查询成都天气，生成PDF报告并发到聊天里"]`,
			})
			if err != nil {
				t.Fatal(err)
			}
			metadata := map[string]string{TaskOutcomeKey: tc.taskOutcome}
			if tc.runStatus == RunStatusPaused {
				metadata[VerificationFactsKey] = MarshalVerificationFacts([]VerificationFact{
					{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "桌面执行器观察到工具步骤成功结束"},
					{Kind: "message_sent_failed", Source: "verification_probe", Summary: "probe: [stderr] bash: pdftotext: command not found"},
				})
			}
			run := Run{
				ID: NewID("run"), TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID,
				Status: tc.runStatus, Error: tc.runError, StartedAt: time.Now().Add(-time.Minute), Metadata: metadata,
			}
			if err := store.SaveRun(run); err != nil {
				t.Fatal(err)
			}
			epoch, err := store.BeginExecution(ctx, commitment.ID, run.ID, "maclawsrv", "worker-1", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			lease, err := store.ActiveLeaseForRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.AppendRunEvent(RunEvent{
				ID: NewID("ev"), TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, RunID: run.ID,
				Type: agentruntime.EventToolResult, SchemaVersion: RunEventSchemaVersion,
				Payload: map[string]any{"name": "bot_generate_pdf", "result": ""},
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(tc.runStatus), tc.taskOutcome, tc.runError); err != nil {
				t.Fatal(err)
			}
			commitment, err = store.GetCommitment(ctx, commitment.ID)
			if err != nil || commitment.Status != CommitmentStatusWaiting || commitment.WaitReason != tc.wait {
				t.Fatalf("pre-recovery commitment=%#v err=%v", commitment, err)
			}

			if n := svc.RecoverCommitmentsAtStartup(ctx); n != 1 {
				t.Fatalf("startup recovery actions=%d", n)
			}
			commitment, err = store.GetCommitment(ctx, commitment.ID)
			if err != nil {
				t.Fatal(err)
			}
			if commitment.Status != CommitmentStatusCompleted || commitment.WaitReason != CommitmentWaitNone || !strings.Contains(commitment.Verification, "message_sent_confirmed") {
				t.Fatalf("verified waiting commitment stayed open: %#v", commitment)
			}
		})
	}
}

func TestGradeProbeResult(t *testing.T) {
	pos := GradeProbeResult("install_verified", "command -v nginx: /usr/sbin/nginx", 0, false, false)
	if pos == nil || pos.Kind != "install_verified" {
		t.Fatalf("exit 0 must produce the direct fact: %+v", pos)
	}
	neg := GradeProbeResult("install_verified", "command -v nginx: not found", 1, false, false)
	if neg == nil || neg.Kind != "install_failed" {
		t.Fatalf("exit 1 must produce negative evidence: %+v", neg)
	}
	if GradeProbeResult("install_verified", "", -1, true, false) != nil {
		t.Fatal("timeout is uncertainty, not refutation")
	}
	if GradeProbeResult("install_verified", "", -1, false, true) != nil {
		t.Fatal("exec error is uncertainty, not refutation")
	}
	if GradeProbeResult("", "x", 0, false, false) != nil {
		t.Fatal("void probe produces nothing")
	}
	if missing := GradeProbeResult("pdf_sent", "bash: line 1: pdftotext: command not found", 1, false, false); missing != nil {
		t.Fatalf("missing probe binary became negative evidence: %+v", missing)
	}
	if missing := GradeProbeResult("pdf_sent", "[stderr] bash: pdftotext: command not found", 1, false, false); missing != nil {
		t.Fatalf("stderr-prefixed missing probe binary became negative evidence: %+v", missing)
	}
	if targetMissing := GradeProbeResult("install_verified", "command -v nginx: not found", 1, false, false); targetMissing == nil || targetMissing.Kind != "install_failed" {
		t.Fatalf("real target absence no longer counts negative: %+v", targetMissing)
	}
}

func TestReadOnlyInspectionRequestsDoNotRequireExternalEffectEvidence(t *testing.T) {
	readOnlyCases := []string{
		// Real Bot 7 regression (2026-12-24): viewing a GitHub repo's commits & releases
		"打开 GitHub 仓库 github.com/rapidai/maclaw，查看该仓库的主要内容：README 介绍、项目用途、主要目录与文件结构、star/fork 情况、最近提交与发布记录等，并给出简要总结。",
		"查看 github.com/rapidai/maclaw 的提交和发布",
		"查看后台的发布记录和下载统计",
		"检查最近提交和部署状态",
		"查看合并提交和历史发布",
		"view recent commits and release history",
		"check payment status and download link",
		"inspect deploy log and install guide",
	}
	for _, req := range readOnlyCases {
		c := Commitment{OriginalRequest: req, CurrentSpec: req}
		if commitmentRequiresExternalEvidence(c) {
			t.Errorf("read-only request falsely required external evidence: %q", req)
		}
		if effects := criterionExternalEffects(req); len(effects) > 0 {
			t.Errorf("read-only request falsely matched external effects %+v: %q", effects, req)
		}
	}

	actionCases := []struct {
		req      string
		wantKind string
	}{
		{"查看小红书账号状态，然后发布一篇文章", "publish_confirmed"},
		{"发布文章到知乎", "publish_confirmed"},
		{"发布指南到官网", "publish_confirmed"},
		{"查看仓库并提交 PR", "submit_verified"},
		{"提交报告给老板", "submit_verified"},
		{"查看价格后下单购买", "payment_confirmed"},
		{"在最近提交的代码里修复 bug 并提交", "submit_verified"},
		{"检查测试通过后部署到生产环境", "deploy_verified"},
		{"帮我查看这个页面的下载和安装说明，并下载安装包", "download_verified"},
		{"下载日志并排查问题", "download_verified"},
		{"上传日志到排障平台", "upload_verified"},
		{"删除日志和临时目录", "delete_verified"},
		{"删除目录 /tmp/old", "delete_verified"},
		{"发布一篇安装指南", "publish_confirmed"},
		{"check the draft and then publish it", "publish_confirmed"},
		{"check the draft and publish it", "publish_confirmed"},
		{"check the price and pay", "payment_confirmed"},
	}
	for _, tc := range actionCases {
		c := Commitment{OriginalRequest: tc.req, CurrentSpec: tc.req}
		if !commitmentRequiresExternalEvidence(c) {
			t.Errorf("external action request missed external evidence requirement: %q", tc.req)
		}
		effects := criterionExternalEffects(tc.req)
		found := false
		for _, eff := range effects {
			if eff.Kind == tc.wantKind {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("external action request %q expected effect %q, got %+v", tc.req, tc.wantKind, effects)
		}
	}
}

func TestGitHubRepoInspectionCompletesWithoutUnverifiedWarning(t *testing.T) {
	ctx := context.Background()
	facts := []VerificationFact{{Kind: "desktop_steps_succeeded", Source: "desktop_host", Summary: "桌面执行器观察到工具步骤成功结束"}}
	executor := &verificationTestExecutor{metadata: map[string]string{
		TaskOutcomeKey:       TaskOutcomeDone,
		VerificationFactsKey: MarshalVerificationFacts(facts),
	}}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	req := "打开 GitHub 仓库 github.com/rapidai/maclaw，查看该仓库的主要内容：README 介绍、项目用途、主要目录与文件结构、star/fork 情况、最近提交与发布记录等，并给出简要总结。"
	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: req, Metadata: map[string]string{"bot_id": inst.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded || run.Metadata[TaskOutcomeKey] != TaskOutcomeDone {
		t.Fatalf("read-only GitHub inspection was downgraded: status=%s meta=%#v", run.Status, run.Metadata)
	}
	if msg == nil || strings.Contains(msg.Content, "还不能确认已经完成") || strings.Contains(msg.Metadata["send_to_user"], "还不能确认已经完成") {
		t.Fatalf("read-only GitHub inspection received unverified warning: %#v", msg)
	}
	if strings.Contains(msg.Content, "还没有逐项核验最终结果") {
		t.Fatalf("read-only GitHub inspection received external-effect caveat: %#v", msg)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	if commitments[0].Status != CommitmentStatusCompleted || commitments[0].WaitReason != CommitmentWaitNone {
		t.Fatalf("read-only GitHub inspection commitment did not complete: %#v", commitments[0])
	}
}

func TestStructuredRequiredEffectsOverrideKeywordHeuristics(t *testing.T) {
	ctx := context.Background()
	// Request contains strong publish/submit keywords, but explicitly declares
	// required_effects="none" (read-only). It must complete without unverified
	// downgrade or keyword scanning.
	readOnlyExec := &verificationTestExecutor{metadata: map[string]string{
		TaskOutcomeKey:     TaskOutcomeDone,
		RequiredEffectsKey: "none",
	}}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, readOnlyExec)
	defer svc.Close()

	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{
		Content:  "查看并整理发布和提交记录",
		Metadata: map[string]string{"bot_id": inst.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusSucceeded || run.Metadata[TaskOutcomeKey] != TaskOutcomeDone {
		t.Fatalf("declared read-only run downgraded: status=%s meta=%#v", run.Status, run.Metadata)
	}
	if strings.Contains(msg.Content, "还不能确认已经完成") {
		t.Fatalf("declared read-only run got unverified warning: %q", msg.Content)
	}
	if cs, _ := store.ListCommitments(ctx, 10); len(cs) != 1 || cs[0].Status != CommitmentStatusCompleted {
		t.Fatalf("declared read-only commitment=%#v", cs)
	}

	// Conversely, a non-Chinese/non-English request with NO keywords at all
	// MUST still be downgraded when it declares required_effects=["publish_confirmed"]
	// without a matching direct host fact.
	publishExec := &verificationTestExecutor{metadata: map[string]string{
		TaskOutcomeKey:     TaskOutcomeDone,
		RequiredEffectsKey: `["publish_confirmed"]`,
	}}
	svc2, _, p2, inst2, sess2 := setupCommitmentVerificationService(t, publishExec)
	defer svc2.Close()

	run2, msg2, err := svc2.PostMessage(ctx, p2, inst2.ID, sess2.ID, PostMessageInput{
		Content:  "記事を公開して",
		Metadata: map[string]string{"bot_id": inst2.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run2.Status != RunStatusPaused || run2.Metadata[TaskOutcomeKey] != TaskOutcomeUnverified {
		t.Fatalf("declared publish_confirmed without fact was not downgraded: status=%s meta=%#v", run2.Status, run2.Metadata)
	}
	if run2.Metadata[TaskOutcomeNoticeAttached] != "1" || msg2.Metadata[TaskOutcomeNoticeAttached] != "1" {
		t.Fatalf("expected task_outcome_notice_attached=1, run=%#v msg=%#v", run2.Metadata, msg2.Metadata)
	}

	// Negative probe fact contradicts declared publish_confirmed effect.
	cov := assessDeclaredEffectsCoverage(
		[]criterionEffect{{Kind: "publish_confirmed", Strict: true}},
		[]VerificationFact{{Kind: "publish_failed", Source: "verification_probe", Summary: "not found"}},
	)
	if len(cov) != 1 || cov[0].Coverage != "contradicted" {
		t.Fatalf("expected contradicted coverage, got %#v", cov)
	}
}

func TestRunRequiredEffectsFromDesktopDeliverablesContract(t *testing.T) {
	run := &Run{ID: "run_ro_link_lookup", Metadata: map[string]string{}}
	recordDesktopRunRequiredEffects(run.ID, nil, true)
	defer clearDesktopRunRequiredEffects(run.ID)

	effects, declared := runRequiredEffects(run)
	if !declared || len(effects) != 0 {
		t.Fatalf("expected declared empty effects for read-only lookup, got effects=%#v declared=%v", effects, declared)
	}
	if run.Metadata[RequiredEffectsKey] != "" {
		t.Fatalf("runRequiredEffects must stay read-only and not mutate run.Metadata, got %q", run.Metadata[RequiredEffectsKey])
	}

	c := Commitment{
		OriginalRequest:    "用户要钻石迷情 v1.0.1 安装包下载链接。如果 v1.0.1 的 Release 还没正式发布或资产尚未上传完成，就去 Actions 里找到构建状态并把 artifact 下载链接回复给用户。",
		AcceptanceCriteria: `["用户要求：如果 v1.0.1 的 Release 还没正式发布或资产尚未上传完成，就去 Actions 里找到构建状态并把 artifact 下载链接回复给用户"]`,
	}
	if commitmentRequiresExternalEvidenceForRun(c, run) {
		t.Fatalf("read-only link lookup with model-declared required_effects=[] must not require external mutation evidence")
	}
}
