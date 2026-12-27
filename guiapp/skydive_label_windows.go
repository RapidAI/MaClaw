//go:build windows

package guiapp

import "github.com/wailsapp/wails/v3/pkg/application"

// skydiveLabelWindowsOptions sets the non-activating HUD extended styles at
// CreateWindowExW time so the pointer-label window can never steal foreground
// focus during initial creation or WebView2 initialization (before
// skydivePolishWorkCard runs against the materialized HWND).
func skydiveLabelWindowsOptions() application.WindowsWindow {
	return application.WindowsWindow{
		ExStyle:         skydiveWorkExNoActivate | skydiveWorkExToolwin | skydiveWorkExLayered | skydiveWorkExTopmost,
		HiddenOnTaskbar: true,
	}
}
