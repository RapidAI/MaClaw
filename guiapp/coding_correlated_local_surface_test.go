package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// Regression: the local desktop coding workbench runs in-process behind a
// host-verified ingress. RunLoop mints a fresh surface epoch per request and
// attaches the provider ResponseID before dispatch, so the S0.5 uncorrelated
// containment must not strip the effectful static families there — otherwise
// every implementation task can only answer with a plan and the workbench
// produces nothing.

func correlatedLocalCodingCallbacksForTest(t *testing.T, correlated bool) *codingSubAgentCallbacks {
	t.Helper()
	return &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath:              t.TempDir(),
			fullEnvironment:          true,
			correlatedLocalExecution: correlated,
		},
		task: &TaskItem{Title: "implement hello world", Description: "create hello.cpp", RequestKind: codingRequestImplementation},
	}
}

func TestCorrelatedLocalCodingSurfaceRendersEffectfulTools(t *testing.T) {
	cb := correlatedLocalCodingCallbacksForTest(t, true)
	names := codingSubAgentToolDefinitionNamesForTest(cb.BuildToolsForModelRequest("implement", 0))
	for _, wanted := range []string{"write_file", "edit_file", "bash", "ssh", "web_search", "web_fetch"} {
		found := false
		for _, name := range names {
			if name == wanted {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("correlated local surface is missing effectful tool %q (rendered: %v)", wanted, names)
		}
	}
	if prompt := cb.BuildSystemPrompt("implement", true); strings.Contains(prompt, "Coding compatibility mode") {
		t.Fatalf("correlated local surface must not render the read-only compatibility prompt")
	}
}

func TestUncorrelatedLocalCodingSurfaceStaysReadOnly(t *testing.T) {
	cb := correlatedLocalCodingCallbacksForTest(t, false)
	assertCodingStaticCompatibilitySurfaceHasOnlyReadOrControlPlane(t, codingStaticCompatibilityHostLocal, cb.BuildToolsForModelRequest("implement", 0))
	if prompt := cb.BuildSystemPrompt("implement", true); !strings.Contains(prompt, "Coding compatibility mode") {
		t.Fatalf("uncorrelated local surface must keep the compatibility prompt")
	}
}

func TestCorrelatedLocalCodingDispatchRequiresResponseCorrelation(t *testing.T) {
	cb := correlatedLocalCodingCallbacksForTest(t, true)
	epoch := cb.BeginToolSurfaceEpoch(0)
	if epoch == "" {
		t.Fatalf("expected a static surface epoch")
	}
	_ = cb.BuildToolsForModelRequest("implement", 0)

	// Effectful dispatch without the provider ResponseID must fail closed even
	// when the surface epoch matches.
	missing := cb.ExecuteToolCallWithContext("write_file", `{}`, "call-missing", agent.ToolCallExecutionContext{SurfaceEpoch: epoch})
	if missing.Outcome != agent.ToolExecutionOutcomeError || !strings.Contains(missing.Result, "static_response_correlation_missing") {
		t.Fatalf("effectful dispatch without ResponseID was not correlation-rejected: %#v", missing)
	}
	// Epoch-less dispatch of an effectful tool must fail closed as well.
	noEpoch := cb.ExecuteToolCallWithContext("write_file", `{}`, "call-no-epoch", agent.ToolCallExecutionContext{ResponseID: "resp-1"})
	if noEpoch.Outcome != agent.ToolExecutionOutcomeError || !strings.Contains(noEpoch.Result, "static_response_correlation_missing") {
		t.Fatalf("effectful dispatch without epoch was not correlation-rejected: %#v", noEpoch)
	}
	// Spawn is an effectful control-plane operation and needs the same proof.
	spawn := cb.ExecuteToolCallWithContext(codingSubAgentSpawnToolName, `{"task":"x"}`, "call-spawn", agent.ToolCallExecutionContext{SurfaceEpoch: epoch})
	if spawn.Outcome != agent.ToolExecutionOutcomeError || !strings.Contains(spawn.Result, "static_response_correlation_missing") {
		t.Fatalf("spawn dispatch without ResponseID was not correlation-rejected: %#v", spawn)
	}
	// With both correlation values the fences open and the call reaches the
	// canonical executor (which then fails on the empty parameter contract,
	// not on any admission rejection).
	admitted := cb.ExecuteToolCallWithContext("write_file", `{}`, "call-ok", agent.ToolCallExecutionContext{SurfaceEpoch: epoch, ResponseID: "resp-1"})
	if strings.Contains(admitted.Result, "static_response_correlation_missing") || strings.Contains(admitted.Result, "static_surface_unavailable") {
		t.Fatalf("correlated effectful dispatch was rejected by an admission fence: %#v", admitted)
	}
	// Read-only tools keep their existing behavior: epoch alone is enough.
	readOnly := cb.ExecuteToolCallWithContext("read_file", `{"path":"missing"}`, "call-read", agent.ToolCallExecutionContext{SurfaceEpoch: epoch})
	if strings.Contains(readOnly.Result, "static_response_correlation_missing") || strings.Contains(readOnly.Result, "static_surface_unavailable") {
		t.Fatalf("read-only dispatch must not require provider correlation: %#v", readOnly)
	}
}

func TestUncorrelatedSurfaceRejectsEffectfulCallEvenWithCorrelation(t *testing.T) {
	cb := correlatedLocalCodingCallbacksForTest(t, false)
	epoch := cb.BeginToolSurfaceEpoch(0)
	_ = cb.BuildToolsForModelRequest("implement", 0)
	// The name fence runs before the correlation gate: an unrendered effectful
	// name stays a surface rejection, never a correlation question.
	result := cb.ExecuteToolCallWithContext("write_file", `{}`, "call-1", agent.ToolCallExecutionContext{SurfaceEpoch: epoch, ResponseID: "resp-1"})
	if result.Outcome != agent.ToolExecutionOutcomeError || !strings.Contains(result.Result, "static_surface_unavailable") {
		t.Fatalf("uncorrelated surface must reject effectful names as unavailable: %#v", result)
	}
}

func TestApplyUncorrelatedCompatibilitySurfaceOutcome(t *testing.T) {
	contained := correlatedLocalCodingCallbacksForTest(t, false)
	correlated := correlatedLocalCodingCallbacksForTest(t, true)

	status, errMsg := applyUncorrelatedCompatibilitySurfaceOutcome(TaskExecPassed, "", false, contained, codingSubAgentAudit{AllSearchesRun: []CodingSubAgentSearchResult{{Query: "x", Succeeded: true}}})
	if status != TaskExecFailed || !strings.Contains(errMsg, "只读兼容模式") {
		t.Fatalf("plan-only implement turn on the compatibility surface must fail visibly: status=%s err=%q", status, errMsg)
	}
	status, _ = applyUncorrelatedCompatibilitySurfaceOutcome(TaskExecPassed, "", false, contained, codingSubAgentAudit{AllFilesCreated: []string{"hello.cpp"}})
	if status != TaskExecPassed {
		t.Fatalf("artifact evidence must keep the pass verdict")
	}
	status, _ = applyUncorrelatedCompatibilitySurfaceOutcome(TaskExecPassed, "", true, contained, codingSubAgentAudit{})
	if status != TaskExecPassed {
		t.Fatalf("read-only inquiry on the compatibility surface is legitimate and must pass")
	}
	status, _ = applyUncorrelatedCompatibilitySurfaceOutcome(TaskExecPassed, "", false, correlated, codingSubAgentAudit{})
	if status != TaskExecPassed {
		t.Fatalf("correlated local boundary is not subject to the compatibility verdict")
	}
	status, _ = applyUncorrelatedCompatibilitySurfaceOutcome(TaskExecFailed, "boom", false, contained, codingSubAgentAudit{})
	if status != TaskExecFailed {
		t.Fatalf("existing failure must propagate unchanged")
	}
}

func TestCodingSubAgentSessionLacksEffectEvidence(t *testing.T) {
	planOnly := &TrajectorySession{
		Kind:   "coding_subagent",
		Status: "success",
		Entries: []TrajectoryEntry{
			{Role: "tool", ToolName: "list_directory"},
			{Role: "tool", ToolName: "Glob"},
			{Role: "tool", ToolName: "todo_write"},
		},
	}
	if !codingSubAgentSessionLacksEffectEvidence(planOnly) {
		t.Fatalf("plan-only coding session must be detected as lacking effect evidence")
	}
	productive := &TrajectorySession{
		Kind:   "coding_subagent",
		Status: "success",
		Entries: []TrajectoryEntry{
			{Role: "tool", ToolName: "Glob"},
			{Role: "tool", ToolName: "write_file"},
		},
	}
	if codingSubAgentSessionLacksEffectEvidence(productive) {
		t.Fatalf("coding session with a workspace write has effect evidence")
	}
	chatSession := &TrajectorySession{Kind: "shared", Status: "success"}
	if codingSubAgentSessionLacksEffectEvidence(chatSession) {
		t.Fatalf("non-coding sessions are out of scope for this guard")
	}
}

func TestLocalCodingPreDispatchGateFailsFastWithoutVerifiedRelation(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		app.closeCodingTaskRelationService()
	})
	handler := &IMMessageHandler{app: app}
	loopCtx := NewLoopContext("coding-plan-approve", 1, nil)
	loopCtx.UserID = projectSessionOwnerID("C:/workspace/a")
	task := &TaskItem{Index: 1, Title: "implement snake gui", Description: "rewrite snake.cpp with Win32", RequestKind: codingRequestImplementation}
	result := runTaskWithSubAgentRuntimeOptions(handler, corelib.MaclawLLMConfig{}, nil, task, t.TempDir(), "", "", nil, loopCtx, nil, nil, nil)
	if result == nil || result.Status != TaskExecFailed {
		t.Fatalf("implementation step without verified relation must fail fast, got %+v", result)
	}
	if !strings.Contains(result.Error, desktopCodingVerifiedSurfaceUnavailableDiagnostic) {
		t.Fatalf("gate diagnostic missing: %q", result.Error)
	}
}

