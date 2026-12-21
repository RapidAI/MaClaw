package guiapp

import (
	"context"
	"errors"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var (
	fileCompanionWindowMu sync.Mutex
	fileCompanionWin      *application.WebviewWindow
	mainWindowStartOnce   sync.Once
	mainWindowReadyOnce   sync.Once
	mainWindowPromoteMu   sync.Mutex
	mainWindowStarted     chan struct{}
	wails3MainWindow      *application.WebviewWindow
)

func (a *App) authorizeFileCompanionBindingCall(ctx context.Context, paths ...string) error {
	win, _ := ctx.Value(application.WindowKey).(application.Window)
	if win == nil || win.Name() != fileCompanionWindowName {
		return nil
	}
	for _, path := range paths {
		if _, _, err := a.fileCompanionGrant(path); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) ensureFileCompanionWindow() error {
	if a == nil {
		return errors.New("app unavailable")
	}
	fileCompanionWindowMu.Lock()
	defer fileCompanionWindowMu.Unlock()
	if fileCompanionWin != nil {
		return nil
	}
	if a.processHooks.showWindow != nil {
		return nil
	}
	if runningWails3App == nil {
		return errors.New("wails3 application is not initialized")
	}
	winOpts := application.WebviewWindowOptions{
		Name:           fileCompanionWindowName,
		Title:          brand.Current().DisplayName + " 伴读",
		Width:          1280,
		Height:         800,
		Frameless:      true,
		HideOnClose:    true,
		EnableFileDrop: true,
		// The companion renders the same main bundle (main.tsx picks the
		// shell), so its page can reach the shared getUserMedia surfaces
		// (voice input, IM voice recording) like the main window — grant the
		// microphone the same way. See the main-window Permissions comment in
		// main_wails3.go for the macOS/Windows backend semantics.
		Permissions: map[application.PermissionType]application.Permission{
			application.PermissionMicrophone: application.PermissionAllow,
		},
		BackgroundColour: application.RGBA{Red: 243, Green: 245, Blue: 247, Alpha: 255},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: !a.IsNativeRoundedCorners(),
			WebView2CompositionHosting:        useVisualHostingWails3(),
			FramelessCornerRadius:             framelessCornerRadiusForPlatform(),
		},
	}
	applyPlatformWindowChrome(&winOpts)
	win := runningWails3App.Window.NewWithOptions(winOpts)
	if win == nil {
		return errors.New("file companion window creation failed")
	}
	a.startFileCompanionAppearanceWatcher()
	a.startFileCompanionLanguageWatcher()
	fileCompanionWin = win
	win.OnWindowEvent(events.Common.WindowRuntimeReady, func(_ *application.WindowEvent) {
		go func() {
			a.fileCompanionDomReady(a.ctx)
			a.notifyFileCompanionShow()
		}()
	})
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		if event == nil || event.Context() == nil {
			return
		}
		a.handleFileCompanionDrop(event.Context().DroppedFiles())
	})
	// The × hides the window through the Wails runtime; Alt+F4 and the native
	// close go through HideOnClose. Both are dismissals, so both hand the
	// workbench back when the companion had displaced it.
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		a.revealMainWindowAfterFileCompanion()
	})
	if goruntime.GOOS != "darwin" {
		// Windows reports a real hide here and Alt+F4 lands on it too (or on
		// WindowClosing above, whichever comes first; the takeover flag makes
		// the pair one-shot). macOS reports WindowHide from the window's
		// occlusion state, where a companion merely covered by another app
		// would pop the workbench over that app — the close request above is
		// the only reliable dismissal signal there.
		win.OnWindowEvent(events.Common.WindowHide, func(*application.WindowEvent) {
			a.revealMainWindowAfterFileCompanion()
		})
	}
	return nil
}

// hideMainWindowForFileCompanion hides the workbench when the companion is
// opened from it, so the reading window is the only MaClaw window on screen.
// A companion-only launch (mainWindowHidden already set) keeps its contract:
// the main window stays pending until something asks for it.
func (a *App) hideMainWindowForFileCompanion() {
	if a == nil {
		return
	}
	hasMainWindow := wails3MainWindow != nil || a.processHooks.hideMainWindow != nil
	if a.mainWindowHidden.Load() || !hasMainWindow {
		return
	}
	a.companionHidMainWindow.Store(true)
	a.hideMainWindow()
}

