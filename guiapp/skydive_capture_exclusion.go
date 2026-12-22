package guiapp

import "sync"

// skydiveCaptureExclusion hides the transient on-screen indicators (the click
// circle, the pointer label and the paint canvas) around a CAPTUREBLT capture.
// The work card is NEVER hidden here: hiding and restoring it on model/effect
// captures made it blink repeatedly. While the card is up, full-size model
// captures first try non-CAPTUREBLT GDI (which excludes layered windows without
// hiding them) and only fall back to this scope with an image-space card mask.
//
// Thumbnail scope (skydiveCaptureExclusionEnterThumbnail) hides nothing because
// its non-CAPTUREBLT BitBlt already excludes WS_EX_LAYERED windows; it snapshots
// the click circle rect for the diff mask. Full scope hides the circle, pointer
// label and paint canvas once and restores them only at the outermost Leave.
var skydiveCaptureExclusion = struct {
	mu         sync.Mutex
	depth      int
	circleHeld bool
	labelHeld  bool
	canvasHeld bool
	circle     skydiveRect
	circleOK   bool
}{}

// skydiveCaptureExclusionEnter enters the FULL capture scope for the transient
// overlays and returns the circle snapshot. Nested entries only bump the depth.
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
	if e.labelHeld {
		e.labelHeld = false
		skydiveResumePointerLabel()
	}
	if e.canvasHeld {
		e.canvasHeld = false
		skydiveResumePaintCanvas()
	}
}
