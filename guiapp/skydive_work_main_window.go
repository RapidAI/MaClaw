package guiapp

import (
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var (
	skydiveMainHandoffMu           sync.Mutex
	skydiveHidMainWindow           atomic.Bool
	skydiveHideMainWindowFn        = func(a *App) { a.hideMainWindowKeepingCapture() }
	skydiveRevealMainWindowFn      = func(a *App) { a.revealMainWindow() }
	skydiveMainHideKeepRenderingFn = func(win *application.WebviewWindow) { win.HideKeepRendering() }
)

// hideMainWindowKeepingCapture hides the main window's top-level HWND (and
// taskbar button) while keeping its WebView2 controller visible to Chromium so
// the rail's microphone capture, AudioWorklet and 250ms partial timer keep
// running unthrottled. Unlike a.hideMainWindow() it never calls chromium.Hide().
func (a *App) hideMainWindowKeepingCapture() {
	if a == nil {
		return
	}
	a.mainWindowHidden.Store(true)
	if a.processHooks.hideMainWindow != nil {
		a.processHooks.hideMainWindow()
	} else if wails3MainWindow != nil {
		skydiveMainHideKeepRenderingFn(wails3MainWindow)
	} else {
		a.hideMainWindow()
		return
	}
	noteTaskbarBadgeWindowHidden()
	if UpdateTrayVisibility != nil {
		UpdateTrayVisibility(false)
	}
}

func (a *App) hideMainWindowForSkydive() {
	if a == nil || !skydiveWorkArmedNow() {
		return
	}
	skydiveMainHandoffMu.Lock()
	defer skydiveMainHandoffMu.Unlock()
	if a.mainWindowHidden.Load() || skydiveHidMainWindow.Load() {
		return
	}
	skydiveHidMainWindow.Store(true)
	skydiveHideMainWindowFn(a)
}

func (a *App) restoreMainWindowAfterSkydive() {
	if a == nil {
		return
	}
	skydiveMainHandoffMu.Lock()
	if !skydiveHidMainWindow.Swap(false) {
		skydiveMainHandoffMu.Unlock()
		return
	}
	// A shutdown disarm must never bring the window back on screen.
	if a.startupSuperseded.Load() || (a.ctx != nil && a.ctx.Err() != nil) {
		skydiveMainHandoffMu.Unlock()
		return
	}
	// The operator already revealed the window via tray/pet during the
	// session — do not re-show or steal focus a second time.
	if !a.mainWindowHidden.Load() {
		skydiveMainHandoffMu.Unlock()
		return
	}
	skydiveRevealMainWindowFn(a)
	skydiveMainHandoffMu.Unlock()
}
