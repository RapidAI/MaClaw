package codingagent

import "testing"

func TestReviewLedgerNormalizesBudgetAndStopReasonFields(t *testing.T) {
	e := ReviewLedgerEntry{
		Trigger:        " advisor ",
		Verdict:        ReviewVerdictBudgetExhausted,
		BudgetReason:   "   ",
		StopReason:     " " + ReviewStopReasonTimeout + " ",
		MaterialsScope: " 本轮改动文件 ",
		AdviceID:       " T1-a1 ",
		AdviceSummary:  "  建议内容  ",
		SameModel:      true,
	}
	n := e.Normalize()
	if n.Verdict != ReviewVerdictBudgetExhausted {
		t.Fatalf("verdict = %q", n.Verdict)
	}
	if !n.BudgetExhausted {
		t.Fatal("budget_exhausted verdict must imply BudgetExhausted")
	}
	if n.BudgetReason != "budget_exhausted" {
		t.Fatalf("budget reason = %q, want budget_exhausted", n.BudgetReason)
	}
	if n.StopReason != ReviewStopReasonTimeout || n.MaterialsScope != "本轮改动文件" || n.AdviceID != "T1-a1" || n.AdviceSummary != "建议内容" {
		t.Fatalf("normalized fields = %+v", n)
	}
}

func TestSummarizeReviewLedgerCountsBudgetExhausted(t *testing.T) {
	sum := SummarizeReviewLedger([]ReviewLedgerEntry{
		{Trigger: ReviewTriggerAdvisor, Verdict: ReviewVerdictAdvised},
		{Trigger: ReviewTriggerFinalReview, Verdict: ReviewVerdictBudgetExhausted, BudgetReason: "calls"},
		{Trigger: ReviewTriggerRequirementCoverage, Verdict: ReviewVerdictUnreviewed, BudgetExhausted: true, BudgetReason: "elapsed"},
		{Trigger: ReviewTriggerPlanSelfReview, Verdict: ReviewVerdictUnreviewed},
	})
	if sum.BudgetExhausted != 2 {
		t.Fatalf("BudgetExhausted = %d, want 2", sum.BudgetExhausted)
	}
	if sum.Unreviewed != 2 {
		t.Fatalf("Unreviewed = %d, want 2", sum.Unreviewed)
	}
	if sum.Reviewed != 0 {
		t.Fatalf("Reviewed = %d, want 0 (advised is not a review pass)", sum.Reviewed)
	}
	if sum.ByVerdict[ReviewVerdictAdvised] != 1 {
		t.Fatalf("advised verdict count = %d, want 1", sum.ByVerdict[ReviewVerdictAdvised])
	}
}
