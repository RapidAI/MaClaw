package guiapp

import (
	"log"
	"math/bits"
	"os"
	"strconv"
	"strings"
	"time"
)

// A2 — action effect check. A successful tool result only says the handler
// ran; it says nothing about the screen. After a foreground-moving action
// Skydive captures a frame on each side of the dispatch, compares them on
// the 64x36 luminance grid with both frames' masks, and records whether the
// screen visibly changed. An unchanged action is marked so the next
// identical signature is refused with a reason instead of looping, and two
// unchanged model actions in a row disarm. The mark lives until the next
// model observation (observeRound), never until the next commit: a
// successful commit bumps observeGen itself, so binding the mark to
// observeGen would erase it before the next beat could see it.
const (
	skydiveEffectDefaultThreshold    = 2.0
	skydiveEffectDefaultROIThreshold = 3.5
	skydiveEffectROIHalfW            = 4
	skydiveEffectROIHalfH            = 3
	skydiveEffectFrameBudget         = 150 * time.Millisecond
	skydiveEffectTotalBudget         = 300 * time.Millisecond
	skydiveEffectDisarmStreak        = 2
	// S1: distributed-change floor for computer_scroll (64x36 grid) and
	// directional cooldown when a scroll hits a boundary on an unchanged frame.
	skydiveScrollMinChangedCols = 8
	skydiveScrollMinChangedRows = 6
	skydiveScrollBlockTTL       = 4 * time.Second
	// S4a: max luminance threshold for detecting an all-black protected surface.
	skydiveProtectedBlackMaxLuma = 2
)

func skydiveScrollGuardEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SCROLL_GUARD"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

const (
	skydiveEffectChanged   = "changed"
	skydiveEffectUnchanged = "unchanged"
	skydiveEffectUnknown   = "unknown"
)

func skydiveEffectEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_EFFECT"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func skydiveEffectThreshold() float64 {
	raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_EFFECT_THRESHOLD"))
	if raw == "" {
		return skydiveEffectDefaultThreshold
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return skydiveEffectDefaultThreshold
	}
	return v
}

// skydiveGridMeanAbsDiff is the mean absolute luminance difference over
// the grid cells neither mask excludes. The signature mirrors
// skydiveDiffTally: each frame carries its own mask because the mask
// depends on that frame's crop geometry, and a cell excluded by either
// mask does not participate.
func skydiveGridMeanAbsDiff(prev, next, prevMask, nextMask []byte) float64 {
	if len(prev) == 0 || len(next) == 0 || len(prev) != len(next) {
		return 0
	}
	var sum float64
	var counted int
	for i := range prev {
		if skydiveMaskedAt(prevMask, i) || skydiveMaskedAt(nextMask, i) {
			continue
		}
		diff := float64(next[i]) - float64(prev[i])
		if diff < 0 {
			diff = -diff
		}
		sum += diff
		counted++
	}
	if counted == 0 {
		return 0
	}
	return sum / float64(counted)
}

func skydiveEffectROIEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_EFFECT_ROI"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func skydiveEffectROIThreshold() float64 {
	raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_EFFECT_ROI_THRESHOLD"))
	if raw == "" {
		return skydiveEffectDefaultROIThreshold
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return skydiveEffectDefaultROIThreshold
	}
	return v
}

// skydiveEffectCapture takes one exclusion-guarded frame for the effect
// check and tags it with the current foreground root handle. The caller
// measures the elapsed time for the hard budget.
func skydiveEffectCapture() (skydiveFrame, error) {
	frame, err := skydiveReadForeground()
	if err == nil {
		frame.foregroundRoot = skydiveForegroundRoot()
	}
	return frame, err
}

// skydiveGridROIMeanAbsDiff computes the mean absolute luminance difference
// over a local sub-grid centered at (gx, gy), skipping cells excluded by
// either mask.
func skydiveGridROIMeanAbsDiff(prev, next, prevMask, nextMask []byte, gx, gy int) (float64, int) {
	if len(prev) != skydiveDiffGridW*skydiveDiffGridH || len(next) != len(prev) {
		return 0, 0
	}
	minX := gx - skydiveEffectROIHalfW
	if minX < 0 {
		minX = 0
	}
	maxX := gx + skydiveEffectROIHalfW
	if maxX >= skydiveDiffGridW {
		maxX = skydiveDiffGridW - 1
	}
	minY := gy - skydiveEffectROIHalfH
	if minY < 0 {
		minY = 0
	}
	maxY := gy + skydiveEffectROIHalfH
	if maxY >= skydiveDiffGridH {
		maxY = skydiveDiffGridH - 1
	}
	var sum float64
	var counted int
	for y := minY; y <= maxY; y++ {
		row := y * skydiveDiffGridW
		for x := minX; x <= maxX; x++ {
			idx := row + x
			if skydiveMaskedAt(prevMask, idx) || skydiveMaskedAt(nextMask, idx) {
				continue
			}
			diff := float64(next[idx]) - float64(prev[idx])
			if diff < 0 {
				diff = -diff
			}
			sum += diff
			counted++
		}
	}
	if counted == 0 {
		return 0, 0
	}
	return sum / float64(counted), counted
}

