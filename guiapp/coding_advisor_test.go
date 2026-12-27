package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// coding_advisor_test.go — the review-slot advisor.
//
// No test here runs a real model: the advisor endpoint is an httptest stub
// and every expectation is a fixed fixture.

type codingAdvisorStub struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies []string
}

// codingAdvisorStubServer serves one OpenAI-compatible chat completion. When
// delay is positive the response is held back, so a caller that must honour
// its own deadline can be observed.
func codingAdvisorStubServer(t *testing.T, advice string, delay time.Duration) *codingAdvisorStub {
	t.Helper()
	stub := &codingAdvisorStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stub.mu.Lock()
		stub.bodies = append(stub.bodies, string(body))
		stub.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"choices": []interface{}{
				map[string]interface{}{
					"message":       map[string]interface{}{"content": advice},
					"finish_reason": "stop",
				},
			},
		})
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

func (s *codingAdvisorStub) requestBodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.bodies))
	copy(out, s.bodies)
	return out
}

// codingAdvisorTestApp builds an app whose advisor feature is on. The product
// default is on too, but the helper pins it explicitly so the advisor cases
// keep saying what they depend on instead of inheriting the default.
// The bare app is used on purpose: the memory store keeps a sqlite handle
// open and makes the Windows TempDir cleanup flaky.
func codingAdvisorTestApp(t *testing.T) *App {
	t.Helper()
	app := newProjectSearchTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	return app
}

// codingAdvisorTestCallbacks builds a callbacks object whose advisor model is
// the stub endpoint. The coding model of the turn is a different pair, so the
// same-model check stays off unless a test asks for it.
func codingAdvisorTestCallbacks(t *testing.T, stub *codingAdvisorStub, advisorModel string) *codingSubAgentCallbacks {
	t.Helper()
	codingAdvisorModelForCall = func(*IMMessageHandler, string) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{URL: stub.server.URL, Model: advisorModel, Protocol: "openai"}
	}
	t.Cleanup(func() { codingAdvisorModelForCall = nil })
	handler := &IMMessageHandler{app: codingAdvisorTestApp(t), client: stub.server.Client()}
	// Two handles outlive the test on Windows: the knowledge client keeps a
	// sqlite handle on a file inside the test TempDir, and the audit writer
	// keeps audit-YYYY-MM-DD.jsonl open. Windows refuses the TempDir removal
	// while either of them is open. Registered last so it runs before the
	// TempDir cleanup.
	t.Cleanup(func() {
		if handler.app == nil {
			return
		}
		if handler.app.enterpriseClient != nil {
			_ = handler.app.enterpriseClient.Close()
		}
		if handler.app.auditLog != nil {
			_ = handler.app.auditLog.Close()
		}
	})
	return &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:           handler,
			projectPath:       t.TempDir(),
			httpClient:        stub.server.Client(),
			permissionOwnerID: "owner-test",
			// The advisor lives on the correlated desktop surface: the
			// request that carries transport correlation. A request without
			// it keeps the read-only compatibility subset, which has no
			// advisor.
			correlatedLocalExecution: true,
			cfg:                      corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coding-model"},
		},
		task: &TaskItem{
			Index:              1,
			Title:              "修复保存崩溃",
			Description:        "保存时 panic",
			AcceptanceCriteria: []string{"保存不再崩溃"},
			RequestKind:        codingRequestImplementation,
		},
	}
}

// codingAdvisorSurfaceNames renders the local coding surface for a task.
func codingAdvisorSurfaceNames(t *testing.T, cb *codingSubAgentCallbacks) []string {
	t.Helper()
	return codingSubAgentToolDefinitionNamesForTest(cb.BuildTools("work"))
}

func TestCodingAdvisorIsOnUntilTheOperatorTurnsItOff(t *testing.T) {
	app := newTaskLLMTestApp(t)
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{app: app}, projectPath: t.TempDir()},
		task:     &TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
	}
	if names := codingAdvisorSurfaceNames(t, cb); !containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("the advisor must be on by default: %v", names)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": false}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("the opted-out advisor must leave the coding surface: %v", names)
	}
	// The static prompt builder takes the advisor state through its options,
	// not the config: with the advisor disabled the rendered prompt must not
	// name a tool the surface no longer offers.
	prompt := buildCodingSubAgentSystemPrompt(
		&TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
		t.TempDir(), "", "", nil,
	)
	if strings.Contains(prompt, codingAdvisorToolName) {
		t.Fatal("the prompt must not mention a tool the model cannot call")
	}
}

// The runtime prompt and the tool surface must follow the SAME published
// config snapshot. If the prompt were built from a different decision than
// the tool list, the model would either call a tool the prompt never
// described, or never learn about a tool it can call.
func TestCodingAdvisorRuntimePromptFollowsThePublishedConfig(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{app: app},
			projectPath:              projectPath,
			correlatedLocalExecution: true,
		},
		task: &TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
	}
	// BuildSystemPrompt assembles the knowledge sections, which opens the
	// enterprise knowledge client. That client keeps a sqlite handle on a file
	// inside the test TempDir, and Windows refuses the removal while it is
	// open. Registered last so it runs before the TempDir cleanup.
	t.Cleanup(func() {
		if app.enterpriseClient != nil {
			_ = app.enterpriseClient.Close()
		}
	})

	// The bare app starts with the product default (advisor on), so the
	// disabled half of the contract opts out explicitly first.
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": false}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if prompt := cb.BuildSystemPrompt("开始", true); strings.Contains(prompt, codingAdvisorToolName) {
		t.Fatal("a disabled advisor must not be advertised in the runtime prompt")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": true}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	prompt := cb.BuildSystemPrompt("开始", true)
	if !strings.Contains(prompt, codingAdvisorToolName) {
		t.Fatal("the enabled advisor must be advertised in the runtime prompt")
	}
	if names := codingAdvisorSurfaceNames(t, cb); !containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("the runtime prompt and the tool surface must agree: %v", names)
	}

	// The prompt cache is scoped to the advisor state: switching the advisor
	// off again must not replay a prompt that still names it while the tool
	// list no longer offers it.
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": false}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	prompt = cb.BuildSystemPrompt("开始", true)
	if strings.Contains(prompt, codingAdvisorToolName) {
		t.Fatal("a disabled advisor must not survive in the cached prompt")
	}
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("the runtime prompt and the tool surface must agree: %v", names)
	}
}

