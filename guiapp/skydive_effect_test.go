package guiapp

import (
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

func skydiveEffectGrid(v byte) []byte {
	out := make([]byte, skydiveDiffGridW*skydiveDiffGridH)
	for i := range out {
		out[i] = v
	}
	return out
}

func skydiveEffectFrame(v byte, originX int) skydiveFrame {
	f := skydiveFrame{pixels: skydiveEffectGrid(v), meta: computeruse.ScreenMeta{OriginX: originX, OriginY: 0, Width: 800, Height: 600}}
	f.mask = skydiveBuildDiffMask(f.meta, skydiveRect{}, false)
	return f
}

func TestSkydiveGridMeanAbsDiff(t *testing.T) {
	a := skydiveEffectGrid(100)
	b := skydiveEffectGrid(110)
	if got := skydiveGridMeanAbsDiff(a, b, nil, nil); got != 10 {
		t.Fatalf("mean abs diff=%v want 10", got)
	}
	if got := skydiveGridMeanAbsDiff(a, a, nil, nil); got != 0 {
		t.Fatalf("identical grids diff=%v want 0", got)
	}
	// A mask excluding every cell leaves nothing to count.
	mask := make([]byte, len(a))
	if got := skydiveGridMeanAbsDiff(a, b, mask, nil); got != 0 {
		t.Fatalf("fully masked diff=%v want 0", got)
	}
	// Half the cells masked in one frame only: only the other half counts.
	half := make([]byte, len(a))
	for i := range half {
		half[i] = 1
	}
	for i := len(half) / 2; i < len(half); i++ {
		half[i] = 0
	}
	if got := skydiveGridMeanAbsDiff(a, b, half, nil); got != 10 {
		t.Fatalf("half-masked diff=%v want 10", got)
	}
}

func TestSkydiveEffectVerdictGeometryMismatchIsUnknown(t *testing.T) {
	before := skydiveEffectFrame(100, 0)
	after := skydiveEffectFrame(200, 40)
	if got := skydiveEffectVerdict(before, after); got != skydiveEffectUnknown {
		t.Fatalf("verdict=%s want unknown for shifted crop", got)
	}
	noMask := skydiveEffectFrame(200, 0)
	noMask.mask = nil
	if got := skydiveEffectVerdict(before, noMask); got != skydiveEffectUnknown {
		t.Fatalf("verdict=%s want unknown for missing mask", got)
	}
}

// skydiveEffectTestHarness arms skydive, installs a fake dispatch and a
// frame sequence, and returns the sequence setter.
func skydiveEffectTestHarness(t *testing.T) func(before, after byte) {
	t.Helper()
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	t.Setenv("MACLAW_SKYDIVE_EFFECT", "on")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	prevDispatch := skydiveToolDispatch
	t.Cleanup(func() { skydiveToolDispatch = prevDispatch })
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() { skydiveCaptureFrame = prevCapture })
	frames := []byte{100, 100}
	idx := 0
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		v := frames[idx%len(frames)]
		idx++
		return skydiveEffectFrame(v, 0), nil
	}
	return func(before, after byte) { frames = []byte{before, after}; idx = 0 }
}

func TestSkydiveEffectChangedAndUnchanged(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 130)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("changed action refused")
	}
	if skydiveNoEffectBlocked(skydiveActionSig(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}), false) {
		t.Fatal("changed action was marked no-effect")
	}
	setFrames(100, 101)
	beat = skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}); !ok {
		t.Fatal("unchanged action refused on first dispatch")
	}
	if !skydiveNoEffectBlocked(skydiveActionSig(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}), false) {
		t.Fatal("unchanged action was not marked")
	}
	if skydiveNoEffectBlocked(skydiveActionSig(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}), true) {
		t.Fatal("local actions must be exempt from the no-effect mark")
	}
	// A new model observation clears the mark.
	skydiveMarkWakeObserved()
	if skydiveNoEffectBlocked(skydiveActionSig(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}), false) {
		t.Fatal("observe round did not clear the no-effect mark")
	}
}

