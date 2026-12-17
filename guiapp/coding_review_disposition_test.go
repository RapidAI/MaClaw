package guiapp

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

func TestCodingReviewDispositionPromptOneShotAndParse(t *testing.T) {
	app := newProjectSearchTestApp(t)
	h := &IMMessageHandler{app: app}
	userID := "review-prompt-user:" + time.Now().Format("150405.000000000")
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger:       codingagent.ReviewTriggerFinalReview,
		TaskID:        "T1",
		ReviewerRole:  "review",
		ReviewerModel: "review-model",
		Verdict:       codingagent.ReviewVerdictIssues,
		Issues:        []codingagent.ReviewIssue{{Op: "edit", Target: "a.go", Change: "补边界测试", Evidence: "diff missing case"}},
	})
	context := h.takeCodingPendingReviewContext(userID)
	if !strings.HasPrefix(context, codingChildReviewContextHeader) {
		t.Fatalf("review context header missing: %q", context)
	}
	for _, want := range []string{codingReviewDispositionFence, "T1-r1", "target=a.go", "change=补边界测试"} {
		if !strings.Contains(context, want) {
			t.Fatalf("review context missing %q: %q", want, context)
		}
	}
	if again := h.takeCodingPendingReviewContext(userID); again != "" {
		t.Fatalf("review prompt must be one-shot, got again: %q", again)
	}
	resp := &IMAgentResponse{Text: "完成说明。\n```" + codingReviewDispositionFence + "\n" +
		"{\"issue_id\":\"T1-r1\",\"action\":\"reject\",\"reason\":\"not a real bug\"}\n```\n"}
	if applied := h.applyCodingReviewDispositionsFromResponse(userID, resp, 3); applied != 1 {
		t.Fatalf("applied = %d, want 1", applied)
	}
	if strings.Contains(resp.Text, codingReviewDispositionFence) || !strings.Contains(resp.Text, "完成说明。") {
		t.Fatalf("response text after strip = %q", resp.Text)
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) != 1 || len(entries[0].Disposition) != 1 {
		t.Fatalf("ledger entries = %+v", entries)
	}
	d := entries[0].Disposition[0]
	if d.IssueID != "T1-r1" || d.Action != codingagent.ReviewDispositionReject || d.Reason != "not a real bug" || d.ByTurn != 3 {
		t.Fatalf("disposition = %+v", d)
	}
	if sum := h.codingReviewLedgerSummary(userID); sum.UnresolvedIssues != 0 || sum.IssuesWithReply != 1 {
		t.Fatalf("summary after disposition = %+v", sum)
	}
}

func TestCodingReviewDispositionResponseIgnoresProseAndInvalidAnswers(t *testing.T) {
	app := newProjectSearchTestApp(t)
	h := &IMMessageHandler{app: app}
	userID := "review-invalid-user:" + time.Now().Format("150405.000000000")
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger: codingagent.ReviewTriggerPlanSelfReview,
		TaskID:  "T2",
		Verdict: codingagent.ReviewVerdictIssues,
		Issues:  []codingagent.ReviewIssue{{ID: "T2-r1", Target: "b.go", Change: "补校验"}},
	})
	_ = h.takeCodingPendingReviewContext(userID)
	plain := &IMAgentResponse{Text: "```json\n{\"issue_id\":\"T2-r1\",\"action\":\"adopt\"}\n```"}
	if applied := h.applyCodingReviewDispositionsFromResponse(userID, plain, 1); applied != 0 {
		t.Fatalf("plain json block applied=%d, want 0", applied)
	}
	unclosed := &IMAgentResponse{Text: "```" + codingReviewDispositionFence + "\n{\"issue_id\":\"T2-r1\",\"action\":\"adopt\"}"}
	if applied := h.applyCodingReviewDispositionsFromResponse(userID, unclosed, 1); applied != 0 {
		t.Fatalf("unclosed fence applied=%d, want 0", applied)
	}
	invalid := &IMAgentResponse{Text: "```" + codingReviewDispositionFence + "\n{\"issue_id\":\"T2-r1\",\"action\":\"reject\"}\n```"}
	if applied := h.applyCodingReviewDispositionsFromResponse(userID, invalid, 1); applied != 0 {
		t.Fatalf("reject without reason applied=%d, want 0", applied)
	}
	if entries := h.codingReviewLedgerEntries(userID); len(entries) != 1 || len(entries[0].Disposition) != 0 {
		t.Fatalf("ledger changed by invalid answers: %+v", entries)
	}
	valid := &IMAgentResponse{Text: "```" + codingReviewDispositionFence + "\n{\"issue_id\":\"T2-r1\",\"action\":\"adopt\",\"task_id\":\"T2\",\"trigger\":\"plan_self_review\"}\n```"}
	if applied := h.applyCodingReviewDispositionsFromResponse(userID, valid, 2); applied != 1 {
		t.Fatalf("valid disposition applied=%d, want 1", applied)
	}
}

