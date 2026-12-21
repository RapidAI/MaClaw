package tool

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanExecutorPersistsDAGCompletionAndNeverReplays(t *testing.T) {
	registry := semanticRegistry(t)
	capture := semanticProvider("capture_adapter", "visual.capture.desktop", map[string]string{"display": "primary"}, EffectReadOnly)
	capture.Produces = []ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}}
	deliver := semanticProvider("delivery_adapter", "artifact.deliver.current_channel", map[string]string{"format": "image"}, EffectExternalEffect)
	deliver.Consumes = []ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}}
	snapshot := semanticSnapshot(t, registry, []ProviderSpec{capture, deliver})
	plan, err := NewToolPlanner(registry).Plan(RouteRequest{RootTaskID: "task", TurnID: "turn", Snapshot: snapshot, Needs: []CapabilityNeed{
		{ID: "capture", Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Required: true},
		{ID: "deliver", Capability: "artifact.deliver.current_channel", Qualifiers: map[string]string{"format": "image"}, Required: true},
	}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	grantStore, err := NewSQLiteInvocationGrantStore(filepath.Join(t.TempDir(), "grants.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer grantStore.Close()
	execStore, err := NewSQLitePlanExecutionStore(filepath.Join(t.TempDir(), "execution.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer execStore.Close()
	issuer, err := NewInvocationIssuerWithStore([]byte(strings.Repeat("p", 32)), grantStore)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewPlanExecutor(issuer, execStore)
	if err != nil {
		t.Fatal(err)
	}
	scope := InvocationScope{RootTaskID: "task", PlanID: plan.ID, SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	initial, err := issuer.IssueReady(plan, scope, time.Minute, nil)
	if err != nil || len(initial) != 1 {
		t.Fatalf("initial grants=%#v err=%v", initial, err)
	}
	calls := 0
	if result, selected, err := executor.Execute(initial[0], scope, plan, nil, func(selection PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Result: "captured", Succeeded: true}
	}); err != nil || selected.AdapterName != "capture_adapter" || !result.Succeeded {
		t.Fatalf("capture result=%#v selection=%#v err=%v", result, selected, err)
	}
	if calls != 1 {
		t.Fatalf("capture calls=%d", calls)
	}
	completed, err := execStore.Succeeded(scope)
	if err != nil || !completed["selection:capture"] {
		t.Fatalf("completed=%#v err=%v", completed, err)
	}
	later, err := issuer.IssueReady(plan, scope, time.Minute, completed)
	if err != nil || len(later) != 1 || later[0].AdapterName != "delivery_adapter" {
		t.Fatalf("delivery grants=%#v err=%v", later, err)
	}
	if _, _, err := executor.Execute(initial[0], scope, plan, nil, func(PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Succeeded: true}
	}); err == nil || err.Error() != "invocation_grant_replayed" {
		t.Fatalf("capture replay err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("capture was replayed calls=%d", calls)
	}
	if result, selected, err := executor.Execute(later[0], scope, plan, nil, func(selection PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Result: "delivered", Succeeded: true}
	}); err != nil || selected.AdapterName != "delivery_adapter" || !result.Succeeded {
		t.Fatalf("delivery result=%#v selection=%#v err=%v", result, selected, err)
	}
}

func TestSQLitePlanExecutionStoreReconcilesStaleRunningAsUnknown(t *testing.T) {
	store, err := NewSQLitePlanExecutionStore(filepath.Join(t.TempDir(), "execution.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	scope := InvocationScope{RootTaskID: "task", PlanID: "plan", SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	started := time.Now().UTC().Add(-2 * time.Hour)
	if _, acquired, err := store.Acquire(PlanExecutionRecord{Scope: scope, SelectionID: "selection:x", StartedAt: started}); err != nil || !acquired {
		t.Fatalf("Acquire acquired=%v err=%v", acquired, err)
	}
	changed, err := store.ReconcileStaleRunning(time.Now().UTC(), time.Hour)
	if err != nil || changed != 1 {
		t.Fatalf("Reconcile changed=%d err=%v", changed, err)
	}
	if record, acquired, err := store.Acquire(PlanExecutionRecord{Scope: scope, SelectionID: "selection:x"}); err != nil || acquired || record.State != PlanExecutionUnknown {
		t.Fatalf("unknown record=%#v acquired=%v err=%v", record, acquired, err)
	}
}

func TestPlanExecutorRecordsUnknownProviderEffectWithoutReplay(t *testing.T) {
	registry := semanticRegistry(t)
	provider := semanticProvider("capture_adapter", "visual.capture.desktop", map[string]string{"display": "primary"}, EffectReadOnly)
	snapshot := semanticSnapshot(t, registry, []ProviderSpec{provider})
	plan, err := NewToolPlanner(registry).Plan(RouteRequest{RootTaskID: "task", TurnID: "turn", Snapshot: snapshot, Needs: []CapabilityNeed{{ID: "capture", Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Required: true}}})
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := NewInvocationIssuer([]byte(strings.Repeat("p", 32)))
	if err != nil {
		t.Fatal(err)
	}
	scope := InvocationScope{RootTaskID: "task", PlanID: plan.ID, SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	grants, err := issuer.Issue(plan, scope, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewPlanExecutor(issuer, NewMemoryPlanExecutionStore())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	result, _, err := executor.Execute(grants[0], scope, plan, nil, func(PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Unknown: true, ReasonCode: "provider_transport_unknown"}
	})
	if err != nil || result.Succeeded || !result.Unknown || result.ReasonCode != "provider_transport_unknown" {
		t.Fatalf("unknown result=%#v err=%v", result, err)
	}
	completed, err := executor.Completed(scope)
	if err != nil || completed[plan.Selections[0].ID] {
		t.Fatalf("unknown execution became a completed dependency: completed=%#v err=%v", completed, err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestPlanExecutorRecordsPreparedExternalEffectAsAwaitingReceipt(t *testing.T) {
	registry := semanticRegistry(t)
	provider := semanticProvider("delivery_adapter", "artifact.deliver.current_channel", map[string]string{"format": "image"}, EffectExternalEffect)
	snapshot := semanticSnapshot(t, registry, []ProviderSpec{provider})
	plan, err := NewToolPlanner(registry).Plan(RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []CapabilityNeed{{ID: "deliver", Capability: "artifact.deliver.current_channel", Qualifiers: map[string]string{"format": "image"}, Required: true}},
		Facts: []RoutingFact{{ID: "artifact", Kind: "artifact_available", Authority: AuthorityRuntime, Attributes: map[string]string{"artifact_id": "artifact:one", "kind": "image", "mime_type": "image/png"}}},
	})
	if err != nil || len(plan.Selections) != 1 {
		t.Fatalf("plan=%#v err=%v", plan, err)
	}
	issuer, err := NewInvocationIssuer([]byte(strings.Repeat("p", 32)))
	if err != nil {
		t.Fatal(err)
	}
	scope := InvocationScope{RootTaskID: "task", PlanID: plan.ID, SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	grants, err := issuer.IssueReady(plan, scope, time.Minute, nil)
	if err != nil || len(grants) != 1 {
		t.Fatalf("grants=%#v err=%v", grants, err)
	}
	executor, err := NewPlanExecutor(issuer, NewMemoryPlanExecutionStore())
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := executor.Execute(grants[0], scope, plan, nil, func(PlannedSelection) SelectionExecutionResult {
		return SelectionExecutionResult{Result: "prepared", AwaitingReceipt: true}
	})
	if err != nil || result.Succeeded || !result.AwaitingReceipt || result.ReasonCode != "selection_awaiting_receipt" {
		t.Fatalf("awaiting result=%#v err=%v", result, err)
	}
	completed, err := executor.Completed(scope)
	if err != nil || completed[plan.Selections[0].ID] {
		t.Fatalf("prepared external effect became completed=%#v err=%v", completed, err)
	}
	if record, err := executor.Execution(scope, plan.Selections[0].ID); err != nil || record.State != PlanExecutionAwaitingReceipt {
		t.Fatalf("prepared external effect state=%#v err=%v", record, err)
	}
	if _, _, err := executor.Execute(grants[0], scope, plan, nil, func(PlannedSelection) SelectionExecutionResult { return SelectionExecutionResult{Succeeded: true} }); err == nil || err.Error() != "invocation_grant_replayed" {
		t.Fatalf("prepared effect replay err=%v", err)
	}
}

func TestPlanExecutorSettlesAwaitingReceiptAndProjectsAcceptedCompletion(t *testing.T) {
	registry := semanticRegistry(t)
	provider := semanticProvider("delivery_adapter", "artifact.deliver.current_channel", map[string]string{"format": "image"}, EffectExternalEffect)
	snapshot := semanticSnapshot(t, registry, []ProviderSpec{provider})
	plan, err := NewToolPlanner(registry).Plan(RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []CapabilityNeed{{ID: "deliver", Capability: "artifact.deliver.current_channel", Qualifiers: map[string]string{"format": "image"}, Required: true}},
	})
	if err != nil || len(plan.Selections) != 1 {
		t.Fatalf("plan=%#v err=%v", plan, err)
	}
	issuer, err := NewInvocationIssuer([]byte(strings.Repeat("p", 32)))
	if err != nil {
		t.Fatal(err)
	}
	scope := InvocationScope{RootTaskID: "task", PlanID: plan.ID, SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	routes := NewMemoryRouteStateStore()
	if _, err := routes.PublishRevision(RouteRevisionPublishRequest{Scope: scope, Plan: plan, SnapshotDigest: plan.SnapshotDigest}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	executor, err := NewPlanExecutorWithRouteState(issuer, NewMemoryPlanExecutionStore(), routes)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := issuer.IssueReady(plan, scope, time.Minute, nil)
	if err != nil || len(grants) != 1 {
		t.Fatalf("grants=%#v err=%v", grants, err)
	}
	if _, _, err := executor.Execute(grants[0], scope, plan, nil, func(PlannedSelection) SelectionExecutionResult {
		return SelectionExecutionResult{Result: "prepared", AwaitingReceipt: true}
	}); err != nil {
		t.Fatal(err)
	}
	if record, err := executor.SettleAwaitingReceipt(scope, plan.Selections[0].ID, PlanExecutionSucceeded, "receipt-digest", "channel_delivery_accepted"); err != nil || record.State != PlanExecutionSucceeded {
		t.Fatalf("accepted settlement record=%#v err=%v", record, err)
	}
	if completed, err := executor.Completed(scope); err != nil || !completed[plan.Selections[0].ID] {
		t.Fatalf("accepted settlement completion=%#v err=%v", completed, err)
	}
	if projected, err := routes.CompletedSelections(scope); err != nil || !projected[plan.Selections[0].ID] {
		t.Fatalf("accepted settlement route projection=%#v err=%v", projected, err)
	}
	if _, err := executor.SettleAwaitingReceipt(scope, plan.Selections[0].ID, PlanExecutionFailed, "other", "channel_delivery_failed"); err == nil || !strings.Contains(err.Error(), "settlement conflict") {
		t.Fatalf("conflicting settlement err=%v", err)
	}
}

func TestPlanExecutorProjectsSucceededDependencyToCompatibleRevision(t *testing.T) {
	registry := semanticRegistry(t)
	snapshot := semanticSnapshot(t, registry, []ProviderSpec{
		semanticProvider("capture_adapter", "visual.capture.desktop", map[string]string{"display": "primary"}, EffectReadOnly),
	})
	parentPlan, err := NewToolPlanner(registry).Plan(RouteRequest{RootTaskID: "root", SessionID: "session", TurnID: "turn-parent", Snapshot: snapshot, Needs: []CapabilityNeed{{ID: "capture", Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Required: true}}})
	if err != nil {
		t.Fatal(err)
	}
	parentScope := InvocationScope{RootTaskID: "root", PlanID: parentPlan.ID, SessionID: "session", TurnID: "turn-parent", PrincipalID: "principal"}
	routes := NewMemoryRouteStateStore()
	parent, err := routes.PublishRevision(RouteRevisionPublishRequest{Scope: parentScope, Plan: parentPlan, SnapshotDigest: parentPlan.SnapshotDigest}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := NewInvocationIssuer([]byte(strings.Repeat("p", 32)))
	if err != nil {
		t.Fatal(err)
	}
	grants, err := issuer.Issue(parentPlan, parentScope, time.Minute)
	if err != nil || len(grants) != 1 {
		t.Fatalf("issue grants=%#v err=%v", grants, err)
	}
	executor, err := NewPlanExecutorWithRouteState(issuer, NewMemoryPlanExecutionStore(), routes)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := executor.Execute(grants[0], parentScope, parentPlan, nil, func(PlannedSelection) SelectionExecutionResult { return SelectionExecutionResult{Succeeded: true} }); err != nil {
		t.Fatal(err)
	}
	childPlan, err := NewToolPlanner(registry).Plan(RouteRequest{RootTaskID: "root", SessionID: "session", TurnID: "turn-child", Snapshot: snapshot, Needs: []CapabilityNeed{{ID: "capture", Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Required: true}}})
	if err != nil {
		t.Fatal(err)
	}
	childScope := parentScope
	childScope.PlanID, childScope.TurnID = childPlan.ID, "turn-child"
	if _, err := routes.PublishRevision(RouteRevisionPublishRequest{Scope: childScope, Plan: childPlan, ExpectedParent: parent.Revision, SnapshotDigest: childPlan.SnapshotDigest}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	projected, err := routes.CompletedSelections(childScope)
	if err != nil || !projected[parentPlan.Selections[0].ID] {
		t.Fatalf("projected completion=%#v err=%v", projected, err)
	}
}

func TestPlanExecutionStateFromResultClearsSuccessOnNonSuccess(t *testing.T) {
	state, result := PlanExecutionStateFromResult(SelectionExecutionResult{Succeeded: true, Unknown: true, Result: "maybe"})
	if state != PlanExecutionUnknown || result.Succeeded {
		t.Fatalf("unknown state=%q result=%#v", state, result)
	}
	state, result = PlanExecutionStateFromResult(SelectionExecutionResult{Succeeded: true, AwaitingReceipt: true})
	if state != PlanExecutionAwaitingReceipt || result.Succeeded {
		t.Fatalf("awaiting state=%q result=%#v", state, result)
	}
	state, result = PlanExecutionStateFromResult(SelectionExecutionResult{})
	if state != PlanExecutionFailed || result.Succeeded {
		t.Fatalf("failed state=%q result=%#v", state, result)
	}
	state, result = PlanExecutionStateFromResult(SelectionExecutionResult{Succeeded: true, Result: "ok"})
	if state != PlanExecutionSucceeded || !result.Succeeded {
		t.Fatalf("success state=%q result=%#v", state, result)
	}
}

func TestArgumentRejectionWithoutEffectLeavesRealOutcomesAlone(t *testing.T) {
	if !ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] trusted_shell_arguments_rejected: command is empty"}) {
		t.Fatal("an argument refusal before any effect must stay retractable")
	}
	if !ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] canonical_file_write_arguments_invalid"}) {
		t.Fatal("a canonical argument refusal must stay retractable")
	}
	if !ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] artifact_dependency_missing: no produced artifact is waiting for delivery; produce or acquire the artifact first"}) {
		t.Fatal("a delivery whose produced artifact is missing was refused before any send and must stay retractable")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] trusted_office_write_failed: disk full"}) {
		t.Fatal("a write that failed after it started is an outcome")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Succeeded: true, Result: "arguments_rejected was only mentioned"}) {
		t.Fatal("a successful result is not an unexecuted refusal")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Unknown: true, Result: "[system rejected] canonical_shell_arguments_invalid"}) {
		t.Fatal("an unknown outcome may already have an effect")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{AwaitingReceipt: true, Result: "[system rejected] canonical_message_send_arguments_invalid"}) {
		t.Fatal("a prepared delivery is not an unexecuted refusal")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Paused: true, Result: "[system rejected] trusted_shell_arguments_rejected"}) {
		t.Fatal("a pause is not an argument refusal")
	}
	long := "[system rejected] trusted_file_write_failed: " + strings.Repeat("x", 300) + " arguments_rejected"
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: long}) {
		t.Fatal("a mention after the failure body is not an unexecuted refusal")
	}
	quoted := "[system rejected] trusted_file_write_failed: arguments_rejected was in the file"
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: quoted}) {
		t.Fatal("quoting the refusal code inside a write failure must stay an outcome")
	}
	if !ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] trusted_shell_arguments_rejected."}) {
		t.Fatal("a period glued to the refusal code must stay retractable")
	}
	if !ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] mis_action_outside_managed_surface", Unexecuted: true}) {
		t.Fatal("a refusal flagged before any effect must stay retractable")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Succeeded: true, Unexecuted: true, Result: "[system rejected] mis_action_outside_managed_surface"}) {
		t.Fatal("a successful result must not be retracted")
	}
	if ArgumentRejectionWithoutEffect(SelectionExecutionResult{Result: "[system rejected] trusted_file_write_failed."}) {
		t.Fatal("punctuation on a write failure must stay an outcome")
	}
}

