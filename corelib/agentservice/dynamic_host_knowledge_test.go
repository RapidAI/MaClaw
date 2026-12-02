package agentservice

import (
	"context"
	"testing"
	"time"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type fakeHostKnowledgeSearcher struct {
	query     string
	args      map[string]interface{}
	principal Principal
	result    string
	err       error
}

func (f *fakeHostKnowledgeSearcher) SearchReviewedHostKnowledge(_ context.Context, principal Principal, args map[string]interface{}) (string, error) {
	f.principal = principal
	f.args = args
	f.query, _ = args["query"].(string)
	return f.result, f.err
}

func TestReviewedHostKnowledgeExecutesQueryAndRejectsLookupMapping(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	searcher := &fakeHostKnowledgeSearcher{result: "note: local-only hit"}
	observed := dynamicCatalogLifecycleForKind("mcp", IncompleteDynamicCatalogLifecycle(coretool.CatalogCoverageReasonNotReady))
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, observed, reviewedHostOwnedServices{Knowledge: searcher})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "kb", Capability: CapabilityKnowledgeRead, Required: true}},
	})
	if err != nil || len(plan.Selections) != 1 || len(plan.Unmet) != 0 {
		t.Fatalf("knowledge plan=%#v err=%v", plan, err)
	}
	if plan.Selections[0].Provider.Kind != reviewedHostProviderKind || plan.Selections[0].FitProof.MatchedCapability != CapabilityKnowledgeRead {
		t.Fatalf("selection=%#v", plan.Selections[0])
	}
	principal := Principal{TenantID: "tenant", UserID: "user"}
	result := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"query":"project notes"}`)
	if !result.Succeeded || result.Result != "note: local-only hit" {
		t.Fatalf("knowledge result=%#v", result)
	}
	if searcher.query != "project notes" || searcher.principal.TenantID != principal.TenantID || searcher.principal.UserID != principal.UserID {
		t.Fatalf("searcher=%#v", searcher)
	}
	// The declared legacy read-shaping family must pass the canonicalizer and
	// reach the searcher whole: the 2026-12-03 turns died on limit, then on
	// result_types, because the projection declared only query.
	*searcher = fakeHostKnowledgeSearcher{result: "note: shaped hit"}
	shaped := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"query":"project notes","limit":5,"result_types":["card"],"source_kinds":["pdf"],"context_terms":["notes"]}`)
	if !shaped.Succeeded || shaped.Result != "note: shaped hit" {
		t.Fatalf("declared read-shaping family must pass, result=%#v", shaped)
	}
	if searcher.query != "project notes" || searcher.args["limit"] == nil || searcher.args["result_types"] == nil {
		t.Fatalf("searcher=%+v", searcher.args)
	}
	// Ownership selectors stay undeclared and fail closed.
	rejected := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"query":"x","channel":"lansenger"}`)
	if rejected.Succeeded || rejected.Unknown {
		t.Fatalf("channel args must fail closed, result=%#v", rejected)
	}
	scopeRejected := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"query":"x","search_scope":"all"}`)
	if scopeRejected.Succeeded || scopeRejected.Unknown {
		t.Fatalf("search_scope must stay undeclared, result=%#v", scopeRejected)
	}

	lookupPlan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task-lookup", TurnID: "turn-lookup", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{
			ID: "lookup", Capability: CapabilityInformationLookup, Required: true,
			Qualifiers: map[string]string{QualifierInformationScope: InformationScopeReference},
		}},
	})
	if err != nil || len(lookupPlan.Selections) != 0 {
		t.Fatalf("lookup must not be satisfied by host knowledge, plan=%#v err=%v", lookupPlan, err)
	}
}

func TestReviewedHostKnowledgeIsAbsentWithoutSearcher(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, DynamicCatalogLifecycle{}, reviewedHostOwnedServices{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "kb", Capability: CapabilityKnowledgeRead, Required: true}},
	})
	if err != nil || len(plan.Selections) != 0 {
		t.Fatalf("knowledge without searcher must stay unmet, plan=%#v err=%v", plan, err)
	}
	clockPlan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task-clock", TurnID: "turn-clock", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "clock", Capability: CapabilityCurrentTime, Required: true}},
	})
	if err != nil || len(clockPlan.Selections) != 1 {
		t.Fatalf("clock must still plan without a knowledge searcher, plan=%#v err=%v", clockPlan, err)
	}
}

func TestProjectReviewedHostKnowledgeRejectsChannelFields(t *testing.T) {
	provider, definition, _, err := ProjectReviewedHostKnowledgeProvider(&fakeHostKnowledgeSearcher{})
	if err != nil {
		t.Fatal(err)
	}
	if provider.Provides[0].Capability != CapabilityKnowledgeRead {
		t.Fatalf("provider=%#v", provider)
	}
	fn, _ := definition["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["query"]; !ok || len(props) != 11 {
		t.Fatalf("knowledge schema=%#v", props)
	}
	for _, key := range []string{"limit", "result_types", "source_kinds", "source_ids", "labels"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("knowledge schema must declare the legacy read-shaping field %s", key)
		}
	}
	// Ownership selectors must never be model-declarable.
	for _, key := range []string{"channel", "destination", "group_name", "path", "search_scope", "project_path", "topic_hint", "tenant_id", "owner_id"} {
		if _, ok := props[key]; ok {
			t.Fatalf("knowledge schema leaked %s", key)
		}
	}
}