func TestCodingWorkbenchParallelWaveSerializedOnVerifiedDesktopSurface(t *testing.T) {
	wave := []*v2.TaskItem{
		{Index: 1, Title: "writer a", Files: []string{"a.go"}},
		{Index: 2, Title: "writer b", Files: []string{"b.go"}},
	}
	if codingWorkbenchCanRunParallelWaveForSurface(projectSessionOwnerID("C:/workspace/a"), codingRequestImplementation, true, "auto", t.TempDir(), wave) {
		t.Fatal("verified desktop surface must serialize parallel writer waves")
	}
}

func TestRemoteCodingPreDispatchGateDiagnostic(t *testing.T) {
	newAgent := func(kind codingRequestKind, withHandle bool) *RemoteCodingSubAgent {
		loopCtx := NewLoopContext("coding-plan-approve", 1, nil)
		loopCtx.UserID = projectSessionOwnerID("C:/workspace/a")
		agent := &RemoteCodingSubAgent{sessionID: "sess-1", requestKind: kind, loopCtx: loopCtx}
		if withHandle {
			agent.verifiedTaskHandle = &verifiedCodingTaskHandle{
				handleID: "h", tenantID: "t", principalID: "p", sessionID: "s",
				rootTaskID: "r", turnID: "u", expiresAt: time.Now().Add(time.Hour),
			}
		}
		return agent
	}
	if diag := newAgent(codingRequestImplementation, false).preDispatchGateDiagnostic(false, "implement feature"); diag != desktopCodingVerifiedSurfaceUnavailableDiagnostic {
		t.Fatalf("implementation step without verified relation must fail fast, got %q", diag)
	}
	if diag := newAgent(codingRequestOperational, false).preDispatchGateDiagnostic(false, "run the build"); diag != desktopCodingVerifiedSurfaceUnavailableDiagnostic {
		t.Fatalf("operational step without verified relation must fail fast, got %q", diag)
	}
	if diag := newAgent(codingRequestInquiry, false).preDispatchGateDiagnostic(false, "explain the code"); diag != "" {
		t.Fatalf("inquiry step must stay read-only by design, got %q", diag)
	}
	if diag := newAgent(codingRequestImplementation, false).preDispatchGateDiagnostic(false, "[系统续接][plan] 先理解并分解目标，不要实现。\n本轮只做规划"); diag != "" {
		t.Fatalf("goal plan phase must not require a writable desktop relation, got %q", diag)
	}
	if diag := newAgent(codingRequestImplementation, true).preDispatchGateDiagnostic(true, "implement feature"); diag != "" {
		t.Fatalf("retained verified relation must pass the gate, got %q", diag)
	}
}

