package guiapp

import (
	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// codingLLMUsageTotals is the provider-reported usage accumulated across one
// review/lightweight model call (including classified retries). CostRMB is an
// estimate computed with the same default rate card as the coding workbench;
// a provider that reports no tokens leaves every field zero.
type codingLLMUsageTotals struct {
	Requests          int
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	CostRMB           float64
}

func (t *codingLLMUsageTotals) add(cfg corelib.MaclawLLMConfig, usage *llm.Usage) {
	if t == nil || usage == nil {
		return
	}
	in := usage.PromptTokens
	if in <= 0 {
		in = usage.InputTokens
	}
	out := usage.CompletionTokens
	if out <= 0 {
		out = usage.OutputTokens
	}
	cached := usage.CachedInputTokens
	cacheWrite := usage.CacheWriteTokens
	if in < 0 {
		in = 0
	}
	if out < 0 {
		out = 0
	}
	if cached < 0 {
		cached = 0
	}
	if cacheWrite < 0 {
		cacheWrite = 0
	}
	// Same clamp as corelib/agent.TurnUsageFromLLM: a provider that reports
	// more cached/write tokens than prompt tokens must not produce a negative
	// input leg.
	if cached > in {
		cached = in
	}
	if cacheWrite > in-cached {
		cacheWrite = in - cached
	}
	if in == 0 && out == 0 && cached == 0 && cacheWrite == 0 {
		return
	}
	inputPrice, outputPrice := cfg.InputPricePerMTokensRMB, cfg.OutputPricePerMTokensRMB
	cacheReadPrice, cacheWritePrice := cfg.CacheReadPricePerMTokensRMB, cfg.CacheWritePricePerMTokensRMB
	if inputPrice == 0 && outputPrice == 0 && cacheReadPrice == 0 && cacheWritePrice == 0 {
		inputPrice, outputPrice = corelib.DefaultLLMInputPricePerMTokensRMB, corelib.DefaultLLMOutputPricePerMTokensRMB
		cacheReadPrice, cacheWritePrice = inputPrice/10, inputPrice
	}
	t.Requests++
	t.InputTokens += in
	t.OutputTokens += out
	t.CachedInputTokens += cached
	_, _, _, _, total := corelib.CalculateLLMCostRMBWithCache(
		int64(in), int64(out), int64(cached), int64(cacheWrite),
		inputPrice, outputPrice, cacheReadPrice, cacheWritePrice,
	)
	t.CostRMB += total
}

func (t *codingLLMUsageTotals) merge(other codingLLMUsageTotals) {
	if t == nil {
		return
	}
	t.Requests += other.Requests
	t.InputTokens += other.InputTokens
	t.OutputTokens += other.OutputTokens
	t.CachedInputTokens += other.CachedInputTokens
	t.CostRMB += other.CostRMB
}

// applyToLedger copies the provider usage onto a ledger entry.
func (t codingLLMUsageTotals) applyToLedger(entry codingagent.ReviewLedgerEntry) codingagent.ReviewLedgerEntry {
	entry.InputTokens = t.InputTokens
	entry.OutputTokens = t.OutputTokens
	entry.CachedInputTokens = t.CachedInputTokens
	entry.CostRMB = t.CostRMB
	return entry
}
