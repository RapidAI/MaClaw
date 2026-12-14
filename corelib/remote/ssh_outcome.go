package remote

import (
	"context"
	"errors"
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
	// SSHWaitDeadlinePromptBackNotice is appended when the wait gave up at
	// the deadline but the shell prompt was already back: the command ended
	// on its own and no interrupt was sent.
	//
	// It exists so the wait keeps its promise that every give-up leaves a
	// notice. Without it the deadline path looked exactly like a command
	// that finished, and "no notice" stopped meaning "the wait saw a
	// completion signal".
	SSHWaitDeadlinePromptBackNotice = "[maclaw] 等待期限到达，shell prompt 已返回（未发送中断）"
)

// SSHCommandOutcome is the physical classification of one remote command
// attempt. It describes what happened to the command, not what a caller
// decided to call it.
//
// The classification is shared on purpose: the desktop host and the headless
// host run the same wait implementation, so the same physical event must
// produce the same classification on both. A host that renames its error
// codes cannot be the judge here — the evidence is.
//
// There is no "not started" class here. Whether the command ever left the
// host is decided before the wait, by the caller that writes it; a wait
// cannot tell it, and a class nobody can produce is a trap for the next
// host that maps it.
type SSHCommandOutcome int

const (
	// SSHOutcomeUnobserved means nobody can tell whether the command ran.
	// It is the zero value on purpose: a caller that forgets to read an
	// outcome must not read it as "finished".
	SSHOutcomeUnobserved SSHCommandOutcome = iota
	// SSHOutcomeSettled means the command ran and its result is known.
	SSHOutcomeSettled
	// SSHOutcomeInterrupted means the host sent Ctrl+C and the shell prompt
	// came back: the command was stopped, so its outcome is settled even
	// though the command did not succeed.
	SSHOutcomeInterrupted
)

// String names the classification for logs and test failures.
func (o SSHCommandOutcome) String() string {
	switch o {
	case SSHOutcomeSettled:
		return "settled"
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
// The wait implementation is the authority on what happened: it appends a
// notice to the captured text whenever it gives up, so the absence of a
// notice means the wait saw a completion signal. Two different facts hide
// behind one timeout: the interrupt reached the command and the prompt came
// back (the command was stopped — settled), or the shell never returned (the
// command may still be running — unobserved). A host that reads only the
// deadline cannot tell them apart, and a host that tells them apart by the
// name of its error code will eventually align two different events.
//
// The notices are read from the tail of the captured text, because the wait
// appends them last, and only when the tail is the notice itself: a command
// that prints the notice text inside a longer line must not be able to steer
// the classification.
//
// waitErr is the wait context's error. A cancellation is not a deadline and
// says nothing about the command, so each host keeps its own cancellation
// semantics; the captured text is handed back as it is.
func ClassifySSHWaitOutcome(lines []string, status SessionStatus, waitErr error) (SSHCommandOutcome, string) {
	output := strings.TrimSpace(strings.Join(lines, "\n"))
	if status == SessionExited || status == SessionError {
		// The command was written before the session ended, so whether it
		// ran is no longer observable.
		return SSHOutcomeUnobserved, output
	}
	if waitErr != nil && !errors.Is(waitErr, context.DeadlineExceeded) {
		// The caller cancelled the wait. The command may still be running,
		// but the host that owns the turn decides what a cancellation means
		// for it, so the text is returned without a verdict here.
		return SSHOutcomeSettled, output
	}
	tail := lastCapturedLine(lines)
	switch tail {
	case SSHWaitTimeoutShellBusyNotice:
		// The interrupt was sent but the shell never came back: the remote
		// command may still be running.
		return SSHOutcomeUnobserved, output
	case SSHWaitTimeoutInterruptedNotice, SSHWaitTimeoutInterruptedNoOutputNotice:
		// The interrupt reached the command and the prompt came back.
		return SSHOutcomeInterrupted, output
	case SSHWaitDeadlinePromptBackNotice:
		// The deadline arrived and the shell prompt was already back, so the
		// wait gave up without sending an interrupt. The red line: a deadline
		// without an interrupt must not read as settled — the command may
		// still be running on the remote host.
		return SSHOutcomeUnobserved, output
	}
	// No notice: the wait saw a completion signal. The wait records a
	// notice whenever it gives up, so this is not a deadline that expired
	// without evidence — it is a command that finished.
	return SSHOutcomeSettled, output
}

// lastCapturedLine returns the last non-empty line the wait captured.
func lastCapturedLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}
