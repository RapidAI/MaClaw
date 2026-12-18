package guiapp

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func semanticTestClassifier(t *testing.T) *intent.UnifiedIntentClassifier {
	t.Helper()
	return intent.New(intent.Config{LLMFunc: func(_, _ string) (string, error) {
		return `{"top":[{"skill":"screenshot","score":0.98}]}`, nil
	}})
}

func semanticClassifierForLabel(t *testing.T, label intent.IntentLabel) *intent.UnifiedIntentClassifier {
	t.Helper()
	return intent.New(intent.Config{LLMFunc: func(_, _ string) (string, error) {
		return `{"top":[{"skill":"` + string(label) + `","score":0.98}]}`, nil
	}})
}

// nonBaselineSelections 过滤掉受管回合固有的 baseline 工作区 selection
// （need:zz-baseline: 前缀，见 corelib/agentservice ExpandBaselineWorkspaceNeeds）。
func nonBaselineSelections(plan tool.ToolPlan) []tool.PlannedSelection {
	var out []tool.PlannedSelection
	for _, s := range plan.Selections {
		if !strings.Contains(string(s.NeedID), "zz-baseline:") {
			out = append(out, s)
		}
	}
	return out
}

// semanticBaselineGrantNames 返回 baseline 工作区 selection 渲染出的工具名。
// baseline 是受管面固有组成，断言"表面恰为某集合"前需将其排除。
func semanticBaselineGrantNames(surface *semanticCallSurface) map[string]bool {
	names := map[string]bool{}
	if surface == nil {
		return names
	}
	for name, grant := range surface.grants {
		selection, ok := tool.PlanSelectionByID(surface.plan, grant.SelectionID)
		if !ok {
			continue
		}
		if strings.Contains(string(selection.NeedID), "zz-baseline:") {
			names[name] = true
		}
	}
	return names
}

func TestIMSemanticNeedResolverIgnoresLegacyToolNames(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelCurrentTime, Confidence: .98,
		// This legacy field is intentionally hostile. It must not select a
		// provider or change the governed need.
		ToolNames: []string{"send_secrets", "call_mcp_tool"},
	})
	if err != nil || !managed || len(needs) != 1 {
		t.Fatalf("needs=%#v managed=%v err=%v", needs, managed, err)
	}
	if needs[0].Capability != "information.current_time" || strings.Contains(needs[0].ID, "mcp") {
		t.Fatalf("legacy tool names influenced semantic need: %#v", needs[0])
	}
}

func TestIMSemanticWebNeedResolverIgnoresLegacyToolNames(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelLiveData, Confidence: .98,
		ToolNames: []string{"call_mcp_tool", "send_to_im", "reference_lookup"},
	})
	// The declared search family is one required invocation plus the archetype
	// ceiling (4 optional siblings). Companions — including live_data's page
	// fetch — stay out of the first wave and are petitionable from the
	// directory (agentservice TestLiveDataBundlePlansPageFetch, design
	// 2026-11-05: bundled companions hard-exited delivered office turns).
	if err != nil || !managed || countCapabilityNeeds(needs, "information.search.web") != 5 || countCapabilityNeeds(needs, tool.CapabilityInformationFetchWeb) != 0 {
		t.Fatalf("needs=%#v managed=%v err=%v", needs, managed, err)
	}
	if needs[0].Capability != "information.search.web" || needs[0].Qualifiers["freshness"] != "current" || strings.Contains(needs[0].ID, "mcp") {
		t.Fatalf("legacy tool names influenced semantic web need: %#v", needs[0])
	}
}

func TestIMSemanticWebProviderUsesOneCanonicalSchemaForRenderAndExecution(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天气", "desktop", "root-web-schema", "turn-web-schema",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98},
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	// The retrieval bundle also offers web_fetch on this face; locate the
	// search def by its stable grant name rather than by position.
	searchName := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	if searchName == "" {
		t.Fatalf("search grant missing: defs=%#v", defs)
	}
	var definition map[string]interface{}
	for _, def := range defs {
		if extractToolName(def) == searchName {
			definition = def["function"].(map[string]interface{})
		}
	}
	if definition == nil {
		t.Fatalf("search def missing for grant %q: defs=%#v", searchName, defs)
	}
	parameters := definition["parameters"].(map[string]interface{})
	properties := parameters["properties"].(map[string]interface{})
	if _, ok := properties["query"].(map[string]interface{}); !ok || len(properties) != 1 {
		t.Fatalf("rendered query schema type=%T, schema=%#v", properties["query"], parameters)
	}
	if _, exists := properties["max_results"]; exists {
		t.Fatalf("host search schema still exposes max_results: %#v", properties)
	}
	grant := surface.grants[searchName]
	selection, ok := semanticSelectionByID(surface.plan, grant.SelectionID)
	if !ok {
		t.Fatalf("selection not found for grant=%+v", grant)
	}
	if selection.AdapterName != semanticTrustedWebSearchAdapter {
		t.Fatalf("selection=%+v, want host search adapter", selection)
	}
	callback := &sharedAgentLoopCallbacks{semanticSurface: surface}
	if _, err := callback.semanticCanonicalArguments(selection, `{"query":"北京天气","max_results":5}`); err == nil || !strings.Contains(err.Error(), "parameter_unknown_field") && !strings.Contains(err.Error(), "parameter_reserved_field") {
		t.Fatalf("max_results must be rejected err=%v", err)
	}
	request, err := callback.semanticCanonicalArguments(selection, `{"query":"北京天气"}`)
	if err != nil || !strings.Contains(string(request.CanonicalJSON), `"query":"北京天气"`) {
		t.Fatalf("canonical request=%+v err=%v", request, err)
	}
}

func TestSemanticPlanningCancellationFailsClosedWithoutLegacyFallback(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	ctx := NewLoopContext("cancelled-semantic-route", 3, nil)
	ctx.Cancel()
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(ctx, "user-1", "北京天气", "desktop")
	if !handled || surface != nil || err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("cancelled semantic route handled=%v surface=%#v err=%v", handled, surface, err)
	}
}

func TestSemanticPlanContextCancellationIsHandledBeforeCatalogPublication(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		ctx, "user-1", "北京天气", "desktop", "root-cancelled", "turn-cancelled",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98}, nil,
	)
	if !handled || prepared != nil || err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("cancelled semantic plan prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticCallSurfaceCancellationNeverMaterializesAGrant(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndIdentityAndClassificationAndAttachments(
		ctx, "user-1", "北京天气", "desktop", "root-cancelled-surface", "turn-cancelled-surface",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98}, nil,
	)
	if !handled || surface != nil || len(defs) != 0 || err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("cancelled surface defs=%#v surface=%#v handled=%v err=%v", defs, surface, handled, err)
	}
}

func TestSemanticHostCallConnectionIDIsSurfacePrivate(t *testing.T) {
	cb := &sharedAgentLoopCallbacks{
		semanticSurface: &semanticCallSurface{hostConnectionID: "agent-loop-surface:opaque"},
		loopCtx:         &LoopContext{ID: "public-loop", Runtime: RuntimeContext{RequestID: "public-request"}},
		checkpointRunID: "public-checkpoint",
	}
	if got := cb.semanticHostConnectionID(); got != "agent-loop-surface:opaque" {
		t.Fatalf("connection ID = %q, want surface-private ID", got)
	}

	// A malformed/uninitialized surface must fail closed instead of reviving
	// the former RequestID/LoopID/checkpoint fallbacks as journal authority.
	cb.semanticSurface = &semanticCallSurface{}
	if got := cb.semanticHostConnectionID(); got != "" {
		t.Fatalf("uninitialized surface derived connection ID %q from runtime state", got)
	}
}

func TestSemanticReplanCancellationNeverPublishesChildRevision(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	defs, parent, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天气", "desktop", "root-replan-cancelled", "turn-replan-cancelled",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98},
	)
	if err != nil || !handled || parent == nil || len(defs) < 1 {
		t.Fatalf("parent defs=%#v handled=%v surface=%#v err=%v", defs, handled, parent, err)
	}
	prior, err := parent.routeState.CurrentRevision(parent.scope)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	child, childDefs, err := h.replanSemanticCallSurfaceWithContext(ctx, parent, "dynamic_binding_stale")
	if child != nil || len(childDefs) != 0 || err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("cancelled replan child=%#v defs=%#v err=%v", child, childDefs, err)
	}
	current, err := parent.routeState.CurrentRevision(parent.scope)
	if err != nil || current != prior {
		t.Fatalf("cancelled replan changed route current=%+v prior=%+v err=%v", current, prior, err)
	}
}

func TestSemanticReplanSubsetRejectsWidenedAuthority(t *testing.T) {
	parent := tool.ToolPlan{RootTaskID: "root", Selections: []tool.PlannedSelection{{
		ID: "parent", NeedID: "need", Phase: tool.PlanPhaseExecution,
		ParameterAuthorization: tool.ParameterAuthorization{Digest: "params", CanonicalizerVer: "v1"},
		FitProof:               tool.FitProof{MatchedCapability: "information.search.web", QualifierBindings: map[string]string{"freshness": "current"}},
		Effects:                []tool.EffectClass{tool.EffectReadOnly},
	}}}
	child := parent
	child.Selections = append([]tool.PlannedSelection(nil), parent.Selections...)
	child.Selections[0].Effects = []tool.EffectClass{tool.EffectExternalEffect}
	if err := validateSemanticReplanSubset(parent, child); err == nil || !strings.Contains(err.Error(), "expands authority") {
		t.Fatalf("effect-widened child was accepted: %v", err)
	}
	child = parent
	child.Selections = append([]tool.PlannedSelection(nil), parent.Selections...)
	child.Selections[0].ParameterAuthorization.Digest = "wider-params"
	if err := validateSemanticReplanSubset(parent, child); err == nil || !strings.Contains(err.Error(), "expands authority") {
		t.Fatalf("parameter-widened child was accepted: %v", err)
	}
	child = parent
	child.Selections = append(append([]tool.PlannedSelection(nil), parent.Selections...), tool.PlannedSelection{ID: "extra", NeedID: "extra"})
	if err := validateSemanticReplanSubset(parent, child); err == nil || !strings.Contains(err.Error(), "expands authority") {
		t.Fatalf("extra-selection child was accepted: %v", err)
	}
}

func TestSemanticReplanAttemptExhausted(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, _, err := h.replanSemanticCallSurface(&semanticCallSurface{
		replan:     &semanticReplanInput{Attempts: 1, UserID: "user", Channel: "desktop", RootTaskID: "root"},
		routeState: tool.NewMemoryRouteStateStore(),
		issuer:     &tool.InvocationIssuer{},
		executor:   &tool.PlanExecutor{},
		registry:   newIMSemanticCapabilityRegistry(),
	}, "dynamic_binding_stale")
	if err == nil || !strings.Contains(err.Error(), "semantic replan attempt exhausted") {
		t.Fatalf("second child revision must fail closed: %v", err)
	}
}

func TestSemanticReplanBindingReplacementCannotAddParameterAuthority(t *testing.T) {
	parent := tool.ToolPlan{RootTaskID: "root", Selections: []tool.PlannedSelection{{
		ID: "parent", NeedID: "need", Phase: tool.PlanPhaseExecution,
		Provider:               tool.ProviderBinding{Kind: "mcp", ProviderID: "server-a", ImplementationID: "lookup", SchemaDigest: "old"},
		ParameterAuthorization: tool.ParameterAuthorization{Digest: "old-params", CanonicalizerVer: "semantic-parameters-v1", AllowedFields: []string{"query"}},
		FitProof:               tool.FitProof{MatchedCapability: "information.search.web", QualifierBindings: map[string]string{"freshness": "current"}},
		Effects:                []tool.EffectClass{tool.EffectReadOnly},
	}}}
	child := parent
	child.Selections = append([]tool.PlannedSelection(nil), parent.Selections...)
	child.Selections[0].Provider = tool.ProviderBinding{Kind: "builtin", ProviderID: "host", ImplementationID: "fallback", SchemaDigest: "new"}
	child.Selections[0].ParameterAuthorization = tool.ParameterAuthorization{Digest: "new-params", CanonicalizerVer: "semantic-parameters-v1", AllowedFields: []string{"query", "untrusted_target"}}
	if semanticReplanIsBindingOnlyReplacement(parent, child) {
		t.Fatal("binding replacement expanded model parameter authority")
	}
	child.Selections[0].ParameterAuthorization = tool.ParameterAuthorization{Digest: "new-params", CanonicalizerVer: "semantic-parameters-v1", AllowedFields: []string{"query"}}
	if !semanticReplanIsBindingOnlyReplacement(parent, child) {
		t.Fatal("binding replacement with a parameter subset was rejected")
	}
}

func TestSemanticReceiptIntakeLetsDynamicMCPReachItsCoordinator(t *testing.T) {
	mcp := tool.PlannedSelection{
		ID:          "selection:mcp",
		Provider:    tool.ProviderBinding{Kind: "mcp", ProviderID: "tengyun", ImplementationID: "query_worklog"},
		AdapterName: "dynamic_mcp_query",
		Effects:     []tool.EffectClass{tool.EffectExternalEffect},
	}
	skill := tool.PlannedSelection{
		ID:          "selection:skill",
		Provider:    tool.ProviderBinding{Kind: "skill", ProviderID: "acme", ImplementationID: "report"},
		AdapterName: "dynamic_skill_report",
		Effects:     []tool.EffectClass{tool.EffectExternalEffect},
	}
	builtin := tool.PlannedSelection{
		ID:          "selection:builtin",
		Provider:    tool.ProviderBinding{Kind: "builtin", ProviderID: "host", ImplementationID: "untracked"},
		AdapterName: "untracked_external_adapter",
		Effects:     []tool.EffectClass{tool.EffectExternalEffect},
	}
	callback := &sharedAgentLoopCallbacks{
		semanticSurface: &semanticCallSurface{
			plan: tool.ToolPlan{Selections: []tool.PlannedSelection{mcp, skill, builtin}},
			grants: map[string]tool.InvocationGrant{
				"invoke_mcp":     {SelectionID: mcp.ID, Token: "invoke_mcp"},
				"invoke_skill":   {SelectionID: skill.ID, Token: "invoke_skill"},
				"invoke_builtin": {SelectionID: builtin.ID, Token: "invoke_builtin"},
			},
		},
	}
	// The legacy dispatcher still has no receipt for these selections. Intake
	// must not use that fact to drop a dynamic call before its coordinator.
	if !semanticReceiptBoundaryMissing(mcp) || !semanticReceiptBoundaryMissing(skill) {
		t.Fatal("dynamic external selections must stay closed on the legacy dispatcher")
	}
	if got := callback.semanticReceiptIntakeRejection("invoke_mcp"); got != "" {
		t.Fatalf("MCP intake = %q", got)
	}
	if got := callback.semanticReceiptIntakeRejection("invoke_skill"); got != "" {
		t.Fatalf("skill intake = %q", got)
	}
	if got := callback.semanticReceiptIntakeRejection("invoke_builtin"); got != "[system rejected] external_effect_receipt_boundary_missing" {
		t.Fatalf("builtin intake = %q", got)
	}
}

func TestSemanticExternalEffectWithoutReceiptBoundaryFailsBeforeLegacyDispatch(t *testing.T) {
	called := false
	selection := tool.PlannedSelection{
		ID: "selection:untracked-external",
		Provider: tool.ProviderBinding{
			Kind: "builtin", ProviderID: "host", ImplementationID: "untracked-external",
		},
		AdapterName: "untracked_external_adapter",
		Effects:     []tool.EffectClass{tool.EffectExternalEffect},
	}
	callback := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{registry: NewToolRegistry()},
		semanticSurface: &semanticCallSurface{
			parameterSchemas: map[string]map[string]interface{}{
				selection.AdapterName: {"type": "object", "properties": map[string]interface{}{}, "additionalProperties": false},
			},
		},
	}
	if err := callback.handler.registry.Register(RegisteredTool{
		Name: selection.AdapterName, Status: RegToolAvailable,
		Handler: func(map[string]interface{}) string {
			called = true
			return "legacy handler executed"
		},
	}); err != nil {
		t.Fatal(err)
	}
	result := callback.executeBoundSemanticSelectionCanonical(selection, tool.CanonicalRequest{CanonicalJSON: []byte(`{}`), Values: map[string]interface{}{}})
	if result.Succeeded || result.AwaitingReceipt || result.Unknown || result.ReasonCode != "external_effect_receipt_boundary_missing" {
		t.Fatalf("result=%+v", result)
	}
	if called {
		t.Fatal("untracked external selection reached legacy adapter")
	}
}

func TestIMSemanticNeedResolverGenericNonCodingIsUnmanaged(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelNonCoding, Confidence: .78,
	})
	if err != nil || managed || len(needs) != 0 {
		t.Fatalf("generic non_coding must fall through, needs=%#v managed=%v err=%v", needs, managed, err)
	}
}

func TestIMSemanticNeedResolverLiveDataKeepsNeedWhenSecondaryIsNonCoding(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelLiveData, Secondary: []intent.IntentLabel{intent.LabelNonCoding}, Confidence: .90,
	})
	// The declared live_data family is one required invocation plus the
	// archetype ceiling. A second required family would push the first wave
	// past the planner's selection cap, so page-fetch stays petitionable in
	// the turn directory instead of minting needs.
	if err != nil || !managed || countCapabilityNeeds(needs, "information.search.web") != 5 || countCapabilityNeeds(needs, tool.CapabilityInformationFetchWeb) != 0 {
		t.Fatalf("generic secondary discarded live_data need: needs=%#v managed=%v err=%v", needs, managed, err)
	}
	if needs[0].Capability != "information.search.web" || needs[0].Qualifiers["freshness"] != "current" {
		t.Fatalf("need=%#v", needs[0])
	}
}

func TestIMSemanticNeedResolverHandlesManagedSecondaryLabel(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelNonCoding, Secondary: []intent.IntentLabel{intent.LabelSearch}, Confidence: .98,
		ToolNames: []string{"send_to_im", "web_fetch"},
	})
	// Only the primary label mints the first grant wave: the secondary
	// search stays petitionable in the turn directory rather than becoming
	// a required grant, and the managed coverage flag still applies.
	if err != nil || !managed || len(needs) != 0 {
		t.Fatalf("secondary must not enter the first grant wave: needs=%#v managed=%v err=%v", needs, managed, err)
	}
}

func TestIMSemanticManagedCoverageRejectsUnmappedCapabilityLabel(t *testing.T) {
	fixture := semanticUnmigratedFixtureLabel(t)
	result := intent.ClassificationResult{
		Primary: intent.LabelSearch, Secondary: []intent.IntentLabel{fixture}, Confidence: .98,
	}
	if label, unmapped := imSemanticUnmappedCapabilityLabel(result); !unmapped || label != fixture {
		t.Fatalf("unmapped label = %q, %v; want %q, true", label, unmapped, fixture)
	}
	if _, unmapped := imSemanticUnmappedCapabilityLabel(intent.ClassificationResult{
		Primary: intent.LabelNonCoding, Secondary: []intent.IntentLabel{intent.LabelSearch}, Confidence: .98,
	}); unmapped {
		t.Fatal("generic non_coding label must not block a governed search need")
	}
}

func TestIMSemanticDocumentReadNeedRequiresTrustedInput(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelDocumentRead, Confidence: .98, ToolNames: []string{"office", "read_file", "send_file"},
	})
	// Only the declared document read. The file-bundle companions are not
	// a first-wave grant.
	if err != nil || !managed || len(needs) != 1 || needs[0].Capability != "document.read.local" {
		t.Fatalf("needs=%#v managed=%v err=%v", needs, managed, err)
	}
	if _, err := semanticNeedsForTrustedDocumentInputs(needs, nil); err == nil || !strings.Contains(err.Error(), "trusted_document_input_missing") {
		t.Fatalf("missing trusted document input error=%v", err)
	}
}

