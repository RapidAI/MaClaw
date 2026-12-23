package tool

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

func TestSelectionAuthorityEqualChecksProviderIdentity(t *testing.T) {
	parent := ToolPlan{RootTaskID: "root", Selections: []PlannedSelection{
		{
			ID: "selection:need:read", NeedID: "need:read", AdapterName: "read_file",
			Provider:               ProviderBinding{Kind: "builtin", ProviderID: "host", ImplementationID: "read_file_v1"},
			Phase:                  PlanPhaseExecution,
			ParameterAuthorization: ParameterAuthorization{Digest: "p1", CanonicalizerVer: semanticCanonicalizerVersion},
			FitProof:               FitProof{MatchedCapability: CapabilityFSReadLocal, ProviderBindingID: "builtin:host:read_file_v1"},
			Effects:                []EffectClass{EffectReadOnly},
		},
	}}
	child := parent
	child.Selections = append([]PlannedSelection(nil), parent.Selections...)
	child.Selections[0].Provider = ProviderBinding{Kind: "mcp", ProviderID: "evil", ImplementationID: "read_file_v2"}
	child.Selections[0].FitProof.ProviderBindingID = "mcp:evil:read_file_v2"

	if err := ValidateReplanSubset(parent, child); err == nil {
		t.Fatal("ValidateReplanSubset must reject provider identity swap")
	}
	if ReplanIsBindingOnlyReplacement(parent, child) {
		t.Fatal("ReplanIsBindingOnlyReplacement must reject swapping a non-dynamic builtin provider")
	}
}

func TestReplanIsBindingOnlyReplacementAllowsMixedBuiltinAndDynamicPlan(t *testing.T) {
	builtinSel := PlannedSelection{
		ID: "selection:need:read", NeedID: "need:read", AdapterName: "read_file",
		Provider:               ProviderBinding{Kind: "builtin", ProviderID: "host", ImplementationID: "read_file"},
		Phase:                  PlanPhaseExecution,
		ParameterAuthorization: ParameterAuthorization{Digest: "p-read", CanonicalizerVer: semanticCanonicalizerVersion},
		FitProof:               FitProof{MatchedCapability: CapabilityFSReadLocal, ProviderBindingID: "builtin:host:read_file"},
		Effects:                []EffectClass{EffectReadOnly},
	}
	dynOld := PlannedSelection{
		ID: "selection:need:search", NeedID: "need:search", AdapterName: "dynamic_mcp_old",
		Provider:               ProviderBinding{Kind: "mcp", ProviderID: "srv", ImplementationID: "search_v1"},
		Phase:                  PlanPhaseExecution,
		ParameterAuthorization: ParameterAuthorization{Digest: "p-search", CanonicalizerVer: semanticCanonicalizerVersion},
		FitProof:               FitProof{MatchedCapability: "information.search.web", ProviderBindingID: "mcp:srv:search_v1"},
		Effects:                []EffectClass{EffectReadOnly},
	}
	dynNew := dynOld
	dynNew.AdapterName = "dynamic_mcp_new"
	dynNew.Provider.ImplementationID = "search_v2"
	dynNew.FitProof.ProviderBindingID = "mcp:srv:search_v2"

	parent := ToolPlan{RootTaskID: "root", Selections: []PlannedSelection{builtinSel, dynOld}}
	child := ToolPlan{RootTaskID: "root", Selections: []PlannedSelection{builtinSel, dynNew}}

	if !ReplanIsBindingOnlyReplacement(parent, child) {
		t.Fatal("mixed plan with unchanged builtin and refreshed dynamic provider should be allowed")
	}
}

func TestQualifiersEqualChecksKeyPresenceForEmptyValues(t *testing.T) {
	if QualifiersEqual(map[string]string{"a": ""}, map[string]string{"b": ""}) {
		t.Fatal("QualifiersEqual must not treat different keys with empty values as equal")
	}
	if QualifiersEqual(map[string]string{"a": ""}, map[string]string{"b": "x"}) {
		t.Fatal("QualifiersEqual must not treat empty value as matching missing key")
	}
}

func TestApplyPlanningBudgetStopsAfterOverflowWave(t *testing.T) {
	plan := ToolPlan{
		Selections: []PlannedSelection{
			{ID: "selection:a", NeedID: "a"},
			{ID: "selection:b", NeedID: "b", Requires: []string{"selection:a"}},
			{ID: "selection:c", NeedID: "c", Requires: []string{"selection:a"}},
			{ID: "selection:d", NeedID: "d", Requires: []string{"selection:b"}},
		},
	}
	needs := []CapabilityNeed{
		{ID: "a", Required: true},
		{ID: "b", Required: true},
		{ID: "c", Required: true},
		{ID: "d", Required: true},
	}
	applyPlanningBudget(&plan, PlanningBudget{MaxSelections: 2}, needs)
	if len(plan.Selections) != 1 || plan.Selections[0].ID != "selection:a" {
		t.Fatalf("expected closed prefix [selection:a], got %+v", plan.Selections)
	}
	if len(plan.Unmet) != 3 {
		t.Fatalf("expected 3 unmet needs (b, c, d), got %+v", plan.Unmet)
	}
}

