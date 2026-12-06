package guiapp

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestServiceStartupReturnsBeforeMainWindowStartupFinishes(t *testing.T) {
	setWails3MainWindow(nil)
	app := &App{}
	started := make(chan struct{})
	release := make(chan struct{})
	errc := make(chan error, 1)
	orig := runMainWindowStartup
	runMainWindowStartup = func(a *App, ctx context.Context) {
		if a != app {
			t.Errorf("startup app = %p, want %p", a, app)
		}
		if ctx == nil || ctx.Value(eventsCtxKey) == nil {
			t.Errorf("startup context lost the events key")
		}
		close(started)
		<-release
	}
	t.Cleanup(func() {
		runMainWindowStartup = orig
		select {
		case <-release:
		default:
			close(release)
		}
		setWails3MainWindow(nil)
	})

	done := make(chan struct{})
	go func() {
		errc <- app.ServiceStartup(context.Background(), application.ServiceOptions{})
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("startup body was not scheduled")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServiceStartup blocked on the startup body")
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if app.mainStarted() {
		t.Fatal("main window was marked started before the startup body finished")
	}
	if !app.splashPaintsDuringStartup.Load() {
		t.Fatal("click launch did not arm the splash yield")
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for !app.mainStarted() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !app.mainStarted() {
		t.Fatal("startup body did not finish")
	}
}

func TestServiceStartupSplashYieldReturnsWhenReported(t *testing.T) {
	prevPaint := firstPaintMark.Load()
	prevHTML := htmlReadyMark.Load()
	prevInteractive := interactiveMark.Load()
	t.Cleanup(func() {
		firstPaintMark.Store(prevPaint)
		htmlReadyMark.Store(prevHTML)
		interactiveMark.Store(prevInteractive)
	})
	firstPaintMark.Store(0)
	htmlReadyMark.Store(0)
	interactiveMark.Store(0)

	done := make(chan struct{})
	go func() {
		waitForFirstPaintOrTimeout(4 * time.Second)
		close(done)
	}()
	time.Sleep(40 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("yield returned before any splash signal")
	default:
	}
	htmlReadyMark.Store(int64(time.Millisecond))
	select {
	case <-done:
		t.Fatal("html-ready released the yield before the paint grace")
	case <-time.After(500 * time.Millisecond):
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("yield did not return after the splash document's paint grace")
	}

	firstPaintMark.Store(0)
	htmlReadyMark.Store(0)
	interactiveMark.Store(0)
	painted := make(chan struct{})
	go func() {
		waitForFirstPaintOrTimeout(2 * time.Second)
		close(painted)
	}()
	time.Sleep(30 * time.Millisecond)
	select {
	case <-painted:
		t.Fatal("yield returned before the first paint")
	default:
	}
	firstPaintMark.Store(int64(time.Millisecond))
	select {
	case <-painted:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("first paint did not release the yield")
	}
}

func TestServiceStartupSplashYieldStopsWhenSuperseded(t *testing.T) {
	prevPaint := firstPaintMark.Load()
	prevHTML := htmlReadyMark.Load()
	prevInteractive := interactiveMark.Load()
	t.Cleanup(func() {
		firstPaintMark.Store(prevPaint)
		htmlReadyMark.Store(prevHTML)
		interactiveMark.Store(prevInteractive)
	})
	firstPaintMark.Store(0)
	htmlReadyMark.Store(0)
	interactiveMark.Store(0)

	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		waitForFirstPaintOrTimeoutStop(2*time.Second, stopped.Load)
		close(done)
	}()
	time.Sleep(40 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("yield returned before shutdown")
	default:
	}
	stopped.Store(true)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("yield did not return after shutdown")
	}
}

