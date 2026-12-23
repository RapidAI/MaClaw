package guiapp

import (
	"sync/atomic"
	"testing"
	"time"
)

// A1 — human takeover guard.
//
// The guard must refuse an action while the operator is working on the
// machine, and it must not refuse Skydive's own input. Both halves are
// checked here, together with the disposition rules: a hard takeover pauses
// softly and only escalates to a disarm after several takeovers in a row.

// skydiveTakeoverTestEnable turns the guard on for one test. The guard is
// inert inside unit tests by default, because it reads the real key state
// and a key that happens to be held would block every unrelated test.
func skydiveTakeoverTestEnable(t *testing.T) {
	t.Helper()
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER", "force")
}

// skydiveTakeoverTestProbe installs a probe and restores it afterwards.
func skydiveTakeoverTestProbe(t *testing.T, probe func() (bool, bool, int, int, bool)) {
	t.Helper()
	prev := skydiveHumanInputProbe
	skydiveHumanInputProbe = probe
	t.Cleanup(func() { skydiveHumanInputProbe = prev })
}

func skydiveTakeoverTestRaw(t *testing.T, codes []int, button bool, x, y int) {
	t.Helper()
	prevCodes := skydiveRawHeldKeyCodes
	prevButton := skydiveRawMouseButton
	prevPointer := skydiveRawPointer
	skydiveRawHeldKeyCodes = func() ([]int, bool) { return codes, true }
	skydiveRawMouseButton = func() (bool, bool) { return button, true }
	skydiveRawPointer = func() (int, int, bool) { return x, y, true }
	t.Cleanup(func() {
		skydiveRawHeldKeyCodes = prevCodes
		skydiveRawMouseButton = prevButton
		skydiveRawPointer = prevPointer
	})
}

func skydiveTakeoverDiagEntries(t *testing.T, app *App) []map[string]any {
	t.Helper()
	raw := app.SkydiveDiagnostics()
	list, _ := raw["entries"].([]map[string]any)
	return list
}

func skydiveTakeoverHasEntry(t *testing.T, app *App, phase, reason string) map[string]any {
	t.Helper()
	// Return the LATEST matching entry: a streak test writes several
	// control/takeover entries and the disposition it asserts is the last one.
	var found map[string]any
	for _, e := range skydiveTakeoverDiagEntries(t, app) {
		if e["phase"] == phase && e["reason"] == reason {
			found = e
		}
	}
	return found
}

func TestSkydiveTakeoverBlocksActionWhileAKeyIsHeld(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return true, false, 100, 100, true
	})

	beat := skydiveTestBeat(t, skydiveSourceWake)
	out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	if ok || out != "" {
		t.Fatalf("takeover action committed: out=%q ok=%v", out, ok)
	}
	if dispatched.Load() != 0 {
		t.Fatalf("takeover action dispatched %d times", dispatched.Load())
	}
	// A hard takeover pauses softly: the session stays armed and the
	// microphone keeps listening.
	armed, _ := skydiveRuntimeSnapshot()
	if !armed {
		t.Fatal("hard takeover disarmed the session on the first hit")
	}
	skydiveRT.mu.Lock()
	pausedUntil := skydiveRT.pausedUntil
	skydiveRT.mu.Unlock()
	if pausedUntil.IsZero() {
		t.Fatal("hard takeover did not set the soft pause")
	}
	entry := skydiveTakeoverHasEntry(t, app, "control", skydiveReasonTakeover)
	if entry == nil {
		t.Fatalf("no control/takeover diagnostic entry: %v", skydiveTakeoverDiagEntries(t, app))
	}
	if entry["disposition"] != skydiveDispositionPause {
		t.Fatalf("disposition=%v want %q", entry["disposition"], skydiveDispositionPause)
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonTakeover {
		t.Fatalf("status reason=%v want %q", reason, skydiveReasonTakeover)
	}
}

