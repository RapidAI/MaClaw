package desktopd

import (
	"context"

	"errors"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// adbKeyboardHost is the stub device. It answers the probes the IME bridge
// makes and records every adb line.
type adbKeyboardHost struct {
	mu        sync.Mutex
	calls     []string
	installed bool
	current   string
	install   string
	// sticky is a device that keeps its own input method: the ime set
	// command reports success and nothing changes.
	sticky bool
}

func (h *adbKeyboardHost) run(_ context.Context, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := strings.Join(args, " ")
	h.calls = append(h.calls, line)
	switch {
	case strings.Contains(line, "pm path com.android.adbkeyboard"):
		if h.installed {
			return "package:/data/app/com.android.adbkeyboard-1/base.apk", nil
		}
		return "", nil
	case strings.Contains(line, "settings get secure default_input_method"):
		if h.current == "" {
			return "null", nil
		}
		return h.current, nil
	case strings.Contains(line, "install -r"):
		return h.install, nil
	case strings.Contains(line, "ime set com.android.adbkeyboard"):
		if !h.sticky {
			h.current = "com.android.adbkeyboard/.AdbIME"
		}
		return "com.android.adbkeyboard/.AdbIME", nil
	}
	return "", nil
}

func (h *adbKeyboardHost) joined() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.calls, "\n")
}

func withADBKeyboardPin(t *testing.T, sum string) {
	t.Helper()
	prev := adbKeyboardDigestOK
	adbKeyboardDigestOK = func(got string) bool {
		return strings.EqualFold(got, sum)
	}
	t.Cleanup(func() { adbKeyboardDigestOK = prev })
}

func TestEnsureADBKeyboardSkipsDownloadWhenInstalled(t *testing.T) {
	var gets int
	h := &adbKeyboardHost{installed: true, current: "com.android.adbkeyboard/.AdbIME"}
	svc := &Service{
		RunHost:             h.run,
		ADBKeyboardCacheDir: t.TempDir(),
		ADBKeyboardHTTP: func(context.Context, string) (*http.Response, error) {
			gets++
			return nil, io.EOF
		},
	}
	if err := svc.ensureRedroidADBKeyboard(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatalf("download count %d, want 0", gets)
	}
	joined := h.joined()
	if strings.Contains(joined, "install -r") {
		t.Fatalf("installed an APK that was already there: %s", joined)
	}
	if !strings.Contains(joined, "ime enable com.android.adbkeyboard/.AdbIME") {
		t.Fatalf("ime not enabled: %s", joined)
	}
	if !strings.Contains(joined, "ime set com.android.adbkeyboard/.AdbIME") {
		t.Fatalf("ime not set: %s", joined)
	}
}

func TestEnsureADBKeyboardDownloadsVerifiesAndInstalls(t *testing.T) {
	body := []byte("official-adbkeyboard-bytes")
	withADBKeyboardPin(t, shaOf(body))
	h := &adbKeyboardHost{install: "Success", current: "com.android.adbkeyboard/.AdbIME"}
	dir := t.TempDir()
	var gotURL string
	svc := &Service{
		RunHost:             h.run,
		ADBKeyboardCacheDir: dir,
		ADBKeyboardHTTP: func(_ context.Context, u string) (*http.Response, error) {
			gotURL = u
			return httpResp(http.StatusOK, body), nil
		},
	}
	if err := svc.ensureRedroidADBKeyboard(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gotURL != desktop.ADBKeyboardAPKURL {
		t.Fatalf("url %s", gotURL)
	}
	joined := h.joined()
	if !strings.Contains(joined, "install -r") {
		t.Fatalf("missing install: %s", joined)
	}
	cached, err := os.ReadFile(filepath.Join(dir, adbKeyboardCacheName))
	if err != nil {
		t.Fatal(err)
	}
	if shaOf(cached) != shaOf(body) {
		t.Fatal("cache is not the verified download")
	}
}

func TestADBKeyboardSHA256MismatchRefusesInstall(t *testing.T) {
	h := &adbKeyboardHost{install: "Success"}
	dir := t.TempDir()
	svc := &Service{
		RunHost:             h.run,
		ADBKeyboardCacheDir: dir,
		ADBKeyboardHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, []byte("not-the-official-apk")), nil
		},
	}
	err := svc.ensureRedroidADBKeyboard(context.Background(), 23456)
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("err %v, want SHA256 refusal", err)
	}
	if strings.Contains(h.joined(), "install -r") {
		t.Fatal("mismatch must not install")
	}
	if _, statErr := os.Stat(filepath.Join(dir, adbKeyboardCacheName)); !os.IsNotExist(statErr) {
		t.Fatal("mismatched download must not be cached")
	}
}

func TestADBKeyboardMakeCurrentRefusesWhenTheDeviceDidNotSwitch(t *testing.T) {
	// The device accepts the commands but keeps another input method. The
	// bridge must not report a ready IME on that.
	h := &adbKeyboardHost{installed: true, current: "com.android.inputmethod.latin/.LatinIME", sticky: true}
	svc := &Service{RunHost: h.run}
	if err := svc.ensureRedroidADBKeyboard(context.Background(), 23456); err == nil {
		t.Fatal("a device that did not switch reported a ready IME")
	}
	if svc.adbKeyboardIsReady(23456) {
		t.Fatal("the port was marked ready without a switch")
	}
}