func TestCodingAdvisorToolIsRenderedOnTheCodingBeltOnly(t *testing.T) {
	app := codingAdvisorTestApp(t)
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{app: app}, projectPath: t.TempDir()},
		task:     &TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
	}
	names := codingAdvisorSurfaceNames(t, cb)
	if !containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("implementation surface omitted the advisor: %v", names)
	}
	if !codingStaticCompatibilityInventoryHas(codingStaticCompatibilityHostLocal, codingAdvisorToolName) {
		t.Fatal("the advisor needs an inventory owner")
	}
	if codingStaticCompatibilityInventoryHas(codingStaticCompatibilityHostRemote, codingAdvisorToolName) {
		t.Fatal("a remote model must not spend the local review slot")
	}

	cb.task.RequestKind = codingRequestInquiry
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("inquiry surface must not offer the advisor: %v", names)
	}
	cb.task.RequestKind = codingRequestOperational
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("operational surface must not offer the advisor: %v", names)
	}
}

// The uncorrelated compatibility surface has no transport correlation, so the
// advisor must stay off it: that surface's prompt never mentions the tool.
func TestCodingAdvisorStaysOffTheUncorrelatedSurface(t *testing.T) {
	definition := buildCodingAdvisorToolDefinition()
	kept := filterUncorrelatedCodingStaticCompatibilityEffects(
		codingStaticCompatibilityHostLocal,
		[]map[string]interface{}{definition},
	)
	if len(kept) != 0 {
		t.Fatalf("the uncorrelated surface must not offer the advisor: %v", codingSubAgentToolDefinitionNamesForTest(kept))
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
	}
	if strings.Contains(buildUncorrelatedLocalCodingCompatibilityPrompt(cb), codingAdvisorToolName) {
		t.Fatal("the uncorrelated prompt must not mention the advisor")
	}
}

func TestCodingAdvisorPromptSectionMatchesTheRenderedTool(t *testing.T) {
	impl := buildCodingSubAgentSystemPrompt(
		&TaskItem{Title: "实现登录", Description: "改代码", RequestKind: codingRequestImplementation},
		t.TempDir(), "", "", nil,
		codingSystemPromptOptions{advisorEnabled: true},
	)
	if !strings.Contains(impl, codingAdvisorToolName) {
		t.Fatal("the implementation prompt must tell the model when to use the advisor")
	}
	inquiry := buildCodingSubAgentSystemPrompt(
		&TaskItem{Title: "登录模块在哪", Description: "只读查询", RequestKind: codingRequestInquiry},
		t.TempDir(), "", "", nil,
		codingSystemPromptOptions{advisorEnabled: true},
	)
	if strings.Contains(inquiry, codingAdvisorToolName) {
		t.Fatal("a prompt that names an uncallable tool creates a failed-call loop")
	}
	// The operational surface drops the advisor from its tool list too, so
	// its prompt must not name it.
	operational := buildCodingSubAgentSystemPrompt(
		&TaskItem{Title: "运行并演示", Description: "跑起来看看", RequestKind: codingRequestOperational},
		t.TempDir(), "", "", nil,
		codingSystemPromptOptions{advisorEnabled: true},
	)
	if strings.Contains(operational, codingAdvisorToolName) {
		t.Fatal("the operational prompt must not name an advisor the surface does not offer")
	}
}

// The advisor must land on the review slot on the PRODUCTION path, not
// only through the test hook: with no hook installed, the advisor's pair is
// the one the review role resolves. The locked read-only child resolves the
// same role, so the advisor inherits the review pin without a third slot.
func TestCodingAdvisorResolvesTheReviewSlotWithoutTheTestHook(t *testing.T) {
	prevModel := codingAdvisorModelForCall
	prevChild := codingReviewModelForChild
	codingAdvisorModelForCall = nil
	codingReviewModelForChild = nil
	t.Cleanup(func() {
		codingAdvisorModelForCall = prevModel
		codingReviewModelForChild = prevChild
	})

	app := newProjectSearchTestApp(t)
	handler := &IMMessageHandler{app: app}
	const owner = "owner-1"

	got := codingAdvisorLLMConfig(handler, owner)
	want := handler.codingPlanLLMConfigForSession(owner)
	if got.URL != want.URL || got.Model != want.Model {
		t.Fatalf("advisor pair = %+v, review slot = %+v", got, want)
	}
}

