package rdpd

import (
	"image"
	"testing"
	"time"
)

func TestMRDP3ABRBackoffAndRecovery(t *testing.T) {
	abr := newMRDP3ABR(4_000_000)
	t0 := time.Now()
	abr.onSend(1, 100)
	abr.onSend(2, 110)
	abr.onSend(3, 120)
	abr.onSend(4, 130)

	// High inflight + high RTT should reduce bitrate by 25%.
	bps, changed := abr.onAck(1, 100, 260, t0.Add(600*time.Millisecond))
	if !changed || bps != 3_000_000 {
		t.Fatalf("expected ABR backoff to 3000000, got bps=%d changed=%v", bps, changed)
	}

	// Clear inflight and stay healthy (<100ms EWMA RTT) for >2s -> recover +25%.
	_, _ = abr.onAck(4, 130, 145, t0.Add(700*time.Millisecond))
	abr.mu.Lock()
	abr.ewmaRTT = 15
	abr.healthySinc = t0.Add(-3 * time.Second)
	abr.lastAdjust = t0.Add(-2 * time.Second)
	abr.mu.Unlock()
	abr.onSend(5, 200)
	bps, changed = abr.onAck(5, 200, 210, t0.Add(800*time.Millisecond))
	if !changed || bps <= 3_000_000 {
		t.Fatalf("expected ABR recovery above 3000000, got bps=%d changed=%v", bps, changed)
	}
}

func TestMRDP3ABRIgnoresSingleWiFiJitterSpike(t *testing.T) {
	abr := newMRDP3ABR(10_000_000)
	t0 := time.Now()
	// Normal 10ms LAN acks followed by a single 160ms WiFi jitter spike with inflight=0.
	abr.onSend(1, 100)
	_, _ = abr.onAck(1, 100, 110, t0.Add(100*time.Millisecond))
	abr.onSend(2, 200)
	bps, changed := abr.onAck(2, 200, 360, t0.Add(800*time.Millisecond))
	if changed || bps != 10_000_000 {
		t.Fatalf("single WiFi spike with inflight=0 must not drop bitrate, got bps=%d changed=%v", bps, changed)
	}
	// Resolution floor keeps 10M stream >= 2.5M.
	if abr.minBPS != 2_500_000 {
		t.Fatalf("expected 10M ABR floor 2500000, got %d", abr.minBPS)
	}
	// Switching up to 4K (16M) resets curBPS to 16M immediately instead of staying at 10M.
	abr.setCap(16_000_000)
	if got, _, _ := abr.snapshot(); got != 16_000_000 {
		t.Fatalf("expected setCap(16M) to raise curBPS to 16000000, got %d", got)
	}
	// Over public WAN (ewmaRTT>=60ms), ABR floor relaxes to 600kbps to avoid uplink bufferbloat.
	abr.mu.Lock()
	abr.ewmaRTT = 85
	wanFloor := abr.effectiveMinBPSLocked()
	abr.ewmaRTT = 12
	lanFloor := abr.effectiveMinBPSLocked()
	abr.mu.Unlock()
	if wanFloor != 600_000 {
		t.Fatalf("expected WAN floor 600000, got %d", wanFloor)
	}
	if lanFloor != 4_000_000 {
		t.Fatalf("expected LAN 4K floor 4000000, got %d", lanFloor)
	}
}

func TestMRDP3ABREvictsStaleUDPInflight(t *testing.T) {
	abr := newMRDP3ABR(6_000_000)
	abr.onSend(1, 100)
	abr.onSend(2, 120)
	abr.onSend(3, 140)
	abr.onSend(4, 160)
	if _, _, inflight := abr.snapshot(); inflight != 4 {
		t.Fatalf("expected inflight=4, got %d", inflight)
	}
	// Before 500ms age: nothing evicted.
	if evicted := abr.evictStale(400, 500); evicted != 0 {
		t.Fatalf("expected 0 evicted at 400ms, got %d", evicted)
	}
	// After 500ms age: all 4 lost UDP frames evicted -> deadlock broken.
	if evicted := abr.evictStale(700, 500); evicted != 4 {
		t.Fatalf("expected 4 evicted at 700ms, got %d", evicted)
	}
	if _, _, inflight := abr.snapshot(); inflight != 0 {
		t.Fatalf("expected inflight=0 after eviction, got %d", inflight)
	}
}

func TestDownsample3to2RGBA(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 300, 180))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i] = 120
		src.Pix[i+1] = 180
		src.Pix[i+2] = 240
		src.Pix[i+3] = 255
	}
	dst := image.NewRGBA(image.Rect(0, 0, 200, 120))
	scaleRGBAParallel(src, dst)
	for i := 0; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] != 120 || dst.Pix[i+1] != 180 || dst.Pix[i+2] != 240 || dst.Pix[i+3] != 255 {
			t.Fatalf("unexpected pixel at byte %d: (%d,%d,%d,%d)", i, dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3])
		}
	}
}

func TestVKToCodeMapping(t *testing.T) {
	if got := vkToCode('A'); got != "KeyA" {
		t.Fatalf("got %q, want KeyA", got)
	}
	if got := vkToCode('5'); got != "Digit5" {
		t.Fatalf("got %q, want Digit5", got)
	}
	if got := vkToCode(0x0D); got != "Enter" {
		t.Fatalf("got %q, want Enter", got)
	}
	if got := vkToCode(0x74); got != "F5" {
		t.Fatalf("got %q, want F5", got)
	}
}

func TestMaxInflightFor(t *testing.T) {
	if got := maxInflightFor(30, 5); got != 4 {
		t.Fatalf("LAN 30fps/5ms got %d, want floor 4", got)
	}
	if got := maxInflightFor(30, 100); got != 5 {
		t.Fatalf("WiFi 30fps/100ms got %d, want 5", got)
	}
	if got := maxInflightFor(60, 150); got != 11 {
		t.Fatalf("60fps/150ms got %d, want 11", got)
	}
	if got := maxInflightFor(60, 500); got != 15 {
		t.Fatalf("high RTT 60fps/500ms got %d, want cap 15", got)
	}
}
