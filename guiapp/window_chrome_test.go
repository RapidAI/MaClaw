package guiapp

import (
	"context"
	"runtime"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestApplyPlatformWindowChrome(t *testing.T) {
	opts := application.WebviewWindowOptions{Frameless: true}
	applyPlatformWindowChrome(&opts)
	if runtime.GOOS == "darwin" {
		if opts.Frameless {
			t.Fatal("darwin windows must keep the AppKit frame for native traffic lights")
		}
		if !opts.HideOnClose {
			t.Fatal("darwin red close must hide the window instead of destroying it")
		}
		if opts.Mac.TitleBar != application.MacTitleBarHidden {
			t.Fatalf("darwin title bar = %+v, want MacTitleBarHidden", opts.Mac.TitleBar)
		}
	} else {
		if !opts.Frameless {
			t.Fatal("non-darwin windows must stay frameless")
		}
		if opts.HideOnClose {
			t.Fatal("non-darwin windows must keep their existing close behavior")
		}
		if opts.Mac.TitleBar != (application.MacTitleBar{}) {
			t.Fatalf("non-darwin title bar changed: %+v", opts.Mac.TitleBar)
		}
	}
	// No window options must be a no-op rather than a panic.
	applyPlatformWindowChrome(nil)
}

func TestDarwinDockReopenShouldRevealMain(t *testing.T) {
	if darwinDockReopenShouldRevealMain(nil) {
		t.Fatal("nil app must not reveal")
	}
	a := &App{}
	if darwinDockReopenShouldRevealMain(a) {
		t.Fatal("a shown, started app needs no Dock reopen reveal")
	}
	a.mainWindowHidden.Store(true)
	if !darwinDockReopenShouldRevealMain(a) {
		t.Fatal("a hidden main window should be revealed from the Dock even with an auxiliary panel visible")
	}
	// A companion takeover owns the screen until the companion is dismissed:
	// the Dock click must not pop the workbench over it.
	a.companionHidMainWindow.Store(true)
	if darwinDockReopenShouldRevealMain(a) {
		t.Fatal("a companion takeover should keep the workbench hidden on Dock reopen")
	}
	a.mainWindowHidden.Store(false)
	a.companionHidMainWindow.Store(false)
	a.mainWindowPending.Store(true)
	if !darwinDockReopenShouldRevealMain(a) {
		t.Fatal("a pending companion-only main window should be promoted from the Dock")
	}
}

func TestMainWindowCloseShouldHide(t *testing.T) {
	if mainWindowCloseShouldHide(nil) {
		t.Fatal("nil app must not run the hide flow")
	}
	a := &App{}
	ctx, cancel := context.WithCancel(context.Background())
	a.ctx = ctx
	if !mainWindowCloseShouldHide(a) {
		t.Fatal("a live main window close should run the hide flow")
	}
	a.mainWindowHidden.Store(true)
	if mainWindowCloseShouldHide(a) {
		t.Fatal("an already hidden main window must not re-run the hide flow")
	}
	a.mainWindowHidden.Store(false)
	cancel()
	if mainWindowCloseShouldHide(a) {
		t.Fatal("a shutdown close must not run the hide flow")
	}
}
