//go:build windows

package guiapp

import (
	"syscall"
	"unsafe"
)

// The work card is a click-through HUD at the window-manager level: topmost,
// never activated, and NEVER hidden around screen captures (non-CAPTUREBLT
// GDI captures exclude WS_EX_LAYERED windows and fallback captures mask the
// card rectangle). Skydive's whole contract is operating the FOREGROUND window —
// if the card took keyboard focus, the operator's next voice click would land
// in the card instead of the operated app.

const (
	// skydiveWorkGwlExStyle is GWL_EXSTYLE (-20). A signed conversion to
	// uintptr does not compile.
	skydiveWorkGwlExStyle    = ^uintptr(19)
	skydiveWorkExNoActivate  = 0x08000000 // WS_EX_NOACTIVATE
	skydiveWorkExToolwin     = 0x00000080 // WS_EX_TOOLWINDOW
	skydiveWorkExTransparent = 0x00000020 // WS_EX_TRANSPARENT
	skydiveWorkExLayered     = 0x00080000 // WS_EX_LAYERED
	skydiveWorkExTopmost     = 0x00000008 // WS_EX_TOPMOST

	// SetWindowPos flags that flush the cached window style after
	// SetWindowLongPtr changes. The card's WS_EX_LAYERED bit is what keeps
	// its pixels out of the non-CAPTUREBLT GDI thumbnail diff capture, so it
	// must actually take effect before the first show.
	skydiveWorkSwpFlushStyle = 0x0001 | 0x0002 | 0x0004 | 0x0010 | 0x0020 // NOSIZE|NOMOVE|NOZORDER|NOACTIVATE|FRAMECHANGED
)

var (
	skydiveWorkUser32               = syscall.NewLazyDLL("user32.dll")
	procSkydiveWorkSetWindowLongPtr = skydiveWorkUser32.NewProc("SetWindowLongPtrW")
	procSkydiveWorkGetWindowLongPtr = skydiveWorkUser32.NewProc("GetWindowLongPtrW")
	procSkydiveWorkSetWindowPos     = skydiveWorkUser32.NewProc("SetWindowPos")
	procSkydiveWorkShowWindow       = skydiveWorkUser32.NewProc("ShowWindow")
	// A layered window without layered attributes does not render; pin it
	// fully opaque so WS_EX_LAYERED only supplies the click-through
	// hit-testing, not transparency.
	procSkydiveWorkSetLayeredAttrs = skydiveWorkUser32.NewProc("SetLayeredWindowAttributes")
)

func init() {
	skydivePolishWorkCard = skydivePolishWorkCardWindow
}

// skydivePolishWorkCardWindow configures the card as a non-activating topmost
// floating HUD that can still be dragged by mouse pointer: WS_EX_NOACTIVATE
// keeps ShowWindow and pointer drags from stealing keyboard focus from the
// operated app, WS_EX_TOOLWINDOW keeps the taskbar clean, and WS_EX_LAYERED
// (opaque alpha=255) keeps the card out of non-CAPTUREBLT GDI diff captures
// while fallback PNG captures mask its live GetWindowRect bounds.
func skydivePolishWorkCardWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	cur, _, _ := procSkydiveWorkGetWindowLongPtr.Call(hwnd, skydiveWorkGwlExStyle)
	want := uintptr(skydiveWorkExNoActivate | skydiveWorkExToolwin | skydiveWorkExLayered | skydiveWorkExTopmost)
	cleaned := (cur &^ uintptr(skydiveWorkExTransparent)) | want
	procSkydiveWorkSetWindowLongPtr.Call(hwnd, skydiveWorkGwlExStyle, cleaned)
	// SetWindowLongPtr documents that cached window data changes only land
	// after SetWindowPos(SWP_FRAMECHANGED); flush it so the layered bit is in
	// force before the window is ever shown.
	procSkydiveWorkSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, skydiveWorkSwpFlushStyle)
	const lwaAlpha = 0x2
	procSkydiveWorkSetLayeredAttrs.Call(hwnd, 0, 255, lwaAlpha)
}

// skydiveWorkMoveNative shifts the card by (dx, dy) physical pixels without
// activating it or altering its z-order.
func skydiveWorkMoveNative(hwnd uintptr, dx, dy int) bool {
	if hwnd == 0 || (dx == 0 && dy == 0) {
		return false
	}
	var rect skydiveWindowRect
	ret, _, _ := procSkydiveGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	if ret == 0 || rect.Right <= rect.Left || rect.Bottom <= rect.Top {
		return false
	}
	const swpMoveNoActivate = 0x0001 | 0x0004 | 0x0010 // SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE
	r, _, _ := procSkydiveWorkSetWindowPos.Call(
		hwnd,
		0,
		uintptr(int32(rect.Left)+int32(dx)),
		uintptr(int32(rect.Top)+int32(dy)),
		0,
		0,
		swpMoveNoActivate,
	)
	return r != 0
}

// skydiveWorkHideNative hides the card HWND immediately without waiting on
// Wails's UI-thread InvokeSync, so disarm never leaves a stranded card.
func skydiveWorkHideNative(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const swHide = 0
	procSkydiveWorkShowWindow.Call(hwnd, swHide)
}

func skydiveWorkNativeScreenRect() (x, y, w, h int, ok bool) {
	hwnd := skydiveWorkCardHWND()
	if hwnd == 0 {
		return 0, 0, 0, 0, false
	}
	var rect skydiveWindowRect
	ret, _, _ := procSkydiveGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	if ret == 0 || rect.Right <= rect.Left || rect.Bottom <= rect.Top {
		return 0, 0, 0, 0, false
	}
	return int(rect.Left), int(rect.Top), int(rect.Right - rect.Left), int(rect.Bottom - rect.Top), true
}

func skydiveWorkCardHWND() uintptr {
	skydiveWorkMu.Lock()
	defer skydiveWorkMu.Unlock()
	return skydiveWorkHWND
}
