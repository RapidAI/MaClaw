//go:build windows

package rdpd

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"unsafe"
)

var (
	procWinGetCursorInfo = winUser32.NewProc("GetCursorInfo")
	procWinGetIconInfo   = winUser32.NewProc("GetIconInfo")
	procWinGetObject     = winGdi32.NewProc("GetObjectW")
	procWinGetDIBitsCur  = winGdi32.NewProc("GetDIBits")
)

const winCursorShowing = 0x00000001

type winPoint struct {
	X int32
	Y int32
}

type winCursorInfo struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos winPoint
}

type winIconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type winBitmapHeader struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

// CursorShape describes a cached remote cursor PNG icon and hotspot.
type CursorShape struct {
	ID   uint32
	HotX uint16
	HotY uint16
	PNG  []byte
}

var (
	curShapeMu    sync.Mutex
	curShapeCache = make(map[uintptr]*CursorShape)
	curShapeOrder []uintptr
	curShapeSeq   uint32
)

const maxCursorShapeCache = 64

// CurrentCursorPosition returns the current screen cursor position and visibility.
func CurrentCursorPosition() (x, y int, visible bool) {
	var ci winCursorInfo
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	ok, _, _ := procWinGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if ok == 0 {
		return 0, 0, false
	}
	return int(ci.PtScreenPos.X), int(ci.PtScreenPos.Y), (ci.Flags & winCursorShowing) != 0
}

// CurrentCursorNormalized returns the cursor position normalized to [0..1]
// against (srcW, srcH), along with whether the cursor is currently visible.
func CurrentCursorNormalized(srcW, srcH int) (nx, ny float64, visible bool) {
	x, y, vis := CurrentCursorPosition()
	if !vis || srcW <= 1 || srcH <= 1 {
		return 0, 0, false
	}
	nx = float64(x) / float64(srcW-1)
	ny = float64(y) / float64(srcH-1)
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	return nx, ny, true
}

