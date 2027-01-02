//go:build windows

package guiapp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"syscall"
	"unsafe"
)

var (
	user32                     = syscall.NewLazyDLL("user32.dll")
	gdi32                      = syscall.NewLazyDLL("gdi32.dll")
	procGetDesktopWindow       = user32.NewProc("GetDesktopWindow")
	procGetWindowDC            = user32.NewProc("GetWindowDC")
	procReleaseDC              = user32.NewProc("ReleaseDC")
	procGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procScreenshotSelectObject = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procStretchBlt             = gdi32.NewProc("StretchBlt")
	procSetStretchBltMode      = gdi32.NewProc("SetStretchBltMode")
	procSetBrushOrgEx          = gdi32.NewProc("SetBrushOrgEx")
	procScreenshotDeleteDC     = gdi32.NewProc("DeleteDC")
	procScreenshotDeleteObject = gdi32.NewProc("DeleteObject")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
)

const (
	smCxScreen   = 0 // SM_CXSCREEN
	smCyScreen   = 1 // SM_CYSCREEN
	srcCopy         = 0x00CC0020
	stretchHalftone = 4 // HALFTONE
	biRGB           = 0
	dibRGBColors    = 0
)

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

// nativeScreenshot captures the entire screen using Windows GDI APIs directly
// from Go, without spawning any external process. Returns base64-encoded PNG.
func nativeScreenshot() (string, error) {
	// Note: DPI awareness is NOT set here. Wails sets Per-Monitor DPI Aware V2
	// during startup, which already ensures GetSystemMetrics returns physical
	// pixel dimensions. The legacy SetProcessDPIAware() was previously called
	// in init() but that conflicted with Wails' DPI initialization, causing
	// frameless window content to be offset/clipped on Windows 10.
	// Per-Monitor V2 is a superset of System DPI Aware, so screenshot capture
	// at full resolution works correctly without any additional DPI calls.
	width, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	height, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	if width == 0 || height == 0 {
		return "", fmt.Errorf("failed to get screen dimensions: %dx%d", width, height)
	}

	w := int(width)
	h := int(height)

	hDesktop, _, _ := procGetDesktopWindow.Call()
	hDC, _, _ := procGetWindowDC.Call(hDesktop)
	if hDC == 0 {
		return "", fmt.Errorf("GetWindowDC failed")
	}
	defer procReleaseDC.Call(hDesktop, hDC)

	memDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if memDC == 0 {
		return "", fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procScreenshotDeleteDC.Call(memDC)

	hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(w), uintptr(h))
	if hBitmap == 0 {
		return "", fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procScreenshotDeleteObject.Call(hBitmap)

	old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
	defer procScreenshotSelectObject.Call(memDC, old)

	ret, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), hDC, 0, 0, srcCopy)
	if ret == 0 {
		return "", fmt.Errorf("BitBlt failed")
	}

	// Read pixel data via GetDIBits.
	bmi := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h), // top-down
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}

	pixelDataSize := w * h * 4
	pixelData := make([]byte, pixelDataSize)

	ret, _, _ = procGetDIBits.Call(
		memDC, hBitmap, 0, uintptr(h),
		uintptr(unsafe.Pointer(&pixelData[0])),
		uintptr(unsafe.Pointer(&bmi)),
		dibRGBColors,
	)
	if ret == 0 {
		return "", fmt.Errorf("GetDIBits failed")
	}

	// Convert BGRA → RGBA and build image.Image.
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < pixelDataSize; i += 4 {
		img.Pix[i+0] = pixelData[i+2] // R ← B
		img.Pix[i+1] = pixelData[i+1] // G ← G
		img.Pix[i+2] = pixelData[i+0] // B ← R
		img.Pix[i+3] = 255            // A
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", fmt.Errorf("png encode: %w", err)
	}

	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// nativeScreenshotThumbRect captures a screen rectangle with GDI StretchBlt
