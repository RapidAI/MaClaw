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
		waitErr error
		want    string
		unknown bool
	}{
		{
			name:    "an interrupted command is unknown for now",
			outcome: remote.SSHOutcomeInterrupted,
			waitErr: context.DeadlineExceeded,
			want:    "host_ssh_timeout",
			unknown: true,
		},
		{
			name:    "an unobserved command is unknown",
			outcome: remote.SSHOutcomeUnobserved,
			waitErr: context.DeadlineExceeded,
			want:    "host_ssh_timeout",
			unknown: true,
		},
		{
			name:    "a session that ended without a wait failure is a disconnect",
			outcome: remote.SSHOutcomeUnobserved,
			want:    "host_ssh_session_disconnected",
			unknown: true,
		},
		{
			name:    "a settled command has no failure code",
			outcome: remote.SSHOutcomeSettled,
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hostSSHWaitOutcomeCode(tc.outcome, tc.waitErr)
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
	if code := hostSSHWaitOutcomeCode(outcome, context.DeadlineExceeded); code == "" {
		t.Fatal("an unobserved command must carry a failure code")
	}
}
