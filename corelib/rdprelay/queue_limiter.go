// Package rdprelay implements the pure Go, MRDP/3-only relay forwarding engine
// shared by MaClaw Hub (built-in public fallback channel) and the standalone
// cmd/maclaw-rdprelay service.
//
// Zero CGO dependencies: compiles cleanly for linux/amd64, linux/arm64, darwin,
// and windows with CGO_ENABLED=0.
package rdprelay

import (
	"errors"
	"sync"
)

// ErrCapacityFull is returned when the relay's bounded stream/room capacity is full.
var ErrCapacityFull = errors.New("rdprelay: capacity exceeded")

// Limiter bounds concurrent relay streams or rooms so traffic spikes cannot
// exhaust bandwidth or memory.
type Limiter struct {
	sem chan struct{}
}

// NewLimiter creates a limiter allowing up to maxConcurrent active slots.
func NewLimiter(maxConcurrent int) *Limiter {
	if maxConcurrent <= 0 {
		maxConcurrent = 8
	}
	return &Limiter{sem: make(chan struct{}, maxConcurrent)}
}

// Acquire claims one relay slot or returns ErrCapacityFull immediately.
func (l *Limiter) Acquire() (release func(), err error) {
	if l == nil {
		return func() {}, nil
	}
	select {
	case l.sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-l.sem })
		}, nil
	default:
		return nil, ErrCapacityFull
	}
}

// Used returns the number of currently acquired slots.
func (l *Limiter) Used() int {
	if l == nil {
		return 0
	}
	return len(l.sem)
}

// Cap returns the maximum concurrent slots.
func (l *Limiter) Cap() int {
	if l == nil {
		return 0
	}
	return cap(l.sem)
}

// RelayFrame holds a single encoded binary frame for congestion-aware forwarding.
type RelayFrame struct {
	Key  bool
	Data []byte
}

// FrameQueue is a bounded, low-latency relay queue that drops stale delta
// frames when congested while preserving keyframes so latency never builds up.
type FrameQueue struct {
	ch chan RelayFrame
}

// NewFrameQueue creates a queue with the given slot capacity (default 8).
func NewFrameQueue(capacity int) *FrameQueue {
	if capacity <= 0 {
		capacity = 8
	}
	return &FrameQueue{ch: make(chan RelayFrame, capacity)}
}

// Push enqueues a frame without blocking. When full, a keyframe evicts the
// oldest queued frame; a delta frame is dropped to keep latency bounded.
func (q *FrameQueue) Push(f RelayFrame) bool {
	select {
	case q.ch <- f:
		return true
	default:
		if !f.Key {
			return false
		}
		select {
		case <-q.ch:
		default:
		}
		select {
		case q.ch <- f:
			return true
		default:
			return false
		}
	}
}

// Chan returns the receive channel for the relay writer loop.
func (q *FrameQueue) Chan() <-chan RelayFrame { return q.ch }

// Close closes the underlying queue channel.
func (q *FrameQueue) Close() { close(q.ch) }

// RecommendedBitrate returns the conservative target bitrate for direct or
// relayed desktop streaming at the requested frame width.
func RecommendedBitrate(width int, relayed bool) string {
	if relayed {
		switch {
		case width >= 3840:
			return "5M"
		case width >= 2560:
			return "3500k"
		case width >= 1920:
			return "2M"
		case width >= 1280:
			return "1M"
		default:
			return "600k"
		}
	}
	switch {
	case width >= 3840:
		return "10M"
	case width >= 2560:
		return "6M"
	case width >= 1920:
		return "3M"
	case width >= 1280:
		return "1500k"
	default:
		return "900k"
	}
}
