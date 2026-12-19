package guiapp

import (
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

const codingReviewLedgerMaxEntries = 100

// codingReviewParseStopReason explains why a review call produced no usable
// verdict. The call's own stop reason (timeout, cancelled, upstream_error,
// empty_response, unavailable) wins; otherwise a non-empty answer that did not
// parse is recorded as parse_failed instead of leaving the field empty, and an
// empty answer as empty_response.
func codingReviewParseStopReason(raw, stopReason string) string {
	if reason := strings.TrimSpace(stopReason); reason != "" {
		return reason
	}
	if strings.TrimSpace(raw) != "" {
		return codingagent.ReviewStopReasonParseFailed
	}
	return codingagent.ReviewStopReasonEmptyResponse
}

// codingDecodeLastJSONObject scans raw for JSON objects that decode into T and
// satisfy accept, returning the LAST accepted one. Slicing from the first "{"/
// to the last "}" broke whenever a trailing explanation contained a brace
// (the slice then spanned prose, so a valid verdict was recorded as
// parse_failed) and when the prompt's schema example was echoed before the
// real answer. The answer comes last in both shapes, so the last accepted
// object is the one to trust.
func codingDecodeLastJSONObject[T any](raw string, accept func(T) bool) (T, bool) {
	var best T
	found := false
	rest := strings.TrimSpace(raw)
	for rest != "" {
		i := strings.Index(rest, "{")
		if i < 0 {
			break
		}
		var candidate T
		dec := json.NewDecoder(strings.NewReader(rest[i:]))
		if err := dec.Decode(&candidate); err == nil && (accept == nil || accept(candidate)) {
			best, found = candidate, true
		}
		rest = rest[i+1:]
	}
	return best, found
}

// codingFinalReviewEnabled reads only the published config snapshot. Default
// is off (gray rollout); a cold app stays off instead of reading config files
// on a hot path.
func codingFinalReviewEnabled(h *IMMessageHandler) bool {
	if h == nil || h.app == nil {
		return false
	}
	cfg := h.app.PeekConfig()
	if cfg == nil {
		return false
	}
	return cfg.IsCodingFinalReviewEnabled()
}

func decodeCodingReviewLedger(raw string) []codingagent.ReviewLedgerEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var entries []codingagent.ReviewLedgerEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil
	}
	return entries
}

// codingReviewLedgerEntries returns the persisted per-session ledger.
func (h *IMMessageHandler) codingReviewLedgerEntries(userID string) []codingagent.ReviewLedgerEntry {
	if h == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	return decodeCodingReviewLedger(h.getStickyCodingWorkbenchMemory(userID).ReviewLedgerJSON)
}

// codingReviewLedgerSummary derives the review metrics from the session ledger.
func (h *IMMessageHandler) codingReviewLedgerSummary(userID string) codingagent.ReviewLedgerSummary {
	return codingagent.SummarizeReviewLedger(h.codingReviewLedgerEntries(userID))
}

// recordCodingReviewDisposition applies the parent turn's answer to one issue
// on the latest matching ledger entry. A matching entry whose issue id is
// unknown, or a reject without a reason, is left unchanged and reports false.
func (h *IMMessageHandler) recordCodingReviewDisposition(userID, taskID, trigger string, disposition codingagent.ReviewDisposition, turn int) bool {
	if h == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	taskID = strings.TrimSpace(taskID)
	trigger = strings.TrimSpace(trigger)
	if taskID == "" && trigger == "" {
		return false
	}
	if turn > 0 {
		disposition.ByTurn = turn
	}
	updated := false
	var applied codingagent.ReviewDisposition
	var matchedTaskID, matchedTrigger string
	h.updateStickyCodingWorkbenchMemoryOpts(userID, true, func(m *stickyCodingWorkbenchMemory) {
		entries := decodeCodingReviewLedger(m.ReviewLedgerJSON)
		index := -1
		for i := len(entries) - 1; i >= 0; i-- {
			if trigger != "" && entries[i].Trigger != trigger {
				continue
			}
			if taskID != "" && entries[i].TaskID != taskID {
				continue
			}
			index = i
			break
		}
		if index < 0 {
			return
		}
		merged, ok := codingagent.MergeReviewDisposition(entries[index], disposition)
		if !ok {
			return
		}
		entries[index] = merged
		if raw, err := json.Marshal(entries); err == nil {
			m.ReviewLedgerJSON = string(raw)
			updated = true
			matchedTaskID = entries[index].TaskID
			matchedTrigger = entries[index].Trigger
			for _, d := range merged.Disposition {
				if d.IssueID == strings.TrimSpace(disposition.IssueID) {
					applied = d
					break
				}
			}
		}
	})
	if updated {
		if matchedTaskID == "" {
			matchedTaskID = "-"
		}
		log.Printf("[coding-review] disposition task=%s trigger=%s issue=%s action=%s by_turn=%d",
			matchedTaskID, matchedTrigger, applied.IssueID, applied.Action, applied.ByTurn)
	}
	return updated
}