func TestCodingReviewDispositionDoesNotLandOnIssueFreeEntry(t *testing.T) {
	app := newProjectSearchTestApp(t)
	h := &IMMessageHandler{app: app}
	userID := "review-issuefree-user:" + time.Now().Format("150405.000000000")
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger: codingagent.ReviewTriggerPlanSelfReview,
		TaskID:  "T3",
		Verdict: codingagent.ReviewVerdictIssues,
		Issues:  []codingagent.ReviewIssue{{ID: "T3-r1", Target: "c.go", Change: "补校验"}},
	})
	// A newer entry with no issues must not absorb a disposition that names the
	// older entry's issue.
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger: codingagent.ReviewTriggerFinalReview,
		TaskID:  "T3",
		Verdict: codingagent.ReviewVerdictPass,
	})
	if h.recordCodingReviewDispositionForIssue(userID, "T3", codingagent.ReviewTriggerFinalReview, codingagent.ReviewDisposition{
		IssueID: "T3-r1", Action: "adopt",
	}, 4) {
		t.Fatal("issue-free entry absorbed the disposition")
	}
	entries := h.codingReviewLedgerEntries(userID)
	if len(entries) != 2 || len(entries[0].Disposition) != 0 || len(entries[1].Disposition) != 0 {
		t.Fatalf("ledger changed: %+v", entries)
	}
}

func TestCodingReviewCardsMarkUnresolvedAndRoleUsage(t *testing.T) {
	app := newProjectSearchTestApp(t)
	h := &IMMessageHandler{app: app}
	userID := "review-cards-user:" + time.Now().Format("150405.000000000")
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger:       codingagent.ReviewTriggerPlanSelfReview,
		TaskID:        "T1",
		ReviewerRole:  "review",
		ReviewerModel: "review-model",
		SameModel:     false,
		DurationMS:    1200,
		Verdict:       codingagent.ReviewVerdictIssues,
		Issues:        []codingagent.ReviewIssue{{ID: "T1-r1", Target: "a.go", Change: "补测试"}, {ID: "T1-r2", Target: "b.go", Change: "补校验"}},
		InputTokens:   1000,
		OutputTokens:  200,
		CostRMB:       0.0123,
	})
	h.appendCodingReviewLedger(userID, codingagent.ReviewLedgerEntry{
		Trigger:       codingagent.ReviewTriggerRequirementCoverage,
		TaskID:        "T1",
		ReviewerRole:  "coding",
		ReviewerModel: "coding-model",
		Verdict:       codingagent.ReviewVerdictPass,
		InputTokens:   500,
		OutputTokens:  100,
		CostRMB:       0.003,
	})
	if !h.recordCodingReviewDispositionForIssue(userID, "T1", codingagent.ReviewTriggerPlanSelfReview, codingagent.ReviewDisposition{
		IssueID: "T1-r1", Action: "adopt",
	}, 2) {
		t.Fatal("adopt disposition was not recorded")
	}
	entries := h.codingReviewLedgerEntries(userID)
	cards := buildCodingReviewCards(entries, 5)
	if len(cards) != 2 {
		t.Fatalf("cards = %d, want 2", len(cards))
	}
	latest := cards[0]
	if latest.Trigger != codingagent.ReviewTriggerRequirementCoverage || latest.InputTokens != 500 || latest.CostRMB != 0.003 {
		t.Fatalf("latest card = %+v", latest)
	}
	issuesCard := cards[1]
	if issuesCard.UnresolvedCount != 1 || len(issuesCard.Issues) != 2 {
		t.Fatalf("issues card = %+v", issuesCard)
	}
	byID := map[string]codingReviewIssueView{}
	for _, issue := range issuesCard.Issues {
		byID[issue.ID] = issue
	}
	if byID["T1-r1"].Unresolved || byID["T1-r1"].Disposition != codingagent.ReviewDispositionAdopt {
		t.Fatalf("T1-r1 view = %+v", byID["T1-r1"])
	}
	if !byID["T1-r2"].Unresolved {
		t.Fatalf("T1-r2 must stay unresolved: %+v", byID["T1-r2"])
	}
	summary := h.codingReviewLedgerSummary(userID)
	if summary.InputTokens != 1500 || summary.OutputTokens != 300 || summary.ByRole["review"].InputTokens != 1000 || summary.ByRole["coding"].InputTokens != 500 {
		t.Fatalf("summary usage = %+v", summary)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	payload := map[string]interface{}{}
	h.codingReviewPayloadFields(mem, payload)
	if _, ok := payload["review_entries"]; !ok {
		t.Fatalf("payload missing review_entries: %+v", payload)
	}
	if _, ok := payload["review_summary"]; !ok {
		t.Fatalf("payload missing review_summary: %+v", payload)
	}
}
