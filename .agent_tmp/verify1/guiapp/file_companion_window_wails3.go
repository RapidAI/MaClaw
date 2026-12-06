package guiapp

import (
	"context"
	"errors"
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
	win := runningWails3App.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             fileCompanionWindowName,
		Title:            brand.Current().DisplayName + " 伴读",
		Width:            1280,
		Height:           800,
		Frameless:        true,
		HideOnClose:      true,
		EnableFileDrop:   true,
		BackgroundColour: application.RGBA{Red: 243, Green: 245, Blue: 247, Alpha: 255},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: !a.IsNativeRoundedCorners(),
			WebView2CompositionHosting:        useVisualHostingWails3(),
			FramelessCornerRadius:             framelessCornerRadiusForPlatform(),
		},
	})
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
	return nil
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
}

func (a *App) mainStarted() bool {
	select {
	case <-mainWindowStarted:
		return true
	default:
		return false
	}
}
