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
