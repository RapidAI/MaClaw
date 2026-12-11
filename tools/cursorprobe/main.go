//go:build windows

// cursorprobe reproduces the disappearing-cursor bug on a running window.
//
// It finds the wails window (class "WailsWebviewWindow"), dumps its
// child-window tree with each window's class cursor and window region,
// moves the real cursor over sample points through the real input path,
// and reports GetCursor / GetCursorInfo (CURSOR_SHOWING) plus the window
// that actually sits under the pointer.
//
// Usage:
//   cursorprobe [-pid N] [-hwnd 0xHEX] [-title SUBSTR] [-fs] [-restore]
//
//   -fs       toggle the page's own fullscreen (F11 into the render widget)
//             before sampling, -restore toggles it back at the end.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procGetClassLongPtrW         = user32.NewProc("GetClassLongPtrW")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetCursor                = user32.NewProc("GetCursor")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procSetCursorPos             = user32.NewProc("SetCursorPos")
	procGetCursorInfo            = user32.NewProc("GetCursorInfo")
	procWindowFromPoint          = user32.NewProc("WindowFromPoint")
	procGetWindow                = user32.NewProc("GetWindow")
	procSendInput                = user32.NewProc("SendInput")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procGetWindowRgn             = user32.NewProc("GetWindowRgn")
	procSendMessageW             = user32.NewProc("SendMessageW")
	procGetCursorInfoEx          = user32.NewProc("GetCursorInfoEx")
	procSetCursor                = user32.NewProc("SetCursor")

	procGetRgnBox = gdi32.NewProc("GetRgnBox")
)

const (
	gwlStyle   = -16
	gwlExStyle = -20
	gclpHcursor int32 = -12

	gwChild    = 5
	gwHwndNext = 2

	wmGetCursor = 0x0020

	cursorShowingFlag = 0x1
)

var outDir string

type rect struct{ Left, Top, Right, Bottom int32 }
type point struct{ X, Y int32 }

func className(hwnd uintptr) string {
	var buf [128]uint16
	r, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:r])
}

func windowText(hwnd uintptr) string {
	var buf [256]uint16
	r, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:r])
}

func windowRect(hwnd uintptr) rect {
	var r rect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func longPtr(hwnd uintptr, idx int32) uintptr {
	r, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(idx))
	return r
}

func classCursor(hwnd uintptr) uintptr {
	idx := gclpHcursor
	r, _, _ := procGetClassLongPtrW.Call(hwnd, uintptr(int64(idx)))
	return r
}

func visible(hwnd uintptr) bool {
	r, _, _ := procIsWindowVisible.Call(hwnd)
	return r != 0
}

// regionBox reports the window region box and whether a region is set.
func regionBox(hwnd uintptr) (int32, int32, int32, int32, bool) {
	rgn, _, _ := procGetWindowRgn.Call(hwnd, 0)
	if rgn == 0 {
		return 0, 0, 0, 0, false
	}
	var box rect
	ret, _, _ := procGetRgnBox.Call(rgn, uintptr(unsafe.Pointer(&box)))
	if ret == 0 {
		return 0, 0, 0, 0, false
	}
	return box.Left, box.Top, box.Right, box.Bottom, true
}

func pidOf(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func enumChildren(parent uintptr) []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		out = append(out, hwnd)
		return 1
	})
	procEnumChildWindows.Call(parent, cb)
	return out
}

func dumpTree(hwnd uintptr, depth int) {
	r := windowRect(hwnd)
	cls := classCursor(hwnd)
	l, t, rr, b, hasRegion := regionBox(hwnd)
	region := "no-region"
	if hasRegion {
		region = fmt.Sprintf("rgn=%d,%d-%d,%d", l, t, rr, b)
	}
	fmt.Printf("%*shwnd=%#x class=%q clsCur=%#x vis=%v rect=[%d,%d-%d,%d] %s\n",
		depth*2, "", hwnd, className(hwnd), cls, visible(hwnd), r.Left, r.Top, r.Right, r.Bottom, region)
	child, _, _ := procGetWindow.Call(hwnd, gwChild)
	for child != 0 {
		dumpTree(child, depth+1)
		child, _, _ = procGetWindow.Call(child, gwHwndNext)
	}
}