// revealMainWindowAfterFileCompanion gives the workbench back when the
// companion window is hidden. It only acts when the companion itself hid the
// main window: a companion shown next to it (open-file launch, tray) leaves
// the main window where it was. The one-shot flag also absorbs the paired
// hide signals (a close request followed by the actual hide).
func (a *App) revealMainWindowAfterFileCompanion() {
	if a == nil || !a.companionHidMainWindow.Swap(false) {
		return
	}
	a.mainWindowHidden.Store(false)
	if a.processHooks.showMainWindow != nil {
		a.processHooks.showMainWindow()
		return
	}
	a.revealMainWindow()
}

func (a *App) handleFileCompanionDrop(paths []string) {
	cleaned := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || strings.ContainsRune(path, 0) {
			continue
		}
		cleaned = append(cleaned, path)
	}
	if len(cleaned) == 0 {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	ready := st.uiReady
	st.mu.Unlock()
	if !ready {
		a.enqueueFileCompanionOpen(cleaned, true)
		return
	}
	a.emitEvent("file-companion:drop", cleaned)
}

func (a *App) revealFileCompanionWindow() {
	if a == nil {
		return
	}
	if a.processHooks.showWindow != nil {
		a.processHooks.showWindow()
		return
	}
	if err := a.ensureFileCompanionWindow(); err != nil {
		logFileCompanion("open window: %v", err)
		return
	}
	fileCompanionWindowMu.Lock()
	win := fileCompanionWin
	fileCompanionWindowMu.Unlock()
	if win == nil {
		return
	}
	win.Show()
	if win.IsMinimised() {
		win.UnMinimise()
	}
	win.Focus()
}

func setWails3MainWindow(win *application.WebviewWindow) {
	wails3MainWindow = win
	mainWindowStarted = make(chan struct{})
	mainWindowStartOnce = sync.Once{}
	mainWindowReadyOnce = sync.Once{}
}

func markMainWindowStarted() {
	if mainWindowStarted == nil {
		return
	}
	mainWindowReadyOnce.Do(func() { close(mainWindowStarted) })
}

func (a *App) startDeferredMainWindow() {
	if a == nil {
		return
	}
	mainWindowPromoteMu.Lock()
	defer mainWindowPromoteMu.Unlock()
	if a.mainStarted() {
		return
	}
	a.stopFileCompanionConfigWatcher()
	a.stopFileCompanionNotificationWatch()
	mainWindowStartOnce.Do(func() {
		go func() {
			defer markMainWindowStarted()
			a.startup(withEventsCtx(a.ctx))
		}()
	})
	<-mainWindowStarted
	if wails3MainWindow == nil {
		return
	}
	a.loadMainWindowIfPending()
}

func (a *App) loadMainWindowIfPending() {
	if a == nil || wails3MainWindow == nil || !a.mainWindowPending.Swap(false) {
		return
	}
	a.mainWindowHidden.Store(false)
	a.mainWindowHTMLReady.Store(false)
	a.watchFrontendPaint()
	wails3MainWindow.SetURL("/")
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for !a.mainWindowHTMLReady.Load() && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		a.domReady(a.ctx)
	}()
}

func (a *App) revealMainWindow() {
	if a == nil || wails3MainWindow == nil {
		return
	}
	a.mainWindowHidden.Store(false)
	// An explicit reveal (tray, the desktop pet, a second instance) ends any
	// companion takeover: the workbench is back on screen, so dismissing the
	// companion later must not override that explicit show (or a later hide).
	a.companionHidMainWindow.Store(false)
	// A click launch already has its window. mainStarted stays false until
	// the background startup body finishes, and startDeferredMainWindow waits
	// on that signal. A second click drained by that same body would deadlock
	// on the wait. Only a hidden companion promotion still has to run startup
	// before the window can show.
	if a.mainWindowPending.Load() {
		if !a.mainStarted() {
			a.startDeferredMainWindow()
		} else {
			a.loadMainWindowIfPending()
		}
	}
	wails3MainWindow.Show()
	if wails3MainWindow.IsMinimised() {
		wails3MainWindow.UnMinimise()
	}
	wails3MainWindow.Focus()
	// hideMainWindow reported the main window hidden to the tray (menu label,
	// IsMainWindowVisible for notification routing). Showing it again has to
	// clear that state or tray notifications keep treating the app as hidden.
	UpdateTrayVisibility(true)
}

func (a *App) mainStarted() bool {
	select {
	case <-mainWindowStarted:
		return true
	default:
		return false
	}
}