func TestSkydiveEffectUnchangedRepeatIsRefused(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 100)
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, call); !ok {
		t.Fatal("first unchanged dispatch refused")
	}
	// A second dispatch attempt on the SAME observation (no new observe)
	// must be refused by the no-effect mark, before the repeat guard.
	beat2 := *beat
	beat2.actions = 0
	if _, ok, _ := skydiveCommitAction(&beat2, call); ok {
		t.Fatal("second identical unchanged dispatch was not refused")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonNoEffect {
		t.Fatalf("status reason=%v want %q", reason, skydiveReasonNoEffect)
	}
}

func TestSkydiveEffectTwoUnchangedDisarm(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 100)
	for _, ref := range []string{"e1", "e2"} {
		beat := skydiveTestBeat(t, skydiveSourceWake)
		if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": ref}}); !ok {
			t.Fatalf("dispatch %s refused", ref)
		}
	}
	if armed, _ := skydiveRuntimeSnapshot(); armed {
		t.Fatal("two unchanged model actions did not disarm")
	}
}

func TestSkydiveEffectPromptFact(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 100)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("unchanged dispatch refused")
	}
	if prompt := skydiveRecentBeatsPrompt(); !containsRune(prompt, 0x4E0A) || len([]rune(prompt)) > skydiveRecentBeatsPromptRunes {
		t.Fatalf("prompt fact missing or over budget: %q", prompt)
	}
}

// A capture slower than the per-frame budget must yield an unknown
// verdict: no no-effect mark, no disarm. The fake clock advances past
// skydiveEffectFrameBudget on every read, so both captures miss.
func TestSkydiveEffectCaptureOverBudgetIsUnknown(t *testing.T) {
	setFrames := skydiveEffectTestHarness(t)
	setFrames(100, 100) // would be "unchanged" within budget
	beat := skydiveTestBeat(t, skydiveSourceWake)
	prevNow := skydiveNowFn
	t.Cleanup(func() { skydiveNowFn = prevNow })
	var mu sync.Mutex
	now := time.Now()
	skydiveNowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(200 * time.Millisecond)
		return now
	}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}
	if _, ok, _ := skydiveCommitAction(beat, call); !ok {
		t.Fatal("over-budget dispatch refused")
	}
	if skydiveNoEffectBlocked(skydiveActionSig(call), false) {
		t.Fatal("over-budget capture must yield unknown, not an unchanged mark")
	}
	if armed, _ := skydiveRuntimeSnapshot(); !armed {
		t.Fatal("over-budget capture must not disarm")
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

// N3a: a small local change around the clicked point in a large window
// (whole-window mean diff < 0.5) must be detected by the ROI check, while
// an unrelated change far from the click stays unchanged.
func TestSkydiveEffectVerdictForCallROIAndFocus(t *testing.T) {
	before := skydiveEffectFrame(100, 0)
	after := skydiveEffectFrame(100, 0)
	// Mutate a 3x3 patch around grid cell (32, 18), which maps to (400, 300)
	// in the 800x600 window. 9 cells * 80 / 2304 = 0.31 whole-window mean (< 2.0),
	// while the 9x7 ROI mean is 9 * 80 / 63 = 11.4 (>= 3.5).
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			after.pixels[(18+dy)*skydiveDiffGridW+(32+dx)] = 180
		}
	}
	if got := skydiveEffectVerdict(before, after); got != skydiveEffectUnchanged {
		t.Fatalf("whole-window verdict=%s want unchanged for small patch", got)
	}
	nearCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(400), "y": float64(300)}}
	if got := skydiveEffectVerdictForCall(before, after, nearCall); got != skydiveEffectChanged {
		t.Fatalf("ROI near click verdict=%s want changed", got)
	}
	farCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(50), "y": float64(50)}}
	if got := skydiveEffectVerdictForCall(before, after, farCall); got != skydiveEffectUnchanged {
		t.Fatalf("ROI far from patch verdict=%s want unchanged", got)
	}

	// Equal-sized window switch: foregroundRoot change counts as changed.
	samePixels := skydiveEffectFrame(100, 0)
	before.foregroundRoot = 100
	samePixels.foregroundRoot = 200
	if got := skydiveEffectVerdictForCall(before, samePixels, farCall); got != skydiveEffectChanged {
		t.Fatalf("foregroundRoot switch verdict=%s want changed", got)
	}
}
