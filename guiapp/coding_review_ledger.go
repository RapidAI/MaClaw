package guiapp

import (
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

const codingReviewLedgerMaxEntries = 100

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
	entry = entry.Normalize()
	if entry.AtUnix == 0 {
		entry.AtUnix = time.Now().Unix()
	}
	if h != nil && strings.TrimSpace(userID) != "" {
		h.updateStickyCodingWorkbenchMemoryOpts(userID, true, func(m *stickyCodingWorkbenchMemory) {
			entries := decodeCodingReviewLedger(m.ReviewLedgerJSON)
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
	log.Printf("[coding-review] task=%s trigger=%s role=%s model=%s verdict=%s duration_ms=%d issues=%d same_model=%t fallback_from=%q fallback_to=%q",
		taskID, entry.Trigger, entry.ReviewerRole, entry.ReviewerModel, entry.Verdict,
		entry.DurationMS, len(entry.Issues), entry.SameModel, entry.FallbackFrom, entry.FallbackTo)
	return entry
}
