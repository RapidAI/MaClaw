package lograte

import (
	"testing"
	"time"
)

func TestLimiterAllowsFirstThenThrottles(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter()
	l.now = func() time.Time { return now }
	if !l.Allow("heartbeat", time.Minute) {
		t.Fatal("first call must be allowed")
	}
	if l.Allow("heartbeat", time.Minute) {
		t.Fatal("second call inside interval must be dropped")
	}
	if !l.Allow("other-key", time.Minute) {
		t.Fatal("independent key must be allowed")
	}
	now = now.Add(time.Minute)
	if !l.Allow("heartbeat", time.Minute) {
		t.Fatal("call after interval must be allowed")
	}
}

func TestLimiterNilAndZeroInterval(t *testing.T) {
	var l *Limiter
	if !l.Allow("k", time.Minute) {
		t.Fatal("nil limiter should always allow")
	}
	lim := NewLimiter()
	if !lim.Allow("k", 0) || !lim.Allow("k", 0) {
		t.Fatal("non-positive interval should always allow")
	}
}

func TestLimiterBoundsEntries(t *testing.T) {
	l := &Limiter{entries: make(map[string]time.Time), maxEntries: 4, now: func() time.Time { return time.Unix(100, 0) }}
	for i := 0; i < 10; i++ {
		l.Allow(string(rune('a'+i)), time.Hour)
	}
	if len(l.entries) > l.maxEntries {
		t.Fatalf("entries=%d max=%d", len(l.entries), l.maxEntries)
	}
}