func TestRefuseUnboundWritableSurfaceAfterHandleWithoutAnchor(t *testing.T) {
	loopCtx := NewLoopContext("coding-plan-approve", 1, nil)
	loopCtx.UserID = projectSessionOwnerID("C:/workspace/a")
	handle := &verifiedCodingTaskHandle{handleID: "h"}
	impl := &TaskItem{RequestKind: codingRequestImplementation}
	inquiry := &TaskItem{RequestKind: codingRequestInquiry}
	unbound := &CodingSubAgent{loopCtx: loopCtx, verifiedTaskHandle: handle}
	if got := unbound.refuseUnboundWritableSurface(impl, ""); got != desktopCodingWritableSurfaceBindFailedDiagnostic {
		t.Fatalf("implementation with an unbound handle must refuse the read-only loop, got %q", got)
	}
	if got := unbound.refuseUnboundWritableSurface(inquiry, ""); got != "" {
		t.Fatalf("inquiry stays on the read-only surface, got %q", got)
	}
	if got := unbound.refuseUnboundWritableSurface(impl, "[系统续接][plan] 本轮只做规划"); got != "" {
		t.Fatalf("goal plan phase stays on the read-only surface, got %q", got)
	}
	unbound.correlatedLocalExecution = true
	if got := unbound.refuseUnboundWritableSurface(impl, ""); got != "" {
		t.Fatalf("correlated surface must run, got %q", got)
	}
	if got := (&CodingSubAgent{loopCtx: loopCtx}).refuseUnboundWritableSurface(impl, ""); got != "" {
		t.Fatalf("a missing handle belongs to the pre-dispatch gate, got %q", got)
	}
}

