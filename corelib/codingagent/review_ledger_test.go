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

func TestSummarizeReviewLedgerDerivesMetrics(t *testing.T) {
	entries := []ReviewLedgerEntry{
		{Trigger: ReviewTriggerPlanSelfReview, Verdict: ReviewVerdictPass, DurationMS: 100},
		{Trigger: ReviewTriggerPlanSelfReview, Verdict: ReviewVerdictIssues, SameModel: true, DurationMS: 300,
			Issues: []ReviewIssue{{Op: "update", Target: "T1", Change: "missing test"}, {Op: "insert", Target: "T2", Change: "missing docs"}},
			Disposition: []ReviewDisposition{
				{IssueID: "r1", Action: "adopted", Reason: "fixed"},
				{IssueID: "r2", Action: "rejected", Reason: "not requested"},
				{IssueID: "r1", Action: "rejected"},
			}},
		{Trigger: ReviewTriggerFinalReview, Verdict: ReviewVerdictPass, SameModel: true, DurationMS: 200},
		{Trigger: ReviewTriggerFinalReview, Verdict: ReviewVerdictUnreviewed, FallbackFrom: "review", FallbackTo: "coding"},
		{Trigger: ReviewTriggerAdvisor, Verdict: ReviewVerdictAdvised, DurationMS: 50},
	}
	sum := SummarizeReviewLedger(entries)
	if sum.Entries != 5 || sum.Reviewed != 3 || sum.Unreviewed != 1 {
		t.Fatalf("counts = %+v", sum)
	}
	if sum.SameModel != 2 {
		t.Fatalf("same_model = %d, want 2", sum.SameModel)
	}
	if sum.SameModelRate < 0.399 || sum.SameModelRate > 0.401 {
		t.Fatalf("same_model_rate = %v", sum.SameModelRate)
	}
	if sum.Fallback != 1 || sum.FallbackRate < 0.199 || sum.FallbackRate > 0.201 {
		t.Fatalf("fallback = %d rate = %v", sum.Fallback, sum.FallbackRate)
	}
	if sum.Issues != 2 || sum.IssueEntries != 1 || sum.IssueDetectionRate < 0.333 || sum.IssueDetectionRate > 0.334 {
		t.Fatalf("issues = %d entries = %d rate = %v", sum.Issues, sum.IssueEntries, sum.IssueDetectionRate)
	}
	if sum.IssuesWithReply != 2 || sum.IssuesAdopted != 1 || sum.IssueAdoptionRate != 0.5 {
		t.Fatalf("disposition = %+v", sum)
	}
	if sum.AvgDurationMS != 162 {
		t.Fatalf("avg duration = %d, want 162 ((100+300+200+50)/4)", sum.AvgDurationMS)
	}
	if sum.AvgDurationByTrigger[ReviewTriggerPlanSelfReview] != 200 {
		t.Fatalf("trigger avg = %+v", sum.AvgDurationByTrigger)
	}
	// Same-model entry must be normalized before counting: pass becomes self_check.
	if sum.ByVerdict[ReviewVerdictPass] != 1 || sum.ByVerdict[ReviewVerdictSelfCheck] != 1 {
		t.Fatalf("by verdict = %+v", sum.ByVerdict)
	}
	if adv := SummarizeReviewLedger(nil); adv.Entries != 0 || adv.SameModelRate != 0 || adv.AvgDurationByTrigger == nil {
		t.Fatalf("empty summary = %+v", adv)
	}
}
func TestMergeReviewDispositionAndUnresolvedIssues(t *testing.T) {
	entry := ReviewLedgerEntry{
		Trigger: ReviewTriggerFinalReview,
		TaskID:  "T2",
		Verdict: ReviewVerdictIssues,
		Issues: []ReviewIssue{
			{ID: "T2-r1", Target: "a.go", Change: "补测试"},
			{ID: "T2-r2", Target: "b.go", Change: "补文档"},
		},
	}
	merged, ok := MergeReviewDisposition(entry, ReviewDisposition{IssueID: "T2-r1", Action: "adopted", Reason: "已修复", ByTurn: 1})
	if !ok || len(merged.Disposition) != 1 || merged.Disposition[0].Action != ReviewDispositionAdopt {
		t.Fatalf("merge adopt = %+v ok=%v", merged.Disposition, ok)
	}
	if unresolved := UnresolvedReviewIssues(merged); len(unresolved) != 1 || unresolved[0].ID != "T2-r2" {
		t.Fatalf("unresolved after adopt = %+v", unresolved)
	}
	if _, ok := MergeReviewDisposition(entry, ReviewDisposition{IssueID: "T2-r2", Action: "reject"}); ok {
		t.Fatal("reject without reason must fail")
	}
	if _, ok := MergeReviewDisposition(entry, ReviewDisposition{IssueID: "missing", Action: "adopt"}); ok {
		t.Fatal("unknown issue id must fail")
	}
	merged, ok = MergeReviewDisposition(merged, ReviewDisposition{IssueID: "T2-r2", Action: "deferred", ByTurn: 2})
	if !ok || len(merged.Disposition) != 2 || merged.Disposition[1].Action != ReviewDispositionDefer {
		t.Fatalf("merge defer = %+v ok=%v", merged.Disposition, ok)
	}
	if unresolved := UnresolvedReviewIssues(merged); len(unresolved) != 1 || unresolved[0].ID != "T2-r2" {
		t.Fatalf("deferred issue must stay unresolved: %+v", unresolved)
	}
	merged, ok = MergeReviewDisposition(merged, ReviewDisposition{IssueID: "T2-r2", Action: "rejected", Reason: "不在范围", ByTurn: 3})
	if !ok || len(merged.Disposition) != 2 || merged.Disposition[1].Action != ReviewDispositionReject || merged.Disposition[1].ByTurn != 3 {
		t.Fatalf("replace disposition = %+v ok=%v", merged.Disposition, ok)
	}
	if unresolved := UnresolvedReviewIssues(merged); len(unresolved) != 0 {
		t.Fatalf("rejected issue still unresolved: %+v", unresolved)
	}
	sum := SummarizeReviewLedger([]ReviewLedgerEntry{merged})
	if sum.UnresolvedIssues != 0 || sum.IssuesWithReply != 2 || sum.IssuesAdopted != 1 {
		t.Fatalf("summary after dispositions = %+v", sum)
	}
	sum = SummarizeReviewLedger([]ReviewLedgerEntry{entry})
	if sum.UnresolvedIssues != 2 || sum.IssuesWithReply != 0 {
		t.Fatalf("summary without dispositions = %+v", sum)
	}
	firstDefer := entry
	firstDefer.Disposition = []ReviewDisposition{
		{IssueID: "T2-r1", Action: "defer"},
		{IssueID: "T2-r1", Action: "adopt"},
	}
	if unresolved := UnresolvedReviewIssues(firstDefer); len(unresolved) != 2 {
		t.Fatalf("first disposition must win (defer stays unresolved): %+v", unresolved)
	}
	sum = SummarizeReviewLedger([]ReviewLedgerEntry{firstDefer})
	if sum.IssuesWithReply != 1 || sum.IssuesAdopted != 0 || sum.UnresolvedIssues != 2 {
		t.Fatalf("summary must follow the first-row rule: %+v", sum)
	}
	// A malformed first row with an empty action still owns the issue: a later
	// duplicate must not turn it into an answered/adopted one.
	emptyFirst := entry
	emptyFirst.Disposition = []ReviewDisposition{
		{IssueID: "T2-r1", Action: ""},
		{IssueID: "T2-r1", Action: "adopt"},
	}
	if unresolved := UnresolvedReviewIssues(emptyFirst); len(unresolved) != 2 {
		t.Fatalf("an empty first disposition keeps the issue unresolved: %+v", unresolved)
	}
	sum = SummarizeReviewLedger([]ReviewLedgerEntry{emptyFirst})
	if sum.IssuesWithReply != 0 || sum.IssuesAdopted != 0 || sum.UnresolvedIssues != 2 {
		t.Fatalf("summary must ignore a duplicate after an empty first row: %+v", sum)
	}
	// Merging replaces the first row for an issue and drops later duplicates.
	duplicated := entry
	duplicated.Disposition = []ReviewDisposition{
		{IssueID: "T2-r1", Action: "defer"},
		{IssueID: "T2-r2", Action: "defer"},
		{IssueID: "T2-r1", Action: "adopt"},
	}
	cleaned, ok := MergeReviewDisposition(duplicated, ReviewDisposition{IssueID: "T2-r1", Action: "fixed", ByTurn: 4})
	if !ok || len(cleaned.Disposition) != 2 || cleaned.Disposition[0].IssueID != "T2-r1" ||
		cleaned.Disposition[0].Action != ReviewDispositionFix || cleaned.Disposition[0].ByTurn != 4 ||
		cleaned.Disposition[1].IssueID != "T2-r2" {
		t.Fatalf("merge duplicate dispositions = %+v ok=%v", cleaned.Disposition, ok)
	}
}
