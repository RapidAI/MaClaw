//go:build windows

package guiapp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/rdpd"
	xdraw "golang.org/x/image/draw"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procRCGetCurrentTID    = kernel32.NewProc("GetCurrentThreadId")
	procRCGetDC            = user32.NewProc("GetDC")
	procRCCreateDCW        = gdi32.NewProc("CreateDCW")
	procRCOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procRCGetThreadDesktop = user32.NewProc("GetThreadDesktop")
	procRCSetThreadDesktop = user32.NewProc("SetThreadDesktop")
	procRCCloseDesktop     = user32.NewProc("CloseDesktop")
	procRCSetCursorPos     = user32.NewProc("SetCursorPos")
	procRCMouseEvent       = user32.NewProc("mouse_event")
	procRCKeybdEvent       = user32.NewProc("keybd_event")
	procRCSendInput        = user32.NewProc("SendInput")
	procRCSetStretchBlt    = gdi32.NewProc("SetStretchBltMode")
	procRCStretchBlt       = gdi32.NewProc("StretchBlt")
	procRCSetBrushOrgEx    = gdi32.NewProc("SetBrushOrgEx")
)

const (
	rcStretchHalftone        = 4
	rcCaptureBlt             = 0x40000000
	rcDesktopReadObject      = 0x0001
	rcDesktopWriteObj        = 0x0080
	rcErrAccessDenied        = syscall.Errno(5)
	rcMouseEventFMove        = 0x0001
	rcMouseEventFLeftDown    = 0x0002
	rcMouseEventFLeftUp      = 0x0004
	rcMouseEventFRightDown   = 0x0008
	rcMouseEventFRightUp     = 0x0010
	rcMouseEventFMiddleDown  = 0x0020
	rcMouseEventFMiddleUp    = 0x0040
	rcMouseEventFWheel       = 0x0800
	rcMouseEventFVirtualDesk = 0x4000
	rcMouseEventFAbsolute    = 0x8000

	rcKeyEventFExtendedKey = 0x0001
	rcKeyEventFKeyUp       = 0x0002
	rcKeyEventFUnicode     = 0x0004

	rcInputMouse    = 0
	rcInputKeyboard = 1
)

type rcMouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

// On amd64 Windows, INPUT is 40 bytes (4-byte type + 4-byte padding + 32-byte union).
type rcMouseInputWrap struct {
	Type uint32
	_    uint32
	Mi   rcMouseInput
}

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

var (
	rcAudioOnce    sync.Once
	rcAudioBackend *rdpd.WindowsAudioBackend
	rcTileDiffer   = rdpd.NewTileDiffer(rdpd.DefaultTileSize)
	rcDXGI         = rdpd.NewDXGIDuplicator()
	rcGDIFailUntil atomic.Int64
)