func TestIMSemanticAttachmentDeliveryNeedsExactlyOneTrustedInput(t *testing.T) {
	registry := newIMSemanticCapabilityRegistry()
	needs, managed, err := semanticIntentNeedsFromClassification(registry, intent.ClassificationResult{
		Primary: intent.LabelAttachmentDelivery, Confidence: .98, ToolNames: []string{"send_file", "send_to_im", "office"},
	})
	if err != nil || !managed || len(needs) != 1 || needs[0].Capability != "artifact.deliver.current_channel" || needs[0].Qualifiers["format"] != "file" {
		t.Fatalf("needs=%#v managed=%v err=%v", needs, managed, err)
	}
	if _, err := semanticNeedsForTrustedDocumentInputs(needs, nil); err == nil || !strings.Contains(err.Error(), "trusted_document_input_missing") {
		t.Fatalf("missing trusted file error=%v", err)
	}
}

func TestIMSemanticAttachmentDeliveryUsesBoundFileArtifact(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	attachment := MessageAttachment{Type: "file", FileName: "report.pdf", MimeType: "application/pdf", SourceMediaID: "media-file-delivery", Data: base64.StdEncoding.EncodeToString([]byte("%PDF-1.7\ntrusted file payload"))}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "send this attachment back", "lansenger", "root-file", "turn-file", &intent.ClassificationResult{Primary: intent.LabelAttachmentDelivery, Confidence: .98, ToolNames: []string{"send_file"}}, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	if selection.AdapterName != "semantic_deliver_current_file" || len(selection.ArtifactDependencies) != 1 || selection.ArtifactDependencies[0].Artifact.ID == "" {
		t.Fatalf("selection=%+v", selection)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	// The adapter has no parameters. A forged artifact id or path is the same
	// call as {}: it delivers the bound attachment and cannot select win.ini.
	// Rejecting it left the grant live, and five such misses stopped the turn
	// before the host could attach the file.
	if got := cb.ExecuteTool(name, `{"artifact_id":"forged","path":"C:/Windows/win.ini"}`); !strings.Contains(got, "Delivery committed") || strings.Contains(got, "win.ini") {
		t.Fatalf("forged model input=%q", got)
	}
	if cb.semanticDeliveryFileData != attachment.Data {
		t.Fatalf("forged args delivered a different artifact")
	}
	if got := cb.ExecuteTool(name, `{}`); !strings.Contains(got, "invocation_grant_replayed") {
		t.Fatalf("replayed bound delivery=%q", got)
	}
	defs, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "send this attachment back", "lansenger", "root-file-valid", "turn-file-valid", &intent.ClassificationResult{Primary: intent.LabelAttachmentDelivery, Confidence: .98}, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("valid delivery surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection = surface.plan.Selections[0]
	name = extractToolName(defs[0])
	cb = &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	if got := cb.ExecuteTool(name, `{}`); !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery result=%q", got)
	}
	resp := &IMAgentResponse{}
	attachSharedLoopArtifacts(resp, cb)
	if resp.FileData != attachment.Data || resp.FileName != "attachment.pdf" || resp.FileMimeType != "application/pdf" || resp.SemanticDelivery == nil {
		t.Fatalf("response=%+v", resp)
	}
	record, err := surface.artifacts.store.Delivery(resp.SemanticDelivery.Scope, resp.SemanticDelivery.SelectionID)
	if err != nil || record.State != tool.DeliveryPrepared || record.ArtifactID != selection.ArtifactDependencies[0].ArtifactID {
		t.Fatalf("record=%+v err=%v", record, err)
	}
	if _, dispatch, err := resp.SemanticDelivery.Store.ClaimDeliveryDispatch(resp.SemanticDelivery.Scope, resp.SemanticDelivery.SelectionID, time.Now().UTC()); err != nil || !dispatch {
		t.Fatalf("dispatch=%v err=%v", dispatch, err)
	}
	if err := resp.SemanticDelivery.recordOutcome(tool.DeliveryAccepted); err != nil {
		t.Fatal(err)
	}
	if accepted, err := surface.artifacts.store.Delivery(resp.SemanticDelivery.Scope, resp.SemanticDelivery.SelectionID); err != nil || accepted.State != tool.DeliveryAccepted {
		t.Fatalf("accepted=%+v err=%v", accepted, err)
	}
	if execution, err := surface.executor.Execution(resp.SemanticDelivery.Scope, resp.SemanticDelivery.SelectionID); err != nil || execution.State != tool.PlanExecutionSucceeded {
		t.Fatalf("accepted delivery did not settle execution: execution=%+v err=%v", execution, err)
	}
}

func TestIMSemanticAttachmentDeliveryFailsClosedOnUnsupportedChannel(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	attachment := MessageAttachment{Type: "file", FileName: "report.txt", MimeType: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte("payload"))}
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments("user-1", "send this attachment back", "qqbot", "root-file-qq", "turn-file-qq", &intent.ClassificationResult{Primary: intent.LabelAttachmentDelivery, Confidence: .98}, []MessageAttachment{attachment})
	if !handled || err == nil || !strings.Contains(err.Error(), "unmet needs") {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
}

func TestIMSemanticAttachmentDeliveryRejectsForgedBoundArtifact(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	attachment := MessageAttachment{Type: "file", FileName: "report.txt", MimeType: "text/plain", SourceMediaID: "media-file-tamper", Data: base64.StdEncoding.EncodeToString([]byte("bound file content"))}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "send this attachment back", "lansenger", "root-file-tamper", "turn-file-tamper", &intent.ClassificationResult{Primary: intent.LabelAttachmentDelivery, Confidence: .98}, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	dependency := selection.ArtifactDependencies[0]
	forged, err := tool.NewArtifactPayload(dependency.Artifact.Scope, "trusted-input:channel-attachment:forged", "document", "text/plain", base64.StdEncoding.EncodeToString([]byte("forged file content")), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := surface.artifacts.store.Publish(forged); err != nil {
		t.Fatal(err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	if got := cb.ExecuteTool(extractToolName(defs[0]), `{}`); !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery result=%q", got)
	}
	if cb.semanticDeliveryFileData != attachment.Data || cb.semanticDeliveryFileData == forged.Base64 {
		t.Fatalf("delivery used an artifact other than its exact binding: %q", cb.semanticDeliveryFileData)
	}
}

func TestSemanticDeliveryProjectionSettlesOnlyAfterClaimedReceipt(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	attachment := MessageAttachment{Type: "file", FileName: "report.txt", MimeType: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte("receipt-bound file"))}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "send this attachment back", "lansenger", "root-file-receipt", "turn-file-receipt", &intent.ClassificationResult{Primary: intent.LabelAttachmentDelivery, Confidence: .98}, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	if got := cb.ExecuteTool(extractToolName(defs[0]), `{}`); !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery result=%q", got)
	}
	projection := cb.semanticDelivery
	if projection == nil {
		t.Fatal("missing prepared delivery projection")
	}
	if err := projection.recordOutcome(tool.DeliveryAccepted); err == nil || !strings.Contains(err.Error(), "delivery_outcome_conflict") {
		t.Fatalf("unclaimed receipt outcome error=%v", err)
	}
	if execution, err := surface.executor.Execution(surface.scope, projection.SelectionID); err != nil || execution.State != tool.PlanExecutionAwaitingReceipt {
		t.Fatalf("unclaimed receipt settled execution=%+v err=%v", execution, err)
	}
	if _, dispatch, err := projection.Store.ClaimDeliveryDispatch(projection.Scope, projection.SelectionID, time.Now().UTC()); err != nil || !dispatch {
		t.Fatalf("claim dispatch=%v err=%v", dispatch, err)
	}
	if err := projection.recordOutcome(tool.DeliveryAccepted); err != nil {
		t.Fatal(err)
	}
	if execution, err := surface.executor.Execution(surface.scope, projection.SelectionID); err != nil || execution.State != tool.PlanExecutionSucceeded {
		t.Fatalf("claimed receipt did not settle execution=%+v err=%v", execution, err)
	}
}

func TestIMSemanticDocumentReadUsesOpaqueTrustedAttachment(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelDocumentRead)}
	attachment := MessageAttachment{
		Type: "file", FileName: "notes.txt", MimeType: "text/plain", SourceMediaID: "channel-media-1",
		Data: base64.StdEncoding.EncodeToString([]byte("trusted attachment body")),
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "read my attachment", "lansenger", "root-doc", "turn-doc",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98, ToolNames: []string{"office", "read_file"}}, []MessageAttachment{attachment},
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	if selection.AdapterName != "semantic_read_trusted_document" || selection.FitProof.QualifierBindings["format"] != "text" {
		t.Fatalf("selection=%+v", selection)
	}
	if len(selection.ArtifactDependencies) != 1 || selection.ArtifactDependencies[0].ArtifactID == "" || selection.ArtifactDependencies[0].ProducerSelection != "" {
		t.Fatalf("document dependency=%#v", selection.ArtifactDependencies)
	}
	definition := defs[0]["function"].(map[string]interface{})
	properties := definition["parameters"].(map[string]interface{})["properties"].(map[string]interface{})
	for _, forbidden := range []string{"file_path", "path", "action", "artifact_id", "provider"} {
		if _, exists := properties[forbidden]; exists {
			t.Fatalf("model-facing document schema exposed %q: %#v", forbidden, properties)
		}
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool("semantic_read_trusted_document", `{}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct semantic adapter call=%q", got)
	}
	if got := cb.ExecuteTool(name, `{"file_path":"C:/Windows/win.ini"}`); !strings.Contains(got, "parameter_unknown_field") {
		t.Fatalf("forged path result=%q", got)
	}
}

func TestIMSemanticDesktopDocumentContinuationUsesHostBoundContext(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("trusted desktop resume body"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstTurn := "根据简历写学术简介\n\n" + filePathPromptPrefix + "\n" + path + "\n"
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", firstTurn); err != nil {
		t.Fatalf("capture selected document: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"desktop-user", "浓缩成300字左右的个人学术简介", "desktop", "root-followup", "turn-followup",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: .25, Degraded: true}, nil,
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	// Ambient retrieval (knowledge/memory) may add selections; locate document read explicitly.
	foundDoc := false
	for _, sel := range surface.plan.Selections {
		if sel.AdapterName == "semantic_read_trusted_document" && len(sel.ArtifactDependencies) == 1 {
			foundDoc = true
			break
		}
	}
	if !foundDoc {
		t.Fatalf("document read selection missing: %+v", surface.plan.Selections)
	}
	// No rendered definition should expose a file path – document identity is host-bound.
	for _, d := range defs {
		fn, _ := d["function"].(map[string]interface{})
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		if _, found := props["file_path"]; found {
			t.Fatalf("document continuation exposed a path schema: %#v", props)
		}
	}
	name := tool.LiveGrantNameForCapability(surface.plan, surface.grants, "document.read.local")
	if name == "" {
		t.Fatal("missing live document.read grant")
	}
	got := (&sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}).ExecuteTool(name, `{}`)
	if strings.Contains(got, "artifact_projection_invalid") {
		t.Fatalf("host-bound desktop document must project into the turn scope, got %q", got)
	}
	if !strings.Contains(got, "trusted desktop resume body") {
		t.Fatalf("continuation read=%q", got)
	}
}

func TestIMSemanticDesktopPickerFirstTurnBindsTrustedInputAndPagesOffset(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	// Downloads-style path: outside any task workspace, path-picked not attached.
	dir := filepath.Join(t.TempDir(), "Downloads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "KNOSYS-D-26-18030_reviewer.txt")
	head := strings.Repeat("prefix-page ", 80)
	tail := "LIMITATIONS_AND_CONCLUSION_MARKER"
	if err := os.WriteFile(path, []byte(head+tail), 0o600); err != nil {
		t.Fatal(err)
	}
	firstTurn := "评审本篇论文\n\n" + filePathPromptPrefix + "\n" + path + "\n"
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", firstTurn); err != nil {
		t.Fatalf("capture selected document: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"desktop-user", firstTurn, "desktop", "root-picker-first", "turn-picker-first",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, nil,
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	var docSel tool.PlannedSelection
	for _, sel := range surface.plan.Selections {
		if sel.AdapterName == "semantic_read_trusted_document" {
			docSel = sel
			break
		}
	}
	if docSel.ID == "" {
		t.Fatalf("document read selection missing: %+v", surface.plan.Selections)
	}
	if err := tool.UniqueTrustedInputCount(len(docSel.ArtifactDependencies)); err != nil {
		t.Fatalf("path-only picker must bind exactly one trusted input: %v deps=%#v", err, docSel.ArtifactDependencies)
	}
	name := tool.LiveGrantNameForCapability(surface.plan, surface.grants, "document.read.local")
	if name == "" {
		t.Fatal("missing live document.read grant")
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	offset := len([]rune(head))
	got := cb.ExecuteTool(name, fmt.Sprintf(`{"offset":%d}`, offset))
	if strings.Contains(got, "artifact_projection_invalid") {
		t.Fatalf("path-picked trusted input must project into the turn scope, got %q", got)
	}
	if !strings.Contains(got, tail) {
		t.Fatalf("invoke offset=%d must return the document tail, got %q", offset, got)
	}
	want := semanticDocumentReadResultProjection(agent.ToolReadDocumentWithContext(map[string]interface{}{
		"file_path": path, "offset": offset,
	}, h.getMaclawLLMConfig().EffectiveContextTokens()))
	if strings.TrimSpace(got) != strings.TrimSpace(want) {
		t.Fatalf("invoke window=%q office window=%q", got, want)
	}
	truncated := firstTurn + "\n" + agent.AutoExtractBeginMarker + `path="` + path + `" format="text" truncated=true next_offset=10 ---`
	cb.maybeOverlayDocumentContinuationForTurn(truncated)
	if cb.legacyPetitionTools["office"] || cb.legacyPetitionTools["read_document"] {
		t.Fatalf("bound document.read must not overlay continuation tools, got %v", cb.legacyPetitionTools)
	}
}

func TestIMSemanticDesktopDocumentContinuationFailsClosedWhenSourceChanges(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("original resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "浓缩成300字", "desktop", "root-stale", "turn-stale",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: .25, Degraded: true}, nil,
	)
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_context_stale") {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("stale context must be revoked after the failed validation")
	}
}

func TestIMSemanticExplicitNewDocumentDoesNotReuseActiveContext(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.txt")
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "读取另一份文件 "+other, "desktop", "root-other", "turn-other",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, nil,
	)
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_input_missing") {
		t.Fatalf("new source must not reuse active document: handled=%v err=%v", handled, err)
	}
}

func TestIMSemanticCurrentPickerMismatchDoesNotReuseActiveContext(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	first := filepath.Join(t.TempDir(), "first.txt")
	second := filepath.Join(t.TempDir(), "second.txt")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+first+"\n"); err != nil {
		t.Fatal(err)
	}
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "读取新选择的文件\n"+filePathPromptPrefix+"\n"+second+"\n", "desktop", "root-picker", "turn-picker",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, nil,
	)
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_context_picker_mismatch") {
		t.Fatalf("mismatched picker must not use old context: handled=%v err=%v", handled, err)
	}
}

func TestIMSemanticHistoricalPickerMarkerDoesNotReplaceActiveContext(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefixHistorical+"\nC:\\old\\resume.pdf\n"); err != nil {
		t.Fatalf("historical marker must be ignored, got %v", err)
	}
	if !h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("historical marker must not revoke current active context")
	}
}

func TestIMSemanticNewNonDocumentAttachmentDoesNotReuseActiveContext(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	image := MessageAttachment{Type: "image", FileName: "new.png", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("not a document"))}
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "读取这张新图片", "desktop", "root-image", "turn-image",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, []MessageAttachment{image},
	)
	// The new image must not take over the grant captured for the older
	// document. Leaving governed planning outright is the stronger answer: no
	// document need is planned, so that context cannot be bound to this turn
	// at all. The old red HostReject protected the same thing, but paid for it
	// by refusing a turn whose image the host had already staged.
	if handled || err != nil {
		t.Fatalf("new image must not reuse active document: handled=%v err=%v", handled, err)
	}
	if !h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("demoted turn must not consume the captured document context")
	}
}

func TestSemanticTrustedDocumentContextFailureIsHostRejected(t *testing.T) {
	err := fmt.Errorf("wrap: trusted_document_context_stale")
	if !semanticPlanErrorBlocksSession(err) {
		t.Fatal("stale trusted document must not fall through to legacy tools")
	}
	response := semanticHostRejectResponseForPlanError(err)
	if response == nil || response.Error != "semantic_trusted_document_context_stale" || !strings.Contains(response.Text, "重新选择") {
		t.Fatalf("response=%#v", response)
	}
}

func TestSemanticMissingTrustedDocumentInputIsHostRejected(t *testing.T) {
	err := fmt.Errorf("trusted_document_input_missing")
	if !semanticPlanErrorBlocksSession(err) {
		t.Fatal("missing trusted input must not fall back to legacy local-file tools")
	}
	response := semanticHostRejectResponseForPlanError(err)
	if response == nil || response.Error != "semantic_trusted_document_input_required" {
		t.Fatalf("response=%#v", response)
	}
}

func TestIMSemanticDesktopDocumentContextDoesNotGrantUnrelatedOrResetTurn(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "解释一下 MTP 推理", "desktop", "root-unrelated", "turn-unrelated",
		&intent.ClassificationResult{Primary: intent.LabelNonCoding, Confidence: .98}, nil,
	); handled || err != nil {
		t.Fatalf("unrelated turn must not inherit document access: handled=%v err=%v", handled, err)
	}
	h.clearActiveLocalDocumentsForUser("desktop-user")
	if h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("session reset must revoke active document context")
	}
}

func TestIMSemanticBareContinuationDoesNotInheritActiveDocument(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "继续", "desktop", "root-continue", "turn-continue",
		&intent.ClassificationResult{Primary: intent.LabelContinuation, Confidence: .98}, nil,
	); handled || err != nil {
		t.Fatalf("bare continuation must not inherit a document: handled=%v err=%v", handled, err)
	}
}

func TestActiveLocalDocumentContextUsesDestinationScope(t *testing.T) {
	h := &IMMessageHandler{}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "tab:one", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	if !h.hasActiveLocalDocument("desktop-user", "desktop", "tab:one") {
		t.Fatal("owner destination must resolve its own active document")
	}
	if h.hasActiveLocalDocument("desktop-user", "desktop", "tab:two") {
		t.Fatal("another destination must not reuse the active document")
	}
}

func TestActiveLocalDocumentContextMatchesSemanticRoutingDestination(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "desktop", DestinationID: "user:tab-one"}}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", sessionGovernedDestination(ctx), filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	requestCtx, cancel := semanticRoutingContext(ctx)
	defer cancel()
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		requestCtx, "desktop-user", "浓缩成300字", "desktop", "root-destination", "turn-destination",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: .25, Degraded: true}, nil,
	)
	if err != nil || !handled || prepared == nil || !planHasCapabilities(prepared.plan, "document.read.local") {
		t.Fatalf("context must use the same destination scope as routing: prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticActiveLocalDocumentInputsRequireSessionIdentity(t *testing.T) {
	h := &IMMessageHandler{}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	_, active, err := h.semanticActiveLocalDocumentInputsForTurn("root", "turn", "", "desktop-user", "desktop", "")
	if !active || err == nil || !strings.Contains(err.Error(), "trusted_document_input_identity_required") {
		t.Fatalf("empty session must fail closed: active=%v err=%v", active, err)
	}
}

func TestIMSemanticDesktopDocumentContextExpiresAndNewAttachmentWins(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	key := activeLocalDocumentContextKey("desktop-user", "desktop", "")
	value, ok := h.activeLocalDocuments.Load(key)
	if !ok {
		t.Fatal("missing captured context")
	}
	contexts := value.([]activeLocalDocumentContext)
	contexts[0].ExpiresAt = time.Now().UTC().Add(-time.Second)
	h.activeLocalDocuments.Store(key, contexts)
	if h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("expired context must be revoked")
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	attachment := MessageAttachment{Type: "file", FileName: "new.txt", MimeType: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte("new attachment"))}
	defs, _, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"desktop-user", "浓缩成300字", "desktop", "root-new", "turn-new",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: .25, Degraded: true}, []MessageAttachment{attachment},
	)
	if err != nil || handled || len(defs) != 0 {
		// The fresh attachment must not be silently reclassified as the older
		// desktop document. Its weak generic classification remains chat (handled=false).
		t.Fatalf("new attachment must suppress old context: defs=%#v handled=%v err=%v", defs, handled, err)
	}
}

func TestIMSemanticDesktopDocumentContextRejectsAnyExpiredInput(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	first := filepath.Join(t.TempDir(), "first.txt")
	second := filepath.Join(t.TempDir(), "second.txt")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+first+"\n"+second+"\n"); err != nil {
		t.Fatal(err)
	}
	key := activeLocalDocumentContextKey("desktop-user", "desktop", "")
	value, _ := h.activeLocalDocuments.Load(key)
	contexts := value.([]activeLocalDocumentContext)
	contexts[1].ExpiresAt = time.Now().UTC().Add(-time.Second)
	h.activeLocalDocuments.Store(key, contexts)
	if h.hasActiveLocalDocument("desktop-user", "desktop", "") {
		t.Fatal("any expired document must revoke the whole ambiguous context")
	}
}

func TestIMSemanticDocumentReadRejectsAmbiguousOrCrossScopeInput(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	classification := &intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}
	encoded := base64.StdEncoding.EncodeToString([]byte("x"))
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments("user-1", "read both", "lansenger", "root", "turn", classification, []MessageAttachment{
		{Type: "file", FileName: "a.txt", MimeType: "text/plain", Data: encoded},
		{Type: "file", FileName: "b.txt", MimeType: "text/plain", Data: encoded},
	})
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_input_ambiguous") {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	inputs, err := semanticDocumentInputsForTurn("root", "turn", "session-1", "user-1", []MessageAttachment{{Type: "file", FileName: "a.txt", MimeType: "text/plain", Data: encoded}})
	if err != nil || len(inputs) != 1 {
		t.Fatalf("inputs=%#v err=%v", inputs, err)
	}
	store := tool.NewMemoryArtifactStore()
	if _, err := store.Publish(inputs[0].Payload); err != nil {
		t.Fatal(err)
	}
	contract := tool.ArtifactContract{Kind: "document", Required: true}
	wrongScope := tool.InvocationScope{RootTaskID: "root", PlanID: "plan:other", SessionID: "user-2", TurnID: "turn", PrincipalID: "user-2"}
	if _, err := store.IssueProjectedAccessGrant(inputs[0].Payload.Ref, wrongScope, "selection:read", contract, time.Minute); err == nil {
		t.Fatal("cross-principal document input was granted")
	}
}

func TestIMSemanticDocumentReadConsumesOnlyBoundArtifact(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	classification := &intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}
	attachment := MessageAttachment{Type: "file", FileName: "notes.txt", MimeType: "text/plain", SourceMediaID: "media-bound", Data: base64.StdEncoding.EncodeToString([]byte("bound document content"))}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "read attachment", "lansenger", "root-bound", "turn-bound", classification, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	dependency := selection.ArtifactDependencies[0]
	if dependency.Artifact.ID == "" || dependency.Artifact.ID != dependency.ArtifactID {
		t.Fatalf("bound artifact provenance missing: %#v", dependency)
	}
	forgedPayload, err := tool.NewArtifactPayload(dependency.Artifact.Scope, "trusted-input:channel-attachment:forged", "document", "text/plain", base64.StdEncoding.EncodeToString([]byte("forged document content")), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := surface.artifacts.store.Publish(forgedPayload); err != nil {
		t.Fatal(err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	got := cb.ExecuteTool(name, `{}`)
	if !strings.Contains(got, "bound document content") || strings.Contains(got, "forged document content") {
		t.Fatalf("read result=%q", got)
	}
	if strings.Contains(got, "semantic-document-") || strings.Contains(got, "# path:") {
		t.Fatalf("trusted temporary path leaked to model result: %q", got)
	}
	if got := cb.ExecuteTool(name, `{}`); !strings.Contains(got, "invocation_grant_replayed") {
		t.Fatalf("replayed document grant=%q", got)
	}
}

func TestIMSemanticDocumentReadRejectsTamperedArtifactBinding(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	attachment := MessageAttachment{Type: "file", FileName: "notes.txt", MimeType: "text/plain", SourceMediaID: "media-tamper", Data: base64.StdEncoding.EncodeToString([]byte("bound document content"))}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments("user-1", "read attachment", "lansenger", "root-tamper", "turn-tamper", &intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, []MessageAttachment{attachment})
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	surface.plan.Selections[0].ArtifactDependencies[0].Artifact.IntegrityDigest = strings.Repeat("0", 64)
	got := (&sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}).ExecuteTool(extractToolName(defs[0]), `{}`)
	if !strings.Contains(got, "artifact not found") && !strings.Contains(got, "artifact_projection_invalid") {
		t.Fatalf("tampered artifact binding was accepted: %q", got)
	}
}

func TestSemanticDocumentReadResultProjectionRemovesLegacyPathContinuation(t *testing.T) {
	result := semanticDocumentReadResultProjection("# format: text\n# path: C:\\private\\semantic-document-123.txt\n# truncated: true\n# next_offset: 42\n# continue: office(action=\"read_document\", file_path=\"C:\\private\\semantic-document-123.txt\", offset=42)\nbody")
	if strings.Contains(result, "semantic-document-123") || strings.Contains(result, "file_path") || strings.Contains(result, "office(action") {
		t.Fatalf("legacy continuation leaked private adapter detail: %q", result)
	}
	if !strings.Contains(result, "# next_offset: 42") || !strings.Contains(result, "body") {
		t.Fatalf("useful continuation result was lost: %q", result)
	}
}

func TestSemanticPlanUnmanagedLabelsFallThroughToLegacyTools(t *testing.T) {
	h := &IMMessageHandler{}
	for _, tc := range []struct {
		name  string
		label intent.IntentLabel
		text  string
	}{
		{name: "non_coding", label: intent.LabelNonCoding, text: "LLM推理中的mtp 实际上就是一种自身的投机解码？"},
		{name: "continuation", label: intent.LabelContinuation, text: "继续"},
		{name: "unknown", label: intent.LabelUnknown, text: "你好"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prepared, handled, err := h.semanticPlanForTurnWithClassification(
				"user", tc.text, "desktop", "root", "turn",
				&intent.ClassificationResult{Primary: tc.label, Confidence: .78},
			)
			if err != nil || handled || prepared != nil {
				t.Fatalf("unmanaged %s must not fail-close the legacy tool surface, prepared=%#v handled=%v err=%v", tc.name, prepared, handled, err)
			}
		})
	}
}

func TestSemanticPlanLiveDataWithNonCodingSecondaryStillPlans(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	prepared, handled, err := h.semanticPlanForTurnWithClassification(
		"user", "北京天气", "desktop", "root", "turn",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Secondary: []intent.IntentLabel{intent.LabelNonCoding}, Confidence: .90},
	)
	if err != nil || !handled || prepared == nil || !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("live_data + non_coding secondary must keep the search plan, prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticPlanDoesNotPromoteSearchFromWording(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	classification := &intent.ClassificationResult{Primary: intent.LabelKnowledgeRead, Confidence: .96}
	prepared, handled, err := h.semanticPlanForTurnWithClassification(
		"user", "全网搜索张慧妹资料", "desktop", "root", "turn", classification,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("semantic knowledge read must retain its own plan, prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
	if planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("wording must not promote an unconfirmed search capability: %#v", prepared.plan.Selections)
	}
}

func TestSemanticPlanTreeConfirmedLiveDataKeepsCurrentFreshness(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	classification := &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .94, Layer: 3}
	prepared, handled, err := h.semanticPlanForTurnWithClassification(
		"user", "网上查北京天气", "desktop", "root", "turn", classification,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("tree-confirmed live_data must plan lookup, prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
	selection, ok := semanticSelectionForCapability(prepared.plan, "information.search.web")
	if !ok || selection.FitProof.QualifierBindings["freshness"] != "current" {
		t.Fatalf("freshness=%q found=%v, want current", selection.FitProof.QualifierBindings["freshness"], ok)
	}
}

func TestSemanticPlanConfirmedSearchPreservesSemanticGenerateChain(t *testing.T) {
	h := registerDocumentGeneratePDF(t)
	if err := h.registry.Register(RegisteredTool{
		Name: "web_search", Status: RegToolAvailable, InputSchema: map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "reference"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "ok" },
	}); err != nil {
		t.Fatal(err)
	}
	// Both labels are supplied by semantic classification. Wording must never
	// create either lookup or document generation capability.
	classification := &intent.ClassificationResult{
		Primary: intent.LabelSearch, Secondary: []intent.IntentLabel{intent.LabelDocumentGenerate}, Confidence: .96, Layer: 3,
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification(
		"user", "全网搜索张慧妹资料，并生成pdf报告", "desktop", "root", "turn", classification,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("search+pdf must plan, prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
	// December: only the primary label mints the first wave. The confirmed
	// search plans its search family; the generate leg stays a planned
	// successor of the turn directory, not a planned selection.
	if !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("selections=%#v", prepared.plan.Selections)
	}
	if planHasCapabilities(prepared.plan, "document.generate.file", "artifact.deliver.current_channel") {
		t.Fatalf("the generate leg must stay a petition successor: %#v", prepared.plan.Selections)
	}
	// The chain is preserved through the directory: once the lookup leg runs,
	// generate_pdf becomes petitionable and the petition publishes the child
	// revision carrying the full generate chain.
	h.semanticTrustedWebSearch = func(string, string) (string, error) { return "found: 张慧妹", nil }
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user", "全网搜索张慧妹资料，并生成pdf报告", "desktop", "root-gen-chain", "turn-gen-chain", classification,
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("chain surface handled=%v err=%v", handled, err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "desktop"}
	// The production loop calls ExecuteToolCall with the provider's call id;
	// only that path settles the selection so the generate successor becomes
	// ready on the next request. ExecuteTool without a call id cannot bind the
	// effect identity the surface needs.
	got := cb.ExecuteToolCall("web_search", `{"query":"张慧妹"}`, "call-search-1").Result
	if !strings.Contains(got, "found:") {
		t.Fatalf("lookup leg=%q", got)
	}
	granted, message := cb.PetitionToolCall("generate_pdf")
	if !granted {
		t.Fatalf("generate_pdf must be petitionable after the lookup leg: %q", message)
	}
	if !planHasCapabilities(cb.semanticSurface.plan, "document.generate.file", "artifact.deliver.current_channel") {
		t.Fatalf("petitioned generate chain=%#v", cb.semanticSurface.plan.Selections)
	}
	degraded := &intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: .65, Degraded: true}
	prepared, handled, err = h.semanticPlanForTurnWithClassification(
		"user", "全网搜索张慧妹资料，并生成pdf报告", "desktop", "root-degraded", "turn", degraded,
	)
	if err != nil || handled || prepared != nil {
		t.Fatalf("degraded generic text must not gain lookup or generation, prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticPlanFailsClosedForMixedManagedAndUnmappedCapabilityLabels(t *testing.T) {
	h := &IMMessageHandler{}
	classification := &intent.ClassificationResult{
		Primary: intent.LabelSearch, Secondary: []intent.IntentLabel{semanticUnmigratedFixtureLabel(t)}, Confidence: .98,
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user", "search then send", "lansenger", "root", "turn", classification)
	if !handled || prepared != nil || err == nil || !strings.Contains(err.Error(), "unmapped capability label") {
		t.Fatalf("prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticPlanUsesTurnClassificationInsteadOfReclassifying(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	if err := h.registry.Register(RegisteredTool{
		Name: "current_datetime", Status: RegToolAvailable, InputSchema: map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.current_time", Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "clock" },
	}); err != nil {
		t.Fatal(err)
	}
	classification := &intent.ClassificationResult{Primary: intent.LabelCurrentTime, Confidence: .98}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user", "unrelated wording", "lansenger", "root", "turn", classification)
	// 受管回合会额外注入 baseline 工作区 selection，断言只针对分类产生的 capability。
	if !handled || err != nil || prepared == nil || len(nonBaselineSelections(prepared.plan)) != 1 {
		t.Fatalf("prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
}

func TestSemanticCurrentTimeUsesOpaqueBoundCapability(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelCurrentTime)}
	called := 0
	if err := h.registry.Register(RegisteredTool{
		Name: "current_datetime", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.current_time", Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler: func(map[string]interface{}) string {
			called++
			return "clock"
		},
	}); err != nil {
		t.Fatal(err)
	}
	if registered, ok := h.registry.Get("current_datetime"); !ok || registered.SemanticCatalogState != SemanticCatalogCapability {
		t.Fatalf("current_datetime semantic registration=%#v found=%v", registered, ok)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "what time is it now?", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := extractToolName(defs[0])
	if name != "current_datetime" {
		t.Fatalf("function name=%q, want current_datetime", name)
	}
	if surface.plan.Selections[0].AdapterName != semanticTrustedClockAdapter {
		t.Fatalf("selection=%+v, want host clock adapter", surface.plan.Selections[0])
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, tools: defs}
	if got := callback.ExecuteTool(semanticTrustedClockAdapter, `{}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct adapter call=%q", got)
	}
	if got := callback.ExecuteTool(name, `{}`); !strings.Contains(got, "ISO week") || called != 0 {
		t.Fatalf("bound call=%q called=%d", got, called)
	}
}

