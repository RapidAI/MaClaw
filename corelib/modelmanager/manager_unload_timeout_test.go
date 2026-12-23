package modelmanager

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestUnloadHungCloseDoesNotDeadlockNextAcquire(t *testing.T) {
	oldTimeout := unloadCloseTimeout
	unloadCloseTimeout = 40 * time.Millisecond
	t.Cleanup(func() { unloadCloseTimeout = oldTimeout })

	releaseHungClose := make(chan struct{})
	t.Cleanup(func() { close(releaseHungClose) })

	var loads atomic.Int32
	mgr := New(Config[int]{
		Name: "test-hung-close",
		Load: func() (int, error) {
			return int(loads.Add(1)), nil
		},
		Close: func(int) {
			<-releaseHungClose
		},
	})

	v1, done1, err := mgr.Acquire()
	if err != nil || v1 != 1 {
		t.Fatalf("first Acquire = (%d, %v), want (1, nil)", v1, err)
	}
	done1()

	start := time.Now()
	mgr.Unload()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Unload did not respect close timeout: took %s", elapsed)
	}
	if mgr.Loaded() {
		t.Fatal("manager still reports Loaded() after timed-out Unload")
	}

	// Subsequent Acquire must not deadlock and must reload cleanly.
	v2, done2, err := mgr.Acquire()
	if err != nil || v2 != 2 {
		t.Fatalf("second Acquire after hung Close = (%d, %v), want (2, nil)", v2, err)
	}
	done2()
}
