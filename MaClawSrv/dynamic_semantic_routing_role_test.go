package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The tree classifies a message: that is the decision question, and the owner
// may have pinned a model for it. The flat current provider is the last
// resort, so an owner whose models are all third-party must not have the
// classifier run on the official service.
func TestSrvIntentRoleLLMConfigFollowsTheOwnerDecisionPin(t *testing.T) {
	cfg := ownerThirdPartyOnlyConfig()
	got, err := srvIntentRoleLLMConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" || got.Model != "deepseek-v4.1-flash" || got.ProviderName != "WorkBuddy" {
		t.Fatalf("decision model = %+v", got)
	}
}

// An owner who pinned no decision model has the classifier follow the
// foreground role, which is the role the bot's own turn runs on.
func TestSrvIntentRoleLLMConfigFallsBackToTheForegroundPin(t *testing.T) {
	cfg := ownerThirdPartyOnlyConfig()
	cfg.MaclawLLMProfiles.Decision = corelib.MaclawLLMRoleAssignment{}
	got, err := srvIntentRoleLLMConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://api.x.ai/v1" || got.Model != "grok-4.7" {
		t.Fatalf("foreground model = %+v", got)
	}
}

// An owner who follows the service has the classifier run on the service
// route: the flat current provider is the official service for them.
func TestSrvIntentRoleLLMConfigFallsBackToTheServiceRoute(t *testing.T) {
	cfg := ownerThirdPartyOnlyConfig()
	cfg.MaclawGoLLMMode = corelib.MaclawGoLLMModeDefault
	cfg.MaclawLLMProfiles = nil
	got, err := srvIntentRoleLLMConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://hub.example/api/llm/v1" || got.Model != "auto" {
		t.Fatalf("service model = %+v", got)
	}
}

// srvIntentOwnPin is the "this role has a model of its own" marker. The
// field is a pointer: a missing value means the role follows the Hub.
func srvIntentOwnPin() *bool {
	own := false
	return &own
}

// ownerThirdPartyOnlyConfig is an owner whose own models are all
// third-party while the flat route still names the Hub service.
func ownerThirdPartyOnlyConfig() corelib.AppConfig {
	return corelib.AppConfig{
		MaclawGoLLMMode:          corelib.MaclawGoLLMModeCustom,
		MaclawLLMCurrentProvider: "hub-llm",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "hub-llm", URL: "https://hub.example/api/llm/v1", Key: "viewer-token", Model: "auto", IsHubService: true},
			{ID: "legacy_llmp_xai", Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "sk-xai", Model: "grok-4.7", Protocol: "openai"},
			{ID: "legacy_llmp_wb", Name: "WorkBuddy", URL: "https://www.workbuddy.ai/v2", Key: "sk-wb", Model: "deepseek-v4.1-flash", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Foreground: corelib.MaclawLLMRoleAssignment{Model: "grok-4.7", InheritHub: srvIntentOwnPin(), ProviderID: "legacy_llmp_xai"},
			Decision:   corelib.MaclawLLMRoleAssignment{Model: "deepseek-v4.1-flash", InheritHub: srvIntentOwnPin(), ProviderID: "legacy_llmp_wb"},
		},
	}
}