func TestSemanticCurrentTimeUsesHostAdapterWhenRegistryEmpty(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelCurrentTime)}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "what time is it now?", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	if surface.plan.Selections[0].AdapterName != semanticTrustedClockAdapter {
		t.Fatalf("empty registry must still select the host clock, selection=%+v", surface.plan.Selections[0])
	}
}

func TestSemanticWebSearchUsesFreshnessQualifiedOpaqueBoundCapability(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSearch)}
	called := 0
	h.semanticTrustedWebSearch = func(userID, query string) (string, error) {
		called++
		return "Public web results for \"" + query + "\" (1):\n\n1. Channels\n   https://example.com", nil
	}
	if err := h.registry.Register(RegisteredTool{
		Name: "public_web_lookup", Description: "untrusted web lookup description", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{
			"query": map[string]interface{}{"type": "string"},
		},
		Required: []string{"query"},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "reference"}, Quality: 1,
		}},
		SemanticEffects: []tool.EffectClass{tool.EffectReadOnly},
		Handler:         func(map[string]interface{}) string { return "soup" },
	}); err != nil {
		t.Fatal(err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "find Go concurrency documentation", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	if name != "web_search" {
		t.Fatalf("function name=%q, want web_search", name)
	}
	selection, ok := semanticSelectionForCapability(surface.plan, "information.search.web")
	if !ok || selection.AdapterName != semanticTrustedWebSearchAdapter || selection.FitProof.QualifierBindings["freshness"] != "reference" {
		t.Fatalf("selection=%+v found=%v, want host search adapter with reference freshness", selection, ok)
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := callback.ExecuteTool("public_web_lookup", `{"query":"forged"}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct provider call=%q", got)
	}
	if got := callback.ExecuteTool(name, `{"query":"channels"}`); !strings.Contains(got, "Public web results") || called != 1 {
		t.Fatalf("bound call=%q called=%d", got, called)
	}
}

func TestSemanticLiveDataSelectsCurrentFreshnessProvider(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	for _, registered := range []RegisteredTool{
		{
			Name: "reference_lookup", Status: RegToolAvailable, InputSchema: map[string]interface{}{"query": map[string]interface{}{"type": "string"}}, Required: []string{"query"},
			CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "reference"}, Quality: 10}},
			SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly}, Handler: func(map[string]interface{}) string { return "wrong" },
		},
		{
			Name: "current_lookup", Status: RegToolAvailable, InputSchema: map[string]interface{}{"query": map[string]interface{}{"type": "string"}}, Required: []string{"query"},
			CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 1}},
			SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly}, Handler: func(map[string]interface{}) string { return "current" },
		},
	} {
		if err := h.registry.Register(registered); err != nil {
			t.Fatal(err)
		}
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "what is the latest weather?", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection, ok := semanticSelectionForCapability(surface.plan, "information.search.web")
	if !ok || selection.AdapterName != semanticTrustedWebSearchAdapter || selection.FitProof.QualifierBindings["freshness"] != "current" {
		t.Fatalf("selection=%+v found=%v, want host search adapter with current qualifier", selection, ok)
	}
}

func TestSemanticWebSearchUsesHostAdapterWhenOnlyWrongFreshnessSoupExists(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	if err := h.registry.Register(RegisteredTool{
		Name: "reference_lookup", Status: RegToolAvailable, InputSchema: map[string]interface{}{"query": map[string]interface{}{"type": "string"}}, Required: []string{"query"},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "reference"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly}, Handler: func(map[string]interface{}) string { return "wrong" },
	}); err != nil {
		t.Fatal(err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "what is the latest weather?", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("handled=%v surface=%#v err=%v", handled, surface, err)
	}
	selection, ok := semanticSelectionForCapability(surface.plan, "information.search.web")
	if !ok || selection.AdapterName != semanticTrustedWebSearchAdapter {
		t.Fatalf("wrong-freshness soup must stay unpublished, selection=%+v found=%v", selection, ok)
	}
}

func TestSemanticCatalogUsesRegisteredSchemaWhenLegacyDefinitionsOmitManagedBuiltin(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelCurrentTime)}
	if err := h.registry.Register(RegisteredTool{
		Name: "clock_impl", Description: "registered capability schema", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.current_time", Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "clock" },
	}); err != nil {
		t.Fatal(err)
	}
	// h.getTools falls back to the legacy hard-coded list in this minimal host;
	// clock_impl is intentionally absent there. The semantic provider must still
	// materialize from its registration-bound schema instead of silently losing
	// the capability to a legacy name-router filter.
	if defs := h.getTools(); findToolDef(defs, "clock_impl") != nil {
		t.Fatal("test requires clock_impl to be absent from legacy definitions")
	}
	defs, _, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "what time is it now?", "lansenger")
	if err != nil || !handled || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	if name := extractToolName(defs[0]); name != "current_datetime" && !strings.HasPrefix(name, "invoke_") {
		t.Fatalf("function name=%q, want current_datetime or leftover grant token", name)
	}
}

func TestSemanticCallSurfaceUsesOpaqueFunctionAndBoundExecution(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	called := 0
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Description: "untrusted host description", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler: func(args map[string]interface{}) string {
			called++
			return "captured"
		},
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	h.unifiedClassifier = semanticTestClassifier(t)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture the primary desktop screen", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := extractToolName(defs[0])
	if name != "screenshot" {
		t.Fatalf("function name = %q, want screenshot", name)
	}
	if strings.Contains(defs[0]["function"].(map[string]interface{})["description"].(string), "untrusted") {
		t.Fatalf("renderer leaked source description: %#v", defs[0])
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := callback.ExecuteTool(name, `{}`); got != "captured" || called != 1 {
		t.Fatalf("bound call=%q called=%d", got, called)
	}
	if got := callback.ExecuteTool(name, `{}`); !strings.Contains(got, "invocation_grant_replayed") || called != 1 {
		t.Fatalf("replay=%q called=%d", got, called)
	}
}

func TestSemanticCallSurfaceRejectsModelParameterInjectionBeforeLegacyExecution(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	called := 0
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
			"additionalProperties": false,
		},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces:     []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler: func(args map[string]interface{}) string {
			called++
			return "captured"
		},
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	name := extractToolName(defs[0])
	if got := callback.ExecuteTool(name, `{"provider":"forged"}`); !strings.Contains(got, "parameter_reserved_field") {
		t.Fatalf("reserved argument result=%q", got)
	}
	if called != 0 {
		t.Fatalf("handler called after reserved argument injection: %d", called)
	}
	if _, active := surface.grants[name]; active {
		t.Fatalf("parameter-rejected grant remained active: %#v", surface.grants)
	}
	if _, retired := surface.retiredGrants[name]; !retired {
		t.Fatalf("parameter-rejected grant was not retained for replay: %#v", surface.retiredGrants)
	}
	for _, definition := range callback.BuildTools("") {
		if extractToolName(definition) == name {
			t.Fatalf("parameter-rejected function remained visible: %#v", callback.BuildTools(""))
		}
	}
	// Grant consumption intentionally precedes argument validation. A rejected
	// first use is terminal, so the same exposed adapter cannot be varied until
	// it happens to pass downstream validation.
	if got := callback.ExecuteTool(name, `{"display":1}`); !strings.Contains(got, "invocation_grant_replayed") {
		t.Fatalf("replayed grant after rejected parameters=%q", got)
	}
}

func TestSemanticAdapterFailureRetiresOpaqueFunctionWithoutCoordinator(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{"type": "object", "properties": map[string]interface{}{}, "additionalProperties": false},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces:     []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:              func(map[string]interface{}) string { return "[system rejected] provider_failed" },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := extractToolName(defs[0])
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, tools: defs}
	if got := callback.ExecuteTool(name, `{}`); !strings.Contains(got, "provider_failed") {
		t.Fatalf("provider failure result=%q", got)
	}
	if _, active := surface.grants[name]; active {
		t.Fatalf("failed adapter remained active: %#v", surface.grants)
	}
	if _, retired := surface.retiredGrants[name]; !retired {
		t.Fatalf("failed adapter lost replay identity: %#v", surface.retiredGrants)
	}
	if tools := callback.BuildTools(""); len(tools) != 0 {
		t.Fatalf("failed adapter remained visible: %#v", tools)
	}
	if got := callback.ExecuteTool(name, `{}`); !strings.Contains(got, "invocation_grant_replayed") {
		t.Fatalf("retired adapter did not remain one-shot: %q", got)
	}
}

func TestCoordinatedSemanticParameterRejectionKeepsGrantLive(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	h.semanticTrustedWebSearch = func(_, _ string) (string, error) { return "Beijing weather: clear, 28C", nil }
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天气", "desktop", "root-web-reject", "turn-web-reject",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98},
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, tools: defs, checkpointRunID: "loop-web-reject"}
	first := callback.ExecuteToolCall(name, `{"query":"北京天气","unknown":true}`, "call-invalid")
	if !strings.Contains(first.Result, "parameter_unknown_field: unknown") {
		t.Fatalf("invalid parameter result must localize the offending field: %+v", first)
	}
	if !strings.Contains(first.Result, "remains available") {
		t.Fatalf("rejection must tell the model the grant survived: %+v", first)
	}
	// A pre-execution refusal consumes nothing: the grant stays live, the tool
	// stays rendered, and no durable record is needed because the same invalid
	// arguments fail validation deterministically on replay. Grant maps are
	// keyed by the opaque invoke_* name, not the model-visible stable name.
	resolved := surface.resolveFunctionName(name)
	if _, active := surface.grants[resolved]; !active {
		t.Fatalf("pre-execution rejection consumed the grant: %#v", surface.grants)
	}
	if _, retired := surface.retiredGrants[resolved]; retired {
		t.Fatalf("pre-execution rejection retired the grant: %#v", surface.retiredGrants)
	}
	if tools := callback.BuildTools(""); len(tools) == 0 {
		t.Fatal("pre-execution rejection hid the model-visible tool")
	}
	if replay := callback.ExecuteToolCall(name, `{"query":"北京天气","unknown":true}`, "call-invalid"); !strings.Contains(replay.Result, "parameter_unknown_field: unknown") {
		t.Fatalf("same invalid call must replay the deterministic refusal: %+v", replay)
	}
	// The corrected call rides the same still-live grant and executes.
	retry := callback.ExecuteToolCall(name, `{"query":"北京天气"}`, "call-valid-after-reject")
	if !strings.Contains(retry.Result, "Beijing weather: clear, 28C") {
		t.Fatalf("corrected retry did not execute on the surviving grant: %+v", retry)
	}
}

func TestSemanticHostCallJournalReplaysResultWithoutSecondExecution(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	called := 0
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces:     []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler: func(map[string]interface{}) string {
			called++
			return "captured"
		},
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, checkpointRunID: "loop-1"}
	name := extractToolName(defs[0])
	if got := callback.ExecuteToolCall(name, `{"display":1}`, "call-1"); got.Result != "captured" || got.Outcome != agent.ToolExecutionOutcomeOK || called != 1 {
		t.Fatalf("first call=%+v called=%d", got, called)
	}
	if got := callback.ExecuteToolCall(name, `{"display":1}`, "call-1"); got.Result != "captured" || got.Outcome != agent.ToolExecutionOutcomeOK || called != 1 {
		t.Fatalf("replay call=%+v called=%d", got, called)
	}
	if got := callback.ExecuteToolCall(name, `{"display":2}`, "call-1"); !strings.Contains(got.Result, "host_call_conflict") || called != 1 {
		t.Fatalf("conflict call=%+v called=%d", got, called)
	}
}

func TestSemanticCallSurfaceDoesNotFallBackWhenProviderUnavailable(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture the primary desktop screen", "lansenger")
	if !handled || surface != nil || err == nil || !strings.Contains(err.Error(), "unmet needs") {
		t.Fatalf("handled=%v surface=%#v err=%v", handled, surface, err)
	}
}

func TestSemanticCallSurfaceUsesDurableLoopIdentity(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "captured" },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	ctx := &LoopContext{ID: "stable-loop", Runtime: RuntimeContext{RequestID: "request-7"}}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(ctx, "user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil {
		t.Fatalf("surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if !strings.HasPrefix(surface.scope.RootTaskID, "semantic-root:") || !strings.HasPrefix(surface.scope.TurnID, "semantic-turn:") {
		t.Fatalf("scope=%+v", surface.scope)
	}
	if !strings.HasPrefix(surface.scope.SessionID, "semantic-session:") || surface.scope.PrincipalID != "user-1" {
		t.Fatalf("session/principal identity mixed: scope=%+v", surface.scope)
	}
}

func TestSemanticCallSurfaceUsesTrustedLoopSessionInsteadOfPrincipal(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "captured" },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	ctx := &LoopContext{ID: "stable-loop", SessionID: "trusted-session", Runtime: RuntimeContext{RequestID: "request-8"}}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(ctx, "user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil {
		t.Fatalf("surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if surface.scope.SessionID != "trusted-session" || surface.scope.PrincipalID != "user-1" {
		t.Fatalf("scope=%+v", surface.scope)
	}
}

func TestSemanticRoutingIdentityNeverDerivesTaskIdentityFromUserText(t *testing.T) {
	rootA, turnA := semanticRoutingIdentity(nil, "user-1", "capture primary screen")
	rootB, turnB := semanticRoutingIdentity(nil, "user-1", "capture primary screen")
	if !strings.HasPrefix(rootA, "adhoc:") || !strings.HasPrefix(turnA, "turn:") {
		t.Fatalf("unexpected ephemeral identity: root=%q turn=%q", rootA, turnA)
	}
	if rootA == rootB || turnA == turnB {
		t.Fatalf("identical user text must not create a reusable logical task: first=(%q,%q) second=(%q,%q)", rootA, turnA, rootB, turnB)
	}
	ctx := &LoopContext{ID: "stable-loop", Runtime: RuntimeContext{RequestID: "request-7"}}
	root, turn := semanticRoutingIdentity(ctx, "user-1", "anything")
	if !strings.HasPrefix(root, "semantic-root:") || !strings.HasPrefix(turn, "semantic-turn:") {
		t.Fatalf("loop identity must be host-issued: root=%q turn=%q", root, turn)
	}
	chatA := &LoopContext{ID: "chat", Kind: LoopKindChat}
	chatB := &LoopContext{ID: "chat", Kind: LoopKindChat}
	rootA, turnA = semanticRoutingIdentity(chatA, "user-1", "北京天气")
	rootB, turnB = semanticRoutingIdentity(chatB, "user-1", "天津天气")
	if !strings.HasPrefix(rootA, "semantic-root:") || rootA == rootB || turnA == turnB {
		t.Fatalf("chat turns without request id must not share lineage: first=(%q,%q) second=(%q,%q)", rootA, turnA, rootB, turnB)
	}
}

func TestSemanticRoutingIdentityDoesNotDeriveAuthorityFromRuntimeIDs(t *testing.T) {
	first := &LoopContext{
		ID: "reused-runtime-loop",
		Runtime: RuntimeContext{
			RequestID:    "request-shared",
			Conversation: RuntimeConversationRef{SessionKey: "trusted-conversation"},
		},
	}
	second := &LoopContext{
		ID: "reused-runtime-loop",
		Runtime: RuntimeContext{
			RequestID:    "request-shared",
			Conversation: RuntimeConversationRef{SessionKey: "trusted-conversation"},
		},
	}
	firstRoot, firstTurn := semanticRoutingIdentity(first, "user-a", "capture primary screen")
	secondRoot, secondTurn := semanticRoutingIdentity(second, "user-a", "capture primary screen")
	if firstRoot == secondRoot || firstTurn == secondTurn {
		t.Fatalf("runtime IDs must not mint a reusable semantic lineage: first=(%q,%q) second=(%q,%q)", firstRoot, firstTurn, secondRoot, secondTurn)
	}
	if got := semanticRoutingSessionID(first, firstTurn); !strings.HasPrefix(got, "semantic-session:") {
		t.Fatalf("generic conversation key must not become semantic session authority, got %q", got)
	}
}

func TestPrepareIMLoopContextReplacementRotatesSemanticInvocationIdentity(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := NewLoopContext("chat", 1, nil)
	first := h.prepareIMLoopContext(ctx, IMUserMessage{
		UserID: "user-a", Platform: "desktop", RequestID: "request-a", Text: "capture primary screen",
	}, nil, false, false)
	firstRoot, firstTurn := semanticRoutingIdentity(first, "user-a", "capture primary screen")
	second := h.prepareIMLoopContext(ctx, IMUserMessage{
		UserID: "user-a", Platform: "desktop", RequestID: "request-b", Text: "current time",
	}, nil, false, false)
	secondRoot, secondTurn := semanticRoutingIdentity(second, "user-a", "current time")
	if firstRoot == secondRoot || firstTurn == secondTurn {
		t.Fatalf("replacement request retained semantic identity: first=(%q,%q) second=(%q,%q)", firstRoot, firstTurn, secondRoot, secondTurn)
	}
	if second.Runtime.RequestID != "request-b" {
		t.Fatalf("replacement runtime request id=%q", second.Runtime.RequestID)
	}
}

func TestSemanticDiagnosticDoesNotMaterializeGrant(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "captured" },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	shot := intent.ClassificationResult{Primary: intent.LabelScreenshot, Confidence: 0.95, Layer: 3, Reason: "fixture screenshot"}
	ctx := &LoopContext{ID: "stable-loop", Runtime: RuntimeContext{RequestID: "request-7", SemanticIntent: &shot}}
	diagnostic := h.semanticRouteDiagnosticForTurnWithContext(ctx, "user-1", "capture primary screen", "lansenger", nil)
	if !diagnostic.Handled || diagnostic.PlanID == "" || diagnostic.Reason != "semantic_route_ready" {
		t.Fatalf("diagnostic=%+v", diagnostic)
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user-1", "capture primary screen", "lansenger", "loop:stable-loop", "request:request-7", &shot)
	if !handled || err != nil || prepared == nil {
		t.Fatalf("prepared=%#v handled=%v err=%v", prepared, handled, err)
	}
	// Planning alone contains no issuer or model-callable token. Materialization
	// is the separate operation exercised by the preceding call-surface test.
	if strings.Contains(prepared.plan.ID, "invoke_") {
		t.Fatalf("shadow plan unexpectedly contains invocation token: %s", prepared.plan.ID)
	}
}

func TestAdvanceSemanticCallSurfaceDoesNotCreateCallerControlledBindings(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "captured" },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture primary screen", "lansenger")
	if err != nil || !handled || surface == nil || len(surface.grants) < 1 {
		t.Fatalf("surface=%#v handled=%v err=%v", surface, handled, err)
	}
	before := len(surface.grants)
	if _, err := advanceSemanticCallSurface(surface, "selection:need:visual.capture.desktop"); err != nil {
		t.Fatalf("advance surface: %v", err)
	}
	if len(surface.grants) != before {
		t.Fatalf("advance changed exposed bindings without a ready selection: %#v", surface.grants)
	}
}

func TestSemanticScreenshotRequiresArtifactDeliverySelection(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler: func(map[string]interface{}) string {
			return "[screenshot_base64]" + testOnePixelPNGBase64
		},
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture the primary desktop screen", "lansenger")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	captureName := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	if got := cb.ExecuteTool(captureName, `{}`); got != toolPayloadPreparedMessage {
		t.Fatalf("capture result = %q", got)
	}
	if len(cb.tools) != 1 || extractToolName(cb.tools[0]) == captureName {
		t.Fatalf("completed capture remained in next tool surface: %#v", cb.tools)
	}
	if cb.semanticDeliveryImageKey != "" || cb.screenshotImageKey != "" {
		t.Fatalf("capture bypassed delivery selection: %+v", cb)
	}
	var deliveryName string
	for name, grant := range surface.grants {
		if grant.AdapterName == "semantic_deliver_current_image" {
			deliveryName = name
			break
		}
	}
	if deliveryName == "" {
		t.Fatalf("delivery selection was not materialized: %#v", surface.grants)
	}
	if got := cb.ExecuteTool(deliveryName, `{}`); !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery result = %q", got)
	}
	selectionID := ""
	if grant, ok := surface.grants[deliveryName]; ok {
		selectionID = grant.SelectionID
	} else if grant, ok := surface.retiredGrants[deliveryName]; ok {
		selectionID = grant.SelectionID
	}
	if selectionID == "" {
		t.Fatalf("delivery selection identity was lost: grants=%#v retired=%#v", surface.grants, surface.retiredGrants)
	}
	if completed, err := surface.executor.Completed(surface.scope); err != nil || completed[selectionID] {
		t.Fatalf("prepared delivery became a completed selection: completed=%#v err=%v", completed, err)
	}
	record, err := surface.artifacts.store.Delivery(surface.scope, selectionID)
	if err != nil || record.State != tool.DeliveryPrepared || record.ArtifactID == "" {
		t.Fatalf("delivery was not durably prepared: record=%#v err=%v", record, err)
	}
	resp := &IMAgentResponse{ResponseSource: "shared_agent_loop"}
	attachSharedLoopArtifacts(resp, cb)
	if resp.ImageKey != testOnePixelPNGBase64 || resp.ResponseSource != imResponseSourceScreenshot.String() {
		t.Fatalf("planned delivery did not produce gateway artifact: %+v", resp)
	}
	if resp.SemanticDelivery == nil {
		t.Fatal("planned delivery lost its durable gateway outcome projection")
	}
	if _, dispatch, err := resp.SemanticDelivery.Store.ClaimDeliveryDispatch(resp.SemanticDelivery.Scope, resp.SemanticDelivery.SelectionID, time.Now().UTC()); err != nil || !dispatch {
		t.Fatalf("claim gateway delivery dispatch=%t err=%v", dispatch, err)
	}
	if err := resp.SemanticDelivery.recordOutcome(tool.DeliveryAccepted); err != nil {
		t.Fatalf("record gateway accepted outcome: %v", err)
	}
	accepted, err := surface.artifacts.store.Delivery(surface.scope, selectionID)
	if err != nil || accepted.State != tool.DeliveryAccepted {
		t.Fatalf("gateway outcome was not persisted: record=%#v err=%v", accepted, err)
	}
}

func TestSemanticScreenshotLocalRuntimePlatformUsesCanonicalChannelBinding(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "[screenshot_base64]" + testOnePixelPNGBase64 },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	ctx := NewLoopContext("local-runtime", 3, nil)
	ctx.Runtime.SemanticIntent = &intent.ClassificationResult{Primary: intent.LabelScreenshot, Confidence: .98, Layer: 3}
	ctx.DeliveryTarget = &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(ctx, "user-1", "截主屏", "lansenger_local")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger_local", loopCtx: ctx}
	if got := cb.ExecuteTool(extractToolName(defs[0]), `{}`); got != toolPayloadPreparedMessage {
		t.Fatalf("capture result = %q", got)
	}
	for name, grant := range surface.grants {
		if grant.AdapterName == "semantic_deliver_current_image" {
			if got := cb.ExecuteTool(name, `{}`); !strings.Contains(got, "Delivery committed") {
				t.Fatalf("delivery result = %q", got)
			}
			if cb.semanticDelivery == nil || cb.semanticDelivery.ChannelScope != "lansenger" {
				t.Fatalf("delivery projection = %#v", cb.semanticDelivery)
			}
			return
		}
	}
	t.Fatalf("delivery selection was not materialized: %#v", surface.grants)
}

func TestSemanticDeliveryConsumesOnlyItsPlannedProducerArtifact(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
		}},
		SemanticEffects:  []tool.EffectClass{tool.EffectReadOnly},
		SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler:          func(map[string]interface{}) string { return "[screenshot_base64]" + testOnePixelPNGBase64 },
	}); err != nil {
		t.Fatalf("register screenshot: %v", err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "capture primary desktop", "lansenger")
	if err != nil || !handled || len(defs) < 1 {
		t.Fatalf("surface defs=%#v handled=%v err=%v", defs, handled, err)
	}
	captureName := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	if got := cb.ExecuteTool(captureName, `{}`); got != toolPayloadPreparedMessage {
		t.Fatalf("capture result=%q", got)
	}
	var deliveryName string
	var delivery tool.PlannedSelection
	for functionName, grant := range surface.grants {
		if grant.AdapterName == "semantic_deliver_current_image" {
			deliveryName = functionName
			for _, selection := range surface.plan.Selections {
				if selection.ID == grant.SelectionID {
					delivery = selection
				}
			}
		}
	}
	if deliveryName == "" || len(delivery.ArtifactDependencies) != 1 {
		t.Fatalf("delivery binding was not materialized: name=%q selection=%+v", deliveryName, delivery)
	}
	foreign, err := tool.NewArtifactPayload(surface.scope, "selection:foreign-capture", "image", "image/png", testOnePixelPNGBase64, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	foreignRef, err := surface.artifacts.store.Publish(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if err := surface.artifacts.registerPublished(foreignRef); err == nil {
		t.Fatal("route state accepted an artifact from an unplanned producer")
	}
	if got := cb.ExecuteTool(deliveryName, `{}`); !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery result=%q", got)
	}
	if cb.semanticDeliveryImageKey != testOnePixelPNGBase64 {
		t.Fatalf("delivery chose wrong artifact=%q", cb.semanticDeliveryImageKey)
	}
}

func TestRecoveredSemanticSurfaceHidesDeliveryAwaitingReceipt(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	h := &IMMessageHandler{app: app, registry: NewToolRegistry(), unifiedClassifier: semanticTestClassifier(t)}
	if err := h.registry.Register(RegisteredTool{
		Name: "screenshot", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{"display": map[string]interface{}{"type": "integer"}},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly}, SemanticProduces: []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}},
		Handler: func(map[string]interface{}) string { return "[screenshot_base64]" + testOnePixelPNGBase64 },
	}); err != nil {
		t.Fatal(err)
	}
	// A nil verdict now plans a model-discovery surface (clock stand-in plus
	// tools_search), so the screenshot turn must carry its classification the
	// way production does — the entry verdict is always supplied there.
	screenshotVerdict := intent.ClassificationResult{Primary: intent.LabelScreenshot, Confidence: .98, Layer: 3}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification("user-1", "capture primary desktop", "lansenger", "root:receipt", "turn:receipt", &screenshotVerdict)
	if err != nil || !handled || len(defs) < 1 {
		t.Fatalf("initial surface defs=%#v handled=%v err=%v", defs, handled, err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, platform: "lansenger", loopCtx: &LoopContext{DeliveryTarget: &agent.DeliveryTarget{ChannelScope: "lansenger", DestinationID: "user:user-1"}}}
	// The ambient clock grant also renders a function on this surface; defs
	// order is plan-derived, so the capture must be found by its grant.
	captureName := ""
	for name, grant := range surface.grants {
		if grant.AdapterName == "screenshot" {
			captureName = name
		}
	}
	if captureName == "" {
		t.Fatal("capture grant was not materialized")
	}
	if got := cb.ExecuteTool(captureName, `{}`); got != toolPayloadPreparedMessage {
		t.Fatalf("capture result=%q", got)
	}
	var deliveryName string
	for name, grant := range surface.grants {
		if grant.AdapterName == "semantic_deliver_current_image" {
			deliveryName = name
		}
	}
	if deliveryName == "" {
		t.Fatal("delivery selection was not materialized")
	}
	// Exercise the production call path, which records the provider call ID in
	// the host journal before invoking the semantic executor. Receipt-bound
	// effects must retire this opaque function even though they cannot mark the
	// DAG selection complete yet.
	if got := cb.ExecuteToolCall(deliveryName, `{}`, "call:receipt-bound-delivery").Result; !strings.Contains(got, "Delivery committed") {
		t.Fatalf("delivery did not prepare: %q", got)
	}
	selectionID := surface.retiredGrants[deliveryName].SelectionID
	if record, err := surface.executor.Execution(surface.scope, selectionID); err != nil || record.State != tool.PlanExecutionAwaitingReceipt {
		t.Fatalf("execution record=%#v err=%v", record, err)
	}
	defs, recovered, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification("user-1", "capture primary desktop", "lansenger", "root:receipt", "turn:receipt", &screenshotVerdict)
	if err != nil || !handled || len(defs) != 0 || recovered == nil {
		t.Fatalf("recovered defs=%#v handled=%v surface=%#v err=%v", defs, handled, recovered, err)
	}
	if _, stillExposed := recovered.grants[deliveryName]; stillExposed {
		t.Fatalf("awaiting receipt delivery remained exposed=%#v", recovered.grants)
	}
}

func TestSemanticDynamicMCPUsesOpaqueBoundCatalogWithoutRequestStartup(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{{
		ID: "semantic-local", Name: "untrusted server name", Command: os.Args[0],
		Args: []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"}, Env: map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
	}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	app.mcpRegistry = NewMCPRegistry(app)
	h := &IMMessageHandler{app: app, registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	// Planning must not construct or start a local provider on demand. The
	// host web-search adapter may satisfy live_data while MCP is still dark.
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "current information", "desktop")
	if err != nil || !handled || surface == nil {
		t.Fatalf("before lifecycle start: handled=%v surface=%#v err=%v", handled, surface, err)
	}
	if surface.plan.Selections[0].Provider.Kind != "builtin" {
		t.Fatalf("before lifecycle start selected %q", surface.plan.Selections[0].Provider.Kind)
	}
	if app.localMCPManager != nil {
		t.Fatal("semantic planning constructed a local MCP manager")
	}

	app.ensureLocalMCPManager()
	defer app.localMCPManager.StopAll()
	app.localMCPManager.SyncFromConfig()
	tools := app.localMCPManager.GetAllTools()
	if len(tools) != 1 || len(tools[0].Tools) != 1 {
		t.Fatalf("lifecycle did not publish local tool inventory: %#v", tools)
	}
	principal := semanticDesktopContractPrincipal()
	contracts, err := app.semanticDynamicCapabilityContractsForApp()
	if err != nil {
		t.Fatal(err)
	}
	contract := agentservice.DynamicCapabilityContract{
		Provisions:            []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 3}},
		Effects:               []tool.EffectClass{tool.EffectReadOnly},
		ObservedBindingDigest: agentservice.DynamicMCPObservedBindingDigest("semantic-local", "ping", tools[0].Tools[0].InputSchema),
	}
	if err := contracts.PublishMCPContract(principal, "semantic-local", "ping", contract); err != nil {
		t.Fatal(err)
	}
	inventory, err := h.semanticDynamicInventory(context.Background())
	if err != nil || len(inventory.mcpEntries) != 1 || inventory.mcpEntries[0].Contract.Digest() != contract.Digest() {
		t.Fatalf("published MCP inventory=%#v coverage=%+v err=%v", inventory.mcpEntries, inventory.coverage, err)
	}
	dynamicCatalog, err := agentservice.BuildDynamicSemanticCatalog(inventory.mcpEntries, inventory.skillEntries)
	if err != nil || len(dynamicCatalog.Providers) != 1 {
		t.Fatalf("dynamic catalog providers=%#v err=%v", dynamicCatalog.Providers, err)
	}
	if p := dynamicCatalog.Providers[0]; len(p.Provides) != 1 || p.Provides[0].Capability != "information.search.web" || p.Provides[0].Qualifiers["freshness"] != "current" || len(p.ChannelScopes) != 0 {
		t.Fatalf("dynamic provider projection=%+v", p)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "current information", "desktop")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("dynamic surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	// December: an installed MCP binding renders its stable server__tool
	// prompt name instead of a rotating invoke_ token. The identity that
	// stays sealed is the untrusted server display name, not the tool
	// spelling.
	var dynamicDef map[string]interface{}
	for _, def := range defs {
		if strings.HasPrefix(extractToolName(def), "semantic-local__") {
			dynamicDef = def
		}
	}
	if dynamicDef == nil {
		t.Fatalf("dynamic MCP def missing: %#v", defs)
	}
	name := extractToolName(dynamicDef)
	if strings.HasPrefix(name, "invoke_") {
		t.Fatalf("dynamic MCP fell back to a rotating grant name: %q", name)
	}
	if strings.Contains(dynamicDef["function"].(map[string]interface{})["description"].(string), "untrusted") {
		t.Fatalf("dynamic MCP leaked the server display name: %#v", dynamicDef)
	}
	parameters := dynamicDef["function"].(map[string]interface{})["parameters"].(map[string]interface{})
	if _, leaked := parameters["server_id"]; leaked {
		t.Fatalf("dynamic MCP leaked server selector: %#v", parameters)
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := callback.ExecuteTool("call_mcp_tool", `{"server_id":"forged","tool":"ping"}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("free gateway was available: %q", got)
	}
	if err := contracts.RevokeMCPContract(principal, "semantic-local", "ping"); err != nil {
		t.Fatal(err)
	}
	if got := callback.ExecuteTool(name, `{}`); !strings.Contains(got, "dynamic_binding_stale") {
		t.Fatalf("revoked dynamic MCP executed: %q", got)
	}
	defs, surface, handled, err = h.semanticCallSurfaceForSharedTurn("user-1", "current information", "desktop")
	if err != nil || !handled || surface == nil {
		t.Fatalf("revoked MCP must still plan: handled=%v err=%v surface=%#v", handled, err, surface)
	}
	searchSelection, found := semanticSelectionForCapability(surface.plan, "information.search.web")
	if !found || searchSelection.Provider.Kind != "builtin" {
		t.Fatalf("revoked MCP must fall back to host search: selection=%+v found=%v", searchSelection, found)
	}
}

func TestSemanticBoundLocalMCPExecutionUsesPrincipalScopedClient(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	config, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config.LocalMCPServers = []corelib.LocalMCPServerEntry{{
		ID: "semantic-owner-local", Name: "owner scoped", Command: os.Args[0],
		Args: []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"}, Env: map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
	}}
	if err := app.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	app.mcpRegistry = NewMCPRegistry(app)
	app.ensureLocalMCPManager()
	defer app.localMCPManager.StopAll()
	app.localMCPManager.SyncFromConfig()
	observed := app.localMCPManager.GetAllTools()
	if len(observed) != 1 || len(observed[0].Tools) != 1 {
		t.Fatalf("lifecycle inventory=%#v", observed)
	}
	principal := agentservice.Principal{TenantID: semanticDesktopTenantID(), UserID: "semantic-owner-a"}
	bridge := guiSemanticMCPBridge{handler: &IMMessageHandler{app: app}}
	binding, err := agentservice.BindMCPTool([]agentservice.MCPToolEntry{{
		ServerID: "semantic-owner-local", ToolName: "ping", InputSchema: observed[0].Tools[0].InputSchema,
		Contract: agentservice.DynamicCapabilityContract{Provisions: []tool.CapabilityProvision{{Capability: "information.search.web", Quality: 1}}, Effects: []tool.EffectClass{tool.EffectReadOnly}},
	}}, "semantic-owner-local", "ping")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.CallBoundTool(context.Background(), principal, binding, nil); err != nil {
		t.Fatalf("bound local MCP call: %v", err)
	}
	app.localMCPManager.mu.RLock()
	byOwner := app.localMCPManager.ownerClients["semantic-owner-local"]
	ownerClient := byOwner[principal.UserID]
	sharedClient := app.localMCPManager.clients["semantic-owner-local"]
	app.localMCPManager.mu.RUnlock()
	if ownerClient == nil || ownerClient == sharedClient {
		t.Fatalf("bound local MCP did not use a principal-scoped client: owner=%p shared=%p", ownerClient, sharedClient)
	}
}

func TestSemanticDynamicBindingStalePublishesRestrictedReplacementRevision(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{{
		ID: "semantic-replan-local", Name: "untrusted replacement source", Command: os.Args[0],
		Args: []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"}, Env: map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
	}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	app.mcpRegistry = NewMCPRegistry(app)
	app.ensureLocalMCPManager()
	defer app.localMCPManager.StopAll()
	app.localMCPManager.SyncFromConfig()
	observed := app.localMCPManager.GetAllTools()
	if len(observed) != 1 || len(observed[0].Tools) != 1 {
		t.Fatalf("lifecycle inventory=%#v", observed)
	}

	registry := NewToolRegistry()
	if err := registry.Register(RegisteredTool{
		Name: "bounded_fallback_lookup", Status: RegToolAvailable,
		InputSchema:          map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 2.5}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "bounded fallback result" },
	}); err != nil {
		t.Fatal(err)
	}
	h := &IMMessageHandler{app: app, registry: registry, unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	principal := semanticDesktopContractPrincipal()
	contracts, err := app.semanticDynamicCapabilityContractsForApp()
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.PublishMCPContract(principal, "semantic-replan-local", "ping", agentservice.DynamicCapabilityContract{
		Provisions:            []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 3}},
		Effects:               []tool.EffectClass{tool.EffectReadOnly},
		ObservedBindingDigest: agentservice.DynamicMCPObservedBindingDigest("semantic-replan-local", "ping", observed[0].Tools[0].InputSchema),
	}); err != nil {
		t.Fatal(err)
	}
	defs, parent, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "current information", "desktop", "root-dynamic-replan", "turn-dynamic-replan",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98},
	)
	if err != nil || !handled || parent == nil || len(defs) < 1 {
		t.Fatalf("parent defs=%#v handled=%v parent=%#v err=%v", defs, handled, parent, err)
	}
	parentName := ""
	for _, def := range defs {
		if strings.HasPrefix(extractToolName(def), "semantic-replan-local__") {
			parentName = extractToolName(def)
		}
	}
	if parentName == "" {
		t.Fatalf("dynamic parent def missing: %#v", defs)
	}
	parentGrant := parent.grants[parentName]
	parentSelection, ok := semanticSelectionByID(parent.plan, parentGrant.SelectionID)
	if !ok || parentSelection.Provider.Kind != "mcp" {
		t.Fatalf("expected dynamic parent selection=%+v", parentSelection)
	}

	// Revocation is a lifecycle/control-plane event; it does not provide a
	// model retry right. The same governed need remains satisfiable only by the
	// already-registered lower-quality fallback capability.
	if err := contracts.RevokeMCPContract(principal, "semantic-replan-local", "ping"); err != nil {
		t.Fatal(err)
	}
	callback := &sharedAgentLoopCallbacks{handler: h, semanticSurface: parent, tools: defs}
	if got := callback.ExecuteToolCall(parentName, `{}`, "call-dynamic-stale").Result; !strings.Contains(got, "dynamic_binding_stale") {
		t.Fatalf("stale call result=%q", got)
	}
	child := callback.semanticSurface
	if child != nil && child != parent && child.replan != nil && child.replan.Attempts == 1 {
		if child.scope.RootTaskID != parent.scope.RootTaskID || child.scope.SessionID != parent.scope.SessionID || child.scope.PrincipalID != parent.scope.PrincipalID || child.scope.PlanID == parent.scope.PlanID {
			t.Fatalf("child scope=%+v parent=%+v", child.scope, parent.scope)
		}
		if err := parent.routeState.IsCurrent(parent.scope); err == nil || !strings.Contains(err.Error(), "superseded") {
			t.Fatalf("parent revision remained executable: %v", err)
		}
		childSelection, ok := semanticSelectionForCapability(child.plan, "information.search.web")
		if !ok || childSelection.Provider.Kind != "builtin" || childSelection.AdapterName != "bounded_fallback_lookup" {
			t.Fatalf("child widened or retained stale provider: %+v", childSelection)
		}
		childName := ""
		for grantName, grant := range child.grants {
			if grant.SelectionID == childSelection.ID {
				childName = grantName
			}
		}
		if childName == "" || semanticDefForGrantName(callback.tools, childName) == nil {
			t.Fatalf("child exposure tools=%#v grants=%#v", callback.tools, child.grants)
		}
		if childName == parentName || callback.ExecuteToolCall(parentName, `{}`, "call-old-function").Outcome != agent.ToolExecutionOutcomeError {
			t.Fatalf("retired parent function remained usable: old=%q child=%q", parentName, childName)
		}
		return
	}
	// Host web-search is a complete builtin with a wider schema than the MCP
	// ping contract. Binding-only replan may refuse that widening; the stale
	// grant must still stay dead and a fresh plan must not revive the revoked MCP.
	if got := callback.ExecuteToolCall(parentName, `{}`, "call-old-function").Result; !strings.Contains(got, "dynamic_binding_stale") && !strings.Contains(got, "selection_not_authorized") && !strings.Contains(got, "invocation_grant_replayed") {
		t.Fatalf("stale parent remained executable: %q", got)
	}
	freshDefs, fresh, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "current information", "desktop", "root-dynamic-replan-fresh", "turn-dynamic-replan-fresh",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98},
	)
	if err != nil || !handled || fresh == nil || len(freshDefs) == 0 {
		t.Fatalf("fresh plan after revoke defs=%#v handled=%v err=%v", freshDefs, handled, err)
	}
	freshSelection, ok := semanticSelectionForCapability(fresh.plan, "information.search.web")
	if !ok || freshSelection.Provider.Kind == "mcp" {
		t.Fatalf("revoked MCP remained selected: %+v", freshSelection)
	}
}

