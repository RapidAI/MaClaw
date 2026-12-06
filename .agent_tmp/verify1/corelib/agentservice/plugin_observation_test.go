package agentservice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type pluginCallerStub struct {
	calls  int
	result PluginCallResult
	err    error
}

func (s *pluginCallerStub) CallPluginTool(context.Context, string, string, map[string]interface{}) (PluginCallResult, error) {
	s.calls++
	if s.err != nil {
		return PluginCallResult{}, s.err
	}
	return s.result, nil
}

func TestPluginObservationIgnoresReviewedMCPDeferral(t *testing.T) {
	observed := coretool.PlannedSelection{
		Provider: coretool.ProviderBinding{Kind: "plugin", ProviderID: "hello", ImplementationID: "work_log_update"},
		FitProof: coretool.FitProof{MatchedCapability: "x:plugin:hello:echo"},
	}
	if !synchronousDynamicEffectObservation(observed) {
		t.Fatal("an x:plugin address must be observed from its own response")
	}
	other := observed
	other.FitProof.MatchedCapability = "record.update.worklog"
	if synchronousDynamicEffectObservation(other) {
		t.Fatal("a plugin selection outside x:plugin must not take synchronous observation")
	}
	if completedDynamicToolResultFailure(observed, "Error: boom") {
		t.Fatal("a plugin body must not be classified as an MCP tools/call failure")
	}
}

func TestUnifiedCoordinatorReturnsInstalledPluginObservation(t *testing.T) {
	caller := &pluginCallerStub{result: PluginCallResult{OK: true, Text: "echo"}}
	surface, coordinator, plan, scope, principal, name, _ := newInstalledPluginObservationSurface(t, emptyPluginSchema(), caller)
	if name != "plugin__hello__echo" {
		t.Fatalf("rendered name=%q", name)
	}
	result, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-echo")
	if !handled || !result.Succeeded || result.AwaitingReceipt || result.Unknown || result.Result != "echo" || result.ReasonCode != dynamicEffectObservedReason || caller.calls != 1 {
		t.Fatalf("observed result=%#v handled=%v calls=%d", result, handled, caller.calls)
	}
	selectionID := plan.Selections[0].ID
	if record, err := coordinator.Executions.Execution(scope, selectionID); err != nil || record.State != coretool.PlanExecutionSucceeded || record.ReasonCode != dynamicEffectObservedReason {
		t.Fatalf("execution=%#v err=%v", record, err)
	}
	operationID := dynamicOperationKey(principal.TenantID, principal.UserID, scope.RootTaskID, "semantic:plugin:need", plan.Selections[0].Provider.StableID(), dynamicOperationDigest(map[string]interface{}{}))
	operation, err := coordinator.ExternalEffectOperation(operationID)
	if err != nil || operation.State != coretool.SemanticExternalEffectSucceeded || operation.ReceiptDigest != coretool.SchemaDigest([]byte("echo")) {
		t.Fatalf("operation=%#v err=%v", operation, err)
	}
	if completed, err := coordinator.Routes.CompletedSelections(scope); err != nil || !completed[selectionID] {
		t.Fatalf("route completion=%#v err=%v", completed, err)
	}
	replay, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-echo")
	if !handled || !replay.Succeeded || replay.Result != "echo" || caller.calls != 1 {
		t.Fatalf("replay=%#v handled=%v calls=%d", replay, handled, caller.calls)
	}
}

