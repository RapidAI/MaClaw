//go:build windows

package guiapp

import "syscall"

// The clipboard formats windows knows.
const (
	desktopEnvClipboardFormatBitmap = 2
	desktopEnvClipboardFormatDib    = 8
	desktopEnvClipboardFormatText   = 13
	desktopEnvClipboardFormatDibV5  = 17
)

var procIsClipboardFormatAvailable = syscall.NewLazyDLL("user32.dll").NewProc("IsClipboardFormatAvailable")

// desktopEnvClipboardFormats reports what the clipboard holds: text, an
// image, or nothing. The last answer says whether the formats could be
// read at all.
func desktopEnvClipboardFormats() (hasText bool, hasImage bool, known bool) {
	available := func(format uintptr) bool {
		r, _, _ := procIsClipboardFormatAvailable.Call(format)
		return r != 0
	}
	text := available(desktopEnvClipboardFormatText)
	image := available(desktopEnvClipboardFormatBitmap) ||
		available(desktopEnvClipboardFormatDib) ||
		available(desktopEnvClipboardFormatDibV5)
	return text, image, true
}

// desktopEnvClipboardHoldsNonTextOS reports a file or image clipboard.
// Explorer puts the file path on the clipboard as text next to CF_HDROP.
// That text does not make the clipboard safe to replace. An empty
// clipboard has neither, so writing text there is safe.
func desktopEnvClipboardHoldsNonTextOS() bool {
	_, hasImage, known := desktopEnvClipboardFormats()
	if !known {
		return false
	}
	if hasImage {
		return true
	}
	r, _, _ := procIsClipboardFormatAvailable.Call(15) // CF_HDROP
	return r != 0
}
