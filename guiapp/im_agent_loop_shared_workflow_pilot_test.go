package guiapp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

type workflowPilotHostCallJournal struct{}

func (workflowPilotHostCallJournal) Acquire(identity tool.HostCallIdentity, grantFingerprint, requestDigest string, now time.Time) (tool.HostCallRecord, tool.HostCallAcquireAction, error) {
	return tool.HostCallRecord{}, tool.HostCallAcquireConflict, fmt.Errorf("unexpected acquire")
}
func (workflowPilotHostCallJournal) MarkAdmitted(identity tool.HostCallIdentity, grantFingerprint, requestDigest string, now time.Time) (tool.HostCallRecord, error) {
	return tool.HostCallRecord{}, fmt.Errorf("unexpected mark admitted")
}
func (workflowPilotHostCallJournal) Complete(identity tool.HostCallIdentity, grantFingerprint, requestDigest, result string, now time.Time) (tool.HostCallRecord, error) {
	return tool.HostCallRecord{}, fmt.Errorf("unexpected complete")
}
func (workflowPilotHostCallJournal) MarkUnknown(identity tool.HostCallIdentity, grantFingerprint, requestDigest string, now time.Time) (tool.HostCallRecord, error) {
	return tool.HostCallRecord{}, fmt.Errorf("unexpected unknown")
}
func (workflowPilotHostCallJournal) ReconcileStale(now time.Time, maxAge time.Duration) (int, error) {
	return 0, nil
}

func sharedWorkflowPilotToolCatalog() []map[string]interface{} {
	return []map[string]interface{}{
		toolDef("ask_user", "ask user", nil, nil),
		toolDef("bash", "bash", nil, nil),
		toolDef("delegate_task", "delegate coding_workflow / help", nil, nil),
		toolDef("edit_file", "edit file", nil, nil),
		toolDef("list_directory", "list directory", nil, nil),
		toolDef("read_file", "read file", nil, nil),
		toolDef("send_file", "send file", nil, nil),
		toolDef("task", "task", nil, nil),
		toolDef("write_file", "write file", nil, nil),
	}
}

func startSharedWorkflowPilotCoding(t *testing.T, userID string) *IMMessageHandler {
	t.Helper()
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	if _, err := handler.app.workflowEngine.StartWorkflow(userID, workflow.StructuredIntent{
		Category: workflow.WorkflowCoding,
		Summary:  "build a project",
	}); err != nil {
		t.Fatalf("StartWorkflow failed: %v", err)
	}
	if err := handler.app.workflowEngine.SkipPhaseForm(userID); err != nil {
		t.Fatalf("SkipPhaseForm failed: %v", err)
	}
	return handler
}

func TestSharedWorkflowVisibleToolsMatchLegacyCodingImplementationFilter(t *testing.T) {
	userID := "shared-workflow-implementation-filter-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)
	if !handler.shouldConstrainCodingWorkflowImplementationMainLoop(userID) {
		t.Fatal("setup: implementation phase should activate the coding main-loop constraint")
	}

	catalog := sharedWorkflowPilotToolCatalog()
	legacy := handler.applyWorkflowToolFilterWithCatalog(userID, catalog, catalog)
	legacyNames := toolNameSetForWorkflowFilterTest(legacy)

	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
		tools:   append([]map[string]interface{}{}, catalog...),
	}
	cb.applyWorkflowPolicyToVisibleTools()
	sharedNames := toolNameSetForWorkflowFilterTest(cb.tools)

	for name := range legacyNames {
		if !sharedNames[name] {
			t.Fatalf("shared visible surface missing legacy-allowed %s; legacy=%#v shared=%#v", name, legacyNames, sharedNames)
		}
	}
	for name := range sharedNames {
		if !legacyNames[name] {
			t.Fatalf("shared visible surface exposes legacy-blocked %s; legacy=%#v shared=%#v", name, legacyNames, sharedNames)
		}
	}
	if !sharedNames["delegate_task"] || sharedNames["write_file"] || sharedNames["bash"] {
		t.Fatalf("implementation surface mismatch: %#v", sharedNames)
	}
	delegateDef := toolDefinitionByNameForWorkflowFilterTest(cb.tools, "delegate_task")
	fn, _ := delegateDef["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	agentProp, _ := props["agent"].(map[string]interface{})
	if got := fmt.Sprint(agentProp["enum"]); got != "[coding_workflow]" {
		t.Fatalf("shared delegate_task agent enum = %v, want coding_workflow", agentProp["enum"])
	}
}

