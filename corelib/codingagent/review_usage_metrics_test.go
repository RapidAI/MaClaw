package codingagent

import "testing"

func TestSummarizeReviewLedgerGroupsProviderUsageByRole(t *testing.T) {
	entries := []ReviewLedgerEntry{
		{Trigger: ReviewTriggerFinalReview, ReviewerRole: "review", Verdict: ReviewVerdictPass, InputTokens: 100, OutputTokens: 20, CostRMB: 0.01},
		{Trigger: ReviewTriggerRequirementCoverage, ReviewerRole: "coding", Verdict: ReviewVerdictPass, InputTokens: 300, OutputTokens: 40, CostRMB: 0.02},
		{Trigger: ReviewTriggerAdvisor, ReviewerRole: "review", Verdict: ReviewVerdictPass, SameModel: true, InputTokens: -5, OutputTokens: -2, CostRMB: -1},
	}
	sum := SummarizeReviewLedger(entries)
	if sum.InputTokens != 400 || sum.OutputTokens != 60 {
		t.Fatalf("totals in=%d out=%d", sum.InputTokens, sum.OutputTokens)
	}
	if sum.CostRMB < 0.029 || sum.CostRMB > 0.031 {
		t.Fatalf("cost=%.6f", sum.CostRMB)
	}
	review := sum.ByRole["review"]
	if review.Entries != 2 || review.InputTokens != 100 || review.OutputTokens != 20 || review.CostRMB != 0.01 {
		t.Fatalf("review role usage = %+v", review)
	}
	coding := sum.ByRole["coding"]
	if coding.Entries != 1 || coding.InputTokens != 300 || coding.OutputTokens != 40 {
		t.Fatalf("coding role usage = %+v", coding)
	}
	normalized := entries[2].Normalize()
	if normalized.InputTokens != 0 || normalized.OutputTokens != 0 || normalized.CostRMB != 0 {
		t.Fatalf("negative usage not cleared: %+v", normalized)
	}
	if normalized.Verdict != ReviewVerdictSelfCheck {
		t.Fatalf("same-model pass verdict = %q", normalized.Verdict)
	}
}
