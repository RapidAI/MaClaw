package desktopd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func httpResp(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(string(body))),
		Header:     make(http.Header),
	}
}

type hostLog struct {
	calls      []string
	pm         string
	dump       string
	install    string
	installErr error
}

func (h *hostLog) run(_ context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	h.calls = append(h.calls, line)
	if strings.Contains(line, "pm path") {
		return h.pm, nil
	}
	if strings.Contains(line, "dumpsys package") {
		return h.dump, nil
	}
	if strings.Contains(line, "install -r") {
		return h.install, h.installErr
	}
	return "", nil
}

func (h *hostLog) installed() bool {
	for _, c := range h.calls {
		if strings.Contains(c, "install -r") {
			return true
		}
	}
	return false
}

func withPin(t *testing.T, sum string) {
	t.Helper()
	prev := fdroidDigestOK
	fdroidDigestOK = func(got string) bool {
		return strings.EqualFold(got, sum)
	}
	t.Cleanup(func() { fdroidDigestOK = prev })
}

func TestEnsureSkipsDownloadWhenVersionEnough(t *testing.T) {
	var gets int
	h := &hostLog{
		pm:   "package:/data/app/org.fdroid.fdroid-1/base.apk",
		dump: "    versionCode=2000053 minSdk=21 targetSdk=34",
	}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: t.TempDir(),
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			gets++
			return nil, io.EOF
		},
	}
	if err := svc.ensureRedroidFDroid(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatalf("download count %d, want 0", gets)
	}
	if h.installed() {
		t.Fatalf("installed despite sufficient version: %v", h.calls)
	}
}

func TestEnsureDownloadsVerifiesAndInstallsWhenMissing(t *testing.T) {
	body := []byte("official-fdroid-bytes")
	withPin(t, shaOf(body))
	h := &hostLog{install: "Success"}
	dir := t.TempDir()
	var gotURL string
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: dir,
		FDroidHTTP: func(_ context.Context, u string) (*http.Response, error) {
			gotURL = u
			return httpResp(http.StatusOK, body), nil
		},
	}
	if err := svc.ensureRedroidFDroid(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gotURL != desktop.FDroidAPKURL {
		t.Fatalf("url %s", gotURL)
	}
	if !h.installed() {
		t.Fatalf("missing install: %v", h.calls)
	}
	cached, err := os.ReadFile(filepath.Join(dir, fdroidCacheName))
	if err != nil {
		t.Fatal(err)
	}
	if shaOf(cached) != shaOf(body) {
		t.Fatal("cache is not the verified download")
	}
}

func TestSHA256MismatchRefusesInstall(t *testing.T) {
	h := &hostLog{install: "Success"}
	dir := t.TempDir()
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: dir,
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, []byte("not-the-official-apk")), nil
		},
	}
	err := svc.ensureRedroidFDroid(context.Background(), 23456)
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("err %v, want SHA256 refusal", err)
	}
	if h.installed() {
		t.Fatal("mismatch must not install")
	}
	if _, statErr := os.Stat(filepath.Join(dir, fdroidCacheName)); !os.IsNotExist(statErr) {
		t.Fatal("mismatched download must not be cached")
	}
}

func TestCacheHitStillVerifies(t *testing.T) {
	body := []byte("cached-official")
	withPin(t, shaOf(body))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fdroidCacheName), body, 0o644); err != nil {
		t.Fatal(err)
	}
	var gets int
	h := &hostLog{install: "Success"}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: dir,
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			gets++
			return nil, errors.New("must not download a matching cache")
		},
	}
	if err := svc.ensureRedroidFDroid(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatalf("cache hit downloaded %d times", gets)
	}
	if !h.installed() {
		t.Fatal("verified cache must still install when the package is missing")
	}
}

func TestStaleCacheIsDroppedAndRedownloaded(t *testing.T) {
	good := []byte("fresh-official")
	withPin(t, shaOf(good))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fdroidCacheName), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gets int
	h := &hostLog{install: "Success"}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: dir,
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			gets++
			return httpResp(http.StatusOK, good), nil
		},
	}
	if err := svc.ensureRedroidFDroid(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if gets != 1 {
		t.Fatalf("stale cache downloads %d, want 1", gets)
	}
	cached, err := os.ReadFile(filepath.Join(dir, fdroidCacheName))
	if err != nil {
		t.Fatal(err)
	}
	if string(cached) != string(good) {
		t.Fatalf("cache not replaced: %q", cached)
	}
}