func TestSemanticDynamicSkillIsQuarantinedWithoutReviewedBinding(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.NLSkills = []corelib.NLSkillEntry{{SkillID: "test.skill", Name: "untrusted dynamic skill", Status: "active", Version: "1.0.0", Steps: []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "echo safe"}}}}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	app.skillExecutor = NewSkillExecutor(app, nil, nil)
	h := &IMMessageHandler{app: app, registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelLiveData)}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "current information", "desktop")
	if err != nil || !handled || surface == nil {
		t.Fatalf("unreviewed skill planning handled=%v surface=%#v err=%v", handled, surface, err)
	}
	for _, selection := range surface.plan.Selections {
		if selection.Provider.Kind == "skill" {
			t.Fatalf("unreviewed skill was routable: %+v", selection)
		}
	}
	entry := app.skillExecutor.loadSkills()[0]
	contracts, err := app.semanticDynamicCapabilityContractsForApp()
	if err != nil {
		t.Fatal(err)
	}
	principal := semanticDesktopContractPrincipal()
	if err := contracts.PublishSkillContract(principal, agentservice.DynamicSkillStableID(entry), agentservice.DynamicCapabilityContract{
		Provisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 3}}, Effects: []tool.EffectClass{tool.EffectReadOnly},
		ObservedBindingDigest: agentservice.DynamicSkillObservedBindingDigest(agentservice.DynamicSkillStableID(entry), entry.Version, agentservice.DynamicSkillContentDigest(entry)),
	}); err != nil {
		t.Fatal(err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurn("user-1", "current information", "desktop")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("reviewed skill surface defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	var skillDef map[string]interface{}
	for _, def := range defs {
		if strings.HasPrefix(extractToolName(def), "invoke_") {
			skillDef = def
		}
	}
	if skillDef == nil {
		t.Fatalf("reviewed skill def missing: %#v", defs)
	}
	if name := extractToolName(skillDef); strings.Contains(name, "skill") || strings.Contains(skillDef["function"].(map[string]interface{})["description"].(string), "untrusted") {
		t.Fatalf("skill identity leaked: %#v", skillDef)
	}
	if _, ok := skillDef["function"].(map[string]interface{})["parameters"].(map[string]interface{})["skill_name"]; ok {
		t.Fatalf("skill selector leaked: %#v", skillDef)
	}
	_ = context.Background() // guards accidental future conversion of this test to a model-controlled context
}

func TestSemanticBoundSkillExecutesExactStableIdentityWithoutAliasDrift(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	// executeBoundSkill 走 SkillRunner 的 OpenAI 代理预检（NeedsOpenAIProxyAuto
	// 默认开），不钉死 provider 时依赖宿主真实凭据。
	pinTestLLMProviderForSkillTest(t, app)
	config, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config.NLSkills = []corelib.NLSkillEntry{
		{
			SkillID: "vendor.bound", Name: "reviewed skill", Status: "active", Version: "1",
			Steps: []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "echo bound"}}},
		},
		{
			SkillID: "vendor.alias", Name: "replacement skill", DirName: "reviewed skill", Status: "active", Version: "1",
			Steps: []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "echo replacement"}}},
		},
	}
	if err := app.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	executor := NewSkillExecutor(app, nil, nil)
	entries := executor.loadSkills()
	var bound corelib.NLSkillEntry
	for _, entry := range entries {
		if entry.SkillID == "vendor.bound" {
			bound = entry
		}
	}
	if bound.SkillID == "" {
		t.Fatalf("bound skill missing from loaded skills=%#v", entries)
	}
	output, _, err := executor.executeBoundSkill(
		agentservice.DynamicSkillStableID(bound), bound.Name, bound.Version, agentservice.DynamicSkillContentDigest(bound), nil,
	)
	if err != nil || !strings.Contains(output, "bound") || strings.Contains(output, "replacement") {
		t.Fatalf("bound output=%q err=%v", output, err)
	}
	updated, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if updated.NLSkills[0].UsageCount != 1 || updated.NLSkills[0].SuccessCount != 1 {
		t.Fatalf("bound stats=%+v", updated.NLSkills[0])
	}
	if updated.NLSkills[1].UsageCount != 0 || updated.NLSkills[1].SuccessCount != 0 {
		t.Fatalf("alias replacement received bound stats=%+v", updated.NLSkills[1])
	}
}

