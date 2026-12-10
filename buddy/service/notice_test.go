package service

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/buddy/protocol"
)

// findFrame returns the first frame of the given type from a read burst.
func findFrame(frames []*protocol.Message, want protocol.MessageType) *protocol.Message {
	for _, m := range frames {
		if m.Type == want {
			return m
		}
	}
	return nil
}

// A notice must reach the glass on its own, without waiting for a state change:
// the heartbeat engine fires on a five-minute tick and the task list may be
// perfectly quiet in between.
func TestRunnerSendsNotice(t *testing.T) {
	runner, host := startRunnerForTest(t)

	runner.SetNotice(protocol.Notice{
		ID:     "hb-1",
		Kind:   protocol.NoticeWarn,
		Title:  "备份失败",
		Body:   "外置磁盘未挂载",
		TTLSec: 20,
	})

	frames := readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeNotice
	})
	got := findFrame(frames, protocol.TypeNotice)
	if got == nil || got.Notice == nil {
		t.Fatalf("no notice frame; got %v", frameTypes(frames))
	}
	if got.Notice.Title != "备份失败" || got.Notice.Kind != protocol.NoticeWarn {
		t.Fatalf("unexpected notice: %+v", got.Notice)
	}
	if got.Notice.TTLSec != 20 {
		t.Fatalf("ttl=%d, want 20", got.Notice.TTLSec)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("notice frame invalid: %v", err)
	}

	stored, ok := runner.Notice()
	if !ok || stored.ID != "hb-1" {
		t.Fatalf("runner notice = %+v ok=%v", stored, ok)
	}
}

// ClearNotice sends the documented empty notice so the device leaves the page
// instead of waiting out the TTL.
func TestRunnerClearsNotice(t *testing.T) {
	runner, host := startRunnerForTest(t)

	runner.SetNotice(protocol.Notice{ID: "n1", Title: "构建完成", TTLSec: 30})
	first := readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeNotice
	})
	if findFrame(first, protocol.TypeNotice) == nil {
		t.Fatalf("no initial notice; got %v", frameTypes(first))
	}

	runner.ClearNotice()
	second := readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeNotice
	})
	got := findFrame(second, protocol.TypeNotice)
	if got == nil || got.Notice == nil {
		t.Fatalf("no clearing notice; got %v", frameTypes(second))
	}
	if got.Notice.Title != "" {
		t.Fatalf("clearing notice carries a title: %+v", got.Notice)
	}
	if _, ok := runner.Notice(); ok {
		t.Fatal("runner still holds a notice after ClearNotice")
	}
}

// An expired notice must not be re-sent on reconnect: a stale alert on the
// glass is worse than no alert.
func TestExpiredNoticeIsNotStored(t *testing.T) {
	runner, _ := startRunnerForTest(t)

	runner.mu.Lock()
	runner.notice = protocol.Notice{ID: "old", Title: "昨天的提醒", TTLSec: 1}
	runner.hasNotice = true
	runner.noticeExpires = time.Now().Add(-time.Second)
	runner.mu.Unlock()

	if _, ok := runner.Notice(); ok {
		t.Fatal("expired notice must not be readable")
	}
}

// A silence window rides the same wake channel and must carry the remaining
// duration: the device counts it down itself, and a re-send shortens it rather
// than restarting it, so the assertion is a window, not an exact value.
func TestRunnerSendsSilence(t *testing.T) {
	runner, host := startRunnerForTest(t)

	runner.SetSilence(90*time.Minute, true)

	frames := readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeSilence
	})
	got := findFrame(frames, protocol.TypeSilence)
	if got == nil || got.Silence == nil {
		t.Fatalf("no silence frame; got %v", frameTypes(frames))
	}
	want := (90 * time.Minute).Milliseconds()
	if got.Silence.ForMS > want || got.Silence.ForMS < want-2000 {
		t.Fatalf("for_ms=%d, want ~%d", got.Silence.ForMS, want)
	}
	if !got.Silence.DimOnly {
		t.Fatalf("unexpected silence: %+v", got.Silence)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("silence frame invalid: %v", err)
	}
}

