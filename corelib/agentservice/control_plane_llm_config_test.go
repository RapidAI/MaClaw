package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func controlPlaneTestConfig() corelib.AppConfig {
	inherit := false
	return corelib.AppConfig{
		MaclawLLMCurrentProvider: "hub-llm",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub_llm", Name: "hub-llm", URL: "https://hub.example/api/llm/v1", Key: "hub-key", Model: "auto", IsHubService: true},
			{ID: "legacy_workbuddy", Name: "WorkBuddy 国际版", URL: "https://www.workbuddy.ai/v2", Key: "wb-key", Model: "deepseek-v4.1-flash"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Foreground: corelib.MaclawLLMRoleAssignment{Model: "deepseek-v4.1-flash", InheritHub: &inherit, ProviderID: "legacy_workbuddy"},
		},
	}
}

// The classifiers that decide what a message means must run on the model the
// owner pinned for the bot. Running them on another provider (the flat
// current provider) meant a decision that could not be read turned every
// message into a new task, and the task the person asked to stop kept
// running.
func TestControlPlaneLLMConfigFollowsTheOwnerPinnedModel(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	if _, err := svc.UpdateUserConfig(context.Background(), p, controlPlaneTestConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.ControlPlaneLLMConfig(p)
	if err != nil {
		t.Fatalf("ControlPlaneLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" {
		t.Fatalf("control plane url = %q, want the pinned provider url", got.URL)
	}
	if got.Model != "deepseek-v4.1-flash" {
		t.Fatalf("control plane model = %q, want the pinned model", got.Model)
	}
	if got.Key != "wb-key" {
		t.Fatalf("control plane key = %q, want the pinned provider key", got.Key)
	}
}

// Without a pin the classifier keeps the current provider: a user who never
// chose a model for the bot is unaffected.
func TestControlPlaneLLMConfigKeepsTheCurrentProvider(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawLLMProfiles = nil
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.ControlPlaneLLMConfig(p)
	if err != nil {
		t.Fatalf("ControlPlaneLLMConfig: %v", err)
	}
	if got.URL != "https://hub.example/api/llm/v1" || got.Model != "auto" {
		t.Fatalf("control plane config = url %q model %q, want the current provider", got.URL, got.Model)
	}
}

// A pin that names a provider that is gone must not take the decision path
// down: the classifier falls back to the current provider.
func TestControlPlaneLLMConfigFallsBackWhenThePinIsBroken(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawLLMProfiles.Foreground.ProviderID = "gone"
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.ControlPlaneLLMConfig(p)
	if err != nil {
		t.Fatalf("ControlPlaneLLMConfig: %v", err)
	}
	if got.URL != "https://hub.example/api/llm/v1" {
		t.Fatalf("control plane url = %q, want the fallback current provider url", got.URL)
	}
}