func TestCodingAdvisorConsultsTheReviewModelAndReturnsTheAdvice(t *testing.T) {
	stub := codingAdvisorStubServer(t, "1) 需求核对：已满足\n2) 风险：请跑 go test\n3) 跟进：无", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")

	result := cb.executeConsultAdvisor(`{"question":"请核对保存崩溃的需求是否都满足了","context":"已改 1 个文件"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	if !strings.Contains(result.Text, "需求核对") {
		t.Fatalf("the advisor answer must reach the model: %q", result.Text)
	}
	bodies := stub.requestBodies()
	if len(bodies) != 1 {
		t.Fatalf("expected one advisor call, got %d", len(bodies))
	}
	body := bodies[0]
	if !strings.Contains(body, "review-model") {
		t.Fatalf("the advisor must run on the review slot: %s", body)
	}
	if strings.Contains(body, "coding-model") {
		t.Fatalf("the advisor must not run on the coding slot: %s", body)
	}
	if !strings.Contains(body, "请核对保存崩溃的需求是否都满足了") {
		t.Fatalf("the advisor must see the model question: %s", body)
	}
	if !strings.Contains(body, "修复保存崩溃") {
		t.Fatalf("the advisor must see the requirement: %s", body)
	}
	if !strings.Contains(body, "需求核对") {
		t.Fatalf("the advisor must run under the shared contract: %s", body)
	}
}

func TestCodingAdvisorCapsConsultationsPerTask(t *testing.T) {
	previous := codingAdvisorMaxCallsPerTask
	codingAdvisorMaxCallsPerTask = 2
	t.Cleanup(func() { codingAdvisorMaxCallsPerTask = previous })

	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	for i := 0; i < codingAdvisorMaxCallsPerTask; i++ {
		if result := cb.executeConsultAdvisor(fmt.Sprintf(`{"question":"第 %d 次咨询"}`, i+1)); result.Outcome != codingToolOutcomeSuccess {
			t.Fatalf("consult %d = %#v", i, result)
		}
	}
	result := cb.executeConsultAdvisor(`{"question":"再来一次"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "上限") {
		t.Fatalf("the per-turn cap must stop further consultations: %#v", result)
	}
	if len(stub.requestBodies()) != codingAdvisorMaxCallsPerTask {
		t.Fatalf("a capped turn must not spend more: %d calls", len(stub.requestBodies()))
	}
}

func TestCodingAdvisorDegradesWhenTheReviewModelIsMissing(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	codingAdvisorModelForCall = func(*IMMessageHandler, string) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{}
	}
	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "未复核") {
		t.Fatalf("a missing review model must degrade to not-reviewed: %#v", result)
	}
	if len(stub.requestBodies()) != 0 {
		t.Fatal("a missing review model must not call anything")
	}
}

func TestCodingAdvisorRefusesWhenTheFeatureIsOff(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	if _, err := cb.subagent.handler.app.PatchConfigFields(map[string]interface{}{"coding_advisor_enabled": false}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "未启用") {
		t.Fatalf("a disabled advisor must not spend the review slot: %#v", result)
	}
	if len(stub.requestBodies()) != 0 {
		t.Fatal("a disabled advisor must not call anything")
	}
}

// R5 short-circuit: a same-model pair does not call the review model, shows
// no waiting state (pending model is empty), spends no per-task call budget
// and records self_check only — never advised.
func TestCodingAdvisorFlagsTheSameModelPair(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb.subagent.cfg = corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "REVIEW-MODEL"}

	if pending := cb.codingAdvisorPendingModel(); pending != "" {
		t.Fatalf("a same-model pair must not show a waiting model, got %q", pending)
	}
	result := cb.executeConsultAdvisor(`{"question":"同一个模型吗"}`)
	if result.Outcome == codingToolOutcomeSuccess {
		t.Fatalf("a same-model short-circuit must report not-reviewed: %#v", result)
	}
	if !strings.Contains(result.Text, "未复核") || !strings.Contains(result.Text, "同一个模型") {
		t.Fatalf("the short-circuit must say it did not independently review: %q", result.Text)
	}
	if !result.SkipRejectedDynamicToolRecord {
		t.Fatal("a same-model short-circuit must not count as a rejected dynamic tool")
	}
	if bodies := stub.requestBodies(); len(bodies) != 0 {
		t.Fatalf("a same-model pair must not call the provider: %d call(s)", len(bodies))
	}
	if calls, _, _, _ := cb.subagent.handler.reviewBudgetUsageSnapshot(cb.codingAdvisorOwnerID(), codingAdvisorTaskLabel(cb)); calls != 0 {
		t.Fatalf("a same-model short-circuit must not spend the advisor cap, calls=%d", calls)
	}
	entries := cb.subagent.handler.codingReviewLedgerEntries(cb.codingAdvisorOwnerID())
	if len(entries) != 1 || entries[0].Verdict != codingagent.ReviewVerdictSelfCheck || !entries[0].SameModel || entries[0].StopReason != codingagent.ReviewStopReasonSelfCheck {
		t.Fatalf("same-model ledger = %+v", entries)
	}
}

