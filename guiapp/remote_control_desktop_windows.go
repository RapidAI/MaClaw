//go:build windows

package guiapp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"strings"
	"unicode/utf16"
	"unsafe"
)

var (
	procRCGetDC         = user32.NewProc("GetDC")
	procRCSetCursorPos  = user32.NewProc("SetCursorPos")
	procRCMouseEvent    = user32.NewProc("mouse_event")
	procRCKeybdEvent    = user32.NewProc("keybd_event")
	procRCSendInput     = user32.NewProc("SendInput")
	procRCSetStretchBlt = gdi32.NewProc("SetStretchBltMode")
	procRCStretchBlt    = gdi32.NewProc("StretchBlt")
	procRCSetBrushOrgEx = gdi32.NewProc("SetBrushOrgEx")
)

const (
	rcStretchHalftone = 4
	rcCaptureBlt      = 0x40000000
	rcMouseEventFLeftDown   = 0x0002
	rcMouseEventFLeftUp     = 0x0004
	rcMouseEventFRightDown  = 0x0008
	rcMouseEventFRightUp    = 0x0010
	rcMouseEventFMiddleDown = 0x0020
	rcMouseEventFMiddleUp   = 0x0040
	rcMouseEventFWheel      = 0x0800

	rcKeyEventFExtendedKey = 0x0001
	rcKeyEventFKeyUp       = 0x0002
	rcKeyEventFUnicode     = 0x0004

	rcInputKeyboard = 1
)

type rcKeybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// On amd64 Windows, INPUT is 40 bytes (4-byte type + 4-byte padding + 32-byte union).
type rcInput struct {
	Type uint32
	_    uint32
	Ki   rcKeybdInput
	_    [8]byte
}

func captureDesktopFrameJPEG(maxWidth, quality int) (desktopFrameResult, error) {
	widthPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	heightPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	srcW := int(widthPtr)
	srcH := int(heightPtr)
	if srcW <= 0 || srcH <= 0 {
		return desktopFrameResult{}, fmt.Errorf("failed to get screen dimensions: %dx%d", srcW, srcH)
	}

	var hDesktop uintptr
	hDC, _, dcErr := procRCGetDC.Call(0)
	if hDC == 0 {
		hDesktop, _, _ = procGetDesktopWindow.Call()
		hDC, _, dcErr = procGetWindowDC.Call(hDesktop)
	}
	if hDC == 0 {
		return desktopFrameResult{}, fmt.Errorf("GetDC failed: %v", dcErr)
	}
	defer procReleaseDC.Call(hDesktop, hDC)

	memDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if memDC == 0 {
		return desktopFrameResult{}, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procScreenshotDeleteDC.Call(memDC)

	dstW, dstH := srcW, srcH
	if maxWidth > 0 && srcW > maxWidth {
		dstW = maxWidth
		dstH = int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
		if dstH < 1 {
			dstH = 1
		}
	}

	readBitmapRGBA := func(bmDC, bm uintptr, w, h int) (*image.RGBA, error) {
		bmi := bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      -int32(h), // top-down
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: biRGB,
		}
		pixelData := make([]byte, w*h*4)
		r, _, derr := procGetDIBits.Call(
			bmDC, bm, 0, uintptr(h),
			uintptr(unsafe.Pointer(&pixelData[0])),
			uintptr(unsafe.Pointer(&bmi)),
			dibRGBColors,
		)
		if r == 0 {
			return nil, fmt.Errorf("GetDIBits failed: %v", derr)
		}
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < len(pixelData); i += 4 {
			out.Pix[i+0] = pixelData[i+2]
			out.Pix[i+1] = pixelData[i+1]
			out.Pix[i+2] = pixelData[i+0]
			out.Pix[i+3] = 255
		}
		return out, nil
	}

	var img *image.RGBA
	var captureErr error

	// Fast path: GDI HALFTONE StretchBlt directly into the target bitmap.
	if dstW != srcW || dstH != srcH {
		hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(dstW), uintptr(dstH))
		if hBitmap != 0 {
			old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
			_, _, _ = procRCSetStretchBlt.Call(memDC, rcStretchHalftone)
			_, _, _ = procRCSetBrushOrgEx.Call(memDC, 0, 0, 0)
			ret, _, serr := procRCStretchBlt.Call(
				memDC, 0, 0, uintptr(dstW), uintptr(dstH),
				hDC, 0, 0, uintptr(srcW), uintptr(srcH),
				srcCopy,
			)
			if ret != 0 {
				img, captureErr = readBitmapRGBA(memDC, hBitmap, dstW, dstH)
			} else {
				captureErr = fmt.Errorf("StretchBlt failed: %v", serr)
			}
			_, _, _ = procScreenshotSelectObject.Call(memDC, old)
			_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
		}
	}

	// Fallback: native-resolution BitBlt (SRCCOPY, then SRCCOPY|CAPTUREBLT) + Go downsample.
	if img == nil {
		hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(srcW), uintptr(srcH))
		if hBitmap == 0 {
			return desktopFrameResult{}, fmt.Errorf("CreateCompatibleBitmap failed")
		}
		old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
		ret, _, berr := procBitBlt.Call(memDC, 0, 0, uintptr(srcW), uintptr(srcH), hDC, 0, 0, srcCopy)
		if ret == 0 {
			ret, _, berr = procBitBlt.Call(memDC, 0, 0, uintptr(srcW), uintptr(srcH), hDC, 0, 0, srcCopy|rcCaptureBlt)
		}
		if ret == 0 {
			_, _, _ = procScreenshotSelectObject.Call(memDC, old)
			_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
			return desktopFrameResult{}, fmt.Errorf("BitBlt failed: %v", berr)
		}
		fullImg, err := readBitmapRGBA(memDC, hBitmap, srcW, srcH)
		_, _, _ = procScreenshotSelectObject.Call(memDC, old)
		_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
		if err != nil {
			return desktopFrameResult{}, err
		}
		if dstW == srcW && dstH == srcH {
			img = fullImg
		} else {
			img = image.NewRGBA(image.Rect(0, 0, dstW, dstH))
			for dy := 0; dy < dstH; dy++ {
				sy := dy * srcH / dstH
				srcRow := sy * fullImg.Stride
				dstRow := dy * img.Stride
				for dx := 0; dx < dstW; dx++ {
					sx := dx * srcW / dstW
					si := srcRow + sx*4
					di := dstRow + dx*4
					img.Pix[di+0] = fullImg.Pix[si+0]
					img.Pix[di+1] = fullImg.Pix[si+1]
					img.Pix[di+2] = fullImg.Pix[si+2]
					img.Pix[di+3] = 255
				}
			}
		}
		_ = captureErr
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
	}
	return desktopFrameResult{
		JPEGBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width:      dstW,
		Height:     dstH,
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       "image/jpeg",
	}, nil
}