func captureDesktopRGBA(maxWidth int) (*image.RGBA, int, int, error) {
	type captureOut struct {
		img  *image.RGBA
		srcW int
		srcH int
		err  error
	}
	ch := make(chan captureOut, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		// 0. Preferred: GPU DXGI Desktop Duplication (bypasses GDI BitBlt limits).
		if img, sw, sh, dxErr := rcDXGI.CaptureRGBA(maxWidth); dxErr == nil {
			rcGDIFailUntil.Store(0)
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=dxgi src=%dx%d", sw, sh)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		} else {
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] dxgi_fallback err=%v", dxErr)
			}
		}

		// Fast path: if all GDI BitBlt methods recently failed on this host and
		// PrintWindow worked, jump straight to PrintWindow for 15s to save ~90ms/frame.
		if until := rcGDIFailUntil.Load(); until > 0 && time.Now().UnixNano() < until {
			if img, sw, sh, pwErr := captureDesktopRGBAViaPrintWindow(maxWidth); pwErr == nil {
				ch <- captureOut{img: img, srcW: sw, srcH: sh}
				return
			}
			rcGDIFailUntil.Store(0)
		}

		// 1. Try default desktop via GetDC(0) WITHOUT switching thread desktop.
		img, sw, sh, err1 := captureDesktopRGBAWithDC(maxWidth, "getdc")
		if err1 == nil {
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=getdc src=%dx%d", sw, sh)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		}

		// 1b. Try GetWindowDC(GetDesktopWindow()) (matches nativeScreenshot).
		img, sw, sh, err1b := captureDesktopRGBAWithDC(maxWidth, "windowdc")
		if err1b == nil {
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=windowdc src=%dx%d (getdc_err=%v)", sw, sh, err1)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		}

		// 2. Try GDI CreateDCW("DISPLAY") (works better on some multi-GPU/DWM drivers).
		img, sw, sh, err2 := captureDesktopRGBAWithDC(maxWidth, "createdc_display")
		if err2 == nil {
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=createdc_display src=%dx%d (getdc_err=%v)", sw, sh, err1)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		}

		// 3. Fallback: attach thread to active input desktop (OpenInputDesktop + SetThreadDesktop).
		tid, _, _ := procRCGetCurrentTID.Call()
		prevDesk, _, _ := procRCGetThreadDesktop.Call(tid)
		hInput, _, openErr := procRCOpenInputDesktop.Call(0, 0, rcDesktopReadObject|rcDesktopWriteObj)
		var setDeskOK uintptr
		var setDeskErr error
		if hInput != 0 {
			setDeskOK, _, setDeskErr = procRCSetThreadDesktop.Call(hInput)
			if setDeskOK != 0 && prevDesk != 0 {
				defer procRCSetThreadDesktop.Call(prevDesk)
			}
			defer procRCCloseDesktop.Call(hInput)
		}
		img, sw, sh, err3 := captureDesktopRGBAWithDC(maxWidth, "getdc")
		if err3 == nil {
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=input_desk_getdc src=%dx%d", sw, sh)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		}

		// 4. Final fallback: PrintWindow composite via corelib/remote.NativeScreenshot.
		// On WDDM indirect displays / RDP sessions where both DXGI and GDI BitBlt
		// return ERROR_ACCESS_DENIED / E_ACCESSDENIED, PW_RENDERFULLCONTENT still
		// paints each visible top-level window into a memory DC.
		if img, sw, sh, pwErr := captureDesktopRGBAViaPrintWindow(maxWidth); pwErr == nil {
			rcGDIFailUntil.Store(time.Now().Add(15 * time.Second).UnixNano())
			if rcDiagAllow(&rcDiagLastCap, 10*time.Second) {
				log.Printf("[rc-capture] ok method=printwindow src=%dx%d (getdc_err=%v)", sw, sh, err1)
			}
			ch <- captureOut{img: img, srcW: sw, srcH: sh}
			return
		} else {
			log.Printf("[rc-capture] all_failed getdc_err=%v createdc_err=%v input_desk=(open=%v:%v set=%v:%v) input_err=%v printwindow_err=%v",
				err1, err2, hInput != 0, openErr, setDeskOK != 0, setDeskErr, err3, pwErr)
		}
		finalErr := err1
		if err3 != nil && err3.Error() != err1.Error() {
			finalErr = fmt.Errorf("%v (fallback: %v)", err1, err3)
		}
		ch <- captureOut{srcW: sw, srcH: sh, err: finalErr}
	}()
	out := <-ch
	return out.img, out.srcW, out.srcH, out.err
}

func captureDesktopRGBAViaPrintWindow(maxWidth int) (*image.RGBA, int, int, error) {
	return captureDesktopRGBAViaPrintWindowForMonitor(maxWidth, nil)
}

func captureDesktopRGBAViaPrintWindowForMonitor(maxWidth int, targetMon *mrdp.Monitor) (*image.RGBA, int, int, error) {
	b64, err := remote.NativeScreenshot()
	if err != nil {
		return nil, 0, 0, err
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, 0, 0, err
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, err
	}
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, fmt.Errorf("printwindow: empty frame")
	}
	var full *image.RGBA
	if r, ok := src.(*image.RGBA); ok {
		full = r
	} else {
		full = image.NewRGBA(image.Rect(0, 0, srcW, srcH))
		draw.Draw(full, full.Bounds(), src, sb.Min, draw.Src)
	}
	// If NativeScreenshot captured a multi-monitor virtual desktop (e.g. 6576x2160),
	// crop to the requested monitor (or primary monitor by default) so 4K text isn't
	// squashed vertically to ~631px and normalized SendInput coords stay 1:1.
	vLeft, vTop, _, _ := rdpd.VirtualDesktopBounds()
	monX, monY, monW, monH := 0, 0, 0, 0
	if targetMon != nil && targetMon.Width > 0 && targetMon.Height > 0 {
		monX, monY, monW, monH = targetMon.X, targetMon.Y, targetMon.Width, targetMon.Height
	} else {
		priWPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
		priHPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
		monW, monH = int(int32(priWPtr)), int(int32(priHPtr))
	}
	if r, ok := cropPrimaryMonitorRect(srcW, srcH, monW, monH, vLeft-monX, vTop-monY); ok {
		cropped := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		draw.Draw(cropped, cropped.Bounds(), full, image.Pt(full.Bounds().Min.X+r.Min.X, full.Bounds().Min.Y+r.Min.Y), draw.Src)
		full = cropped
		srcW, srcH = r.Dx(), r.Dy()
	}
	if maxWidth <= 0 || srcW <= maxWidth {
		return full, srcW, srcH, nil
	}
	dstW := maxWidth
	dstH := int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), full, full.Bounds(), draw.Src, nil)
	return dst, srcW, srcH, nil
}

