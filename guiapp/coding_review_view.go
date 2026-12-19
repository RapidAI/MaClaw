package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// codingReviewIssueView is one review issue projected for the UI. Unresolved
// means no terminal disposition (adopt/fix/reject) has been recorded yet; the
// card marks those issues as unhandled (§14.6).
type codingReviewIssueView struct {
	ID                string `json:"id"`
	Op                string `json:"op,omitempty"`
	Target            string `json:"target,omitempty"`
	Change            string `json:"change,omitempty"`
	Evidence          string `json:"evidence,omitempty"`
	Unresolved        bool   `json:"unresolved"`
	Disposition       string `json:"disposition,omitempty"`
	DispositionReason string `json:"disposition_reason,omitempty"`
	ByTurn            int    `json:"by_turn,omitempty"`
}

// codingReviewCardView is one review-ledger entry shown in the workbench
// review card: trigger, reviewer model, same-model badge, duration, verdict
// and provider-reported token/cost usage.
type codingReviewCardView struct {
	TaskID            string                  `json:"task_id,omitempty"`
	Trigger           string                  `json:"trigger"`
	ReviewerRole      string                  `json:"reviewer_role,omitempty"`
	ReviewerModel     string                  `json:"reviewer_model,omitempty"`
	SameModel         bool                    `json:"same_model"`
	DurationMS        int64                   `json:"duration_ms,omitempty"`
	Verdict           string                  `json:"verdict"`
	UnresolvedCount   int                     `json:"unresolved_count,omitempty"`
	Issues            []codingReviewIssueView `json:"issues,omitempty"`
	InputTokens       int                     `json:"input_tokens,omitempty"`
	OutputTokens      int                     `json:"output_tokens,omitempty"`
	CachedInputTokens int                     `json:"cached_input_tokens,omitempty"`
	CostRMB           float64                 `json:"cost_rmb,omitempty"`
	AtUnix            int64                   `json:"at_unix,omitempty"`
}

// buildCodingReviewCards returns the newest non-skipped ledger entries as UI
// cards, newest first, bounded to max.
func buildCodingReviewCards(entries []codingagent.ReviewLedgerEntry, max int) []codingReviewCardView {
	if max <= 0 {
		max = 5
	}
	var out []codingReviewCardView
	for i := len(entries) - 1; i >= 0 && len(out) < max; i-- {
		e := entries[i].Normalize()
		if e.Verdict == codingagent.ReviewVerdictSkipped {
			continue
		}
		card := codingReviewCardView{
			TaskID:            e.TaskID,
			Trigger:           e.Trigger,
			ReviewerRole:      e.ReviewerRole,
			ReviewerModel:     e.ReviewerModel,
			SameModel:         e.SameModel,
			DurationMS:        e.DurationMS,
			Verdict:           string(e.Verdict),
			UnresolvedCount:   len(codingagent.UnresolvedReviewIssues(e)),
			InputTokens:       e.InputTokens,
			OutputTokens:      e.OutputTokens,
			CachedInputTokens: e.CachedInputTokens,
			CostRMB:           e.CostRMB,
			AtUnix:            e.AtUnix,
		}
		// First row wins per issue id, the same rule UnresolvedReviewIssues and
		// SummarizeReviewLedger use. Overwriting with a later duplicate would
		// show an issue as handled while the count and the prompt still treat
		// it as unresolved.
		byIssue := make(map[string]codingagent.ReviewDisposition, len(e.Disposition))
		for _, d := range e.Disposition {
			id := strings.TrimSpace(d.IssueID)
			if id == "" {
				continue
			}
			if _, exists := byIssue[id]; exists {
				continue
			}
			byIssue[id] = d
		}
		for _, issue := range e.Issues {
			id := strings.TrimSpace(issue.ID)
			view := codingReviewIssueView{
				ID:         id,
				Op:         issue.Op,
				Target:     issue.Target,
				Change:     issue.Change,
				Evidence:   issue.Evidence,
				Unresolved: !codingagent.ReviewDispositionIsResolved(byIssue[id].Action),
			}
			if d, ok := byIssue[id]; ok {
				view.Disposition = codingagent.NormalizeReviewDispositionAction(d.Action)
				view.DispositionReason = d.Reason
				view.ByTurn = d.ByTurn
			}
			card.Issues = append(card.Issues, view)
		}
		out = append(out, card)
	}
	return out
}

// codingReviewPayloadFields adds the review card + by-role usage summary to a
// workbench snapshot payload when the session ledger has entries.
func (h *IMMessageHandler) codingReviewPayloadFields(mem stickyCodingWorkbenchMemory, payload map[string]interface{}) {
	if payload == nil {
		return
	}
	entries := decodeCodingReviewLedger(mem.ReviewLedgerJSON)
	if len(entries) == 0 {
		return
	}
	if cards := buildCodingReviewCards(entries, 5); len(cards) > 0 {
		payload["review_entries"] = cards
	}
	summary := codingagent.SummarizeReviewLedger(entries)
	payload["review_summary"] = summary
}