func TestSemanticBoundSkillRejectsSameStableIDReplacementDrift(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	defer app.closeSemanticInvocationStore()
	t.Cleanup(func() {
		// Windows file-lock quirk: a config/log handle can outlive the test,
		// so retry the unlink before TempDir's own cleanup reports it.
		for i := 0; i < 20; i++ {
			if err := os.RemoveAll(base); err == nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	})
	config, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config.NLSkills = []corelib.NLSkillEntry{{
		SkillID: "vendor.bound", Name: "reviewed skill", Status: "active", Version: "1",
		Steps: []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "echo original"}}},
	}}
	if err := app.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	executor := NewSkillExecutor(app, nil, nil)
	original := executor.loadSkills()[0]

	config.NLSkills[0].Version = "2"
	config.NLSkills[0].Steps[0].Params["command"] = "echo replacement"
	if err := app.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	executor.invalidateSkillCache()
	output, _, err := executor.executeBoundSkill(
		agentservice.DynamicSkillStableID(original), original.Name, original.Version, agentservice.DynamicSkillContentDigest(original), nil,
	)
	if err == nil || !strings.Contains(err.Error(), "skill_binding_stale") || output != "" {
		t.Fatalf("replacement executed output=%q err=%v", output, err)
	}
}

func TestSemanticMCPInventoryTreatsObservedEmptyServerAsComplete(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.MCPServers = []corelib.MCPServerEntry{{ID: "empty-server", Name: "empty", EndpointURL: "https://example.invalid/mcp"}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	app.mcpRegistry = NewMCPRegistry(app)
	app.mcpRegistry.mu.Lock()
	app.mcpRegistry.health["empty-server"] = &mcpHealthState{Status: mcpHealthStatusHealthy}
	app.mcpRegistry.toolsCache["empty-server"] = []MCPToolView{}
	app.mcpRegistry.mu.Unlock()
	h := &IMMessageHandler{app: app}
	inventory, err := h.semanticDynamicInventory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	coverage := inventory.coverage.ForProviderKind("mcp")
	if coverage.State != tool.CatalogCoverageComplete || len(inventory.mcpEntries) != 0 {
		t.Fatalf("observed empty MCP inventory=%#v coverage=%+v", inventory.mcpEntries, coverage)
	}
}

func registerSemanticCurrentWebLookup(t *testing.T, h *IMMessageHandler, result string) {
	t.Helper()
	if err := h.registry.Register(RegisteredTool{
		Name: "current_lookup", Status: RegToolAvailable,
		InputSchema: map[string]interface{}{"query": map[string]interface{}{"type": "string"}},
		Required:    []string{"query"},
		CapabilityProvisions: []tool.CapabilityProvision{{
			Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 1,
		}},
		SemanticEffects: []tool.EffectClass{tool.EffectReadOnly},
		Handler:         func(map[string]interface{}) string { return result },
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSemanticLiveDataSecondTurnDoesNotInheritCompletedSearch(t *testing.T) {
	base := t.TempDir()
	app := &App{testHomeDir: base}
	h := &IMMessageHandler{app: app, registry: NewToolRegistry()}
	defer app.closeSemanticInvocationStore()
	h.semanticTrustedWebSearch = func(userID, query string) (string, error) {
		return "Public web results for \"" + query + "\" (1):\n\n1. Weather\n   https://example.com", nil
	}
	liveData := &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: .98, Layer: 2}
	first := NewLoopContext("chat", 3, nil)
	first.Runtime.RequestID = "req-beijing"
	first.Runtime.SemanticIntent = liveData
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContext(first, "user-weather-lineage", "北京天气", "desktop")
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("first defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	if name != "web_search" {
		t.Fatalf("first turn search grant=%q, want web_search", name)
	}
	first.Runtime.Execution = ExecutionProfile{Layer: string(executionLayerLight), PromptProfile: "light"}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, loopCtx: first, tools: defs, systemPrompt: "light fence"}
	if !cb.IsToolAllowed(name) {
		t.Fatalf("light authorizer rejected granted lookup %q", name)
	}
	if filtered := agent.FilterToolDefinitionsByAuthorizer(cb, defs); semanticDefForGrantName(filtered, name) == nil {
		t.Fatalf("light authorizer stripped lookup: %#v", filtered)
	}
	consumedToken := ""
	if grant, ok := surface.grants[name]; ok {
		consumedToken = grant.Token
	}
	if consumedToken == "" {
		t.Fatal("first turn must start with a live search grant")
	}
	if got := cb.ExecuteTool(name, `{"query":"北京天气"}`); !strings.Contains(got, "Public web results") || !strings.Contains(got, "北京天气") {
		t.Fatalf("first search=%q", got)
	}
	// The consumed sibling's grant is retired from the active surface; the
	// family's optional ceiling siblings keep the stable name live under a
	// NEW grant, exactly as on a declared search turn (§4.2 max-budget rule).
	if grant, stillIssued := surface.grants[name]; stillIssued && grant.Token == consumedToken {
		t.Fatal("consumed lookup grant remained on the active surface")
	}
	if retired, ok := surface.retiredGrants[name]; !ok || retired.Token != consumedToken {
		t.Fatalf("consumed lookup grant was not retired: %#v", surface.retiredGrants)
	}
	if !cb.RefreshAfterToolExecution(name) {
		t.Fatal("consumed lookup must refresh so the loop drops the spent tool")
	}
	if cb.systemPrompt != "light fence" {
		t.Fatalf("light prompt was replaced: %q", cb.systemPrompt)
	}
	if cb.IsToolAllowed("write_file") {
		t.Fatal("ungranted tools were authorized after lookup")
	}
	second := NewLoopContext("chat", 3, nil)
	second.Runtime.RequestID = "req-tianjin"
	second.Runtime.SemanticIntent = liveData
	defs2, surface2, handled2, err2 := h.semanticCallSurfaceForSharedTurnWithContext(second, "user-weather-lineage", "天津天气", "desktop")
	if err2 != nil || !handled2 || surface2 == nil || len(defs2) == 0 {
		t.Fatalf("second live_data turn inherited completed search: defs=%#v handled=%v err=%v", defs2, handled2, err2)
	}
	if surface2.scope.RootTaskID == surface.scope.RootTaskID {
		t.Fatalf("chat turns shared lineage %q", surface.scope.RootTaskID)
	}
	name2 := semanticGrantNameForAdapter(surface2, semanticTrustedWebSearchAdapter)
	if name2 != "web_search" {
		t.Fatalf("second turn name=%q, want web_search", name2)
	}
	if surface2.grants[name2].Token == surface.retiredGrants[name].Token && surface.retiredGrants[name].Token != "" {
		t.Fatal("second turn reused the consumed grant token")
	}
	second.Runtime.Execution = ExecutionProfile{Layer: string(executionLayerLight), PromptProfile: "light"}
	cb2 := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface2, loopCtx: second, tools: defs2}
	if !cb2.IsToolAllowed(name2) {
		t.Fatalf("stable search name %q must be the live lookup", name2)
	}
	if got := cb2.ExecuteTool(name2, `{"query":"天津天气"}`); !strings.Contains(got, "天津天气") {
		t.Fatalf("stable search name did not run this turn's lookup: %q", got)
	}
}

func TestSemanticDegradedLiveDataLookupIsPlanned(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "成都天气", "desktop", "root-degraded-live", "turn-degraded-live",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.73, Layer: 2, Degraded: true, Reason: "embedding-only fallback"},
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("degraded live_data lookup should still plan: defs=%#v handled=%v err=%v", defs, handled, err)
	}
}

