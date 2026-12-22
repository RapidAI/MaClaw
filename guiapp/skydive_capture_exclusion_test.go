package guiapp

import (
	"sync/atomic"
	"testing"
)

// skydiveCaptureExclusionTestSeams swaps the hide/show seams and restores
// them on cleanup, returning counters for each call.
func skydiveCaptureExclusionTestSeams(t *testing.T) (hides, shows, workHides, workShows *atomic.Int32) {
	t.Helper()
	prevHide, prevShow := skydiveHideCircle, skydiveShowCircle
	prevWorkHide, prevWorkShow := skydiveHideWorkCard, skydiveShowWorkCard
	t.Cleanup(func() {
		skydiveHideCircle, skydiveShowCircle = prevHide, prevShow
		skydiveHideWorkCard, skydiveShowWorkCard = prevWorkHide, prevWorkShow
		skydiveWorkSetShown(false)
	})
	hides, shows, workHides, workShows = &atomic.Int32{}, &atomic.Int32{}, &atomic.Int32{}, &atomic.Int32{}
	skydiveHideCircle = func() { hides.Add(1) }
	skydiveShowCircle = func() { shows.Add(1) }
	skydiveHideWorkCard = func() { workHides.Add(1) }
	skydiveShowWorkCard = func() { workShows.Add(1) }
	skydiveWorkSetShown(true)
	return hides, shows, workHides, workShows
}

func TestSkydiveCaptureExclusionNestedHidesOnce(t *testing.T) {
	hides, shows, workHides, workShows := skydiveCaptureExclusionTestSeams(t)
	_, _ = skydiveCaptureExclusionEnter()
	_, _ = skydiveCaptureExclusionEnter()
	if hides.Load() != 1 || workHides.Load() != 1 {
		t.Fatalf("nested enter hid %d circles / %d cards, want 1/1", hides.Load(), workHides.Load())
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 0 || workShows.Load() != 0 {
		t.Fatalf("inner leave restored overlays (%d/%d)", shows.Load(), workShows.Load())
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 1 || workShows.Load() != 1 {
		t.Fatalf("outer leave restored %d circles / %d cards, want 1/1", shows.Load(), workShows.Load())
	}
}

func TestSkydiveCaptureExclusionConcurrentCapturesStayHidden(t *testing.T) {
	// Two captures on different goroutines: the overlays hide once and
	// stay hidden until the LAST capture leaves, so neither capture can
	// ever see the circle or the card.
	hides, shows, _, _ := skydiveCaptureExclusionTestSeams(t)
	inside := make(chan struct{}, 2)
	release := make(chan struct{})
	capture := func(done chan struct{}) {
		_, _ = skydiveCaptureExclusionEnter()
		defer skydiveCaptureExclusionLeave()
		inside <- struct{}{}
		<-release
		close(done)
	}
	first, second := make(chan struct{}), make(chan struct{})
	go capture(first)
	go capture(second)
	<-inside
	<-inside
	if hides.Load() != 1 {
		t.Fatalf("hides=%d while two captures are inside, want 1", hides.Load())
	}
	close(release)
	<-first
	<-second
	if shows.Load() != 1 {
		t.Fatalf("shows=%d after both captures, want 1", shows.Load())
	}
}

func TestSkydiveCaptureExclusionExtraLeaveIsSafe(t *testing.T) {
	hides, shows, _, _ := skydiveCaptureExclusionTestSeams(t)
	skydiveCaptureExclusionLeave()
	if hides.Load() != 0 || shows.Load() != 0 {
		t.Fatalf("unbalanced leave hid/shows overlays")
	}
}

func TestSkydiveReadForegroundKeepsWorkCardVisibleForThumbnail(t *testing.T) {
	// The periodic diff capture is a non-CAPTUREBLT GDI BitBlt and never
	// includes the WS_EX_LAYERED circle or work card. The thumbnail scope must
	// leave both overlays untouched: hiding the card around every capture tick
	// made a visible card blink off and on while Skydive listened, and hiding
	// the circle could flash it mid-click.
	hides, shows, workHides, workShows := skydiveCaptureExclusionTestSeams(t)
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() { skydiveCaptureFrame = prevCapture })
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if hides.Load() != 0 || workHides.Load() != 0 {
			t.Error("fast thumbnail capture hid an overlay")
		}
		return skydiveFrame{pixels: []byte{1, 2, 3}}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil || len(frame.pixels) != 3 {
		t.Fatal(err)
	}
	if hides.Load() != 0 || shows.Load() != 0 || workHides.Load() != 0 || workShows.Load() != 0 {
		t.Fatalf("thumbnail read touched overlays: circles hide/show=%d/%d card hide/show=%d/%d, want all 0",
			hides.Load(), shows.Load(), workHides.Load(), workShows.Load())
	}
}

func TestSkydiveCaptureExclusionFullScopeHidesCardInsideThumbnailScope(t *testing.T) {
	hides, shows, workHides, workShows := skydiveCaptureExclusionTestSeams(t)
	// Fast scope first: it hides nothing, so the overlays stay visible.
	_, _ = skydiveCaptureExclusionEnterThumbnail()
	if hides.Load() != 0 || workHides.Load() != 0 {
		t.Fatalf("thumbnail enter hides=%d workHides=%d, want 0/0", hides.Load(), workHides.Load())
	}
	// A PNG fallback (full scope) nested inside the thumbnail scope needs both
	// overlays hidden; neither was hidden yet, so this full scope does it.
	_, _ = skydiveCaptureExclusionEnter()
	if hides.Load() != 1 || workHides.Load() != 1 {
		t.Fatalf("full enter inside thumbnail hides=%d workHides=%d, want 1/1", hides.Load(), workHides.Load())
	}
	// Neither leave restores while another capture is still inside.
	skydiveCaptureExclusionLeave()
	if shows.Load() != 0 || workShows.Load() != 0 {
		t.Fatalf("full leave restored overlays with the thumbnail capture still inside")
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 1 || workShows.Load() != 1 {
		t.Fatalf("outer leave restored %d circles / %d cards, want 1/1", shows.Load(), workShows.Load())
	}
}

func TestSkydiveCaptureExclusionThumbnailInsideFullHidesCardOnce(t *testing.T) {
	_, shows, workHides, workShows := skydiveCaptureExclusionTestSeams(t)
	_, _ = skydiveCaptureExclusionEnter()
	if workHides.Load() != 1 {
		t.Fatalf("full enter workHides=%d, want 1", workHides.Load())
	}
	_, _ = skydiveCaptureExclusionEnterThumbnail()
	if workHides.Load() != 1 || workShows.Load() != 0 {
		t.Fatalf("nested thumbnail changed card state: hides=%d shows=%d", workHides.Load(), workShows.Load())
	}
	skydiveCaptureExclusionLeave() // thumbnail
	if shows.Load() != 0 || workShows.Load() != 0 {
		t.Fatalf("thumbnail leave restored overlays while the full capture was still inside")
	}
	skydiveCaptureExclusionLeave() // full
	if shows.Load() != 1 || workShows.Load() != 1 {
		t.Fatalf("final leave restored %d circles / %d cards, want 1/1", shows.Load(), workShows.Load())
	}
}
