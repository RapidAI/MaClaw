package remote

import (
	"context"
	"strings"
)

// The wait notices the SSH manager appends when a wait gives up. They carry
// the physical evidence: an interrupt that reached the remote command and a
// prompt that came back are different facts from a shell that never
// returned.
const (
	// SSHWaitTimeoutNotice is the prefix every timeout notice carries.
	SSHWaitTimeoutNotice = "[maclaw] 命令执行超时"
	// SSHWaitTimeoutShellBusyNotice is appended when a wait times out and the
	// shell prompt does not return after Ctrl+C. Callers must not send another
	// command into that session.
	SSHWaitTimeoutShellBusyNotice = "[maclaw] 命令执行超时，中断后 shell 仍未返回"
	// SSHWaitTimeoutInterruptedNotice is appended when the interrupt reached
	// the remote command and the shell prompt came back afterwards.
	SSHWaitTimeoutInterruptedNotice = "[maclaw] 命令执行超时，已发送 Ctrl+C 中断"
	// SSHWaitTimeoutInterruptedNoOutputNotice is the same, with nothing
	// captured before the interrupt.
	SSHWaitTimeoutInterruptedNoOutputNotice = "[maclaw] 命令执行超时（无输出），已发送 Ctrl+C 中断"
)

// SSHCommandOutcome is the physical classification of one remote command
// attempt. It describes what happened to the command, not what a caller
// decided to call it.
//
// The classification is shared on purpose: the desktop host and the headless
// host run the same wait implementation, so the same physical event must
// produce the same classification on both. A host that renames its error
// codes cannot be the judge here — the evidence is.
type SSHCommandOutcome int

const (
	// SSHOutcomeSettled means the command ran and its result is known.
	SSHOutcomeSettled SSHCommandOutcome = iota
	// SSHOutcomeNotStarted means the command never left the host.
	SSHOutcomeNotStarted
	// SSHOutcomeInterrupted means the host sent Ctrl+C and the shell prompt
	// came back: the command was stopped, so its outcome is settled even
	// though the command did not succeed.
	SSHOutcomeInterrupted
	// SSHOutcomeUnobserved means nobody can tell whether the command ran.
	SSHOutcomeUnobserved
)

// String names the classification for logs and test failures.
func (o SSHCommandOutcome) String() string {
	switch o {
	case SSHOutcomeSettled:
		return "settled"
	case SSHOutcomeNotStarted:
		return "not_started"
	case SSHOutcomeInterrupted:
		return "interrupted"
	case SSHOutcomeUnobserved:
		return "unobserved"
	default:
		return "unknown"
	}
}

// ClassifySSHWaitOutcome reads the evidence a wait produced and says what
// physically happened to the remote command.
//
// The wait manager interrupts the remote command when its deadline expires
// and reports that in the captured output. Two different facts hide behind
// one timeout: the interrupt reached the command and the prompt came back
// (the command was stopped — settled), or the shell never returned (the
// command may still be running — unobserved). A host that reads only the
// deadline cannot tell them apart, and a host that tells them apart by the
// name of its error code will eventually align two different events.
//
// waitErr is the wait context's error. context.DeadlineExceeded means the
// deadline expired; cancellation is not a deadline and says nothing about
// the command, so each host keeps its own cancellation semantics.
func ClassifySSHWaitOutcome(lines []string, status SessionStatus, waitErr error) (SSHCommandOutcome, string) {
	output := strings.TrimSpace(strings.Join(lines, "\n"))
	if status == SessionExited || status == SessionError {
		// The command was written before the session ended, so whether it
		// ran is no longer observable.
		return SSHOutcomeUnobserved, output
	}
	if strings.Contains(output, SSHWaitTimeoutShellBusyNotice) {
		// The interrupt was sent but the shell never came back: the remote
		// command may still be running.
		return SSHOutcomeUnobserved, output
	}
	if strings.Contains(output, SSHWaitTimeoutNotice) {
		// The interrupt reached the command and the prompt came back.
		return SSHOutcomeInterrupted, output
	}
	if waitErr == context.DeadlineExceeded && output == "" {
		// The deadline expired and the wait produced no evidence at all.
		// The manager sends an interrupt before it gives up, so this is a
		// command that was stopped without a captured tail.
		return SSHOutcomeInterrupted, output
	}
	return SSHOutcomeSettled, output
}
