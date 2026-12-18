//go:build !windows

package guiapp

// desktopEnvClipboardFormats cannot tell what the clipboard holds
// outside windows, so it says that it does not know.
func desktopEnvClipboardFormats() (hasText bool, hasImage bool, known bool) {
	return false, false, false
}

func desktopEnvClipboardHoldsNonTextOS() bool {
	return false
}
