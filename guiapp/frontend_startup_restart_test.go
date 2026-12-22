package guiapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFrontendStuckStartupAction(t *testing.T) {
	retry := stuckFrontendRetryGap
	restart := stuckFrontendRestartGap
	minAge := stuckFrontendRestartMinAge
	cases := []struct {
		name      string
		elapsed   time.Duration
		assetIdle time.Duration
		retryIdle time.Duration
		want      frontendStartupRecoveryAction
	}{
		{"asset progress keeps the load alone", restart + time.Minute, 0, time.Hour, frontendStartupWait},
		{"retry spacing not reached", minAge, retry, retry - time.Millisecond, frontendStartupWait},
		{"silent pipeline retries", minAge, retry, retry, frontendStartupRetry},
		{"restart wins over retry", minAge, restart, restart, frontendStartupRelaunch},
		{"too young to relaunch", minAge - time.Second, restart, restart, frontendStartupRetry},
		{"hard age relaunches despite progress", stuckFrontendHardRestartAge, 0, 0, frontendStartupRelaunch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := frontendStuckStartupAction(tc.elapsed, tc.assetIdle, tc.retryIdle); got != tc.want {
				t.Fatalf("action(%s, %s, %s) = %v, want %v", tc.elapsed, tc.assetIdle, tc.retryIdle, got, tc.want)
			}
		})
	}
}

func TestWebviewStartupRestartMarkerCooldown(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if webviewStartupRestartMarkerPath("") != "" {
		t.Fatal("empty profile must not produce a marker path")
	}
	if webviewStartupRestartMarkerFresh(dir, now) {
		t.Fatal("fresh directory reported a cooling-down relaunch")
	}
	if !writeWebviewStartupRestartMarker(dir, now) {
		t.Fatal("marker write failed")
	}
	if !webviewStartupRestartMarkerFresh(dir, now.Add(time.Minute)) {
		t.Fatal("recent attempt was not treated as cooling down")
	}
	if webviewStartupRestartMarkerFresh(dir, now.Add(webviewStartupRestartCooldown+time.Second)) {
		t.Fatal("attempt older than the cooldown still suppressed relaunch")
	}
	clearWebviewStartupRestartMarker(dir)
	if webviewStartupRestartMarkerFresh(dir, now) {
		t.Fatal("cleared marker still suppressed relaunch")
	}
}

func TestMainAssetCounterIgnoresCompanionWindow(t *testing.T) {
	app := &App{}
	handler := recordAudioAssetMiddleware(app, http.NotFoundHandler())
	before := frontendMainAssetRequests.Load()

	// Every auxiliary window shares the asset server and bundle; its page
	// loads must not mask a wedged main WebView in the startup watchdog.
	for _, name := range []string{
		fileCompanionWindowName,
		skydiveWorkWindowName,
		skydiveTextInputWindowName,
		skydiveLabelWindowName,
		skydivePaintWindowName,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("x-wails-window-name", name)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if got := frontendMainAssetRequests.Load(); got != before {
			t.Fatalf("%s asset counted as main progress: %d -> %d", name, before, got)
		}
	}

	mainReq := httptest.NewRequest(http.MethodGet, "/", nil)
	mainReq.Header.Set("x-wails-window-name", "main")
	handler.ServeHTTP(httptest.NewRecorder(), mainReq)
	if got := frontendMainAssetRequests.Load(); got != before+1 {
		t.Fatalf("main asset not counted: %d -> %d", before, got)
	}
}

func TestFrontendPerfStageIgnoresCompanionWindow(t *testing.T) {
	prev := firstPaintMark.Load()
	firstPaintMark.Store(0)
	t.Cleanup(func() { firstPaintMark.Store(prev) })

	app := &App{}
	app.noteFrontendPerfStage("first-paint", map[string]interface{}{"window": fileCompanionWindowName})
	if got := firstPaintMark.Load(); got != 0 {
		t.Fatalf("companion first-paint marked main readiness: %d", got)
	}
	// Untagged reports keep the historical main-window meaning (older bundles
	// that predate the window tag).
	app.noteFrontendPerfStage("first-paint", map[string]interface{}{})
	if got := firstPaintMark.Load(); got == 0 {
		t.Fatal("untagged first-paint no longer marks main readiness")
	}
}

func TestStuckFrontendRelaunchDisabledUnderTest(t *testing.T) {
	app := &App{}
	app.ctx = context.Background()
	if relaunchAfterStuckFrontendStartup(app) {
		t.Fatal("relaunch must never run inside the test process")
	}
}

func TestStuckFrontendWatchReturnsWhenFrontendLoads(t *testing.T) {
	resetFirstPaintForTest(t)
	restore := shrinkStuckFrontendWatch(t, 2*time.Millisecond, 10*time.Millisecond, time.Hour, time.Hour)
	defer restore()
	var relaunches int32
	origHook := stuckFrontendRelaunchHook
	stuckFrontendRelaunchHook = func(*App) bool {
		atomic.AddInt32(&relaunches, 1)
		return true
	}
	t.Cleanup(func() { stuckFrontendRelaunchHook = origHook })

	app := &App{}
	app.startupConfigReady.Store(true)
	done := make(chan struct{})
	go func() {
		app.watchStuckFrontendStartup(time.Now())
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	app.frontendHTMLReady.Store(true)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stuck-startup watchdog did not stop after the frontend loaded")
	}
	if n := atomic.LoadInt32(&relaunches); n != 0 {
		t.Fatalf("relaunched %d times although the frontend loaded", n)
	}
}

