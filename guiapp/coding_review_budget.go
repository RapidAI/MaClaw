package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// coding_review_budget.go — the shared review budget (doc §16 R3, §17 S2,
// §18 T1).
//
// Every review-slot trigger (advisor, final review, plan coverage, plan
// self-review) spends from one per-(user, task) budget stored on the handler.
// The gates that run BEFORE a call use only facts the host already has:
//   - the number of calls this task already reserved,
//   - wall-clock elapsed since the task's first review call,
//   - a one-shot payload-rune warning (a proxy for an oversized request).
//
// Cost and tokens are only known AFTER the provider answers, so they are
// accounted post-hoc from the ledger entry; they never act as a pre-call gate.
// The state is process-local and rebuilt on restart, keyed by
// (userID, taskID) — the same task scope the advisor cap already used.

const (
	reviewBudgetDefaultMaxCalls        = 12
	reviewBudgetDefaultMaxElapsed      = 15 * time.Minute
	reviewBudgetDefaultPayloadWarnRune = 8000
)

var (
	// Vars (not consts) so tests can force exhaustion deterministically.
	reviewBudgetMaxCalls        = reviewBudgetDefaultMaxCalls
	reviewBudgetMaxElapsed      = reviewBudgetDefaultMaxElapsed
	reviewBudgetPayloadWarnRune = reviewBudgetDefaultPayloadWarnRune
	reviewBudgetNow             = time.Now
)

type reviewBudgetKey struct {
	UserID string
	TaskID string
}

type reviewBudgetState struct {
	calls          int
	callsByTrigger map[string]int
	started        time.Time
	inputTokens    int
	outputTokens   int
	costRMB        float64
	payloadWarned  bool
}

func normalizeReviewBudgetKey(userID, taskID string) reviewBudgetKey {
	return reviewBudgetKey{UserID: strings.TrimSpace(userID), TaskID: strings.TrimSpace(taskID)}
}

// codingPlanBudgetTaskID names the shared budget bucket for one plan flow.
// Plan self-review, coverage check and coverage rewrite of the same goal in
// the same project share one budget; another goal or project gets its own
// key, so plan budgets do not leak across turns (doc §17.3). The ledger
// task_id stays the stable "coding-plan" label for display.
func codingPlanBudgetTaskID(goal, projectPath string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(goal) + "\x00" + strings.TrimSpace(projectPath)))
	return "coding-plan:" + hex.EncodeToString(sum[:6])
}

// reviewTriggerCallLimit is the per-trigger sub-limit inside the shared
// budget. Only the advisor has one (codingAdvisorMaxCallsPerTask); the other
// triggers are bounded by the shared total so plan loops keep their existing
// behaviour.
func reviewTriggerCallLimit(trigger string) int {
	switch strings.TrimSpace(trigger) {
	case codingagent.ReviewTriggerAdvisor:
		return codingAdvisorMaxCallsPerTask
	default:
		return 0
	}
}

// reserveCodingReviewCall atomically checks the pre-call gates and reserves
// one call. It returns "" on success, or the exhausted dimension
// ("advisor_cap", "calls", "elapsed").
func (h *IMMessageHandler) reserveCodingReviewCall(userID, taskID, trigger string, payloadRunes int) string {
	if h == nil {
		return ""
	}
	key := normalizeReviewBudgetKey(userID, taskID)
	trigger = strings.TrimSpace(trigger)
	h.reviewBudgetMu.Lock()
	defer h.reviewBudgetMu.Unlock()
	if h.reviewBudgets == nil {
		h.reviewBudgets = map[reviewBudgetKey]*reviewBudgetState{}
	}
	state := h.reviewBudgets[key]
	if state == nil {
		state = &reviewBudgetState{callsByTrigger: map[string]int{}}
		h.reviewBudgets[key] = state
	}
	if limit := reviewTriggerCallLimit(trigger); limit > 0 && state.callsByTrigger[trigger] >= limit {
		if trigger == codingagent.ReviewTriggerAdvisor {
			return "advisor_cap"
		}
		return "trigger_cap"
	}
	if reviewBudgetMaxCalls > 0 && state.calls >= reviewBudgetMaxCalls {
		return "calls"
	}
	now := reviewBudgetNow()
	if !state.started.IsZero() && reviewBudgetMaxElapsed > 0 && now.Sub(state.started) > reviewBudgetMaxElapsed {
		return "elapsed"
	}
	if state.started.IsZero() {
		state.started = now
	}
	state.calls++
	state.callsByTrigger[trigger]++
	if reviewBudgetPayloadWarnRune > 0 && payloadRunes > reviewBudgetPayloadWarnRune && !state.payloadWarned {
		state.payloadWarned = true
		log.Printf("[coding-review] budget payload_warn task=%s trigger=%s payload_runes=%d limit=%d",
			key.TaskID, trigger, payloadRunes, reviewBudgetPayloadWarnRune)
	}
	return ""
}

// recordCodingReviewBudgetUsage accounts provider-reported tokens and cost
// AFTER a call answered. It never gates a call.
func (h *IMMessageHandler) recordCodingReviewBudgetUsage(userID, taskID string, inputTokens, outputTokens int, costRMB float64) {
	if h == nil || (inputTokens <= 0 && outputTokens <= 0 && costRMB <= 0) {
		return
	}
	key := normalizeReviewBudgetKey(userID, taskID)
	h.reviewBudgetMu.Lock()
	defer h.reviewBudgetMu.Unlock()
	if h.reviewBudgets == nil {
		return
	}
	state := h.reviewBudgets[key]
	if state == nil {
		return
	}
	if inputTokens > 0 {
		state.inputTokens += inputTokens
	}
	if outputTokens > 0 {
		state.outputTokens += outputTokens
	}
	if costRMB > 0 {
		state.costRMB += costRMB
	}
}

// reviewBudgetUsageSnapshot returns a copy of the accounted usage for tests
// and diagnostics.
func (h *IMMessageHandler) reviewBudgetUsageSnapshot(userID, taskID string) (calls, inputTokens, outputTokens int, costRMB float64) {
	if h == nil {
		return 0, 0, 0, 0
	}
	key := normalizeReviewBudgetKey(userID, taskID)
	h.reviewBudgetMu.Lock()
	defer h.reviewBudgetMu.Unlock()
	state := h.reviewBudgets[key]
	if state == nil {
		return 0, 0, 0, 0
	}
	return state.calls, state.inputTokens, state.outputTokens, state.costRMB
}

// resetCodingReviewBudgets clears all shared budget state. Tests call it
// between cases that share a handler; production keeps budgets for the
// process lifetime because an async final review may outlive its task turn.
func (h *IMMessageHandler) resetCodingReviewBudgets() {
	if h == nil {
		return
	}
	h.reviewBudgetMu.Lock()
	h.reviewBudgets = nil
	h.reviewBudgetMu.Unlock()
}
