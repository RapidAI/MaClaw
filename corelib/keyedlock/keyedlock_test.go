package keyedlock

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestTableReleasesIdleEntries(t *testing.T) {
	var table Table
	unlock := table.Lock("a")
	if got := table.Count(); got != 1 {
		t.Fatalf("Count() = %d, want 1", got)
	}
	unlock()
	if got := table.Count(); got != 0 {
		t.Fatalf("Count() after unlock = %d, want 0", got)
	}
	unlock()
	if got := table.Count(); got != 0 {
		t.Fatalf("Count() after repeated unlock = %d, want 0", got)
	}
}

func TestTableKeepsDifferentKeysIndependent(t *testing.T) {
	var table Table
	unlockA := table.Lock("a")
	unlockB, ok := table.TryLock("b")
	if !ok {
		t.Fatal("TryLock(b) = false, want true")
	}
	if got := table.Count(); got != 2 {
		t.Fatalf("Count() = %d, want 2", got)
	}
	unlockA()
	unlockB()
	if got := table.Count(); got != 0 {
		t.Fatalf("Count() after unlock = %d, want 0", got)
	}
}

func TestTableTryLockReleasesFailedAttempt(t *testing.T) {
	var table Table
	unlock := table.Lock("a")
	defer unlock()
	if next, ok := table.TryLock("a"); ok {
		next()
		t.Fatal("TryLock(a) = true while held, want false")
	}
	if got := table.Count(); got != 1 {
		t.Fatalf("Count() = %d, want 1", got)
	}
}

func TestTableSerializesSameKeyAndDropsEntries(t *testing.T) {
	var table Table
	var active int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				unlock := table.Lock("shared")
				if n := atomic.AddInt32(&active, 1); n != 1 {
					t.Errorf("active = %d, want 1", n)
				}
				atomic.AddInt32(&active, -1)
				unlock()
			}
		}()
	}
	wg.Wait()
	if got := table.Count(); got != 0 {
		t.Fatalf("Count() after all callers finished = %d, want 0", got)
	}
}