func TestSharedWorkflowReviewPendingEarlyStopAndToolClosure(t *testing.T) {
	userID := "shared-workflow-review-pending-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	if err := wf.machine.RecordOutput(userID, "# Requirements\n\nconfirmed candidate"); err != nil {
		t.Fatalf("RecordOutput failed: %v", err)
	}
	if !handler.workflowReviewPending(userID, false) {
		t.Fatal("setup: workflow should be waiting for review")
	}

	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
		tools:   sharedWorkflowPilotToolCatalog(),
	}
	stop, errCode, text := cb.EarlyStop()
	if !stop || errCode != "" || strings.TrimSpace(text) == "" {
		t.Fatalf("review-pending EarlyStop = (%v,%q,%q), want clean barrier stop", stop, errCode, text)
	}

	cb.applyWorkflowPolicyToVisibleTools()
	names := toolNameSetForWorkflowFilterTest(cb.tools)
	if len(names) != 0 {
		t.Fatalf("review-pending workflow must close the work-tool surface, got %#v", names)
	}
}

func TestSharedCodingWorkflowNoToolGuardMatchesLegacyRecoveryLadder(t *testing.T) {
	userID := "shared-workflow-no-tool-recovery-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	if got := cb.RoutedWorkStopNudge(); got != buildCodingWorkflowImplementationNoToolActionPrompt() {
		t.Fatalf("first shared no-tool nudge differs from legacy action prompt:\nshared=%q\nlegacy=%q", got, buildCodingWorkflowImplementationNoToolActionPrompt())
	}
	for n := 2; n <= maxConsecutiveNoTool; n++ {
		if got := cb.RoutedWorkStopNudge(); got != buildCodingWorkflowImplementationNoToolStallRecoverPrompt(n) {
			t.Fatalf("nudge %d differs from legacy recovery prompt:\nshared=%q\nlegacy=%q", n, got, buildCodingWorkflowImplementationNoToolStallRecoverPrompt(n))
		}
	}
	if got := cb.RoutedWorkStopNudge(); got != "" {
		t.Fatalf("nudge budget should be exhausted after %d reminders, got %q", maxConsecutiveNoTool, got)
	}
	if got := cb.UnresolvedRoutedWork(); !strings.Contains(got, "Workflow tooling error") || !strings.Contains(got, "delegate_task(agent=\"coding_workflow\"") {
		t.Fatalf("unresolved shared stop should be the legacy tooling failure, got %q", got)
	}

	cb.codingWorkflowDelegateDone = true
	if got := cb.RoutedWorkStopNudge(); got != "" {
		t.Fatalf("successful coding handoff must release the no-tool guard, got %q", got)
	}
	if got := cb.UnresolvedRoutedWork(); got != "" {
		t.Fatalf("successful coding handoff must not produce a tooling failure, got %q", got)
	}
}

func TestSharedWorkflowImplementationUnresolvedWithoutNudgesAtIterationEnd(t *testing.T) {
	userID := "shared-workflow-iteration-end-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	// corelib stops consulting the nudge once the iteration budget is spent,
	// so a turn that never delegated can reach the outcome with zero injected
	// reminders. It must still end as the workflow tooling failure, never as
	// ordinary implementation prose.
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	if cb.codingWorkflowNoToolNudges != 0 {
		t.Fatal("test requires zero injected nudges")
	}
	if got := cb.UnresolvedRoutedWork(); !strings.Contains(got, "Workflow tooling error") {
		t.Fatalf("never-delegated implementation turn must end as a tooling failure even without nudges, got %q", got)
	}
}

func TestSharedWorkflowImplementationUnsettledGuardDefersToDelegateLadder(t *testing.T) {
	userID := "shared-workflow-unsettled-ladder-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	// Never delegated: the unsettled guard must defer so the routed-work
	// ladder can inject the delegate_task corrective prompt instead of
	// silently burning the model's prose stops.
	if cb.RequiredEffectUnsettled() {
		t.Fatal("unsettled guard must defer to the delegate ladder before any handoff outcome")
	}
	// Terminal failure: legacy parity finalizes the model's honest failure
	// report — the failure is already durable in the outcome record and the
	// DAG — so the unsettled guard must not swallow it into a hard exit.
	cb.codingWorkflowDelegateFailed = true
	if cb.RequiredEffectUnsettled() {
		t.Fatal("a terminally failed handoff must finalize through the failure report, not a hard exit")
	}
	cb.codingWorkflowDelegateFailed = false
	cb.codingWorkflowDelegateDone = true
	if cb.RequiredEffectUnsettled() {
		t.Fatal("a settled handoff must not keep the required effect open")
	}

	// Outside the coding implementation constraint nothing changes.
	cb2 := &sharedAgentLoopCallbacks{handler: handler, userID: userID, loopCtx: &LoopContext{}}
	_ = cb2.RequiredEffectUnsettled()
}

