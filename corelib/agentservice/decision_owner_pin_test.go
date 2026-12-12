package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The owner's own decision pin is the first source: the model they picked
// for the question every message asks (the GUI's MBot 设置→模型).
func TestDecisionLLMConfigUsesTheOwnerDecisionPin(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawGoLLMMode = corelib.MaclawGoLLMModeCustom
	inherit := false
	cfg.MaclawLLMProfiles.Decision = corelib.MaclawLLMRoleAssignment{
		Model:      "fast-model",
		InheritHub: &inherit,
		ProviderID: "legacy_workbuddy",
	}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" || got.Model != "fast-model" {
		t.Fatalf("decision config = %+v, want the owner's decision pin", got)
	}
}

// An owner who pinned a decision model but left the decision unset keeps the
// foreground model: the decision follows the model they talk to.
func TestDecisionLLMConfigFollowsTheOwnerForegroundPin(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawGoLLMMode = corelib.MaclawGoLLMModeCustom
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" || got.Model != "deepseek-v4.1-flash" {
		t.Fatalf("decision config = %+v, want the foreground model", got)
	}
}

// A decision pin the owner cannot resolve must not take the decision path
// down: the decision follows the foreground model instead.
func TestDecisionLLMConfigFallsBackWhenTheOwnerPinIsBroken(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawGoLLMMode = corelib.MaclawGoLLMModeCustom
	inherit := false
	cfg.MaclawLLMProfiles.Decision = corelib.MaclawLLMRoleAssignment{
		Model:      "fast-model",
		InheritHub: &inherit,
		ProviderID: "legacy_gone",
	}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" || got.Model != "deepseek-v4.1-flash" {
		t.Fatalf("decision config = %+v, want the foreground fallback", got)
	}
}
