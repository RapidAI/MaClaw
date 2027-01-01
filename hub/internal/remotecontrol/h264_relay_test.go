package remotecontrol

import "testing"

func TestH264RelayLimiter(t *testing.T) {
	lim := NewH264RelayLimiter(1)
	rel, err := lim.Acquire()
	if err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}
	if _, err := lim.Acquire(); err != ErrH264RelayBusy {
		t.Fatalf("expected ErrH264RelayBusy, got %v", err)
	}
	rel()
	rel() // idempotent release
	rel2, err := lim.Acquire()
	if err != nil {
		t.Fatalf("Acquire after release failed: %v", err)
	}
	rel2()
}

func TestH264RelayQueueDropsDeltaKeepsKey(t *testing.T) {
	q := NewH264RelayQueue(2)
	if !q.Push(H264RelayFrame{Key: false, Data: []byte{1}}) {
		t.Fatal("expected first delta to enqueue")
	}
	if !q.Push(H264RelayFrame{Key: false, Data: []byte{2}}) {
		t.Fatal("expected second delta to enqueue")
	}
	if q.Push(H264RelayFrame{Key: false, Data: []byte{3}}) {
		t.Fatal("expected third delta to be dropped when full")
	}
	if !q.Push(H264RelayFrame{Key: true, Data: []byte{9}}) {
		t.Fatal("expected keyframe to evict oldest delta")
	}
	f1 := <-q.Chan()
	f2 := <-q.Chan()
	if f1.Data[0] != 2 || !f2.Key || f2.Data[0] != 9 {
		t.Fatalf("unexpected queue order: f1=%v f2=%v", f1, f2)
	}
	if got := RecommendedH264Bitrate(1920, true); got != "2M" {
		t.Fatalf("expected 2M for relayed 1080p, got %s", got)
	}
	if got := RecommendedH264Bitrate(1920, false); got != "3M" {
		t.Fatalf("expected 3M for direct 1080p, got %s", got)
	}
}