func TestSkydiveTakeoverIgnoresSkydiveOwnInjectedKeys(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	// The key code 65 ("A") is held down by the operator.
	skydiveTakeoverTestRaw(t, []int{65}, false, 10, 10)

	// Without the exclusion the held key blocks the action.
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); ok {
		t.Fatal("held key did not block the action")
	}
	if dispatched.Load() != 0 {
		t.Fatalf("dispatched %d times under a held key", dispatched.Load())
	}
	// The hard takeover soft-paused the session; lift the pause so the
	// second attempt reaches the guard again.
	skydiveRT.mu.Lock()
	skydiveRT.pausedUntil = time.Time{}
	skydiveRT.mu.Unlock()

	// The same key code, registered as Skydive's own injection, is ignored:
	// SendInput updates the asynchronous key state, so without the
	// exclusion Skydive would abort itself after every input.
	skydiveRegisterInjectedKeys([]int{65})
	defer skydiveReleaseInjectedKeys([]int{65})
	beat2 := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat2, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}); !ok {
		t.Fatal("own injected key blocked the action")
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched %d times want 1", dispatched.Load())
	}
}

func TestSkydiveTakeoverPointerDisplacement(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	pointer := struct {
		x, y int
	}{x: 500, y: 500}
	skydiveTakeoverTestRaw(t, nil, false, pointer.x, pointer.y)
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return false, false, pointer.x, pointer.y, true
	})

	// The first probe only records the anchor.
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("first action refused; the anchor must only be recorded")
	}
	// A small move stays inside the threshold.
	pointer.x += skydiveTakeoverDefaultMovePx - 1
	beat2 := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat2, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}); !ok {
		t.Fatal("small pointer move refused")
	}
	// A real move is a takeover: the action is refused, the session stays
	// armed.
	pointer.x += skydiveTakeoverDefaultMovePx * 4
	beat3 := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat3, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e3"}}); ok {
		t.Fatal("pointer takeover did not refuse the action")
	}
	if armed, _ := skydiveRuntimeSnapshot(); !armed {
		t.Fatal("pointer takeover disarmed the session")
	}
	entry := skydiveTakeoverHasEntry(t, app, "control", skydiveReasonPointerMoved)
	if entry == nil {
		t.Fatal("no control/pointer_moved diagnostic entry")
	}
	if entry["disposition"] != skydiveDispositionReject {
		t.Fatalf("disposition=%v want %q", entry["disposition"], skydiveDispositionReject)
	}
}

func TestSkydiveTakeoverUnknownProbeNeverBlocks(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return false, false, 0, 0, false
	})
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("unknown probe blocked the action")
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched %d times want 1", dispatched.Load())
	}
}

func TestSkydiveTakeoverEscalatesToDisarmOnlyAfterAStreak(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MAX", "3")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	held := atomic.Bool{}
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return held.Load(), false, 0, 0, true
	})

	// Two takeovers in a row pause softly.
	for i := 0; i < 2; i++ {
		held.Store(true)
		beat := skydiveTestBeat(t, skydiveSourceWake)
		if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); ok {
			t.Fatalf("takeover %d committed", i)
		}
		// The pause blocks the next attempt until it expires, so the
		// streak is measured with the pause lifted.
		skydiveRT.mu.Lock()
		skydiveRT.pausedUntil = time.Time{}
		skydiveRT.mu.Unlock()
	}
	if armed, _ := skydiveRuntimeSnapshot(); !armed {
		t.Fatal("the session disarmed before the streak limit")
	}
	// The third takeover escalates to a disarm.
	held.Store(true)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); ok {
		t.Fatal("the third takeover committed")
	}
	if armed, _ := skydiveRuntimeSnapshot(); armed {
		t.Fatal("the third takeover did not escalate to a disarm")
	}
	entry := skydiveTakeoverHasEntry(t, app, "control", skydiveReasonTakeover)
	if entry == nil {
		t.Fatal("no control/takeover diagnostic entry")
	}
	if entry["disposition"] != skydiveDispositionDisarm {
		t.Fatalf("disposition=%v want %q", entry["disposition"], skydiveDispositionDisarm)
	}
}