func TestUnifiedCoordinatorRecordsInstalledPluginToolFailure(t *testing.T) {
	caller := &pluginCallerStub{result: PluginCallResult{OK: false, Error: "boom"}}
	surface, coordinator, plan, scope, principal, name, _ := newInstalledPluginObservationSurface(t, emptyPluginSchema(), caller)
	result, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-failed")
	if !handled || result.Succeeded || result.AwaitingReceipt || result.Unknown || result.ReasonCode != pluginToolErrorReason || !strings.Contains(result.Result, "boom") || caller.calls != 1 {
		t.Fatalf("tool failure=%#v handled=%v calls=%d", result, handled, caller.calls)
	}
	selectionID := plan.Selections[0].ID
	if record, err := coordinator.Executions.Execution(scope, selectionID); err != nil || record.State != coretool.PlanExecutionFailed || record.ReasonCode != pluginToolErrorReason {
		t.Fatalf("execution=%#v err=%v", record, err)
	}
	operationID := dynamicOperationKey(principal.TenantID, principal.UserID, scope.RootTaskID, "semantic:plugin:need", plan.Selections[0].Provider.StableID(), dynamicOperationDigest(map[string]interface{}{}))
	operation, err := coordinator.ExternalEffectOperation(operationID)
	if err != nil || operation.State != coretool.SemanticExternalEffectFailed || operation.ReceiptDigest != "" {
		t.Fatalf("operation=%#v err=%v", operation, err)
	}
	if completed, err := coordinator.Routes.CompletedSelections(scope); err != nil || completed[selectionID] {
		t.Fatalf("route completion=%#v err=%v", completed, err)
	}
	replay, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-failed")
	if !handled || replay.Succeeded || replay.AwaitingReceipt || replay.Unknown || !strings.Contains(replay.Result, "boom") || caller.calls != 1 {
		t.Fatalf("replay=%#v handled=%v calls=%d", replay, handled, caller.calls)
	}
}

func TestUnifiedCoordinatorKeepsLostPluginTransportUnknown(t *testing.T) {
	caller := &pluginCallerStub{err: context.DeadlineExceeded}
	surface, coordinator, plan, scope, principal, name, _ := newInstalledPluginObservationSurface(t, emptyPluginSchema(), caller)
	result, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-lost")
	if !handled || result.Succeeded || result.AwaitingReceipt || !result.Unknown || result.ReasonCode == pluginToolErrorReason || caller.calls != 1 {
		t.Fatalf("lost transport=%#v handled=%v calls=%d", result, handled, caller.calls)
	}
	selectionID := plan.Selections[0].ID
	if record, err := coordinator.Executions.Execution(scope, selectionID); err != nil || record.State != coretool.PlanExecutionUnknown {
		t.Fatalf("execution=%#v err=%v", record, err)
	}
	if completed, err := coordinator.Routes.CompletedSelections(scope); err != nil || completed[selectionID] {
		t.Fatalf("route completion=%#v err=%v", completed, err)
	}
}

func TestPluginSchemaRejectionDoesNotCallTheSidecar(t *testing.T) {
	caller := &pluginCallerStub{result: PluginCallResult{OK: true, Text: "echo"}}
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"text": map[string]interface{}{"type": "string"},
		},
		"required": []interface{}{"text"},
	}
	surface, _, _, _, principal, name, _ := newInstalledPluginObservationSurface(t, schema, caller)
	result, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{}`, "call-invalid")
	if !handled || result.Succeeded || result.ReasonCode != "parameter_schema_invalid" || caller.calls != 0 {
		t.Fatalf("schema rejection=%#v handled=%v calls=%d", result, handled, caller.calls)
	}
}

// A parameter rejection never executed the provider, so it must not spend the
// selection's one-shot attempt: a corrected retry on the same rendered surface
// succeeds. The 2026-12-03 online-help turns lost the whole knowledge read to
// one stray argument because the rejection retired the grant.
func TestPluginSchemaRejectionKeepsTheGrantRetryable(t *testing.T) {
	caller := &pluginCallerStub{result: PluginCallResult{OK: true, Text: "echo"}}
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"text": map[string]interface{}{"type": "string"},
		},
		"required":             []interface{}{"text"},
		"additionalProperties": false,
	}
	surface, coordinator, plan, scope, principal, name, _ := newInstalledPluginObservationSurface(t, schema, caller)
	bad, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{"text":"hi","extra":1}`, "call-bad")
	if !handled || bad.Succeeded || bad.ReasonCode != "parameter_schema_invalid" || caller.calls != 0 {
		t.Fatalf("bad call=%#v handled=%v calls=%d", bad, handled, caller.calls)
	}
	if record, err := coordinator.Executions.Execution(scope, plan.Selections[0].ID); err == nil && record.State == coretool.PlanExecutionFailed {
		t.Fatalf("a canonical rejection must not write a failed execution record: %#v", record)
	}
	good, handled := surface.Execute(context.Background(), principal, nil, nil, name, `{"text":"hello"}`, "call-good")
	if !handled || !good.Succeeded || good.Result != "echo" || caller.calls != 1 {
		t.Fatalf("corrected retry=%#v handled=%v calls=%d", good, handled, caller.calls)
	}
}

