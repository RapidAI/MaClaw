package codingagent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Review triggers. Every host or model initiated review uses one trigger name
// so logs, metrics and the ledger can be grouped without parsing free text.
const (
	ReviewTriggerPlanSelfReview      = "plan_self_review"
	ReviewTriggerRequirementCoverage = "requirement_coverage"
	ReviewTriggerFinalReview         = "final_review"
	ReviewTriggerAdvisor             = "advisor"
)

// ReviewVerdict is the normalized outcome of one review entry.
type ReviewVerdict string

const (
	// ReviewVerdictPass means an independent review model approved the work.
	// A same-model review must never use this verdict (invariant 1).
	ReviewVerdictPass ReviewVerdict = "pass"
	// ReviewVerdictSelfCheck means the same model checked its own work.
	ReviewVerdictSelfCheck ReviewVerdict = "self_check"
	// ReviewVerdictIssues means the review found issues (see Issues).
	ReviewVerdictIssues ReviewVerdict = "issues"
	// ReviewVerdictNotPassed means the review ran but did not pass.
	ReviewVerdictNotPassed ReviewVerdict = "not_passed"
	// ReviewVerdictUnreviewed means the review was triggered but produced no
	// usable verdict (timeout, provider error, parse failure, unavailable).
	ReviewVerdictUnreviewed ReviewVerdict = "unreviewed"
	// ReviewVerdictSkipped means the trigger was considered and not run.
	ReviewVerdictSkipped ReviewVerdict = "skipped"
)

// ReviewIssue is one actionable finding from a review.
type ReviewIssue struct {
	ID       string `json:"id,omitempty"`
	Op       string `json:"op,omitempty"`
	Target   string `json:"target,omitempty"`
	Change   string `json:"change,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// ReviewDisposition is the parent turn's reply to one issue: adopted,
// fixed, or rejected with a reason. Unanswered issues stay visible in UI.
type ReviewDisposition struct {
	IssueID string `json:"issue_id"`
	Action  string `json:"action"`
	Reason  string `json:"reason,omitempty"`
	ByTurn  int    `json:"by_turn,omitempty"`
}

// ReviewLedgerEntry is one review record. It is advisory only: it never
// carries authorization and never replaces verifier facts.
type ReviewLedgerEntry struct {
	TaskID          string              `json:"task_id,omitempty"`
	TurnID          string              `json:"turn_id,omitempty"`
	Trigger         string              `json:"trigger"`
	ReviewerRole    string              `json:"reviewer_role,omitempty"`
	ReviewerModel   string              `json:"reviewer_model,omitempty"`
	SameModel       bool                `json:"same_model"`
	DurationMS      int64               `json:"duration_ms,omitempty"`
	MaterialsDigest string              `json:"materials_digest,omitempty"`
	Verdict         ReviewVerdict       `json:"verdict"`
	Issues          []ReviewIssue       `json:"issues,omitempty"`
	Disposition     []ReviewDisposition `json:"disposition,omitempty"`
	FallbackFrom    string              `json:"fallback_from,omitempty"`
	FallbackTo      string              `json:"fallback_to,omitempty"`
	AtUnix          int64               `json:"at_unix,omitempty"`
}

// Normalize enforces the review invariants and fills stable defaults:
//   - a same-model entry can never carry verdict "pass" (downgraded to
//     "self_check");
//   - an empty/unknown verdict becomes "unreviewed" (or "skipped" passed in
//     explicitly);
//   - every issue gets a stable id when the reviewer omitted one.
func (e ReviewLedgerEntry) Normalize() ReviewLedgerEntry {
	e.Trigger = strings.TrimSpace(e.Trigger)
	e.TaskID = strings.TrimSpace(e.TaskID)
	e.TurnID = strings.TrimSpace(e.TurnID)
	e.ReviewerRole = strings.TrimSpace(e.ReviewerRole)
	if e.ReviewerRole == "" {
		e.ReviewerRole = "review"
	}
	e.ReviewerModel = strings.TrimSpace(e.ReviewerModel)
	e.Verdict = ReviewVerdict(strings.ToLower(strings.TrimSpace(string(e.Verdict))))
	switch e.Verdict {
	case ReviewVerdictPass, ReviewVerdictSelfCheck, ReviewVerdictIssues,
		ReviewVerdictNotPassed, ReviewVerdictUnreviewed, ReviewVerdictSkipped:
	default:
		if e.Verdict == "" {
			e.Verdict = ReviewVerdictSkipped
		} else {
			e.Verdict = ReviewVerdictUnreviewed
		}
	}
	if e.SameModel && e.Verdict == ReviewVerdictPass {
		e.Verdict = ReviewVerdictSelfCheck
	}
	if (e.Verdict == ReviewVerdictIssues || e.Verdict == ReviewVerdictNotPassed) && len(e.Issues) == 0 {
		// Keep explicit "issues" only when it has at least an empty skeleton;
		// an issues verdict with no item is still useful as a signal, so keep.
	}
	for i := range e.Issues {
		e.Issues[i].ID = strings.TrimSpace(e.Issues[i].ID)
		if e.Issues[i].ID == "" {
			id := fmt.Sprintf("r%d", i+1)
			if e.TaskID != "" {
				id = e.TaskID + "-" + id
			}
			e.Issues[i].ID = id
		}
		e.Issues[i].Op = strings.TrimSpace(e.Issues[i].Op)
		e.Issues[i].Target = strings.TrimSpace(e.Issues[i].Target)
		e.Issues[i].Change = strings.TrimSpace(e.Issues[i].Change)
		e.Issues[i].Evidence = strings.TrimSpace(e.Issues[i].Evidence)
	}
	for i := range e.Disposition {
		e.Disposition[i].IssueID = strings.TrimSpace(e.Disposition[i].IssueID)
		e.Disposition[i].Action = strings.TrimSpace(e.Disposition[i].Action)
		e.Disposition[i].Reason = strings.TrimSpace(e.Disposition[i].Reason)
	}
	return e
}

// ReviewMaterialsDigest fingerprints the bounded review materials so two
// entries can be compared without storing the whole diff/prompt twice.
func ReviewMaterialsDigest(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
