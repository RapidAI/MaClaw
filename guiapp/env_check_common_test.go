package guiapp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBeginEnvCheckDeduplicatesAndSerializesForcedRuns(t *testing.T) {
	app := &App{}

	// First non-forced run acquires the lock.
	ok1, release1 := app.beginEnvCheck(false)
	if !ok1 || release1 == nil {
		t.Fatalf("first beginEnvCheck(false) = (%v, %v), want (true, non-nil)", ok1, release1 != nil)
	}

	// Concurrent non-forced run is deduplicated immediately.
	ok2, release2 := app.beginEnvCheck(false)
	if ok2 || release2 != nil {
		t.Fatalf("concurrent beginEnvCheck(false) = (%v, %v), want (false, nil)", ok2, release2 != nil)
	}

	// Concurrent forced run blocks until the first run releases, then proceeds.
	forcedStarted := make(chan func(), 1)
	go func() {
		ok, rel := app.beginEnvCheck(true)
		if !ok {
			forcedStarted <- nil
			return
		}
		forcedStarted <- rel
	}()

	select {
	case <-forcedStarted:
		t.Fatalf("beginEnvCheck(true) proceeded before active run released")
	case <-time.After(30 * time.Millisecond):
	}

	release1()

	select {
	case rel := <-forcedStarted:
		if rel == nil {
			t.Fatalf("beginEnvCheck(true) returned ok=false after active run released")
		}
		rel()
	case <-time.After(2 * time.Second):
		t.Fatalf("beginEnvCheck(true) did not resume after active run released")
	}

	// After frontendEnvCheckDone is marked, non-forced calls replay and skip.
	app.frontendEnvCheckDone.Store(true)
	ok3, release3 := app.beginEnvCheck(false)
	if ok3 || release3 != nil {
		t.Fatalf("post-done beginEnvCheck(false) = (%v, %v), want (false, nil)", ok3, release3 != nil)
	}

	// Forced calls still run even after frontendEnvCheckDone is marked.
	ok4, release4 := app.beginEnvCheck(true)
	if !ok4 || release4 == nil {
		t.Fatalf("post-done beginEnvCheck(true) = (%v, %v), want (true, non-nil)", ok4, release4 != nil)
	}
	release4()
}

func TestNodeDownloadURLsPrioritizesMirrorsByLanguageAndPlatform(t *testing.T) {
	urlsCN, fileWin := nodeDownloadURLs("windows", "x64", true)
	if !strings.HasSuffix(fileWin, "-x64.msi") {
		t.Fatalf("windows fileName = %q, want -x64.msi suffix", fileWin)
	}
	if len(urlsCN) != 3 || !strings.Contains(urlsCN[0], "tuna.tsinghua.edu.cn") || !strings.Contains(urlsCN[2], "nodejs.org") {
		t.Fatalf("chinese windows URLs = %v, want tuna -> npmmirror -> official", urlsCN)
	}

	urlsEN, fileMac := nodeDownloadURLs("darwin", "arm64", false)
	if !strings.HasSuffix(fileMac, "-darwin-arm64.tar.gz") {
		t.Fatalf("darwin fileName = %q, want -darwin-arm64.tar.gz suffix", fileMac)
	}
	if len(urlsEN) != 2 || !strings.Contains(urlsEN[0], "nodejs.org") {
		t.Fatalf("english darwin URLs = %v, want official first", urlsEN)
	}

	_, fileLinux := nodeDownloadURLs("linux", "x64", false)
	if !strings.HasSuffix(fileLinux, "-linux-x64.tar.gz") {
		t.Fatalf("linux fileName = %q, want -linux-x64.tar.gz suffix", fileLinux)
	}
}

func TestDownloadFileWithRetryFallsBackOn404AndTruncatedBody(t *testing.T) {
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()

	truncated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write([]byte("short"))
	}))
	defer truncated.Close()

	want := []byte("valid-node-installer-payload")
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(want)
	}))
	defer good.Close()

	app := &App{}
	dest := filepath.Join(t.TempDir(), "node.bin")
	if err := app.downloadFileWithRetry(dest, []string{notFound.URL, truncated.URL, good.URL}); err != nil {
		t.Fatalf("downloadFileWithRetry() error = %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("downloaded payload = %q, want %q", got, want)
	}
	if _, err := os.Stat(dest + ".download"); !os.IsNotExist(err) {
		t.Fatalf("temporary .download file still exists: %v", err)
	}
}

func TestMarkEnvCheckCompletePersistsFlagsAndTimestamp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	app := &App{testHomeDir: home}
	app.markEnvCheckComplete()

	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !cfg.EnvCheckDone || !cfg.PauseEnvCheck {
		t.Fatalf("config flags = (EnvCheckDone:%v, PauseEnvCheck:%v), want both true", cfg.EnvCheckDone, cfg.PauseEnvCheck)
	}
	if _, err := time.Parse(time.RFC3339, cfg.LastEnvCheckTime); err != nil {
		t.Fatalf("LastEnvCheckTime = %q, want valid RFC3339: %v", cfg.LastEnvCheckTime, err)
	}
}