func TestADBKeyboardIMEOutputRejectsARefusal(t *testing.T) {
	if adbKeyboardIMEOutputOK("Package com.android.adbkeyboard/.AdbIME new or enabled") != true {
		t.Fatal("a good ime answer was refused")
	}
	if adbKeyboardIMEOutputOK("Error: com.android.adbkeyboard/.AdbIME is not installed") != false {
		t.Fatal("an ime refusal was accepted")
	}
}

func TestScheduleRedroidADBKeyboardDoesNotStackInstalls(t *testing.T) {
	var mu sync.Mutex
	var starts int
	release := make(chan struct{})
	svc := &Service{adbKeyboardHook: func(int) {
		mu.Lock()
		starts++
		mu.Unlock()
		<-release
	}}
	svc.scheduleRedroidADBKeyboard(23456)
	svc.scheduleRedroidADBKeyboard(23456)
	time.Sleep(20 * time.Millisecond)
	close(release)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	got := starts
	mu.Unlock()
	if got != 1 {
		t.Fatalf("stacked installs=%d, want 1", got)
	}
}

func TestADBKeyboardTextReadySchedulesTheInstallWhenThePackageIsMissing(t *testing.T) {
	// The keystroke path must never wait for a download. A missing package
	// starts the install in the background and reports not ready.
	h := &adbKeyboardHost{}
	scheduled := make(chan int, 1)
	svc := &Service{
		RunHost: h.run,
		adbKeyboardHook: func(port int) {
			select {
			case scheduled <- port:
			default:
			}
		},
	}
	ready, err := svc.adbKeyboardTextReady(context.Background(), 23456)
	if err != nil {
		t.Fatal(err)
	}
	if ready {
		t.Fatal("a missing IME reported ready")
	}
	select {
	case port := <-scheduled:
		if port != 23456 {
			t.Fatalf("scheduled port %d", port)
		}
	case <-time.After(time.Second):
		t.Fatal("the install was not scheduled")
	}
}

func TestADBKeyboardTextReadyMakesAnInstalledIMEUsable(t *testing.T) {
	h := &adbKeyboardHost{installed: true, current: "com.android.adbkeyboard/.AdbIME"}
	svc := &Service{RunHost: h.run}
	ready, err := svc.adbKeyboardTextReady(context.Background(), 23456)
	if err != nil {
		t.Fatal(err)
	}
	if !ready {
		t.Fatal("an installed IME reported not ready")
	}
	if !svc.adbKeyboardIsReady(23456) {
		t.Fatal("the port was not marked ready")
	}
}

func TestADBKeyboardTextReadyReReadsAStaleAnswer(t *testing.T) {
	// A bot's adb port comes from its key, so a recreated container comes
	// up under the same port with a fresh system and no IME. The answer
	// from the last container must not be trusted.
	h := &adbKeyboardHost{installed: true, current: "com.android.inputmethod.latin/.LatinIME"}
	svc := &Service{RunHost: h.run}
	svc.markADBKeyboardReady(23456)
	if !svc.adbKeyboardIsReady(23456) {
		t.Fatal("a fresh answer was not trusted")
	}
	svc.adbKeyboardMu.Lock()
	svc.adbKeyboardReady[23456] = time.Now().Add(-2 * adbKeyboardReadyTTL)
	svc.adbKeyboardMu.Unlock()
	if svc.adbKeyboardIsReady(23456) {
		t.Fatal("an old answer was trusted")
	}
	ready, err := svc.adbKeyboardTextReady(context.Background(), 23456)
	if err != nil {
		t.Fatal(err)
	}
	if !ready {
		t.Fatal("the IME was not made current again")
	}
	if !strings.Contains(h.joined(), "settings get secure default_input_method") {
		t.Fatalf("the device was not read again: %s", h.joined())
	}
}

func TestADBKeyboardProductionDigestRejectsNonPinnedBytes(t *testing.T) {
	if adbKeyboardDigestOK(shaOf([]byte("not-official"))) {
		t.Fatal("the production digest accepted other bytes")
	}
	if !adbKeyboardDigestOK(desktop.ADBKeyboardAPKSHA256) {
		t.Fatal("the pinned digest was refused")
	}
}

func TestADBKeyboardHTTPFailureIsNotAnInstall(t *testing.T) {
	h := &adbKeyboardHost{install: "Success", current: "com.android.adbkeyboard/.AdbIME"}
	svc := &Service{
		RunHost:             h.run,
		ADBKeyboardCacheDir: t.TempDir(),
		ADBKeyboardHTTP: func(context.Context, string) (*http.Response, error) {
			return nil, errors.New("offline")
		},
	}
	if err := svc.ensureRedroidADBKeyboard(context.Background(), 23456); err == nil {
		t.Fatal("an offline download reported success")
	}
	if strings.Contains(h.joined(), "install -r") {
		t.Fatal("a failed download installed something")
	}
}