// drawRemoteCursorOverlay composites a crisp arrow cursor at the current
// hardware cursor position so PrintWindow/DXGI frames always show the pointer.
func drawRemoteCursorOverlay(img *image.RGBA, srcW, srcH int) {
	if img == nil {
		return
	}
	nx, ny, vis := rdpd.CurrentCursorNormalized(srcW, srcH)
	if !vis {
		return
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 1 || h <= 1 {
		return
	}
	cx := b.Min.X + int(math.Round(nx*float64(w-1)))
	cy := b.Min.Y + int(math.Round(ny*float64(h-1)))
	// 12x17 classic pointer bitmap: .=transparent, 1=black outline, 2=white fill.
	const ptr = "" +
		"1..........." +
		"11.........." +
		"121........." +
		"1221........" +
		"12221......." +
		"122221......" +
		"1222221....." +
		"12222221...." +
		"122222221..." +
		"1222222221.." +
		"12222211111." +
		"1221221....." +
		"121.1221...." +
		"11..1221...." +
		"1....1221..." +
		".....1221..." +
		"......11...."
	const pw = 12
	rows := len(ptr) / pw
	scale := 1
	if w > 1920 {
		scale = 2
	}
	for ry := 0; ry < rows; ry++ {
		for rx := 0; rx < pw; rx++ {
			ch := ptr[ry*pw+rx]
			if ch == '.' {
				continue
			}
			var r, g, bl uint8
			if ch == '2' {
				r, g, bl = 255, 255, 255
			}
			for sy := 0; sy < scale; sy++ {
				py := cy + ry*scale + sy
				if py < b.Min.Y || py >= b.Max.Y {
					continue
				}
				for sx := 0; sx < scale; sx++ {
					px := cx + rx*scale + sx
					if px < b.Min.X || px >= b.Max.X {
						continue
					}
					off := img.PixOffset(px, py)
					img.Pix[off] = r
					img.Pix[off+1] = g
					img.Pix[off+2] = bl
					img.Pix[off+3] = 255
				}
			}
		}
	}
}

func enumLocalMonitors() []mrdp.Monitor {
	return rdpd.EnumWindowsMonitors()
}

func captureDesktopTileFrame(maxWidth, quality int, forceFull, showCursor bool) (any, error) {
	img, srcW, srcH, err := captureDesktopRGBA(maxWidth)
	if err != nil {
		return nil, err
	}
	if showCursor {
		drawRemoteCursorOverlay(img, srcW, srcH)
	}
	return rcTileDiffer.Diff(img, quality, forceFull), nil
}

func captureDesktopFrameROICrop(req desktopFrameRequest, showCursor bool) (desktopFrameResult, error) {
	monitors := rdpd.EnumWindowsMonitors()
	targetMon, hasMon := rdpd.ResolveMonitor(monitors, req.DisplayID)
	// Fast path: directly BitBlt only the requested ROI rectangle from the
	// target monitor's DC region (avoids copying & converting a full 33MB 4K
	// desktop when the mobile user is zoomed into a small region). Skip when
	// cursor overlay is requested so drawRemoteCursorOverlay paints accurately.
	if !showCursor {
		if res, err := captureDesktopROICropDirectGDI(req, targetMon, hasMon); err == nil {
			if hasMon {
				res.DisplayID = targetMon.ID
			}
			return res, nil
		}
	}
	// Fallback: capture full-resolution target monitor and crop.
	var (
		img        *image.RGBA
		srcW, srcH int
		err        error
	)
	if hasMon && (!targetMon.Primary || targetMon.X != 0 || targetMon.Y != 0) {
		img, srcW, srcH, err = captureDesktopMonitorRGBA(targetMon, 0)
	} else {
		img, srcW, srcH, err = captureDesktopRGBA(0)
	}
	if err != nil {
		return desktopFrameResult{}, err
	}
	if showCursor {
		drawRemoteCursorOverlay(img, srcW, srcH)
	}
	res, err := cropAndEncodeDesktopImage(img, srcW, srcH, req)
	if err == nil && hasMon {
		res.DisplayID = targetMon.ID
	}
	return res, err
}

func captureDesktopROICropDirectGDI(req desktopFrameRequest, mon mrdp.Monitor, hasMon bool) (desktopFrameResult, error) {
	originX, originY := 0, 0
	var srcW, srcH int
	if hasMon && mon.Width > 0 && mon.Height > 0 {
		originX, originY, srcW, srcH = mon.X, mon.Y, mon.Width, mon.Height
	} else {
		widthPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
		heightPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
		srcW = int(widthPtr)
		srcH = int(heightPtr)
	}
	if srcW <= 0 || srcH <= 0 {
		return desktopFrameResult{}, fmt.Errorf("invalid screen dimensions: %dx%d", srcW, srcH)
	}
	cx := math.Max(0, math.Min(1, req.CropX))
	cy := math.Max(0, math.Min(1, req.CropY))
	cw := math.Max(0.05, math.Min(1-cx, req.CropW))
	ch := math.Max(0.05, math.Min(1-cy, req.CropH))

	x0 := int(math.Floor(cx * float64(srcW)))
	y0 := int(math.Floor(cy * float64(srcH)))
	x1 := int(math.Ceil((cx + cw) * float64(srcW)))
	y1 := int(math.Ceil((cy + ch) * float64(srcH)))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > srcW {
		x1 = srcW
	}
	if y1 > srcH {
		y1 = srcH
	}
	cropW, cropH := x1-x0, y1-y0
	if cropW < 16 || cropH < 16 {
		return desktopFrameResult{}, fmt.Errorf("roi too small")
	}

	hDC, _, dcErr := procRCGetDC.Call(0)
	if hDC == 0 {
		return desktopFrameResult{}, fmt.Errorf("GetDC failed: %v", dcErr)
	}
	defer procReleaseDC.Call(0, hDC)

	memDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if memDC == 0 {
		return desktopFrameResult{}, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procScreenshotDeleteDC.Call(memDC)

	hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(cropW), uintptr(cropH))
	if hBitmap == 0 {
		return desktopFrameResult{}, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
	srcX, srcY := uintptr(int32(originX+x0)), uintptr(int32(originY+y0))
	ret, _, berr := procBitBlt.Call(memDC, 0, 0, uintptr(cropW), uintptr(cropH), hDC, srcX, srcY, srcCopy)
	if ret == 0 {
		ret, _, berr = procBitBlt.Call(memDC, 0, 0, uintptr(cropW), uintptr(cropH), hDC, srcX, srcY, srcCopy|rcCaptureBlt)
	}
	if ret == 0 {
		_, _, _ = procScreenshotSelectObject.Call(memDC, old)
		_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
		return desktopFrameResult{}, fmt.Errorf("BitBlt ROI failed: %v", berr)
	}

	bmi := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(cropW),
		BiHeight:      -int32(cropH),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	pixelData := make([]byte, cropW*cropH*4)
	r, _, derr := procGetDIBits.Call(
		memDC, hBitmap, 0, uintptr(cropH),
		uintptr(unsafe.Pointer(&pixelData[0])),
		uintptr(unsafe.Pointer(&bmi)),
		dibRGBColors,
	)
	_, _, _ = procScreenshotSelectObject.Call(memDC, old)
	_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
	if r == 0 {
		return desktopFrameResult{}, fmt.Errorf("GetDIBits ROI failed: %v", derr)
	}
	for i := 0; i < len(pixelData); i += 4 {
		pixelData[i+0], pixelData[i+2] = pixelData[i+2], pixelData[i+0]
		pixelData[i+3] = 255
	}
	roiImg := &image.RGBA{Pix: pixelData, Stride: cropW * 4, Rect: image.Rect(0, 0, cropW, cropH)}
	subReq := req
	subReq.CropX, subReq.CropY, subReq.CropW, subReq.CropH = 0, 0, 1, 1
	res, err := cropAndEncodeDesktopImage(roiImg, srcW, srcH, subReq)
	if err != nil {
		return desktopFrameResult{}, err
	}
	res.CropX = float64(x0) / float64(srcW)
	res.CropY = float64(y0) / float64(srcH)
	res.CropW = float64(cropW) / float64(srcW)
	res.CropH = float64(cropH) / float64(srcH)
	return res, nil
}

func captureDesktopMonitorRGBA(mon mrdp.Monitor, maxWidth int) (*image.RGBA, int, int, error) {
	if mon.Width <= 0 || mon.Height <= 0 {
		return captureDesktopRGBA(maxWidth)
	}
	// If GDI BitBlt recently failed on this host (WDDM/RDP), jump straight to
	// PrintWindow cropped to the target monitor to avoid wasted GDI syscalls.
	if until := rcGDIFailUntil.Load(); until > 0 && time.Now().UnixNano() < until {
		if img, sw, sh, pwErr := captureDesktopRGBAViaPrintWindowForMonitor(maxWidth, &mon); pwErr == nil {
			return img, sw, sh, nil
		}
		rcGDIFailUntil.Store(0)
	}
	// Try direct GDI BitBlt from the monitor's virtual desktop rect first.
	hDC, _, dcErr := procRCGetDC.Call(0)
	if hDC != 0 {
		defer procReleaseDC.Call(0, hDC)
		memDC, _, _ := procCreateCompatibleDC.Call(hDC)
		if memDC != 0 {
			defer procScreenshotDeleteDC.Call(memDC)
			dstW, dstH := mon.Width, mon.Height
			if maxWidth > 0 && mon.Width > maxWidth {
				dstW = maxWidth
				dstH = int(math.Round(float64(mon.Height) * float64(maxWidth) / float64(mon.Width)))
				if dstH < 1 {
					dstH = 1
				}
			}
			hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(dstW), uintptr(dstH))
			if hBitmap != 0 {
				old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
				var ret uintptr
				if dstW != mon.Width || dstH != mon.Height {
					_, _, _ = procRCSetStretchBlt.Call(memDC, rcStretchHalftone)
					_, _, _ = procRCSetBrushOrgEx.Call(memDC, 0, 0, 0)
					ret, _, _ = procRCStretchBlt.Call(
						memDC, 0, 0, uintptr(dstW), uintptr(dstH),
						hDC, uintptr(int32(mon.X)), uintptr(int32(mon.Y)), uintptr(mon.Width), uintptr(mon.Height),
						srcCopy,
					)
				} else {
					ret, _, _ = procBitBlt.Call(
						memDC, 0, 0, uintptr(dstW), uintptr(dstH),
						hDC, uintptr(int32(mon.X)), uintptr(int32(mon.Y)),
						srcCopy,
					)
				}
				if ret != 0 {
					bmi := bitmapInfoHeader{
						BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
						BiWidth:       int32(dstW),
						BiHeight:      -int32(dstH),
						BiPlanes:      1,
						BiBitCount:    32,
						BiCompression: biRGB,
					}
					pixelData := make([]byte, dstW*dstH*4)
					r, _, _ := procGetDIBits.Call(
						memDC, hBitmap, 0, uintptr(dstH),
						uintptr(unsafe.Pointer(&pixelData[0])),
						uintptr(unsafe.Pointer(&bmi)),
						dibRGBColors,
					)
					_, _, _ = procScreenshotSelectObject.Call(memDC, old)
					_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
					if r != 0 {
						for i := 0; i < len(pixelData); i += 4 {
							pixelData[i+0], pixelData[i+2] = pixelData[i+2], pixelData[i+0]
							pixelData[i+3] = 255
						}
						return &image.RGBA{Pix: pixelData, Stride: dstW * 4, Rect: image.Rect(0, 0, dstW, dstH)}, mon.Width, mon.Height, nil
					}
				} else {
					_, _, _ = procScreenshotSelectObject.Call(memDC, old)
					_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
				}
			}
		}
	}
	// Fallback: PrintWindow virtual desktop cropped to target monitor.
	img, sw, sh, pwErr := captureDesktopRGBAViaPrintWindowForMonitor(maxWidth, &mon)
	if pwErr == nil {
		return img, sw, sh, nil
	}
	return nil, 0, 0, fmt.Errorf("monitor %s capture failed: dc=%v pw=%v", mon.ID, dcErr, pwErr)
}

func captureDesktopFrameJPEG(maxWidth, quality int, showCursor bool, displayID string) (desktopFrameResult, error) {
	monitors := rdpd.EnumWindowsMonitors()
	targetMon, hasMon := rdpd.ResolveMonitor(monitors, displayID)
	var (
		img        *image.RGBA
		srcW, srcH int
		err        error
	)
	if hasMon && (!targetMon.Primary || targetMon.X != 0 || targetMon.Y != 0) {
		img, srcW, srcH, err = captureDesktopMonitorRGBA(targetMon, maxWidth)
	} else {
		img, srcW, srcH, err = captureDesktopRGBA(maxWidth)
	}
	if err != nil {
		return desktopFrameResult{}, err
	}
	if showCursor {
		drawRemoteCursorOverlay(img, srcW, srcH)
	}
	b := img.Bounds()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
	}
	res := desktopFrameResult{
		JPEGBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width:      b.Dx(),
		Height:     b.Dy(),
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       "image/jpeg",
	}
	if hasMon {
		res.DisplayID = targetMon.ID
	}
	return res, nil
}

