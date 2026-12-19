package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

func TestReviewBudgetSharedCapIsAtomicAcrossTriggers(t *testing.T) {
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 5
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	const workers = 32
	var admitted int32
	var wg sync.WaitGroup
	reasons := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			trigger := codingagent.ReviewTriggerFinalReview
			if i%2 == 0 {
				trigger = codingagent.ReviewTriggerAdvisor
			}
			if reason := h.reserveCodingReviewCall("u1", "T1", trigger, 10); reason == "" {
				atomic.AddInt32(&admitted, 1)
				return
			} else {
				reasons <- reason
			}
		}(i)
	}
	wg.Wait()
	close(reasons)

	if admitted != 5 {
		t.Fatalf("admitted %d calls, want exactly the shared cap 5", admitted)
	}
	for reason := range reasons {
		if reason != "calls" && reason != "advisor_cap" {
			t.Fatalf("unexpected exhausted reason %q", reason)
		}
	}
	if calls, _, _, _ := h.reviewBudgetUsageSnapshot("u1", "T1"); calls != 5 {
		t.Fatalf("recorded calls = %d, want 5 (no lost update)", calls)
	}
}

func TestReviewBudgetIsScopedPerUserAndTask(t *testing.T) {
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("first call = %q", reason)
	}
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "calls" {
		t.Fatalf("same task across triggers = %q, want calls", reason)
	}
	if reason := h.reserveCodingReviewCall("u2", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("another user must have its own budget, got %q", reason)
	}
	if reason := h.reserveCodingReviewCall("u1", "T2", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("another task must have its own budget, got %q", reason)
	}
}

func TestReviewBudgetKeepsTheAdvisorSubCapAndSharesTheTotal(t *testing.T) {
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	for i := 0; i < codingAdvisorMaxCallsPerTask; i++ {
		if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
			t.Fatalf("advisor call %d = %q", i+1, reason)
		}
	}
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "advisor_cap" {
		t.Fatalf("fourth advisor call = %q, want advisor_cap", reason)
	}
	// The shared total still has room, so another trigger is not blocked by
	// the advisor's own sub-cap.
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("final review after advisor cap = %q, want admitted", reason)
	}
}

func TestReviewBudgetElapsedGateUsesTheTaskFirstCallTime(t *testing.T) {
	prevCalls, prevElapsed, prevNow := reviewBudgetMaxCalls, reviewBudgetMaxElapsed, reviewBudgetNow
	reviewBudgetMaxCalls = 100
	reviewBudgetMaxElapsed = 10 * time.Minute
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	reviewBudgetNow = func() time.Time { return now }
	t.Cleanup(func() {
		reviewBudgetMaxCalls, reviewBudgetMaxElapsed, reviewBudgetNow = prevCalls, prevElapsed, prevNow
	})
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("first call = %q", reason)
	}
	now = now.Add(9 * time.Minute)
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("call inside the window = %q", reason)
	}
	now = now.Add(2 * time.Minute)
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "elapsed" {
		t.Fatalf("call after the window = %q, want elapsed", reason)
	}
	// A fresh task starts its own clock.
	if reason := h.reserveCodingReviewCall("u2", "T1", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("fresh task clock = %q", reason)
	}
}

func TestReviewBudgetAccountsProviderUsageAfterTheAnswer(t *testing.T) {
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("reserve = %q", reason)
	}
	// Cost/tokens arrive only after the provider answers; recording them
	// never consumes another call or blocks a later one.
	h.recordCodingReviewBudgetUsage("u1", "T1", 120, 30, 0.25)
	h.recordCodingReviewBudgetUsage("u1", "T1", 10, 5, 0.1)
	calls, in, out, cost := h.reviewBudgetUsageSnapshot("u1", "T1")
	if calls != 1 || in != 130 || out != 35 || cost < 0.349 || cost > 0.351 {
		t.Fatalf("snapshot = calls:%d in:%d out:%d cost:%.3f", calls, in, out, cost)
	}
	if otherCalls, _, _, _ := h.reviewBudgetUsageSnapshot("u1", "T2"); otherCalls != 0 {
		t.Fatalf("another task must not see this usage, calls=%d", otherCalls)
	}
}

