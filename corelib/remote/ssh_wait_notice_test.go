package remote

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The wait keeps its promise: every give-up leaves a notice on the last
// captured line.
//
// It used to break that promise on one path — the deadline arrived while the
// shell prompt was already back, so the wait returned without sending an
// interrupt and without writing a notice. That path was indistinguishable
// from a command that finished, so "no notice" stopped meaning "the wait saw
// a completion signal".
//
// The red line: a deadline that expired without an interrupt must never read
// as a settled command — the command may still be running on the remote host.
func TestWaitRecordsWhyItGaveUpAtTheDeadline(t *testing.T) {
	mgr := NewSSHSessionManager(nil)
	s := &SSHManagedSession{
		ID:           "sess-deadline-prompt-back",
		Status:       SessionRunning,
		PreviewLines: []string{"command is still running"},
		CreatedAt:    time.Now(),
	}
	mgr.mu.Lock()
	mgr.sessions[s.ID] = s
	mgr.mu.Unlock()

	// The shell prompt comes back just before the deadline. The wait gives
	// up at the deadline and never sends an interrupt.
	go func() {
		time.Sleep(900 * time.Millisecond)
		s.mu.Lock()
		s.PreviewLines = append(s.PreviewLines, "root@host:~#")
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	lines, _ := mgr.WaitForOutputContext(ctx, s.ID, 0, 1200*time.Millisecond)

	if !strings.Contains(strings.Join(lines, "\n"), SSHWaitDeadlinePromptBackNotice) {
		t.Fatalf("the wait gave up without recording why: %q", lines)
	}
	outcome, _ := ClassifySSHWaitOutcome(lines, SessionRunning, ctx.Err())
	if outcome != SSHOutcomeUnobserved {
		t.Fatalf("outcome = %v, want unobserved: a deadline without an interrupt is not a finished command", outcome)
	}
}

// A command that finished before the deadline is not a give-up: the wait
// returns the output it saw, with no notice, and the command reads as
// settled.
func TestWaitKeepsAFinishedCommandNoticeFree(t *testing.T) {
	mgr := NewSSHSessionManager(nil)
	s := &SSHManagedSession{
		ID:           "sess-finished",
		Status:       SessionRunning,
		PreviewLines: []string{"ok", "root@host:~#"},
		CreatedAt:    time.Now(),
	}
	mgr.mu.Lock()
	mgr.sessions[s.ID] = s
	mgr.mu.Unlock()

	lines, _ := mgr.WaitForOutput(s.ID, 0, 5*time.Second)
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, SSHWaitDeadlinePromptBackNotice) {
		t.Fatalf("a command that finished was recorded as a give-up: %q", joined)
	}
	outcome, _ := ClassifySSHWaitOutcome(lines, SessionRunning, nil)
	if outcome != SSHOutcomeSettled {
		t.Fatalf("outcome = %v, want settled", outcome)
	}
}
