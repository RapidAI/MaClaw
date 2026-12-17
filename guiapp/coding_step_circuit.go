package guiapp

import (
	"fmt"
	"log"
	"strings"
	"time"

	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// Step-level circuit breaker (doc §14.7): the same step failing repeatedly
// must not be retried blindly forever. Two accumulated failures pause the
// plan; a plan explicitly resumed by the user ("继续") gets one more failure
// of budget (three total) before pausing again. Pausing is host state only:
// it never changes task outcomes, never authorizes anything, and never blocks
// delivery of the partial result.
const (
	codingStepFailurePauseLimit       = 2
	codingStepFailureResumePauseLimit = 3
)

// codingStepFailureLimit returns the failure threshold for this turn. A plan
// resumed by an explicit user request uses the higher resume threshold.
func codingStepFailureLimit(resume bool) int {
	if resume {
		return codingStepFailureResumePauseLimit
	}
	return codingStepFailurePauseLimit
}

// codingStepFailureCount returns the persisted failure count of one plan step.
func (h *IMMessageHandler) codingStepFailureCount(userID string, index int) int {
	if h == nil || index <= 0 {
		return 0
	}
	mem := h.getStickyCodingWorkbenchMemory(strings.TrimSpace(userID))
	if st, ok := stickyCodingStepByIndex(mem.StepStatuses, index); ok {
		return st.Failures
	}
	return 0
}

func stickyCodingStepByIndex(steps []codingWorkbenchStepStatus, index int) (codingWorkbenchStepStatus, bool) {
	for _, st := range steps {
		if st.Index == index {
			return st, true
		}
	}
	return codingWorkbenchStepStatus{}, false
}

func codingStepCircuitBreakerNotice(index, failures, limit int) string {
	return codingExecText(
		fmt.Sprintf("Plan paused: step T%d failed %d times (limit %d). Inspect the failure, then reply \"continue\" to retry or adjust the plan.", index, failures, limit),
		fmt.Sprintf("计划已暂停：步骤 T%d 已累计失败 %d 次（上限 %d）。请检查失败原因后回复「继续」重试，或调整计划。", index, failures, limit),
		fmt.Sprintf("計劃已暫停：步驟 T%d 已累計失敗 %d 次（上限 %d）。請檢查失敗原因後回覆「繼續」重試，或調整計劃。", index, failures, limit),
	)
}

// applyCodingStepCircuitBreaker inspects this turn's failed step results and
// pauses the plan when a step reached its failure limit. It returns whether a
// plan is paused and, only on the transition into paused, the user-facing
// notice. Later failures of an already paused step do not repeat the notice.
func (h *IMMessageHandler) applyCodingStepCircuitBreaker(planned bool, userID string, resume bool, results []v2.TaskRunResult) (paused bool, notice string) {
	if h == nil || !planned || len(results) == 0 {
		return false, ""
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false, ""
	}
	limit := codingStepFailureLimit(resume)
	mem := h.getStickyCodingWorkbenchMemory(userID)
	trippedIndex := 0
	trippedFailures := 0
	for _, res := range results {
		if res.Status != v2.TaskFailed {
			continue
		}
		st, ok := stickyCodingStepByIndex(mem.StepStatuses, res.TaskIndex)
		if !ok {
			continue
		}
		if st.Status != codingStepFailed && st.Status != codingStepVerifyFail {
			continue
		}
		if st.Failures < limit {
			continue
		}
		trippedIndex = res.TaskIndex
		trippedFailures = st.Failures
		break
	}
	if trippedIndex <= 0 {
		return false, ""
	}
	alreadyPaused := mem.PlanPaused && mem.PlanPausedStep == trippedIndex && mem.PlanPausedFailures >= trippedFailures
	if alreadyPaused {
		return true, ""
	}
	reason := fmt.Sprintf("plan paused: T%d failed %d/%d times", trippedIndex, trippedFailures, limit)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanPaused = true
		m.PlanPausedStep = trippedIndex
		m.PlanPausedFailures = trippedFailures
		m.PlanPausedReason = reason
		m.PlanPausedAtUnix = time.Now().Unix()
	})
	log.Printf("[coding-circuit] user=%s step=T%d failures=%d limit=%d resume=%t action=pause_plan", userID, trippedIndex, trippedFailures, limit, resume)
	return true, codingStepCircuitBreakerNotice(trippedIndex, trippedFailures, limit)
}

// clearCodingPlanPaused marks that the user explicitly resumed the paused
// plan. Failure counters stay so a resumed plan cannot retry forever.
func (h *IMMessageHandler) clearCodingPlanPaused(userID string) {
	if h == nil || strings.TrimSpace(userID) == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(strings.TrimSpace(userID), func(m *stickyCodingWorkbenchMemory) {
		if !m.PlanPaused {
			return
		}
		log.Printf("[coding-circuit] user=%s step=T%d resume=explicit action=resume_plan", strings.TrimSpace(userID), m.PlanPausedStep)
		m.PlanPaused = false
		m.PlanPausedStep = 0
		m.PlanPausedFailures = 0
		m.PlanPausedReason = ""
		m.PlanPausedAtUnix = 0
	})
}
