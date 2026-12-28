package guiapp

import (
	"os"
	"regexp"
	"sync"
	"testing"
	"time"
)

// skydiveDiagFakeClock installs a controllable clock (arm hooks install
// a frozen one) and returns an advance function. Dispatch timing reads
// skydiveNowFn, so tests advance the fake clock inside the dispatch
// stub instead of sleeping in real time.
func skydiveDiagFakeClock(t *testing.T) func(time.Duration) {
	t.Helper()
	prev := skydiveNowFn
	t.Cleanup(func() { skydiveNowFn = prev })
	var mu sync.Mutex
	now := time.Now()
	skydiveNowFn = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
}

func skydiveDiagEntriesByPhase(phase string) []skydiveDiagEntry {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	var out []skydiveDiagEntry
	for _, e := range skydiveRT.diagRing {
		if e.Phase == phase {
			out = append(out, e)
		}
	}
	return out
}

func TestSkydiveOutcomeMappingExhaustive(t *testing.T) {
	want := map[string]string{
		skydiveReasonDone:           "completed",
		skydiveReasonEscalated:      "handed_back",
		skydiveReasonStepsExhausted: "max_steps",
		skydiveReasonStaleObserve:   "superseded",
		skydiveReasonPartialBudget:  "superseded",
		skydiveReasonNoVoice:        "superseded",
		skydiveReasonDisarmed:       "cancelled",
		skydiveReasonStopped:        "cancelled",
		skydiveReasonLeaseLost:      "blocked",
		skydiveReasonSecurityWindow: "blocked",
		skydiveReasonWhitelist:      "blocked",
		skydiveReasonDestructive:    "blocked",
		skydiveReasonTakeover:       "blocked",
		skydiveReasonWindowChanged:         "blocked",
		skydiveReasonWindowGeometryChanged: "blocked",
		skydiveReasonPointerMoved:          "blocked",
		skydiveReasonUIPIBlocked:    "blocked",
		skydiveReasonScrollBlocked:  "blocked",
		skydiveReasonProtectedFrame: "blocked",
		skydiveReasonMicFailed:      "error",
		skydiveReasonWindowHung:     "error",
		skydiveReasonBackoff:        "error",
		skydiveReasonChatBusy:       "error",
		skydiveReasonInputDenied:    "error",
		skydiveReasonRepeatFailed:   "error",
		skydiveReasonConfirmPending: "error",
		skydiveReasonNoEffect:       "error",
		skydiveReasonObserveTimeout: "error",
		skydiveReasonObserveBusy:    "error",
		skydiveReasonPaused:         "paused",
	}
	if len(want) != 30 {
		t.Fatalf("mapping table has %d reasons, want 30 (every skydiveReason* constant)", len(want))
	}
	for reason, outcome := range want {
		if got := skydiveOutcomeForReason(reason); got != outcome {
			t.Errorf("reason %q: outcome=%q, want %q", reason, got, outcome)
		}
	}
	if got := skydiveOutcomeForReason("not_a_reason"); got != "other" {
		t.Errorf("unknown reason: outcome=%q, want other", got)
	}
}

// TestSkydiveOutcomeCoversEveryReasonConstant scans the reason constants
// out of skydive.go itself, so adding a new skydiveReason* without a
// mapping in skydiveOutcomeForReason fails here instead of silently
// falling through to "other".
func TestSkydiveOutcomeCoversEveryReasonConstant(t *testing.T) {
	raw, err := os.ReadFile("skydive.go")
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`skydiveReason\w+\s*=\s*"([^"]+)"`).FindAllStringSubmatch(string(raw), -1)
	if len(matches) != 30 {
		t.Fatalf("found %d skydiveReason* constants in skydive.go, want 30", len(matches))
	}
	for _, m := range matches {
		if got := skydiveOutcomeForReason(m[1]); got == "other" {
			t.Errorf("reason constant %q has no outcome mapping", m[1])
		}
	}
}

func TestSkydiveDispatchMsBackfilled(t *testing.T) {
	skydiveV6Arm(t)
	advance := skydiveDiagFakeClock(t)
	skydiveToolDispatch = func(skydiveToolCall) string { advance(10 * time.Millisecond); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	commits := skydiveDiagEntriesByPhase("commit")
	if len(commits) == 0 || commits[len(commits)-1].DispatchMs < 10 {
		t.Fatalf("last commit entry=%+v, want DispatchMs >= 10", commits)
	}
}

func TestSkydiveDiagnosticsExposesTimingFields(t *testing.T) {
	skydiveV6Arm(t)
	advance := skydiveDiagFakeClock(t)
	skydiveToolDispatch = func(skydiveToolCall) string { advance(10 * time.Millisecond); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	diag := (&App{}).SkydiveDiagnostics()
	entries, _ := diag["entries"].([]map[string]any)
	found := false
	for _, e := range entries {
		if e["phase"] == "commit" {
			if ms, _ := e["dispatch_ms"].(int64); ms >= 10 {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("no commit entry with dispatch_ms >= 10 in Diagnostics: %v", entries)
	}
	if _, ok := diag["last_outcome"]; !ok {
		t.Fatal("Diagnostics missing last_outcome key")
	}
	skydiveDiagRecord(skydiveDiagEntry{Phase: "watch_cleanup", WatchItemsBefore: 2, WatchItemsAfter: 1})
	cleanup := (&App{}).SkydiveDiagnostics()
	cleanupEntries, _ := cleanup["entries"].([]map[string]any)
	foundCleanup := false
	for _, e := range cleanupEntries {
		if e["phase"] == "watch_cleanup" && e["watch_items_before"] == 2 && e["watch_items_after"] == 1 {
			foundCleanup = true
		}
	}
	if !foundCleanup {
		t.Fatalf("no watch_cleanup entry with watch_items_before=2/after=1 in Diagnostics: %v", cleanupEntries)
	}
}

func TestSkydiveDispatchMsClearedBetweenCommits(t *testing.T) {
	skydiveV6Arm(t)
	advance := skydiveDiagFakeClock(t)
	calls := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		calls++
		if calls == 1 {
			advance(10 * time.Millisecond)
		}
		return "clicked"
	}
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("first commit refused")
	}
	// A fresh beat: the first commit bumped observeGen, so reusing the
	// beat would be refused as stale.
	beat2 := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat2, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}); !ok {
		t.Fatal("second commit refused")
	}
	commits := skydiveDiagEntriesByPhase("commit")
	if len(commits) != 2 {
		t.Fatalf("commit entries=%d, want 2", len(commits))
	}
	if commits[0].DispatchMs < 10 || commits[1].DispatchMs >= 10 {
		t.Fatalf("dispatch ms=%d,%d, want first >=10 and second cleared (<10)", commits[0].DispatchMs, commits[1].DispatchMs)
	}
}