func TestSharedWorkflowCodingImplementationFailedDelegateReleasesNoToolGuard(t *testing.T) {
	userID := "shared-workflow-failed-delegate-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	// A policy rejection never reaches the execution hook: the guard stays armed.
	if got := cb.RoutedWorkStopNudge(); got == "" {
		t.Fatal("no-tool guard should be armed before any handoff attempt")
	}
	cb.codingWorkflowNoToolNudges = 0

	// A terminally failed handoff is the phase's handoff attempt. Legacy lets
	// the failure report finalize; the semantic grant is already consumed, so
	// the guard must release instead of demanding an impossible retry.
	cb.OnToolExecuted("delegate_task", `{"agent":"coding_workflow","request":"implement it"}`, "implementation incomplete: compile errors remain", false)
	if got := cb.RoutedWorkStopNudge(); got != "" {
		t.Fatalf("failed delegate must release the no-tool guard, got %q", got)
	}
	if got := cb.UnresolvedRoutedWork(); got != "" {
		t.Fatalf("failed delegate must not end as a wrong tooling error, got %q", got)
	}

	// A wrong-agent failure is not the coding handoff and must not release it.
	cb2 := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	cb2.OnToolExecuted("delegate_task", `{"agent":"help","request":"x"}`, "rejected", false)
	if got := cb2.RoutedWorkStopNudge(); got == "" {
		t.Fatal("wrong-agent delegate failure must not release the no-tool guard")
	}
}

func TestSharedWorkflowObserverAccumulatesNoToolOutputLikeLegacy(t *testing.T) {
	ctx := &LoopContext{WorkflowAgentLoop: true}
	cb := &sharedAgentLoopCallbacks{loopCtx: ctx}
	cb.OnAssistantResponse("first coherent output", false, 0)
	cb.OnAssistantResponse("process narration beside a tool", true, 1)
	cb.OnAssistantResponse("second coherent output", false, 2)

	want := "first coherent output\n\nsecond coherent output"
	if got := ctx.WorkflowDocBuffer.String(); got != want {
		t.Fatalf("workflow doc buffer = %q, want %q", got, want)
	}
}

func TestSharedWorkflowDocPhaseEarlyStopUsesLegacyConvergence(t *testing.T) {
	content := strings.Repeat("# Heading\n\n- item\n\n", 20)
	ctx := &LoopContext{WorkflowAgentLoop: true, WorkflowDocPhase: true, WorkflowPhaseID: "requirements"}
	cb := &sharedAgentLoopCallbacks{handler: &IMMessageHandler{}, loopCtx: ctx}
	cb.OnAssistantResponse(content, false, 0)

	stop, errCode, text := cb.EarlyStop()
	if !stop || errCode != "" || strings.TrimSpace(text) == "" {
		t.Fatalf("doc convergence EarlyStop = (%v,%q,%q), want clean document stop", stop, errCode, text)
	}
	if text != strings.TrimSpace(ctx.WorkflowDocBuffer.String()) {
		t.Fatalf("doc convergence text = %q, want accumulated buffer %q", text, ctx.WorkflowDocBuffer.String())
	}
}

func TestSharedWorkflowImplementationPetitionCannotReopenMutationTools(t *testing.T) {
	userID := "shared-workflow-implementation-petition-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	for _, name := range []string{"bash", "write_file", "edit_file"} {
		granted, message := cb.PetitionToolCall(name)
		if granted || !strings.Contains(message, "not allowed by the current workflow tool policy") {
			t.Fatalf("%s petition = (%v,%q), want workflow-policy denial", name, granted, message)
		}
		if cb.discoverySearchNeedLoadable(name) {
			t.Fatalf("%s stayed loadable through tools_search during implementation", name)
		}
	}
}

func TestSharedWorkflowSemanticExecutionGateValidatesImplementationArgs(t *testing.T) {
	userID := "shared-workflow-semantic-exec-gate-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
	}
	if got := cb.workflowSemanticExecutionRejection("write_file", `{"path":"main.go","content":"x"}`); !strings.Contains(got, "main agent cannot run local project mutation tools") {
		t.Fatalf("write_file semantic rejection = %q", got)
	}
	if got := cb.workflowSemanticExecutionRejection("delegate_task", `{"agent":"help","request":"x"}`); !strings.Contains(got, "coding_workflow") {
		t.Fatalf("wrong delegate agent semantic rejection = %q", got)
	}
	if got := cb.workflowSemanticExecutionRejection("delegate_task", `{"agent":"coding_workflow","request":"implement it"}`); got != "" {
		t.Fatalf("coding_workflow handoff should pass semantic workflow gate, got %q", got)
	}
}

func TestSharedWorkflowSemanticJournalPathAppliesExecutionGate(t *testing.T) {
	userID := "shared-workflow-semantic-journal-gate-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true},
		semanticSurface: &semanticCallSurface{
			issuer:    &tool.InvocationIssuer{},
			executor:  &tool.PlanExecutor{},
			hostCalls: workflowPilotHostCallJournal{},
			grants:    map[string]tool.InvocationGrant{"write_file": {}},
		},
	}
	got := cb.executeSemanticToolCallWithEpoch("write_file", `{"path":"main.go","content":"x"}`, "call-write", "epoch-1")
	if !strings.Contains(got, "main agent cannot run local project mutation tools") {
		t.Fatalf("journal semantic path bypassed workflow gate: %q", got)
	}
}

