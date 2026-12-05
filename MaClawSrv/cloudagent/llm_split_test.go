package cloudagent

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The coding-implement split: a coding instance's review model plans the
// turn, the implement model edits files. Both ride one custom push; when the
// implement row is absent (official instances, session pushes, older
// desktops) the review model serves every phase — the pre-split behaviour.
func TestImplementCfgFallsBackToReviewWithoutTheSplit(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL:   "https://impl.example/v1",
		Key:   "k-review",
		Model: "review-model",
		Label: "review-provider",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	review := rt.maclawCfg(inst)
	if review.Model != "review-model" || review.ProviderName != "review-provider" {
		t.Fatalf("review cfg model=%q provider=%q", review.Model, review.ProviderName)
	}
	implement := rt.implementCfg(inst)
	if implement.Model != "review-model" || implement.ProviderName != "review-provider" {
		t.Fatalf("implement fallback cfg model=%q provider=%q, want the review pair", implement.Model, implement.ProviderName)
	}
}

func TestImplementCfgUsesThePushedImplementModel(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL:   "https://impl.example/v1",
		Key:   "k-review",
		Model: "review-model",
		Label: "review-provider",
		CodingImplement: &CustomLLM{
			URL:   "https://impl.example/v1",
			Key:   "k-implement",
			Model: "implement-model",
			Label: "implement-provider",
		},
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	review := rt.maclawCfg(inst)
	if review.Model != "review-model" || review.ProviderName != "review-provider" {
		t.Fatalf("review cfg model=%q provider=%q, want the review pair", review.Model, review.ProviderName)
	}
	implement := rt.implementCfg(inst)
	if implement.Model != "implement-model" || implement.ProviderName != "implement-provider" {
		t.Fatalf("implement cfg model=%q provider=%q, want the implement pair", implement.Model, implement.ProviderName)
	}
}

// A stale implement row (missing credentials) must not kill the turn: the
// review model keeps serving every phase.
func TestImplementCfgSkipsAnInvalidImplementRow(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL:   "https://impl.example/v1",
		Key:   "k-review",
		Model: "review-model",
		Label: "review-provider",
		CodingImplement: &CustomLLM{
			URL:   "https://impl.example/v1",
			Model: "implement-model",
			Label: "implement-provider",
		},
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := rt.llmConfig(inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.MaclawLLMProviders) != 1 {
		t.Fatalf("providers = %d, want 1 (invalid implement skipped)", len(cfg.MaclawLLMProviders))
	}
	if got := rt.implementCfg(inst); got.Model != "review-model" {
		t.Fatalf("implement cfg model=%q, want the review fallback", got.Model)
	}
	_ = corelib.MaclawLLMConfig{}
}