// CurrentCursorShape returns the active cursor's cached shape (id, hotspot, PNG)
// and whether it is visible. It safely deletes all GDI bitmap handles and supports
// both 32-bit color cursors and monochrome 1bpp AND+XOR cursors (e.g. I-beam).
func CurrentCursorShape() (shape *CursorShape, visible bool) {
	var ci winCursorInfo
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	ok, _, _ := procWinGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if ok == 0 || (ci.Flags&winCursorShowing) == 0 || ci.HCursor == 0 {
		return nil, false
	}

	curShapeMu.Lock()
	if cached, found := curShapeCache[ci.HCursor]; found {
		curShapeMu.Unlock()
		return cached, true
	}
	curShapeMu.Unlock()

	var ii winIconInfo
	okII, _, _ := procWinGetIconInfo.Call(ci.HCursor, uintptr(unsafe.Pointer(&ii)))
	if okII == 0 {
		return nil, true
	}
	defer func() {
		if ii.HbmMask != 0 {
			_, _, _ = procWinDeleteObject.Call(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			_, _, _ = procWinDeleteObject.Call(ii.HbmColor)
		}
	}()

	var img *image.NRGBA
	hotX := int(ii.XHotspot)
	hotY := int(ii.YHotspot)

	if ii.HbmColor != 0 {
		img = readColorCursorBitmap(ii.HbmColor)
	} else if ii.HbmMask != 0 {
		img = readMonochromeCursorBitmap(ii.HbmMask)
	}
	if img == nil {
		return nil, true
	}

	// Normalize oversized high-DPI cursors (>32px) down to 32px for CSS cursor: url() compatibility.
	b := img.Bounds()
	if b.Dx() > 32 || b.Dy() > 32 {
		scale := 32.0 / float64(max(b.Dx(), b.Dy()))
		nw := max(1, int(float64(b.Dx())*scale+0.5))
		nh := max(1, int(float64(b.Dy())*scale+0.5))
		dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		for y := 0; y < nh; y++ {
			sy := y * b.Dy() / nh
			for x := 0; x < nw; x++ {
				sx := x * b.Dx() / nw
				dst.SetNRGBA(x, y, img.NRGBAAt(sx, sy))
			}
		}
		img = dst
		hotX = int(float64(hotX)*scale + 0.5)
		hotY = int(float64(hotY)*scale + 0.5)
	}
	if hotX < 0 {
		hotX = 0
	}
	if hotY < 0 {
		hotY = 0
	}
	if hotX >= img.Bounds().Dx() {
		hotX = img.Bounds().Dx() - 1
	}
	if hotY >= img.Bounds().Dy() {
		hotY = img.Bounds().Dy() - 1
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, true
	}

	curShapeMu.Lock()
	curShapeSeq++
	if cached, found := curShapeCache[ci.HCursor]; found {
		curShapeMu.Unlock()
		return cached, true
	}
	shape = &CursorShape{
		ID:   curShapeSeq,
		HotX: uint16(hotX),
		HotY: uint16(hotY),
		PNG:  buf.Bytes(),
	}
	if len(curShapeOrder) >= maxCursorShapeCache {
		oldest := curShapeOrder[0]
		curShapeOrder = curShapeOrder[1:]
		delete(curShapeCache, oldest)
	}
	curShapeOrder = append(curShapeOrder, ci.HCursor)
	curShapeCache[ci.HCursor] = shape
	curShapeMu.Unlock()
	return shape, true
}

func readColorCursorBitmap(hbmColor uintptr) *image.NRGBA {
	var bm winBitmapHeader
	if r, _, _ := procWinGetObject.Call(hbmColor, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil
	}
	w, h := int(bm.BmWidth), int(bm.BmHeight)
	if w <= 0 || h <= 0 || w > 128 || h > 128 {
		return nil
	}
	hDC, _, _ := procWinGetDC.Call(0)
	if hDC == 0 {
		return nil
	}
	defer procWinReleaseDC.Call(0, hDC)

	bmi := winBitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: winBiRGB,
	}
	pix := make([]byte, w*h*4)
	ret, _, _ := procWinGetDIBitsCur.Call(hDC, hbmColor, 0, uintptr(h), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bmi)), winDIBRGBColors)
	if ret == 0 {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(pix); i += 4 {
		img.Pix[i+0] = pix[i+2] // R
		img.Pix[i+1] = pix[i+1] // G
		img.Pix[i+2] = pix[i+0] // B
		img.Pix[i+3] = pix[i+3] // A
	}
	return img
}

// readMonochromeCursorBitmap converts a double-height 1bpp AND+XOR mask
// (used by Windows for I-beam text cursors and crosshair) into a high-contrast
// visible NRGBA bitmap so it stays crisp over both dark and light backgrounds.
func readMonochromeCursorBitmap(hbmMask uintptr) *image.NRGBA {
	var bm winBitmapHeader
	if r, _, _ := procWinGetObject.Call(hbmMask, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil
	}
	w, fullH := int(bm.BmWidth), int(bm.BmHeight)
	if w <= 0 || fullH < 2 || w > 128 || fullH > 256 {
		return nil
	}
	h := fullH / 2
	hDC, _, _ := procWinGetDC.Call(0)
	if hDC == 0 {
		return nil
	}
	defer procWinReleaseDC.Call(0, hDC)

	bmi := winBitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(fullH),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: winBiRGB,
	}
	pix := make([]byte, w*fullH*4)
	ret, _, _ := procWinGetDIBitsCur.Call(hDC, hbmMask, 0, uintptr(fullH), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bmi)), winDIBRGBColors)
	if ret == 0 {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	stride := w * 4
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			andBit := pix[y*stride+x*4] != 0
			xorBit := pix[(y+h)*stride+x*4] != 0
			o := y*img.Stride + x*4
			switch {
			case !andBit && !xorBit:
				// Solid black
				img.Pix[o+0], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = 0, 0, 0, 255
			case !andBit && xorBit:
				// Solid white
				img.Pix[o+0], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = 255, 255, 255, 255
			case andBit && xorBit:
				// Inverted pixel (I-beam): render high-contrast white with dark edge
				img.Pix[o+0], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = 30, 30, 30, 255
			default:
				// Transparent
				img.Pix[o+3] = 0
			}
		}
	}
	return img
}
