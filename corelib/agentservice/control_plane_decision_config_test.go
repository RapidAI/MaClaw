package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The decision may run on the owner's own cheap model: the auxiliary model
// they pointed at for lightweight work. That is what keeps a slow
// conversation model off the question that is asked on every message.
func TestDecisionLLMConfigUsesTheAuxiliaryModel(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.AuxiliaryLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example/v1", Key: "aux-key", Model: "aux-model"}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://aux.example/v1" || got.Model != "aux-model" || got.Key != "aux-key" {
		t.Fatalf("decision config = %+v, want the auxiliary model", got)
	}
}

// The owner's own intent route wins over the auxiliary model: the route
// names the task, the auxiliary model is the general-purpose cheap one.
func TestDecisionLLMConfigPrefersTheIntentRoute(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.AuxiliaryLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example/v1", Key: "aux-key", Model: "aux-model"}
	cfg.ModelRoutes = map[string]corelib.ModelRouteConfig{
		"intent": {Model: "fast-model", URL: "https://route.example/v1", Key: "route-key"},
	}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://route.example/v1" || got.Model != "fast-model" || got.Key != "route-key" {
		t.Fatalf("decision config = %+v, want the intent route", got)
	}
}

// A Hub Decision pin wins over both: an administrator answer to "which
// model decides" outranks the owner's own route.
func TestDecisionLLMConfigUsesTheDecisionRolePin(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.AuxiliaryLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example/v1", Key: "aux-key", Model: "aux-model"}
	cfg.MaclawHubBotRoles.Decision = corelib.MaclawHubBotRole{Mode: corelib.MaclawHubBotRolePin, Provider: OfficialHubLLMProviderName}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://hub.example/api/llm/v1" || got.Model != "auto" {
		t.Fatalf("decision config = %+v, want the pinned official group", got)
	}
}

// Without any decision model of its own the decision keeps running on the
// model the owner pinned for the bot: nothing changes for them.
func TestDecisionLLMConfigKeepsTheForegroundModel(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	if _, err := svc.UpdateUserConfig(context.Background(), p, controlPlaneTestConfig()); err != nil {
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

// A Decision pin that names a provider that is gone must not take the
// decision path down: the decision falls back to the foreground model, the
// way it behaved before the pin existed.
func TestDecisionLLMConfigFallsBackWhenTheDecisionPinIsBroken(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.MaclawHubBotRoles.Decision = corelib.MaclawHubBotRole{Mode: corelib.MaclawHubBotRolePin, Provider: "gone"}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" {
		t.Fatalf("decision config = %+v, want the foreground fallback", got)
	}
}

// A masked secret is not a credential: a config that shows a masked
// auxiliary key is not a usable decision model.
func TestDecisionLLMConfigIgnoresAMaskedAuxiliaryKey(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.AuxiliaryLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example/v1", Key: "******", Model: "aux-model"}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	got, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	if got.URL != "https://www.workbuddy.ai/v2" {
		t.Fatalf("decision config = %+v, want the foreground fallback", got)
	}
}
