package guiapp

import "sync"

// skydiveCaptureExclusion is the single place that hides the on-screen
// overlays (the click circle and the work card) around a capture and brings
// them back afterwards.
//
// The two overlays used to be hidden by independent hide/show pairs: the
// diff loop (skydiveReadForeground) and the PNG capture
// (captureComputerUseScreen). The circle hide is a no-op when already
// hidden but the show resurrects the circle whenever it was placed, so two
// interleaved hide->capture->show sequences could show the circle in the
// middle of another capture and paint its pixels into a frame. The work
// card has the same shape (a queued restore can resurrect a card
// mid-capture).
//
// The exclusion is therefore reference counted: only the outermost Enter
// hides and only the outermost Leave (when the depth returns to zero)
// restores. That alone keeps the invariant: the overlays stay hidden for
// the whole union of nested or concurrent captures, and no capture ever
// runs while another capture's restore is in flight. The circle rectangle
// is snapshotted at the outermost Enter, before the hide, so masks built
// for a frame always use the position the circle actually occupied.
var skydiveCaptureExclusion = struct {
	mu       sync.Mutex
	depth    int
	circle   skydiveRect
	circleOK bool
}{}

// skydiveCaptureExclusionEnter hides the overlays on the outermost entry
// and returns the circle snapshot taken before the hide. Nested entries
// (the PNG fallback inside skydiveCaptureFrame) only bump the depth.
func skydiveCaptureExclusionEnter() (circle skydiveRect, circleOK bool) {
	skydiveCaptureExclusion.mu.Lock()
	defer skydiveCaptureExclusion.mu.Unlock()
	if skydiveCaptureExclusion.depth == 0 {
		if x, y, w, h, ok := skydiveCircleScreenRect(); ok {
			skydiveCaptureExclusion.circle = skydiveRect{X: x, Y: y, W: w, H: h}
			skydiveCaptureExclusion.circleOK = true
		} else {
			skydiveCaptureExclusion.circle = skydiveRect{}
			skydiveCaptureExclusion.circleOK = false
		}
		if skydiveHideCircle != nil {
			skydiveHideCircle()
		}
		skydiveHideWorkCardForScreenWork()
	}
	skydiveCaptureExclusion.depth++
	return skydiveCaptureExclusion.circle, skydiveCaptureExclusion.circleOK
}

// skydiveCaptureExclusionLeave restores the overlays only when the last
// nested or concurrent capture has left. An unbalanced Leave is a no-op.
func skydiveCaptureExclusionLeave() {
	skydiveCaptureExclusion.mu.Lock()
	defer skydiveCaptureExclusion.mu.Unlock()
	if skydiveCaptureExclusion.depth <= 0 {
		return
	}
	skydiveCaptureExclusion.depth--
	if skydiveCaptureExclusion.depth > 0 {
		return
	}
	if skydiveShowCircle != nil {
		skydiveShowCircle()
	}
	skydiveRestoreWorkCardAfterScreenWork()
}
