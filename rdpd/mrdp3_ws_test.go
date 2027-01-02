package rdpd

import (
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

	// Clear inflight and stay healthy (<40ms RTT) for >3s -> recover +15%.
	_, _ = abr.onAck(4, 130, 145, t0.Add(700*time.Millisecond))
	abr.mu.Lock()
	abr.healthySinc = t0.Add(-4 * time.Second)
	abr.lastAdjust = t0.Add(-2 * time.Second)
	abr.mu.Unlock()
	abr.onSend(5, 200)
	bps, changed = abr.onAck(5, 200, 210, t0.Add(800*time.Millisecond))
	if !changed || bps <= 3_000_000 {
		t.Fatalf("expected ABR recovery above 3000000, got bps=%d changed=%v", bps, changed)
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
