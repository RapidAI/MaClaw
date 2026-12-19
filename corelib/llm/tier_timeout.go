package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Tiered stream timeouts (§14.7). A model stream is bounded on three axes:
// time to the first payload, idle time between payloads, and total wall-clock
// time. Provider configuration (EffectiveTimeoutSec) caps the hard total; the
// suggested coding defaults are 300s soft / 600s hard. A timeout aborts the
// request and is reported as llm_timeout.
const (
	StreamFirstByteTimeout = 60 * time.Second
	StreamIdleTimeoutLimit = 60 * time.Second
	StreamSoftTotalTimeout = 300 * time.Second
	StreamHardTotalTimeout = 600 * time.Second
)

// StreamTimeoutReason names which tier fired.
type StreamTimeoutReason string

const (
	StreamTimeoutFirstByte StreamTimeoutReason = "first_byte"
	StreamTimeoutIdle      StreamTimeoutReason = "idle"
	StreamTimeoutTotalSoft StreamTimeoutReason = "total_soft"
	StreamTimeoutTotalHard StreamTimeoutReason = "total_hard"
)

// TieredStreamTimeouts holds the resolved tier limits for one request.
type TieredStreamTimeouts struct {
	FirstByte time.Duration
	Idle      time.Duration
	SoftTotal time.Duration
	HardTotal time.Duration
}

// DefaultTieredStreamTimeouts returns the documented defaults. The legacy
// SSEIdleTimeout package var can shrink the first-byte/idle tiers for tests
// and emergency overrides; the documented 60s bounds still apply otherwise.
func DefaultTieredStreamTimeouts() TieredStreamTimeouts {
	idle := StreamIdleTimeoutLimit
	if SSEIdleTimeout > 0 && SSEIdleTimeout < idle {
		idle = SSEIdleTimeout
	}
	first := StreamFirstByteTimeout
	if idle < first {
		first = idle
	}
	return TieredStreamTimeouts{
		FirstByte: first,
		Idle:      idle,
		SoftTotal: StreamSoftTotalTimeout,
		HardTotal: StreamHardTotalTimeout,
	}
}

// TieredStreamTimeoutsForProvider resolves the tiers for a provider config.
// EffectiveTimeoutSec (defaults to DefaultLLMTimeoutSec) is the hard total;
// the soft total stays the 300s tier boundary unless the provider is smaller.
func TieredStreamTimeoutsForProvider(timeoutSec int) TieredStreamTimeouts {
	t := DefaultTieredStreamTimeouts()
	if timeoutSec > 0 {
		total := time.Duration(timeoutSec) * time.Second
		if total < t.HardTotal {
			t.HardTotal = total
		}
		if t.HardTotal < t.SoftTotal {
			t.SoftTotal = t.HardTotal
		}
	}
	return t.normalized()
}

type streamTimeoutsContextKey struct{}

// WithStreamTimeouts overrides the tiered stream watchdog limits for every
// streamed model request that carries ctx. Hosts use it for a deliberately
// long-form turn (a full-document lecture-note or exam generation) whose live
// stream legitimately runs past the coding defaults. The override is applied
// after the provider EffectiveTimeoutSec clamp, so a host can widen the total
// window beyond 300s soft / 600s hard. Zero fields keep the provider value.
func WithStreamTimeouts(ctx context.Context, limits TieredStreamTimeouts) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, streamTimeoutsContextKey{}, limits)
}

// StreamTimeoutsForRequest resolves the tier limits for one streamed request:
// the provider clamp first, then any per-request override carried by ctx.
func StreamTimeoutsForRequest(ctx context.Context, timeoutSec int) TieredStreamTimeouts {
	t := TieredStreamTimeoutsForProvider(timeoutSec)
	if ctx == nil {
		return t
	}
	override, ok := ctx.Value(streamTimeoutsContextKey{}).(TieredStreamTimeouts)
	if !ok {
		return t
	}
	if override.FirstByte > 0 {
		t.FirstByte = override.FirstByte
	}
	if override.Idle > 0 {
		t.Idle = override.Idle
	}
	if override.SoftTotal > 0 {
		t.SoftTotal = override.SoftTotal
	}
	if override.HardTotal > 0 {
		t.HardTotal = override.HardTotal
	}
	if t.SoftTotal > t.HardTotal {
		t.SoftTotal = t.HardTotal
	}
	return t
}

func (t TieredStreamTimeouts) normalized() TieredStreamTimeouts {
	if t.FirstByte <= 0 {
		t.FirstByte = StreamFirstByteTimeout
	}
	if t.Idle <= 0 {
		t.Idle = StreamIdleTimeoutLimit
	}
	if t.SoftTotal <= 0 {
		t.SoftTotal = StreamSoftTotalTimeout
	}
	if t.HardTotal <= 0 {
		t.HardTotal = StreamHardTotalTimeout
	}
	if t.SoftTotal > t.HardTotal {
		t.SoftTotal = t.HardTotal
	}
	return t
}

// TieredTimeoutError is returned when a stream tier fires. Its text always
// carries llm_timeout so retries and logs classify it as a timeout.
type TieredTimeoutError struct {
	Reason  StreamTimeoutReason
	Timeout time.Duration
	Cause   error
}

