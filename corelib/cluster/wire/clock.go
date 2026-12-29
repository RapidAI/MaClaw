package wire

import (
	"sync"
	"time"
)

// Clock provides both wall-clock time (for HLC / wire timestamps) and a
// strictly monotonic millisecond counter (for lease TTLs immune to NTP jumps).
type Clock interface {
	Now() time.Time
	NowMilli() int64
	MonoMilli() int64
}

// RealClock is the production Clock backed by the OS monotonic and wall clocks.
type RealClock struct {
	start time.Time
}

// NewRealClock creates a RealClock anchored at the current instant.
func NewRealClock() *RealClock {
	return &RealClock{start: time.Now()}
}

func (c *RealClock) Now() time.Time {
	return time.Now()
}

func (c *RealClock) NowMilli() int64 {
	return time.Now().UnixMilli()
}

func (c *RealClock) MonoMilli() int64 {
	// time.Since uses the monotonic reading stored in c.start.
	return time.Since(c.start).Milliseconds()
}

// FakeClock is a deterministic, manually-advanced Clock for chaos and unit tests.
type FakeClock struct {
	mu     sync.RWMutex
	wallMs int64
	monoMs int64
}

// NewFakeClock creates a FakeClock starting at initialWallMs (or a sensible default).
func NewFakeClock(initialWallMs int64) *FakeClock {
	if initialWallMs <= 0 {
		initialWallMs = 1_700_000_000_000
	}
	return &FakeClock{
		wallMs: initialWallMs,
		monoMs: 1_000,
	}
}

func (c *FakeClock) Now() time.Time {
	c.mu.RLock()
	ms := c.wallMs
	c.mu.RUnlock()
	return time.UnixMilli(ms).UTC()
}

func (c *FakeClock) NowMilli() int64 {
	c.mu.RLock()
	ms := c.wallMs
	c.mu.RUnlock()
	return ms
}

func (c *FakeClock) MonoMilli() int64 {
	c.mu.RLock()
	ms := c.monoMs
	c.mu.RUnlock()
	return ms
}

// Advance moves both wall and monotonic clocks forward by d.
func (c *FakeClock) Advance(d time.Duration) {
	ms := d.Milliseconds()
	c.mu.Lock()
	c.wallMs += ms
	if ms > 0 {
		c.monoMs += ms
	}
	c.mu.Unlock()
}

// SetWallShift simulates an NTP jump on wall clock without altering monotonic time.
func (c *FakeClock) SetWallShift(delta time.Duration) {
	c.mu.Lock()
	c.wallMs += delta.Milliseconds()
	c.mu.Unlock()
}
