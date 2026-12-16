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