// codingLedgerEntryHasIssue reports whether the entry carries the issue id.
func codingLedgerEntryHasIssue(entry codingagent.ReviewLedgerEntry, issueID string) bool {
	issueID = strings.TrimSpace(issueID)
	if issueID == "" {
		return false
	}
	for _, issue := range entry.Issues {
		if strings.TrimSpace(issue.ID) == issueID {
			return true
		}
	}
	return false
}

// recordCodingReviewDispositionForIssue resolves the ledger entry that owns the
// issue id (newest first, optional task/trigger filter) and records the parent
// turn's answer there. It is the deterministic entry point used by the
// one-shot disposition block parser; invalid answers (unknown issue, reject
// without a reason) leave the ledger unchanged and report false.
func (h *IMMessageHandler) recordCodingReviewDispositionForIssue(userID, taskID, trigger string, disposition codingagent.ReviewDisposition, turn int) bool {
	if h == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	issueID := strings.TrimSpace(disposition.IssueID)
	if issueID == "" {
		return false
	}
	taskID = strings.TrimSpace(taskID)
	trigger = strings.TrimSpace(trigger)
	if turn > 0 {
		disposition.ByTurn = turn
	}
	updated := false
	var applied codingagent.ReviewDisposition
	var matchedTaskID, matchedTrigger string
	h.updateStickyCodingWorkbenchMemoryOpts(userID, true, func(m *stickyCodingWorkbenchMemory) {
		entries := decodeCodingReviewLedger(m.ReviewLedgerJSON)
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i].Normalize()
			if taskID != "" && e.TaskID != taskID {
				continue
			}
			if trigger != "" && e.Trigger != trigger {
				continue
			}
			// The one-shot reply only names issues rendered from the ledger; an
			// entry without that issue (including an entry with no issues at all)
			// must not absorb the disposition.
			if !codingLedgerEntryHasIssue(e, issueID) {
				continue
			}
			merged, ok := codingagent.MergeReviewDisposition(entries[i], disposition)
			if !ok {
				break
			}
			entries[i] = merged
			if raw, err := json.Marshal(entries); err == nil {
				m.ReviewLedgerJSON = string(raw)
				updated = true
				matchedTaskID = merged.TaskID
				matchedTrigger = merged.Trigger
				for _, d := range merged.Disposition {
					if d.IssueID == issueID {
						applied = d
						break
					}
				}
			}
			break
		}
	})
	if updated {
		if matchedTaskID == "" {
			matchedTaskID = "-"
		}
		log.Printf("[coding-review] disposition task=%s trigger=%s issue=%s action=%s by_turn=%d source=parent_turn",
			matchedTaskID, matchedTrigger, applied.IssueID, applied.Action, applied.ByTurn)
	}
	return updated
}

// appendCodingReviewLedger normalizes one entry, enforces the same-model
// invariant, appends it to the session ledger and logs the [coding-review]
// line. It never fails and never changes task state.
func (h *IMMessageHandler) appendCodingReviewLedger(userID string, entry codingagent.ReviewLedgerEntry) codingagent.ReviewLedgerEntry {
	return h.appendCodingReviewLedgerWithBudgetKey(userID, entry.TaskID, entry)
}