// skydiveEffectVerdict compares the two frames around a dispatch. Frames
// whose crop geometry differs (OriginX/OriginY/Width/Height) sample
// different screen regions, so no comparison is meaningful; a missing mask
// means the overlay backstop could not be applied. Both yield unknown.
func skydiveEffectVerdict(before, after skydiveFrame) string {
	return skydiveEffectVerdictForCall(before, after, skydiveToolCall{})
}

// skydiveEffectVerdictForCall extends skydiveEffectVerdict with N3a:
// (1) a foreground root switch between equal-sized windows counts as
// changed; (2) when the whole-window mean diff stays below threshold for a
// targeted action, a local ROI around the action point is checked so small
// controls (checkboxes, input carets) in large windows are not misclassified
// as no_visible_effect.
func skydiveEffectVerdictForCall(before, after skydiveFrame, call skydiveToolCall) string {
	if len(before.pixels) == 0 || len(after.pixels) == 0 || before.mask == nil || after.mask == nil {
		return skydiveEffectUnknown
	}
	if before.meta.OriginX != after.meta.OriginX || before.meta.OriginY != after.meta.OriginY ||
		before.meta.Width != after.meta.Width || before.meta.Height != after.meta.Height {
		return skydiveEffectUnknown
	}
	if before.foregroundRoot != 0 && after.foregroundRoot != 0 && before.foregroundRoot != after.foregroundRoot {
		return skydiveEffectChanged
	}
	if skydiveGridMeanAbsDiff(before.pixels, after.pixels, before.mask, after.mask) >= skydiveEffectThreshold() {
		if call.Tool == "computer_scroll" && skydiveScrollGuardEnabled() {
			_, cols, rows := skydiveGridSpread(before.pixels, after.pixels, before.mask, after.mask)
			if cols < skydiveScrollMinChangedCols || rows < skydiveScrollMinChangedRows {
				return skydiveEffectUnchanged
			}
		}
		return skydiveEffectChanged
	}
	if skydiveEffectROIEnabled() && call.Tool != "" && before.meta.Width > 0 && before.meta.Height > 0 {
		if px, py, ok := skydiveCallPoint(call); ok {
			if px >= before.meta.OriginX && px < before.meta.OriginX+before.meta.Width &&
				py >= before.meta.OriginY && py < before.meta.OriginY+before.meta.Height {
				gx := (px - before.meta.OriginX) * skydiveDiffGridW / before.meta.Width
				gy := (py - before.meta.OriginY) * skydiveDiffGridH / before.meta.Height
				if roiMean, counted := skydiveGridROIMeanAbsDiff(before.pixels, after.pixels, before.mask, after.mask, gx, gy); counted > 0 && roiMean >= skydiveEffectROIThreshold() {
					return skydiveEffectChanged
				}
			}
		}
	}
	return skydiveEffectUnchanged
}