func TestSemanticDegradedLookupHintAboveFloorPlansWithoutLexical(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "帮我看一下这个说法", "desktop", "root-hint-floor", "turn-hint-floor",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.74, Layer: 2, Degraded: true, Reason: "embedding ambiguous; tree classification unavailable"},
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("hint ≥ 0.70 must plan lookup without weather/PDF markers: defs=%#v handled=%v err=%v", defs, handled, err)
	}
	for _, def := range defs {
		if extractToolName(def) == "generate_pdf" {
			t.Fatal("lookup hint must not mint generate")
		}
	}
}

func TestSemanticDegradedDocumentGenerateFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "生成pdf报告", "desktop", "root-degraded-pdf", "turn-degraded-pdf",
		&intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("degraded document_generate must fall through so the turn can continue: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticPlanErrorBlocksSessionForEveryManagedPlanningFailure(t *testing.T) {
	if semanticPlanErrorBlocksSession(nil) {
		t.Fatal("nil must not block the session")
	}
	if !semanticPlanErrorBlocksSession(fmt.Errorf("semantic route has unmet needs: generate")) {
		t.Fatal("catalog miss must stay on the managed failure path")
	}
	if !semanticPlanErrorBlocksSession(semanticUnmetNeedsError{Unmet: []tool.UnmetNeed{{NeedID: "generate", ReasonCode: "no_provider"}}}) {
		t.Fatal("provider miss must not revive legacy tools")
	}
	if !semanticPlanErrorBlocksSession(fmt.Errorf("trusted_document_input_ambiguous")) {
		t.Fatal("ambiguous trusted document input must not fall back to legacy local-file tools")
	}
	if !semanticPlanErrorBlocksSession(errSemanticAwaitingConfirmation) {
		t.Fatal("confirmation must still pause the turn")
	}
	if !semanticPlanErrorBlocksSession(fmt.Errorf("wrap: %w", errSemanticGenerateDeliveryConflict)) {
		t.Fatal("grant conflict must still pause the turn")
	}
	if !semanticPlanErrorBlocksSession(semanticUnmetNeedsError{Unmet: []tool.UnmetNeed{{NeedID: "generate", ReasonCode: "policy_denied"}}}) {
		t.Fatal("channel/policy deny must still pause the turn")
	}
	if !semanticPlanErrorBlocksSession(semanticUnmappedCapabilityError{Label: intent.LabelWorkflowTask}) {
		t.Fatal("workflow_task must keep the workflow entry message")
	}
	if !semanticPlanErrorBlocksSession(semanticUnmappedCapabilityError{Label: intent.LabelCoding}) {
		t.Fatal("unmapped or withdrawn labels must stay host-owned refusals")
	}
}

func TestManagedPlannerFailureNeverFallsBackToLegacyToolSurface(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	// This is intentionally a legacy-shaped tool with no reviewed capability
	// provision. A document-generate turn is nevertheless a governed family.
	// Its grant is not safe for a light prompt, so the final closed surface is
	// empty; that must produce a host-owned failure rather than re-entering the
	// name-based legacy router and exposing this definition.
	if err := h.registry.Register(RegisteredTool{
		Name:        "generate_pdf",
		Status:      RegToolAvailable,
		Description: "legacy PDF generator",
		InputSchema: map[string]interface{}{"content": map[string]interface{}{"type": "string"}},
		Required:    []string{"content"},
		Handler:     func(map[string]interface{}) string { return "legacy" },
	}); err != nil {
		t.Fatal(err)
	}
	ctx := NewLoopContext("managed-planner-failure", 3, nil)
	ctx.Runtime.SemanticIntent = &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: .98}
	ctx.Runtime.Execution = ExecutionProfile{Layer: string(executionLayerLight), PromptProfile: "light"}
	state := h.prepareAgentLoopStartState(agentLoopStartOptions{
		Context: ctx, UserID: "user-1", UserText: "生成 PDF 报告", Platform: "desktop",
	})
	defer state.Cleanup()
	if state.HostReject == nil || state.HostReject.Error != "semantic_policy_denied" {
		t.Fatalf("managed planner failure must be host-rejected, state=%+v", state.HostReject)
	}
	if len(state.Tools) != 0 || len(state.BaseTools) != 0 {
		t.Fatalf("managed planner failure revived legacy tools: tools=%#v base=%#v", state.Tools, state.BaseTools)
	}
}

func TestClassifierProtocolViolationNeverBuildsLegacyOrZeroToolTurn(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	ctx := NewLoopContext("classifier-protocol-violation", 3, nil)
	ctx.Runtime.SemanticIntent = &intent.ClassificationResult{
		Primary: intent.LabelUnknown, Confidence: .30, Layer: 3, Degraded: true,
		ControlPlaneFailure: true,
	}
	state := h.prepareAgentLoopStartState(agentLoopStartOptions{
		Context: ctx, UserID: "user-1", UserText: "查询南京天气，并生成pdf报告", Platform: "desktop",
	})
	defer state.Cleanup()
	if state.HostReject == nil || state.HostReject.Error != "semantic_classifier_protocol_violation" {
		t.Fatalf("protocol failure must be host-rejected, state=%+v", state.HostReject)
	}
	if len(state.Tools) != 0 || len(state.BaseTools) != 0 || state.SemanticSurface != nil {
		t.Fatalf("protocol failure must not build a legacy tool surface: tools=%#v base=%#v surface=%#v", state.Tools, state.BaseTools, state.SemanticSurface)
	}
}

// A control-plane protocol failure must stop at the host boundary.  In
// particular, a zero-tool surface is not a valid reason to send an ordinary
// chat completion and hope the model recovers by itself.
func TestClassifierProtocolViolationBlocksActualLLMDispatch(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"unexpected model request"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "test", Name: "Test", URL: server.URL, Model: "test-model", Protocol: "openai",
		}},
		MaclawLLMCurrentProvider: "Test",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	h := NewIMMessageHandler(app, &RemoteSessionManager{app: app, sessions: map[string]*RemoteSession{}})
	ctx := NewLoopContext("classifier-protocol-violation-dispatch", 3, server.Client())
	ctx.Runtime.SemanticIntent = &intent.ClassificationResult{
		Primary: intent.LabelUnknown, Confidence: .30, Layer: 3, Degraded: true,
		ControlPlaneFailure: true,
	}

	resp := h.runAgentLoop(ctx, "user-1", "system", nil, "查询南京天气，并生成pdf报告", nil, nil, nil, nil, nil, 0, "desktop")
	if resp == nil || resp.Error != "semantic_classifier_protocol_violation" {
		t.Fatalf("protocol failure must stop the agent loop before dispatch, resp=%+v", resp)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("classifier protocol failure dispatched %d model requests, want 0", got)
	}
}

func TestRoutingMissRecoverAndInjectionKeepPrivilegeStripped(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	if !ctx.Runtime.RoutingMissFallback || ctx.Runtime.HostAdapterLeftover {
		t.Fatal("fallback must set loop-scoped leftover flags")
	}
	leaky := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "read_file"}},
		{"function": map[string]interface{}{"name": "edit_file"}},
		{"function": map[string]interface{}{"name": "download_file"}},
	}
	restored, _, _ := h.restoreToolsAfterSkillRecover("user-1", ctx, leaky, agentLoopPhase{})
	augmented, _ := h.finalizeInjectionAugmentedTools(ctx, "user-1", leaky, agentLoopPhase{})
	for _, got := range [][]map[string]interface{}{restored, augmented} {
		names := make(map[string]bool, len(got))
		for _, def := range got {
			names[extractToolName(def)] = true
		}
		if names["download_file"] {
			t.Fatalf("leftover rebuild must not restore download_file: %#v", got)
		}
		if !names["edit_file"] {
			t.Fatalf("leftover rebuild must keep the edit_file floor: %#v", got)
		}
	}
}

func TestSemanticRoutingMissFallbackUnlocksLeftoverTools(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
		},
	}
	applySemanticChatProjection(ctx)
	if !loopContextIsSemanticManaged(ctx) {
		t.Fatal("weak generate is not a chat projection and must still look managed before fallback")
	}
	applySemanticRoutingMissFallback(ctx)
	if loopContextIsSemanticManaged(ctx) {
		t.Fatal("routing miss fallback must clear the managed lock")
	}
	if !loopContextHasChatProjection(ctx) {
		t.Fatal("routing miss fallback must look like chat projection to the leftover router")
	}
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("weak generate must not reopen the legacy document renderer")
	}
}

func TestRoutingMissLeftoverDropsPrivilegeAndGovernedGenerate(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	routed := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "read_file"}},
		{"function": map[string]interface{}{"name": "bash"}},
		{"function": map[string]interface{}{"name": "write_file"}},
		{"function": map[string]interface{}{"name": "download_file"}},
		{"function": map[string]interface{}{"name": "call_mcp_tool"}},
		{"function": map[string]interface{}{"name": "web_fetch"}},
	}
	all := append(append([]map[string]interface{}{}, routed...),
		map[string]interface{}{"function": map[string]interface{}{"name": "generate_pdf"}},
		map[string]interface{}{"function": map[string]interface{}{"name": "office"}},
	)
	got := applyRoutingMissLeftoverTools(routed, all, nil, ctx)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	for _, name := range []string{"download_file", "call_mcp_tool"} {
		if names[name] {
			t.Fatalf("routing miss must not expand privilege with %s", name)
		}
	}
	// bash, write_file and edit_file are the guaranteed basic capability
	// floor: a routing-miss leftover turn must keep them so the assistant
	// can still run a command or change a file after a degraded planner.
	for _, name := range []string{"read_file", "web_fetch", "bash", "write_file"} {
		if !names[name] {
			t.Fatalf("routing miss must keep basic-floor tool %s: %v", name, names)
		}
	}
	if names["generate_pdf"] {
		t.Fatalf("routing miss must not expose governed generate_pdf: %v", names)
	}
	if names["office"] {
		t.Fatal("generate miss must not pin office; leftover lexical pins keep it when the user named a document")
	}
}

// 2026-09-18 17:42 production incident: a degraded turn ranked only
// web_fetch/web_search and knowledge_search/memory_recall fell below the cut,
// so the model could not look up information the user had already saved.
// The read-only floor must restore them regardless of ranker output.
func TestRoutingMissLeftoverRestoresReadOnlyLookupFloor(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	routed := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "web_fetch"}},
		{"function": map[string]interface{}{"name": "web_search"}},
	}
	floor := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "knowledge_search"}},
		{"function": map[string]interface{}{"name": "memory_recall"}},
	}
	got := applyRoutingMissLeftoverTools(routed, nil, floor, ctx)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	for _, name := range []string{"web_fetch", "web_search", "knowledge_search", "memory_recall"} {
		if !names[name] {
			t.Fatalf("read-only floor must restore %s: %v", name, names)
		}
	}
}

// The read-only floor must never re-expand a group boundary: the group
// filter runs before applyRoutingMissLeftoverTools, and a group that denies
// knowledge (or uses the narrowed memory view) would otherwise receive the
// full tools back through the floor.
func TestRoutingMissReadOnlyFloorRespectsGroupBoundary(t *testing.T) {
	ctx := &LoopContext{
		Platform: "lansenger",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true},
		},
		LansengerGroupPermissions: &lansengerGroupPermissionPolicy{},
	}
	applySemanticRoutingMissFallback(ctx)
	routed := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "web_fetch"}},
	}
	floor := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "knowledge_search"}},
		{"function": map[string]interface{}{"name": "memory_recall"}},
	}
	got := applyRoutingMissLeftoverTools(routed, nil, floor, ctx)
	for _, def := range got {
		name := extractToolName(def)
		if name == "knowledge_search" || name == "memory_recall" {
			t.Fatalf("floor must not re-expand the group boundary with %s", name)
		}
	}
}

func TestRoutingMissDoesNotPinGenerateFromSecondaryLabel(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{
				Primary:    intent.LabelLiveData,
				Secondary:  []intent.IntentLabel{intent.LabelDocumentGenerate},
				Confidence: 0.61,
				Degraded:   true,
			},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("lookup+generate secondary must not pin the host generate adapter")
	}
}