func TestServiceStartupConfigReadyWaitsOnClickPath(t *testing.T) {
	click := &App{}
	click.splashPaintsDuringStartup.Store(true)
	done := make(chan struct{})
	go func() {
		click.waitStartupConfigReady()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("config wait returned before the data directory was ready")
	case <-time.After(80 * time.Millisecond):
	}
	click.noteStartupConfigReady()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("config wait did not return after the data directory was ready")
	}

	fast := &App{}
	start := time.Now()
	fast.waitStartupConfigReady()
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("config wait blocked a launch that shows its window after startup: %s", time.Since(start))
	}

	closing := &App{}
	closing.splashPaintsDuringStartup.Store(true)
	closed := make(chan struct{})
	go func() {
		closing.waitStartupConfigReady()
		close(closed)
	}()
	time.Sleep(40 * time.Millisecond)
	closing.startupSuperseded.Store(true)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("config wait did not return after shutdown")
	}
}

func TestServiceStartupSecondInstanceOpensWhenSplashIsUp(t *testing.T) {
	app := &App{}
	app.splashPaintsDuringStartup.Store(true)
	app.startupSuperseded.Store(true)
	app.releaseSecondInstanceAfterSplash()
	if app.secondInstanceReady {
		t.Fatal("shutdown released queued launches while startup was still closing")
	}
	app.startupSuperseded.Store(false)
	app.releaseSecondInstanceAfterSplash()
	if !app.secondInstanceReady {
		t.Fatal("splash did not release a second click")
	}

	held := &App{}
	held.releaseSecondInstanceAfterSplash()
	if held.secondInstanceReady {
		t.Fatal("a launch that shows its window after startup released the queue early")
	}
}

func TestServiceStartupConfigWaitDoesNotOutrunMigration(t *testing.T) {
	prev := startupConfigReadyLimit
	startupConfigReadyLimit = 40 * time.Millisecond
	t.Cleanup(func() { startupConfigReadyLimit = prev })

	app := &App{}
	app.splashPaintsDuringStartup.Store(true)
	if app.waitStartupConfigReady() {
		t.Fatal("config wait released the environment check before migration finished")
	}
}

func TestServiceStartupPaintWatchLeavesWebViewAlone(t *testing.T) {
	prevDelay := frontendPaintRecoverDelay
	frontendPaintRecoverDelay = 200 * time.Millisecond
	called := make(chan string, 2)
	orig := recoverBlankWebViewHook
	recoverBlankWebViewHook = func(reason string) {
		called <- reason
	}
	t.Cleanup(func() {
		frontendPaintRecoverDelay = prevDelay
		recoverBlankWebViewHook = orig
	})

	app := &App{}
	app.splashPaintsDuringStartup.Store(true)
	go app.runFrontendPaintWatch()

	select {
	case reason := <-called:
		t.Fatalf("blank recovery ran during webview bring-up: %s", reason)
	case <-time.After(60 * time.Millisecond):
	}
	app.frontendHTMLReady.Store(true)
	select {
	case reason := <-called:
		t.Fatalf("blank recovery ran after the splash document was ready: %s", reason)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestServiceStartupPaintWatchRecoversWhenDocumentNeverArrives(t *testing.T) {
	prevDelay := frontendPaintRecoverDelay
	frontendPaintRecoverDelay = 30 * time.Millisecond
	called := make(chan string, 2)
	orig := recoverBlankWebViewHook
	recoverBlankWebViewHook = func(reason string) {
		select {
		case called <- reason:
		default:
		}
	}
	t.Cleanup(func() {
		frontendPaintRecoverDelay = prevDelay
		recoverBlankWebViewHook = orig
	})

	app := &App{}
	app.splashPaintsDuringStartup.Store(true)
	go app.runFrontendPaintWatch()
	select {
	case reason := <-called:
		if reason != "immediate" {
			t.Fatalf("blank recovery reason = %s, want immediate", reason)
		}
	case <-time.After(time.Second):
		t.Fatal("blank recovery did not run after the bring-up budget")
	}
	app.frontendHTMLReady.Store(true)
}

func TestServiceStartupRecoversPanicAndReleasesMainWindow(t *testing.T) {
	setWails3MainWindow(nil)
	app := &App{}
	orig := runMainWindowStartup
	runMainWindowStartup = func(a *App, ctx context.Context) {
		panic("startup boom")
	}
	t.Cleanup(func() {
		runMainWindowStartup = orig
		setWails3MainWindow(nil)
	})

	if err := app.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !app.mainStarted() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !app.mainStarted() {
		t.Fatal("startup panic left the main-window gate closed")
	}
}