// codingUniquifyReviewIssueIDs renames the new entry's issue ids that already
// exist in the session ledger. Auto-generated ids repeat across reviews of the
// same task (T1-r1) or plan (coding-plan-r1); a parent reply names only the
// issue id, so without unique ids the disposition lands on the newest colliding
// entry and an older unresolved issue can never be resolved.
func codingUniquifyReviewIssueIDs(entries []codingagent.ReviewLedgerEntry, issues []codingagent.ReviewIssue) []codingagent.ReviewIssue {
	if len(issues) == 0 {
		return issues
	}
	out := append([]codingagent.ReviewIssue(nil), issues...)
	used := map[string]bool{}
	for _, e := range entries {
		// Normalize mutates its Issues/Disposition slices in place; copy them so
		// computing legacy ids never rewrites the stored entries.
		clone := e
		clone.Issues = append([]codingagent.ReviewIssue(nil), e.Issues...)
		clone.Disposition = append([]codingagent.ReviewDisposition(nil), e.Disposition...)
		for _, issue := range clone.Normalize().Issues {
			if id := strings.TrimSpace(issue.ID); id != "" {
				used[id] = true
			}
		}
	}
	for i := range out {
		id := strings.TrimSpace(out[i].ID)
		if id == "" {
			continue
		}
		if !used[id] {
			used[id] = true
			continue
		}
		for n := 2; ; n++ {
			candidate := id + "-" + strconv.Itoa(n)
			if !used[candidate] {
				out[i].ID = candidate
				used[candidate] = true
				break
			}
		}
	}
	return out
}

// appendCodingReviewLedgerWithBudgetKey is appendCodingReviewLedger for flows
// whose shared review-budget bucket is keyed differently from the ledger's
// display task_id: plan self-review and coverage check reserve the plan bucket
// (codingPlanBudgetTaskID) while the ledger keeps the stable "coding-plan"
// label. An empty budgetTaskID falls back to the entry's TaskID.
func (h *IMMessageHandler) appendCodingReviewLedgerWithBudgetKey(userID, budgetTaskID string, entry codingagent.ReviewLedgerEntry) codingagent.ReviewLedgerEntry {
	entry = entry.Normalize()
	if entry.AtUnix == 0 {
		entry.AtUnix = time.Now().Unix()
	}
	// Provider-reported usage is accounted here (after the answer) on the
	// shared per-task review budget. Pre-call gates never guess cost.
	if strings.TrimSpace(budgetTaskID) == "" {
		budgetTaskID = entry.TaskID
	}
	h.recordCodingReviewBudgetUsage(userID, budgetTaskID, entry.InputTokens, entry.OutputTokens, entry.CostRMB)
	if h != nil && strings.TrimSpace(userID) != "" {
		h.updateStickyCodingWorkbenchMemoryOpts(userID, true, func(m *stickyCodingWorkbenchMemory) {
			entries := decodeCodingReviewLedger(m.ReviewLedgerJSON)
			entry.Issues = codingUniquifyReviewIssueIDs(entries, entry.Issues)
			entries = append(entries, entry)
			if len(entries) > codingReviewLedgerMaxEntries {
				entries = entries[len(entries)-codingReviewLedgerMaxEntries:]
			}
			if raw, err := json.Marshal(entries); err == nil {
				m.ReviewLedgerJSON = string(raw)
			}
			if len(entry.Issues) > 0 && len(codingagent.UnresolvedReviewIssues(entry)) > 0 {
				m.ReviewPromptPending = true
			}
		})
	}
	taskID := entry.TaskID
	if taskID == "" {
		taskID = "-"
	}
	budgetReason := entry.BudgetReason
	if budgetReason == "" && entry.BudgetExhausted {
		budgetReason = "budget_exhausted"
	}
	log.Printf("[coding-review] task=%s trigger=%s role=%s model=%s verdict=%s duration_ms=%d issues=%d same_model=%t fallback_from=%q fallback_to=%q budget_exhausted=%t budget_reason=%q stop_reason=%q advice_id=%q",
		taskID, entry.Trigger, entry.ReviewerRole, entry.ReviewerModel, entry.Verdict,
		entry.DurationMS, len(entry.Issues), entry.SameModel, entry.FallbackFrom, entry.FallbackTo,
		entry.BudgetExhausted, budgetReason, entry.StopReason, entry.AdviceID)
	return entry
}