func TestReviewBudgetPlanUsageLandsInPlanBucketNotDisplayLabel(t *testing.T) {
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	goal, projectPath := "实现导出", "/proj/a"
	budgetKey := codingPlanBudgetTaskID(goal, projectPath)
	if reason := h.reserveCodingReviewCall("u1", budgetKey, codingagent.ReviewTriggerPlanSelfReview, 1); reason != "" {
		t.Fatalf("reserve = %q", reason)
	}
	h.appendCodingReviewLedgerWithBudgetKey("u1", budgetKey, codingagent.ReviewLedgerEntry{
		TaskID:        "coding-plan",
		Trigger:       codingagent.ReviewTriggerPlanSelfReview,
		ReviewerRole:  codingModelRoleReview,
		ReviewerModel: "review-model",
		Verdict:       codingagent.ReviewVerdictPass,
		InputTokens:   200,
		OutputTokens:  40,
		CostRMB:       0.12,
	})
	calls, in, out, cost := h.reviewBudgetUsageSnapshot("u1", budgetKey)
	if calls != 1 || in != 200 || out != 40 || cost < 0.119 || cost > 0.121 {
		t.Fatalf("plan bucket snapshot = calls:%d in:%d out:%d cost:%.3f", calls, in, out, cost)
	}
	if _, in, out, cost := h.reviewBudgetUsageSnapshot("u1", "coding-plan"); in != 0 || out != 0 || cost != 0 {
		t.Fatalf("display label bucket must stay empty, got in:%d out:%d cost:%.3f", in, out, cost)
	}
	entries := h.codingReviewLedgerEntries("u1")
	if len(entries) != 1 || entries[0].TaskID != "coding-plan" {
		t.Fatalf("ledger must keep the display task_id, got %+v", entries)
	}

	// The plain entry point still accounts under the entry's own TaskID.
	if reason := h.reserveCodingReviewCall("u1", "T9", codingagent.ReviewTriggerFinalReview, 1); reason != "" {
		t.Fatalf("reserve T9 = %q", reason)
	}
	h.appendCodingReviewLedger("u1", codingagent.ReviewLedgerEntry{
		TaskID:        "T9",
		Trigger:       codingagent.ReviewTriggerFinalReview,
		ReviewerRole:  codingModelRoleReview,
		ReviewerModel: "review-model",
		Verdict:       codingagent.ReviewVerdictPass,
		InputTokens:   50,
		OutputTokens:  10,
		CostRMB:       0.05,
	})
	if _, in, out, cost := h.reviewBudgetUsageSnapshot("u1", "T9"); in != 50 || out != 10 || cost < 0.049 || cost > 0.051 {
		t.Fatalf("plain entry bucket = in:%d out:%d cost:%.3f", in, out, cost)
	}
}

