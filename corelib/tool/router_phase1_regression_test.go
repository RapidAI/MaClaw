package tool

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/intent"
)

func TestBuildLegacyRoutingRecommendationPrioritizesCondKeep(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	selected := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "ssh"}},
		{"type": "function", "function": map[string]interface{}{"name": "web_search"}},
	}
	condKeep := map[string]bool{"ssh": true}
	rec := buildLegacyRoutingRecommendation("ssh prod", selected, []string{"web_search"}, []float64{0.42}, nil, condKeep, now)
	var sshEvidence *RoutingEvidence
	for i := range rec.Evidence {
		if rec.Evidence[i].ToolName == "ssh" {
			sshEvidence = &rec.Evidence[i]
			break
		}
	}
	if sshEvidence == nil {
		t.Fatalf("expected ssh evidence in %#v", rec.Evidence)
	}
	if sshEvidence.Reason != "current_turn_required" || sshEvidence.Score != 1 {
		t.Fatalf("want condKeep tool ssh to have reason=current_turn_required score=1, got reason=%q score=%v", sshEvidence.Reason, sshEvidence.Score)
	}
}

func TestRouteForScopeDeduplicatesAllTools(t *testing.T) {
	r := NewRouter(nil)
	allTools := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "read_file", "description": "first"}},
		{"type": "function", "function": map[string]interface{}{"name": "read_file", "description": "duplicate"}},
		{"type": "function", "function": map[string]interface{}{"name": "web_search", "description": "search"}},
	}
	got := r.RouteForScope(allTools, []string{"read_file", "web_search"})
	if len(got) != 2 {
		t.Fatalf("want 2 deduplicated tools, got %d: %#v", len(got), got)
	}
	if ExtractToolName(got[0]) != "read_file" || ExtractToolName(got[1]) != "web_search" {
		t.Fatalf("unexpected order/names: %q, %q", ExtractToolName(got[0]), ExtractToolName(got[1]))
	}
}

func TestRouteToolHeadVectorIgnoresModelDiscovery(t *testing.T) {
	disc := intent.ModelDiscoveryClassification()
	disc.QueryVec = []float32{0.1, 0.2, 0.3}
	if vec := routeToolHeadVector(intent.ClassificationResult{}, RouteOptions{PreResolved: &disc}); len(vec) != 0 {
		t.Fatalf("expected nil vector for model discovery PreResolved, got %v", vec)
	}
}

func TestNewRouterSetSkillIndexProviderNilSharesBM25(t *testing.T) {
	r := NewRouter(nil)
	r.SetSkillProvider(staticSkillProvider([]SkillSummary{
		{Name: "deploy_service", Description: "deploy production service", Triggers: []string{"deploy"}},
	}))
	r.SetSkillIndexProvider(nil)
	snap := r.snapshotForRoute()
	score, matched := snap.skillMatchScoreWithCapabilityConstraint("deploy production service", nil, false)
	if score <= 0 || len(matched) == 0 || matched[0] != "deploy_service" {
		t.Fatalf("expected shared skillBM25 to retain indexed skill after SetSkillIndexProvider(nil), got score=%v matched=%v", score, matched)
	}
}

type staticSkillProvider []SkillSummary

func (p staticSkillProvider) ListActiveSkills() []SkillSummary { return p }

func TestFilterSkillsByConditionsDropsInactiveSkill(t *testing.T) {
	r := NewRouter(nil)
	r.SetSkillProvider(staticSkillProvider([]SkillSummary{
		{Name: "active_skill", Description: "still active"},
	}))
	got := r.filterSkillsByConditions([]string{"active_skill", "removed_skill"}, nil)
	if len(got) != 1 || got[0] != "active_skill" {
		t.Fatalf("expected inactive skill to be dropped, got %#v", got)
	}
}
