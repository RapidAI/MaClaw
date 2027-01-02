package desktopd

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// redroidADBShellProc owns one running `adb -s <serial> shell` process and
// reaps it in a dedicated waiter goroutine so `alive()` is race-free and
// `kill()` can safely interrupt a blocked stdin write from context cancellation.
type redroidADBShellProc struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	done     chan struct{}
	killOnce sync.Once
	killHook func() // optional test hook called by kill()
}

func (p *redroidADBShellProc) alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *redroidADBShellProc) kill() {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		if p.killHook != nil {
			p.killHook()
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
	})
}

func (p *redroidADBShellProc) closeAndWait() {
	if p == nil {
		return
	}
	p.kill()
	if p.done != nil {
		<-p.done
	}
}

// redroidADBShell keeps one persistent `adb -s <serial> shell` stdin pipe per
// device serial so live H.264 tap/swipe/key/text events skip host adb process
// fork and adbd shell startup overhead on every gesture.
type redroidADBShell struct {
	mu      sync.Mutex
	proc    *redroidADBShellProc
	buf     []byte
	startFn func(serial string) (*redroidADBShellProc, error)
}

func (sh *redroidADBShell) write(ctx context.Context, serial, line string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	serial = strings.TrimSpace(serial)
	if serial == "" || strings.HasPrefix(serial, "-") {
		return fmt.Errorf("%w: invalid adb serial", ErrInvalid)
	}
	if line == "" || strings.ContainsAny(line, "\r\n\x00") {
		return fmt.Errorf("%w: invalid adb shell input line", ErrInvalid)
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()

	reused := false
	if sh.proc != nil && sh.proc.alive() {
		reused = true
	} else {
		if err := sh.openLocked(serial); err != nil {
			return err
		}
	}

	err := sh.writeLineLocked(ctx, line)
	if err != nil && reused && ctx.Err() == nil {
		// The previously open shell died between events (e.g. adbd restart or
		// broken pipe). Reopen once so the gesture still uses the fast path.
		sh.closeLocked()
		if openErr := sh.openLocked(serial); openErr != nil {
			return err
		}
		err = sh.writeLineLocked(ctx, line)
	}
	if err != nil {
		sh.closeLocked()
		return err
	}
	return nil
}

func (sh *redroidADBShell) writeLineLocked(ctx context.Context, line string) error {
	proc := sh.proc
	if proc == nil || proc.stdin == nil {
		return io.ErrClosedPipe
	}
	sh.buf = append(sh.buf[:0], line...)
	sh.buf = append(sh.buf, '\n')

	// Interrupt a blocked stdin write immediately when ctx expires so the
	// caller cannot leak a goroutine holding sh.mu.
	stop := context.AfterFunc(ctx, proc.kill)
	defer stop()

	if _, err := proc.stdin.Write(sh.buf); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	return nil
}

func (sh *redroidADBShell) openLocked(serial string) error {
	sh.closeLocked()
	start := sh.startFn
	if start == nil {
		start = defaultStartRedroidADBShell
	}
	proc, err := start(serial)
	if err != nil {
		return err
	}
	sh.proc = proc
	return nil
}

func (sh *redroidADBShell) close() {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.closeLocked()
}

func (sh *redroidADBShell) closeLocked() {
	if sh.proc != nil {
		sh.proc.closeAndWait()
		sh.proc = nil
	}
}

func defaultStartRedroidADBShell(serial string) (*redroidADBShellProc, error) {
	cmd := exec.Command("adb", "-s", serial, "shell")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	return &redroidADBShellProc{
		cmd:   cmd,
		stdin: stdin,
		done:  done,
	}, nil
}

var (
	redroidShellsMu sync.Mutex
	redroidShells   = map[string]*redroidADBShell{}
)

func redroidShellFor(serial string) *redroidADBShell {
	redroidShellsMu.Lock()
	defer redroidShellsMu.Unlock()
	sh, ok := redroidShells[serial]
	if !ok {
		sh = &redroidADBShell{}
		redroidShells[serial] = sh
	}
	return sh
}

func closeRedroidShell(serial string) {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return
	}
	redroidShellsMu.Lock()
	sh := redroidShells[serial]
	delete(redroidShells, serial)
	redroidShellsMu.Unlock()
	if sh != nil {
		sh.close()
	}
}

// redroidShellInputLine extracts the `input ...` shell command from
// RedroidADBArgs(port, "shell", "input", ...).
func redroidShellInputLine(adbArgs []string) (string, bool) {
	if len(adbArgs) < 3 || adbArgs[0] != "adb" {
		return "", false
	}
	for i, arg := range adbArgs[1:] {
		idx := i + 1
		if arg == "shell" && idx+1 < len(adbArgs) {
			line := strings.Join(adbArgs[idx+1:], " ")
			if line == "" || strings.ContainsAny(line, "\r\n\x00") {
				return "", false
			}
			return line, true
		}
	}
	return "", false
}
