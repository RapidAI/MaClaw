package codingagent

import (
	"testing"
)

func TestReviewLedgerNormalizeEnforcesSameModelInvariant(t *testing.T) {
	entry := ReviewLedgerEntry{
		Trigger:       ReviewTriggerFinalReview,
		SameModel:     true,
		Verdict:       ReviewVerdictPass,
		ReviewerModel: "qwen",
		Issues:        []ReviewIssue{{Op: "update", Target: "T1", Change: "do x"}},
	}.Normalize()
	if entry.Verdict != ReviewVerdictSelfCheck {
		t.Fatalf("same-model pass must downgrade to self_check, got %q", entry.Verdict)
	}
	if entry.ReviewerRole != "review" {
		t.Fatalf("default reviewer role = %q", entry.ReviewerRole)
	}
	if entry.Issues[0].ID != "r1" {
		t.Fatalf("issue id = %q, want r1", entry.Issues[0].ID)
	}
	if entry.SameModel != true {
		t.Fatalf("same_model flag was cleared")
	}
}

func TestReviewLedgerNormalizeKeepsDistinctPassAndUnknownVerdicts(t *testing.T) {
	entry := ReviewLedgerEntry{Trigger: ReviewTriggerPlanSelfReview, TaskID: "T3", Verdict: ReviewVerdictPass}.Normalize()
	if entry.Verdict != ReviewVerdictPass {
		t.Fatalf("distinct pass changed to %q", entry.Verdict)
	}
	unknown := ReviewLedgerEntry{Trigger: ReviewTriggerAdvisor, Verdict: "weird"}.Normalize()
	if unknown.Verdict != ReviewVerdictUnreviewed {
		t.Fatalf("unknown verdict = %q, want unreviewed", unknown.Verdict)
	}
	empty := ReviewLedgerEntry{Trigger: ReviewTriggerFinalReview}.Normalize()
	if empty.Verdict != ReviewVerdictSkipped {
		t.Fatalf("empty verdict = %q, want skipped", empty.Verdict)
	}
}

func TestReviewMaterialsDigestChangesWithInput(t *testing.T) {
	a := ReviewMaterialsDigest("plan", "diff")
	b := ReviewMaterialsDigest("plan", "diff2")
	if a == b || len(a) != 16 {
		t.Fatalf("digests a=%q b=%q", a, b)
	}
	if ReviewMaterialsDigest("plan", "diff") != a {
		t.Fatalf("digest is not stable")
	}
}
