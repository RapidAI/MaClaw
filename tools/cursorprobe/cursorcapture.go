// cursorcapture.go — draw the displayed cursor into a PNG.
//
// The disappearing-cursor symptom is "the sprite is there but nothing is
// painted", so the decisive measurement is the cursor bitmap itself: a
// 32x32 ARGB image whose alpha is zero everywhere is a cursor that exists
// but renders as nothing. BitBlt copies the cursor's own bitmap into a
// 32bpp DIB, so no GetObject (which refuses some Chromium bitmaps) is needed.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procGetDC       = user32.NewProc("GetDC")
	procReleaseDC   = user32.NewProc("ReleaseDC")
	procGetIconInfo = user32.NewProc("GetIconInfo")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procBitBlt             = gdi32.NewProc("BitBlt")
)

const (
	biRgb      = 0
	dibRgbColors = 0
	srcCopy    = 0x00CC0020
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type iconInfo struct {
	FIcon    bool
	XHotspot int32
	YHotspot int32
	HbmMask  uintptr
	HbmColor uintptr
}

// captureCursor renders the displayed cursor into outDir and reports how many
// pixels are actually visible.
func captureCursor(tag string, outDir string) {
	showing, hcur := cursorShowing()
	if hcur == 0 {
		fmt.Printf("  [capture %s] no cursor handle (showing=%v)\n", tag, showing)
		return
	}

	var ii iconInfo
	ok, _, _ := procGetIconInfo.Call(hcur, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		fmt.Printf("  [capture %s] GetIconInfo failed\n", tag)
		return
	}

	source := ii.HbmColor
	kind := "colour"
	if source == 0 {
		source = ii.HbmMask
		kind = "mono"
	}
	if source == 0 {
		fmt.Printf("  [capture %s] cursor has neither colour nor mask bitmap\n", tag)
		return
	}

	const size = 64
	hdc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, hdc)
	dc, _, _ := procCreateCompatibleDC.Call(hdc)
	defer procDeleteDC.Call(dc)

	bi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    size,
		Height:   -size,
		Planes:   1,
		BitCount: 32,
	}
	var bits uintptr
	hbmp, _, _ := procCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), biRgb, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 {
		fmt.Printf("  [capture %s] CreateDIBSection failed\n", tag)
		return
	}
	defer procDeleteObject.Call(hbmp)
	old, _, _ := procSelectObject.Call(dc, hbmp)
	defer procSelectObject.Call(dc, old)

	srcDC, _, _ := procCreateCompatibleDC.Call(hdc)
	defer procDeleteDC.Call(srcDC)
	oldSrc, _, _ := procSelectObject.Call(srcDC, source)
	defer procSelectObject.Call(srcDC, oldSrc)

	// Clear the destination first: transparent black everywhere.
	buf := unsafe.Slice((*byte)(unsafe.Pointer(bits)), size*size*4)
	for i := range buf {
		buf[i] = 0
	}
	ret, _, _ := procBitBlt.Call(dc, 0, 0, size, size, srcDC, 0, 0, srcCopy)
	if ret == 0 {
		fmt.Printf("  [capture %s] BitBlt failed\n", tag)
		return
	}

	img := image.NewRGBA(image.Rect(0, 0, size, size))
	visible := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			off := (y*size + x) * 4
			b, g, r, a := buf[off], buf[off+1], buf[off+2], buf[off+3]
			if kind == "mono" {
				// A monochrome cursor mask stores the AND plane: white marks
				// the pixels the cursor paints.
				if r > 0 || g > 0 || b > 0 {
					img.Set(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
					visible++
				}
				continue
			}
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: a})
			if a > 0 {
				visible++
			}
		}
	}
	fmt.Printf("  [capture %s] cursor=%#x kind=%s hotspot=(%d,%d) visiblePixels=%d showing=%v\n",
		tag, hcur, kind, ii.XHotspot, ii.YHotspot, visible, showing)

	if outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return
	}
	path := filepath.Join(outDir, fmt.Sprintf("cursor-%s.png", tag))
	f, err := os.Create(path)
	if err != nil {
		return
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return
	}
	fmt.Printf("  [capture %s] wrote %s\n", tag, path)
	_ = windows.Handle(0)
}