func TestSharedWorkflowSemanticPolicyConstraintsUseRuntimeOwner(t *testing.T) {
	workflowOwner := "shared-workflow-policy-owner-user"
	handler := startSharedWorkflowPilotCoding(t, workflowOwner)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(workflowOwner, 3)

	requestCtx := withSemanticWorkflowPolicyOwner(context.Background(), workflowOwner)
	constraints, err := handler.semanticCapabilityPolicyConstraintsForRequest(requestCtx, "unrelated-principal")
	if err != nil {
		t.Fatalf("semanticCapabilityPolicyConstraintsForRequest failed: %v", err)
	}
	denied := false
	for _, constraint := range constraints {
		if constraint.Effect == "deny" && constraint.Capability == tool.CapabilityBrowserControlWeb {
			denied = true
			break
		}
	}
	if !denied {
		t.Fatalf("runtime-owner full workflow phase must project execution deny constraints, got %+v", constraints)
	}

	constraints, err = handler.semanticCapabilityPolicyConstraintsForRequest(context.Background(), "unrelated-principal")
	if err != nil {
		t.Fatalf("ownerless semanticCapabilityPolicyConstraintsForRequest failed: %v", err)
	}
	for _, constraint := range constraints {
		if constraint.Effect == "deny" && constraint.Capability == tool.CapabilityBrowserControlWeb {
			t.Fatalf("ownerless principal must not inherit workflow constraints: %+v", constraints)
		}
	}
}

func TestSharedWorkflowLegacyOutcomeOverridesSuccessfulLookingFailureProse(t *testing.T) {
	cb := &sharedAgentLoopCallbacks{}
	text := "The step did not finish."
	cb.noteLegacyToolExecutionOutcome("delegate_task", toolOutcomeFailed, text)

	result := cb.applyLegacyToolExecutionOutcome("delegate_task", agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK})
	if result.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("failed delegate outcome = %q, want error", result.Outcome)
	}
	if _, _, captured := cb.takeLegacyToolExecutionOutcome("delegate_task"); captured {
		t.Fatal("legacy outcome should be consumed by the outer execution result")
	}

	cb.noteLegacyToolExecutionOutcome("delegate_task", toolOutcomeSucceeded, "finished but quoted 失败 in evidence")
	result = cb.applyLegacyToolExecutionOutcome("delegate_task", agent.ToolExecutionResult{Result: "finished but quoted 失败 in evidence", Outcome: agent.ToolExecutionOutcomeError})
	if result.Outcome != agent.ToolExecutionOutcomeOK {
		t.Fatalf("successful delegate outcome = %q, want ok", result.Outcome)
	}

	cb.noteLegacyToolExecutionOutcome("send_file", toolOutcomeSucceeded, "file payload ready")
	result = cb.applyLegacyToolExecutionOutcome("send_file", agent.ToolExecutionResult{Result: "file payload ready but forwarding failed", Outcome: agent.ToolExecutionOutcomeError})
	if result.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("post-processed delivery failure was erased by executor success: %q", result.Outcome)
	}
}

func TestSharedWorkflowLegacyOutcomePropagatesDelegateFailureThroughExecution(t *testing.T) {
	original := runTaskWithSubAgent
	t.Cleanup(func() { runTaskWithSubAgent = original })
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecFailed, Summary: "Implementation complete; project files are ready."}
	}

	userID := "shared-workflow-legacy-delegate-outcome-user"
	handler := testHandlerWithDelegateGate(intent.LabelCoding, "coding")
	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{UserID: userID},
	}

	result := cb.executeToolCallWithExecutionContext("delegate_task", `{"agent":"coding_workflow","request":"create app in the current project"}`, "call-delegate", agent.ToolCallExecutionContext{})
	if !strings.Contains(result.Result, "Implementation complete") {
		t.Fatalf("delegate result lost the child report: %q", result.Result)
	}
	if result.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("successful-looking failed delegate outcome = %q, want error", result.Outcome)
	}
}