func TestCodingAdvisorTimeoutSecBoundaries(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{0, 600}, {-5, 600}, {1, 240}, {239, 240}, {240, 240}, {600, 600}, {900, 900}, {1200, 900},
	}
	for _, tc := range cases {
		cfg := corelib.MaclawLLMConfig{TimeoutSec: tc.in}
		if got := codingAdvisorTimeoutSec(cfg); got != tc.want {
			t.Fatalf("codingAdvisorTimeoutSec(TimeoutSec=%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestCodingAdvisorTimeoutAndCancelHaveDistinctMessages(t *testing.T) {
	prev := codingAdvisorTimeoutForCall
	codingAdvisorTimeoutForCall = func(corelib.MaclawLLMConfig) time.Duration { return 150 * time.Millisecond }
	t.Cleanup(func() { codingAdvisorTimeoutForCall = prev })

	t.Run("timeout", func(t *testing.T) {
		stub := codingAdvisorStubServer(t, "建议", 3*time.Second)
		cb := codingAdvisorTestCallbacks(t, stub, "review-model")
		result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
		if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "等待超过总时限") {
			t.Fatalf("deadline must report the total-limit timeout: %#v", result)
		}
		if strings.Contains(result.Text, "本回合已取消") {
			t.Fatalf("timeout text must not read as a user cancellation: %q", result.Text)
		}
		entries := cb.subagent.handler.codingReviewLedgerEntries(cb.codingAdvisorOwnerID())
		if len(entries) == 0 || entries[0].StopReason != codingagent.ReviewStopReasonTimeout {
			t.Fatalf("timeout ledger stop reason = %+v", entries)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		stub := codingAdvisorStubServer(t, "建议", 3*time.Second)
		cb := codingAdvisorTestCallbacks(t, stub, "review-model")
		ctx, cancel := context.WithCancel(context.Background())
		cb.subagent.executionCtx = ctx
		go func() {
			time.Sleep(60 * time.Millisecond)
			cancel()
		}()
		result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
		if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "本回合已取消") {
			t.Fatalf("a user cancel must report cancellation: %#v", result)
		}
		entries := cb.subagent.handler.codingReviewLedgerEntries(cb.codingAdvisorOwnerID())
		if len(entries) == 0 || entries[0].StopReason != codingagent.ReviewStopReasonCancelled {
			t.Fatalf("cancel ledger stop reason = %+v", entries)
		}
	})
}

func TestCodingAdvisorBudgetExhaustionRecordsLedgerEntry(t *testing.T) {
	prev := reviewBudgetMaxCalls
	reviewBudgetMaxCalls = 1
	t.Cleanup(func() { reviewBudgetMaxCalls = prev })

	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	if result := cb.executeConsultAdvisor(`{"question":"第一次"}`); result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("first consult = %#v", result)
	}
	result := cb.executeConsultAdvisor(`{"question":"第二次"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "共享审查预算") {
		t.Fatalf("budget-exhausted consult must be skipped: %#v", result)
	}
	if len(stub.requestBodies()) != 1 {
		t.Fatalf("a budget-exhausted consult must not call the provider, got %d", len(stub.requestBodies()))
	}
	entries := cb.subagent.handler.codingReviewLedgerEntries(cb.codingAdvisorOwnerID())
	if len(entries) != 2 {
		t.Fatalf("ledger entries = %d, want 2", len(entries))
	}
	last := entries[len(entries)-1]
	if last.Verdict != codingagent.ReviewVerdictBudgetExhausted || !last.BudgetExhausted || last.BudgetReason == "" {
		t.Fatalf("budget-exhausted ledger = %+v", last)
	}
}

func TestCodingAdvisorAdviceHistoryIsBoundedNumberedAndRestored(t *testing.T) {
	stub := codingAdvisorStubServer(t, "第一条建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	if result := cb.executeConsultAdvisor(`{"question":"一"}`); result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("consult 1 = %#v", result)
	}
	// Switch the stub advice by calling through a second endpoint is
	// overkill; calling twice with the same advice still exercises numbering.
	if result := cb.executeConsultAdvisor(`{"question":"二"}`); result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("consult 2 = %#v", result)
	}
	secondBody := stub.requestBodies()[1]
	if !strings.Contains(secondBody, "### 建议 1") || !strings.Contains(secondBody, "第一条建议") {
		t.Fatalf("the second consultation must see the numbered earlier advice: %s", secondBody)
	}
	entries := cb.subagent.handler.codingReviewLedgerEntries(cb.codingAdvisorOwnerID())
	if len(entries) != 2 || entries[0].AdviceID == "" || entries[0].AdviceSummary != "第一条建议" || entries[1].AdviceID == entries[0].AdviceID {
		t.Fatalf("advice ledger = %+v", entries)
	}
	// A rebuilt callbacks object (resume/retry) restores the history from the
	// persisted ledger.
	rebuilt := &codingSubAgentCallbacks{
		subagent: cb.subagent,
		task:     cb.task,
	}
	history := rebuilt.codingAdvisorAdviceHistory()
	if len(history) != 2 || history[0] != "第一条建议" {
		t.Fatalf("restored history = %#v", history)
	}
	if got := rebuilt.codingAdvisorPreviousAdvice(); got != "第一条建议" {
		t.Fatalf("restored previous advice = %q", got)
	}
}

func TestCodingAdvisorNextAdviceIDDoesNotRepeatAfterLedgerEviction(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	label := codingAdvisorTaskLabel(cb)
	owner := cb.codingAdvisorOwnerID()
	// Simulate a capped ledger whose earlier a1/a2 rows were evicted: a
	// count-based id would restart at a3 and collide with the retained row.
	for _, id := range []string{label + "-a3", label + "-a4"} {
		cb.subagent.handler.appendCodingReviewLedger(owner, codingagent.ReviewLedgerEntry{
			TaskID:        label,
			Trigger:       codingagent.ReviewTriggerAdvisor,
			Verdict:       codingagent.ReviewVerdictAdvised,
			AdviceID:      id,
			AdviceSummary: "建议",
		})
	}
	rebuilt := &codingSubAgentCallbacks{subagent: cb.subagent, task: cb.task}
	if got := rebuilt.codingAdvisorNextAdviceID(); got != label+"-a5" {
		t.Fatalf("next advice id = %q, want %q", got, label+"-a5")
	}
}

func TestCodingAdvisorPendingModelNamesDistinctAdvisor(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	if got := cb.codingAdvisorPendingModel(); got != "review-model" {
		t.Fatalf("pending model = %q, want review-model", got)
	}
}

func TestCodingAdvisorStopsWhenTheTurnContextEnds(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 3*time.Second)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	cb.subagent.executionCtx = ctx

	started := time.Now()
	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the advisor must follow the turn deadline, took %s", elapsed)
	}
	if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "未复核") {
		t.Fatalf("an ended turn must degrade to not-reviewed: %#v", result)
	}
}

// The advisor request belongs to the coding round that asked for it:
// it must carry that round's owner, request id, loop id and iteration, so the
// scheduler and the usage records attribute the advisor call to the same turn
// as its main request.
func TestCodingAdvisorRequestTraceInheritsTheRoundTrace(t *testing.T) {
	cb := codingAdvisorTestCallbacks(t, codingAdvisorStubServer(t, "建议", 0), "review-model")
	round := llm.RequestTrace{
		Caller:    "coding-subagent",
		OwnerID:   "owner-1",
		RequestID: "req-1",
		LoopID:    "loop-1",
		Iteration: 3,
	}
	cb.llmRoundTrace = round

	trace := cb.codingAdvisorRequestTrace()
	if trace.Caller != "coding-advisor" {
		t.Fatalf("advisor caller = %q", trace.Caller)
	}
	if trace.OwnerID != round.OwnerID || trace.RequestID != round.RequestID ||
		trace.LoopID != round.LoopID || trace.Iteration != round.Iteration {
		t.Fatalf("advisor trace = %+v, want the round trace with its own caller", trace)
	}

	// A live scheduler lease carries the same round identity.
	cb.llmRoundTrace = llm.RequestTrace{}
	cb.llmLeaseSlot = &codingLLMLeaseSlot{trace: round}
	leaseTrace := cb.codingAdvisorRequestTrace()
	if leaseTrace.Caller != "coding-advisor" || leaseTrace.OwnerID != round.OwnerID ||
		leaseTrace.RequestID != round.RequestID || leaseTrace.LoopID != round.LoopID ||
		leaseTrace.Iteration != round.Iteration {
		t.Fatalf("advisor trace from the lease = %+v", leaseTrace)
	}

	// Without a round the trace falls back to the loop identity of the turn.
	cb.llmLeaseSlot = nil
	cb.subagent.loopCtx = &LoopContext{
		ID:     "loop-2",
		UserID: "user-2",
		Runtime: RuntimeContext{
			PolicyOwnerID: "owner-2",
			RequestID:     "req-2",
		},
	}
	fallbackTrace := cb.codingAdvisorRequestTrace()
	if fallbackTrace.Caller != "coding-advisor" || fallbackTrace.OwnerID != "owner-2" ||
		fallbackTrace.RequestID != "req-2" || fallbackTrace.LoopID != "loop-2" {
		t.Fatalf("advisor trace without a round = %+v", fallbackTrace)
	}

	// Without a round and without a loop the advisor is still the caller.
	cb.subagent.loopCtx = nil
	if got := cb.codingAdvisorRequestTrace(); got.Caller != "coding-advisor" {
		t.Fatalf("advisor caller without a round = %q", got.Caller)
	}
}

// The round trace is captured where the round's request context is built.
// The advisor tool runs AFTER that request finished, so this capture is the
// only place that still knows which iteration asked for the consultation.
func TestCodingAdvisorCapturesTheRoundTraceFromTheRequestContext(t *testing.T) {
	cb := codingAdvisorTestCallbacks(t, codingAdvisorStubServer(t, "建议", 0), "review-model")
	loop := NewLoopContext("loop-3", 3, nil)
	loop.UserID = "user-3"
	loop.Runtime = RuntimeContext{PolicyOwnerID: "owner-3", RequestID: "req-3"}
	cb.subagent.loopCtx = loop

	_, finish, err := cb.LLMRequestContext(3)
	if err != nil {
		t.Fatalf("LLMRequestContext: %v", err)
	}
	defer finish(nil)

	captured := cb.llmRoundTrace
	if captured.Caller != "coding-subagent" || captured.OwnerID != "owner-3" ||
		captured.RequestID != "req-3" || captured.LoopID != "loop-3" || captured.Iteration != 3 {
		t.Fatalf("captured round trace = %+v", captured)
	}

	// The advisor inherits the captured round and renames only the caller.
	trace := cb.codingAdvisorRequestTrace()
	if trace.Caller != "coding-advisor" || trace.OwnerID != "owner-3" ||
		trace.RequestID != "req-3" || trace.LoopID != "loop-3" || trace.Iteration != 3 {
		t.Fatalf("advisor trace from the captured round = %+v", trace)
	}
}

// The tool description is where the model decides to call. It must ask for
// the one-line announcement: that sentence stays in the conversation, so the
// user can see the second opinion was the main model's own decision.
func TestCodingAdvisorToolAsksForTheAnnouncement(t *testing.T) {
	cb := codingAdvisorTestCallbacks(t, codingAdvisorStubServer(t, "建议", 0), "review-model")
	description := ""
	for _, def := range cb.BuildTools("work") {
		fn, ok := def["function"].(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := fn["name"].(string); name != codingAdvisorToolName {
			continue
		}
		description, _ = fn["description"].(string)
	}
	if description == "" {
		t.Fatal("the advisor tool must carry a description")
	}
	if !strings.Contains(description, "用一句话") {
		t.Fatalf("the advisor tool description must ask for the announcement: %q", description)
	}
}

// The context parameter is a SUPPLEMENT: the host already gives the
// advisor the plan, the changes and the verification. If the description
// still told the model to paste those again, every consultation would
// spend payload budget on material the advisor already has.
func TestCodingAdvisorToolDescribesContextAsASupplement(t *testing.T) {
	cb := codingAdvisorTestCallbacks(t, codingAdvisorStubServer(t, "建议", 0), "review-model")
	description := ""
	parameter := ""
	for _, def := range cb.BuildTools("work") {
		fn, ok := def["function"].(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := fn["name"].(string); name != codingAdvisorToolName {
			continue
		}
		description, _ = fn["description"].(string)
		if params, ok := fn["parameters"].(map[string]interface{}); ok {
			if props, ok := params["properties"].(map[string]interface{}); ok {
				if entry, ok := props["context"].(map[string]interface{}); ok {
					parameter, _ = entry["description"].(string)
				}
			}
		}
	}
	if description == "" || parameter == "" {
		t.Fatalf("the advisor tool must describe the context parameter: desc=%q param=%q", description, parameter)
	}
	for _, want := range []string{"宿主不知道", "不用重复贴"} {
		if !strings.Contains(description, want) {
			t.Fatalf("the advisor tool description must say the context is a supplement (%q missing): %q", want, description)
		}
		if !strings.Contains(parameter, want) {
			t.Fatalf("the context parameter must say it is a supplement (%q missing): %q", want, parameter)
		}
	}
}

// The tool schema offers the main model a context parameter and the prompt
// section promises the advisor will see it. If the host dropped it, the
// advisor would judge on less than the model asked for.
func TestCodingAdvisorSendsTheModelContextToTheAdvisor(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	result := cb.executeToolWithOutcome(codingAdvisorToolName, `{"question":"核对一下","context":"go test ./... 失败：undefined: foo"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("the advisor must consult the review model: %#v", result)
	}
	bodies := stub.requestBodies()
	if len(bodies) == 0 {
		t.Fatal("the advisor must have called the review model")
	}
	if !strings.Contains(bodies[0], "undefined: foo") {
		t.Fatalf("the advisor request lost the model's context: %s", bodies[0])
	}
}

// A consultation that cannot run must NOT fail the coding task. The advisor
// is advisory: the quality gate counts a rejected dynamic tool as a task
// failure, so recording the advisor's own failure would fail the task over an
// optional second opinion.
func TestCodingAdvisorFailureNeverFailsTheCodingTask(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	// No review model: the advisor cannot run.
	codingAdvisorModelForCall = func(*IMMessageHandler, string) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{}
	}

	result := cb.executeToolWithOutcome(codingAdvisorToolName, `{"question":"核对一下"}`)
	if result.Outcome == codingToolOutcomeSuccess {
		t.Fatalf("the advisor must report that it did not review: %#v", result)
	}
	if !result.SkipRejectedDynamicToolRecord {
		t.Fatal("an advisor failure must not be recorded as a rejected dynamic tool")
	}
	if recorded := cb.getDynamicToolsRun(); len(recorded) != 0 {
		t.Fatalf("the advisor failure leaked into the dynamic tool record: %#v", recorded)
	}
	status, summary, _ := summarizeSubAgentQuality(
		"explored", "passed", true,
		[]string{"main.go"}, nil,
		[]CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: true, Summary: "ok"}},
		0, cb.getGuardrailViolations(), cb.getDynamicToolsRun(),
	)
	if status == codingSubAgentQualityFailed {
		t.Fatalf("an advisor failure must not fail the coding task: %s", summary)
	}
}

