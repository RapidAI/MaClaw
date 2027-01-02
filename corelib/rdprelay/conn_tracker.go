package rdprelay

import (
	"io"
	"sync"
)

// ConnTracker tracks every active connection/closer associated with a relay
// room so CloseAll() tears down both peers in <1ms on revoke or kick.
type ConnTracker struct {
	mu     sync.Mutex
	closed bool
	conns  map[io.Closer]struct{}
}

// NewConnTracker creates an empty connection tracker.
func NewConnTracker() *ConnTracker {
	return &ConnTracker{conns: make(map[io.Closer]struct{})}
}

// IsClosed reports whether CloseAll has already been called.
func (t *ConnTracker) IsClosed() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// Track registers c and returns an idempotent untrack callback.
// If the tracker is already closed, ok is false and c is not added.
func (t *ConnTracker) Track(c io.Closer) (untrack func(), ok bool) {
	if t == nil || c == nil {
		return func() {}, true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return func() {}, false
	}
	if t.conns == nil {
		t.conns = make(map[io.Closer]struct{})
	}
	t.conns[c] = struct{}{}
	return func() {
		t.mu.Lock()
		delete(t.conns, c)
		t.mu.Unlock()
	}, true
}

// CloseAll closes every tracked closer immediately. Safe to call repeatedly.
func (t *ConnTracker) CloseAll() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	closers := make([]io.Closer, 0, len(t.conns))
	for c := range t.conns {
		closers = append(closers, c)
	}
	t.conns = nil
	t.mu.Unlock()
	for _, c := range closers {
		_ = c.Close()
	}
}