// skydiveNoEffectBlocked reports whether sig was already dispatched once
// this observe round and produced no visible change. Local (user-issued)
// actions are exempt: a repeated user scroll at the bottom of a page is a
// legitimate no-op, not a model loop.
func skydiveNoEffectBlocked(sig string, local bool) bool {
	if local || sig == "" || !skydiveEffectEnabled() {
		return false
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	_, marked := skydiveRT.noEffectSigs[sig]
	return marked
}

// skydiveEffectRecord writes the verdict to the diagnostic ring and, for
// model actions only, updates the no-effect bookkeeping. A stale beat
// (disarmed or epoch moved during dispatch) gets a diagnostic entry only,
// mirroring the accounting recheck in skydiveCommitLocked.
func skydiveEffectRecord(beat *skydiveBeat, call skydiveToolCall, sig, verdict string) {
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:    "effect",
		Tool:     call.Tool,
		Effect:   verdict,
		LocalHit: call.Local,
		ResultOK: true,
		ArgHash:  skydiveArgHash(call.Args),
	})
	skydiveRT.mu.Lock()
	if beat != nil && beat.bound() && (!skydiveRT.armed || beat.epoch != skydiveRT.epoch) {
		skydiveRT.mu.Unlock()
		return
	}
	if verdict == skydiveEffectChanged {
		skydiveRT.noEffectStreak = 0
		skydiveRT.lastNoEffect = false
		skydiveRT.mu.Unlock()
		return
	}
	if verdict != skydiveEffectUnchanged {
		skydiveRT.mu.Unlock()
		return
	}
	if call.Local {
		// Local (user-issued) no-ops are legitimate; only the diagnostic
		// entry above records them, with no streak or mark.
		skydiveRT.mu.Unlock()
		return
	}
	if beat != nil && skydiveCanvasWindow(beat.window) && (call.Tool == "computer_drag" || call.Tool == "computer_click") {
		// Thin 1-3px brush strokes or palette swatch clicks on a high-DPI
		// canvas often fall below the coarse 64x36 diff-grid threshold; do
		// not disarm Skydive mid-drawing on canvas strokes.
		skydiveRT.mu.Unlock()
		return
	}
	if call.Tool == "computer_scroll" && skydiveScrollGuardEnabled() {
		// S1: directional cooldown owns scroll boundary blocking (for both
		// identical and varied delta_y) so it returns skydiveReasonScrollBlocked
		// instead of being shadowed by noEffectSigs, clears automatically when
		// the screen changes, and does not burn noEffectStreak to disarm.
		skydiveRT.lastNoEffect = true
		skydiveRT.mu.Unlock()
		log.Printf("[skydive] effect tool=%s verdict=%s scroll_boundary=true local=%t", call.Tool, verdict, call.Local)
		return
	}
	if skydiveRT.noEffectSigs == nil {
		skydiveRT.noEffectSigs = map[string]int{}
	}
	skydiveRT.noEffectSigs[sig]++
	skydiveRT.noEffectStreak++
	skydiveRT.lastNoEffect = true
	streak := skydiveRT.noEffectStreak
	needRescueWake := false
	rescueApp := skydiveRT.app
	// SC3: on the first unchanged action from a fast beat, arm a single slow
	// rescue step before the second unchanged action disarms the session.
	if streak == 1 && streak < skydiveEffectDisarmStreak &&
		(beat == nil || (beat.source != skydiveSourcePartial && beat.routeMode != skydiveSpeedSlow)) {
		if skydiveArmSlowRescueLocked(skydiveRescueNoEffect) && beat != nil && beat.source == skydiveSourceWake && beat.bound() {
			needRescueWake = true
		}
	}
	skydiveRT.mu.Unlock()
	if needRescueWake {
		skydiveMarkPendingWakeSince(beat.epoch, beat.cancelSeq, rescueApp)
	}
	log.Printf("[skydive] effect tool=%s verdict=%s streak=%d/%d local=%t", call.Tool, verdict, streak, skydiveEffectDisarmStreak, call.Local)
	if streak >= skydiveEffectDisarmStreak {
		skydiveDisarmControl(skydiveReasonNoEffect)
	}
}

// skydiveGridSpread counts changed non-masked cells and distinct changed
// columns/rows across the 64x36 luminance grid. Requiring distributed spread
// for computer_scroll filters out local spinners, videos, or blinking carets.
func skydiveGridSpread(prev, next, prevMask, nextMask []byte) (changed, cols, rows int) {
	if len(prev) != skydiveDiffGridW*skydiveDiffGridH || len(next) != len(prev) {
		return 0, 0, 0
	}
	var colBits, rowBits uint64
	for i := range prev {
		if skydiveMaskedAt(prevMask, i) || skydiveMaskedAt(nextMask, i) {
			continue
		}
		diff := int(next[i]) - int(prev[i])
		if diff < 0 {
			diff = -diff
		}
		if diff < skydiveDiffLumTolerance {
			continue
		}
		changed++
		colBits |= 1 << uint(i%skydiveDiffGridW)
		rowBits |= 1 << uint(i/skydiveDiffGridW)
	}
	return changed, bits.OnesCount64(colBits), bits.OnesCount64(rowBits)
}

// skydiveScrollDirection normalizes a computer_scroll call into one of
// "up", "down", "left", "right" (or "" when no direction can be inferred).
func skydiveScrollDirection(args map[string]interface{}) string {
	if len(args) == 0 {
		return ""
	}
	if raw, ok := args["direction"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "up", "down", "left", "right":
			return strings.ToLower(strings.TrimSpace(raw))
		}
	}
	dx, okX := skydivePointInt(args["delta_x"])
	if !okX {
		dx, _ = skydivePointInt(args["dx"])
	}
	dy, okY := skydivePointInt(args["delta_y"])
	if !okY {
		dy, _ = skydivePointInt(args["dy"])
	}
	if dx == 0 && dy == 0 {
		return ""
	}
	absX := dx
	if absX < 0 {
		absX = -absX
	}
	absY := dy
	if absY < 0 {
		absY = -absY
	}
	if absX > absY {
		if dx > 0 {
			return "right"
		}
		return "left"
	}
	if dy > 0 {
		return "down"
	}
	return "up"
}