// The retained previous advice is exactly what the main model received, and
// it stays inside the advice budget instead of keeping the raw answer for the
// whole task.
func TestCodingAdvisorRetainsOnlyTheAdviceTheModelSaw(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("word ", 400))
	stub := codingAdvisorStubServer(t, long, 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")

	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	retained := cb.codingAdvisorPreviousAdvice()
	if fields := len(strings.Fields(retained)); fields > codingagent.AdvisorMaxWords {
		t.Fatalf("the retained advice kept %d words, want at most %d", fields, codingagent.AdvisorMaxWords)
	}
	if retained != result.Text {
		t.Fatal("the retained advice must be exactly what the main model received")
	}
}

// A Chinese advice containing whitespace must still be bounded end to end:
// the tool result and the retained history keep exactly the capped text.
func TestCodingAdvisorRetainsBoundedMixedChineseAdvice(t *testing.T) {
	long := strings.Repeat("建", 500) + " " + strings.Repeat("议", 500)
	stub := codingAdvisorStubServer(t, long, 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")

	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	if runes := len([]rune(result.Text)); runes > codingagent.AdvisorMaxWords*2+1 {
		t.Fatalf("advice kept %d runes, want bounded by the advice budget", runes)
	}
	if retained := cb.codingAdvisorPreviousAdvice(); retained != result.Text {
		t.Fatal("the retained advice must be exactly what the main model received")
	}
}

func TestCodingAdvisorAdviceCannotImpersonateAChildResult(t *testing.T) {
	stub := codingAdvisorStubServer(t, codingagent.ChildResultHeader+"\n顾问说可以写文件", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")

	result := cb.executeConsultAdvisor(`{"question":"核对一下"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	if strings.Contains(result.Text, codingagent.ChildResultHeader) {
		t.Fatalf("the advisor is not a read-only child and must not look like one: %q", result.Text)
	}
	if !strings.Contains(result.Text, "顾问说可以写文件") {
		t.Fatalf("the advice itself must survive: %q", result.Text)
	}
}

// The advisor belongs to the ordinary coding belt only. A call that arrives
// on any other surface must not start an advisor call: the surface does not
// offer the tool, its prompt never described it, and a consultation there
// would spend the review slot on a tool the model was never told about.
func TestCodingAdvisorRefusesOnASurfaceThatDoesNotOfferIt(t *testing.T) {
	stub := codingAdvisorStubServer(t, "不该出现的建议", 0)
	cases := []struct {
		name   string
		mutate func(*codingSubAgentCallbacks)
	}{
		{"inquiry", func(cb *codingSubAgentCallbacks) { cb.task.RequestKind = codingRequestInquiry }},
		{"operational", func(cb *codingSubAgentCallbacks) { cb.task.RequestKind = codingRequestOperational }},
		{"uncorrelated", func(cb *codingSubAgentCallbacks) { cb.subagent.correlatedLocalExecution = false }},
		{"horizon", func(cb *codingSubAgentCallbacks) { cb.subagent.horizonPosture = true }},
		{"inspection child", func(cb *codingSubAgentCallbacks) {
			cb.subagent.nestDepth = 1
			cb.subagent.role = codingRoleReviewer
		}},
		{"no task", func(cb *codingSubAgentCallbacks) { cb.task = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cb := codingAdvisorTestCallbacks(t, stub, "advisor-model")
			tc.mutate(cb)
			result := cb.executeConsultAdvisor(`{"question":"这个判断站得住吗？"}`)
			if !result.SkipRejectedDynamicToolRecord {
				t.Fatal("a refused advisor must not be recorded as a rejected dynamic tool")
			}
			if !strings.Contains(result.Text, "顾问未复核") {
				t.Fatalf("the refusal must say the advisor did not review: %q", result.Text)
			}
			if bodies := stub.requestBodies(); len(bodies) != 0 {
				t.Fatalf("the advisor endpoint must not be called on this surface: %d request(s)", len(bodies))
			}
		})
	}
}

// The tool list, the prompt and the execution gate must agree on every
// surface: the model may only be told about the advisor where the surface
// offers it, and only there may a consultation actually run.
func TestCodingAdvisorFacesAgreeOnEverySurface(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议：先补一条断言再下结论。", 0)
	cases := []struct {
		name   string
		mutate func(*codingSubAgentCallbacks)
	}{
		{"implementation", func(*codingSubAgentCallbacks) {}},
		{"inquiry", func(cb *codingSubAgentCallbacks) { cb.task.RequestKind = codingRequestInquiry }},
		{"operational", func(cb *codingSubAgentCallbacks) { cb.task.RequestKind = codingRequestOperational }},
		{"uncorrelated", func(cb *codingSubAgentCallbacks) { cb.subagent.correlatedLocalExecution = false }},
		{"horizon", func(cb *codingSubAgentCallbacks) { cb.subagent.horizonPosture = true }},
		{"inspection child", func(cb *codingSubAgentCallbacks) {
			cb.subagent.nestDepth = 1
			cb.subagent.role = codingRoleReviewer
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cb := codingAdvisorTestCallbacks(t, stub, "advisor-model")
			tc.mutate(cb)
			offered := containsStringForTest(
				codingSubAgentToolDefinitionNamesForTest(cb.BuildToolsForModelRequest("work", 0)),
				codingAdvisorToolName,
			)
			prompted := strings.Contains(cb.BuildSystemPrompt("开始", true), codingAdvisorToolName)
			if offered != prompted {
				t.Fatalf("the tool list and the prompt disagree: tool=%v prompt=%v", offered, prompted)
			}
			result := cb.executeConsultAdvisor(`{"question":"这个判断站得住吗？"}`)
			consulted := !strings.Contains(result.Text, "顾问未复核")
			if consulted != offered {
				t.Fatalf("the execution gate disagrees with the tool list: offered=%v consulted=%v (%q)", offered, consulted, result.Text)
			}
		})
	}
}

// A turn without a task has no requirement for the advisor to check, so the
// belt does not carry it either: the tool list, the prompt and the
// execution gate all say "no advisor" for such a turn.
func TestCodingAdvisorNeedsATaskToBeOffered(t *testing.T) {
	app := codingAdvisorTestApp(t)
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{app: app},
			projectPath:              t.TempDir(),
			correlatedLocalExecution: true,
		},
	}
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("a turn without a task must not carry the advisor: %v", names)
	}
	if cb.codingAdvisorSurfaceOffers() {
		t.Fatal("a turn without a task must not offer the advisor")
	}
}

// The host's request context channel is not the user's own words: it is the
// workbench's requirement summary, a continuation contract, or a delegation
// brief. The advisor must receive it as host context, never inside the
// requirement section.
func TestCodingAdvisorSendsTheHostContextSeparatelyFromTheRequirement(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议：先补一条断言。", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb.reqCtx = "整理稿：用户要求保存不再崩溃"

	result := cb.executeConsultAdvisor(`{"question":"这个方向站得住吗？"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	bodies := stub.requestBodies()
	if len(bodies) == 0 {
		t.Fatal("the advisor was never called")
	}
	body := bodies[len(bodies)-1]
	requireAt := strings.Index(body, "## 原始需求")
	contextAt := strings.Index(body, "## 宿主上下文")
	if requireAt < 0 || contextAt < 0 {
		t.Fatalf("the payload must carry both sections:\n%s", body)
	}
	if requireAt > contextAt {
		t.Fatalf("the requirement must come before the host context:\n%s", body)
	}
	if !strings.Contains(body[contextAt:], "整理稿：用户要求保存不再崩溃") {
		t.Fatalf("the host context must reach the advisor:\n%s", body)
	}
	if strings.Contains(body[requireAt:contextAt], "整理稿：用户要求保存不再崩溃") {
		t.Fatalf("the host context must not be quoted as the user's requirement:\n%s", body)
	}
}

// A goal continuation carries the host's phase contract. The advisor stays
// available on the execute turn, the user's objective inside the contract is
// the requirement, and the contract itself is host context.
func TestCodingAdvisorGoalContinuationKeepsTheObjectiveAsTheRequirement(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议：先补一条断言。", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb.task.Description = "[系统续接][execute]\n目标：实现登录功能\n按步骤执行目标：先写接口再补测试"

	if !cb.codingAdvisorSurfaceOffers() {
		t.Fatal("the advisor must stay available on a goal continuation execute turn")
	}
	requirement := cb.codingAdvisorRequirement()
	if !strings.Contains(requirement, "实现登录功能") {
		t.Fatalf("the user's objective must be the requirement:\n%s", requirement)
	}
	if strings.Contains(requirement, "按步骤执行目标") {
		t.Fatalf("the host phase contract must not be quoted as the requirement:\n%s", requirement)
	}
	hostContext := cb.codingAdvisorHostContext()
	if !strings.Contains(hostContext, "按步骤执行目标") {
		t.Fatalf("the host phase contract belongs to the host context:\n%s", hostContext)
	}
}

// The continuation contract can arrive both as the task description and as the
// request context channel. The host context must carry it once.
func TestCodingAdvisorHostContextDoesNotRepeatTheContract(t *testing.T) {
	contract := "[系统续接][execute]\n目标：实现登录功能\n按步骤执行目标：先写接口再补测试"
	app := codingAdvisorTestApp(t)
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:                  &IMMessageHandler{app: app},
			projectPath:              t.TempDir(),
			correlatedLocalExecution: true,
		},
		task:   &TaskItem{Title: "实现登录功能", Description: contract, RequestKind: codingRequestImplementation},
		reqCtx: contract,
	}
	hostContext := cb.codingAdvisorHostContext()
	if got := strings.Count(hostContext, "按步骤执行目标"); got != 1 {
		t.Fatalf("the contract must appear once in the host context, got %d:\n%s", got, hostContext)
	}
}

// A continuation contract without an objective leaves the advisor without a
// requirement. The consultation still runs: the payload states that no
// requirement was given, and the model's own question is still answered.
func TestCodingAdvisorWithoutARequirementStillAnswers(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议：先补一条断言。", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb.task.Title = ""
	cb.task.Description = "[系统续接][execute]\n1. 第一步\n2. 第二步"

	if requirement := cb.codingAdvisorRequirement(); requirement != "" {
		t.Fatalf("a contract without an objective must not become the requirement:\n%s", requirement)
	}
	if !cb.codingAdvisorSurfaceOffers() {
		t.Fatal("the advisor must stay available without a requirement")
	}
	result := cb.executeConsultAdvisor(`{"question":"这个方向站得住吗？"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("advisor result = %#v", result)
	}
	bodies := stub.requestBodies()
	if len(bodies) == 0 {
		t.Fatal("the advisor was never called")
	}
	if !strings.Contains(bodies[len(bodies)-1], "（宿主未提供原始需求）") {
		t.Fatalf("the payload must say that no requirement was given:\n%s", bodies[len(bodies)-1])
	}
}

func TestCodingAdvisorHiddenOnSameModelSurface(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")
	if !cb.codingAdvisorOfferedInPromptAndTools() {
		t.Fatal("distinct review and coding models must offer the advisor")
	}
	cb.subagent.cfg = corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "REVIEW-MODEL"}
	if cb.codingAdvisorOfferedInPromptAndTools() {
		t.Fatal("same-model pair must hide the advisor from prompt and tools")
	}
	if names := codingAdvisorSurfaceNames(t, cb); containsStringForTest(names, codingAdvisorToolName) {
		t.Fatalf("same-model tool list must omit %s: %v", codingAdvisorToolName, names)
	}
	// System prompt cache must stay fresh on same-model turns (cachedAdvisorState
	// must record codingAdvisorOfferedInPromptAndTools, not codingAdvisorSurfaceOffers).
	cb.sealCodingSystemPrompt("base prompt")
	if !cb.cachedSystemPromptFresh() {
		t.Fatal("same-model turn must hit system prompt cache after sealCodingSystemPrompt")
	}
}

func TestCodingAdvisorStuckNudgeFiresOncePerFailureStreakOnDistinctModel(t *testing.T) {
	stub := codingAdvisorStubServer(t, "建议", 0)
	cb := codingAdvisorTestCallbacks(t, stub, "review-model")

	// First two failures do not nudge.
	for i := 1; i <= 2; i++ {
		res := codingToolExecutionResult{Text: "exit 1", Outcome: codingToolOutcomeFailed}
		cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &res)
		if strings.Contains(res.Text, codingAdvisorToolName) {
			t.Fatalf("failure %d nudged too early: %q", i, res.Text)
		}
	}
	// Third consecutive failure appends a one-shot nudge.
	res3 := codingToolExecutionResult{Text: "exit 1", Outcome: codingToolOutcomeFailed}
	cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &res3)
	if !strings.Contains(res3.Text, codingAdvisorToolName) {
		t.Fatalf("3rd failure must nudge advisor: %q", res3.Text)
	}
	// Fourth consecutive failure in the same streak does not spam.
	res4 := codingToolExecutionResult{Text: "exit 1", Outcome: codingToolOutcomeFailed}
	cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &res4)
	if strings.Contains(res4.Text, codingAdvisorToolName) {
		t.Fatalf("4th failure must not repeat nudge in same streak: %q", res4.Text)
	}
	// A success resets the streak.
	okRes := codingToolExecutionResult{Text: "ok", Outcome: codingToolOutcomeSuccess}
	cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &okRes)
	if cb.advisorFailStreak != 0 || cb.advisorNudgeSent {
		t.Fatalf("success must reset streak: streak=%d sent=%v", cb.advisorFailStreak, cb.advisorNudgeSent)
	}
	// Policy-blocked outcomes do not count toward a coding failure streak.
	for i := 1; i <= 3; i++ {
		blocked := codingToolExecutionResult{Text: "blocked", Outcome: codingToolOutcomeBlocked}
		cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &blocked)
		if strings.Contains(blocked.Text, codingAdvisorToolName) || cb.advisorFailStreak != 0 {
			t.Fatalf("blocked outcome %d must not increment streak or nudge: streak=%d text=%q", i, cb.advisorFailStreak, blocked.Text)
		}
	}
	// Once the per-task advisor cap is exhausted, failures do not nudge.
	for i := 0; i < codingAdvisorMaxCallsPerTask; i++ {
		if reason := cb.codingAdvisorReserveBudget("payload"); reason != "" {
			t.Fatalf("reserve %d failed unexpectedly: %s", i, reason)
		}
	}
	for i := 1; i <= 3; i++ {
		res := codingToolExecutionResult{Text: "exit 1", Outcome: codingToolOutcomeFailed}
		cb.codingAdvisorRecordToolOutcomeAndNudge("bash", &res)
		if strings.Contains(res.Text, codingAdvisorToolName) {
			t.Fatalf("exhausted advisor cap must not nudge on failure %d: %q", i, res.Text)
		}
	}
	// Same-model turns never nudge (fresh task with budget remaining).
	cb2 := codingAdvisorTestCallbacks(t, stub, "review-model")
	cb2.subagent.cfg = corelib.MaclawLLMConfig{URL: stub.server.URL, Model: "review-model"}
	for i := 1; i <= 3; i++ {
		res := codingToolExecutionResult{Text: "exit 1", Outcome: codingToolOutcomeFailed}
		cb2.codingAdvisorRecordToolOutcomeAndNudge("bash", &res)
		if strings.Contains(res.Text, codingAdvisorToolName) {
			t.Fatalf("same-model turn must not nudge advisor: %q", res.Text)
		}
	}
}
