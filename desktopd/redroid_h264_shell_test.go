package desktopd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeShellWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	writeFn func(p []byte) (int, error)
	closed  atomic.Bool
}

func (w *fakeShellWriter) Write(p []byte) (int, error) {
	if w.writeFn != nil {
		return w.writeFn(p)
	}
	if w.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *fakeShellWriter) Close() error {
	w.closed.Store(true)
	return nil
}

func (w *fakeShellWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestRedroidShellInputLine(t *testing.T) {
	args := []string{"adb", "-s", "127.0.0.1:5555", "shell", "input", "tap", "100", "200"}
	got, ok := redroidShellInputLine(args)
	if !ok || got != "input tap 100 200" {
		t.Fatalf("got=%q ok=%v", got, ok)
	}
	for _, bad := range [][]string{
		{"-s", "127.0.0.1:5555", "shell", "input", "tap", "1", "2"},
		{"adb", "-s", "127.0.0.1:5555", "devices"},
		{"adb", "-s", "127.0.0.1:5555", "shell"},
		{"adb", "-s", "127.0.0.1:5555", "shell", "input", "text", "a\nb"},
		{"adb", "-s", "127.0.0.1:5555", "shell", "input", "text", "a\rb"},
		{"adb", "-s", "127.0.0.1:5555", "shell", "input", "text", "a\x00b"},
	} {
		if _, ok := redroidShellInputLine(bad); ok {
			t.Fatalf("expected args %q to be rejected", bad)
		}
	}
}

func TestRedroidADBShellReuseAndReopenOnDeadProc(t *testing.T) {
	var starts int
	var writers []*fakeShellWriter
	var dones []chan struct{}
	sh := &redroidADBShell{
		startFn: func(serial string) (*redroidADBShellProc, error) {
			starts++
			w := &fakeShellWriter{}
			done := make(chan struct{})
			writers = append(writers, w)
			dones = append(dones, done)
			return &redroidADBShellProc{
				stdin: w,
				done:  done,
				killHook: func() {
					_ = w.Close()
					select {
					case <-done:
					default:
						close(done)
					}
				},
			}, nil
		},
	}
	defer sh.close()

	ctx := context.Background()
	if err := sh.write(ctx, "127.0.0.1:5555", "input tap 1 2"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := sh.write(ctx, "127.0.0.1:5555", "input tap 3 4"); err != nil {
		t.Fatalf("second write: %v", err)
	}
	if starts != 1 {
		t.Fatalf("expected 1 start, got %d", starts)
	}
	if got := writers[0].String(); got != "input tap 1 2\ninput tap 3 4\n" {
		t.Fatalf("unexpected written bytes: %q", got)
	}

	// Simulate the child exiting unexpectedly; next write must reopen cleanly.
	close(dones[0])
	if err := sh.write(ctx, "127.0.0.1:5555", "input tap 5 6"); err != nil {
		t.Fatalf("write after exit: %v", err)
	}
	if starts != 2 {
		t.Fatalf("expected reopen (2 starts), got %d", starts)
	}
	if got := writers[1].String(); got != "input tap 5 6\n" {
		t.Fatalf("unexpected reopened bytes: %q", got)
	}
}

func TestRedroidADBShellRetriesOnceOnBrokenPipe(t *testing.T) {
	var starts int
	var second *fakeShellWriter
	sh := &redroidADBShell{
		startFn: func(serial string) (*redroidADBShellProc, error) {
			starts++
			n := starts
			done := make(chan struct{})
			w := &fakeShellWriter{}
			var calls int
			w.writeFn = func(p []byte) (int, error) {
				calls++
				if n == 1 && calls == 2 {
					return 0, io.ErrClosedPipe
				}
				return w.buf.Write(p)
			}
			if n == 2 {
				second = w
			}
			return &redroidADBShellProc{
				stdin: w,
				done:  done,
				killHook: func() {
					select {
					case <-done:
					default:
						close(done)
					}
				},
			}, nil
		},
	}
	defer sh.close()

	ctx := context.Background()
	if err := sh.write(ctx, "127.0.0.1:5555", "input keyevent 3"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := sh.write(ctx, "127.0.0.1:5555", "input keyevent 4"); err != nil {
		t.Fatalf("second write should reopen and succeed, got %v", err)
	}
	if starts != 2 {
		t.Fatalf("expected 2 starts, got %d", starts)
	}
	if got := second.String(); got != "input keyevent 4\n" {
		t.Fatalf("unexpected bytes on reopened shell: %q", got)
	}
}

func TestRedroidADBShellCancelInterruptsBlockedWrite(t *testing.T) {
	started := make(chan struct{})
	killed := make(chan struct{})
	sh := &redroidADBShell{
		startFn: func(serial string) (*redroidADBShellProc, error) {
			done := make(chan struct{})
			w := &fakeShellWriter{
				writeFn: func(p []byte) (int, error) {
					close(started)
					<-killed
					return 0, io.ErrClosedPipe
				},
			}
			return &redroidADBShellProc{
				stdin: w,
				done:  done,
				killHook: func() {
					select {
					case <-killed:
					default:
						close(killed)
					}
					select {
					case <-done:
					default:
						close(done)
					}
				},
			}, nil
		},
	}
	defer sh.close()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- sh.write(ctx, "127.0.0.1:5555", "input swipe 1 2 3 4 100")
	}()
	<-started
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked write did not abort on context cancellation")
	}
}

func TestCloseRedroidShellRemovesEntry(t *testing.T) {
	const serial = "127.0.0.1:59999"
	closed := false
	sh := redroidShellFor(serial)
	sh.mu.Lock()
	done := make(chan struct{})
	sh.proc = &redroidADBShellProc{
		stdin: &fakeShellWriter{},
		done:  done,
		killHook: func() {
			closed = true
			close(done)
		},
	}
	sh.mu.Unlock()

	closeRedroidShell(serial)
	if !closed {
		t.Fatal("expected shell process to be closed")
	}
	redroidShellsMu.Lock()
	_, exists := redroidShells[serial]
	redroidShellsMu.Unlock()
	if exists {
		t.Fatal("expected serial entry to be deleted from redroidShells")
	}
}

type scriptRedroidH264Conn struct {
	messages []string
	idx      int
}

func (c *scriptRedroidH264Conn) WriteMessage(int, []byte) error   { return nil }
func (c *scriptRedroidH264Conn) SetWriteDeadline(time.Time) error { return nil }
func (c *scriptRedroidH264Conn) Close() error                     { return nil }
func (c *scriptRedroidH264Conn) ReadMessage() (int, []byte, error) {
	if c.idx >= len(c.messages) {
		return 0, nil, io.EOF
	}
	msg := c.messages[c.idx]
	c.idx++
	return 1, []byte(msg), nil
}

func TestRedroidH264ViewOnlyIgnoresInputMessages(t *testing.T) {
	injected := 0
	viewer := &redroidH264Viewer{
		enc: &redroidH264Encoder{view: redroidDisplay{ADBPort: 5555, Width: 1080, Height: 1920}},
		conn: &scriptRedroidH264Conn{
			messages: []string{
				`{"type":"input","events":[{"t":"down","x":0.5,"y":0.5},{"t":"up","x":0.5,"y":0.5}]}`,
				`{"type":"input","events":[{"t":"key","code":"Enter","down":true}]}`,
				`{"type":"release"}`,
			},
		},
		viewOnly:   true,
		pointerSet: true,
		inject:     func(map[string]any) { injected++ },
	}
	viewer.readLoop()
	if injected != 0 {
		t.Fatalf("expected view-only viewer to drop input events, got %d injections", injected)
	}
	if !viewer.pointerSet {
		t.Fatal("expected view-only viewer to ignore release")
	}
}
