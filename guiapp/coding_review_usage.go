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
	_ = cfg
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
	if in == 0 && out == 0 && cached == 0 && cacheWrite == 0 {
		return
	}
	t.Requests++
	t.InputTokens += in
	t.OutputTokens += out
	t.CachedInputTokens += cached
	_, _, _, _, total := corelib.CalculateLLMCostRMBWithCache(
		int64(in), int64(out), int64(cached), int64(cacheWrite),
		corelib.DefaultLLMInputPricePerMTokensRMB,
		corelib.DefaultLLMOutputPricePerMTokensRMB,
		corelib.DefaultLLMInputPricePerMTokensRMB/10,
		corelib.DefaultLLMInputPricePerMTokensRMB,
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
