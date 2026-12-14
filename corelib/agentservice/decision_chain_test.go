package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The decision may run on more than one model.
//
// One slow model must not end the decision: grok-4.7 needs 6-26s on this
// prompt while the budget is 8s plus a 5s late pass, and every message then
// fell through to the local fallback (hub3, 2026-12-12) — a person who asked
// for a 3D Flutter game watched the request disappear. The chain starts with
// the model that decides today and keeps the next one behind it, so a model
// that cannot answer gives way to one that can.
func TestDecisionLLMConfigChainKeepsTheNextModel(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	cfg.AuxiliaryLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example/v1", Key: "aux-key", Model: "aux-model"}
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	first, err := svc.DecisionLLMConfig(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfig: %v", err)
	}
	chain, err := svc.DecisionLLMConfigChain(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfigChain: %v", err)
	}
	if len(chain) < 2 {
		t.Fatalf("chain = %+v, want the foreground model behind the auxiliary one", chain)
	}
	if chain[0].URL != first.URL || chain[0].Model != first.Model {
		t.Fatalf("the chain starts with %q/%q, want the model that decides today (%q/%q)", chain[0].URL, chain[0].Model, first.URL, first.Model)
	}
	if chain[len(chain)-1].Model != "deepseek-v4.1-flash" {
		t.Fatalf("the chain ends with %q, want the foreground model behind the decision model", chain[len(chain)-1].Model)
	}
}

// One model is enough when there is nothing to fail over to: the decision
// keeps the whole budget it was given.
func TestDecisionLLMConfigChainHasOneModelWithoutOtherPins(t *testing.T) {
	svc, p, _ := setupServiceWithStore(t, NewMemoryStore())
	cfg := controlPlaneTestConfig()
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	chain, err := svc.DecisionLLMConfigChain(p)
	if err != nil {
		t.Fatalf("DecisionLLMConfigChain: %v", err)
	}
	if len(chain) != 1 {
		t.Fatalf("chain = %+v, want one model", chain)
	}
}