func TestPluginWrongIdentityIsBindingStale(t *testing.T) {
	caller := &pluginCallerStub{result: PluginCallResult{OK: true, Text: "echo"}}
	surface, _, plan, scope, principal, _, catalog := newInstalledPluginObservationSurface(t, emptyPluginSchema(), caller)
	selection := plan.Selections[0]
	selection.Provider.ProviderID = "other"
	result := catalog.ExecuteSelectionWithEffects(context.Background(), scope, principal, nil, nil, surface.routing.EffectCoordinator, selection, `{}`)
	if result.Succeeded || result.Unknown || result.AwaitingReceipt || result.ReasonCode != "dynamic_binding_stale" || caller.calls != 0 {
		t.Fatalf("stale binding=%#v calls=%d", result, caller.calls)
	}
}

func TestContractLessPluginEntryIsNotAProvider(t *testing.T) {
	catalog, err := BuildDynamicSemanticCatalog(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caller := &pluginCallerStub{result: PluginCallResult{OK: true, Text: "echo"}}
	if err := catalog.AttachPluginDynamicProviders([]PluginToolEntry{{
		PluginID: "hello", ToolName: "echo", InputSchema: emptyPluginSchema(),
	}}, caller); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Providers) != 0 {
		t.Fatalf("contract-less entry became a provider: %#v", catalog.Providers)
	}
}

func TestPublishAutoPluginCapabilityMatchesVocabulary(t *testing.T) {
	registry := dynamicSemanticRegistry(t)
	publisher := &DynamicCapabilityContractPublisher{registry: registry}
	contract, err := NewPluginToolContract("hello", "echo")
	if err != nil {
		t.Fatal(err)
	}
	capID, err := publisher.publishAutoPluginToolCapability("hello", "echo", &contract)
	if err != nil {
		t.Fatal(err)
	}
	if capID != AutoPluginCapabilityIDForBinding("hello", "echo") {
		t.Fatalf("capability=%q", capID)
	}
	wantSummary := "Installed plugin tool echo from hello."
	assertPluginCapability(t, registry, capID, wantSummary)
	if err := EnsureExternalCapabilityVocabulary(registry, []coretool.CapabilityID{capID}); err != nil {
		t.Fatal(err)
	}
	assertPluginCapability(t, registry, capID, wantSummary)

	fresh := dynamicSemanticRegistry(t)
	if err := EnsureExternalCapabilityVocabulary(fresh, []coretool.CapabilityID{capID}); err != nil {
		t.Fatal(err)
	}
	assertPluginCapability(t, fresh, capID, wantSummary)
	again, err := (&DynamicCapabilityContractPublisher{registry: fresh}).publishAutoPluginToolCapability("hello", "echo", &contract)
	if err != nil || again != capID {
		t.Fatalf("republish id=%q err=%v", again, err)
	}
	assertPluginCapability(t, fresh, capID, wantSummary)

	wide, err := NewPluginToolContract("hello", "read")
	if err != nil {
		t.Fatal(err)
	}
	wide.Effects = []coretool.EffectClass{coretool.EffectReadOnly}
	if _, err := publisher.publishAutoPluginToolCapability("hello", "read", &wide); err == nil {
		t.Fatal("a read_only plugin contract must exceed the plugin ceiling")
	}
}

