package desktopd

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func withBrowserPin(t *testing.T, sum string) {
	t.Helper()
	prev := browserDigestOK
	browserDigestOK = func(got string) bool {
		return strings.EqualFold(got, sum)
	}
	t.Cleanup(func() { browserDigestOK = prev })
}

// A browser that is already there is left alone: the bot's device must
// not pay for a download on every open.
func TestEnsureBrowserSkipsDownloadWhenVersionEnough(t *testing.T) {
	var gets int
	h := &hostLog{
		pm:   "package:" + desktop.BrowserPackage,
		dump: "    versionCode=" + strconv.Itoa(desktop.BrowserVersionCode) + " minSdk=28 targetSdk=36",
	}
	svc := &Service{
		RunHost:         h.run,
		BrowserCacheDir: t.TempDir(),
		BrowserHTTP: func(context.Context, string) (*http.Response, error) {
			gets++
			return nil, io.EOF
		},
	}
	if err := svc.ensureRedroidBrowser(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatalf("download count %d, want 0", gets)
	}
	if h.installed() {
		t.Fatalf("installed despite a sufficient version: %v", h.calls)
	}
}

// The browser is fetched from the official host, verified, and installed.
func TestEnsureBrowserDownloadsVerifiesAndInstallsWhenMissing(t *testing.T) {
	body := []byte("official-browser-bytes")
	withBrowserPin(t, shaOf(body))
	h := &hostLog{install: "Success"}
	dir := t.TempDir()
	var gotURL string
	svc := &Service{
		RunHost:         h.run,
		BrowserCacheDir: dir,
		BrowserHTTP: func(_ context.Context, u string) (*http.Response, error) {
			gotURL = u
			return httpResp(http.StatusOK, body), nil
		},
	}
	if err := svc.ensureRedroidBrowser(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gotURL != desktop.BrowserAPKURL {
		t.Fatalf("url %s", gotURL)
	}
	if !h.installed() {
		t.Fatalf("missing install: %v", h.calls)
	}
	cached, err := os.ReadFile(filepath.Join(dir, browserCacheName))
	if err != nil {
		t.Fatal(err)
	}
	if shaOf(cached) != shaOf(body) {
		t.Fatal("cache is not the verified download")
	}
}

// A body that does not match the pinned digest is never installed.
func TestEnsureBrowserRefusesADigestMismatch(t *testing.T) {
	withBrowserPin(t, shaOf([]byte("something else")))
	h := &hostLog{install: "Success"}
	svc := &Service{
		RunHost:         h.run,
		BrowserCacheDir: t.TempDir(),
		BrowserHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, []byte("not-the-official-apk")), nil
		},
	}
	if err := svc.ensureRedroidBrowser(context.Background(), 23456); err == nil {
		t.Fatal("a mismatched body was accepted")
	}
	if h.installed() {
		t.Fatalf("installed a mismatched body: %v", h.calls)
	}
}

// One install runs per published adb port.
func TestScheduleRedroidBrowserDoesNotStackInstalls(t *testing.T) {
	starts := make(chan int, 4)
	svc := &Service{browserHook: func(port int) { starts <- port }}
	svc.scheduleRedroidBrowser(23456)
	svc.scheduleRedroidBrowser(23456)
	select {
	case <-starts:
	case <-time.After(time.Second):
		t.Fatal("the install never started")
	}
	select {
	case <-starts:
		t.Fatal("two installs were started for one port")
	case <-time.After(200 * time.Millisecond):
	}
}