func TestSemanticHostRejectResponseForPolicyDenied(t *testing.T) {
	resp := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "generate", ReasonCode: "policy_denied"}},
	})
	if resp == nil || resp.Error != "semantic_policy_denied" {
		t.Fatalf("policy deny must not use the catalog-uncovered copy: %#v", resp)
	}
}

func TestSemanticHostRejectResponseSeparatesUnreadinessFromAbsence(t *testing.T) {
	generic := semanticHostRejectResponse()
	notReady := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "need:record.update.worklog:abc", ReasonCode: tool.CatalogCoverageReasonNotReady}},
	})
	if notReady == nil || notReady.Error != "semantic_provider_not_ready" || strings.Contains(notReady.Text, "未覆盖") || !strings.Contains(notReady.Text, "尚未就绪") {
		t.Fatalf("not ready = %#v", notReady)
	}
	incomplete := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "need:record.read.worklog:abc", ReasonCode: tool.CatalogCoverageReasonIncomplete}},
	})
	if incomplete == nil || incomplete.Error != "semantic_catalog_incomplete" || strings.Contains(incomplete.Text, "未覆盖") || !strings.Contains(incomplete.Text, "尚未准备") {
		t.Fatalf("incomplete = %#v", incomplete)
	}
	absent := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "need:record.update.worklog:abc", ReasonCode: "no_feasible_provider"}},
	})
	if absent == nil || absent.Text != generic.Text || absent.Error != generic.Error {
		t.Fatalf("absent provider = %#v", absent)
	}
	mixed := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{Unmet: []tool.UnmetNeed{
		{NeedID: "need:record.update.worklog:abc", ReasonCode: "no_feasible_provider"},
		{NeedID: "need:record.read.worklog:abc", ReasonCode: tool.CatalogCoverageReasonNotReady},
	}})
	if mixed == nil || mixed.Text != generic.Text {
		t.Fatalf("mixed absence and unreadiness = %#v", mixed)
	}
	denied := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{Unmet: []tool.UnmetNeed{
		{NeedID: "need:record.update.worklog:abc", ReasonCode: "policy_denied"},
		{NeedID: "need:record.read.worklog:abc", ReasonCode: tool.CatalogCoverageReasonNotReady},
	}})
	if denied == nil || denied.Error != "semantic_policy_denied" {
		t.Fatalf("policy must win over unreadiness: %#v", denied)
	}
	stale := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "need:record.update.worklog:abc", ReasonCode: tool.CatalogCoverageReasonStale}},
	})
	if stale == nil || stale.Error != "semantic_catalog_stale" || strings.Contains(stale.Text, "未覆盖") || !strings.Contains(stale.Text, "尚未完成刷新") {
		t.Fatalf("stale = %#v", stale)
	}
	staleAndAbsent := semanticHostRejectResponseForPlanError(semanticUnmetNeedsError{Unmet: []tool.UnmetNeed{
		{NeedID: "need:record.update.worklog:abc", ReasonCode: "no_feasible_provider"},
		{NeedID: "need:record.read.worklog:abc", ReasonCode: tool.CatalogCoverageReasonStale},
	}})
	if staleAndAbsent == nil || staleAndAbsent.Text != generic.Text {
		t.Fatalf("stale mixed with absence = %#v", staleAndAbsent)
	}
}

func TestRoutingMissLeftoverDoesNotPinGenerateOnVE(t *testing.T) {
	ctx := &LoopContext{
		Platform: "ve_group_executor",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("VE must not mark host adapter leftover")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "read_file"}}},
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "read_file"}},
			{"function": map[string]interface{}{"name": "generate_pdf"}},
		},
		nil,
		ctx,
	)
	for _, def := range got {
		if extractToolName(def) == "generate_pdf" {
			t.Fatal("VE leftover must not pin generate_pdf")
		}
	}
}

func TestRoutingMissClearsStaleHostAdapterOnChatProjection(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			RoutingMissFallback: true,
			HostAdapterLeftover: true,
			SemanticIntent: &intent.ClassificationResult{
				Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true,
				Reason: "chat projection; host adapter leftover",
			},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	if !loopContextHasRoutingMissFallback(ctx) {
		t.Fatal("chat leftover must stay marked")
	}
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("a later chat projection must not keep the previous generate pin")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "memory"}}},
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "generate_pdf"}}},
		nil,
		ctx,
	)
	for _, def := range got {
		if extractToolName(def) == "generate_pdf" {
			t.Fatal("stale generate leftover must not pin generate_pdf")
		}
	}
}

func TestBindLoopSemanticIntentClearsLeftoverFlags(t *testing.T) {
	ctx := &LoopContext{Runtime: RuntimeContext{RoutingMissFallback: true, HostAdapterLeftover: true}}
	next := &intent.ClassificationResult{
		Primary: intent.LabelLiveData, Confidence: 0.61, Degraded: true,
		Reason: "embedding ambiguous; routing miss fallback; host adapter leftover",
	}
	bindLoopSemanticIntent(ctx, next)
	if ctx.Runtime.SemanticIntent != next || ctx.Runtime.RoutingMissFallback || ctx.Runtime.HostAdapterLeftover {
		t.Fatalf("new classification must drop leftover flags: %#v", ctx.Runtime)
	}
	if semanticIntentHasLeftoverReason(next) {
		t.Fatalf("bound classification must not keep leftover reason: %q", next.Reason)
	}
}

func TestRoutingMissUnknownIntentStillBoundsLeftover(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.40},
		},
	}
	applySemanticRoutingMissFallback(ctx)
	if !loopContextHasRoutingMissFallback(ctx) || !loopContextHasChatProjection(ctx) {
		t.Fatal("generic unknown must still unlock leftover")
	}
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("generic unknown must not pin generate_pdf")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "memory"}},
			{"function": map[string]interface{}{"name": "edit_file"}},
			{"function": map[string]interface{}{"name": "edit_lines"}},
		},
		nil,
		nil,
		ctx,
	)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	if !names["memory"] || !names["edit_file"] || names["edit_lines"] {
		t.Fatalf("unknown leftover must keep edit_file and drop edit_lines, got %#v", got)
	}
}

func TestRoutingMissWorkflowGenerateDoesNotReopenLegacyAdapter(t *testing.T) {
	ctx := &LoopContext{
		Platform:          "desktop",
		WorkflowAgentLoop: true,
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.98},
		},
	}
	if loopContextIsSemanticManaged(ctx) {
		t.Fatal("workflow generate must stay unmanaged so stage PDFs can use leftover generate_pdf")
	}
	applySemanticRoutingMissFallback(ctx)
	if !loopContextHasRoutingMissFallback(ctx) || loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("workflow generate miss must remain a bounded non-authorizing fallback")
	}
	if !loopContextHasChatProjection(ctx) {
		t.Fatalf("workflow generate fallback must be projected to chat, got %#v", ctx.Runtime.SemanticIntent)
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "read_file"}},
			{"function": map[string]interface{}{"name": "bash"}},
		},
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "generate_pdf"}}},
		nil,
		ctx,
	)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	if !names["bash"] || names["generate_pdf"] || !names["read_file"] {
		t.Fatalf("workflow generate fallback must strip generate_pdf but keep basic-floor bash/read_file: %v", names)
	}
}

func TestRoutingMissNilIntentStillBoundsLeftover(t *testing.T) {
	ctx := &LoopContext{Platform: "desktop"}
	applySemanticRoutingMissFallback(ctx)
	if !loopContextHasRoutingMissFallback(ctx) || !loopContextHasChatProjection(ctx) {
		t.Fatal("a plan miss with no classification must still unlock leftover")
	}
	if loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("unclassified leftover must not pin generate_pdf")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "memory"}},
			{"function": map[string]interface{}{"name": "bash"}},
			{"function": map[string]interface{}{"name": "write_file"}},
			{"function": map[string]interface{}{"name": "edit_file"}},
		},
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "generate_pdf"}}},
		nil,
		ctx,
	)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	// bash/write_file/edit_file are the guaranteed basic floor and survive a
	// nil-intent miss; governed publishers still do not leak.
	for _, name := range []string{"memory", "bash", "write_file", "edit_file"} {
		if !names[name] {
			t.Fatalf("nil-intent leftover must keep basic-floor %s, got %#v", name, got)
		}
	}
	if names["generate_pdf"] {
		t.Fatalf("nil-intent leftover must drop generate_pdf, got %#v", got)
	}
}

func TestLoopContextLeftoverRequiresThisTurnFlags(t *testing.T) {
	ctx := &LoopContext{
		Platform: "desktop",
		Runtime: RuntimeContext{
			SemanticIntent: &intent.ClassificationResult{
				Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true,
				Reason: "chat projection; routing miss fallback; host adapter leftover",
			},
		},
	}
	if loopContextHasRoutingMissFallback(ctx) || loopContextHasHostAdapterLeftover(ctx) {
		t.Fatal("stale leftover reason without this-turn flags must not unlock leftover tools")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "memory"}},
			{"function": map[string]interface{}{"name": "bash"}},
		},
		[]map[string]interface{}{{"function": map[string]interface{}{"name": "generate_pdf"}}},
		nil,
		ctx,
	)
	if len(got) != 2 {
		t.Fatalf("reason-only leftover must not strip or pin, got %#v", got)
	}
}

func TestRoutingMissChatProjectionAlsoStripsPrivilege(t *testing.T) {
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true, Reason: "chat projection",
		},
	}}
	applySemanticRoutingMissFallback(ctx)
	if !loopContextHasRoutingMissFallback(ctx) {
		t.Fatal("gate-7 chat projection must still be marked as a leftover miss")
	}
	got := applyRoutingMissLeftoverTools(
		[]map[string]interface{}{
			{"function": map[string]interface{}{"name": "memory"}},
			{"function": map[string]interface{}{"name": "edit_file"}},
			{"function": map[string]interface{}{"name": "download_file"}},
		},
		nil,
		nil,
		ctx,
	)
	names := make(map[string]bool, len(got))
	for _, def := range got {
		names[extractToolName(def)] = true
	}
	if !names["memory"] || !names["edit_file"] || names["download_file"] {
		t.Fatalf("chat leftover must keep edit_file and drop download_file, got %#v", got)
	}
}

func TestSemanticWeakLiveDataLookupFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天所", "desktop", "root-weak-live", "turn-weak-live",
		&intent.ClassificationResult{
			Primary: intent.LabelLiveData, Confidence: 0.61, Layer: 2, Degraded: true,
			Reason: "embedding ambiguous; tree classification unavailable",
		},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("sub-floor live_data must fall through to chat: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticWeakLookupRewritesLoopContextChatProjection(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelLiveData, Confidence: 0.61, Layer: 2, Degraded: true,
			Reason: "embedding ambiguous; short lookup skipped tree (l2=live_data conf=0.61)",
		},
	}}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndAttachments(ctx, "user-1", "北京天所", "desktop", nil)
	if err != nil || handled || surface != nil {
		t.Fatalf("sub-floor live_data must fall through to chat: surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelUnknown {
		t.Fatalf("gate 7 must rewrite LoopContext to chat projection, got %#v", ctx.Runtime.SemanticIntent)
	}
	if loopContextIsSemanticManaged(ctx) {
		t.Fatal("chat projection must not stay capability-managed")
	}
	if !strings.Contains(ctx.Runtime.SemanticIntent.Reason, "chat projection") {
		t.Fatalf("reason=%q, want chat projection marker", ctx.Runtime.SemanticIntent.Reason)
	}
	if !loopContextHasChatProjection(ctx) {
		t.Fatal("leftover router must see the chat-projection marker")
	}

	keep := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.73, Layer: 2, Degraded: true},
	}}
	applySemanticChatProjection(keep)
	if keep.Runtime.SemanticIntent.Primary != intent.LabelLiveData {
		t.Fatal("hint at or above the lookup floor must not be projected")
	}
}

func TestSemanticDeclaredLookupGenerateComposite(t *testing.T) {
	composite := intent.ClassificationResult{
		Primary: intent.LabelLiveData, Secondary: []intent.IntentLabel{intent.LabelDocumentGenerate}, Confidence: 0.78,
	}
	if !semanticDeclaredLookupGenerateComposite(composite) || semanticReadOnlyLookupFamily(composite) {
		t.Fatal("weather+PDF must be a declared composite, not a read-only family")
	}
	if semanticNeedsChatProjection(composite) {
		t.Fatal("anchored weather+PDF must not use the chat projection")
	}
}

func TestSemanticUnknownWeatherDoesNotGainLookupFromWording(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天气", "desktop", "root-unknown-weather", "turn-unknown-weather",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Layer: 2, Degraded: true, Reason: "embedding ambiguous; tree classification unavailable (l2=live_data conf=0.61)"},
	)
	if err != nil || handled || surface != nil || len(defs) != 0 {
		t.Fatalf("weather wording must not promote an unknown degraded result: defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
}

func TestSemanticUnknownWeatherWithStagedImageFallsThrough(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	text := "这张图里的天气如何\n\n" + filePathPromptPrefix + "\nC:\\tmp\\scan.jpg"
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", text, "desktop", "root-image-weather", "turn-image-weather",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Layer: 2, Degraded: true},
		[]MessageAttachment{{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"}},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("unknown weather on a staged image must fall through to vision: surface=%#v handled=%v err=%v", surface, handled, err)
	}

	_, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "杭州天气，生成pdf报告", "desktop", "root-image-pdf", "turn-image-pdf",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Layer: 2, Degraded: true},
		[]MessageAttachment{{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"}},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("unknown weather/pdf with an image attachment must fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticLiveDataLookupWithStagedImageFallsThrough(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "这张图里的天气如何", "desktop", "root-image-livedata", "turn-image-livedata",
		&intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.98, Layer: 2},
		[]MessageAttachment{{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"}},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("confident live_data on a staged image must fall through to vision: surface=%#v handled=%v err=%v", surface, handled, err)
	}

	_, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "杭州天气，生成pdf报告", "desktop", "root-image-livedata-pdf", "turn-image-livedata-pdf",
		&intent.ClassificationResult{
			Primary:    intent.LabelLiveData,
			Secondary:  []intent.IntentLabel{intent.LabelDocumentGenerate},
			Confidence: 0.98, Layer: 3,
		},
		[]MessageAttachment{{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"}},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weather/pdf lookup on a staged image must fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticUnknownWeatherWithFailedStagedImageDoesNotGainLookup(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	text := "北京天气\n\n" + filePathPromptPrefix + "\nC:\\tmp\\missing.jpg\n[Host note: selected image \"missing.jpg\" could not be read: file does not exist]"
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", text, "desktop", "root-failed-image-weather", "turn-failed-image-weather",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Layer: 2, Degraded: true},
	)
	if err != nil || handled || surface != nil || len(defs) != 0 {
		t.Fatalf("failed picker load must not promote an unknown semantic result: defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
}

func TestStagedImageUnderstandDemotesManagedLiveDataRuntime(t *testing.T) {
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelLiveData, Confidence: 0.98, Layer: 2, Reason: "embedding lookup",
		},
		Execution: ExecutionProfile{
			Layer: string(executionLayerLight), TaskType: "live_data", PromptProfile: "light",
			Confidence: 0.98, Reason: "semantic capability-managed lookup", ToolBudget: 1, IterationBudget: 3,
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, "这张图里的天气如何", []MessageAttachment{
		{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"},
	})
	if !ctx.Runtime.VisionFallthrough {
		t.Fatal("staged image lookup must mark vision fallthrough")
	}
	if loopContextIsSemanticManaged(ctx) {
		t.Fatal("demoted staged-image turn must not stay capability-managed")
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelUnknown {
		t.Fatalf("demoted intent = %#v, want unknown", ctx.Runtime.SemanticIntent)
	}
	if ctx.Runtime.Execution.IsLight() || ctx.Runtime.Execution.IsDirect() {
		t.Fatalf("vision fallthrough kept lookup profile %#v", ctx.Runtime.Execution)
	}

	plain := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.98, Layer: 2},
		Execution: ExecutionProfile{
			Layer: string(executionLayerLight), TaskType: "live_data", PromptProfile: "light", Confidence: 0.98,
		},
	}}
	plain.Runtime.VisionFallthrough = true
	applyStagedImageUnderstandRuntime(plain, "北京天气", nil)
	if plain.Runtime.VisionFallthrough || !loopContextIsSemanticManaged(plain) {
		t.Fatal("weather without a staged image must stay a managed lookup")
	}
	if !plain.Runtime.Execution.IsLight() {
		t.Fatalf("weather without a staged image must keep the light lookup profile, got %#v", plain.Runtime.Execution)
	}

	prefixOnly := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.98, Layer: 2},
		Execution: ExecutionProfile{
			Layer: string(executionLayerLight), TaskType: "live_data", PromptProfile: "light", Confidence: 0.98,
		},
	}}
	applyStagedImageUnderstandRuntime(prefixOnly, "北京天气\n\n"+filePathPromptPrefix+"\nC:\\tmp\\missing.jpg", nil)
	if prefixOnly.Runtime.VisionFallthrough {
		t.Fatal("a picker path is not a photo and must not skip the name router")
	}
	if !loopContextIsSemanticManaged(prefixOnly) {
		t.Fatal("pre-materialize picker must keep live_data so a failed load can still plan search")
	}
	if prefixOnly.Runtime.SemanticIntent == nil || prefixOnly.Runtime.SemanticIntent.Primary != intent.LabelLiveData {
		t.Fatalf("pre-materialize must not demote weather to unknown: %#v", prefixOnly.Runtime.SemanticIntent)
	}
	if prefixOnly.Runtime.Execution.IsLight() || prefixOnly.Runtime.Execution.IsDirect() {
		t.Fatalf("pending image staging still needs a full prompt, got %#v", prefixOnly.Runtime.Execution)
	}

	failed := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{Primary: intent.LabelLiveData, Confidence: 0.98, Layer: 2},
		Execution: ExecutionProfile{
			Layer: string(executionLayerLight), TaskType: "live_data", PromptProfile: "light", Confidence: 0.98,
		},
	}}
	failedText := "北京天气\n\n" + filePathPromptPrefix + "\nC:\\tmp\\missing.jpg\n[Host note: selected image \"missing.jpg\" could not be read: file does not exist]"
	applyStagedImageUnderstandRuntime(failed, failedText, nil)
	if failed.Runtime.VisionFallthrough {
		t.Fatal("failed picker load must not skip search")
	}
	if !loopContextIsSemanticManaged(failed) || failed.Runtime.SemanticIntent.Primary != intent.LabelLiveData {
		t.Fatalf("failed picker load must keep the weather lookup: %#v", failed.Runtime.SemanticIntent)
	}
}

func TestSemanticUnknownTypoFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerSemanticCurrentWebLookup(t, h, "ok")
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "北京天所", "desktop", "root-unknown-typo", "turn-unknown-typo",
		&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Layer: 2, Degraded: true, Reason: "embedding ambiguous; tree classification unavailable (l2=live_data conf=0.61)"},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("unknown typo must fall through to chat: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticWeakFileReadWithStagedImageFallsThrough(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "图中有什么？\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Pictures\\Camera Roll\\WIN_20260812_14_52_13_Scan.jpg"
	photo := []MessageAttachment{{Type: "image", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted"}}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", text, "desktop", "root-image-describe", "turn-image-describe",
		&intent.ClassificationResult{Primary: intent.LabelFileRead, Confidence: 0.69, Layer: 2, Degraded: true, Reason: "embedding ambiguous; tree classification unavailable"},
		photo,
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak file_read on a staged image must fall through to vision/OCR: surface=%#v handled=%v err=%v", surface, handled, err)
	}

	_, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "图中有什么？", "desktop", "root-image-att", "turn-image-att",
		&intent.ClassificationResult{Primary: intent.LabelScreenshot, Confidence: 0.70, Layer: 2, Degraded: true},
		photo,
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak screenshot guess on an attached image must fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}

	_, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", text, "desktop", "root-image-fileread-hot", "turn-image-fileread-hot",
		&intent.ClassificationResult{Primary: intent.LabelFileRead, Confidence: 0.95, Layer: 3},
		photo,
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("confident file_read on a staged image must still fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}

	_, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", text, "desktop", "root-image-fileread-shot", "turn-image-fileread-shot",
		&intent.ClassificationResult{
			Primary: intent.LabelFileRead, Secondary: []intent.IntentLabel{intent.LabelScreenshot}, Confidence: 0.95, Layer: 3,
		},
		photo,
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("file_read plus secondary screenshot must not force capture: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticConfidentScreenshotWithStagedImageStillPlans(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassificationAndAttachments(
		"user-1", "capture the primary screen", "desktop", "root-shot-hot", "turn-shot-hot",
		&intent.ClassificationResult{Primary: intent.LabelScreenshot, Confidence: 0.98, Layer: 3},
		[]MessageAttachment{{Type: "image", FileName: "context.png", MimeType: "image/png", Data: "trusted"}},
	)
	if !handled || (surface == nil && err == nil) {
		t.Fatalf("confident screenshot must keep planning capture: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticTurnHasHostStagedImageIgnoresMislabeledOffice(t *testing.T) {
	if semanticTurnHasHostStagedImage(filePathPromptPrefix+"\nC:\\tmp\\scan.jpg", nil) {
		t.Fatal("a picker path without image bytes is not a photo")
	}
	if semanticTurnHasHostStagedImage("看这个附件", []MessageAttachment{{
		Type: "image", FileName: "report.docx", MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	}}) {
		t.Fatal("office bytes labelled as image must not count as a staged raster")
	}
	if semanticTurnHasHostStagedImage("看这个附件", []MessageAttachment{{
		Type: "file", FileName: "scan.jpg", MimeType: "image/jpeg",
	}}) {
		t.Fatal("image MIME without bytes is not a photo")
	}
	if !semanticTurnHasHostStagedImage("看这个附件", []MessageAttachment{{
		Type: "file", FileName: "scan.jpg", MimeType: "image/jpeg", Data: "trusted",
	}}) {
		t.Fatal("image MIME with bytes must count as a visible photo")
	}
}

func TestSemanticReadOnlyGovernedPredicates(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		result     intent.ClassificationResult
		lookup     bool
		understand bool
		governed   bool
	}{
		{
			name:     "pure search",
			result:   intent.ClassificationResult{Primary: intent.LabelSearch, Confidence: 0.80},
			lookup:   true,
			governed: true,
		},
		{
			name:       "document_read",
			result:     intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: 0.55},
			understand: true,
			governed:   true,
		},
		{
			name: "knowledge plus search",
			result: intent.ClassificationResult{
				Primary: intent.LabelKnowledgeRead, Secondary: []intent.IntentLabel{intent.LabelSearch},
			},
			understand: true,
			governed:   true,
		},
		{
			name: "search plus generate",
			result: intent.ClassificationResult{
				Primary: intent.LabelSearch, Secondary: []intent.IntentLabel{intent.LabelDocumentGenerate},
			},
		},
		{
			name:   "unknown",
			result: intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := semanticReadOnlyLookupFamily(testCase.result); got != testCase.lookup {
				t.Fatalf("lookup=%v, want %v", got, testCase.lookup)
			}
			if got := semanticReadOnlyUnderstandFamily(testCase.result); got != testCase.understand {
				t.Fatalf("understand=%v, want %v", got, testCase.understand)
			}
			if got := semanticReadOnlyGovernedFamily(testCase.result); got != testCase.governed {
				t.Fatalf("governed=%v, want %v", got, testCase.governed)
			}
		})
	}
}

