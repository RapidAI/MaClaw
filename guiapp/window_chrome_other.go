//go:build !darwin
// +build !darwin

package guiapp

import "github.com/wailsapp/wails/v3/pkg/application"

// applyPlatformWindowChrome keeps the frameless shell on Windows and Linux,
// where the frontend draws its own caption buttons.
func applyPlatformWindowChrome(*application.WebviewWindowOptions) {}