func TestCodingPlanCoverageAccountsRewriteUsageToLedgerAndPlanBudget(t *testing.T) {
	rewriteBody := `{"steps":[{"title":"实现导出","description":"加导出按钮","kind":"implement","files":["export.go"]},{"title":"验证导出","description":"跑测试","kind":"verify","files":["export_test.go"]},{"title":"补充错误提示","description":"导出失败时给出提示","kind":"implement","files":["export.go"]}]}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":      "chatcmpl-plan-rewrite-test",
			"object":  "chat.completion",
			"model":   "review-model",
			"choices": []interface{}{map[string]interface{}{"message": map[string]interface{}{"role": "assistant", "content": rewriteBody}, "finish_reason": "stop"}},
			"usage":   map[string]interface{}{"prompt_tokens": 123, "completion_tokens": 45, "total_tokens": 168},
		})
	}))
	t.Cleanup(stub.Close)

	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_plan_coverage_check_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	cfg := corelib.MaclawLLMConfig{URL: stub.URL, Key: "test-key", Model: "review-model", Protocol: "openai"}
	h := &IMMessageHandler{
		app:              app,
		client:           stub.Client(),
		standaloneConfig: &StandaloneConfig{LLMConfigFunc: func() corelib.MaclawLLMConfig { return cfg }},
	}
	t.Cleanup(h.resetCodingReviewBudgets)

	prevCall := codingPlanCoverageModelCall
	prevRewrite := codingPlanCoverageRewrite
	prevRewriteModel := codingPlanCoverageRewriteModelCall
	t.Cleanup(func() {
		codingPlanCoverageModelCall = prevCall
		codingPlanCoverageRewrite = prevRewrite
		codingPlanCoverageRewriteModelCall = prevRewriteModel
	})
	codingPlanCoverageRewrite = nil
	codingPlanCoverageRewriteModelCall = nil
	codingPlanCoverageModelCall = func(*IMMessageHandler, string, string, string) (string, corelib.MaclawLLMConfig) {
		return `{"items":[{"requirement":"导出失败要提示","step":"","gap":"缺少错误提示"}]}`, corelib.MaclawLLMConfig{Model: "coding-model"}
	}

	const userID = "coverage-rewrite-budget-user"
	const goal = "实现导出按钮，导出失败要提示"
	tasks := coverageTestTasks()
	out, banner := h.applyCodingPlanCoverageCheck(userID, goal, "", tasks)
	if len(out) != 3 || !strings.Contains(banner, "重写 1 次") {
		t.Fatalf("rewrite did not land: tasks=%d banner=%q", len(out), banner)
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) != 1 {
		t.Fatalf("coverage ledger entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.TaskID != "coding-plan" || e.InputTokens != 123 || e.OutputTokens != 45 || e.CostRMB <= 0 {
		t.Fatalf("coverage ledger must include rewrite usage, got %+v", e)
	}
	budgetKey := codingPlanBudgetTaskID(goal, "")
	calls, in, outTokens, cost := h.reviewBudgetUsageSnapshot(userID, budgetKey)
	if calls != 2 || in != 123 || outTokens != 45 || cost <= 0 {
		t.Fatalf("plan budget snapshot = calls:%d in:%d out:%d cost:%.4f", calls, in, outTokens, cost)
	}
	if _, in, outT, cost := h.reviewBudgetUsageSnapshot(userID, "coding-plan"); in != 0 || outT != 0 || cost != 0 {
		t.Fatalf("display label bucket must stay empty, got in:%d out:%d cost:%.4f", in, outT, cost)
	}
}

func TestCodingPlanCoverageRejectedRewriteStillAccountsUsage(t *testing.T) {
	// The rewrite drops the existing "验证导出" step, so the candidate is
	// rejected; the tokens it spent must still land on the coverage ledger
	// entry and the shared plan budget.
	rejectedBody := `{"steps":[{"title":"实现导出","description":"加导出按钮","kind":"implement","files":["export.go"]},{"title":"补充错误提示","description":"导出失败时给出提示","kind":"implement","files":["export.go"]}]}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":      "chatcmpl-plan-rewrite-rejected",
			"object":  "chat.completion",
			"model":   "review-model",
			"choices": []interface{}{map[string]interface{}{"message": map[string]interface{}{"role": "assistant", "content": rejectedBody}, "finish_reason": "stop"}},
			"usage":   map[string]interface{}{"prompt_tokens": 123, "completion_tokens": 45, "total_tokens": 168},
		})
	}))
	t.Cleanup(stub.Close)

	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_plan_coverage_check_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	cfg := corelib.MaclawLLMConfig{URL: stub.URL, Key: "test-key", Model: "review-model", Protocol: "openai"}
	h := &IMMessageHandler{
		app:              app,
		client:           stub.Client(),
		standaloneConfig: &StandaloneConfig{LLMConfigFunc: func() corelib.MaclawLLMConfig { return cfg }},
	}
	t.Cleanup(h.resetCodingReviewBudgets)

	prevCall := codingPlanCoverageModelCall
	prevRewrite := codingPlanCoverageRewrite
	prevRewriteModel := codingPlanCoverageRewriteModelCall
	t.Cleanup(func() {
		codingPlanCoverageModelCall = prevCall
		codingPlanCoverageRewrite = prevRewrite
		codingPlanCoverageRewriteModelCall = prevRewriteModel
	})
	codingPlanCoverageRewrite = nil
	codingPlanCoverageRewriteModelCall = nil
	codingPlanCoverageModelCall = func(*IMMessageHandler, string, string, string) (string, corelib.MaclawLLMConfig) {
		return `{"items":[{"requirement":"导出失败要提示","step":"","gap":"缺少错误提示"}]}`, corelib.MaclawLLMConfig{Model: "coding-model"}
	}

	const userID = "coverage-rejected-rewrite-user"
	const goal = "实现导出按钮，导出失败要提示"
	tasks := coverageTestTasks()
	out, banner := h.applyCodingPlanCoverageCheck(userID, goal, "", tasks)
	if len(out) != len(tasks) || strings.Contains(banner, "重写 1 次") {
		t.Fatalf("rejected rewrite must keep the original plan: tasks=%d banner=%q", len(out), banner)
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) != 1 {
		t.Fatalf("coverage ledger entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.TaskID != "coding-plan" || e.InputTokens != 123 || e.OutputTokens != 45 || e.CostRMB <= 0 {
		t.Fatalf("rejected rewrite usage must still be recorded, got %+v", e)
	}
	budgetKey := codingPlanBudgetTaskID(goal, "")
	calls, in, outTokens, _ := h.reviewBudgetUsageSnapshot(userID, budgetKey)
	if calls != 2 || in != 123 || outTokens != 45 {
		t.Fatalf("plan budget snapshot = calls:%d in:%d out:%d", calls, in, outTokens)
	}
}

