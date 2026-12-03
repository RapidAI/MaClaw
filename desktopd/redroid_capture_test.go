package desktopd

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A screencap is stdout only. stderr must not join the PNG, and a trailing
// whitespace byte must survive: PNG and JPEG may legally end in it.
func TestRedroidScreencapKeepsBinaryAndDropsStderr(t *testing.T) {
	png := []byte(redroidTestPNG())
	padded := append(append([]byte(nil), png...), '\n', ' ', '\t')
	var calls []string
	svc := &Service{
		RunHost: func(context.Context, ...string) (string, error) {
			t.Fatal("screencap used the text runner that merges stderr and TrimSpace")
			return "", nil
		},
		RunHostBytes: func(_ context.Context, args ...string) ([]byte, string, error) {
			calls = append(calls, strings.Join(args, " "))
			return padded, "adb: device noise on stderr\n", nil
		},
	}
	raw, err := svc.captureRedroidScreen(context.Background(), 22222)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, padded) {
		t.Fatalf("png mutated: got %d bytes, want %d", len(raw), len(padded))
	}
	if bytes.Contains(raw, []byte("device noise")) {
		t.Fatal("stderr was merged into the screencap")
	}
	if len(calls) != 1 || !strings.Contains(calls[0], "exec-out screencap -p") {
		t.Fatalf("screencap argv %v", calls)
	}
	if strings.Contains(calls[0], "2>&1") || !strings.Contains(calls[0], "-s 127.0.0.1:22222") {
		t.Fatalf("screencap argv %v", calls)
	}

	svc.RunHostBytes = func(context.Context, ...string) ([]byte, string, error) {
		return []byte("not-a-png\n"), "device offline", nil
	}
	_, err = svc.captureRedroidScreen(context.Background(), 22222)
	if err == nil || !strings.Contains(err.Error(), "not a PNG") || !strings.Contains(err.Error(), "device offline") {
		t.Fatalf("non-png error %v", err)
	}
}

// GUI polls and Computer Use shots share one adb serial. Two captures of
// that serial must not overlap; a different serial is not blocked.
func TestRedroidScreencapSerializesOneADBSerial(t *testing.T) {
	var mu sync.Mutex
	inFlight := map[int]int{}
	var entered atomic.Int32
	release := make(chan struct{})
	svc := &Service{
		RunHostBytes: func(ctx context.Context, args ...string) ([]byte, string, error) {
			port := adbPortFromArgs(args)
			mu.Lock()
			inFlight[port]++
			same := inFlight[port]
			mu.Unlock()
			if same > 1 {
				return nil, "", fmt.Errorf("serial %d overlapped", port)
			}
			entered.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
			mu.Lock()
			inFlight[port]--
			mu.Unlock()
			return []byte(redroidTestPNG()), "", nil
		},
	}
	errCh := make(chan error, 3)
	var wg sync.WaitGroup
	start := func(port int, shot bool) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if shot {
				_, _, err = svc.CaptureShot(context.Background(), "tenant-a", desktop.BotDesktopUser("alice", "bot_1"), "", "", desktop.ShotOptions{})
			} else {
				_, err = svc.captureRedroidScreen(context.Background(), port)
			}
			if err != nil {
				errCh <- err
			}
		}()
	}
	resolved := rememberPhoneDisplay(t, svc)
	samePort := resolved.ADBPort
	otherPort := samePort + 1
	if otherPort == samePort {
		t.Fatal("adb port")
	}
	start(samePort, false)
	start(samePort, true)
	start(otherPort, false)
	deadline := time.Now().Add(2 * time.Second)
	for entered.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	same := inFlight[samePort]
	other := inFlight[otherPort]
	mu.Unlock()
	close(release)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if entered.Load() < 2 {
		t.Fatalf("captures did not start: %d", entered.Load())
	}
	if same != 1 {
		t.Fatalf("same serial in flight %d, want 1", same)
	}
	if other != 1 {
		t.Fatalf("other serial was blocked: in flight %d", other)
	}
}

func TestCaptureShotAndroidUsesScreencapNotDocker(t *testing.T) {
	png := []byte(redroidTestPNG())
	padded := append(append([]byte(nil), png...), ' ')
	svc := newRedroidViewService()
	rememberPhoneDisplay(t, svc)
	svc.RunHost = func(context.Context, ...string) (string, error) {
		t.Fatal("android screenshot used the text adb runner")
		return "", nil
	}
	svc.Run = func(context.Context, ...string) (string, error) {
		t.Fatal("android screenshot ran docker")
		return "", nil
	}
	svc.RunHostBytes = func(_ context.Context, args ...string) ([]byte, string, error) {
		if !strings.Contains(strings.Join(args, " "), "exec-out screencap -p") {
			t.Fatalf("argv %v", args)
		}
		return padded, "stderr stays out", nil
	}
	user := desktop.BotDesktopUser("alice", "bot_1")
	shot, saved, err := svc.CaptureShot(context.Background(), "tenant-a", user, "", "", desktop.ShotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if saved != "" || shot.MIME != "image/png" || !bytes.Equal(shot.Data, padded) {
		t.Fatalf("shot mime=%s saved=%q len=%d", shot.MIME, saved, len(shot.Data))
	}
	if shot.ScreenWidth <= 0 || shot.ImageWidth <= 0 || shot.Region.Width <= 0 {
		t.Fatalf("shot geometry %+v", shot)
	}
}

func TestDefaultRunBinaryBytesSeparatesStderr(t *testing.T) {
	name, args := stdoutStderrCommand()
	raw, stderr, err := defaultRunBinaryBytes(context.Background(), name, args)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("STDERR_MARK")) {
		t.Fatalf("stderr joined stdout %q / %q", raw, stderr)
	}
	if !strings.Contains(stderr, "STDERR_MARK") {
		t.Fatalf("stderr %q", stderr)
	}
	if bytes.HasSuffix(bytes.TrimRight(raw, "\r\n"), []byte(" ")) == false && bytes.HasSuffix(raw, []byte(" ")) == false {
		// The command writes a trailing space before its newline. TrimSpace
		// would drop that space; the dedicated buffer must keep it.
		if !bytes.Contains(raw, []byte(" \r\n")) && !bytes.Contains(raw, []byte(" \n")) && !bytes.HasSuffix(raw, []byte(" ")) {
			t.Fatalf("trailing space was trimmed: %q", raw)
		}
	}
}

func stdoutStderrCommand() (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell", []string{"-NoProfile", "-Command", "[Console]::Out.Write('PNG '); [Console]::Error.Write('STDERR_MARK')"}
	}
	return "sh", []string{"-c", "printf 'PNG '; printf STDERR_MARK >&2"}
}

func adbPortFromArgs(args []string) int {
	for i, arg := range args {
		if arg == "-s" && i+1 < len(args) {
			var port int
			_, _ = fmt.Sscanf(strings.TrimPrefix(args[i+1], "127.0.0.1:"), "%d", &port)
			return port
		}
	}
	return 0
}