func TestExecuteTaskStopsBeforeModelWhenWritableSurfaceUnbound(t *testing.T) {
	loopCtx := NewLoopContext("coding-plan-approve", 1, nil)
	loopCtx.UserID = projectSessionOwnerID("C:/workspace/a")
	sa := &CodingSubAgent{
		projectPath:           t.TempDir(),
		loopCtx:               loopCtx,
		writableSurfaceDenied: desktopCodingWritableSurfaceBindFailedDiagnostic,
	}
	result := sa.ExecuteTask(&TaskItem{Index: 1, Title: "音效更逼真一些", RequestKind: codingRequestImplementation}, "", "", nil)
	if result == nil || result.Status != TaskExecFailed || !strings.Contains(result.Error, "可写执行面") {
		t.Fatalf("unbound writable surface must fail before the model loop, got %+v", result)
	}
}

type codingCapturedModelRequest struct {
	System string
	User   string
	Tools  map[string]bool
}

func newCodingTestCaptureServer(t *testing.T, respID string) (*httptest.Server, func() codingCapturedModelRequest) {
	t.Helper()
	var mu sync.Mutex
	var captured codingCapturedModelRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		if captured.Tools == nil {
			captured.Tools = map[string]bool{}
			for _, m := range payload.Messages {
				if m.Role == "system" && captured.System == "" {
					captured.System = m.Content
				}
				if m.Role == "user" && captured.User == "" {
					captured.User = m.Content
				}
			}
			for _, tl := range payload.Tools {
				if tl.Function.Name != "" {
					captured.Tools[tl.Function.Name] = true
				}
			}
		}
		mu.Unlock()
		_, _ = io.WriteString(w, `{"id":"`+respID+`","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	return server, func() codingCapturedModelRequest {
		mu.Lock()
		defer mu.Unlock()
		return captured
	}
}

// Regression: host-dispatched read-only steps (explore, review, inquiry) with a
// verified desktop ingress deliberately strip staticWorkspaceBinding so they
// never carry writable workspace authority. They still run inside the verified
// local coding boundary and must NOT fall back to the S0.5 uncorrelated
// compatibility surface (which hijacked the prompt into "Coding compatibility
// mode" / "只读安全兼容模式" and stripped reviewer bash & report_localization).
func TestVerifiedReadOnlyRootStepsUseCorrelatedLocalSurfaceWithoutWritableWorkspace(t *testing.T) {
	runStep := func(t *testing.T, withIngress bool, task *TaskItem) codingCapturedModelRequest {
		t.Helper()
		server, getCaptured := newCodingTestCaptureServer(t, "resp-ro-1")
		defer server.Close()

		app := &App{testHomeDir: t.TempDir()}
		t.Cleanup(func() {
			CloseAutoRecallStore()
			closeCodingKnowledgeStore(t, app)
			app.closeCodingRuntimeStore()
			app.closeCodingTaskRelationService()
			if app.auditLog != nil {
				_ = app.auditLog.Close()
				app.auditLog = nil
			}
			if app.memoryStore != nil {
				app.memoryStore.Stop()
				app.memoryStore = nil
			}
			if app.enterpriseClient != nil {
				_ = app.enterpriseClient.Close()
				app.enterpriseClient = nil
				app.enterpriseKnowledgeStore = nil
			}
		})
		handler := &IMMessageHandler{app: app}
		owner := projectSessionOwnerID("C:/workspace/read-only-check")
		projectDir := t.TempDir()
		loopCtx := NewLoopContext("coding-plan-approve", 1, nil)
		loopCtx.UserID = owner
		if withIngress {
			loopCtx.CodingTaskIngressToken = app.beginDesktopCodingTaskIngress(owner)
			if loopCtx.CodingTaskIngressToken == "" {
				t.Fatal("failed to mint desktop coding ingress token")
			}
		}
		prevReviewModel := codingReviewModelForChild
		codingReviewModelForChild = func(*IMMessageHandler, string) corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-review-model", Protocol: "openai"}
		}
		defer func() { codingReviewModelForChild = prevReviewModel }()
		cfg := corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai", RouteSource: mcpCallerModelRoute}
		_ = runTaskWithSubAgentRuntimeOptions(handler, cfg, server.Client(), task, projectDir, "", "", nil, loopCtx, nil, nil, nil)
		return getCaptured()
	}

	t.Run("verified explore uses inspection prompt and keeps report_localization", func(t *testing.T) {
		got := runStep(t, true, &TaskItem{
			Index:       1,
			Title:       "排查推理链路对齐偏差",
			Description: "修复 LFM3 推理陷入重复输出的 bug，先定位根因",
			Kind:        v2.TaskKindExplore,
			RequestKind: codingRequestImplementation,
		})
		if strings.Contains(got.System, "Coding compatibility mode") {
			t.Fatalf("verified explore step fell back to compatibility mode:\n%s", got.System)
		}
		if !strings.Contains(got.System, "Local Inspection SubAgent") {
			t.Fatalf("verified explore step missing inspection system prompt:\n%s", got.System)
		}
		if strings.Contains(got.User, "当前安全兼容模式") || strings.Contains(got.User, "Before editing") {
			t.Fatalf("verified explore step got wrong user checklist:\n%s", got.User)
		}
		if !strings.Contains(got.User, "只读探索要求") {
			t.Fatalf("verified explore step missing explorer checklist:\n%s", got.User)
		}
		if !got.Tools[reportLocalizationToolName] {
			t.Fatalf("verified explore step must keep report_localization, got tools=%v", got.Tools)
		}
		for _, forbidden := range []string{"write_file", "edit_file", "edit_lines", "bash"} {
			if got.Tools[forbidden] {
				t.Fatalf("verified explore step must not expose %q, got tools=%v", forbidden, got.Tools)
			}
		}
	})

	t.Run("verified review uses reviewer prompt and keeps read-only bash and report_localization", func(t *testing.T) {
		got := runStep(t, true, &TaskItem{
			Index:       2,
			Title:       "审查并验证修复",
			Description: "审查 bug 修复的 diff 并运行检查",
			Kind:        v2.TaskKindReview,
			RequestKind: codingRequestImplementation,
		})
		if strings.Contains(got.System, "Coding compatibility mode") {
			t.Fatalf("verified review step fell back to compatibility mode:\n%s", got.System)
		}
		if !strings.Contains(got.System, "Local Inspection SubAgent") {
			t.Fatalf("verified review step missing inspection system prompt:\n%s", got.System)
		}
		if !strings.Contains(got.User, "只读审查/验证要求") {
			t.Fatalf("verified review step missing reviewer checklist:\n%s", got.User)
		}
		if !got.Tools["bash"] || !got.Tools[reportLocalizationToolName] {
			t.Fatalf("verified review step must keep bash and report_localization, got tools=%v", got.Tools)
		}
		for _, forbidden := range []string{"write_file", "edit_file", "edit_lines"} {
			if got.Tools[forbidden] {
				t.Fatalf("verified review step must not expose %q, got tools=%v", forbidden, got.Tools)
			}
		}
	})

	t.Run("verified inquiry stays correlated without compatibility prompt", func(t *testing.T) {
		got := runStep(t, true, &TaskItem{
			Index:       1,
			Title:       "解释当前实现",
			Description: "只读解释 model.rs 的前向链路",
			RequestKind: codingRequestInquiry,
		})
		if strings.Contains(got.System, "Coding compatibility mode") {
			t.Fatalf("verified inquiry step fell back to compatibility mode:\n%s", got.System)
		}
		if !got.Tools["bash"] {
			t.Fatalf("verified inquiry step must keep read-only bash, got tools=%v", got.Tools)
		}
		for _, forbidden := range []string{"write_file", "edit_file", "edit_lines"} {
			if got.Tools[forbidden] {
				t.Fatalf("verified inquiry step must not expose %q, got tools=%v", forbidden, got.Tools)
			}
		}
	})

	t.Run("unverified explore without ingress keeps compatibility containment", func(t *testing.T) {
		got := runStep(t, false, &TaskItem{
			Index:       1,
			Title:       "排查推理链路对齐偏差",
			Description: "排查 bug 根因",
			Kind:        v2.TaskKindExplore,
			RequestKind: codingRequestImplementation,
		})
		if !strings.Contains(got.System, "Coding compatibility mode") {
			t.Fatalf("unverified explore step must keep S0.5 compatibility mode:\n%s", got.System)
		}
		if got.Tools[reportLocalizationToolName] || got.Tools["bash"] {
			t.Fatalf("unverified explore step must strip effectful/uncorrelated tools, got tools=%v", got.Tools)
		}
	})

	t.Run("correlated goal plan phase still forbids codegraph bootstrap", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir(), correlatedLocalExecution: true},
			task:     &TaskItem{Index: 1, Title: "plan", RequestKind: codingRequestImplementation},
			reqCtx:   "[系统续接][plan] 先理解并分解目标，不要实现。\n本轮只做规划",
		}
		if cb.codegraphBootstrapAllowed() {
			t.Fatal("goal plan phase must not bootstrap codegraph even when correlated")
		}
	})
}

func TestAdmittedReadOnlyChildrenPreserveCorrelatedSurface(t *testing.T) {
	t.Run("local admitted explorer and reviewer children inherit correlated boundary", func(t *testing.T) {
		for _, role := range []codingSubAgentRole{codingRoleExplorer, codingRoleReviewer} {
			t.Run(string(role), func(t *testing.T) {
				server, getCaptured := newCodingTestCaptureServer(t, "resp-child-1")
				defer server.Close()
				cfg := corelib.MaclawLLMConfig{URL: server.URL, Model: "test-review-model", Protocol: "openai"}
				projectDir := t.TempDir()
				parent := &CodingSubAgent{
					cfg:                      cfg,
					httpClient:               server.Client(),
					projectPath:              projectDir,
					correlatedLocalExecution: true,
				}
				child := parent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: role, Task: "修复 LFM3 推理陷入重复输出的 bug，排查模型推理链路"}, nil)
				if !child.correlatedLocalExecution {
					t.Fatalf("admitted local %s child must inherit correlatedLocalExecution", role)
				}
				req := codingruntime.ExecutionRequest{
					Task:    codingruntime.Task{TaskID: "child-task-1", RequestedWork: "修复 LFM3 推理陷入重复输出的 bug，排查模型推理链路"},
					Attempt: codingruntime.Attempt{AttemptID: "child-attempt-1", TaskID: "child-task-1", Policy: codingruntime.PolicySnapshot{ProjectRoot: projectDir, Mode: "local", ReadOnly: true}},
				}
				_ = child.ExecuteReadOnlyChild(t.Context(), req)
				got := getCaptured()
				if strings.Contains(got.System, "Coding compatibility mode") {
					t.Fatalf("admitted local %s child fell back to compatibility mode:\n%s", role, got.System)
				}
				if strings.Contains(got.User, "当前安全兼容模式") {
					t.Fatalf("admitted local %s child got compatibility user checklist:\n%s", role, got.User)
				}
				if !got.Tools[reportLocalizationToolName] {
					t.Fatalf("admitted local %s child must keep report_localization, got tools=%v", role, got.Tools)
				}
				if role == codingRoleReviewer && !got.Tools["bash"] {
					t.Fatalf("admitted local reviewer child must keep read-only bash, got tools=%v", got.Tools)
				}
				if role == codingRoleExplorer && got.Tools["bash"] {
					t.Fatalf("admitted local explorer child must not expose bash, got tools=%v", got.Tools)
				}
				for _, forbidden := range []string{"write_file", "edit_file", "edit_lines"} {
					if got.Tools[forbidden] {
						t.Fatalf("admitted local %s child must not expose %q", role, forbidden)
					}
				}
			})
		}
	})

	t.Run("remote admitted explorer and reviewer children use correlated boundary", func(t *testing.T) {
		for _, role := range []codingSubAgentRole{codingRoleExplorer, codingRoleReviewer} {
			t.Run(string(role), func(t *testing.T) {
				server, getCaptured := newCodingTestCaptureServer(t, "resp-child-1")
				defer server.Close()
				cfg := corelib.MaclawLLMConfig{URL: server.URL, Model: "test-review-model", Protocol: "openai"}
				parent := &RemoteCodingSubAgent{
					handler:    &IMMessageHandler{},
					cfg:        cfg,
					httpClient: server.Client(),
					sessionID:  "ssh-test-1",
					workDir:    "/repo",
					projectDir: "/repo",
				}
				child := parent.newReadOnlyNestedRemoteCodingAgent(codingSpawnSpec{Role: role, Task: "修复 LFM3 推理陷入重复输出的 bug，排查远程推理链路"}, nil)
				req := codingruntime.ExecutionRequest{
					Task:    codingruntime.Task{TaskID: "remote-child-1", RequestedWork: "修复 LFM3 推理陷入重复输出的 bug，排查远程推理链路"},
					Attempt: codingruntime.Attempt{AttemptID: "remote-attempt-1", TaskID: "remote-child-1", Policy: codingruntime.PolicySnapshot{ProjectRoot: "/repo", Mode: "remote", ReadOnly: true}},
				}
				_ = child.ExecuteReadOnlyChild(t.Context(), req)
				got := getCaptured()
				if strings.Contains(got.System, "Remote Coding compatibility mode") {
					t.Fatalf("admitted remote %s child fell back to compatibility mode:\n%s", role, got.System)
				}
				if !got.Tools[reportLocalizationToolName] {
					t.Fatalf("admitted remote %s child must keep report_localization, got tools=%v", role, got.Tools)
				}
				if role == codingRoleReviewer && !got.Tools["ssh_bash"] {
					t.Fatalf("admitted remote reviewer child must keep read-only ssh_bash, got tools=%v", got.Tools)
				}
				if role == codingRoleExplorer && got.Tools["ssh_bash"] {
					t.Fatalf("admitted remote explorer child must not expose ssh_bash, got tools=%v", got.Tools)
				}
				for _, forbidden := range []string{"ssh_write_file", "ssh_edit_file"} {
					if got.Tools[forbidden] {
						t.Fatalf("admitted remote %s child must not expose %q", role, forbidden)
					}
				}
			})
		}
	})

	t.Run("uncorrelated parent read-only child stays fail-closed", func(t *testing.T) {
		server, getCaptured := newCodingTestCaptureServer(t, "resp-child-1")
		defer server.Close()
		cfg := corelib.MaclawLLMConfig{URL: server.URL, Model: "test-review-model", Protocol: "openai"}
		projectDir := t.TempDir()
		parent := &CodingSubAgent{
			cfg:                      cfg,
			httpClient:               server.Client(),
			projectPath:              projectDir,
			correlatedLocalExecution: false,
		}
		child := parent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleReviewer, Task: "修复 bug"}, nil)
		if child.correlatedLocalExecution {
			t.Fatal("uncorrelated parent must not produce correlated local child")
		}
		req := codingruntime.ExecutionRequest{
			Task:    codingruntime.Task{TaskID: "child-uncorr-1", RequestedWork: "修复 bug"},
			Attempt: codingruntime.Attempt{AttemptID: "attempt-uncorr-1", TaskID: "child-uncorr-1", Policy: codingruntime.PolicySnapshot{ProjectRoot: projectDir, Mode: "local", ReadOnly: true}},
		}
		_ = child.ExecuteReadOnlyChild(t.Context(), req)
		got := getCaptured()
		if !strings.Contains(got.System, "Coding compatibility mode") {
			t.Fatalf("uncorrelated child must stay on compatibility surface, got:\n%s", got.System)
		}
		if got.Tools["bash"] || got.Tools[reportLocalizationToolName] {
			t.Fatalf("uncorrelated child must strip bash/report_localization, got tools=%v", got.Tools)
		}
	})

	t.Run("remote read-only child without AttemptID stays fail-closed", func(t *testing.T) {
		server, getCaptured := newCodingTestCaptureServer(t, "resp-remote-uncorr-1")
		defer server.Close()
		cfg := corelib.MaclawLLMConfig{URL: server.URL, Model: "test-review-model", Protocol: "openai"}
		parent := &RemoteCodingSubAgent{
			handler:    &IMMessageHandler{},
			cfg:        cfg,
			httpClient: server.Client(),
			sessionID:  "ssh-test-1",
			workDir:    "/repo",
			projectDir: "/repo",
		}
		child := parent.newReadOnlyNestedRemoteCodingAgent(codingSpawnSpec{Role: codingRoleReviewer, Task: "修复 bug"}, nil)
		req := codingruntime.ExecutionRequest{
			Task:    codingruntime.Task{TaskID: "remote-child-uncorr", RequestedWork: "修复 bug"},
			Attempt: codingruntime.Attempt{AttemptID: "", TaskID: "remote-child-uncorr", Policy: codingruntime.PolicySnapshot{ProjectRoot: "/repo", Mode: "remote", ReadOnly: true}},
		}
		_ = child.ExecuteReadOnlyChild(t.Context(), req)
		got := getCaptured()
		if !strings.Contains(got.System, "Remote Coding compatibility mode") {
			t.Fatalf("remote child without AttemptID must stay on compatibility surface, got:\n%s", got.System)
		}
		if got.Tools["ssh_bash"] || got.Tools[reportLocalizationToolName] {
			t.Fatalf("remote child without AttemptID must strip ssh_bash/report_localization, got tools=%v", got.Tools)
		}
	})
}
