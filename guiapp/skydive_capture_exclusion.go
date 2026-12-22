package guiapp

import "sync"

// skydiveCaptureExclusion is the single place that hides the on-screen
// overlays (the click circle, the work card, the pointer label and the paint
// canvas) around a capture and brings them back afterwards.
//
// Two capture scopes share it, because the overlays must only be hidden from
// captures that can actually see them:
//
//   - Thumbnail scope (skydiveCaptureExclusionEnterThumbnail): the periodic
//     diff/effect capture uses the GDI thumbnail path (BitBlt without
//     CAPTUREBLT). That operator never includes WS_EX_LAYERED windows — both
//     the click circle and the work card are layered — so the thumbnail
//     scope hides NOTHING. It snapshots the click circle's screen rect (the
//     returned value feeds the diff mask as a backstop) and takes a depth
//     slot so a concurrent full capture keeps its overlays hidden until the
//     last capture leaves. This is what stopped the work card from blinking
//     off and on on every 120–400ms tick, and it also keeps a placed click
//     circle from being hidden/re-shown by a diff tick mid-click.
//   - Full scope (skydiveCaptureExclusionEnter): the PNG/PrintWindow captures
//     use CAPTUREBLT (or PrintWindow) and do include layered windows, so the
//     circle, the work card, the pointer label and the paint canvas are
//     hidden for the capture. Every capture that may photograph layered
//     overlays (the diff loop's PNG fallback and captureComputerUseScreen)
//     enters this scope.
//
// The exclusion is reference counted per capture, and each overlay has its
// own held flag: a full scope nested inside a thumbnail scope hides the
// overlays at that point (the thumbnail scope never did), and only the
// outermost Leave restores them, so no capture ever runs while another
// capture's restore is in flight. A thumbnail-only scope never touches any
// overlay.
//
// The circle hide is a no-op when already hidden but the show resurrects the
// circle whenever it was placed, so two interleaved hide->capture->show
// sequences could show the circle in the middle of another capture and paint
// its pixels into a frame. The work card has the same shape (a queued restore
// can resurrect a card mid-capture). The circle rectangle is snapshotted at
// the outermost Enter, before any hide, so masks built for a frame always use
// the position the circle actually occupied.
var skydiveCaptureExclusion = struct {
	mu         sync.Mutex
	depth      int
	circleHeld bool
	cardHeld   bool
	labelHeld  bool
	canvasHeld bool
	circle     skydiveRect
	circleOK   bool
}{}

// skydiveCaptureExclusionEnter enters the FULL capture scope: hides the click
// circle and the work card (the capture type uses CAPTUREBLT or PrintWindow
// and would otherwise paint their pixels into the frame) and returns the
// circle snapshot. Nested entries only bump the depth.
func skydiveCaptureExclusionEnter() (circle skydiveRect, circleOK bool) {
	return skydiveCaptureExclusionEnterScope(true)
}

// skydiveCaptureExclusionEnterThumbnail enters the THUMBNAIL scope used by
// the fast GDI diff capture: hides nothing (a non-CAPTUREBLT BitBlt excludes
// the WS_EX_LAYERED overlays) and only snapshots the click circle's rect.
func skydiveCaptureExclusionEnterThumbnail() (circle skydiveRect, circleOK bool) {
	return skydiveCaptureExclusionEnterScope(false)
}

func skydiveCaptureExclusionEnterScope(hideOverlays bool) (circle skydiveRect, circleOK bool) {
	e := &skydiveCaptureExclusion
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.depth == 0 {
		if x, y, w, h, ok := skydiveCircleScreenRect(); ok {
			e.circle = skydiveRect{X: x, Y: y, W: w, H: h}
			e.circleOK = true
		} else {
			e.circle = skydiveRect{}
			e.circleOK = false
		}
	}
	e.depth++
	if hideOverlays {
		if !e.circleHeld {
			e.circleHeld = true
			if skydiveHideCircle != nil {
				skydiveHideCircle()
			}
		}
		if !e.cardHeld {
			e.cardHeld = true
			skydiveHideWorkCardForScreenWork()
		}
		// G6: the pointer label and paint canvas are layered too,
		// so a CAPTUREBLT/PrintWindow capture would photograph them.
		if !e.labelHeld {
			e.labelHeld = true
			skydiveSuspendPointerLabel()
		}
		if !e.canvasHeld {
			e.canvasHeld = true
			skydiveSuspendPaintCanvas()
		}
	}
	return e.circle, e.circleOK
}

// skydiveCaptureExclusionLeave restores the overlays only when the last
// nested or concurrent capture has left. An unbalanced Leave is a no-op.
func skydiveCaptureExclusionLeave() {
	e := &skydiveCaptureExclusion
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.depth <= 0 {
		return
	}
	e.depth--
	if e.depth > 0 {
		return
	}
	if e.circleHeld {
		e.circleHeld = false
		if skydiveShowCircle != nil {
			skydiveShowCircle()
		}
	}
	if e.cardHeld {
		e.cardHeld = false
		skydiveRestoreWorkCardAfterScreenWork()
	}
	if e.labelHeld {
		e.labelHeld = false
		skydiveResumePointerLabel()
	}
	if e.canvasHeld {
		e.canvasHeld = false
		skydiveResumePaintCanvas()
	}
}
