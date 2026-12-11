package main

// sweep.go - find the places inside a window where the pointer is invisible.
//
// The pointer can be "visible" for the OS (a non-null cursor handle) while
// the sprite that gets painted is empty - Chromium's null cursor is a 32x32
// fully transparent bitmap. This walks the pointer over a grid inside the
// target window and reports every position whose cursor sprite has no
// visible pixel.
import (
	"fmt"
	"time"
	"unsafe"
)

// cursorVisiblePixels returns how many pixels of the current cursor sprite
// are actually painted. It does not move the mouse.
func cursorVisiblePixels() (int, uintptr, bool) {
	showing, hcur := cursorShowing()
	if hcur == 0 {
		return 0, 0, showing
	}
	var ii iconInfo
	ok, _, _ := procGetIconInfo.Call(hcur, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		return -1, hcur, showing
	}
	source := ii.HbmColor
	kind := "colour"
	if source == 0 {
		source = ii.HbmMask
		kind = "mono"
	}
	if source == 0 {
		return -1, hcur, showing
	}
	const size = 64
	hdc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, hdc)
	dc, _, _ := procCreateCompatibleDC.Call(hdc)
	defer procDeleteDC.Call(dc)
	bi := bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: size, Height: -size, Planes: 1, BitCount: 32}
	var bits uintptr
	hbmp, _, _ := procCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), biRgb, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 {
		return -1, hcur, showing
	}
	defer procDeleteObject.Call(hbmp)
	old, _, _ := procSelectObject.Call(dc, hbmp)
	defer procSelectObject.Call(dc, old)
	srcDC, _, _ := procCreateCompatibleDC.Call(hdc)
	defer procDeleteDC.Call(srcDC)
	oldSrc, _, _ := procSelectObject.Call(srcDC, source)
	defer procSelectObject.Call(srcDC, oldSrc)
	buf := unsafe.Slice((*byte)(unsafe.Pointer(bits)), size*size*4)
	for i := range buf {
		buf[i] = 0
	}
	ret, _, _ := procBitBlt.Call(dc, 0, 0, size, size, srcDC, 0, 0, srcCopy)
	if ret == 0 {
		return -1, hcur, showing
	}
	visible := 0
	for i := 0; i < size*size; i++ {
		off := i * 4
		b, g, r, a := buf[off], buf[off+1], buf[off+2], buf[off+3]
		if kind == "mono" {
			if r > 0 || g > 0 || b > 0 {
				visible++
			}
			continue
		}
		if a > 0 {
			visible++
		}
	}
	return visible, hcur, showing
}

func runSweep(hwnd uintptr, step int) {
	stride := int32(step)
	r := windowRect(hwnd)
	fmt.Printf("sweeping %s rect=[%d,%d-%d,%d] step=%d\n", windowText(hwnd), r.Left, r.Top, r.Right, r.Bottom, step)
	blank := 0
	total := 0
	for y := r.Top + 6; y < r.Bottom-6; y += stride {
		for x := r.Left + 6; x < r.Right-6; x += stride {
			injectMouseMove(x, y)
			time.Sleep(110 * time.Millisecond)
			px, hcur, showing := cursorVisiblePixels()
			total++
			if px == 0 {
				blank++
				fmt.Printf("  BLANK cursor at (%d,%d) handle=%#x showing=%v\n", x, y, hcur, showing)
				captureCursor(fmt.Sprintf("sweep-%d-%d", x, y), outDir)
			}
		}
	}
	fmt.Printf("sweep done: %d positions, %d with an empty cursor sprite\n", total, blank)
}