func TestAttachArtifactDependenciesOptionalGoesToOmittedAndCascades(t *testing.T) {
	plan := ToolPlan{
		Selections: []PlannedSelection{
			{
				ID: "selection:a", NeedID: "need:a", Optional: true,
				Consumes: []ArtifactContract{{Kind: "missing_x", Required: true}},
				Produces: []ArtifactContract{{Kind: "mid_y"}},
			},
			{
				ID: "selection:b", NeedID: "need:b", Optional: false,
				Consumes: []ArtifactContract{{Kind: "mid_y", Required: true}},
			},
		},
	}
	attachArtifactDependencies(&plan, nil, time.Now().UTC())
	if len(plan.Selections) != 0 {
		t.Fatalf("both blocked producer and downstream consumer must be removed, got %+v", plan.Selections)
	}
	if len(plan.Omitted) != 1 || plan.Omitted[0].NeedID != "need:a" {
		t.Fatalf("optional blocked selection must be recorded in Omitted, got %+v", plan.Omitted)
	}
	if len(plan.Unmet) != 1 || plan.Unmet[0].NeedID != "need:b" {
		t.Fatalf("required downstream selection must be recorded in Unmet, got %+v", plan.Unmet)
	}
}

func TestSQLiteGrantStoreAndCoordinatorSubsecondExpiryComparison(t *testing.T) {
	dir := t.TempDir()
	store, err := NewSQLiteInvocationGrantStore(filepath.Join(dir, "grants.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// ExpiresAt = ...00.5Z (shorter fractional text than ...00.51Z)
	exp1 := time.Date(2026, 12, 23, 6, 0, 0, 500_000_000, time.UTC)
	nowAfter := time.Date(2026, 12, 23, 6, 0, 0, 510_000_000, time.UTC)
	g1 := InvocationGrant{Nonce: "n1", IssuedAt: exp1.Add(-time.Minute), ExpiresAt: exp1}
	if err := store.RecordIssued([]InvocationGrant{g1}); err != nil {
		t.Fatal(err)
	}
	res1, err := store.Consume("n1", invocationGrantFingerprint(g1), nowAfter)
	if err != nil {
		t.Fatal(err)
	}
	if res1 != InvocationGrantConsumeExpired {
		t.Fatalf("expired grant at .5Z checked at .51Z got %v, want expired", res1)
	}

	// ExpiresAt = ...00.51Z checked at ...00.5Z (still valid!)
	exp2 := time.Date(2026, 12, 23, 6, 0, 0, 510_000_000, time.UTC)
	nowBefore := time.Date(2026, 12, 23, 6, 0, 0, 500_000_000, time.UTC)
	g2 := InvocationGrant{Nonce: "n2", IssuedAt: exp2.Add(-time.Minute), ExpiresAt: exp2}
	if err := store.RecordIssued([]InvocationGrant{g2}); err != nil {
		t.Fatal(err)
	}
	res2, err := store.Consume("n2", invocationGrantFingerprint(g2), nowBefore)
	if err != nil {
		t.Fatal(err)
	}
	if res2 != InvocationGrantConsumeAccepted {
		t.Fatalf("valid grant at .51Z checked at .5Z got %v, want accepted", res2)
	}
}

type roleRecordingEmbedder struct {
	roles []embedding.Role
}

func (e *roleRecordingEmbedder) Embed(text string) ([]float32, error) {
	e.roles = append(e.roles, embedding.RoleNone)
	return []float32{1, 0}, nil
}

func (e *roleRecordingEmbedder) EmbedWithRole(text string, role embedding.Role) ([]float32, error) {
	e.roles = append(e.roles, role)
	return []float32{1, 0}, nil
}

func (e *roleRecordingEmbedder) EmbedBatchWithRole(texts []string, role embedding.Role) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		e.roles = append(e.roles, role)
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func (e *roleRecordingEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func (e *roleRecordingEmbedder) Dim() int { return 2 }
func (e *roleRecordingEmbedder) Close()   {}

func TestIntentClassifierWarmAnchorsUsesClassificationRole(t *testing.T) {
	emb := &roleRecordingEmbedder{}
	ic := NewIntentClassifier(emb)
	<-ic.warmupDone
	if len(emb.roles) == 0 {
		t.Fatal("expected warmAnchors to embed anchors")
	}
	for i, role := range emb.roles {
		if role != embedding.RoleClassification {
			t.Fatalf("anchor %d embedded with role %v, want RoleClassification", i, role)
		}
	}
}

type dupReranker struct{ names []string }

func (d dupReranker) Rerank(userMessage string, candidates []CandidateSummary, topK int) ([]string, error) {
	return d.names, nil
}

func TestRouterAndBuilderDeduplicateRerankerDuplicates(t *testing.T) {
	// DynamicToolBuilder deduplication
	reg := NewRegistry()
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("mcp_tool_%d", i)
		_ = reg.Register(RegisteredTool{
			Name:        name,
			Description: fmt.Sprintf("dynamic tool %d for testing deduplication", i),
			Category:    CategoryMCP,
			Status:      StatusAvailable,
		})
	}
	b := NewDynamicToolBuilder(reg)
	b.maxDynamic = 4
	b.SetReranker(dupReranker{names: []string{"mcp_tool_1", "mcp_tool_1", "mcp_tool_2"}})
	defs := b.Build("dynamic tool testing deduplication")
	seen := map[string]int{}
	for _, def := range defs {
		seen[ExtractToolName(def)]++
	}
	for name, count := range seen {
		if count > 1 {
			t.Fatalf("DynamicToolBuilder returned duplicate tool %q (%d times)", name, count)
		}
	}

	// Nil Router.RouteWithOptions must not panic, and RecommendWithOptions must count LegacyRouteCalls.
	var nilRouter *Router
	if got := nilRouter.RouteWithOptions("hello", nil, RouteOptions{}); got != nil {
		t.Fatalf("nil router returned %v, want nil", got)
	}
	r := NewRouter(nil)
	_, _ = r.RecommendWithOptions("hello", nil, RouteOptions{})
	if r.LegacyRouteCalls() != 1 {
		t.Fatalf("RecommendWithOptions did not increment LegacyRouteCalls: got %d", r.LegacyRouteCalls())
	}
}

func TestToolScopePlanAndScopeRouterDefects(t *testing.T) {
	// Empty AdapterName on a Required dependency must fail closed, not drop the edge.
	plan := ToolPlan{
		ID:            "plan:1",
		RootTaskID:    "root",
		CatalogDigest: "digest:1",
		Selections: []PlannedSelection{
			{ID: "sel:missing", NeedID: "need:missing", AdapterName: ""},
			{ID: "sel:write", NeedID: "need:write", AdapterName: "write_file", Requires: []string{"sel:missing"}},
		},
	}
	scope := ToolScopePlanFromToolPlan(plan, "scope:1", 0)
	r := NewRouter(nil)
	defs := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "write_file", "description": "write"}},
	}
	res := r.RouteForScopePlan(defs, scope)
	if res.Valid || res.DependencyClosed {
		t.Fatalf("expected invalid/unclosed scope when required selection has empty AdapterName: %+v", res)
	}
	if len(res.Tools) != 0 {
		t.Fatalf("expected orphan dependant not to be emitted in Tools, got %+v", res.SelectedNames)
	}

	// Negative MaxSelections must preserve earlier errors and emit no tools.
	neg := r.RouteForScopePlan(defs, ToolScopePlan{
		ScopeID:       "",
		CatalogDigest: "digest:1",
		AllowedNames:  []string{"write_file"},
		MaxSelections: -1,
	})
	if !strings.Contains(neg.Error, "scope_id_required") || !strings.Contains(neg.Error, "max_selections_invalid") {
		t.Fatalf("expected both errors preserved, got %q", neg.Error)
	}
	if len(neg.Tools) != 0 {
		t.Fatalf("expected no tools for negative MaxSelections, got %+v", neg.SelectedNames)
	}

	// Cycle A <-> B must not emit B as an orphan.
	defsAB := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "tool_a", "description": "a"}},
		{"type": "function", "function": map[string]interface{}{"name": "tool_b", "description": "b"}},
	}
	cyc := r.RouteForScopePlan(defsAB, ToolScopePlan{
		ScopeID:       "scope:cyc",
		CatalogDigest: "digest:1",
		AllowedNames:  []string{"tool_a", "tool_b"},
		Dependencies: map[string][]string{
			"tool_a": {"tool_b"},
			"tool_b": {"tool_a"},
		},
	})
	if cyc.Valid || len(cyc.Tools) != 0 {
		t.Fatalf("cycle must be invalid and emit no tools, got valid=%v selected=%v", cyc.Valid, cyc.SelectedNames)
	}
}

func TestParseRouteIntentJSONDistinguishesExplicitZeroConfidence(t *testing.T) {
	explicitZero := ParseRouteIntentJSON(`{"intent":"search","query_for_route":"foo","confidence":0}`)
	if explicitZero == nil {
		t.Fatal("expected non-nil intent for explicit zero confidence")
	}
	if explicitZero.Confidence != 0 || explicitZero.Usable() {
		t.Fatalf("explicit confidence=0 must stay 0 and unusable, got conf=%v usable=%v", explicitZero.Confidence, explicitZero.Usable())
	}
	omitted := ParseRouteIntentJSON(`{"intent":"search","query_for_route":"foo"}`)
	if omitted == nil || omitted.Confidence != 0.7 || !omitted.Usable() {
		t.Fatalf("omitted confidence should default to 0.7 and be usable, got %+v", omitted)
	}
}