func TestReplayedSelectionResultPrefersExecutionRowOverText(t *testing.T) {
	store := NewMemoryPlanExecutionStore()
	scope := InvocationScope{RootTaskID: "root", PlanID: "plan", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
	if _, acquired, err := store.Acquire(PlanExecutionRecord{Scope: scope, SelectionID: "sel", StartedAt: time.Now().UTC()}); err != nil || !acquired {
		t.Fatalf("acquire=%v err=%v", acquired, err)
	}
	if _, err := store.Complete(scope, "sel", PlanExecutionAwaitingReceipt, "digest", "awaiting", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	got := ReplayedSelectionResult(store, scope, "sel", "delivery accepted for dispatch")
	if got.Succeeded || !got.AwaitingReceipt {
		t.Fatalf("pending replay=%#v", got)
	}
	fallback := RecordedSelectionResultFallback("[system unknown] lost")
	if fallback.Succeeded || !fallback.Unknown {
		t.Fatalf("unknown fallback=%#v", fallback)
	}
	if RecordedSelectionResultFallback("Error: provider refused").Succeeded {
		t.Fatal("error prefix must not replay as success")
	}
	if !RecordedSelectionResultFallback("lookup result").Succeeded {
		t.Fatal("plain text fallback must stay success")
	}
	if _, ok := SelectionResultFromExecution(PlanExecutionRunning, "x", ""); ok {
		t.Fatal("running must not invent a replay verdict")
	}
}

// A paused selection ran nothing: the executor must leave its record Running
// so the same selection can be re-issued after the interaction settles. Any
// terminal write here would make re-issue replay the pause as a failure.
func TestPlanExecutorPausedResultLeavesSelectionRunning(t *testing.T) {
	execStore := NewMemoryPlanExecutionStore()
	issuer, err := NewInvocationIssuer([]byte(strings.Repeat("p", 32)))
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewPlanExecutor(issuer, execStore)
	if err != nil {
		t.Fatal(err)
	}
	scope := InvocationScope{RootTaskID: "task", PlanID: "plan", SessionID: "session", TurnID: "turn", PrincipalID: "user"}
	selection := PlannedSelection{ID: "selection:paused", AdapterName: "dynamic_mcp", Provider: ProviderBinding{Kind: "mcp", ProviderID: "srv", ImplementationID: "write_thing"}}
	if _, acquired, err := execStore.Acquire(PlanExecutionRecord{Scope: scope, SelectionID: selection.ID}); err != nil || !acquired {
		t.Fatalf("acquire=%v err=%v", acquired, err)
	}
	calls := 0
	result, _, err := executor.ExecuteAdmitted(selection, scope, ToolPlan{}, func(PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Result: "__ASK_USER__{}", Paused: true, ReasonCode: "mcp_server_write_awaiting_confirmation"}
	})
	if err != nil || !result.Paused || calls != 1 {
		t.Fatalf("paused result=%#v calls=%d err=%v", result, calls, err)
	}
	record, err := execStore.Execution(scope, selection.ID)
	if err != nil || record.State != PlanExecutionRunning {
		t.Fatalf("paused selection settled: record=%#v err=%v", record, err)
	}
	if _, _, err := executor.ExecuteAdmitted(selection, scope, ToolPlan{}, func(PlannedSelection) SelectionExecutionResult {
		calls++
		return SelectionExecutionResult{Result: "done", Succeeded: true}
	}); err != nil || calls != 2 {
		t.Fatalf("reissue calls=%d err=%v", calls, err)
	}
	// The record is still Running: ExecuteAdmitted only admits and invokes —
	// the coordinated caller writes the terminal state. What matters here is
	// that the pause never produced a replayable terminal record.
	record, err = execStore.Execution(scope, selection.ID)
	if err != nil || record.State != PlanExecutionRunning {
		t.Fatalf("admitted record=%#v err=%v", record, err)
	}
}