func TestSkydiveTakeoverSoftPauseKeepsTheUtterance(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return true, false, 0, 0, true
	})
	skydiveRT.mu.Lock()
	skydiveRT.utterance = "把这一页翻过去"
	skydiveRT.utteranceAt = skydiveNowFn()
	skydiveRT.mu.Unlock()

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"keys": "pagedown"}}); ok {
		t.Fatal("takeover action committed")
	}
	skydiveRT.mu.Lock()
	utterance := skydiveRT.utterance
	skydiveRT.mu.Unlock()
	if utterance != "把这一页翻过去" {
		t.Fatalf("takeover cleared the in-flight utterance: %q", utterance)
	}
}

func TestSkydiveTakeoverDecisionRunsOutsideTheRuntimeLock(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveTakeoverTestEnable(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	// The probe takes skydiveRT.mu. If the commit gate judged the takeover
	// while holding that mutex, the probe would deadlock the session.
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		skydiveRT.mu.Lock()
		skydiveRT.mu.Unlock()
		return false, false, 0, 0, true
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		beat := skydiveTestBeat(t, skydiveSourceWake)
		skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the takeover decision deadlocked against skydiveRT.mu")
	}
}

func TestSkydiveTakeoverRollbackSwitch(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER", "off")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveTakeoverTestProbe(t, func() (bool, bool, int, int, bool) {
		return true, true, 0, 0, true
	})
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("the rollback switch did not restore the old behaviour")
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched %d times want 1", dispatched.Load())
	}
}

func TestSkydiveTakeoverInjectedKeyCodesForActions(t *testing.T) {
	cases := []struct {
		call skydiveToolCall
		want []int
	}{
		{skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"keys": "ctrl+c"}}, []int{0x11, 0x43}},
		{skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"keys": "f5"}}, []int{0x74}},
		{skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"keys": "f12"}}, []int{0x7B}},
		{skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"button": "right"}}, []int{skydiveVKRBUTTON}},
		{skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{}}, []int{skydiveVKLBUTTON}},
		{skydiveToolCall{Tool: "computer_select", Args: map[string]interface{}{"ref": "e1"}}, []int{skydiveVKLBUTTON}},
		{skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "hello"}}, nil},
		{skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}}, []int{skydiveVKCONTROL, skydiveVKV}},
	}
	for _, tc := range cases {
		got := skydiveInjectedKeyCodesFor(tc.call)
		if len(got) != len(tc.want) {
			t.Fatalf("%v: got %v want %v", tc.call.Tool, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%v: got %v want %v", tc.call.Tool, got, tc.want)
			}
		}
	}
	if !skydiveTakeoverMovesPointer("computer_scroll") || !skydiveTakeoverMovesPointer("computer_select") {
		t.Fatal("computer_scroll and computer_select must re-anchor the pointer")
	}
	skydiveRegisterInjectedKeys([]int{skydiveVKCONTROL})
	defer skydiveReleaseInjectedKeys([]int{skydiveVKCONTROL})
	if !skydiveKeyIsInjected(0xA2) || !skydiveKeyIsInjected(0xA3) {
		t.Fatal("injected VK_CONTROL must cover VK_LCONTROL/VK_RCONTROL")
	}
}

func TestSkydiveTakeoverEnvironmentIsNotLeaked(t *testing.T) {
	// The guard reads its switches from the environment; a missing or
	// broken value must fall back to the defaults instead of disabling
	// the guard.
	// In tests the guard is inert unless a test opts in with "force" (the
	// real key state must not block unrelated tests), so the default-on
	// production path is exercised through an explicit "on".
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER", "on")
	if !skydiveTakeoverEnabled() {
		t.Fatal("the guard is off for an explicit on")
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER", "force")
	if !skydiveTakeoverEnabled() {
		t.Fatal("the guard is off for force")
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER", "off")
	if skydiveTakeoverEnabled() {
		t.Fatal("the rollback switch did not turn the guard off")
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MOVE", "not-a-number")
	if got := skydiveTakeoverMovePx(); got != skydiveTakeoverDefaultMovePx {
		t.Fatalf("move threshold=%d want %d", got, skydiveTakeoverDefaultMovePx)
	}
}
