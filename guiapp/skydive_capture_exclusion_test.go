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

func TestSkydiveReadForegroundHidesWorkCardToo(t *testing.T) {
	_, _, workHides, workShows := skydiveCaptureExclusionTestSeams(t)
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() { skydiveCaptureFrame = prevCapture })
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if workHides.Load() == 0 {
			t.Error("work card was visible during capture")
		}
		return skydiveFrame{pixels: []byte{1, 2, 3}}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil || len(frame.pixels) != 3 {
		t.Fatal(err)
	}
	if workHides.Load() != 1 || workShows.Load() != 1 {
		t.Fatalf("work card hides=%d shows=%d, want 1/1", workHides.Load(), workShows.Load())
	}
}
