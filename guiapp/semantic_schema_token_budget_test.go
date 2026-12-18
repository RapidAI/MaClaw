package guiapp

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func testSelectionSchemaTokenCost(selection tool.PlannedSelection) int {
	cost := 24 + 8*len(selection.ParameterAuthorization.AllowedFields)
	if strings.TrimSpace(selection.ParameterAuthorization.Digest) != "" {
		cost += 4
	}
	return cost
}

func TestIMSemanticHostSchemaTokenBudgetDefaultKeepsGenerateChain(t *testing.T) {
	h := registerDocumentGeneratePDF(t)
	if err := h.registry.Register(RegisteredTool{
		Name: "web_search", Status: RegToolAvailable, InputSchema: map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "ok" },
	}); err != nil {
		t.Fatal(err)
	}
	profile := fullExecutionProfile("schema-token default")
	if profile.SchemaTokenBudget != 0 || profile.ToolBudget != 0 {
		t.Fatalf("default profile must leave both budgets unlimited: %+v", profile)
	}
	ctx := withSemanticSchemaTokenBudget(context.Background(), profile.SchemaTokenBudget)
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		ctx, "user", "查询南京天气，并生成pdf报告", "desktop", "root-schema-default", "turn-schema-default",
		liveDataGenerateClassification(), nil,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("default schema-token budget must fully materialize, handled=%v err=%v", handled, err)
	}
	// December: only the primary label mints the wave — live_data plans its
	// search family and the generate leg stays a petition successor. The
	// default (unlimited) budget must truncate nothing of that wave.
	if !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("default schema-token budget truncated the lookup wave: %#v", prepared.plan.Selections)
	}
	if planHasCapabilities(prepared.plan, "document.generate.file") {
		t.Fatalf("the generate leg must stay a petition successor: %#v", prepared.plan.Selections)
	}
	if len(prepared.plan.Unmet) != 0 {
		t.Fatalf("default schema-token budget must not report unmet: %#v", prepared.plan.Unmet)
	}
}

func TestIMSemanticHostSchemaTokenBudgetSmallReportsBudgetExceeded(t *testing.T) {
	h := registerDocumentGeneratePDF(t)
	if err := h.registry.Register(RegisteredTool{
		Name: "web_search", Status: RegToolAvailable, InputSchema: map[string]interface{}{},
		CapabilityProvisions: []tool.CapabilityProvision{{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 1}},
		SemanticEffects:      []tool.EffectClass{tool.EffectReadOnly},
		Handler:              func(map[string]interface{}) string { return "ok" },
	}); err != nil {
		t.Fatal(err)
	}
	// December: a single-label wave cannot demonstrate a schema-token cut —
	// only the primary mints selections, and same-schema siblings share one
	// cost. Use the document_generate primary, whose wave carries two
	// required distinct schemas (pdf generate + channel delivery); the office
	// primary's delivery leg is a petition now and never truncates.
	unlimited, handled, err := h.semanticPlanForTurnWithClassification(
		"user", "生成pdf报告并发到群里", "desktop", "root-schema-measure", "turn-schema-measure",
		&intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: .98},
	)
	if err != nil || !handled || unlimited == nil || len(unlimited.plan.Selections) < 2 {
		t.Fatalf("need a full generate wave to measure schema cost, handled=%v err=%v", handled, err)
	}
	generateCost := 0
	for _, selection := range unlimited.plan.Selections {
		if selection.FitProof.MatchedCapability == "document.generate.file" && generateCost == 0 {
			generateCost = testSelectionSchemaTokenCost(selection)
		}
	}
	if generateCost <= 0 {
		t.Fatal("could not measure generate schema token cost")
	}
	ctx := withSemanticSchemaTokenBudget(context.Background(), generateCost+1)
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		ctx, "user", "生成pdf报告并发到群里", "desktop", "root-schema-small", "turn-schema-small",
		&intent.ClassificationResult{Primary: intent.LabelDocumentGenerate, Confidence: .98}, nil,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("a schema-token cut that keeps generate must still run, handled=%v err=%v", handled, err)
	}
	keptGenerate := 0
	for _, selection := range prepared.plan.Selections {
		if selection.FitProof.MatchedCapability != "document.generate.file" {
			t.Fatalf("small schema-token budget must keep only the generate family: %#v", prepared.plan.Selections)
		}
		keptGenerate++
	}
	if keptGenerate == 0 {
		t.Fatal("generate family missing")
	}
	if len(prepared.plan.Unmet) == 0 {
		t.Fatal("the truncated legs must remain visible as unmet")
	}
	for _, item := range prepared.plan.Unmet {
		if item.ReasonCode != "budget_exceeded" && item.ReasonCode != "planning_budget_exceeded" {
			t.Fatalf("unmet %s=%q, want a budget reason", item.NeedID, item.ReasonCode)
		}
	}
}

func TestBudgetUnmetIsNotReportedAsCatalogMiss(t *testing.T) {
	resp := semanticHostRejectResponseForManagedSurfaceFailure(semanticUnmetNeedsError{
		Unmet: []tool.UnmetNeed{{NeedID: "need:visual.render.live_data", ReasonCode: "budget_exceeded"}},
	})
	if resp == nil || strings.Contains(resp.Text, "当前能力目录未覆盖") || resp.Error != "semantic_plan_budget_exceeded" {
		t.Fatalf("budget unmet response = %+v", resp)
	}
}

func TestSemanticRoutingContextCopiesSchemaTokenBudget(t *testing.T) {
	loop := &LoopContext{Runtime: RuntimeContext{Execution: ExecutionProfile{SchemaTokenBudget: 29, ToolBudget: 8}}}
	ctx, cancel := semanticRoutingContext(loop)
	defer cancel()
	if semanticSchemaTokenBudget(ctx) != 29 {
		t.Fatalf("SchemaTokenBudget was not copied, got %d", semanticSchemaTokenBudget(ctx))
	}
	if semanticPlanningBudget(ctx) != 8 {
		t.Fatalf("ToolBudget must stay independent, got %d", semanticPlanningBudget(ctx))
	}
	budget := semanticHostPlanningBudget(semanticPlanningBudget(ctx), semanticSchemaTokenBudget(ctx))
	if budget.MaxSelections != 8 || budget.MaxSchemaTokens != 29 {
		t.Fatalf("host budget=%+v", budget)
	}
}
