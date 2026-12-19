package llm

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Streaming liveness bounds. A live model stream is bounded by progress, not
// by wall-clock duration: time to the first payload byte and idle time between
// payload bytes. Output length is unbounded (a full-document handout or a long
// coding turn can stream for many minutes), so a fixed total wall-clock cap
// would abort healthy streams that are still delivering tokens. A stream ends
// when the model finishes, the first-byte/idle watchdog fires, or the caller
// cancels it. The caller's route deadline still bounds time-to-headers; a
// stream request answered with a plain JSON or error body is read under the
// same liveness tiers instead of a fixed total cap.
const (
	StreamFirstByteTimeout = 60 * time.Second
	StreamIdleTimeoutLimit = 60 * time.Second
)

// StreamTimeoutReason names which liveness tier fired.
type StreamTimeoutReason string

const (
	StreamTimeoutFirstByte StreamTimeoutReason = "first_byte"
	StreamTimeoutIdle      StreamTimeoutReason = "idle"
)

// TieredStreamTimeouts holds the liveness limits for one live stream.
type TieredStreamTimeouts struct {
	FirstByte time.Duration
	Idle      time.Duration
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
	}
}

func (t TieredStreamTimeouts) normalized() TieredStreamTimeouts {
	if t.FirstByte <= 0 {
		t.FirstByte = StreamFirstByteTimeout
	}
	if t.Idle <= 0 {
		t.Idle = StreamIdleTimeoutLimit
	}
	return t
}

// TieredTimeoutError is returned when a stream liveness tier fires. Its text
// carries llm_timeout and it implements net.Error, so generic timeout
// classification and retry gates recognize it without matching error text.
type TieredTimeoutError struct {
	Reason StreamTimeoutReason
	Limit  time.Duration
	Cause  error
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
	}
	if e.Cause == nil {
		return fmt.Sprintf("llm_timeout: %s timeout after %v", label, e.Limit)
	}
	return fmt.Sprintf("llm_timeout: %s timeout after %v: %v", label, e.Limit, e.Cause)
}

func (e *TieredTimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Timeout reports true so errors.As(err, &net.Error) treats a watchdog cut as
// a timeout in every retry classifier, independent of the wrapped read error
// (closing a body produces a closed-network error whose Timeout() is false).
func (e *TieredTimeoutError) Timeout() bool { return e != nil }

// Temporary reports true: the same request can be sent again after backoff.
func (e *TieredTimeoutError) Temporary() bool { return e != nil }

// IsTieredStreamTimeoutError reports whether err came from a stream liveness
// watchdog.
func IsTieredStreamTimeoutError(err error) bool {
	var tte *TieredTimeoutError
	return errors.As(err, &tte)
}

// StreamTierNextDeadline returns the time remaining until the next liveness
// deadline and which tier owns it. Negative remaining means already expired.
// There is no total-deadline branch: before the first payload byte the
// first-byte tier owns the deadline; after it, the idle tier does.
func StreamTierNextDeadline(now, start time.Time, gotPayload bool, lastPayload time.Time, limits TieredStreamTimeouts) (time.Duration, StreamTimeoutReason, time.Duration) {
	limits = limits.normalized()
	if !gotPayload {
		return start.Add(limits.FirstByte).Sub(now), StreamTimeoutFirstByte, limits.FirstByte
	}
	return lastPayload.Add(limits.Idle).Sub(now), StreamTimeoutIdle, limits.Idle
}

// readAllWithStreamLiveness reads a bounded non-SSE response body under the
// same first-byte and idle liveness bounds as a live stream. A provider that
// answers a stream request with a regular JSON body is not an active token
// stream, so a stalled transfer must not wait forever when the caller has no
// deadline. Progress keeps it alive: there is no wall-clock cap.
func readAllWithStreamLiveness(body io.ReadCloser, limit int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 512 * 1024
	}
	idleBody := NewTieredStreamTimeoutReader(body, DefaultTieredStreamTimeouts())
	defer idleBody.Close()
	return io.ReadAll(io.LimitReader(idleBody, limit))
}

// tieredTimeoutReader enforces the liveness tiers on a streamed body. It
// mirrors the idleTimeoutReader supervisor design so a byte arriving exactly
// at expiry cannot be aborted by an already-due timer.
type tieredTimeoutReader struct {
	body     io.ReadCloser
	limits   TieredStreamTimeouts
	start    time.Time
	last     atomic.Int64 // unix nanos of the last payload byte; 0 = no payload yet
	resetCh  chan struct{}
	closeCh  chan struct{}
	once     sync.Once
	timedOut atomic.Bool
	mu       sync.Mutex
	reason   StreamTimeoutReason
	timeout  time.Duration
}

// NewTieredStreamTimeoutReader wraps a streamed body with the liveness
// watchdog. Close is idempotent and stops the supervisor.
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
	// One atomic timestamp decides both "has a payload arrived" and
	// "when was it". Two separate atomics could be observed half-updated and
	// cut a stream that had just delivered bytes.
	lastNano := r.last.Load()
	if lastNano <= 0 {
		return StreamTierNextDeadline(now, r.start, false, time.Time{}, r.limits)
	}
	return StreamTierNextDeadline(now, r.start, true, time.Unix(0, lastNano), r.limits)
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
		return n, &TieredTimeoutError{Reason: reason, Limit: dur, Cause: err}
	}
	return n, err
}

func (r *tieredTimeoutReader) Close() error {
	r.once.Do(func() { close(r.closeCh) })
	return r.body.Close()
}

// TieredTimeoutClass maps a stream liveness timeout to the retry
// classification: an idle stall is stream_idle, a first-byte timeout is
// stream_timeout.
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