func TestReviewBudgetPayloadWarningDoesNotRejectTheCall(t *testing.T) {
	prevWarn := reviewBudgetPayloadWarnRune
	reviewBudgetPayloadWarnRune = 10
	t.Cleanup(func() { reviewBudgetPayloadWarnRune = prevWarn })
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerFinalReview, 11); reason != "" {
		t.Fatalf("oversized payload must only warn, got %q", reason)
	}
	if calls, _, _, _ := h.reviewBudgetUsageSnapshot("u1", "T1"); calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	// A nil handler stays usable (guards without panic).
	var nilHandler *IMMessageHandler
	if reason := nilHandler.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("nil handler reserve = %q", reason)
	}
	nilHandler.recordCodingReviewBudgetUsage("u1", "T1", 1, 1, 1)
	if calls, _, _, _ := nilHandler.reviewBudgetUsageSnapshot("u1", "T1"); calls != 0 {
		t.Fatalf("nil handler snapshot calls = %d", calls)
	}
	nilHandler.resetCodingReviewBudgets()
}

func TestCodingFinalReviewJobSkipsAndRecordsBudgetExhausted(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })
	h := cb.subagent.handler
	t.Cleanup(h.resetCodingReviewBudgets)

	if result := cb.executeConsultAdvisor(`{"question":"先问一次"}`); result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor consult = %#v", result)
	}
	callsBefore := len(stub.requestBodies())
	userID := cb.codingAdvisorOwnerID()
	job := &codingFinalReviewJob{
		handler: h,
		userID:  userID,
		cfg:     corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "review-model", Protocol: "openai"},
		layer:   "task",
		entry: codingagent.ReviewLedgerEntry{
			TaskID:        codingAdvisorTaskLabel(cb),
			Trigger:       codingagent.ReviewTriggerFinalReview,
			ReviewerRole:  codingModelRoleReview,
			ReviewerModel: "review-model",
			Verdict:       codingagent.ReviewVerdictUnreviewed,
		},
		materials:  "Task:\n修复保存崩溃",
		timeoutSec: codingFinalReviewTimeoutSec,
	}
	job.run()
	if len(stub.requestBodies()) != callsBefore {
		t.Fatalf("a budget-exhausted final review must not call the provider")
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) == 0 {
		t.Fatal("no ledger entry recorded for the skipped final review")
	}
	last := entries[len(entries)-1]
	if last.Trigger != codingagent.ReviewTriggerFinalReview || last.Verdict != codingagent.ReviewVerdictBudgetExhausted ||
		!last.BudgetExhausted || last.BudgetReason != "calls" || last.StopReason != codingagent.ReviewStopReasonBudgetExhaust {
		t.Fatalf("final review budget ledger = %+v", last)
	}
}

