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
	// ReviewVerdictAdvised means an advisory consultation answered. Advice is
	// not an approval or an issue verdict; same-model consultations use
	// self_check instead.
	ReviewVerdictAdvised ReviewVerdict = "advised"
	// ReviewVerdictSkipped means the trigger was considered and not run.
	ReviewVerdictSkipped ReviewVerdict = "skipped"
	// ReviewVerdictBudgetExhausted means the trigger was skipped because the
	// shared review budget for this task was already spent. It is never a
	// pass and never masks the actual cause.
	ReviewVerdictBudgetExhausted ReviewVerdict = "budget_exhausted"
)

// Review stop reasons. They tell the ledger WHY a review produced no usable
// verdict, so a timeout, a user cancellation, a preempted request, a detached
// background read and a budget skip stay distinguishable.
const (
	ReviewStopReasonTimeout        = "timeout"
	ReviewStopReasonCancelled      = "cancelled"
	ReviewStopReasonPreempted      = "preempted"
	ReviewStopReasonDetached       = "detached"
	ReviewStopReasonBudgetExhaust  = "budget_exhausted"
	ReviewStopReasonUpstreamError  = "upstream_error"
	ReviewStopReasonEmptyResponse  = "empty_response"
	ReviewStopReasonSelfCheck      = "self_check"
	ReviewStopReasonUnavailable    = "unavailable"
	ReviewStopReasonParseFailed    = "parse_failed"
	ReviewStopReasonUnparsedAnswer = "unparsed"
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

// Review disposition actions. A disposition answers one review issue:
// adopt or fix means the parent accepted it, reject means it declined it with
// a reason, and defer leaves it unresolved for a later turn.
const (
	ReviewDispositionAdopt  = "adopt"
	ReviewDispositionFix    = "fix"
	ReviewDispositionReject = "reject"
	ReviewDispositionDefer  = "defer"
)

// NormalizeReviewDispositionAction folds the accepted synonyms onto the four
// canonical actions. Unknown non-empty actions stay lowercase/trimmed so they
// remain visible instead of silently becoming a handled verdict.
func NormalizeReviewDispositionAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "adopt", "adopted", "accept", "accepted", "apply", "applied":
		return ReviewDispositionAdopt
	case "fix", "fixed", "resolve", "resolved":
		return ReviewDispositionFix
	case "reject", "rejected", "decline", "declined", "ignore", "ignored":
		return ReviewDispositionReject
	case "defer", "deferred", "later", "pending":
		return ReviewDispositionDefer
	default:
		return strings.ToLower(strings.TrimSpace(action))
	}
}

// ReviewDispositionIsAdopted reports whether an action accepted the finding.
func ReviewDispositionIsAdopted(action string) bool {
	switch NormalizeReviewDispositionAction(action) {
	case ReviewDispositionAdopt, ReviewDispositionFix:
		return true
	}
	return false
}

// ReviewDispositionIsResolved reports whether an issue received a terminal
// answer. Deferred and unknown actions remain unresolved.
func ReviewDispositionIsResolved(action string) bool {
	switch NormalizeReviewDispositionAction(action) {
	case ReviewDispositionAdopt, ReviewDispositionFix, ReviewDispositionReject:
		return true
	}
	return false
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
	// BudgetExhausted reports that the shared review budget skipped this
	// trigger. BudgetReason names the dimension that ran out (calls, elapsed,
	// advisor_cap, ...). StopReason records why a call that did run produced
	// no verdict, and MaterialsScope records what material range the digest
	// covered (for an advisor diff excerpt, the filtered scope).
	BudgetExhausted bool   `json:"budget_exhausted,omitempty"`
	BudgetReason    string `json:"budget_reason,omitempty"`
	StopReason      string `json:"stop_reason,omitempty"`
	MaterialsScope  string `json:"materials_scope,omitempty"`
	// AdviceID and AdviceSummary make an advisory answer traceable: which
	// consultation produced it and a bounded copy of what the main model saw.
	AdviceID      string `json:"advice_id,omitempty"`
	AdviceSummary string `json:"advice_summary,omitempty"`
	// Provider-reported usage for this review call. Missing values stay zero;
	// the host never estimates a provider leg that was not reported.
	InputTokens       int     `json:"input_tokens,omitempty"`
	OutputTokens      int     `json:"output_tokens,omitempty"`
	CachedInputTokens int     `json:"cached_input_tokens,omitempty"`
	CostRMB           float64 `json:"cost_rmb,omitempty"`
	AtUnix            int64   `json:"at_unix,omitempty"`
}

