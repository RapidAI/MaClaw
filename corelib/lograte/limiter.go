// Package lograte provides a tiny per-key rate limiter for high-frequency log
// lines (heartbeat diagnostics, retry failures). First occurrence always logs;
// repeats inside the interval are dropped so persistent conditions cannot
// flood the process log.
package lograte

import (
	"sync"
	"time"
)

const (
	defaultMaxEntries = 2048
	pruneAge          = 10 * time.Minute
)

// Limiter remembers the last emitted time per key.
type Limiter struct {
	mu         sync.Mutex
	entries    map[string]time.Time
	maxEntries int
	now        func() time.Time
}

// NewLimiter returns a bounded limiter.
func NewLimiter() *Limiter {
	return &Limiter{entries: make(map[string]time.Time), maxEntries: defaultMaxEntries, now: time.Now}
}

// Allow reports whether the line for key should be emitted now. A nil limiter
// or non-positive interval allows every call.
func (l *Limiter) Allow(key string, interval time.Duration) bool {
	if l == nil || interval <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]time.Time)
	}
	nowFn := l.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	if last, ok := l.entries[key]; ok && now.Sub(last) < interval {
		return false
	}
	l.entries[key] = now
	if l.maxEntries > 0 && len(l.entries) > l.maxEntries {
		l.pruneLocked(now)
	}
	return true
}

func (l *Limiter) pruneLocked(now time.Time) {
	for key, last := range l.entries {
		if now.Sub(last) > pruneAge {
			delete(l.entries, key)
		}
	}
	if l.maxEntries > 0 && len(l.entries) > l.maxEntries {
		// Still too many distinct keys: drop half of them rather than grow
		// without bound. Callers only lose one throttling interval per key.
		target := len(l.entries) / 2
		for key := range l.entries {
			delete(l.entries, key)
			target--
			if target <= 0 {
				break
			}
		}
	}
}
