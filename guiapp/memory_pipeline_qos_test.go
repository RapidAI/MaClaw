package guiapp

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func TestM2_TriggerMemoryPipelineSoon_EarliestWinsAndMaxWait(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.memoryPipelineDebounce = 0
	app.memoryPipelineMaxWait = 200 * time.Millisecond
	app.ensureMemoryStore()
	if app.currentMemoryPipeline() == nil {
		t.Fatal("memory pipeline was not initialized")
	}

	// Schedule a short 45s trigger, then a longer 10m trigger: earliest-wins must keep 45s.
	app.triggerMemoryPipelineSoonWithReason(45*time.Second, "short-event")
	app.memoryPipelineScheduleMu.Lock()
	seq1 := app.memoryPipelineScheduleSeq
	next1 := app.memoryPipelineNextFireAt
	app.memoryPipelineScheduleMu.Unlock()

	app.triggerMemoryPipelineSoonWithReason(10*time.Minute, "long-event")
	app.memoryPipelineScheduleMu.Lock()
	seq2 := app.memoryPipelineScheduleSeq
	next2 := app.memoryPipelineNextFireAt
	app.memoryPipelineScheduleMu.Unlock()

	if seq2 != seq1 {
		t.Fatalf("longer 10m trigger must not reset existing earlier timer: seq1=%d seq2=%d", seq1, seq2)
	}
	if !next2.Equal(next1) {
		t.Fatalf("nextFireAt changed on longer trigger: before=%v after=%v", next1, next2)
	}

	// Even if a retry backoff is active (30s), a 10m trigger must not overwrite it.
	app.rescheduleMemoryPipelineRun(seq1, 30*time.Second)
	app.memoryPipelineScheduleMu.Lock()
	retryNext := app.memoryPipelineNextFireAt
	app.memoryPipelineScheduleMu.Unlock()

	app.triggerMemoryPipelineSoonWithReason(10*time.Minute, "after-retry")
	app.memoryPipelineScheduleMu.Lock()
	afterRetryNext := app.memoryPipelineNextFireAt
	retryActive := app.memoryPipelineRetryActive
	app.memoryPipelineScheduleMu.Unlock()

	if !retryActive || !afterRetryNext.Equal(retryNext) {
		t.Fatalf("active 30s retry timer must not be overwritten by 10m trigger: active=%v before=%v after=%v", retryActive, retryNext, afterRetryNext)
	}

	app.stopMemoryPipelineSchedule("test-cleanup")
}

func TestM2_RefreshMemoryEvolutionLLM_IgnoresOAuthTokenOnlyChange(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	if app.memoryStore == nil {
		t.Fatal("memory store was not initialized")
	}
	app.memoryMaintenance = memory.NewMaintenance(app.memoryStore, nil, nil)

	// First call initializes the fingerprint.
	app.refreshMemoryEvolutionLLM()
	app.memoryPipelineScheduleMu.Lock()
	fp1 := app.memoryEvolutionLLMFingerprint
	seq1 := app.memoryPipelineScheduleSeq
	app.memoryPipelineScheduleMu.Unlock()

	// Second call with identical effective LLM config (simulating OAuth token-only refresh)
	// must NOT reset or increment the memory pipeline schedule sequence.
	app.refreshMemoryEvolutionLLM()
	app.memoryPipelineScheduleMu.Lock()
	fp2 := app.memoryEvolutionLLMFingerprint
	seq2 := app.memoryPipelineScheduleSeq
	app.memoryPipelineScheduleMu.Unlock()

	if fp1 != fp2 {
		t.Fatalf("fingerprint drifted without config change: %q vs %q", fp1, fp2)
	}
	if seq2 != seq1 {
		t.Fatalf("unchanged fingerprint must not reschedule memory pipeline: seq1=%d seq2=%d", seq1, seq2)
	}

	app.stopMemoryPipelineSchedule("test-cleanup")
}
