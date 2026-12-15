//go:build darwin
// +build darwin

package guiapp

import "github.com/wailsapp/wails/v3/pkg/application"

// applyPlatformWindowChrome switches the desktop windows to native macOS
// window chrome: a titled AppKit window whose title bar is transparent and
// hidden, with the standard traffic lights in the top-left. MacTitleBarHidden
// keeps FullSizeContent, so the web view still covers the whole window and the
// React shell paints under the transparent title bar and reserves the
// traffic-light gutter itself.
//
// HideOnClose makes the red close button hide the window instead of destroying
// it, matching the desktop "hide window" contract on every platform (the
// companion already relies on it, and the main window must stay alive for the
// tray/Dock to reopen it).
func applyPlatformWindowChrome(opts *application.WebviewWindowOptions) {
	if opts == nil {
		return
	}
	opts.Frameless = false
	opts.HideOnClose = true
	opts.Mac.TitleBar = application.MacTitleBarHidden
}