func assertPluginCapability(t *testing.T, registry *coretool.CapabilityRegistry, id coretool.CapabilityID, summary string) {
	t.Helper()
	desc, ok := registry.Lookup(id)
	if !ok || desc.Summary != summary || len(desc.Effects) != 1 || desc.Effects[0] != coretool.EffectExternalEffect {
		t.Fatalf("descriptor=%#v ok=%v", desc, ok)
	}
}

func emptyPluginSchema() map[string]interface{} {
	return map[string]interface{}{"type": "object", "properties": map[string]interface{}{}, "additionalProperties": false}
}

func newInstalledPluginObservationSurface(t *testing.T, schema map[string]interface{}, caller PluginToolCaller) (*coreDynamicSemanticSurface, *coretool.SQLiteSemanticExecutionCoordinator, coretool.ToolPlan, coretool.InvocationScope, Principal, string, DynamicSemanticCatalog) {
	t.Helper()
	capability := AutoPluginCapabilityIDForBinding("hello", "echo")
	registry := dynamicSemanticRegistry(t)
	if err := registry.RegisterExternalCapability("plugin", coretool.CapabilityDescriptor{
		ID: capability, Version: "v1", Owner: "vendor", Summary: "Installed plugin tool echo from hello.",
		Effects: []coretool.EffectClass{coretool.EffectExternalEffect},
	}); err != nil {
		t.Fatal(err)
	}
	coordinator, err := coretool.NewSQLiteSemanticExecutionCoordinator(filepath.Join(t.TempDir(), "semantic-execution.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	issuer, err := coretool.NewInvocationIssuerWithStore(make([]byte, 32), coordinator.Grants)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := NewPluginToolContract("hello", "echo")
	if err != nil {
		t.Fatal(err)
	}
	entry := PluginToolEntry{PluginID: "hello", ToolName: "echo", InputSchema: schema, Contract: contract}
	catalog, err := BuildDynamicSemanticCatalog(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := catalog.AttachPluginDynamicProviders([]PluginToolEntry{entry}, caller); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Providers) != 1 {
		t.Fatalf("providers=%d", len(catalog.Providers))
	}
	snapshot, err := coretool.NewToolCatalog(registry).Publish(catalog.Providers, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	scope := coretool.InvocationScope{RootTaskID: "root-plugin", SessionID: "session-plugin", TurnID: "turn-plugin"}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: scope.RootTaskID, SessionID: scope.SessionID, TurnID: scope.TurnID, Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "need", Capability: capability, Required: true}},
	})
	if err != nil || len(plan.Selections) != 1 || plan.Selections[0].FitProof.MatchedCapability != capability {
		t.Fatalf("plan=%#v err=%v", plan, err)
	}
	scope.PlanID = plan.ID
	principal := Principal{TenantID: "tenant", UserID: "user"}
	scope.PrincipalID = memoryOwnerIDForPrincipal(principal)
	routing := DynamicSemanticRouting{
		Registry: registry, Issuer: issuer, ExecutionStore: coordinator.Executions, RouteState: coordinator.Routes, HostCalls: coordinator.HostCalls,
		Coordinator: coordinator, GrantTTL: time.Minute, EffectCoordinator: LedgerDynamicExternalEffectCoordinator{SemanticCoordinator: coordinator},
	}
	surface, err := newCoreDynamicSemanticSurface(routing, catalog, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := surface.Definitions()
	if err != nil || len(defs) != 1 {
		t.Fatalf("definitions=%#v err=%v", defs, err)
	}
	name := defs[0]["function"].(map[string]interface{})["name"].(string)
	return surface, coordinator, plan, scope, principal, name, catalog
}
