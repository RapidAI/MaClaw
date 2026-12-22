package guiapp

import (
	"sync/atomic"
	"testing"
)

func skydiveCaptureExclusionTestSeams(t *testing.T) (hides, shows *atomic.Int32) {
	t.Helper()
	prevHide, prevShow := skydiveHideCircle, skydiveShowCircle
	t.Cleanup(func() {
		skydiveHideCircle, skydiveShowCircle = prevHide, prevShow
		skydiveWorkSetShown(false)
	})
	hides, shows = &atomic.Int32{}, &atomic.Int32{}
	skydiveHideCircle = func() { hides.Add(1) }
	skydiveShowCircle = func() { shows.Add(1) }
	skydiveWorkSetShown(true)
	return hides, shows
}

func TestSkydiveCaptureExclusionNestedHidesCircleOnce(t *testing.T) {
	hides, shows := skydiveCaptureExclusionTestSeams(t)
	_, _ = skydiveCaptureExclusionEnter()
	_, _ = skydiveCaptureExclusionEnter()
	if hides.Load() != 1 {
		t.Fatalf("nested enter hid %d circles, want 1", hides.Load())
	}
	if !skydiveWorkCardNativeShown.Load() {
		t.Fatal("full capture scope hid the work card")
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 0 {
		t.Fatalf("inner leave restored circle (%d)", shows.Load())
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 1 {
		t.Fatalf("outer leave restored %d circles, want 1", shows.Load())
	}
	if !skydiveWorkCardNativeShown.Load() {
		t.Fatal("full capture leave touched work card visibility")
	}
}

func TestSkydiveCaptureExclusionConcurrentCapturesStayHidden(t *testing.T) {
	hides, shows := skydiveCaptureExclusionTestSeams(t)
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
	hides, shows := skydiveCaptureExclusionTestSeams(t)
	skydiveCaptureExclusionLeave()
	if hides.Load() != 0 || shows.Load() != 0 {
		t.Fatalf("unbalanced leave touched overlays")
	}
}

func TestSkydiveReadForegroundKeepsWorkCardVisibleForThumbnail(t *testing.T) {
	hides, shows := skydiveCaptureExclusionTestSeams(t)
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() { skydiveCaptureFrame = prevCapture })
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if hides.Load() != 0 || !skydiveWorkCardNativeShown.Load() {
			t.Error("fast thumbnail capture touched an overlay")
		}
		return skydiveFrame{pixels: []byte{1, 2, 3}}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil || len(frame.pixels) != 3 {
		t.Fatal(err)
	}
	if hides.Load() != 0 || shows.Load() != 0 || !skydiveWorkCardNativeShown.Load() {
		t.Fatalf("thumbnail read touched overlays: hide/show=%d/%d cardShown=%v",
			hides.Load(), shows.Load(), skydiveWorkCardNativeShown.Load())
	}
}

func TestSkydiveCaptureExclusionFullScopeNeverHidesWorkCard(t *testing.T) {
	hides, shows := skydiveCaptureExclusionTestSeams(t)
	_, _ = skydiveCaptureExclusionEnterThumbnail()
	_, _ = skydiveCaptureExclusionEnter()
	if hides.Load() != 1 || !skydiveWorkCardNativeShown.Load() {
		t.Fatalf("full enter inside thumbnail: circleHides=%d cardShown=%v", hides.Load(), skydiveWorkCardNativeShown.Load())
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 0 {
		t.Fatal("inner leave restored circle while thumbnail capture still inside")
	}
	if !skydiveWorkCardNativeShown.Load() {
		t.Fatal("card visibility changed mid-capture")
	}
	skydiveCaptureExclusionLeave()
	if shows.Load() != 1 {
		t.Fatalf("outer leave restored %d circles, want 1", shows.Load())
	}
}
