package guiapp

import (
	"fmt"
	"strings"
	"testing"

	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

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