func TestStuckFrontendWatchRelaunchesSilentStartup(t *testing.T) {
	resetFirstPaintForTest(t)
	restore := shrinkStuckFrontendWatch(t, 2*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond, time.Millisecond)
	defer restore()
	var relaunches int32
	origHook := stuckFrontendRelaunchHook
	stuckFrontendRelaunchHook = func(*App) bool {
		atomic.AddInt32(&relaunches, 1)
		return true
	}
	t.Cleanup(func() { stuckFrontendRelaunchHook = origHook })

	app := &App{}
	app.startupConfigReady.Store(true)
	done := make(chan struct{})
	go func() {
		app.watchStuckFrontendStartup(time.Now())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		app.frontendHTMLReady.Store(true)
		t.Fatal("stuck-startup watchdog never reached the relaunch decision")
	}
	if n := atomic.LoadInt32(&relaunches); n != 1 {
		t.Fatalf("relaunches = %d, want 1", n)
	}
}

func TestStuckFrontendWatchHardAgeRelaunchesDespiteProgress(t *testing.T) {
	resetFirstPaintForTest(t)
	// Restart gap is unreachable; only the hard age may escalate.
	restore := shrinkStuckFrontendWatch(t, 2*time.Millisecond, 10*time.Millisecond, time.Hour, time.Millisecond)
	defer restore()
	prevHard := stuckFrontendHardRestartAge
	stuckFrontendHardRestartAge = 30 * time.Millisecond
	t.Cleanup(func() { stuckFrontendHardRestartAge = prevHard })

	var relaunches int32
	origHook := stuckFrontendRelaunchHook
	stuckFrontendRelaunchHook = func(*App) bool {
		atomic.AddInt32(&relaunches, 1)
		return true
	}
	t.Cleanup(func() { stuckFrontendRelaunchHook = origHook })

	// Keep the pipeline looking alive: every tick serves an "asset".
	stop := make(chan struct{})
	var beats sync.WaitGroup
	beats.Add(1)
	go func() {
		defer beats.Done()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				frontendMainAssetRequests.Add(1)
			}
		}
	}()
	defer func() {
		close(stop)
		beats.Wait()
	}()

	app := &App{}
	app.startupConfigReady.Store(true)
	done := make(chan struct{})
	go func() {
		app.watchStuckFrontendStartup(time.Now())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		app.frontendHTMLReady.Store(true)
		t.Fatal("hard-age relaunch never fired while asset requests kept arriving")
	}
	if n := atomic.LoadInt32(&relaunches); n != 1 {
		t.Fatalf("relaunches = %d, want 1", n)
	}
}

func TestStuckFrontendWatchWithheldUntilConfigReady(t *testing.T) {
	resetFirstPaintForTest(t)
	restore := shrinkStuckFrontendWatch(t, 2*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond, time.Millisecond)
	defer restore()
	var relaunches int32
	origHook := stuckFrontendRelaunchHook
	stuckFrontendRelaunchHook = func(*App) bool {
		atomic.AddInt32(&relaunches, 1)
		return true
	}
	t.Cleanup(func() { stuckFrontendRelaunchHook = origHook })

	app := &App{}
	done := make(chan struct{})
	go func() {
		app.watchStuckFrontendStartup(time.Now())
		close(done)
	}()
	time.Sleep(40 * time.Millisecond)
	if n := atomic.LoadInt32(&relaunches); n != 0 {
		t.Fatal("relaunched before the data-directory migration/config load finished")
	}
	app.startupConfigReady.Store(true)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not relaunch once config became ready")
	}
	if n := atomic.LoadInt32(&relaunches); n != 1 {
		t.Fatalf("relaunches = %d, want 1", n)
	}
}

// shrinkStuckFrontendWatch replaces the watchdog timing for a test and returns
// the restore func.
func shrinkStuckFrontendWatch(t *testing.T, tick, retry, restartGap, restartMinAge time.Duration) func() {
	t.Helper()
	prevTick, prevRetry := stuckFrontendWatchTick, stuckFrontendRetryGap
	prevGap, prevAge := stuckFrontendRestartGap, stuckFrontendRestartMinAge
	stuckFrontendWatchTick, stuckFrontendRetryGap = tick, retry
	stuckFrontendRestartGap, stuckFrontendRestartMinAge = restartGap, restartMinAge
	return func() {
		stuckFrontendWatchTick, stuckFrontendRetryGap = prevTick, prevRetry
		stuckFrontendRestartGap, stuckFrontendRestartMinAge = prevGap, prevAge
	}
}

// resetFirstPaintForTest clears the process-wide first-paint mark so a
// previous test's renderer report cannot make the watchdog exit immediately.
func resetFirstPaintForTest(t *testing.T) {
	t.Helper()
	prev := firstPaintMark.Load()
	firstPaintMark.Store(0)
	t.Cleanup(func() { firstPaintMark.Store(prev) })
}
