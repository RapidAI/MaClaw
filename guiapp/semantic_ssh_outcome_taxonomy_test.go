package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// The desktop host maps the shared classification onto its own codes: an
// interrupted command is a settled failure ("[system rejected]"), an
// unobserved command is an unknown ("[system unknown]"), and a command that
// never left stays retractable.
//
// The wait helper answers with the raw code; the model-facing text is
// rendered by trustedSSHCommandResult, so the two are checked in turn.
func TestTrustedSSHWaitResultFollowsTheSharedOutcomeTaxonomy(t *testing.T) {
	_, err := trustedSSHWaitResult([]string{remote.SSHWaitTimeoutInterruptedNotice}, remote.SessionRunning, context.DeadlineExceeded, "")
	if err == nil || !strings.Contains(err.Error(), "trusted_ssh_timeout") {
		t.Fatalf("interrupted command error = %v, want a timeout", err)
	}
	if semanticSelectionOutcomeUnknown(trustedSSHCommandResult("", err, 15*time.Second)) {
		t.Fatal("an interrupted command is settled, not unknown")
	}

	_, err = trustedSSHWaitResult([]string{remote.SSHWaitTimeoutShellBusyNotice}, remote.SessionRunning, context.DeadlineExceeded, "")
	if err == nil || !strings.Contains(err.Error(), "trusted_ssh_outcome_unobserved") {
		t.Fatalf("unobserved command error = %v, want an unobserved outcome", err)
	}
	if !semanticSelectionOutcomeUnknown(trustedSSHCommandResult("", err, 15*time.Second)) {
		t.Fatal("an unobserved command must read as unknown")
	}

	settled, err := trustedSSHWaitResult([]string{"uptime"}, remote.SessionRunning, nil, "")
	if err != nil || settled != "uptime" {
		t.Fatalf("settled command = %q, %v", settled, err)
	}
}

// The red line from the desktop side: a command that may still be running
// must not be reported as a finished command.
func TestTrustedSSHOutcomeNeverReadsAsSettledWhenTheCommandMayStillRun(t *testing.T) {
	cases := []struct {
		name   string
		lines  []string
		status remote.SessionStatus
	}{
		{name: "the interrupt was sent but the shell never came back", lines: []string{remote.SSHWaitTimeoutShellBusyNotice}, status: remote.SessionRunning},
		{name: "the deadline arrived with the prompt already back", lines: []string{"ok", "root@host:~#", remote.SSHWaitDeadlinePromptBackNotice}, status: remote.SessionRunning},
		{name: "the session ended", lines: []string{"partial output"}, status: remote.SessionError},
		{name: "the session exited", lines: []string{"partial output"}, status: remote.SessionExited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := trustedSSHWaitResult(tc.lines, tc.status, context.DeadlineExceeded, "")
			if err == nil {
				t.Fatal("an unobserved command must fail")
			}
			if !strings.Contains(err.Error(), "trusted_ssh_outcome_unobserved") {
				t.Fatalf("an unobserved command must carry the unobserved code: %v", err)
			}
			if !semanticSelectionOutcomeUnknown(trustedSSHCommandResult("", err, 15*time.Second)) {
				t.Fatalf("an unobserved command must read as unknown: %v", err)
			}
		})
	}
}

// The wait appends its notice last, so a remote command that prints the
// notice text itself must not be able to steer the classification.
func TestTrustedSSHWaitResultIgnoresNoticeTextInTheCommandOutput(t *testing.T) {
	settled, err := trustedSSHWaitResult([]string{"[maclaw] 命令执行超时", "uptime"}, remote.SessionRunning, context.DeadlineExceeded, "")
	if err != nil {
		t.Fatalf("a command that printed the notice text must not read as a timeout: %v", err)
	}
	if !strings.Contains(settled, "uptime") {
		t.Fatalf("the command output must be kept: %q", settled)
	}
}

// The model-facing text must keep the two readings apart: a settled failure
// is "[system rejected]", an unknown is "[system unknown]".
func TestTrustedSSHCommandResultKeepsSettledAndUnknownApart(t *testing.T) {
	settled := trustedSSHCommandResult("", errors.New("trusted_ssh_timeout"), 15*time.Second)
	if semanticSelectionOutcomeUnknown(settled) {
		t.Fatalf("a timeout must read as settled, got %q", settled)
	}
	unknown := trustedSSHCommandResult("", errors.New("trusted_ssh_outcome_unobserved"), 15*time.Second)
	if !semanticSelectionOutcomeUnknown(unknown) {
		t.Fatalf("an unobserved outcome must read as unknown, got %q", unknown)
	}
}

// An auth failure must not narrow an unknown: an error that also says the
// session went away may still be running on the remote host.
func TestTrustedSSHCommandResultKeepsAuthFailureFromNarrowingUnknown(t *testing.T) {
	got := trustedSSHCommandResult("", errors.New("trusted_ssh_session_disconnected: ssh: no supported methods remain"), 15*time.Second)
	if !semanticSelectionOutcomeUnknown(got) {
		t.Fatalf("an unknown outcome must stay unknown, got %q", got)
	}
}
