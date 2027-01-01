package remotecontrol

import (
	"errors"
	"sync"
)

// ErrH264RelayBusy is returned when the Hub's bounded H.264 relay capacity is full.
var ErrH264RelayBusy = errors.New("h264 relay capacity exceeded")

// H264RelayLimiter bounds concurrent Hub H.264 relay streams so fallback relays
// cannot exhaust Hub bandwidth or memory.
type H264RelayLimiter struct {
	sem chan struct{}
}

// NewH264RelayLimiter creates a limiter allowing up to maxConcurrent relays.
func NewH264RelayLimiter(maxConcurrent int) *H264RelayLimiter {
	if maxConcurrent <= 0 {
		maxConcurrent = 8
	}
	return &H264RelayLimiter{sem: make(chan struct{}, maxConcurrent)}
}

// Acquire claims one relay slot or returns ErrH264RelayBusy immediately.
func (l *H264RelayLimiter) Acquire() (release func(), err error) {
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
		return nil, ErrH264RelayBusy
	}
}

// H264RelayFrame holds a single encoded binary frame for congestion-aware forwarding.
type H264RelayFrame struct {
	Key  bool
	Data []byte
}

// H264RelayQueue is a bounded, low-latency relay queue that drops stale delta
// frames when congested while preserving keyframes so latency never builds up.
type H264RelayQueue struct {
	ch chan H264RelayFrame
}

// NewH264RelayQueue creates a queue with the given slot capacity (default 8).
func NewH264RelayQueue(capacity int) *H264RelayQueue {
	if capacity <= 0 {
		capacity = 8
	}
	return &H264RelayQueue{ch: make(chan H264RelayFrame, capacity)}
}

// Push enqueues a frame without blocking. When full, a keyframe evicts the
// oldest queued frame; a delta frame is dropped to keep latency bounded.
func (q *H264RelayQueue) Push(f H264RelayFrame) bool {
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
func (q *H264RelayQueue) Chan() <-chan H264RelayFrame { return q.ch }

// Close closes the underlying queue channel.
func (q *H264RelayQueue) Close() { close(q.ch) }

// RecommendedH264Bitrate returns the conservative target bitrate for direct or
// Hub-relayed desktop streaming at the requested frame width.
func RecommendedH264Bitrate(width int, relayed bool) string {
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