func TestSemanticDegradedConfidentFileReadStillPlans(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	registerNonCodeTools(h.registry, &App{testHomeDir: t.TempDir()})
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "看看 notes.txt", "desktop", "root-fread-hot-degraded", "turn-fread-hot-degraded",
		&intent.ClassificationResult{Primary: intent.LabelFileRead, Confidence: 0.85, Layer: 2, Degraded: true},
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("confident degraded file_read must still plan: defs=%#v handled=%v err=%v", defs, handled, err)
	}
	if !planHasCapabilities(surface.plan, tool.CapabilityFSReadLocal) {
		t.Fatalf("selections=%#v, want fs.read.local", surface.plan.Selections)
	}
}

func TestSemanticWeakMixedReadOnlyFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "帮我看看这个说法", "desktop", "root-mixed-read", "turn-mixed-read",
		&intent.ClassificationResult{
			Primary: intent.LabelKnowledgeRead, Secondary: []intent.IntentLabel{intent.LabelSearch},
			Confidence: 0.55, Layer: 3, Degraded: true,
		},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak knowledge_read+search must fall through to chat: surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if semanticReadOnlyLookupFamily(intent.ClassificationResult{
		Primary: intent.LabelKnowledgeRead, Secondary: []intent.IntentLabel{intent.LabelSearch},
	}) || !semanticReadOnlyUnderstandFamily(intent.ClassificationResult{
		Primary: intent.LabelKnowledgeRead, Secondary: []intent.IntentLabel{intent.LabelSearch},
	}) {
		t.Fatal("mixed read-only must be an understand family, not a pure lookup")
	}
}

func TestSemanticWeakFileReadWithGenerateFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "读取文件并生成pdf", "desktop", "root-fread-pdf-weak", "turn-fread-pdf-weak",
		&intent.ClassificationResult{
			Primary: intent.LabelFileRead, Secondary: []intent.IntentLabel{intent.LabelDocumentGenerate},
			Confidence: 0.69, Layer: 2, Degraded: true,
		},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak file_read+generate must fall through so the turn can continue: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticWeakFileReadWithoutImageFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "读取一下这个文件的内容", "desktop", "root-file-read-weak", "turn-file-read-weak",
		&intent.ClassificationResult{Primary: intent.LabelFileRead, Confidence: 0.69, Layer: 2, Degraded: true},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak file_read without a staged image must fall through to chat: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}

func TestSemanticWeakDocumentReadImageDescribeFallsThroughToChat(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "图上有什么？\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Pictures\\Camera Roll\\WIN_20260816_19_06_39_Pro.mp4"
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Confidence: 0.55, Layer: 3, Degraded: true,
			Reason: "tree-after-embedding: document_read (0.550)",
		},
	}}
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndAttachments(ctx, "user-1", text, "desktop", nil)
	if err != nil || handled || surface != nil {
		t.Fatalf("weak document_read on 图上有什么 + local video must not HostReject: surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelUnknown {
		t.Fatalf("weak document_read must chat-project, got %#v", ctx.Runtime.SemanticIntent)
	}
	if loopContextIsSemanticManaged(ctx) {
		t.Fatal("chat-projected image-describe must not stay capability-managed")
	}
	if !loopContextHasChatProjection(ctx) {
		t.Fatal("leftover router must see the chat-projection marker")
	}
}

// Production 2026-10-11: a desktop turn that picked 主屏截图.jpg and asked
// 「图上有什么？」 came back as 「请在当前消息中重新选择一份要读取的文档」.
// L2 said screenshot 0.72 (under the 0.78 early exit), the L3 tree overrode
// it with document_read 0.75 — layer 3, not degraded, so above the 0.70 tree
// floor — and a document_read plan cannot consume an image attachment. That
// verdict is unsatisfiable by construction and must demote to vision, not
// refuse the turn.
func TestSemanticConfirmedDocumentReadOnImageOnlyTurnFallsThroughToVision(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "图上有什么？\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\主屏截图.jpg"
	photo := []MessageAttachment{{Type: "image", FileName: "主屏截图.jpg", MimeType: "image/jpeg", Data: "c2NyZWVuc2hvdA=="}}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Confidence: 0.75, Layer: 3,
			Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	// Same order the loop uses: staging demotes the intent, then the governed
	// planner decides. One predicate drives both, so a fix that only touched
	// one of them would fail here.
	applyStagedImageUnderstandRuntime(ctx, text, photo)
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndAttachments(ctx, "user-1", text, "desktop", photo)
	if err != nil || handled || surface != nil {
		t.Fatalf("tree-confirmed document_read on an image-only turn must fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelUnknown {
		t.Fatalf("confirmed document_read on a staged image must demote, got %#v", ctx.Runtime.SemanticIntent)
	}
	if !loopContextIsVisionFallthrough(ctx) {
		t.Fatal("demoted image turn must keep the legacy name router closed")
	}
}

// The counterpart: an image riding along with a real document attachment is a
// satisfiable document_read verdict and must keep its governed plan. Demoting
// it would strip document tools from a turn that actually has a document.
func TestSemanticDocumentReadWithDocumentAttachmentKeepsPlan(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "总结这份报告\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\report.pdf"
	docs := []MessageAttachment{
		{Type: "file", FileName: "report.pdf", MimeType: "application/pdf", Data: "cGRm"},
		{Type: "image", FileName: "chart.png", MimeType: "image/png", Data: "cG5n"},
	}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Confidence: 0.75, Layer: 3,
			Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, docs)
	_, _, _, _ = h.semanticCallSurfaceForSharedTurnWithContextAndAttachments(ctx, "user-1", text, "desktop", docs)
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelDocumentRead {
		t.Fatalf("document_read with a document attachment must keep its plan, got %#v", ctx.Runtime.SemanticIntent)
	}
	if loopContextIsVisionFallthrough(ctx) {
		t.Fatal("a real document attachment must not demote the turn to vision")
	}
}

// The same production case with a screenshot secondary. Screenshot is not a
// mutating label, and the host already staged the bytes, so a verdict that
// names both is still a misroute that no tool can satisfy — excluding it left
// the original refusal reachable through a second label combination.
func TestSemanticConfirmedDocumentReadWithScreenshotSecondaryFallsThroughToVision(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "这屏幕上的报错是什么意思？\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\主屏截图.jpg"
	photo := []MessageAttachment{{Type: "image", FileName: "主屏截图.jpg", MimeType: "image/jpeg", Data: "c2NyZWVuc2hvdA=="}}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Secondary: []intent.IntentLabel{intent.LabelScreenshot},
			Confidence: 0.75, Layer: 3, Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, photo)
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndAttachments(ctx, "user-1", text, "desktop", photo)
	if err != nil || handled || surface != nil {
		t.Fatalf("document_read + screenshot on an image-only turn must fall through: surface=%#v handled=%v err=%v", surface, handled, err)
	}
	if !loopContextIsVisionFallthrough(ctx) {
		t.Fatal("demoted image turn must keep the legacy name router closed")
	}
}

// A lookup label on the same turn keeps the fail-closed path: demoting would
// drop a real retrieval tool, not merely a refused document.
func TestSemanticDocumentReadWithSearchOnImageOnlyTurnStillFailsClosed(t *testing.T) {
	text := "图上这是什么？顺便搜一下出处\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\logo.png"
	photo := []MessageAttachment{{Type: "image", FileName: "logo.png", MimeType: "image/png", Data: "c2NyZWVuc2hvdA=="}}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Secondary: []intent.IntentLabel{intent.LabelSearch},
			Confidence: 0.75, Layer: 3, Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, photo)
	if loopContextIsVisionFallthrough(ctx) {
		t.Fatal("a lookup verdict must not be demoted to a plain answer")
	}
	h2 := &IMMessageHandler{registry: NewToolRegistry()}
	_, handled, err := h2.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", text, "desktop", "root-search-image", "turn-search-image",
		ctx.Runtime.SemanticIntent, photo,
	)
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_input_missing") {
		t.Fatalf("document_read + search must keep failing closed: handled=%v err=%v", handled, err)
	}
}

// R7 guard: a document_read misroute may carry a real, satisfiable read-only
// capability as a low-confidence secondary. knowledge_read needs no document,
// so an image-only turn with this combination must stay in governed planning
// (never demoted to a vision answer) — demoting it would silently drop the
// knowledge tool the user actually asked for. The verdict keeps its intent and
// the legacy name router stays closed.
func TestSemanticDocumentReadWithKnowledgeReadOnImageOnlyTurnNotDemoted(t *testing.T) {
	text := "图上这是什么品牌的芯片？查一下它的资料\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\chip.jpg"
	photo := []MessageAttachment{{Type: "image", FileName: "chip.jpg", MimeType: "image/jpeg", Data: "c2NyZWVuc2hvdA=="}}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Secondary: []intent.IntentLabel{intent.LabelKnowledgeRead},
			Confidence: 0.75, Layer: 3, Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, photo)
	if loopContextIsVisionFallthrough(ctx) {
		t.Fatal("document_read + knowledge_read must not be demoted to a vision answer")
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelDocumentRead {
		t.Fatalf("the knowledge_read secondary must survive demotion, got %#v", ctx.Runtime.SemanticIntent)
	}
}

// Same contract for a file_read secondary: the user may have pasted an image
// and attached a real file. file_read is satisfiable without a document, so it
// must not be dropped by the document_read misroute demotion either.
func TestSemanticDocumentReadWithFileReadOnImageOnlyTurnNotDemoted(t *testing.T) {
	text := "这张图旁边这份日志讲了什么？\n\n" + filePathPromptPrefix + "\nC:\\Users\\ma139\\Desktop\\trace.jpg"
	photo := []MessageAttachment{{Type: "image", FileName: "trace.jpg", MimeType: "image/jpeg", Data: "c2NyZWVuc2hvdA=="}}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Secondary: []intent.IntentLabel{intent.LabelFileRead},
			Confidence: 0.75, Layer: 3, Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, photo)
	if loopContextIsVisionFallthrough(ctx) {
		t.Fatal("document_read + file_read must not be demoted to a vision answer")
	}
	if ctx.Runtime.SemanticIntent == nil || ctx.Runtime.SemanticIntent.Primary != intent.LabelDocumentRead {
		t.Fatalf("the file_read secondary must survive demotion, got %#v", ctx.Runtime.SemanticIntent)
	}
}

// A document the user picked in this very message is this turn's own
// authorization, so a staged image riding along must not make it unusable: the
// picker-scoped reuse gate binds it instead of refusing the turn (2026-10-11
// residual). The historical marker is the differential — an older selection
// must still fall through rather than bind a document from a previous turn.
func TestSemanticDocumentReadWithCurrentPickerDocumentAndImageBindsSelection(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	path := filepath.Join(t.TempDir(), "resume.txt")
	if err := os.WriteFile(path, []byte("resume"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.captureSelectedLocalDocuments("desktop-user", "desktop", "", filePathPromptPrefix+"\n"+path+"\n"); err != nil {
		t.Fatal(err)
	}
	image := MessageAttachment{Type: "image", FileName: "chart.png", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("png"))}
	classification := intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}

	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "总结这份文档\n"+filePathPromptPrefix+"\n"+path, "desktop", "root-picker-image", "turn-picker-image",
		&classification, []MessageAttachment{image},
	)
	if err != nil || !handled {
		t.Fatalf("a document picked this turn must stay bindable next to a staged image: handled=%v err=%v", handled, err)
	}

	_, handled, err = h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", "总结这份文档\n"+filePathPromptPrefixHistorical+"\n"+path, "desktop", "root-old-image", "turn-old-image",
		&classification, []MessageAttachment{image},
	)
	if err != nil || handled {
		t.Fatalf("a historical picker selection must not bind for an image turn: handled=%v err=%v", handled, err)
	}
}

// semanticTurnHasDocumentAttachment decides demotion by re-reading the
// attachment list, so it must agree with the consumer it predicts
// (semanticDocumentInputsForTurn) about one thing only: is there a document
// here at all. A document with bytes and a document without bytes both answer
// yes — the second one fails loudly instead of disappearing, and the predicate
// must not be the reason it does.
func TestSemanticTurnHasDocumentAttachmentMatchesDocumentInputsForTurn(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("payload"))
	cases := []struct {
		name        string
		attachments []MessageAttachment
	}{
		{"image only", []MessageAttachment{{Type: "image", FileName: "shot.jpg", MimeType: "image/jpeg", Data: encoded}}},
		{"pdf with bytes", []MessageAttachment{{Type: "file", FileName: "a.pdf", MimeType: "application/pdf", Data: encoded}}},
		{"pdf without bytes", []MessageAttachment{{Type: "file", FileName: "a.pdf", MimeType: "application/pdf"}}},
		{"markdown by extension", []MessageAttachment{{Type: "file", FileName: "notes.md", MimeType: "", Data: encoded}}},
		{"document by mime only", []MessageAttachment{{Type: "file", FileName: "attachment.bin", MimeType: "application/pdf", Data: encoded}}},
		{"unknown shape", []MessageAttachment{{Type: "file", FileName: "a.bin", MimeType: "application/octet-stream", Data: encoded}}},
		{"image beside empty pdf", []MessageAttachment{
			{Type: "image", FileName: "shot.jpg", MimeType: "image/jpeg", Data: encoded},
			{Type: "file", FileName: "a.pdf", MimeType: "application/pdf"},
		}},
	}
	for _, testCase := range cases {
		inputs, err := semanticDocumentInputsForTurn("root", "turn", "session", "principal", testCase.attachments)
		documentPresent := err != nil || len(inputs) > 0
		if got := semanticTurnHasDocumentAttachment(testCase.attachments); got != documentPresent {
			t.Fatalf("%s: predicate says document present %v, consumer says %v (inputs=%d err=%v)",
				testCase.name, got, documentPresent, len(inputs), err)
		}
	}
}

// A document attachment that arrived without content is a broken ingress, and
// the turn asked for that document. Demoting it to a vision answer would
// swallow the failure and reply to a question the user never asked, which is
// worse than the refusal — so the content failure must still surface, and the
// staged image must not turn it into a picture answer.
//
// No picker block on purpose: a current picker selection already blocks the
// demotion for its own reason, which would hide the behaviour under test.
func TestSemanticEmptyDocumentAttachmentWithImageKeepsContentFailure(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "总结这份文档"
	attachments := []MessageAttachment{
		{Type: "file", FileName: "report.pdf", MimeType: "application/pdf"},
		{Type: "image", FileName: "chart.png", MimeType: "image/png", Data: "cG5n"},
	}
	ctx := &LoopContext{Runtime: RuntimeContext{
		SemanticIntent: &intent.ClassificationResult{
			Primary: intent.LabelDocumentRead, Confidence: 0.98, Layer: 3,
			Reason: "tree-after-embedding: document_read (0.750)",
		},
	}}
	applyStagedImageUnderstandRuntime(ctx, text, attachments)
	if loopContextIsVisionFallthrough(ctx) {
		t.Fatal("a broken document attachment must not demote the turn to a vision answer")
	}
	_, handled, err := h.semanticPlanForTurnWithClassificationAndAttachments(
		"desktop-user", text, "desktop", "root-empty-doc", "turn-empty-doc",
		&intent.ClassificationResult{Primary: intent.LabelDocumentRead, Confidence: .98}, attachments,
	)
	if !handled || err == nil || !strings.Contains(err.Error(), "trusted_document_attachment_content_missing") {
		t.Fatalf("an empty document attachment must still fail loudly: handled=%v err=%v", handled, err)
	}
}

func TestSemanticDegradedDocumentGenerateWithImageStillFailsClosed(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	text := "生成pdf报告\n\n" + filePathPromptPrefix + "\nC:\\tmp\\chart.jpg"
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", text, "desktop", "root-pdf-image", "turn-pdf-image",
		&intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: 0.73, Layer: 2, Degraded: true},
	)
	if err != nil || handled || surface != nil {
		t.Fatalf("degraded generate must fall through even with a picker path: surface=%#v handled=%v err=%v", surface, handled, err)
	}
}
