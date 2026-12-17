package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestCodingLLMUsageTotalsAccumulateProviderUsage(t *testing.T) {
	var totals codingLLMUsageTotals
	totals.add(corelib.MaclawLLMConfig{}, nil)
	totals.add(corelib.MaclawLLMConfig{}, &llm.Usage{})
	if totals.Requests != 0 || totals.InputTokens != 0 || totals.CostRMB != 0 {
		t.Fatalf("zero usage counted: %+v", totals)
	}
	totals.add(corelib.MaclawLLMConfig{}, &llm.Usage{PromptTokens: 1000, CompletionTokens: 200, CachedInputTokens: 400})
	if totals.Requests != 1 || totals.InputTokens != 1000 || totals.OutputTokens != 200 || totals.CachedInputTokens != 400 || totals.CostRMB <= 0 {
		t.Fatalf("openai usage totals = %+v", totals)
	}
	totals.add(corelib.MaclawLLMConfig{}, &llm.Usage{InputTokens: 500, OutputTokens: 50})
	if totals.Requests != 2 || totals.InputTokens != 1500 || totals.OutputTokens != 250 || totals.CachedInputTokens != 400 {
		t.Fatalf("fallback usage totals = %+v", totals)
	}
	var merged codingLLMUsageTotals
	merged.merge(codingLLMUsageTotals{Requests: 1, InputTokens: 10, OutputTokens: 5, CostRMB: 0.1})
	merged.merge(codingLLMUsageTotals{Requests: 2, InputTokens: 20, OutputTokens: 7, CostRMB: 0.2})
	if merged.Requests != 3 || merged.InputTokens != 30 || merged.OutputTokens != 12 || merged.CostRMB < 0.2999 || merged.CostRMB > 0.3001 {
		t.Fatalf("merged totals = %+v", merged)
	}
	entry := merged.applyToLedger(codingagent.ReviewLedgerEntry{Trigger: codingagent.ReviewTriggerFinalReview})
	if entry.InputTokens != 30 || entry.OutputTokens != 12 || entry.CostRMB < 0.2999 || entry.CostRMB > 0.3001 {
		t.Fatalf("ledger entry = %+v", entry)
	}
}

func TestCodingLLMUsageTotalsClampsCacheAndHonorsProviderPricing(t *testing.T) {
	// More cached than prompt tokens must not yield a negative input leg.
	var clamped codingLLMUsageTotals
	clamped.add(corelib.MaclawLLMConfig{}, &llm.Usage{PromptTokens: 100, CompletionTokens: 10, CachedInputTokens: 400, CacheWriteTokens: 50})
	if clamped.CachedInputTokens != 100 || clamped.CostRMB <= 0 {
		t.Fatalf("clamped totals = %+v", clamped)
	}
	// Configured prices win over the default rate card, matching TurnUsageFromLLM.
	cfg := corelib.MaclawLLMConfig{
		InputPricePerMTokensRMB:      4,
		OutputPricePerMTokensRMB:     8,
		CacheReadPricePerMTokensRMB:  1,
		CacheWritePricePerMTokensRMB: 4,
	}
	var priced codingLLMUsageTotals
	priced.add(cfg, &llm.Usage{PromptTokens: 1000000, CompletionTokens: 0})
	if priced.CostRMB < 3.999 || priced.CostRMB > 4.001 {
		t.Fatalf("configured-price cost = %v, want ~4", priced.CostRMB)
	}
}
