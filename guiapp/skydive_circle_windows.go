//go:build windows

package guiapp

import (
	"image"
	"image/color"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"unsafe"
)

const (
	skydiveCircleSize   = skydiveCircleWindowSize
	skydiveSwHide       = 0
	skydiveSwShowNA     = 8
	wmSkydiveCircleSync = 0x8000 + 41 // WM_APP + 41
)

func init() {
	skydiveHideCircle = skydiveHideCircleWindow
	skydiveShowCircle = skydiveShowCircleWindow
	skydivePlaceCircle = skydiveMoveCircleWindow
}

var (
	skydiveCircleMu        sync.Mutex
	skydiveCircleOnce      sync.Once
	skydiveCircleHWND      atomic.Uintptr
	skydiveCircleX         int
	skydiveCircleY         int
	skydiveCircleWantShown bool
	skydiveCircleShown     bool
	skydiveCircleLastX     int
	skydiveCircleLastY     int
)

// skydiveEnsureCircleThread starts a dedicated OS-locked thread with a Win32
// message pump that owns the circle HWND. All MoveWindow / ShowWindow calls
// happen on this thread via non-blocking PostMessageW so cross-thread
// SendMessage calls from arbitrary Go worker goroutines can never deadlock.
func skydiveEnsureCircleThread() {
	skydiveCircleOnce.Do(func() {
		go skydiveCircleThread()
	})
}

func skydiveCircleThread() {
	runtime.LockOSThread()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("MaclawSkydiveCircle")
	cursor, _, _ := procLoadCursorW.Call(0, uintptr(idcArrow))
	wcx := wndClassExW{
		Style:         csHredraw | csVredraw,
		LpfnWndProc:   syscall.NewCallback(skydiveCircleWndProc),
		HInstance:     syscall.Handle(hInstance),
		HCursor:       syscall.Handle(cursor),
		LpszClassName: className,
	}
	wcx.CbSize = uint32(unsafe.Sizeof(wcx))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcx)))

	skydiveCircleMu.Lock()
	initX, initY := skydiveCircleX, skydiveCircleY
	skydiveCircleMu.Unlock()

	style := uintptr(wsPopup)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(skydiveCircleExStyle()),
		uintptr(unsafe.Pointer(className)),
		0, style,
		uintptr(initX), uintptr(initY),
		skydiveCircleSize, skydiveCircleSize,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return
	}
	applyNRGBAToLayeredWindow(hwnd, skydiveCircleBitmap(), skydiveCircleSize)
	skydiveCircleMu.Lock()
	skydiveCircleLastX, skydiveCircleLastY = initX, initY
	skydiveCircleShown = false
	skydiveCircleMu.Unlock()
	skydiveCircleHWND.Store(hwnd)
	skydiveSyncCircleWindowOnThread(hwnd)

	var msg msgW
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if ret == 0 || int32(ret) == -1 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func skydiveSyncCircleWindowOnThread(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	skydiveCircleMu.Lock()
	wantShown := skydiveCircleWantShown
	x, y := skydiveCircleX, skydiveCircleY
	lastX, lastY := skydiveCircleLastX, skydiveCircleLastY
	shown := skydiveCircleShown
	skydiveCircleMu.Unlock()

	if !wantShown {
		if shown {
			procShowWindowFloat.Call(hwnd, skydiveSwHide)
			skydiveCircleMu.Lock()
			skydiveCircleShown = false
			skydiveCircleMu.Unlock()
		}
		return
	}
	if lastX != x || lastY != y {
		procMoveWindowProc.Call(hwnd, uintptr(x), uintptr(y), skydiveCircleSize, skydiveCircleSize, 1)
		skydiveCircleMu.Lock()
		skydiveCircleLastX, skydiveCircleLastY = x, y
		skydiveCircleMu.Unlock()
	}
	if !shown {
		procShowWindowFloat.Call(hwnd, skydiveSwShowNA)
		skydiveCircleMu.Lock()
		skydiveCircleShown = true
		skydiveCircleMu.Unlock()
	}
}

func skydivePostCircleSync() {
	if hwnd := skydiveCircleHWND.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, wmSkydiveCircleSync, 0, 0)
	}
}

func skydiveHideCircleWindow() {
	if testing.Testing() {
		return
	}
	skydiveCircleMu.Lock()
	skydiveCircleWantShown = false
	skydiveCircleMu.Unlock()
	skydivePostCircleSync()
}

func skydiveShowCircleWindow() {
	if testing.Testing() || !skydiveCircleIsPlaced() {
		return
	}
	skydiveCircleMu.Lock()
	skydiveCircleWantShown = true
	skydiveCircleMu.Unlock()
	skydiveEnsureCircleThread()
	skydivePostCircleSync()
}

func skydiveMoveCircleWindow(x, y int) {
	skydiveCircleMu.Lock()
	skydiveCircleX = x - skydiveCircleSize/2
	skydiveCircleY = y - skydiveCircleSize/2
	skydiveCircleMu.Unlock()
	skydivePostCircleSync()
}

func skydiveCircleWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	const (
		wmMouseActivate = 0x0021
		maNoActivate    = 3
	)
	switch msg {
	case wmSkydiveCircleSync:
		skydiveSyncCircleWindowOnThread(hwnd)
		return 0
	case wmMouseActivate:
		return maNoActivate
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

var (
	skydiveCircleBitmapOnce sync.Once
	skydiveCircleBitmapImg  *image.NRGBA
)

func skydiveCircleBitmap() *image.NRGBA {
	skydiveCircleBitmapOnce.Do(func() {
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
		skydiveCircleBitmapImg = img
	})
	return skydiveCircleBitmapImg
}