func captureDesktopRGBAWithDC(maxWidth int, dcKind string) (*image.RGBA, int, int, error) {
	widthPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	heightPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	srcW := int(widthPtr)
	srcH := int(heightPtr)
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, fmt.Errorf("failed to get screen dimensions: %dx%d", srcW, srcH)
	}

	var hDesktop uintptr
	var hDC uintptr
	var dcErr error
	if dcKind == "createdc_display" {
		displayPtr, _ := syscall.UTF16PtrFromString("DISPLAY")
		hDC, _, dcErr = procRCCreateDCW.Call(uintptr(unsafe.Pointer(displayPtr)), 0, 0, 0)
		if hDC == 0 {
			return nil, srcW, srcH, fmt.Errorf("CreateDCW(DISPLAY) failed: %v", dcErr)
		}
		defer procScreenshotDeleteDC.Call(hDC)
	} else if dcKind == "windowdc" {
		hDesktop, _, _ = procGetDesktopWindow.Call()
		hDC, _, dcErr = procGetWindowDC.Call(hDesktop)
		if hDC == 0 {
			return nil, srcW, srcH, fmt.Errorf("GetWindowDC failed: %v", dcErr)
		}
		defer procReleaseDC.Call(hDesktop, hDC)
	} else {
		hDC, _, dcErr = procRCGetDC.Call(0)
		if hDC == 0 {
			hDesktop, _, _ = procGetDesktopWindow.Call()
			hDC, _, dcErr = procGetWindowDC.Call(hDesktop)
		}
		if hDC == 0 {
			return nil, srcW, srcH, fmt.Errorf("GetDC failed: %v", dcErr)
		}
		defer procReleaseDC.Call(hDesktop, hDC)
	}

	memDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if memDC == 0 {
		return nil, 0, 0, fmt.Errorf("CreateCompatibleDC failed")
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
			BiHeight:      -int32(h),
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
		// Convert BGRA -> RGBA in-place to avoid allocating a second 33MB 4K buffer.
		for i := 0; i < len(pixelData); i += 4 {
			pixelData[i+0], pixelData[i+2] = pixelData[i+2], pixelData[i+0]
			pixelData[i+3] = 255
		}
		return &image.RGBA{
			Pix:    pixelData,
			Stride: w * 4,
			Rect:   image.Rect(0, 0, w, h),
		}, nil
	}

	var img *image.RGBA
	if dstW != srcW || dstH != srcH {
		hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(dstW), uintptr(dstH))
		if hBitmap != 0 {
			old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
			_, _, _ = procRCSetStretchBlt.Call(memDC, rcStretchHalftone)
			_, _, _ = procRCSetBrushOrgEx.Call(memDC, 0, 0, 0)
			ret, _, _ := procRCStretchBlt.Call(
				memDC, 0, 0, uintptr(dstW), uintptr(dstH),
				hDC, 0, 0, uintptr(srcW), uintptr(srcH),
				srcCopy,
			)
			if ret != 0 {
				img, _ = readBitmapRGBA(memDC, hBitmap, dstW, dstH)
			}
			_, _, _ = procScreenshotSelectObject.Call(memDC, old)
			_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
		}
	}

	if img == nil {
		hBitmap, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(srcW), uintptr(srcH))
		if hBitmap == 0 {
			return nil, 0, 0, fmt.Errorf("CreateCompatibleBitmap failed")
		}
		old, _, _ := procScreenshotSelectObject.Call(memDC, hBitmap)
		ret, _, berr := procBitBlt.Call(memDC, 0, 0, uintptr(srcW), uintptr(srcH), hDC, 0, 0, srcCopy)
		if ret == 0 {
			ret, _, berr = procBitBlt.Call(memDC, 0, 0, uintptr(srcW), uintptr(srcH), hDC, 0, 0, srcCopy|rcCaptureBlt)
		}
		if ret == 0 {
			_, _, _ = procScreenshotSelectObject.Call(memDC, old)
			_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
			if berr == rcErrAccessDenied {
				return nil, 0, 0, fmt.Errorf("BitBlt failed: Access is denied (被控端可能处于锁屏、UAC 弹窗、断开的 RDP 会话或被安全软件拦截截屏)")
			}
			return nil, 0, 0, fmt.Errorf("BitBlt failed: %v", berr)
		}
		fullImg, err := readBitmapRGBA(memDC, hBitmap, srcW, srcH)
		_, _, _ = procScreenshotSelectObject.Call(memDC, old)
		_, _, _ = procScreenshotDeleteObject.Call(hBitmap)
		if err != nil {
			return nil, 0, 0, err
		}
		if dstW == srcW && dstH == srcH {
			img = fullImg
		} else {
			img = image.NewRGBA(image.Rect(0, 0, dstW, dstH))
			xdraw.ApproxBiLinear.Scale(img, img.Bounds(), fullImg, fullImg.Bounds(), draw.Src, nil)
		}
	}
	return img, srcW, srcH, nil
}