// Normalize enforces the review invariants and fills stable defaults:
//   - a same-model entry can never carry verdict "pass" (downgraded to
//     "self_check");
//   - an empty verdict becomes "skipped" (the trigger was considered but no
//     review entry was formed), and an unknown non-empty verdict becomes
//     "unreviewed";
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
	if e.InputTokens < 0 {
		e.InputTokens = 0
	}
	if e.OutputTokens < 0 {
		e.OutputTokens = 0
	}
	if e.CachedInputTokens < 0 {
		e.CachedInputTokens = 0
	}
	if e.CostRMB < 0 {
		e.CostRMB = 0
	}
	e.Verdict = ReviewVerdict(strings.ToLower(strings.TrimSpace(string(e.Verdict))))
	switch e.Verdict {
	case ReviewVerdictPass, ReviewVerdictSelfCheck, ReviewVerdictIssues,
		ReviewVerdictNotPassed, ReviewVerdictUnreviewed, ReviewVerdictSkipped,
		ReviewVerdictAdvised, ReviewVerdictBudgetExhausted:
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
	if e.Verdict == ReviewVerdictBudgetExhausted {
		e.BudgetExhausted = true
		if strings.TrimSpace(e.BudgetReason) == "" {
			e.BudgetReason = "budget_exhausted"
		}
	}
	e.BudgetReason = strings.TrimSpace(e.BudgetReason)
	e.StopReason = strings.TrimSpace(e.StopReason)
	e.MaterialsScope = strings.TrimSpace(e.MaterialsScope)
	e.AdviceID = strings.TrimSpace(e.AdviceID)
	e.AdviceSummary = strings.TrimSpace(e.AdviceSummary)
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

// MergeReviewDisposition applies the parent turn's answer to one issue.
// The entry is normalized first; the issue id must name an existing issue
// (when issues are present), the action must be non-empty, and a reject must
// carry a reason. A later disposition for the same issue replaces the earlier
// one so the ledger holds the current decision.
func MergeReviewDisposition(entry ReviewLedgerEntry, d ReviewDisposition) (ReviewLedgerEntry, bool) {
	entry = entry.Normalize()
	d.IssueID = strings.TrimSpace(d.IssueID)
	d.Action = NormalizeReviewDispositionAction(d.Action)
	d.Reason = strings.TrimSpace(d.Reason)
	if d.IssueID == "" || d.Action == "" {
		return entry, false
	}
	if len(entry.Issues) > 0 {
		found := false
		for _, issue := range entry.Issues {
			if strings.TrimSpace(issue.ID) == d.IssueID {
				found = true
				break
			}
		}
		if !found {
			return entry, false
		}
	}
	if d.Action == ReviewDispositionReject && d.Reason == "" {
		return entry, false
	}
	// Replace the first row for this issue and drop any later duplicates: the
	// ledger keeps one current decision per issue, and the first-row rule below
	// can never be shadowed by a stale copy.
	out := make([]ReviewDisposition, 0, len(entry.Disposition)+1)
	placed := false
	for _, existing := range entry.Disposition {
		if strings.TrimSpace(existing.IssueID) == d.IssueID {
			if !placed {
				out = append(out, d)
				placed = true
			}
			continue
		}
		out = append(out, existing)
	}
	if !placed {
		out = append(out, d)
	}
	entry.Disposition = out
	return entry, true
}

// UnresolvedReviewIssues returns the issues that have no terminal disposition
// (adopt/fix/reject), including deferred issues. The UI marks these as
// unhandled; they are never dropped from the ledger. When a legacy ledger
// holds duplicate rows for one issue, the FIRST row wins (a later duplicate
// can never silently resolve an issue that was first answered as defer); the
// review card and SummarizeReviewLedger follow the same rule.
func UnresolvedReviewIssues(entry ReviewLedgerEntry) []ReviewIssue {
	e := entry.Normalize()
	if len(e.Issues) == 0 {
		return nil
	}
	resolved := make(map[string]bool, len(e.Disposition))
	seen := make(map[string]bool, len(e.Disposition))
	for _, d := range e.Disposition {
		id := strings.TrimSpace(d.IssueID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if ReviewDispositionIsResolved(d.Action) {
			resolved[id] = true
		}
	}
	var out []ReviewIssue
	for _, issue := range e.Issues {
		if resolved[strings.TrimSpace(issue.ID)] {
			continue
		}
		out = append(out, issue)
	}
	return out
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
