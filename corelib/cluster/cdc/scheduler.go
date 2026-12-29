package cdc

import (
	"context"
	"sync"
	"time"
)

// WritePriority orders access to the single SQLite writer connection so heavy
// snapshot catch-up or maintenance can never starve foreground business writes.
type WritePriority int

const (
	P0LeaseVote        WritePriority = 0
	P1ForegroundWrite  WritePriority = 1
	P2IncrementalApply WritePriority = 2
	P3SnapshotApply    WritePriority = 3
	P4Maintenance      WritePriority = 4
)

// WriteScheduler coordinates access to the single SQLite writer with priority
// ordering and yielding micro-batch budgets.
type WriteScheduler struct {
	mu               sync.Mutex
	inUse            bool
	waiters          [5][]chan struct{}
	MaxMicroBatchRow int
	MaxMicroBatchDur time.Duration
	YieldDuration    time.Duration
}

// NewWriteScheduler creates a WriteScheduler with production defaults (<=200 rows / <=15ms).
func NewWriteScheduler() *WriteScheduler {
	return &WriteScheduler{
		MaxMicroBatchRow: 200,
		MaxMicroBatchDur: 15 * time.Millisecond,
		YieldDuration:    5 * time.Millisecond,
	}
}

// Acquire blocks until the caller receives the highest-priority write turn or ctx cancels.
func (s *WriteScheduler) Acquire(ctx context.Context, prio WritePriority) error {
	if s == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if prio < P0LeaseVote {
		prio = P0LeaseVote
	}
	if prio > P4Maintenance {
		prio = P4Maintenance
	}
	s.mu.Lock()
	if !s.inUse {
		s.inUse = true
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.waiters[prio] = append(s.waiters[prio], ch)
	s.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		// Remove ch if still queued; if already woken, release immediately.
		removed := false
		q := s.waiters[prio]
		for i, w := range q {
			if w == ch {
				copy(q[i:], q[i+1:])
				q[len(q)-1] = nil
				s.waiters[prio] = q[:len(q)-1]
				if len(s.waiters[prio]) == 0 {
					s.waiters[prio] = nil
				}
				removed = true
				break
			}
		}
		if !removed {
			s.releaseLocked()
		}
		s.mu.Unlock()
		return ctx.Err()
	}
}

// Release hands the write turn to the highest-priority waiting caller.
func (s *WriteScheduler) Release() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.releaseLocked()
	s.mu.Unlock()
}

func (s *WriteScheduler) releaseLocked() {
	for p := P0LeaseVote; p <= P4Maintenance; p++ {
		if len(s.waiters[p]) > 0 {
			next := s.waiters[p][0]
			s.waiters[p][0] = nil
			s.waiters[p] = s.waiters[p][1:]
			if len(s.waiters[p]) == 0 {
				s.waiters[p] = nil
			}
			close(next)
			return
		}
	}
	s.inUse = false
}

// HasHigherPriorityWaiter reports whether a caller with priority strictly better
// than prio is currently waiting for the write lock.
func (s *WriteScheduler) HasHigherPriorityWaiter(prio WritePriority) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := P0LeaseVote; p < prio; p++ {
		if len(s.waiters[p]) > 0 {
			return true
		}
	}
	return false
}