func withInputDesktop(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid, _, _ := procRCGetCurrentTID.Call()
	prevDesk, _, _ := procRCGetThreadDesktop.Call(tid)
	hInput, _, _ := procRCOpenInputDesktop.Call(0, 0, rcDesktopReadObject|rcDesktopWriteObj)
	if hInput != 0 {
		if ok, _, _ := procRCSetThreadDesktop.Call(hInput); ok != 0 && prevDesk != 0 {
			defer procRCSetThreadDesktop.Call(prevDesk)
		}
		defer procRCCloseDesktop.Call(hInput)
	}
	fn()
}

func sendMouseInputAbs(nx, ny float64, flags uint32, mouseData uint32, displayID string) bool {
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
	ax := int32(math.Round(nx * 65535))
	ay := int32(math.Round(ny * 65535))
	extraFlags := uint32(0)
	if id := strings.TrimSpace(displayID); id != "" && !strings.EqualFold(id, "primary") && id != "0" {
		if mon, ok := rdpd.ResolveMonitor(rdpd.EnumWindowsMonitors(), id); ok {
			vx, vy, vw, vh := rdpd.VirtualDesktopBounds()
			if vw > 1 && vh > 1 {
				ax, ay = rdpd.MonitorNormToVirtualAbs(mon, nx, ny, vx, vy, vw, vh)
				extraFlags = rcMouseEventFVirtualDesk
			}
		}
	}
	in := rcMouseInputWrap{
		Type: rcInputMouse,
		Mi: rcMouseInput{
			Dx:        ax,
			Dy:        ay,
			MouseData: mouseData,
			DwFlags:   flags | rcMouseEventFMove | rcMouseEventFAbsolute | extraFlags,
		},
	}
	ret, _, err := procRCSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if ret != 0 {
		return true
	}
	// Retry once attached to the active input desktop (handles desktop switches / thread mismatch).
	var retryOK bool
	var retryErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		withInputDesktop(func() {
			r2, _, e2 := procRCSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
			retryOK = r2 != 0
			retryErr = e2
		})
	}()
	<-done
	if retryOK {
		return true
	}
	if rcDiagAllow(&rcDiagLastInput, 5*time.Second) {
		log.Printf("[rc-input] SendInput(mouse) failed flags=0x%x err=%v retry_err=%v", flags, err, retryErr)
	}
	return false
}