func findWailsWindows() []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if strings.Contains(className(hwnd), "Wails") {
			out = append(out, hwnd)
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

func getCursor() uintptr {
	r, _, _ := procGetCursor.Call()
	return r
}

func windowFromPoint(x, y int32) uintptr {
	r, _, _ := procWindowFromPoint.Call(uintptr(int64(int64(y))<<32|int64(uint32(x))))
	return r
}

type cursorInfo struct {
	Size   uint32
	Flags  uint32
	Cursor uintptr
	Pos    point
}

func cursorShowing() (bool, uintptr) {
	var ci cursorInfo
	ci.Size = uint32(unsafe.Sizeof(ci))
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 {
		return true, 0
	}
	return ci.Flags&cursorShowingFlag != 0, ci.Cursor
}

type mouseInput struct {
	Type  uint32
	_     [4]byte
	Dx    int32
	Dy    int32
	Data  uint32
	Flags uint32
	Time  uint32
	Extra uintptr
}

// injectMouseMove goes through the real input path (RIT) so WM_MOUSemove and
// WM_SETCURSOR are really delivered.
func injectMouseMove(x, y int32) {
	abs := func(v, max int32) int32 {
		if max <= 1 {
			return v
		}
		return v * 65535 / (max - 1)
	}
	mi := mouseInput{Type: 0, Dx: abs(x, 2560), Dy: abs(y, 1440), Flags: 0x0001 | 0x8000}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&mi)), unsafe.Sizeof(mi))
	time.Sleep(120 * time.Millisecond)
}

func findRenderWidget(hwnd uintptr) uintptr {
	var found uintptr
	cb := syscall.NewCallback(func(child, param uintptr) uintptr {
		if className(child) == "Chrome_RenderWidgetHostHWND" && found == 0 {
			found = child
		}
		return 1
	})
	procEnumChildWindows.Call(hwnd, cb, 0)
	return found
}

func postF11(hwnd uintptr) {
	widget := findRenderWidget(hwnd)
	if widget == 0 {
		fmt.Println("  [f11] no render widget")
		return
	}
	const wmKeyDown, wmKeyUp, vkF11 = 0x100, 0x101, 0x7A
	procPostMessageW.Call(widget, wmKeyDown, vkF11, 0x003B0001)
	time.Sleep(80 * time.Millisecond)
	procPostMessageW.Call(widget, wmKeyUp, vkF11, 0xC03B0001)
	time.Sleep(900 * time.Millisecond)
}

func probe(tag string, hwnd uintptr, x, y int32) {
	injectMouseMove(x, y)
	time.Sleep(250 * time.Millisecond)
	cur := getCursor()
	showing, shown := cursorShowing()
	under := windowFromPoint(x, y)
	l, t, rr, b, hasRegion := regionBox(under)
	region := "no-region"
	if hasRegion {
		region = fmt.Sprintf("rgn=%d,%d-%d,%d", l, t, rr, b)
	}
	want, _, _ := procSendMessageW.Call(under, wmGetCursor, 0, 0)
	fmt.Printf("[%s] (%d,%d) GetCursor=%#x SHOWING=%v shownCur=%#x under=%#x class=%q clsCur=%#x wmGetCursor=%#x %s\n",
		tag, x, y, cur, showing, shown, under, className(under), classCursor(under), want, region)
	fmt.Printf("  [shape %s] shownCur=%#x -> %s\n", tag, shown, describeCursor(shown))
	captureCursor(tag, outDir)
}