func TestSharedWorkflowSemanticDAGProjectionUsesStructuredDelegateOutcome(t *testing.T) {
	original := runTaskWithSubAgent
	t.Cleanup(func() { runTaskWithSubAgent = original })

	userID := "shared-workflow-semantic-dag-outcome-user"
	newCallbacks := func() *sharedAgentLoopCallbacks {
		handler := testHandlerWithDelegateGate(intent.LabelCoding, "coding")
		handler.registry = NewToolRegistry()
		registerBuiltinTools(handler.registry, handler)
		return &sharedAgentLoopCallbacks{
			handler:         handler,
			userID:          userID,
			loopCtx:         &LoopContext{UserID: userID},
			semanticSurface: &semanticCallSurface{},
		}
	}
	selection := tool.PlannedSelection{
		ID:          "sel-workflow-delegate",
		AdapterName: "delegate_task",
		Provider:    tool.ProviderBinding{Kind: "builtin", ProviderID: "delegate_task", ImplementationID: "workflow-coding-delegate-v1"},
		Effects:     []tool.EffectClass{tool.EffectSensitive},
	}
	canonical := tool.CanonicalRequest{CanonicalJSON: []byte(`{"agent":"coding_workflow","request":"create app in the current project"}`)}

	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecFailed, Summary: "Implementation complete; project files are ready."}
	}
	failed := newCallbacks().executeBoundSemanticSelectionCanonical(selection, canonical)
	if failed.Succeeded {
		t.Fatalf("successful-looking failed delegate completed the DAG selection: %+v", failed)
	}

	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "修复了编译失败的问题，实现已完成。"}
	}
	succeeded := newCallbacks().executeBoundSemanticSelectionCanonical(selection, canonical)
	if !succeeded.Succeeded {
		t.Fatalf("succeeded delegate quoting failure wording was retired as a failure: %+v", succeeded)
	}
}

func TestSharedWorkflowSemanticHostDispatchCannotBypassExecutionGate(t *testing.T) {
	userID := "shared-workflow-semantic-host-dispatch-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)
	cb := &sharedAgentLoopCallbacks{
		handler: handler,
		userID:  userID,
		loopCtx: &LoopContext{WorkflowAgentLoop: true, OfferChatTaskDispatch: true},
	}
	got := cb.executeSemanticToolCallWithEpoch(chatTaskToolDispatch, `{"request":"implement directly"}`, "call-dispatch", "epoch-1")
	if !strings.HasPrefix(strings.TrimSpace(got), "[system rejected]") {
		t.Fatalf("chat-task host dispatch bypassed workflow gate: %q", got)
	}
}

func TestSharedWorkflowSemanticFailureReplanKeepsWorkflowOwner(t *testing.T) {
	ownerID := "shared-workflow-semantic-replan-owner"
	callerID := ownerID + "-semantic-caller"
	handler := startSharedWorkflowPilotCoding(t, ownerID)
	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	registerNonCodeTools(handler.registry, &App{testHomeDir: t.TempDir()})
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(ownerID, 3)

	requestCtx := withSemanticWorkflowPolicyOwner(withSemanticWorkflowLoop(context.Background(), true), ownerID)
	classification := workflowPhaseClassification(intent.LabelWorkflowTask, intent.LabelCoding)
	_, parent, handled, err := handler.semanticCallSurfaceForSharedTurnWithContextAndIdentityAndClassificationAndAttachments(
		requestCtx, callerID, "实现当前任务", "desktop", "root-workflow-replan", "turn-workflow-replan", &classification, nil,
	)
	if err != nil || !handled || parent == nil {
		t.Fatalf("implementation parent surface handled=%v surface=%v err=%v", handled, parent != nil, err)
	}
	cb := &sharedAgentLoopCallbacks{
		handler:         handler,
		userID:          callerID,
		loopCtx:         &LoopContext{UserID: callerID, WorkflowAgentLoop: true, Runtime: RuntimeContext{PolicyOwnerID: ownerID}},
		semanticSurface: parent,
	}
	if !cb.replanAfterSemanticLifecycleFailure("dynamic_binding_stale") {
		t.Fatal("implementation failure replan lost the workflow semantic contract")
	}
	if cb.semanticSurface == nil || cb.semanticSurface == parent {
		t.Fatalf("failure replan did not publish a child surface: %#v", cb.semanticSurface)
	}
	if _, ok := semanticSelectionForCapability(cb.semanticSurface.plan, tool.CapabilityAgentDelegateSubtask); !ok {
		t.Fatal("failure replan dropped the coding workflow delegate")
	}
	if selection, ok := semanticSelectionForCapability(cb.semanticSurface.plan, tool.CapabilityFSWriteLocal); ok {
		t.Fatalf("failure replan re-admitted direct mutation through %s", selection.AdapterName)
	}
}

