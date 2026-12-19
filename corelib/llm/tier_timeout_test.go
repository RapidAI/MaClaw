package llm

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// stallReadCloser hands out data once, then blocks until Close so the
// reader's in-flight Read returns the way a closed HTTP body would.
type stallReadCloser struct {
	mu   sync.Mutex
	data string
	done chan struct{}
	once sync.Once
}

func newStallReadCloser(data string) *stallReadCloser {
	return &stallReadCloser{data: data, done: make(chan struct{})}
}

func (s *stallReadCloser) Read(p []byte) (int, error) {
	s.mu.Lock()
	if s.data != "" {
		n := copy(p, s.data)
		s.data = s.data[n:]
		s.mu.Unlock()
		return n, nil
	}
	s.mu.Unlock()
	select {
	case <-s.done:
		return 0, io.ErrClosedPipe
	case <-time.After(10 * time.Second):
		return 0, io.EOF
	}
}

func (s *stallReadCloser) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}

func TestTieredReaderFirstByteTimeout(t *testing.T) {
	limits := TieredStreamTimeouts{FirstByte: 30 * time.Millisecond, Idle: time.Second}
	body := newStallReadCloser("")
	r := NewTieredStreamTimeoutReader(body, limits)
	defer r.Close()
	_, err := r.Read(make([]byte, 16))
	if err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v, want tiered timeout", err)
	}
	var tte *TieredTimeoutError
	if !errors.As(err, &tte) || tte.Reason != StreamTimeoutFirstByte {
		t.Fatalf("err=%#v, want first_byte", err)
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("err=%v must satisfy net.Error.Timeout for generic retry gates", err)
	}
	if ClassifyLLMError(err) != LLMErrorStreamTimeout {
		t.Fatalf("class=%q, want stream_timeout", ClassifyLLMError(err))
	}
	if !strings.Contains(err.Error(), "llm_timeout") {
		t.Fatalf("text missing llm_timeout: %v", err)
	}
}

func TestTieredReaderIdleTimeoutAfterPayload(t *testing.T) {
	limits := TieredStreamTimeouts{FirstByte: time.Second, Idle: 30 * time.Millisecond}
	body := newStallReadCloser("data: x\n\n")
	r := NewTieredStreamTimeoutReader(body, limits)
	defer r.Close()
	buf := make([]byte, 64)
	if _, err := r.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	_, err := r.Read(buf)
	if err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v, want tiered timeout", err)
	}
	var tte *TieredTimeoutError
	if !errors.As(err, &tte) || tte.Reason != StreamTimeoutIdle {
		t.Fatalf("err=%#v, want idle", err)
	}
	if ClassifyLLMError(err) != LLMErrorStreamIdle {
		t.Fatalf("class=%q, want stream_idle", ClassifyLLMError(err))
	}
}

func TestTieredReaderTracksProgressNotWallClock(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		for i := 0; i < 10; i++ {
			if _, err := pw.Write([]byte("data: x\n\n")); err != nil {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		_ = pw.Close()
	}()
	// The stream runs for ~150ms, more than three idle windows, but each
	// payload arrives inside the idle bound: an active stream must not be cut
	// by wall-clock duration.
	limits := TieredStreamTimeouts{FirstByte: 30 * time.Millisecond, Idle: 45 * time.Millisecond}
	r := NewTieredStreamTimeoutReader(pr, limits)
	defer r.Close()
	buf := make([]byte, 64)
	total := 0
	for {
		n, err := r.Read(buf)
		total += n
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("active stream was cut: %v", err)
		}
	}
	if total == 0 {
		t.Fatal("no payload read")
	}
}

func TestReadAllWithStreamLivenessIdleTimeout(t *testing.T) {
	priorIdle := SSEIdleTimeout
	SSEIdleTimeout = 80 * time.Millisecond
	t.Cleanup(func() { SSEIdleTimeout = priorIdle })

	body := newStallReadCloser(`{"choices":[`)
	started := time.Now()
	raw, err := readAllWithStreamLiveness(body, 1024)
	if err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v raw=%q, want tiered idle timeout", err, raw)
	}
	if string(raw) != `{"choices":[` {
		t.Fatalf("raw=%q, want the partial body read before the stall", raw)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("elapsed=%s, want idle timeout rather than wall-clock wait", elapsed)
	}
}

func TestDefaultTieredStreamTimeoutsAndNextDeadline(t *testing.T) {
	got := DefaultTieredStreamTimeouts()
	if got.FirstByte != StreamFirstByteTimeout || got.Idle != StreamIdleTimeoutLimit {
		t.Fatalf("defaults: %+v", got)
	}
	priorIdle := SSEIdleTimeout
	SSEIdleTimeout = 5 * time.Second
	got = DefaultTieredStreamTimeouts()
	SSEIdleTimeout = priorIdle
	if got.FirstByte != 5*time.Second || got.Idle != 5*time.Second {
		t.Fatalf("shrunk defaults: %+v", got)
	}
	limits := TieredStreamTimeouts{FirstByte: 60 * time.Second, Idle: 60 * time.Second}
	remaining, reason, dur := StreamTierNextDeadline(time.Unix(10, 0), time.Unix(0, 0), false, time.Time{}, limits)
	if reason != StreamTimeoutFirstByte || dur != 60*time.Second || remaining != 50*time.Second {
		t.Fatalf("first-byte deadline: remaining=%v reason=%q dur=%v", remaining, reason, dur)
	}
	remaining, reason, dur = StreamTierNextDeadline(time.Unix(110, 0), time.Unix(0, 0), true, time.Unix(100, 0), limits)
	if reason != StreamTimeoutIdle || dur != 60*time.Second || remaining != 50*time.Second {
		t.Fatalf("idle deadline: remaining=%v reason=%q dur=%v", remaining, reason, dur)
	}
}

func TestClassifyLLMErrorTextTieredTimeout(t *testing.T) {
	if got := ClassifyLLMErrorText("llm_timeout: first token timeout after 1m0s: read tcp"); got != LLMErrorStreamTimeout {
		t.Fatalf("class=%q, want stream_timeout", got)
	}
	if got := ClassifyLLMErrorText("llm_timeout: stream idle timeout after 1m0s: read tcp"); got != LLMErrorStreamIdle {
		t.Fatalf("class=%q, want stream_idle", got)
	}
}