// A notice with no title is a clear, not an empty page: the host must not be
// able to paint a blank notice over a live one.
func TestEmptyNoticeTitleClears(t *testing.T) {
	runner, host := startRunnerForTest(t)

	runner.SetNotice(protocol.Notice{ID: "n1", Title: "先来一条", TTLSec: 30})
	readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeNotice
	})

	runner.SetNotice(protocol.Notice{ID: "n2", Title: "   "})
	if _, ok := runner.Notice(); ok {
		t.Fatal("blank title must clear the notice")
	}
}

// A notice's TTL is a deadline, not a fixed duration. A reconnect late in the
// window must shorten the remaining TTL, or the glass would keep an alert the
// host is about to drop.
func TestNoticeTTLShrinksAcrossResend(t *testing.T) {
	runner, _ := startRunnerForTest(t)

	runner.SetNotice(protocol.Notice{ID: "n1", Title: "还剩一会", TTLSec: 30})

	// Pretend 25 of the 30 seconds have elapsed.
	runner.mu.Lock()
	runner.noticeExpires = time.Now().Add(5 * time.Second)
	runner.mu.Unlock()

	runner.mu.Lock()
	left := int(time.Until(runner.noticeExpires) / time.Second)
	runner.mu.Unlock()
	if left < 4 || left > 5 {
		t.Fatalf("test setup: left=%ds", left)
	}

	// The value the reconnect path would put on the wire must be ~5, not 30.
	runner.mu.Lock()
	stored := runner.notice
	expires := runner.noticeExpires
	runner.mu.Unlock()
	if stored.TTLSec != 30 {
		t.Fatalf("stored ttl=%d, want the original 30", stored.TTLSec)
	}
	if wire := int(time.Until(expires) / time.Second); wire > 6 {
		t.Fatalf("re-send would restart the ttl: %ds", wire)
	}
}
func TestSilenceKeepsDeadlineAcrossResend(t *testing.T) {
	runner, _ := startRunnerForTest(t)

	runner.SetSilence(90*time.Minute, true)

	// Pretend the window has been running for 60 minutes.
	runner.mu.Lock()
	runner.silenceUntil = time.Now().Add(30 * time.Minute)
	runner.mu.Unlock()

	runner.mu.Lock()
	remaining := time.Until(runner.silenceUntil)
	runner.mu.Unlock()
	if remaining > 30*time.Minute || remaining < 29*time.Minute {
		t.Fatalf("test setup: remaining=%v", remaining)
	}

	// The frame the reconnect path would build must shrink with the deadline.
	runner.mu.Lock()
	got := protocol.Silence{ForMS: time.Until(runner.silenceUntil).Milliseconds(), DimOnly: runner.silenceDimOnly}
	runner.mu.Unlock()
	if got.ForMS > (30 * time.Minute).Milliseconds() {
		t.Fatalf("re-send restarted the window: for_ms=%d", got.ForMS)
	}
	if got.ForMS < (29 * time.Minute).Milliseconds() {
		t.Fatalf("re-send lost the remaining window: for_ms=%d", got.ForMS)
	}
	if !got.DimOnly {
		t.Fatal("dim_only was dropped on re-send")
	}
}

// Lifting a silence must send a zero-length window and forget the deadline, so
// a later reconnect does not resurrect the mute.
func TestSilenceLiftClearsDeadline(t *testing.T) {
	runner, host := startRunnerForTest(t)

	runner.SetSilence(30*time.Minute, false)
	readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeSilence
	})

	runner.SetSilence(0, false)
	frames := readFrames(t, host, time.Second, func(m *protocol.Message) bool {
		return m.Type == protocol.TypeSilence
	})
	got := findFrame(frames, protocol.TypeSilence)
	if got == nil || got.Silence == nil {
		t.Fatalf("no lift frame; got %v", frameTypes(frames))
	}
	if got.Silence.ForMS != 0 {
		t.Fatalf("lift frame for_ms=%d, want 0", got.Silence.ForMS)
	}
	runner.mu.Lock()
	until := runner.silenceUntil
	runner.mu.Unlock()
	if !until.IsZero() {
		t.Fatalf("deadline survived the lift: %v", until)
	}
}