// TestSharedWorkflowImplementationLoopLevelNeverDelegateEndsAsToolingError is
// the loop-level integration counterpart of the callback-unit ladder tests:
// the real corelib RunLoop sequences RequiredEffectGuard, deliverables,
// checklist and the routed-work ladder, and that sequencing is where the
// pilot regressions lived. A model that only ever answers with prose must be
// nudged toward the coding_workflow handoff and must end as the workflow
// tooling failure — never as a finalized implementation answer, and never as
// a required_effect_unsettled hard exit.
func TestSharedWorkflowImplementationLoopLevelNeverDelegateEndsAsToolingError(t *testing.T) {
	userID := "shared-workflow-loop-level-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	var mu sync.Mutex
	var sawActionPrompt bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if strings.Contains(string(body), "delegate_task") {
			sawActionPrompt = true
		}
		mu.Unlock()
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"I will start implementing the project now."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &sharedAgentLoopCallbacks{
		handler:      handler,
		userID:       userID,
		loopCtx:      &LoopContext{WorkflowAgentLoop: true},
		llmCfg:       corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:      30,
		systemPrompt: "sys",
	}
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if !result.HardExit {
		t.Fatalf("never-delegated implementation turn must hard-exit, got %+v", result)
	}
	if !strings.Contains(result.Error, "Workflow tooling error") {
		t.Fatalf("exit must be the workflow tooling failure, got error=%q text=%q", result.Error, result.Text)
	}
	if strings.Contains(result.Error, "required_effect_unsettled") {
		t.Fatalf("the ladder owns implementation stops; required_effect_unsettled must not surface: %q", result.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if !sawActionPrompt {
		t.Fatal("corelib must have injected the delegate_task corrective prompt into the conversation")
	}
}

// TestSharedWorkflowImplementationLoopLevelFailedDelegateReportFinalizes drives
// the integration chain rounds two through five fixed piecemeal: a terminally
// failed coding_workflow handoff must release the no-tool guard, the
// structured failure must reach the outcome record, and the model's honest
// failure report must finalize as the turn's answer — never swallowed into a
// required_effect_unsettled hard exit nor rewritten as the wrong tooling
// error.
func TestSharedWorkflowImplementationLoopLevelFailedDelegateReportFinalizes(t *testing.T) {
	userID := "shared-workflow-loop-failed-delegate-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	handler.app.unifiedClassifier = testHandlerWithDelegateGate(intent.LabelCoding, "coding").app.unifiedClassifier
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	original := runTaskWithSubAgent
	defer func() { runTaskWithSubAgent = original }()
	stubInvoked := false
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		stubInvoked = true
		return &CodingSubAgentResult{Status: TaskExecFailed, Summary: "implementation incomplete: compile errors remain"}
	}

	var requests sync.WaitGroup
	_ = requests
	var mu sync.Mutex
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		n := callCount
		mu.Unlock()
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"delegating","tool_calls":[{"id":"tc1","type":"function","function":{"name":"delegate_task","arguments":"{\"agent\":\"coding_workflow\",\"request\":\"implement it\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Implementation failed: the coding agent reported compile errors that remain unresolved."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	cb := &sharedAgentLoopCallbacks{
		handler:      handler,
		userID:       userID,
		loopCtx:      &LoopContext{WorkflowAgentLoop: true},
		llmCfg:       corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:      30,
		systemPrompt: "sys",
		tools:        sharedWorkflowPilotToolCatalog(),
	}
	cb.applyWorkflowPolicyToVisibleTools()
	cb.legacySurface = newLegacyToolSurfaceWithClientTools(cb.tools, nil)
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if strings.Contains(result.Error, "required_effect_unsettled") {
		t.Fatalf("honest failure report must not hard-exit as required_effect_unsettled: %+v", result)
	}
	if strings.Contains(result.Error+result.Text, "Workflow tooling error") {
		t.Fatalf("a delegated-then-failed turn must not end as the never-delegated tooling error: %+v", result)
	}
	if !cb.codingWorkflowDelegateFailed {
		t.Fatal("structured failure outcome must reach the guard release")
	}
	if cb.codingWorkflowDelegateDone {
		t.Fatal("a failed handoff must not read as a successful delegation")
	}
	if !stubInvoked {
		t.Fatal("the delegate must genuinely execute through the CodingSubAgent seam, not fail as an unknown tool")
	}
}

// TestSharedWorkflowImplementationLoopLevelSuccessfulDelegateFinalizes is the
// canary happy path at loop level: the model delegates, the handoff succeeds,
// and the implementation summary must finalize without the ladder, the
// unsettled guard, or any deliverable/checklist guard interfering. A
// regression here is the worst kind — the correct workflow behaving as a
// failure.
func TestSharedWorkflowImplementationLoopLevelSuccessfulDelegateFinalizes(t *testing.T) {
	userID := "shared-workflow-loop-success-delegate-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	handler.app.unifiedClassifier = testHandlerWithDelegateGate(intent.LabelCoding, "coding").app.unifiedClassifier
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	original := runTaskWithSubAgent
	defer func() { runTaskWithSubAgent = original }()
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "implementation complete: all tasks pass verification"}
	}

	var mu sync.Mutex
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		n := callCount
		mu.Unlock()
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"delegating","tool_calls":[{"id":"tc1","type":"function","function":{"name":"delegate_task","arguments":"{\"agent\":\"coding_workflow\",\"request\":\"implement it\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Implementation complete: the coding agent finished all approved tasks and verification passes."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	cb := &sharedAgentLoopCallbacks{
		handler:      handler,
		userID:       userID,
		loopCtx:      &LoopContext{WorkflowAgentLoop: true},
		llmCfg:       corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:      30,
		systemPrompt: "sys",
		tools:        sharedWorkflowPilotToolCatalog(),
	}
	cb.applyWorkflowPolicyToVisibleTools()
	cb.legacySurface = newLegacyToolSurfaceWithClientTools(cb.tools, nil)
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if result.HardExit || result.Error != "" {
		t.Fatalf("a successful implementation turn must finalize cleanly, got %+v", result)
	}
	if !strings.Contains(result.Text, "Implementation complete") {
		t.Fatalf("the implementation summary must be the turn answer, got %q", result.Text)
	}
	if !cb.codingWorkflowDelegateDone {
		t.Fatal("successful handoff must reach the guard release")
	}
	if cb.codingWorkflowDelegateFailed {
		t.Fatal("a successful handoff must not read as failed")
	}
	if result.ToolCalls != 1 {
		t.Fatalf("exactly one delegate execution expected, got %d", result.ToolCalls)
	}
}

// sharedWorkflowImplementationSemanticSurface harnesses the production
// semantic planning path for a coding-workflow implementation turn: real
// classification, real owner context, real grant issuance. The visible
// closure must be the closed contract — delegate handoff plus read access,
// nothing else.
func sharedWorkflowImplementationSemanticSurface(t *testing.T, handler *IMMessageHandler, ownerID, turnID string) (*semanticCallSurface, []map[string]interface{}) {
	t.Helper()
	defs, surface, handled, err := handler.semanticCallSurfaceForSharedTurnWithContextAndIdentityAndClassificationAndAttachments(
		withSemanticWorkflowPolicyOwner(withSemanticWorkflowLoop(context.Background(), true), ownerID),
		ownerID, "实现当前任务", "desktop", "root-"+turnID, turnID,
		ptrClassification(workflowPhaseClassification(intent.LabelWorkflowTask, intent.LabelCoding)), nil,
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("implementation semantic surface: handled=%v surface=%v err=%v", handled, surface != nil, err)
	}
	names := map[string]bool{}
	for _, d := range defs {
		if fn, ok := d["function"].(map[string]interface{}); ok {
			names[fn["name"].(string)] = true
		}
	}
	if !names["delegate_task"] || !names["read_file"] || len(names) != 2 {
		t.Fatalf("implementation visible closure = %v, want exactly delegate_task+read_file", names)
	}
	return surface, defs
}

// TestSharedWorkflowSemanticLoopSuccessfulDelegateFinalizes is the
// production-primary-path counterpart of the legacy-surface trilogy: a
// semantic-managed implementation turn (the path live in production
// regardless of the pilot flag) delegates through the governed grant, the
// structured success retires the DAG selection, and the summary finalizes
// clean.
func TestSharedWorkflowSemanticLoopSuccessfulDelegateFinalizes(t *testing.T) {
	userID := "shared-workflow-semantic-loop-success-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	handler.app.unifiedClassifier = testHandlerWithDelegateGate(intent.LabelCoding, "coding").app.unifiedClassifier
	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	registerNonCodeTools(handler.registry, &App{testHomeDir: t.TempDir()})
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	original := runTaskWithSubAgent
	defer func() { runTaskWithSubAgent = original }()
	stubInvoked := false
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		stubInvoked = true
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "implementation complete: all tasks pass verification"}
	}

	var mu sync.Mutex
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		n := callCount
		mu.Unlock()
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"delegating","tool_calls":[{"id":"tc1","type":"function","function":{"name":"delegate_task","arguments":"{\"agent\":\"coding_workflow\",\"request\":\"implement it\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Implementation complete: the coding agent finished all approved tasks."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	surface, defs := sharedWorkflowImplementationSemanticSurface(t, handler, userID, "turn-semantic-success")
	cb := &sharedAgentLoopCallbacks{
		handler:         handler,
		userID:          userID,
		loopCtx:         &LoopContext{WorkflowAgentLoop: true},
		llmCfg:          corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:         30,
		systemPrompt:    "sys",
		tools:           defs,
		semanticSurface: surface,
	}
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if result.HardExit || result.Error != "" {
		t.Fatalf("semantic success path must finalize cleanly, got %+v", result)
	}
	if !strings.Contains(result.Text, "Implementation complete") {
		t.Fatalf("summary must be the answer, got %q", result.Text)
	}
	if !cb.codingWorkflowDelegateDone || cb.codingWorkflowDelegateFailed {
		t.Fatalf("guard state done=%v failed=%v", cb.codingWorkflowDelegateDone, cb.codingWorkflowDelegateFailed)
	}
	if !stubInvoked {
		t.Fatal("delegate must execute through the CodingSubAgent seam inside the semantic surface")
	}
}

// TestSharedWorkflowSemanticLoopNeverDelegateEndsAsToolingError exercises the
// exact seam rounds four through six fixed: in the semantic path the closed
// contract's one required effect is the handoff itself, and the routed-work
// ladder — not the generic unsettled-effect guard — must own every stop.
func TestSharedWorkflowSemanticLoopNeverDelegateEndsAsToolingError(t *testing.T) {
	userID := "shared-workflow-semantic-loop-never-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	registerNonCodeTools(handler.registry, &App{testHomeDir: t.TempDir()})
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	var mu sync.Mutex
	sawActionPrompt := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if strings.Contains(string(body), "delegate_task(agent=") {
			sawActionPrompt = true
		}
		mu.Unlock()
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"I will start implementing the project now."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	surface, defs := sharedWorkflowImplementationSemanticSurface(t, handler, userID, "turn-semantic-never")
	cb := &sharedAgentLoopCallbacks{
		handler:         handler,
		userID:          userID,
		loopCtx:         &LoopContext{WorkflowAgentLoop: true},
		llmCfg:          corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:         30,
		systemPrompt:    "sys",
		tools:           defs,
		semanticSurface: surface,
	}
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if !result.HardExit || !strings.Contains(result.Error, "Workflow tooling error") {
		t.Fatalf("semantic never-delegate must hard-exit as the tooling failure, got %+v", result)
	}
	if strings.Contains(result.Error, "required_effect_unsettled") {
		t.Fatalf("the ladder owns implementation stops in the semantic path: %q", result.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if !sawActionPrompt {
		t.Fatal("the delegate_task corrective prompt must reach the conversation in the semantic path")
	}
}

// TestSharedWorkflowSemanticLoopFailedDelegateReportFinalizes drives the
// semantic-path failure chain: the DAG records the structured failure, the
// grant retires, the guard releases, and the honest report finalizes.
func TestSharedWorkflowSemanticLoopFailedDelegateReportFinalizes(t *testing.T) {
	userID := "shared-workflow-semantic-loop-failed-user"
	handler := startSharedWorkflowPilotCoding(t, userID)
	handler.app.unifiedClassifier = testHandlerWithDelegateGate(intent.LabelCoding, "coding").app.unifiedClassifier
	handler.registry = NewToolRegistry()
	registerBuiltinTools(handler.registry, handler)
	registerNonCodeTools(handler.registry, &App{testHomeDir: t.TempDir()})
	wf := handler.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		t.Fatal("workflow V2 machine should be available")
	}
	wf.machine.SetActivePhaseForTest(userID, 3)

	original := runTaskWithSubAgent
	defer func() { runTaskWithSubAgent = original }()
	stubInvoked := false
	runTaskWithSubAgent = func(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, loopCtx *LoopContext, onToken func(string), onProgress func(string)) *CodingSubAgentResult {
		stubInvoked = true
		return &CodingSubAgentResult{Status: TaskExecFailed, Summary: "implementation incomplete: compile errors remain"}
	}

	var mu sync.Mutex
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		n := callCount
		mu.Unlock()
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"delegating","tool_calls":[{"id":"tc1","type":"function","function":{"name":"delegate_task","arguments":"{\"agent\":\"coding_workflow\",\"request\":\"implement it\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Implementation failed: the coding agent reported compile errors that remain unresolved."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	surface, defs := sharedWorkflowImplementationSemanticSurface(t, handler, userID, "turn-semantic-failed")
	cb := &sharedAgentLoopCallbacks{
		handler:         handler,
		userID:          userID,
		loopCtx:         &LoopContext{WorkflowAgentLoop: true},
		llmCfg:          corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:         30,
		systemPrompt:    "sys",
		tools:           defs,
		semanticSurface: surface,
	}
	result := agent.RunLoop(cb, "implement the project", nil, server.Client(), cb)
	if strings.Contains(result.Error, "required_effect_unsettled") {
		t.Fatalf("honest failure report must not hard-exit in the semantic path: %+v", result)
	}
	if strings.Contains(result.Error+result.Text, "Workflow tooling error") {
		t.Fatalf("delegated-then-failed must not end as the never-delegated error: %+v", result)
	}
	if !cb.codingWorkflowDelegateFailed || cb.codingWorkflowDelegateDone {
		t.Fatalf("guard state done=%v failed=%v", cb.codingWorkflowDelegateDone, cb.codingWorkflowDelegateFailed)
	}
	if !stubInvoked {
		t.Fatal("delegate must execute through the CodingSubAgent seam inside the semantic surface")
	}
}