func TestInstallFailureDoesNotFailSessionOpen(t *testing.T) {
	body := []byte("official-for-failed-install")
	withPin(t, shaOf(body))
	h := &hostLog{install: "Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]"}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: t.TempDir(),
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, body), nil
		},
	}
	svc.connectRedroidFDroid(context.Background(), 23456)
	if !h.installed() {
		t.Fatal("install was not attempted")
	}
}

func TestExpiredBootDeadlineDoesNotBlockInstall(t *testing.T) {
	body := []byte("official-after-boot-deadline")
	withPin(t, shaOf(body))
	h := &hostLog{install: "Success"}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: t.TempDir(),
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, body), nil
		},
	}
	// Probe sees a missing package before the open deadline fires. Fetch and
	// install must still finish; that deadline must not fail the desktop.
	ctx, cancel := context.WithCancel(context.Background())
	svc.RunHost = func(runCtx context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "pm path") {
			cancel()
		}
		return h.run(runCtx, args...)
	}
	svc.connectRedroidFDroid(ctx, 23456)
	if !h.installed() {
		t.Fatalf("expired caller deadline must not skip install: %v", h.calls)
	}
}

func TestRedirectMustStayOnOfficialHost(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://evil.example/F-Droid.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fdroidCheckRedirect(req, nil); err == nil {
		t.Fatal("off-host redirect accepted")
	}
	okReq, err := http.NewRequest(http.MethodGet, "https://f-droid.org/F-Droid.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fdroidCheckRedirect(okReq, nil); err != nil {
		t.Fatal(err)
	}
	httpReq, err := http.NewRequest(http.MethodGet, "http://f-droid.org/F-Droid.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fdroidCheckRedirect(httpReq, nil); err == nil {
		t.Fatal("http redirect accepted")
	}
	spoof, err := http.NewRequest(http.MethodGet, "https://evil-f-droid.org/F-Droid.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fdroidCheckRedirect(spoof, nil); err == nil {
		t.Fatal("suffix-spoofed host accepted")
	}
	sub, err := http.NewRequest(http.MethodGet, "https://mirror.f-droid.org/F-Droid.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fdroidCheckRedirect(sub, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLowerVersionCodeReinstalls(t *testing.T) {
	body := []byte("upgrade-bytes")
	withPin(t, shaOf(body))
	h := &hostLog{
		pm:      "package:/data/app/org.fdroid.fdroid/base.apk",
		dump:    "versionCode=1000000",
		install: "Success",
	}
	svc := &Service{
		RunHost:        h.run,
		FDroidCacheDir: t.TempDir(),
		FDroidHTTP: func(context.Context, string) (*http.Response, error) {
			return httpResp(http.StatusOK, body), nil
		},
	}
	if err := svc.ensureRedroidFDroid(context.Background(), 23456); err != nil {
		t.Fatal(err)
	}
	if !h.installed() {
		t.Fatal("older versionCode must be replaced")
	}
}

func TestCachePathIsAbsoluteEvenWhenConfiguredRelative(t *testing.T) {
	dir := t.TempDir()
	rel, err := filepath.Rel(mustGetwd(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{FDroidCacheDir: rel}
	got, err := svc.fdroidCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("cache path %q is not absolute", got)
	}
	want := filepath.Join(dir, fdroidCacheName)
	if filepath.Clean(got) != filepath.Clean(want) {
		t.Fatalf("cache path %q, want %q", got, want)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

func TestProductionDigestRejectsNonPinnedBytes(t *testing.T) {
	if fdroidDigestOK(shaOf([]byte("not-official"))) {
		t.Fatal("production gate accepted non-pinned bytes")
	}
	if !fdroidDigestOK(desktop.FDroidAPKSHA256) {
		t.Fatal("production gate rejected the pinned digest")
	}
}
