//go:build windows

package guiapp

import (
	"image"
	"image/color"
	"syscall"
	"testing"
	"unsafe"
)

const (
	skydiveCircleSize = 48
	skydiveSwHide     = 0
	skydiveSwShowNA   = 8
)

func init() {
	skydiveHideCircle = skydiveHideCircleWindow
	skydiveShowCircle = skydiveShowCircleWindow
	skydivePlaceCircle = skydiveMoveCircleWindow
}

var (
	skydiveCircleHWND  uintptr
	skydiveCircleX     int
	skydiveCircleY     int
	skydiveCircleClass uintptr
)

func skydiveHideCircleWindow() {
	if testing.Testing() || skydiveCircleHWND == 0 {
		return
	}
	procShowWindowFloat.Call(skydiveCircleHWND, skydiveSwHide)
}

func skydiveShowCircleWindow() {
	if testing.Testing() {
		return
	}
	hwnd := skydiveEnsureCircleWindow()
	if hwnd == 0 {
		return
	}
	procMoveWindowProc.Call(hwnd, uintptr(skydiveCircleX), uintptr(skydiveCircleY), skydiveCircleSize, skydiveCircleSize, 1)
	applyNRGBAToLayeredWindow(hwnd, skydiveCircleBitmap(), skydiveCircleSize)
	procShowWindowFloat.Call(hwnd, skydiveSwShowNA)
}

func skydiveMoveCircleWindow(x, y int) {
	skydiveCircleX = x - skydiveCircleSize/2
	skydiveCircleY = y - skydiveCircleSize/2
}

func skydiveEnsureCircleWindow() uintptr {
	if skydiveCircleHWND != 0 {
		return skydiveCircleHWND
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("MaclawSkydiveCircle")
	if skydiveCircleClass == 0 {
		cursor, _, _ := procLoadCursorW.Call(0, uintptr(idcArrow))
		wcx := wndClassExW{
			Style:         csHredraw | csVredraw,
			LpfnWndProc:   syscall.NewCallback(skydiveCircleWndProc),
			HInstance:     syscall.Handle(hInstance),
			HCursor:       syscall.Handle(cursor),
			LpszClassName: className,
		}
		wcx.CbSize = uint32(unsafe.Sizeof(wcx))
		atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcx)))
		if atom == 0 {
			return 0
		}
		skydiveCircleClass = atom
	}
	style := uintptr(wsPopup)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(skydiveCircleExStyle()),
		uintptr(unsafe.Pointer(className)),
		0, style,
		uintptr(skydiveCircleX), uintptr(skydiveCircleY),
		skydiveCircleSize, skydiveCircleSize,
		0, 0, hInstance, 0,
	)
	skydiveCircleHWND = hwnd
	return hwnd
}

func skydiveCircleWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func skydiveCircleBitmap() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, skydiveCircleSize, skydiveCircleSize))
	cx, cy := skydiveCircleSize/2, skydiveCircleSize/2
	ring := color.NRGBA{R: 40, G: 120, B: 255, A: 230}
	for y := 0; y < skydiveCircleSize; y++ {
		for x := 0; x < skydiveCircleSize; x++ {
			dx, dy := x-cx, y-cy
			d2 := dx*dx + dy*dy
			if d2 >= 16*16 && d2 <= 20*20 {
				img.SetNRGBA(x, y, ring)
			}
		}
	}
	return img
}
