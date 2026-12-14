package remote

import (
	"context"
	"testing"
)

// The taxonomy both hosts read: one physical event, one classification.
//
// The rows are the events the wait manager can produce (corelib/remote
// ssh_manager.go): the session ended, the interrupt reached the command and
// the prompt came back, the interrupt was sent but the shell never came
// back, and the command simply produced its output.
func TestClassifySSHWaitOutcome(t *testing.T) {
	cases := []struct {
		name    string
		lines   []string
		status  SessionStatus
		waitErr error
		want    SSHCommandOutcome
	}{
		{
			name:   "the session ended after the command was written",
			lines:  []string{"partial output"},
			status: SessionExited,
			want:   SSHOutcomeUnobserved,
		},
		{
			name:    "the interrupt reached the command and the prompt came back",
			lines:   []string{SSHWaitTimeoutInterruptedNotice},
			status:  SessionRunning,
			waitErr: context.DeadlineExceeded,
			want:    SSHOutcomeInterrupted,
		},
		{
			name:    "the interrupt reached the command and nothing was captured",
			lines:   []string{SSHWaitTimeoutInterruptedNoOutputNotice},
			status:  SessionRunning,
			waitErr: context.DeadlineExceeded,
			want:    SSHOutcomeInterrupted,
		},
		{
			name:    "the interrupt was sent but the shell never came back",
			lines:   []string{SSHWaitTimeoutShellBusyNotice},
			status:  SessionRunning,
			waitErr: context.DeadlineExceeded,
			want:    SSHOutcomeUnobserved,
		},
		{
			name:    "the deadline expired without any evidence",
			status:  SessionRunning,
			waitErr: context.DeadlineExceeded,
			want:    SSHOutcomeInterrupted,
		},
		{
			name:   "the command produced its output",
			lines:  []string{"uptime", "load average"},
			status: SessionRunning,
			want:   SSHOutcomeSettled,
		},
		{
			name:   "a cancellation says nothing about the command",
			lines:  []string{"partial output"},
			status: SessionRunning,
			want:   SSHOutcomeSettled,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := ClassifySSHWaitOutcome(tc.lines, tc.status, tc.waitErr)
			if got != tc.want {
				t.Fatalf("outcome = %v, want %v", got, tc.want)
			}
		})
	}
}

// The red line: a wait that gave up without the interrupt reaching the
// command must never read as a finished command. A host that treats it as
// finished invites the model to run the same remote command again while the
// first one is still running.
func TestClassifySSHWaitOutcomeNeverSettlesAnUnobservedCommand(t *testing.T) {
	got, _ := ClassifySSHWaitOutcome([]string{SSHWaitTimeoutShellBusyNotice}, SessionRunning, context.DeadlineExceeded)
	if got == SSHOutcomeSettled || got == SSHOutcomeInterrupted {
		t.Fatalf("an unobserved command must not read as finished, got %v", got)
	}
	got, _ = ClassifySSHWaitOutcome([]string{"partial"}, SessionError, nil)
	if got == SSHOutcomeSettled || got == SSHOutcomeInterrupted {
		t.Fatalf("a command whose session ended must not read as finished, got %v", got)
	}
}
