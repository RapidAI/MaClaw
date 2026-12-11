package tool

import (
	"context"
	"os/exec"
	"time"
)

// commandReapWindow is how long a stop request is given to make the process
// exit. A process still alive after this window was not stopped.
var commandReapWindow = 5 * time.Second

// CommandSurvivedContext means the wait context ended, the process tree was
// asked to stop, and the process was still alive when that wait gave up.
// It is not an exit status. Callers must not report it as a finished command.
type CommandSurvivedContext struct {
	Cause error
}

func (e *CommandSurvivedContext) Error() string {
	if e == nil || e.Cause == nil {
		return "command still running after context ended"
	}
	return "command still running after context ended: " + e.Cause.Error()
}

func (e *CommandSurvivedContext) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// PrepareCommandForTreeKill configures cmd so TerminateCommandTree can stop
// shell children started by the command when the context is cancelled.
func PrepareCommandForTreeKill(cmd *exec.Cmd) {
	prepareCommandForTreeKill(cmd)
}

// WaitCommandWithContext waits for cmd and kills the process tree if ctx ends.
// exec.CommandContext only kills the direct child on some platforms, leaving
// shell grandchildren such as ssh.exe alive and waiting for input.
// A process that is still alive after the reap window is reported as ctx's
// error. WaitCommandThrough keeps waiting instead of treating that as an exit.
func WaitCommandWithContext(ctx context.Context, cmd *exec.Cmd) error {
	return waitCommand(ctx, nil, cmd, false)
}

// WaitCommandThrough waits for cmd. When ctx ends it asks the process tree to
// stop. If the process exits, that stop is the result (a deadline or a
// cancel). If the process is still alive, the deadline did not stop the work:
// the wait continues on follow until the process exits or follow ends.
// The process exit is then the result. A deadline that left the process
// running is not returned as the command's outcome.
func WaitCommandThrough(ctx, follow context.Context, cmd *exec.Cmd) error {
	return waitCommand(ctx, follow, cmd, true)
}

func waitCommand(ctx, follow context.Context, cmd *exec.Cmd, followSurvivors bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stopCommandTree(cmd)
	select {
	case err := <-done:
		// The budget ended first. Two contracts live here:
		//   - The legacy wait reports the deadline or the cancel. Its callers
		//     bound the command and treat the bound as the outcome; a command
		//     that happened to exit cleanly inside the reap window must not
		//     turn a cancelled turn into a success.
		//   - The follow wait reports the exit. There the budget only asked
		//     the tree to stop, and the process did stop: the exit is the
		//     result, and a non-zero exit after the stop is the stop.
		if ctx.Err() != nil && !followSurvivors {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	case <-time.After(commandReapWindow):
	}
	if !followSurvivors || follow == nil || follow.Err() != nil {
		if followSurvivors {
			cause := ctx.Err()
			if follow != nil && follow.Err() != nil {
				cause = follow.Err()
			}
			return &CommandSurvivedContext{Cause: cause}
		}
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-follow.Done():
		stopCommandTree(cmd)
		select {
		case err := <-done:
			if err == nil {
				return nil
			}
			return follow.Err()
		case <-time.After(commandReapWindow):
			return &CommandSurvivedContext{Cause: follow.Err()}
		}
	}
}

// stopCommandTree is the stop used by a wait. Tests replace it to leave a
// process alive after its budget ends.
var stopCommandTree = TerminateCommandTree

// TerminateCommandTree stops cmd and descendants best-effort.
func TerminateCommandTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	terminateCommandTree(cmd)
	_ = cmd.Process.Kill()
}
