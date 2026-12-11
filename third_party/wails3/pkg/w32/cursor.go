package w32

// cursor.go - look at the pointer sprite the system actually paints.
//
// The pointer can be invisible while the system still reports it as visible.
// Chromium (WebView2) parks an empty 32x32 cursor on the window while it
// waits for the compositor to hand over the real one, and since M72 the
// viz compositor owns the cursor: the update is applied when the next frame
// is produced. A page that stopped producing frames therefore leaves the
// empty placeholder on screen. GetCursorInfo keeps reporting CURSOR_SHOWING
// and a valid handle, so the only way to tell an empty sprite from a normal
// one is to look at the pixels.
import (
	"unsafe"
)

var (
	procGetIconInfo    = moduser32.NewProc("GetIconInfo")
	procWindowFromPt   = moduser32.NewProc("WindowFromPoint")
	procIsChildWin     = moduser32.NewProc("IsChild")
	srcCopyRasterOp    = 0x00CC0020
	cursorSpriteMaxDim = 64
)

// GetIconInfo reads the bitmaps of a cursor or icon.
func GetIconInfo(hcur HCURSOR) (ICONINFO, bool) {
	var ii ICONINFO
	ret, _, _ := procGetIconInfo.Call(uintptr(hcur), uintptr(unsafe.Pointer(&ii)))
	return ii, ret != 0
}

// cursorBitmaps returns the bitmaps of a cursor and whether it is monochrome.
func cursorBitmaps(hcur HCURSOR) (color HGDIOBJ, mask HGDIOBJ, ok bool) {
	ii, ok := GetIconInfo(hcur)
	if !ok {
		return 0, 0, false
	}
	return HGDIOBJ(ii.HbmColor), HGDIOBJ(ii.HbmMask), true
}

// WindowFromPoint returns the window under a screen point.
func WindowFromPoint(x, y int) HWND {
	pt := POINT{X: int32(x), Y: int32(y)}
	ret, _, _ := procWindowFromPt.Call(uintptr(unsafe.Pointer(&pt)))
	return HWND(ret)
}

// IsChild reports whether child is a descendant of parent.
func IsChild(parent HWND, child HWND) bool {
	ret, _, _ := procIsChildWin.Call(uintptr(parent), uintptr(child))
	return ret != 0
}

// CursorSpriteVisiblePixels counts the pixels of the pointer sprite that are
// actually painted. A sprite with zero visible pixels is one that renders
// as nothing, which is exactly the invisible-pointer failure. ok is false
// when the sprite cannot be read at all, which must not be treated as
// invisible.
func CursorSpriteVisiblePixels() (visible int, ok bool) {
	info := CURSORINFO{Size: uint32(unsafe.Sizeof(CURSORINFO{}))}
	ret, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		return 0, false
	}
	if info.HCursor == 0 {
		// No cursor at all: the pointer is hidden.
		return 0, true
	}
	colorBitmap, maskBitmap, ok := cursorBitmaps(info.HCursor)
	if !ok {
		return 0, false
	}
	// GetIconInfo hands the caller its own copies of the bitmaps, so they
	// have to be released. The watchdog reads a sprite every second and
	// would leak two GDI handles per tick without this.
	if colorBitmap != 0 {
		defer DeleteObject(colorBitmap)
	}
	if maskBitmap != 0 {
		defer DeleteObject(maskBitmap)
	}
	source := colorBitmap
	mono := false
	if source == 0 {
		source = maskBitmap
		mono = true
	}
	if source == 0 {
		return 0, false
	}
	// The visible pixels are counted in the alpha channel of the colour
	// plane, or in the AND plane of a monochrome cursor. A bitmap in
	// neither format (a 24bpp cursor, for example) would count as "no
	// visible pixel" and make the watchdog repair a pointer that is
	// perfectly fine, so an unknown format is reported as unknown.
	var bmp BITMAP
	if GetObject(source, unsafe.Sizeof(bmp), unsafe.Pointer(&bmp)) == 0 {
		return 0, false
	}
	if mono {
		if bmp.BmBitsPixel != 1 {
			return 0, false
		}
	} else if bmp.BmBitsPixel != 32 {
		return 0, false
	}

	size := cursorSpriteMaxDim
	hdc := GetDC(0)
	defer ReleaseDC(0, hdc)
	dc := CreateCompatibleDC(hdc)
	defer DeleteDC(dc)
	bmi := BITMAPINFO{BmiHeader: BITMAPINFOHEADER{
		BiSize:     uint32(unsafe.Sizeof(BITMAPINFOHEADER{})),
		BiWidth:    int32(size),
		BiHeight:   int32(-size),
		BiPlanes:   1,
		BiBitCount: 32,
	}}
	var bits unsafe.Pointer
	hbmp := CreateDIBSection(dc, &bmi, 0, &bits, 0, 0)
	if hbmp == 0 {
		return 0, false
	}
	defer DeleteObject(hbmp)
	old := SelectObject(dc, hbmp)
	defer SelectObject(dc, old)
	srcDC := CreateCompatibleDC(hdc)
	defer DeleteDC(srcDC)
	oldSrc := SelectObject(srcDC, source)
	defer SelectObject(srcDC, oldSrc)

	buf := unsafe.Slice((*byte)(bits), size*size*4)
	for i := range buf {
		buf[i] = 0
	}
	// procBitBlt is used directly: the exported helper panics on failure and
	// a watchdog must never take the process down.
	blt, _, _ := procBitBlt.Call(
		uintptr(dc), 0, 0, uintptr(size), uintptr(size),
		uintptr(srcDC), 0, 0, uintptr(srcCopyRasterOp))
	if blt == 0 {
		return 0, false
	}

	count := 0
	for i := 0; i < size*size; i++ {
		off := i * 4
		b, g, r, a := buf[off], buf[off+1], buf[off+2], buf[off+3]
		if mono {
			// A monochrome cursor has no colour plane: the mask bitmap is
			// the AND plane, and GDI turns its 1 bits into white and its
			// 0 bits into black when it is blitted into a colour context.
			// The painted pixels are the black ones.
			if r == 0 && g == 0 && b == 0 {
				count++
			}
			continue
		}
		if a > 0 {
			count++
		}
	}
	return count, true
}