func (e *TieredTimeoutError) Error() string {
	if e == nil {
		return "llm_timeout"
	}
	label := string(e.Reason)
	switch e.Reason {
	case StreamTimeoutFirstByte:
		label = "first token"
	case StreamTimeoutIdle:
		label = "stream idle"
	case StreamTimeoutTotalSoft:
		label = "total (soft)"
	case StreamTimeoutTotalHard:
		label = "total (hard)"
	}
	return fmt.Sprintf("llm_timeout: %s timeout after %v: %v", label, e.Timeout, e.Cause)
}

func (e *TieredTimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsTieredStreamTimeoutError reports whether err came from a stream tier.
func IsTieredStreamTimeoutError(err error) bool {
	var tte *TieredTimeoutError
	return errors.As(err, &tte)
}

// StreamTierNextDeadline returns the time remaining until the earliest tier
// deadline and which tier owns it. Negative remaining means already expired.
func StreamTierNextDeadline(now, start time.Time, gotPayload bool, lastPayload time.Time, limits TieredStreamTimeouts) (time.Duration, StreamTimeoutReason, time.Duration) {
	limits = limits.normalized()
	best := start.Add(limits.HardTotal)
	reason := StreamTimeoutTotalHard
	duration := limits.HardTotal
	if soft := start.Add(limits.SoftTotal); soft.Before(best) {
		best = soft
		reason = StreamTimeoutTotalSoft
		duration = limits.SoftTotal
	}
	if !gotPayload {
		if fb := start.Add(limits.FirstByte); fb.Before(best) {
			best = fb
			reason = StreamTimeoutFirstByte
			duration = limits.FirstByte
		}
	} else {
		if idle := lastPayload.Add(limits.Idle); idle.Before(best) {
			best = idle
			reason = StreamTimeoutIdle
			duration = limits.Idle
		}
	}
	return best.Sub(now), reason, duration
}

// tieredTimeoutReader enforces all tiers on an SSE body. It mirrors the
// idleTimeoutReader supervisor design so a byte arriving exactly at expiry
// cannot be aborted by an already-due timer.
type tieredTimeoutReader struct {
	body     io.ReadCloser
	limits   TieredStreamTimeouts
	start    time.Time
	gotByte  atomic.Bool
	last     atomic.Int64
	resetCh  chan struct{}
	closeCh  chan struct{}
	once     sync.Once
	timedOut atomic.Bool
	mu       sync.Mutex
	reason   StreamTimeoutReason
	timeout  time.Duration
}

// NewTieredStreamTimeoutReader wraps an SSE body with the tiered watchdog.
// Close is idempotent and stops the supervisor.
func NewTieredStreamTimeoutReader(body io.ReadCloser, limits TieredStreamTimeouts) io.ReadCloser {
	if body == nil {
		return nil
	}
	r := &tieredTimeoutReader{
		body:    body,
		limits:  limits.normalized(),
		start:   time.Now(),
		resetCh: make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
	go r.supervise()
	return r
}

func (r *tieredTimeoutReader) deadline(now time.Time) (time.Duration, StreamTimeoutReason, time.Duration) {
	got := r.gotByte.Load()
	var last time.Time
	if got {
		last = time.Unix(0, r.last.Load())
	}
	return StreamTierNextDeadline(now, r.start, got, last, r.limits)
}

func (r *tieredTimeoutReader) supervise() {
	wait, _, _ := r.deadline(time.Now())
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			now := time.Now()
			remain, reason, dur := r.deadline(now)
			if remain > 0 {
				timer.Reset(remain)
				continue
			}
			r.mu.Lock()
			r.reason = reason
			r.timeout = dur
			r.mu.Unlock()
			r.timedOut.Store(true)
			_ = r.body.Close()
			return
		case <-r.resetCh:
			wait, _, _ := r.deadline(time.Now())
			if wait < 0 {
				wait = 0
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(wait)
		case <-r.closeCh:
			return
		}
	}
}

func (r *tieredTimeoutReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.gotByte.Store(true)
		r.last.Store(time.Now().UnixNano())
		select {
		case r.resetCh <- struct{}{}:
		default:
		}
	}
	if err != nil && r.timedOut.Load() {
		r.mu.Lock()
		reason, dur := r.reason, r.timeout
		r.mu.Unlock()
		return n, &TieredTimeoutError{Reason: reason, Timeout: dur, Cause: err}
	}
	return n, err
}

func (r *tieredTimeoutReader) Close() error {
	r.once.Do(func() { close(r.closeCh) })
	return r.body.Close()
}

// TieredTimeoutClass maps a tiered timeout to the retry classification: an
// idle stall is stream_idle, first-byte and total caps are stream_timeout.
func TieredTimeoutClass(err error) (LLMErrorClass, bool) {
	var tte *TieredTimeoutError
	if !errors.As(err, &tte) || tte == nil {
		return "", false
	}
	if tte.Reason == StreamTimeoutIdle {
		return LLMErrorStreamIdle, true
	}
	return LLMErrorStreamTimeout, true
}

// IsTieredTimeoutText reports whether text carries the llm_timeout marker.
func IsTieredTimeoutText(text string) bool {
	return strings.Contains(strings.ToLower(text), "llm_timeout")
}
