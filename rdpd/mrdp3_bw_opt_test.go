package rdpd

import (
	"image"
	"testing"
	"time"
)

func TestTileGridHasherDetectsStaticAndLocalDirtyRect(t *testing.T) {
	const w, h = 640, 480
	pix := make([]byte, w*h*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i] = 30
		pix[i+1] = 40
		pix[i+2] = 50
		pix[i+3] = 255
	}
	var g tileGridHasher
	changed, dirty := g.Update(pix, w, h)
	if !changed || dirty != image.Rect(0, 0, w, h) {
		t.Fatalf("first frame should be full dirty, got changed=%v dirty=%v", changed, dirty)
	}

	// Identical second frame -> static skip.
	changed, dirty = g.Update(pix, w, h)
	if changed || !dirty.Empty() {
		t.Fatalf("identical frame should be unchanged, got changed=%v dirty=%v", changed, dirty)
	}

	// Modify a single sampled pixel inside top-left tile (0,0) -> localized dirty rect.
	pix[0] = 250
	changed, dirty = g.Update(pix, w, h)
	if !changed {
		t.Fatal("expected single tile pixel change to be detected")
	}
	if dirty.Dx() != w/bwGridCols || dirty.Dy() != h/bwGridRows || dirty.Min.X != 0 || dirty.Min.Y != 0 {
		t.Fatalf("expected single top-left tile dirty rect (80x80@0,0), got %v", dirty)
	}
}

func TestMRDP3FramePaceWANvsLAN(t *testing.T) {
	minInt := time.Second / 30 // ~33ms

	// Active input window (<1.5s): ultra-low latency 16ms, never skip static.
	pace, skip := mrdp3FramePace(minInt, true, 90, 200*time.Millisecond)
	if pace != 16*time.Millisecond || skip {
		t.Fatalf("active WAN input expected (16ms, false), got (%v, %v)", pace, skip)
	}

	// Idle over Hub relay: ~7fps (140ms) + skip static.
	pace, skip = mrdp3FramePace(minInt, true, 15, 2*time.Second)
	if pace != bwWANIdlePace || !skip {
		t.Fatalf("idle relay expected (%v, true), got (%v, %v)", bwWANIdlePace, pace, skip)
	}

	// Idle over public WAN (RTT>=30ms): ~7fps (140ms) + skip static.
	pace, skip = mrdp3FramePace(minInt, false, 45, 2*time.Second)
	if pace != bwWANIdlePace || !skip {
		t.Fatalf("idle WAN expected (%v, true), got (%v, %v)", bwWANIdlePace, pace, skip)
	}

	// Idle on fast LAN (RTT<30ms): keep 30fps minInterval, still skip static.
	pace, skip = mrdp3FramePace(minInt, false, 4, 2*time.Second)
	if pace != minInt || !skip {
		t.Fatalf("idle LAN expected (%v, true), got (%v, %v)", minInt, pace, skip)
	}
}

func TestChoosePolishRect(t *testing.T) {
	// 720p -> full frame.
	r := choosePolishRect(1280, 720, image.Rect(10, 10, 100, 100), true, 0.5, 0.5)
	if r != image.Rect(0, 0, 1280, 720) {
		t.Fatalf("720p expected full frame, got %v", r)
	}

	// 1080p with small dirty rect -> exact dirty rect (even-aligned).
	r = choosePolishRect(1920, 1080, image.Rect(101, 201, 401, 401), true, 0.1, 0.1)
	if r.Min.X%2 != 0 || r.Min.Y%2 != 0 || r.Max.X%2 != 0 || r.Max.Y%2 != 0 {
		t.Fatalf("expected even-aligned rect, got %v", r)
	}
	if r.Dx() > bwMaxFocusW || r.Dy() > bwMaxFocusH || r.Empty() {
		t.Fatalf("expected bounded dirty rect, got %v", r)
	}

	// 2K with full-screen dirty rect -> 640x480 focus window around cursor, clamped in bounds.
	r = choosePolishRect(2560, 1440, image.Rect(0, 0, 2560, 1440), true, 0.99, 0.99)
	if r.Dx() != bwMaxFocusW || r.Dy() != bwMaxFocusH || r.Max.X != 2560 || r.Max.Y != 1440 {
		t.Fatalf("expected 640x480 clamped at bottom-right of 2560x1440, got %v", r)
	}
}

func TestScaleDirtyRect(t *testing.T) {
	// 4K tile (0,0,480,360) mapped to 1080p -> (0,0,240,180).
	got := scaleDirtyRect(image.Rect(0, 0, 480, 360), 3840, 2160, 1920, 1080)
	want := image.Rect(0, 0, 240, 180)
	if got != want {
		t.Fatalf("scaleDirtyRect got %v, want %v", got, want)
	}
	// 4K tile mapped to 2K (3:2) -> (0,0,320,240).
	got2K := scaleDirtyRect(image.Rect(0, 0, 480, 360), 3840, 2160, 2560, 1440)
	want2K := image.Rect(0, 0, 320, 240)
	if got2K != want2K {
		t.Fatalf("scaleDirtyRect 2K got %v, want %v", got2K, want2K)
	}
}