func moveCursorNormalized(nx, ny float64) {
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
	wPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	hPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	w, h := int(wPtr), int(hPtr)
	if w <= 1 || h <= 1 {
		return
	}
	px := int(math.Round(nx * float64(w-1)))
	py := int(math.Round(ny * float64(h-1)))
	_, _, _ = procRCSetCursorPos.Call(uintptr(px), uintptr(py))
}

func mouseButtonFlags(button string) (down, up uint32) {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "right":
		return rcMouseEventFRightDown, rcMouseEventFRightUp
	case "middle":
		return rcMouseEventFMiddleDown, rcMouseEventFMiddleUp
	default:
		return rcMouseEventFLeftDown, rcMouseEventFLeftUp
	}
}

func applyRemoteDesktopInput(ev desktopInputEvent) error {
	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case "move":
		moveCursorNormalized(ev.X, ev.Y)
		return nil
	case "down":
		moveCursorNormalized(ev.X, ev.Y)
		down, _ := mouseButtonFlags(ev.Button)
		_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
		return nil
	case "up":
		moveCursorNormalized(ev.X, ev.Y)
		_, up := mouseButtonFlags(ev.Button)
		_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		return nil
	case "click":
		moveCursorNormalized(ev.X, ev.Y)
		down, up := mouseButtonFlags(ev.Button)
		_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
		_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		return nil
	case "dblclick":
		moveCursorNormalized(ev.X, ev.Y)
		down, up := mouseButtonFlags(ev.Button)
		for i := 0; i < 2; i++ {
			_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
			_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		}
		return nil
	case "wheel":
		moveCursorNormalized(ev.X, ev.Y)
		// Browser wheel deltaY > 0 scrolls down; Win32 WHEEL_DELTA negative scrolls down.
		delta := int32(-math.Round(ev.DeltaY * 1.2))
		if delta == 0 {
			return nil
		}
		_, _, _ = procRCMouseEvent.Call(uintptr(rcMouseEventFWheel), 0, 0, uintptr(uint32(delta)), 0)
		return nil
	case "keydown", "keyup":
		vk, ext := mapCodeToWin32VK(ev.Code, ev.Key)
		if vk == 0 {
			return nil
		}
		var flags uint32
		if ext {
			flags |= rcKeyEventFExtendedKey
		}
		if strings.EqualFold(ev.Kind, "keyup") {
			flags |= rcKeyEventFKeyUp
		}
		_, _, _ = procRCKeybdEvent.Call(uintptr(vk), 0, uintptr(flags), 0)
		return nil
	case "text":
		if ev.Text == "" {
			return nil
		}
		units := utf16.Encode([]rune(ev.Text))
		if len(units) == 0 {
			return nil
		}
		inputs := make([]rcInput, 0, len(units)*2)
		for _, u := range units {
			inputs = append(inputs,
				rcInput{Type: rcInputKeyboard, Ki: rcKeybdInput{WScan: u, DwFlags: rcKeyEventFUnicode}},
				rcInput{Type: rcInputKeyboard, Ki: rcKeybdInput{WScan: u, DwFlags: rcKeyEventFUnicode | rcKeyEventFKeyUp}},
			)
		}
		_, _, _ = procRCSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
		return nil
	default:
		return fmt.Errorf("unsupported input kind: %s", ev.Kind)
	}
}

