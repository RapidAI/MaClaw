package agentservice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestParseVerificationProbeSpecs(t *testing.T) {
	text := "前言\n```yaml\nverify:\n - effect: download\n   target: /tmp/report.pdf\n   probe: \"test -f /tmp/report.pdf\"\n - effect: install\n   target: nginx\n   probe: \"command -v nginx\"\n```\n后续解释"
	specs := ParseVerificationProbeSpecs(text)
	if len(specs) != 2 {
		t.Fatalf("specs=%#v", specs)
	}
	if specs[0].Effect != "download" || specs[0].Target != "/tmp/report.pdf" || specs[0].Probe != "test -f /tmp/report.pdf" {
		t.Fatalf("first spec=%#v", specs[0])
	}
	if ParseVerificationProbeSpecs("没有声明") != nil {
		t.Fatal("prose without a verify block must produce no specs")
	}
}

func TestVerificationProbeEventsEnterMeasuredPoolWithoutToolSteps(t *testing.T) {
	executor := &verificationTestExecutor{}
	svc, _, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()

	appendProbe := func(runID string, event verificationProbeExecutionEvent) {
		t.Helper()
		_, err := svc.AppendRunEvent(RunEvent{
			TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, RunID: runID,
			Type: agentruntime.EventToolResult,
			Payload: map[string]any{
				"name":   VerificationProbeToolName,
				"result": marshalVerificationProbeExecutionEvent(event),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendProbe("run-probe", verificationProbeExecutionEvent{Kind: "download_verified", Output: "/tmp/report.pdf", ExitCode: 0})
	appendProbe("run-probe", verificationProbeExecutionEvent{Kind: "install_verified", Output: "not found", ExitCode: 1})
	appendProbe("run-probe", verificationProbeExecutionEvent{Output: "invalid", ExitCode: 0, InvalidReason: "unreconciled"})

	facts := svc.inMemoryMeasuredVerificationFacts("run-probe")
	if len(facts) != 2 {
		t.Fatalf("facts=%#v", facts)
	}
	if facts[0].Kind != "download_verified" || facts[0].Source != "verification_probe" {
		t.Fatalf("positive fact=%#v", facts[0])
	}
	if facts[1].Kind != "install_failed" || facts[1].Source != "verification_probe" {
		t.Fatalf("negative fact=%#v", facts[1])
	}
	if got := svc.runSuccessfulToolSteps("run-probe"); got != 0 {
		t.Fatalf("probe measurement must not count as work steps, got %d", got)
	}
	if toolResultCountsTowardVerification(map[string]any{"name": VerificationProbeToolName}) {
		t.Fatal("verification_probe must be excluded from tool_steps inference")
	}
}

func TestVerificationProbePlanForRunFindsMissingProbeableEffect(t *testing.T) {
	ctx := context.Background()
	executor := &verificationTestExecutor{}
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, executor)
	defer svc.Close()
	c, created, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-probe-plan", TenantID: p.TenantID, UserID: p.UserID,
		BotID: inst.ID, SessionID: sess.ID, Request: "请下载文件到 /tmp/report.pdf",
	})
	if err != nil || !created {
		t.Fatalf("create commitment created=%v err=%v", created, err)
	}
	run := Run{ID: "run-probe-plan", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusRunning}
	if err := store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", "test-worker", time.Minute); err != nil {
		t.Fatal(err)
	}
	directCoverage := assessAcceptanceCriteriaCoverage(c.AcceptanceCriteria, nil)
	plan, ok := svc.verificationProbePlanForRun(&run)
	if !ok || len(plan.missing) == 0 {
		t.Fatalf("plan missing: ok=%v criteria=%s directCoverage=%#v coverage=%#v", ok, c.AcceptanceCriteria, directCoverage, plan.coverage)
	}
	if plan.missing[0].Effect != "download" {
		t.Fatalf("missing=%#v", plan.missing)
	}
	if prompt := buildVerificationProbePrompt(plan); !strings.Contains(prompt, "effect: download") || !strings.Contains(prompt, "/tmp/report.pdf") {
		t.Fatalf("prompt=%q", prompt)
	}
}

func TestCoreAgentExecutorVerificationProbeEndToEnd(t *testing.T) {
	var calls atomic.Int64
	promptSeen := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		verificationRequest := false
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			for _, message := range payload.Messages {
				if message.Role == "user" && strings.Contains(message.Content, "[系统验证请求]") {
					promptSeen = true
					verificationRequest = true
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		content := "报告已经下载完成。"
		if verificationRequest {
			content = "verify:\n - effect: download\n   target: /tmp/report.pdf\n   probe: \"go version\"\n"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}}})
	}))
	defer server.Close()

	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	executor := &CoreAgentExecutor{
		HTTPClient:                 server.Client(),
		AllowLocalBash:             true,
		LocalBashTrustedSingleUser: true,
		EnableVerificationProbes:   true,
	}
	defer executor.Close()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	executor.SetService(svc)

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	executor.LocalBashTenantID = tenant.ID
	executor.LocalBashUserID = user.ID
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: server.URL, MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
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

	run, msg, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{
		Content:  "请下载文件到 /tmp/report.pdf",
		Metadata: map[string]string{"bot_id": inst.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !promptSeen {
		t.Fatalf("verification round missing: calls=%d", calls.Load())
	}
	if msg == nil || msg.Content != "报告已经下载完成。" {
		t.Fatalf("user-visible answer must remain the original final answer: %#v", msg)
	}
	if run.Status != RunStatusSucceeded {
		t.Fatalf("run=%#v", run)
	}
	events, eventsErr := svc.ListRunEvents(ctx, p, run.ID, 0, 100)
	if eventsErr != nil {
		t.Fatalf("list events: %v", eventsErr)
	}
	for _, event := range events {
		if event.Type == agentruntime.EventToolResult {
			t.Logf("tool result event payload=%#v", event.Payload)
		}
	}
	facts := parseVerificationFacts(run.Metadata[VerificationFactsKey])
	found := false
	for _, fact := range facts {
		if fact.Kind == "download_verified" && fact.Source == "verification_probe" {
			found = true
		}
	}
	if !found {
		t.Fatalf("probe fact missing from run metadata: %#v", run.Metadata[VerificationFactsKey])
	}
	if run.Metadata[VerificationEvidenceClassKey] != VerificationEvidenceHostObserved {
		t.Fatalf("evidence metadata=%#v", run.Metadata)
	}
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil || len(commitments) != 1 {
		t.Fatalf("commitments=%#v err=%v", commitments, err)
	}
	if commitments[0].Status != CommitmentStatusCompleted {
		t.Fatalf("commitment did not complete on direct probe measurement: %#v", commitments[0])
	}
	if !strings.Contains(commitments[0].Verification, "download_verified") {
		t.Fatalf("commitment verification=%s", commitments[0].Verification)
	}
}