// skydiveFrameScrollChanged reports whether two frames show a distributed
// page change (or crop geometry change) that invalidates a scroll boundary.
func skydiveFrameScrollChanged(prev, next skydiveFrame) bool {
	if len(prev.pixels) == 0 || len(next.pixels) == 0 || prev.mask == nil || next.mask == nil {
		return true
	}
	if prev.meta.OriginX != next.meta.OriginX || prev.meta.OriginY != next.meta.OriginY ||
		prev.meta.Width != next.meta.Width || prev.meta.Height != next.meta.Height {
		return true
	}
	if skydiveGridMeanAbsDiff(prev.pixels, next.pixels, prev.mask, next.mask) < skydiveEffectThreshold() {
		return false
	}
	_, cols, rows := skydiveGridSpread(prev.pixels, next.pixels, prev.mask, next.mask)
	return cols >= skydiveScrollMinChangedCols && rows >= skydiveScrollMinChangedRows
}

// skydiveScrollDirectionBlocked checks the S1 directional cooldown against
// the freshly captured pre-dispatch frame. Any screen change, window switch,
// opposite direction, or expiry clears the cooldown and allows dispatch.
func skydiveScrollDirectionBlocked(beat *skydiveBeat, call skydiveToolCall, current skydiveFrame) (string, bool) {
	if !skydiveScrollGuardEnabled() || call.Tool != "computer_scroll" || call.Local {
		return "", false
	}
	dir := skydiveScrollDirection(call.Args)
	if dir == "" {
		return "", false
	}
	curRoot := current.foregroundRoot
	if curRoot == 0 && beat != nil {
		curRoot = beat.foregroundRoot
	}
	now := skydiveNowFn()
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.scrollBlockedDir == "" {
		return "", false
	}
	if !now.Before(skydiveRT.scrollBlockedUntil) ||
		skydiveRT.scrollBlockedDir != dir ||
		(skydiveRT.scrollBlockedRoot != 0 && curRoot != 0 && skydiveRT.scrollBlockedRoot != curRoot) ||
		(len(current.pixels) > 0 && skydiveFrameScrollChanged(skydiveRT.scrollBlockedFrame, current)) {
		skydiveRT.scrollBlockedDir = ""
		skydiveRT.scrollBlockedRoot = 0
		skydiveRT.scrollBlockedFrame = skydiveFrame{}
		skydiveRT.scrollBlockedUntil = time.Time{}
		return "", false
	}
	return dir, true
}

// skydiveRecordScrollBlock updates the S1 directional cooldown after a
// computer_scroll effect verdict. Stale beats are ignored.
func skydiveRecordScrollBlock(beat *skydiveBeat, call skydiveToolCall, verdict string, after skydiveFrame) {
	if !skydiveScrollGuardEnabled() || call.Tool != "computer_scroll" || call.Local {
		return
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if beat != nil && beat.bound() && (!skydiveRT.armed || beat.epoch != skydiveRT.epoch) {
		return
	}
	if verdict == skydiveEffectChanged {
		skydiveRT.scrollBlockedDir = ""
		skydiveRT.scrollBlockedRoot = 0
		skydiveRT.scrollBlockedFrame = skydiveFrame{}
		skydiveRT.scrollBlockedUntil = time.Time{}
		return
	}
	if verdict != skydiveEffectUnchanged {
		return
	}
	dir := skydiveScrollDirection(call.Args)
	if dir == "" {
		return
	}
	root := after.foregroundRoot
	if root == 0 && beat != nil {
		root = beat.foregroundRoot
	}
	skydiveRT.scrollBlockedDir = dir
	skydiveRT.scrollBlockedRoot = root
	skydiveRT.scrollBlockedFrame = after
	skydiveRT.scrollBlockedUntil = skydiveNowFn().Add(skydiveScrollBlockTTL)
}

// skydiveFrameAllBlack reports whether every unmasked cell of a captured
// luminance grid is pitch-black (max luminance <= 2), indicating a DRM or
// protected surface whose BitBlt capture returned black pixels.
func skydiveFrameAllBlack(pixels, mask []byte) bool {
	if len(pixels) == 0 {
		return false
	}
	var counted int
	var maxLuma byte
	for i, px := range pixels {
		if skydiveMaskedAt(mask, i) {
			continue
		}
		counted++
		if px > maxLuma {
			maxLuma = px
			if maxLuma > skydiveProtectedBlackMaxLuma {
				return false
			}
		}
	}
	return counted > 0
}