func mapCodeToWin32VK(code, key string) (uint16, bool) {
	c := strings.TrimSpace(code)
	if len(c) == 4 && strings.HasPrefix(c, "Key") {
		ch := c[3]
		if ch >= 'A' && ch <= 'Z' {
			return uint16(ch), false
		}
	}
	if len(c) == 6 && strings.HasPrefix(c, "Digit") {
		ch := c[5]
		if ch >= '0' && ch <= '9' {
			return uint16(ch), false
		}
	}
	switch c {
	case "Enter", "NumpadEnter":
		return 0x0D, c == "NumpadEnter"
	case "Backspace":
		return 0x08, false
	case "Tab":
		return 0x09, false
	case "Escape":
		return 0x1B, false
	case "Space":
		return 0x20, false
	case "Delete":
		return 0x2E, true
	case "Insert":
		return 0x2D, true
	case "Home":
		return 0x24, true
	case "End":
		return 0x23, true
	case "PageUp":
		return 0x21, true
	case "PageDown":
		return 0x22, true
	case "ArrowLeft":
		return 0x25, true
	case "ArrowUp":
		return 0x26, true
	case "ArrowRight":
		return 0x27, true
	case "ArrowDown":
		return 0x28, true
	case "ShiftLeft":
		return 0xA0, false
	case "ShiftRight":
		return 0xA1, false
	case "ControlLeft":
		return 0xA2, false
	case "ControlRight":
		return 0xA3, true
	case "AltLeft":
		return 0xA4, false
	case "AltRight":
		return 0xA5, true
	case "MetaLeft":
		return 0x5B, true
	case "MetaRight":
		return 0x5C, true
	case "Minus":
		return 0xBD, false
	case "Equal":
		return 0xBB, false
	case "BracketLeft":
		return 0xDB, false
	case "BracketRight":
		return 0xDD, false
	case "Backslash":
		return 0xDC, false
	case "Semicolon":
		return 0xBA, false
	case "Quote":
		return 0xDE, false
	case "Comma":
		return 0xBC, false
	case "Period":
		return 0xBE, false
	case "Slash":
		return 0xBF, false
	case "Backquote":
		return 0xC0, false
	case "F1":
		return 0x70, false
	case "F2":
		return 0x71, false
	case "F3":
		return 0x72, false
	case "F4":
		return 0x73, false
	case "F5":
		return 0x74, false
	case "F6":
		return 0x75, false
	case "F7":
		return 0x76, false
	case "F8":
		return 0x77, false
	case "F9":
		return 0x78, false
	case "F10":
		return 0x79, false
	case "F11":
		return 0x7A, false
	case "F12":
		return 0x7B, false
	}
	if len(key) == 1 {
		ch := key[0]
		if ch >= 'a' && ch <= 'z' {
			return uint16(ch - 'a' + 'A'), false
		}
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return uint16(ch), false
		}
	}
	return 0, false
}