func moveCursorNormalized(nx, ny float64, displayID string) bool {
	if sendMouseInputAbs(nx, ny, 0, 0, displayID) {
		return true
	}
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
	var px, py int
	if mon, ok := rdpd.ResolveMonitor(rdpd.EnumWindowsMonitors(), displayID); ok && mon.Width > 1 && mon.Height > 1 {
		px = mon.X + int(math.Round(nx*float64(mon.Width-1)))
		py = mon.Y + int(math.Round(ny*float64(mon.Height-1)))
	} else {
		wPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
		hPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
		w, h := int(wPtr), int(hPtr)
		if w <= 1 || h <= 1 {
			return false
		}
		px = int(math.Round(nx * float64(w-1)))
		py = int(math.Round(ny * float64(h-1)))
	}
	ret, _, err := procRCSetCursorPos.Call(uintptr(int32(px)), uintptr(int32(py)))
	if ret != 0 {
		return true
	}
	if rcDiagAllow(&rcDiagLastInput, 5*time.Second) {
		log.Printf("[rc-input] SetCursorPos(%d,%d) failed err=%v", px, py, err)
	}
	return false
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
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	switch kind {
	case "move":
		if !moveCursorNormalized(ev.X, ev.Y, ev.DisplayID) {
			return fmt.Errorf("mouse move denied")
		}
		return nil
	case "down":
		down, _ := mouseButtonFlags(ev.Button)
		if !sendMouseInputAbs(ev.X, ev.Y, down, 0, ev.DisplayID) {
			if !moveCursorNormalized(ev.X, ev.Y, ev.DisplayID) {
				return fmt.Errorf("mouse down denied")
			}
			_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
		}
		return nil
	case "up":
		_, up := mouseButtonFlags(ev.Button)
		if !sendMouseInputAbs(ev.X, ev.Y, up, 0, ev.DisplayID) {
			if !moveCursorNormalized(ev.X, ev.Y, ev.DisplayID) {
				return fmt.Errorf("mouse up denied")
			}
			_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		}
		return nil
	case "click":
		down, up := mouseButtonFlags(ev.Button)
		if !sendMouseInputAbs(ev.X, ev.Y, down, 0, ev.DisplayID) || !sendMouseInputAbs(ev.X, ev.Y, up, 0, ev.DisplayID) {
			moveCursorNormalized(ev.X, ev.Y, ev.DisplayID)
			_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
			_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		}
		return nil
	case "dblclick":
		down, up := mouseButtonFlags(ev.Button)
		for i := 0; i < 2; i++ {
			if !sendMouseInputAbs(ev.X, ev.Y, down, 0, ev.DisplayID) || !sendMouseInputAbs(ev.X, ev.Y, up, 0, ev.DisplayID) {
				moveCursorNormalized(ev.X, ev.Y, ev.DisplayID)
				_, _, _ = procRCMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
				_, _, _ = procRCMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
			}
		}
		return nil
	case "wheel":
		if math.IsNaN(ev.DeltaY) || math.IsInf(ev.DeltaY, 0) {
			return nil
		}
		// Browser wheel deltaY > 0 scrolls down; Win32 WHEEL_DELTA negative scrolls down.
		delta := int32(-math.Round(ev.DeltaY * 1.2))
		if delta == 0 {
			return nil
		}
		if !sendMouseInputAbs(ev.X, ev.Y, rcMouseEventFWheel, uint32(delta), ev.DisplayID) {
			moveCursorNormalized(ev.X, ev.Y, ev.DisplayID)
			_, _, _ = procRCMouseEvent.Call(uintptr(rcMouseEventFWheel), 0, 0, uintptr(uint32(delta)), 0)
		}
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
		text := rcTruncateInputRunes(ev.Text, 4096)
		if text == "" {
			return nil
		}
		units := utf16.Encode([]rune(text))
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

func captureDesktopAudioChunk() desktopAudioResult {
	rcAudioOnce.Do(func() {
		rcAudioBackend = rdpd.NewWindowsAudioBackend()
	})
	if rcAudioBackend == nil {
		return desktopAudioResult{MIME: "audio/wav"}
	}
	chunk := rcAudioBackend.LatestAudio()
	if chunk == nil || len(chunk.WAV) == 0 {
		return desktopAudioResult{MIME: "audio/wav"}
	}
	return desktopAudioResult{
		Seq:        chunk.Seq,
		SampleRate: chunk.SampleRate,
		Channels:   chunk.Channels,
		WAVBase64:  base64.StdEncoding.EncodeToString(chunk.WAV),
		MIME:       "audio/wav",
	}
}