func TestCodingPlanCoverageCheckRecordsBudgetExhausted(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_plan_coverage_check_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	h := &IMMessageHandler{app: app}
	t.Cleanup(h.resetCodingReviewBudgets)
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })

	// Spend the coding-plan budget through another review trigger.
	if reason := h.reserveCodingReviewCall("coverage-user-budget", codingPlanBudgetTaskID("实现导出", ""), codingagent.ReviewTriggerPlanSelfReview, 1); reason != "" {
		t.Fatalf("reserve = %q", reason)
	}
	prevCall := codingPlanCoverageModelCall
	called := false
	codingPlanCoverageModelCall = func(*IMMessageHandler, string, string, string) (string, corelib.MaclawLLMConfig) {
		called = true
		return "", corelib.MaclawLLMConfig{Model: "coding-model"}
	}
	t.Cleanup(func() { codingPlanCoverageModelCall = prevCall })

	tasks := coverageTestTasks()
	got, banner := h.applyCodingPlanCoverageCheck("coverage-user-budget", "实现导出", "", tasks)
	if called {
		t.Fatal("a budget-exhausted coverage check must not call the model")
	}
	if len(got) != len(tasks) || !strings.Contains(banner, "coverage_unchecked") {
		t.Fatalf("budget-exhausted coverage tasks=%d banner=%q", len(got), banner)
	}
	entries := h.codingReviewLedgerEntries("coverage-user-budget")
	if len(entries) != 1 {
		t.Fatalf("coverage ledger entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.TaskID != "coding-plan" || e.Trigger != codingagent.ReviewTriggerRequirementCoverage ||
		e.Verdict != codingagent.ReviewVerdictBudgetExhausted || !e.BudgetExhausted ||
		e.BudgetReason != "calls" || e.StopReason != codingagent.ReviewStopReasonBudgetExhaust {
		t.Fatalf("coverage budget ledger = %+v", e)
	}
}

func TestCodingPlanBudgetKeyIsScopedToGoalAndProject(t *testing.T) {
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	key := codingPlanBudgetTaskID("实现导出", "/proj/a")
	if reason := h.reserveCodingReviewCall("u1", key, codingagent.ReviewTriggerPlanSelfReview, 1); reason != "" {
		t.Fatalf("first plan call = %q", reason)
	}
	// The same goal in the same project shares the bucket across triggers
	// (coverage check of the same plan), whitespace-normalized.
	same := codingPlanBudgetTaskID(" 实现导出 ", "/proj/a")
	if same != key {
		t.Fatalf("plan key must ignore surrounding whitespace: %q vs %q", same, key)
	}
	if reason := h.reserveCodingReviewCall("u1", same, codingagent.ReviewTriggerRequirementCoverage, 1); reason != "calls" {
		t.Fatalf("same plan across triggers = %q, want calls", reason)
	}
	// Another goal or another project has its own bucket.
	if reason := h.reserveCodingReviewCall("u1", codingPlanBudgetTaskID("另一个目标", "/proj/a"), codingagent.ReviewTriggerPlanSelfReview, 1); reason != "" {
		t.Fatalf("another goal must not share the bucket, got %q", reason)
	}
	if reason := h.reserveCodingReviewCall("u1", codingPlanBudgetTaskID("实现导出", "/proj/b"), codingagent.ReviewTriggerPlanSelfReview, 1); reason != "" {
		t.Fatalf("another project must not share the bucket, got %q", reason)
	}
}

func TestReviewBudgetResetClearsProcessLocalState(t *testing.T) {
	prevCalls := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prevCalls })
	h := &IMMessageHandler{}
	t.Cleanup(h.resetCodingReviewBudgets)

	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("reserve = %q", reason)
	}
	h.resetCodingReviewBudgets()
	if calls, _, _, _ := h.reviewBudgetUsageSnapshot("u1", "T1"); calls != 0 {
		t.Fatalf("reset left calls=%d", calls)
	}
	if reason := h.reserveCodingReviewCall("u1", "T1", codingagent.ReviewTriggerAdvisor, 1); reason != "" {
		t.Fatalf("reserve after reset = %q", reason)
	}
}
