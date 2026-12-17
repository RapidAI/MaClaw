package llm

import (
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// stallReadCloser hands out `data` once, then blocks until Close so the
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
	limits := TieredStreamTimeouts{FirstByte: 30 * time.Millisecond, Idle: time.Second, SoftTotal: 5 * time.Second, HardTotal: 10 * time.Second}
	body := newStallReadCloser("")
	r := NewTieredStreamTimeoutReader(body, limits).(io.ReadCloser)
	defer r.Close()
	_, err := r.Read(make([]byte, 16))
	if err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v, want tiered timeout", err)
	}
	var tte *TieredTimeoutError
	if !errors.As(err, &tte) || tte.Reason != StreamTimeoutFirstByte {
		t.Fatalf("err=%#v, want first_byte", err)
	}
	if ClassifyLLMError(err) != LLMErrorStreamTimeout {
		t.Fatalf("class=%q, want stream_timeout", ClassifyLLMError(err))
	}
	if !strings.Contains(err.Error(), "llm_timeout") {
		t.Fatalf("text missing llm_timeout: %v", err)
	}
}

func TestTieredReaderIdleTimeoutAfterPayload(t *testing.T) {
	limits := TieredStreamTimeouts{FirstByte: time.Second, Idle: 30 * time.Millisecond, SoftTotal: 5 * time.Second, HardTotal: 10 * time.Second}
	body := newStallReadCloser("data: x\n\n")
	r := NewTieredStreamTimeoutReader(body, limits).(io.ReadCloser)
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

func TestTieredReaderSoftTotalTimeout(t *testing.T) {
	limits := TieredStreamTimeouts{FirstByte: time.Hour, Idle: time.Hour, SoftTotal: 30 * time.Millisecond, HardTotal: 10 * time.Second}
	body := newStallReadCloser("data: x\n\n")
	r := NewTieredStreamTimeoutReader(body, limits).(io.ReadCloser)
	buf := make([]byte, 64)
	if _, err := r.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	_, err := r.Read(buf)
	if err == nil || !IsTieredStreamTimeoutError(err) {
		t.Fatalf("err=%v, want tiered timeout", err)
	}
	var tte *TieredTimeoutError
	if !errors.As(err, &tte) || tte.Reason != StreamTimeoutTotalSoft {
		t.Fatalf("err=%#v, want total_soft", err)
	}
}

func TestTieredStreamTimeoutsForProviderClampsToConfiguredTotal(t *testing.T) {
	got := TieredStreamTimeoutsForProvider(120)
	if got.HardTotal != 2*time.Minute || got.SoftTotal != 2*time.Minute {
		t.Fatalf("provider 120s: soft=%v hard=%v", got.SoftTotal, got.HardTotal)
	}
	got = TieredStreamTimeoutsForProvider(0)
	if got.FirstByte != StreamFirstByteTimeout || got.Idle != StreamIdleTimeoutLimit || got.SoftTotal != StreamSoftTotalTimeout || got.HardTotal != StreamHardTotalTimeout {
		t.Fatalf("defaults: %+v", got)
	}
	remaining, reason, dur := StreamTierNextDeadline(time.Unix(10, 0), time.Unix(0, 0), false, time.Time{}, TieredStreamTimeouts{FirstByte: 60 * time.Second, Idle: 60 * time.Second, SoftTotal: 300 * time.Second, HardTotal: 600 * time.Second})
	if reason != StreamTimeoutFirstByte || dur != 60*time.Second || remaining != 50*time.Second {
		t.Fatalf("next deadline: remaining=%v reason=%q dur=%v", remaining, reason, dur)
	}
}

func TestClassifyLLMErrorTextTieredTimeout(t *testing.T) {
	if got := ClassifyLLMErrorText("llm_timeout: total (hard) timeout after 10m0s: stream exceeded"); got != LLMErrorStreamTimeout {
		t.Fatalf("class=%q, want stream_timeout", got)
	}
}
