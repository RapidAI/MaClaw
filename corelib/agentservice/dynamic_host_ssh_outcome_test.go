package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// The headless host keeps the conservative reading until P1-2 lands: both
// the interrupted command and the unobserved command are recorded as
// unknown, so the grant is consumed and no retry is invited.
//
// The test also pins the red line from the other side: if a future change
// widens the settled set, it has to be a reviewed decision, not a rename.
func TestHostSSHWaitOutcomeCodeKeepsTheConservativeReading(t *testing.T) {
	cases := []struct {
		name    string
		outcome remote.SSHCommandOutcome
		status  remote.SessionStatus
		want    string
		unknown bool
	}{
		{
			name:    "an interrupted command is unknown for now",
			outcome: remote.SSHOutcomeInterrupted,
			status:  remote.SessionRunning,
			want:    "host_ssh_timeout",
			unknown: true,
		},
		{
			name:    "an unobserved command on a live session is unknown",
			outcome: remote.SSHOutcomeUnobserved,
			status:  remote.SessionRunning,
			want:    "host_ssh_outcome_unobserved",
			unknown: true,
		},
		{
			name:    "a session that ended is a disconnect",
			outcome: remote.SSHOutcomeUnobserved,
			status:  remote.SessionExited,
			want:    "host_ssh_session_disconnected",
			unknown: true,
		},
		{
			name:    "a session that failed is a disconnect",
			outcome: remote.SSHOutcomeUnobserved,
			status:  remote.SessionError,
			want:    "host_ssh_session_disconnected",
			unknown: true,
		},
		{
			name:    "a settled command has no failure code",
			outcome: remote.SSHOutcomeSettled,
			status:  remote.SessionRunning,
			want:    "",
		},
		{
			name:    "an outcome this host does not know is not a success",
			outcome: remote.SSHCommandOutcome(99),
			status:  remote.SessionRunning,
			want:    "host_ssh_outcome_unobserved",
			unknown: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hostSSHWaitOutcomeCode(tc.outcome, tc.status)
			if got != tc.want {
				t.Fatalf("code = %q, want %q", got, tc.want)
			}
			if tc.unknown && got != "" && !dynamicHostObservedExternalUnknown(got) {
				t.Fatalf("code %q must stay an unknown outcome", got)
			}
		})
	}
}

// The red line, from the headless host's side: the shared classification
// must never call an unobserved command finished.
func TestHostSSHOutcomeClassificationKeepsTheRedLine(t *testing.T) {
	outcome, _ := remote.ClassifySSHWaitOutcome([]string{remote.SSHWaitTimeoutShellBusyNotice}, remote.SessionRunning, context.DeadlineExceeded)
	if outcome != remote.SSHOutcomeUnobserved {
		t.Fatalf("outcome = %v, want unobserved", outcome)
	}
	if code := hostSSHWaitOutcomeCode(outcome, remote.SessionRunning); code == "" {
		t.Fatal("an unobserved command must carry a failure code")
	}
	// A deadline that expired with the prompt already back is the same
	// physical event: no interrupt was sent, so the command may still be
	// running on the remote host.
	outcome, _ = remote.ClassifySSHWaitOutcome([]string{"ok", "root@host:~#", remote.SSHWaitDeadlinePromptBackNotice}, remote.SessionRunning, context.DeadlineExceeded)
	if outcome != remote.SSHOutcomeUnobserved {
		t.Fatalf("outcome = %v, want unobserved", outcome)
	}
	code := hostSSHWaitOutcomeCode(outcome, remote.SessionRunning)
	if code == "" {
		t.Fatal("a deadline without an interrupt must carry a failure code")
	}
	if !dynamicHostObservedExternalUnknown(code) {
		t.Fatalf("code %q must stay an unknown outcome: the grant is consumed and no retry is invited", code)
	}
}
