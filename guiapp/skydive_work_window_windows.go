//go:build windows

package guiapp

import (
	"syscall"
)

// The work card must behave like the skydive circle at the window-manager
// level: topmost, never activated, and hidden synchronously around screen
// captures. Skydive's whole contract is operating the FOREGROUND window —
// if the card took keyboard focus (win.Show would do that), the operator's
// next voice click would land in the card instead of the operated app.

const (
	skydiveWorkSwHide   = 0
	skydiveWorkSwShowNA = 8

	// skydiveWorkGwlExStyle is GWL_EXSTYLE (-20). A signed conversion to
	// uintptr does not compile.
	skydiveWorkGwlExStyle    = ^uintptr(19)
	skydiveWorkExNoActivate  = 0x08000000 // WS_EX_NOACTIVATE
	skydiveWorkExToolwin     = 0x00000080 // WS_EX_TOOLWINDOW
	skydiveWorkExTransparent = 0x00000020 // WS_EX_TRANSPARENT
	skydiveWorkExLayered     = 0x00080000 // WS_EX_LAYERED
)

var (
	skydiveWorkUser32               = syscall.NewLazyDLL("user32.dll")
	procSkydiveWorkShowWindow       = skydiveWorkUser32.NewProc("ShowWindow")
	procSkydiveWorkSetWindowLongPtr = skydiveWorkUser32.NewProc("SetWindowLongPtrW")
	procSkydiveWorkGetWindowLongPtr = skydiveWorkUser32.NewProc("GetWindowLongPtrW")
	// A layered window without layered attributes does not render; pin it
	// fully opaque so WS_EX_LAYERED only supplies the click-through
	// hit-testing, not transparency.
	procSkydiveWorkSetLayeredAttrs = skydiveWorkUser32.NewProc("SetLayeredWindowAttributes")
)

func init() {
	skydiveShowWorkCard = skydiveShowWorkCardWindow
	skydiveHideWorkCard = skydiveHideWorkCardWindowNative
	skydivePolishWorkCard = skydivePolishWorkCardWindow
}

// skydivePolishWorkCardWindow makes the card a click-through HUD, the same
// contract as the skydive circle (skydiveExTransparent): WS_EX_LAYERED +
// WS_EX_TRANSPARENT pass every click, scroll and wheel to the window BELOW —
// the card floats over the target app (or over the workbench composer), and
// an interactive card would eat those clicks; a click landing on its stop
// strip would silently end the session. WS_EX_NOACTIVATE keeps ShowWindow
// from taking keyboard focus; WS_EX_TOOLWINDOW keeps the taskbar clean.
func skydivePolishWorkCardWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	cur, _, _ := procSkydiveWorkGetWindowLongPtr.Call(hwnd, skydiveWorkGwlExStyle)
	want := uintptr(skydiveWorkExNoActivate | skydiveWorkExToolwin | skydiveWorkExTransparent | skydiveWorkExLayered)
	procSkydiveWorkSetWindowLongPtr.Call(hwnd, skydiveWorkGwlExStyle, cur|want)
	const lwaAlpha = 0x2
	procSkydiveWorkSetLayeredAttrs.Call(hwnd, 0, 255, lwaAlpha)
}

// skydiveShowWorkCardWindow shows without activation (SW_SHOWNA).
func skydiveShowWorkCardWindow() {
	hwnd := skydiveWorkCardHWND()
	if hwnd == 0 {
		return
	}
	procSkydiveWorkShowWindow.Call(hwnd, skydiveWorkSwShowNA)
}

func skydiveHideWorkCardWindowNative() {
	hwnd := skydiveWorkCardHWND()
	if hwnd == 0 {
		return
	}
	procSkydiveWorkShowWindow.Call(hwnd, skydiveWorkSwHide)
}

func skydiveWorkCardHWND() uintptr {
	skydiveWorkMu.Lock()
	defer skydiveWorkMu.Unlock()
	return skydiveWorkHWND
}
