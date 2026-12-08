package memory

import (
	"testing"
	"time"
)

// tryRLockFlatPoll is the previous implementation of TryRLockWithTimeout:
// one immediate attempt, then a flat 50ms ticker. It lives here so the
// benchmark can measure the old cadence and the current one against the same
// contention, instead of quoting a derived worst case.
func tryRLockFlatPoll(s *Store, timeout time.Duration) bool {
	if s.mu.TryRLock() {
		return true
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			return false
		case <-ticker.C:
			if s.mu.TryRLock() {
				return true
			}
		}
	}
}

// BenchmarkTryRLockContended measures how long a foreground recall waits for
// the store's write lock while a background writer holds it briefly. The
// background writer stands in for the memory pipeline; the wait it causes is
// what the retry cadence decides.
func BenchmarkTryRLockContended(b *testing.B) {
	// A background write that holds the lock for a few milliseconds — the
	// shape of a pipeline flush, and the case where a flat poll hurts.
	const writerHold = 5 * time.Millisecond

	run := func(b *testing.B, acquire func(*Store, time.Duration) bool) {
		s := &Store{}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.mu.Lock()
			go func() {
				time.Sleep(writerHold)
				s.mu.Unlock()
			}()
			if !acquire(s, 2*time.Second) {
				b.Fatal("read lock not acquired")
			}
			s.mu.RUnlock()
		}
	}

	b.Run("flat-50ms-poll", func(b *testing.B) {
		run(b, tryRLockFlatPoll)
	})
	b.Run("exponential-backoff", func(b *testing.B) {
		run(b, func(s *Store, timeout time.Duration) bool {
			return s.TryRLockWithTimeout(timeout)
		})
	})
}