func main() {
	var pidFlag int
	var hwndFlag string
	var titleFlag string
	var fullscreen bool
	var clickFS bool
	var reproTyping bool
	var searchX int
	var searchY int
	var clickX int
	var clickY int
	var restore bool
	var watchSec int
	var scan bool
	var fsWatch bool
	var setArrow bool
	var sweep bool
	var sweepStep int
	var fsWatchSec int
	flag.IntVar(&pidFlag, "pid", 0, "target process id")
	flag.StringVar(&hwndFlag, "hwnd", "", "target window handle (hex)")
	flag.StringVar(&titleFlag, "title", "", "window title substring")
	flag.BoolVar(&fullscreen, "fs", false, "toggle the page fullscreen before sampling")
	flag.BoolVar(&clickFS, "click-fs", false, "click the title-bar fullscreen button instead of posting F11")
	flag.BoolVar(&reproTyping, "repro-typing", false, "type into the reader search box, then click the fullscreen button")
	flag.IntVar(&searchX, "search-x", 1117, "x of the reader search box")
	flag.IntVar(&searchY, "search-y", 76, "y of the reader search box")
	flag.IntVar(&clickX, "click-x", 2501, "x of the fullscreen button")
	flag.IntVar(&clickY, "click-y", 24, "y of the fullscreen button")
	flag.BoolVar(&restore, "restore", false, "toggle the page fullscreen back at the end")
	flag.BoolVar(&scan, "scan", false, "list visible top-level windows")
	flag.BoolVar(&sweep, "sweep", false, "walk the pointer over a grid and report invisible cursor sprites")
	flag.IntVar(&sweepStep, "sweep-step", 40, "grid step in pixels")
	flag.BoolVar(&setArrow, "setarrow", false, "replace the current cursor with IDC_ARROW and report the result")
	flag.BoolVar(&fsWatch, "fswatch", false, "click the 全屏 button, then watch the cursor without moving it")
	flag.IntVar(&fsWatchSec, "fswatch-sec", 20, "seconds to watch after the click")
	flag.IntVar(&watchSec, "watch", 0, "watch the cursor state for N seconds without moving the mouse")
	flag.StringVar(&outDir, "out", "build/cursorprobe", "directory for cursor PNG dumps")
	flag.Parse()

	target := uintptr(0)
	if hwndFlag != "" {
		v, err := strconv.ParseUint(strings.TrimPrefix(hwndFlag, "0x"), 16, 64)
		if err != nil {
			fmt.Println("bad -hwnd:", err)
			os.Exit(1)
		}
		target = uintptr(v)
	}
	if target == 0 {
		for _, h := range findWailsWindows() {
			if pidFlag != 0 && int(pidOf(h)) != pidFlag {
				continue
			}
			if titleFlag != "" && !strings.Contains(windowText(h), titleFlag) {
				continue
			}
			if !visible(h) {
				continue
			}
			target = h
			break
		}
	}
	if target == 0 {
		fmt.Println("target window not found")
		os.Exit(1)
	}

	var orig point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&orig)))
	defer procSetCursorPos.Call(uintptr(orig.X), uintptr(orig.Y))

	fmt.Printf("target hwnd=%#x pid=%d class=%q title=%q\n", target, pidOf(target), className(target), windowText(target))
	procSetForegroundWindow.Call(target)
	time.Sleep(300 * time.Millisecond)

	if sweep {
		runSweep(target, sweepStep)
		return
	}
	if setArrow {
		runSetArrow()
		return
	}
	if fsWatch {
		runFSWatch(target, int32(clickX), int32(clickY), fsWatchSec)
		return
	}
	if scan {
		runScan()
		return
	}
	if watchSec > 0 {
		runWatch(watchSec)
		return
	}
	if reproTyping {
		runReproTyping(target, int32(searchX), int32(searchY), int32(clickX), int32(clickY))
		return
	}
	if clickFS {
		runClickFullscreen(target, int32(clickX), int32(clickY))
		return
	}
	if fullscreen {
		fmt.Println("=== toggling page fullscreen ===")
		postF11(target)
	}

	r := windowRect(target)
	fmt.Println("=== tree ===")
	dumpTree(target, 0)

	fmt.Println("=== samples ===")
	centerX := (r.Left + r.Right) / 2
	for _, dy := range []int32{2, 10, 24, 40, 80} {
		probe(fmt.Sprintf("top-%d", dy), target, centerX, r.Top+dy)
	}
	probe("top-right", target, r.Right-60, r.Top+18)
	probe("top-left", target, r.Left+60, r.Top+18)
	probe("mid", target, centerX, (r.Top+r.Bottom)/2)
	probe("mid-left", target, r.Left+200, (r.Top+r.Bottom)/2)
	probe("mid-right", target, r.Right-200, (r.Top+r.Bottom)/2)
	probe("bottom", target, centerX, r.Bottom-40)

	if restore {
		fmt.Println("=== restoring page fullscreen ===")
		postF11(target)
	}
	time.Sleep(300 * time.Millisecond)
}
