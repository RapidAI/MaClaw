//go:build !windows

package guiapp

// relaunchAfterStuckFrontendStartup is a no-op off Windows. The injected boot
// splash and the WebView2 request pipeline this recovers are Windows-only; the
// marker helpers stay cross-platform so their tests run everywhere.
func relaunchAfterStuckFrontendStartup(*App) bool {
	return false
}