func TestSkydiveDiagTimingOffSkipsBackfill(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DIAG_TIMING", "off")
	skydiveV6Arm(t)
	advance := skydiveDiagFakeClock(t)
	skydiveToolDispatch = func(skydiveToolCall) string { advance(10 * time.Millisecond); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	commits := skydiveDiagEntriesByPhase("commit")
	if len(commits) == 0 || commits[len(commits)-1].DispatchMs != 0 {
		t.Fatalf("timing off: last commit=%+v, want DispatchMs 0", commits)
	}
}

func TestSkydiveFreshFrameEntryOK(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 130)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	frames := skydiveDiagEntriesByPhase("fresh_frame")
	if len(frames) == 0 || !frames[len(frames)-1].ResultOK {
		t.Fatalf("fresh_frame entries=%+v, want last ResultOK", frames)
	}
}

func TestSkydiveFreshFrameEntryOverBudget(t *testing.T) {
	skydiveEffectTestHarness(t)
	// Advance the clock 200ms on every read, past the per-frame budget,
	// so the after-capture misses (same technique as the over-budget
	// effect test).
	prevNow := skydiveNowFn
	t.Cleanup(func() { skydiveNowFn = prevNow })
	var mu sync.Mutex
	now := time.Now()
	skydiveNowFn = func() time.Time { mu.Lock(); defer mu.Unlock(); now = now.Add(200 * time.Millisecond); return now }
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	frames := skydiveDiagEntriesByPhase("fresh_frame")
	if len(frames) == 0 {
		t.Fatal("no fresh_frame entry")
	}
	last := frames[len(frames)-1]
	if last.ResultOK || last.ConfirmMs < 200 {
		t.Fatalf("fresh_frame over budget: %+v, want ResultOK=false ConfirmMs>=200", last)
	}
}

func TestSkydiveDiagTimingOffSkipsFreshFrame(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DIAG_TIMING", "off")
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 130)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	if frames := skydiveDiagEntriesByPhase("fresh_frame"); len(frames) != 0 {
		t.Fatalf("fresh_frame entries=%+v, want none when timing is off", frames)
	}
}

func TestSkydiveDiagnosticsExposesConfirmMs(t *testing.T) {
	// Advance the clock 30ms on every read so the after-capture takes a
	// measurable ConfirmMs (same technique as the over-budget test).
	setFrames := skydiveEffectTestHarness(t)
	// Installed after the harness: withSkydiveArmHooks replaces
	// skydiveNowFn with its own frozen clock.
	prevNow := skydiveNowFn
	t.Cleanup(func() { skydiveNowFn = prevNow })
	var mu sync.Mutex
	now := time.Now()
	skydiveNowFn = func() time.Time { mu.Lock(); defer mu.Unlock(); now = now.Add(30 * time.Millisecond); return now }
	setFrames(100, 130)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit refused")
	}
	entries, _ := (&App{}).SkydiveDiagnostics()["entries"].([]map[string]any)
	found := false
	for _, e := range entries {
		if e["phase"] == "fresh_frame" {
			if ms, _ := e["confirm_ms"].(int64); ms > 0 {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("no fresh_frame entry with confirm_ms > 0 in Diagnostics: %v", entries)
	}
}

func TestSkydiveDisarmRecordsSessionEnd(t *testing.T) {
	app := skydiveV6Arm(t)
	if _, err := skydiveDisarmWithReason(app, skydiveReasonDone); err != nil {
		t.Fatalf("disarm: %v", err)
	}
	diag := (&App{}).SkydiveDiagnostics()
	if diag["last_outcome"] != "completed" {
		t.Fatalf("last_outcome=%v, want completed", diag["last_outcome"])
	}
	ends := skydiveDiagEntriesByPhase("session_end")
	if len(ends) == 0 || ends[len(ends)-1].Reason != skydiveReasonDone || ends[len(ends)-1].Outcome != "completed" {
		t.Fatalf("session_end entries=%+v, want last done/completed", ends)
	}
}
