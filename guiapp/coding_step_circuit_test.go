package guiapp

import (
	"strings"
	"testing"
	"time"

	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func seedCircuitSteps(h *IMMessageHandler, userID string) {
	h.stickyCodingWorkbenchMemory.Store(userID, stickyCodingWorkbenchMemory{
		PlanRunStarted: true,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "第一步", Status: codingStepPending},
			{Index: 2, Title: "第二步", Status: codingStepPending},
		},
	})
}

func TestCodingStepCircuitBreakerPausesAfterTwoFailures(t *testing.T) {
	// Sticky workbench persistence derives a directory from the owner id; keep
	// it inside the test temp dir instead of the package directory.
	t.Chdir(t.TempDir())
	h := newCodingWorkbenchContinuationHandler(t)
	userID := "desktop-user:circuit-" + time.Now().Format("150405.000000000")
	seedCircuitSteps(h, userID)
	failResult := []v2.TaskRunResult{{TaskIndex: 1, Status: v2.TaskFailed, Error: "boom"}}

	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepFailed, "boom")
	if got := h.codingStepFailureCount(userID, 1); got != 1 {
		t.Fatalf("failures after first failure = %d, want 1", got)
	}
	if paused, notice := h.applyCodingStepCircuitBreaker(true, userID, false, failResult); paused || notice != "" {
		t.Fatalf("first failure paused=%v notice=%q, want no pause", paused, notice)
	}

	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepFailed, "boom again")
	if got := h.codingStepFailureCount(userID, 1); got != codingStepFailurePauseLimit {
		t.Fatalf("failures after second failure = %d, want %d", got, codingStepFailurePauseLimit)
	}
	paused, notice := h.applyCodingStepCircuitBreaker(true, userID, false, failResult)
	if !paused || strings.TrimSpace(notice) == "" {
		t.Fatalf("second failure paused=%v notice=%q, want pause with notice", paused, notice)
	}
	if !strings.Contains(notice, "T1") || !strings.Contains(notice, "2") {
		t.Fatalf("notice does not name the step and count: %q", notice)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if !mem.PlanPaused || mem.PlanPausedStep != 1 || mem.PlanPausedFailures != 2 || mem.PlanPausedReason == "" {
		t.Fatalf("plan pause state = %+v", mem)
	}

	// Re-evaluating the same paused state does not repeat the notice.
	if againPaused, againNotice := h.applyCodingStepCircuitBreaker(true, userID, false, failResult); !againPaused || againNotice != "" {
		t.Fatalf("repeat evaluation paused=%v notice=%q, want paused without notice", againPaused, againNotice)
	}
}

func TestCodingStepCircuitBreakerResumeGetsThirdAttempt(t *testing.T) {
	t.Chdir(t.TempDir())
	h := newCodingWorkbenchContinuationHandler(t)
	userID := "desktop-user:circuit-resume-" + time.Now().Format("150405.000000000")
	seedCircuitSteps(h, userID)
	failResult := []v2.TaskRunResult{{TaskIndex: 1, Status: v2.TaskFailed, Error: "boom"}}

	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepFailed, "boom")
	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepFailed, "boom")
	if paused, _ := h.applyCodingStepCircuitBreaker(true, userID, false, failResult); !paused {
		t.Fatal("two failures did not pause the plan")
	}
	h.clearCodingPlanPaused(userID)
	if mem := h.getStickyCodingWorkbenchMemory(userID); mem.PlanPaused {
		t.Fatal("explicit resume did not clear the pause flag")
	}

	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepFailed, "boom third")
	if got := h.codingStepFailureCount(userID, 1); got != codingStepFailureResumePauseLimit {
		t.Fatalf("failures after resume failure = %d, want %d", got, codingStepFailureResumePauseLimit)
	}
	paused, notice := h.applyCodingStepCircuitBreaker(true, userID, true, failResult)
	if !paused || strings.TrimSpace(notice) == "" {
		t.Fatalf("resume threshold paused=%v notice=%q, want pause with notice", paused, notice)
	}

	// A passed step clears its failure count.
	h.recordOrchestratedCodingStepStatus(true, userID, 1, codingStepPassed, "ok")
	if got := h.codingStepFailureCount(userID, 1); got != 0 {
		t.Fatalf("passed step kept failures = %d, want 0", got)
	}
}

func TestCodingStepCircuitBreakerVerifyFailureCountsOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	h := newCodingWorkbenchContinuationHandler(t)
	userID := "desktop-user:circuit-verify-" + time.Now().Format("150405.000000000")
	seedCircuitSteps(h, userID)
	h.updateStickyCodingStepVerify(userID, 1, "go test", false, "failed")
	h.updateStickyCodingStepVerify(userID, 1, "go test", false, "failed")
	if got := h.codingStepFailureCount(userID, 1); got != 2 {
		t.Fatalf("verify failure count = %d, want 2", got)
	}
	h.updateStickyCodingStepVerify(userID, 1, "go test", true, "passed")
	if got := h.codingStepFailureCount(userID, 1); got != 0 {
		t.Fatalf("verify pass did not clear failures: %d", got)
	}
	// Skips and iteration handoffs are not failures.
	h.recordOrchestratedCodingStepStatus(true, userID, 2, codingStepSkipped, "skipped: transient")
	if got := h.codingStepFailureCount(userID, 2); got != 0 {
		t.Fatalf("skip counted as failure: %d", got)
	}
}
