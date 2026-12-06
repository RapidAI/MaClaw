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
	// enableFailures is how many `ime enable` commands answer "the device
	// does not know this input method yet", the way a freshly installed
	// input method behaves before the system rescanned its list.
	enableFailures int
	// enableError is what `ime enable` answers instead of accepting the
	// method, e.g. a device that is not reachable any more.
	enableError error
}

func (h *adbKeyboardHost) run(_ context.Context, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := strings.Join(args, " ")
	h.calls = append(h.calls, line)
	switch {
	case strings.Contains(line, "pm list packages com.android.adbkeyboard"):
		if h.installed {
			return "package:com.android.adbkeyboard", nil
		}
		return "", nil
	case strings.Contains(line, "settings get secure default_input_method"):
		if h.current == "" {
			return "null", nil
		}
		return h.current, nil
	case strings.Contains(line, "install -r"):
		return h.install, nil
	case strings.Contains(line, "ime enable com.android.adbkeyboard"):
		if h.enableFailures > 0 {
			h.enableFailures--
			return "", errors.New("Unknown input method com.android.adbkeyboard/.AdbIME cannot be enabled for user #0")
		}
		if h.enableError != nil {
			return "", h.enableError
		}
		return "Package com.android.adbkeyboard/.AdbIME new or enabled", nil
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
	// The system does not know the method yet: the package manager
	// registers a freshly installed input method a moment after the
	// install lands.
	if adbKeyboardIMEOutputOK("Unknown input method com.android.adbkeyboard/.AdbIME cannot be enabled for user #0") != false {
		t.Fatal("an unknown input method was accepted")
	}
}

// The package manager registers a freshly installed input method a moment
// after the install lands. Without the retry the install lands and the IME
// still never becomes current, and the text channel stays closed.
func TestADBKeyboardMakeCurrentRetriesUntilTheDeviceKnowsTheIME(t *testing.T) {
	prevGap := adbKeyboardIMERetryGap
	adbKeyboardIMERetryGap = time.Millisecond
	t.Cleanup(func() { adbKeyboardIMERetryGap = prevGap })

	h := &adbKeyboardHost{installed: true, current: "com.android.inputmethod.latin/.LatinIME", enableFailures: 2}
	svc := &Service{RunHost: h.run}
	if err := svc.adbKeyboardMakeCurrent(context.Background(), 23456); err != nil {
		t.Fatalf("the IME was not made current after the registration: %v", err)
	}
	joined := h.joined()
	if got := strings.Count(joined, "ime enable com.android.adbkeyboard"); got != 3 {
		t.Fatalf("enable was tried %d times, want 3: %s", got, joined)
	}
	if !svc.adbKeyboardIsReady(23456) {
		t.Fatal("the port was not marked ready")
	}
}

// The wording differs between Android builds. A refusal that does not
// use the phrase "unknown input method" is still the registration lag.
func TestADBKeyboardIMERegistrationPendingAcceptsEveryWording(t *testing.T) {
	cases := []string{
		"Unknown input method com.android.adbkeyboard/.AdbIME cannot be enabled for user #0",
		"Input method com.android.adbkeyboard/.AdbIME cannot be enabled for user #0",
		"com.android.adbkeyboard/.AdbIME: input method not found",
	}
	for _, text := range cases {
		if !adbKeyboardIMERegistrationPending(text, nil) {
			t.Fatalf("not treated as a registration lag: %q", text)
		}
	}
	// A device that is not reachable is not a registration lag.
	for _, text := range []string{
		"error: device '127.0.0.1:23456' not found",
		"error: device offline",
		"",
	} {
		if adbKeyboardIMERegistrationPending(text, nil) {
			t.Fatalf("treated as a registration lag: %q", text)
		}
	}
}

// The wait is for the registration lag, not for a broken device: a device
// that is not reachable any more will not answer the next try either.
func TestADBKeyboardMakeCurrentDoesNotRetryABrokenDevice(t *testing.T) {
	prevGap := adbKeyboardIMERetryGap
	adbKeyboardIMERetryGap = time.Millisecond
	t.Cleanup(func() { adbKeyboardIMERetryGap = prevGap })

	h := &adbKeyboardHost{installed: true, enableError: errors.New("error: device '127.0.0.1:23456' not found")}
	svc := &Service{RunHost: h.run}
	if err := svc.adbKeyboardMakeCurrent(context.Background(), 23456); err == nil {
		t.Fatal("an unreachable device reported a current IME")
	}
	joined := h.joined()
	if got := strings.Count(joined, "ime enable com.android.adbkeyboard"); got != 1 {
		t.Fatalf("enable was tried %d times, want 1: %s", got, joined)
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

// The presence probe must be the list form. `pm path` exits non-zero when
// the package is absent and the adb client reports that as a failed
// command: the install that follows then never starts, and the text
// channel stays closed for good.
func TestADBKeyboardInstalledProbesWithTheListCommand(t *testing.T) {
	h := &adbKeyboardHost{installed: true}
	svc := &Service{RunHost: h.run}
	installed, err := svc.adbKeyboardInstalled(context.Background(), 23456)
	if err != nil {
		t.Fatal(err)
	}
	if !installed {
		t.Fatal("an installed package was read as missing")
	}
	joined := h.joined()
	if !strings.Contains(joined, "pm list packages com.android.adbkeyboard") {
		t.Fatalf("the probe is not the list form: %s", joined)
	}
}

func TestADBKeyboardInstalledReadsAMissingPackageAsAbsent(t *testing.T) {
	// A missing package is an answer, not a failure. Read as a failure the
	// install never starts.
	h := &adbKeyboardHost{}
	svc := &Service{RunHost: h.run}
	installed, err := svc.adbKeyboardInstalled(context.Background(), 23456)
	if err != nil {
		t.Fatalf("a missing package was read as a failure: %v", err)
	}
	if installed {
		t.Fatal("a missing package was read as installed")
	}
}

// The keystroke path must not probe the device for every character while
// the background install is still running.
func TestADBKeyboardTextReadyDoesNotReprobeWhileTheInstallRuns(t *testing.T) {
	h := &adbKeyboardHost{}
	svc := &Service{
		RunHost:         h.run,
		adbKeyboardHook: func(int) {},
	}
	for i := 0; i < 3; i++ {
		ready, err := svc.adbKeyboardTextReady(context.Background(), 23456)
		if err != nil {
			t.Fatal(err)
		}
		if ready {
			t.Fatal("a missing IME reported ready")
		}
	}
	joined := h.joined()
	if got := strings.Count(joined, "pm list packages com.android.adbkeyboard"); got != 1 {
		t.Fatalf("the device was probed %d times, want 1: %s", got, joined)
	}
	// The answer goes stale on its own: a failed install must be retried.
	svc.adbKeyboardMu.Lock()
	svc.adbKeyboardAbsent[23456] = time.Now().Add(-2 * adbKeyboardAbsentTTL)
	svc.adbKeyboardMu.Unlock()
	if _, err := svc.adbKeyboardTextReady(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(h.joined(), "pm list packages com.android.adbkeyboard"); got != 2 {
		t.Fatalf("the stale answer was trusted: %s", h.joined())
	}
}