// directly into a gridW×gridH bitmap (~9 KB at 64×36 instead of 16-33 MB for
// a full 2K/4K frame) and returns a gridW×gridH luminance grid (0..255).
// It never builds a PNG or a base64 string; the Skydive diff loop calls it
// every tick. Only the primary screen origin is supported and StretchBlt
// failure is reported so the caller can fall back to the PNG capture path.
func nativeScreenshotThumbRect(x, y, w, h, gridW, gridH int) ([]byte, error) {
	if w <= 0 || h <= 0 || gridW <= 0 || gridH <= 0 {
		return nil, fmt.Errorf("bad thumb rect: %dx%d", w, h)
	}
	if x < 0 || y < 0 {
		return nil, fmt.Errorf("thumb origin negative: %d,%d", x, y)
	}
	hDesktop, _, _ := procGetDesktopWindow.Call()
	hDC, _, _ := procGetWindowDC.Call(hDesktop)
	if hDC == 0 {
		return nil, fmt.Errorf("GetWindowDC failed")
	}
	defer procReleaseDC.Call(hDesktop, hDC)
	memDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procScreenshotDeleteDC.Call(memDC)
	hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(gridW), uintptr(gridH))
	if hBitmap == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procScreenshotDeleteObject.Call(hBitmap)
	old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
	defer procScreenshotSelectObject.Call(memDC, old)
	procSetStretchBltMode.Call(memDC, stretchHalftone)
	procSetBrushOrgEx.Call(memDC, 0, 0, 0)
	ret, _, _ := procStretchBlt.Call(
		memDC, 0, 0, uintptr(gridW), uintptr(gridH),
		hDC, uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		srcCopy,
	)
	if ret == 0 {
		return nil, fmt.Errorf("StretchBlt failed")
	}
	bmi := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(gridW),
		BiHeight:      -int32(gridH),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	pixelData := make([]byte, gridW*gridH*4)
	ret, _, _ = procGetDIBits.Call(
		memDC, hBitmap, 0, uintptr(gridH),
		uintptr(unsafe.Pointer(&pixelData[0])),
		uintptr(unsafe.Pointer(&bmi)),
		dibRGBColors,
	)
	if ret == 0 {
		return nil, fmt.Errorf("GetDIBits failed")
	}
	out := make([]byte, gridW*gridH)
	for i := 0; i < gridW*gridH; i++ {
		off := i * 4
		out[i] = byte((uint32(pixelData[off]) + uint32(pixelData[off+1]) + uint32(pixelData[off+2])) / 3)
	}
	return out, nil
}

// nativeScreenshotThumbScreen captures the primary screen with GDI and
// returns a gridW×gridH luminance grid plus the screen pixel size.
func nativeScreenshotThumbScreen(gridW, gridH int) ([]byte, int, int, error) {
	width, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	height, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	if width == 0 || height == 0 {
		return nil, 0, 0, fmt.Errorf("failed to get screen dimensions: %dx%d", width, height)
	}
	pixels, err := nativeScreenshotThumbRect(0, 0, int(width), int(height), gridW, gridH)
	if err != nil {
		return nil, 0, 0, err
	}
	return pixels, int(width), int(height), nil
}

// downsampleBGRAToLuminance area-averages a BGRA bitmap into a gridW×gridH
// luminance grid. It is shared with tests.
func downsampleBGRAToLuminance(pixelData []byte, w, h, gridW, gridH int) []byte {
	out := make([]byte, gridW*gridH)
	for gy := 0; gy < gridH; gy++ {
		y0 := gy * h / gridH
		y1 := (gy + 1) * h / gridH
		if y1 <= y0 {
			y1 = y0 + 1
			if y1 > h {
				y1 = h
			}
		}
		for gx := 0; gx < gridW; gx++ {
			x0 := gx * w / gridW
			x1 := (gx + 1) * w / gridW
			if x1 <= x0 {
				x1 = x0 + 1
				if x1 > w {
					x1 = w
				}
			}
			var sum, n uint64
			for py := y0; py < y1; py++ {
				row := py * w * 4
				for px := x0; px < x1; px++ {
					i := row + px*4
					if i+2 >= len(pixelData) {
						continue
					}
					sum += (uint64(pixelData[i]) + uint64(pixelData[i+1]) + uint64(pixelData[i+2])) / 3
					n++
				}
			}
			if n > 0 {
				out[gy*gridW+gx] = byte(sum / n)
			}
		}
	}
	return out
}
