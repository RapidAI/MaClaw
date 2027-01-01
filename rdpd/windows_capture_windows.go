//go:build windows

package rdpd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

var (
	winUser32               = syscall.NewLazyDLL("user32.dll")
	winGdi32                = syscall.NewLazyDLL("gdi32.dll")
	winKernel32             = syscall.NewLazyDLL("kernel32.dll")
	procWinGetCurrentTID    = winKernel32.NewProc("GetCurrentThreadId")
	procWinGetDC            = winUser32.NewProc("GetDC")
	procWinGetDesktopWindow = winUser32.NewProc("GetDesktopWindow")
	procWinGetWindowDC      = winUser32.NewProc("GetWindowDC")
	procWinReleaseDC        = winUser32.NewProc("ReleaseDC")
	procWinGetSystemMetrics = winUser32.NewProc("GetSystemMetrics")
	procWinOpenInputDesktop = winUser32.NewProc("OpenInputDesktop")
	procWinGetThreadDesktop = winUser32.NewProc("GetThreadDesktop")
	procWinSetThreadDesktop = winUser32.NewProc("SetThreadDesktop")
	procWinCloseDesktop     = winUser32.NewProc("CloseDesktop")
	procWinCreateCompatDC   = winGdi32.NewProc("CreateCompatibleDC")
	procWinCreateCompatBM   = winGdi32.NewProc("CreateCompatibleBitmap")
	procWinSelectObject     = winGdi32.NewProc("SelectObject")
	procWinBitBlt           = winGdi32.NewProc("BitBlt")
	procWinStretchBlt       = winGdi32.NewProc("StretchBlt")
	procWinSetStretchBlt    = winGdi32.NewProc("SetStretchBltMode")
	procWinSetBrushOrgEx    = winGdi32.NewProc("SetBrushOrgEx")
	procWinDeleteDC         = winGdi32.NewProc("DeleteDC")
	procWinDeleteObject     = winGdi32.NewProc("DeleteObject")
	procWinGetDIBits        = winGdi32.NewProc("GetDIBits")
)

const (
	winSMCxScreen        = 0
	winSMCyScreen        = 1
	winSrcCopy           = 0x00CC0020
	winCaptureBlt        = 0x40000000
	winBiRGB             = 0
	winDIBRGBColors      = 0
	winStretchHalftone   = 4
	winDesktopReadObject = 0x0001
	winDesktopWriteObj   = 0x0080
)

type winBitmapInfoHeader struct {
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

// WindowsCaptureBackend captures the active Windows input desktop using pure-Go
// GDI syscalls on a dedicated OS thread attached via OpenInputDesktop +
// SetThreadDesktop, publishing immutable FrameSnapshots into a lock-free FrameBuffer.
type WindowsCaptureBackend struct {
	buf     FrameBuffer
	dirtyCh chan DirtyEvent
	seq     atomic.Uint64

	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.RWMutex
	width  int
	height int
	dxgi   *DXGIDuplicator
}

// NewWindowsCaptureBackend starts a background capture loop at targetFPS.
func NewWindowsCaptureBackend(targetFPS int) *WindowsCaptureBackend {
	if targetFPS <= 0 {
		targetFPS = 10
	}
	if targetFPS > 30 {
		targetFPS = 30
	}
	w, h := winScreenSize()
	ctx, cancel := context.WithCancel(context.Background())
	b := &WindowsCaptureBackend{
		dirtyCh: make(chan DirtyEvent, 32),
		cancel:  cancel,
		width:   w,
		height:  h,
		dxgi:    NewDXGIDuplicator(),
	}
	b.wg.Add(1)
	go b.loop(ctx, time.Second/time.Duration(targetFPS))
	return b
}

func winScreenSize() (int, int) {
	w, _, _ := procWinGetSystemMetrics.Call(winSMCxScreen)
	h, _, _ := procWinGetSystemMetrics.Call(winSMCyScreen)
	if w == 0 || h == 0 {
		return 1280, 720
	}
	return int(w), int(h)
}

func (b *WindowsCaptureBackend) loop(ctx context.Context, interval time.Duration) {
	defer b.wg.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	b.captureOnce()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.captureOnce()
		}
	}
}

func (b *WindowsCaptureBackend) captureOnce() {
	seq := b.seq.Add(1)
	var snap *FrameSnapshot
	var err error
	if b.dxgi != nil {
		if img, w, h, dxErr := b.dxgi.CaptureRGBA(0); dxErr == nil && img != nil {
			// Skip png.Encode on the hot DXGI capture loop: H.264 consumes raw RGBA
			// directly (jumping 4K capture from ~3fps to 30+fps), and HTTP /v1/mrdp/frame
			// encodes PNG/JPEG lazily only when requested.
			snap = &FrameSnapshot{
				Seq:       seq,
				Width:     w,
				Height:    h,
				RGBA:      img.Pix,
				DirtyRect: mrdp.Rect{X: 0, Y: 0, W: w, H: h},
			}
		}
	}
	if snap == nil {
		snap, err = winCaptureFramePNG(seq)
		if err != nil {
			// Final fallback: PrintWindow composite (works on WDDM indirect
			// displays / RDP sessions where both DXGI and BitBlt are denied).
			if b64, pwErr := remote.NativeScreenshot(); pwErr == nil && b64 != "" {
				if raw, decErr := base64.StdEncoding.DecodeString(b64); decErr == nil {
					if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(raw)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 {
						snap = &FrameSnapshot{
							Seq:       seq,
							Width:     cfg.Width,
							Height:    cfg.Height,
							PNG:       raw,
							DirtyRect: mrdp.Rect{X: 0, Y: 0, W: cfg.Width, H: cfg.Height},
						}
					}
				}
			}
			if snap == nil {
				return
			}
		}
	}
	b.mu.Lock()
	b.width = snap.Width
	b.height = snap.Height
	b.mu.Unlock()
	b.buf.Store(snap)
	select {
	case b.dirtyCh <- DirtyEvent{Rect: snap.DirtyRect}:
	default:
	}
}

func winCaptureFramePNG(seq uint64) (*FrameSnapshot, error) {
	// 1. Try current thread desktop directly first (switching thread desktop
	// unconditionally can trigger ERROR_ACCESS_DENIED on some Windows hosts).
	if snap, err := winCaptureFramePNGCurrentDesktop(seq); err == nil {
		return snap, nil
	} else {
		// 2. Fallback: attach to the active input desktop for worker sessions
		// and desktop switches (e.g. default <-> winlogon/UAC when elevated).
		tid, _, _ := procWinGetCurrentTID.Call()
		prevDesk, _, _ := procWinGetThreadDesktop.Call(tid)
		hInput, _, _ := procWinOpenInputDesktop.Call(0, 0, winDesktopReadObject|winDesktopWriteObj)
		if hInput != 0 {
			if ok, _, _ := procWinSetThreadDesktop.Call(hInput); ok != 0 && prevDesk != 0 {
				defer procWinSetThreadDesktop.Call(prevDesk)
			}
			defer procWinCloseDesktop.Call(hInput)
		}
		if snap2, err2 := winCaptureFramePNGCurrentDesktop(seq); err2 == nil {
			return snap2, nil
		} else {
			return nil, fmt.Errorf("%v (input_desktop fallback: %v)", err, err2)
		}
	}
}

func winCaptureFramePNGCurrentDesktop(seq uint64) (*FrameSnapshot, error) {

	w, h := winScreenSize()
	var hDesktop uintptr
	hDC, _, err := procWinGetDC.Call(0)
	if hDC == 0 {
		hDesktop, _, _ = procWinGetDesktopWindow.Call()
		hDC, _, err = procWinGetWindowDC.Call(hDesktop)
	}
	if hDC == 0 {
		return nil, fmt.Errorf("rdpd: GetDC failed: %v", err)
	}
	defer procWinReleaseDC.Call(hDesktop, hDC)

	memDC, _, _ := procWinCreateCompatDC.Call(hDC)
	if memDC == 0 {
		return nil, errors.New("rdpd: CreateCompatibleDC failed")
	}
	defer procWinDeleteDC.Call(memDC)

	hBitmap, _, _ := procWinCreateCompatBM.Call(hDC, uintptr(w), uintptr(h))
	if hBitmap == 0 {
		return nil, errors.New("rdpd: CreateCompatibleBitmap failed")
	}
	old, _, _ := procWinSelectObject.Call(memDC, hBitmap)
	defer func() {
		_, _, _ = procWinSelectObject.Call(memDC, old)
		_, _, _ = procWinDeleteObject.Call(hBitmap)
	}()

	ret, _, berr := procWinBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), hDC, 0, 0, winSrcCopy)
	if ret == 0 {
		ret, _, berr = procWinBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), hDC, 0, 0, winSrcCopy|winCaptureBlt)
	}
	if ret == 0 {
		return nil, fmt.Errorf("rdpd: BitBlt failed: %v", berr)
	}

	bmi := winBitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: winBiRGB,
	}
	pixelData := make([]byte, w*h*4)
	ret, _, berr = procWinGetDIBits.Call(
		memDC, hBitmap, 0, uintptr(h),
		uintptr(unsafe.Pointer(&pixelData[0])),
		uintptr(unsafe.Pointer(&bmi)),
		winDIBRGBColors,
	)
	if ret == 0 {
		return nil, fmt.Errorf("rdpd: GetDIBits failed: %v", berr)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(pixelData); i += 4 {
		img.Pix[i+0] = pixelData[i+2]
		img.Pix[i+1] = pixelData[i+1]
		img.Pix[i+2] = pixelData[i+0]
		img.Pix[i+3] = 255
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return &FrameSnapshot{
		Seq:       seq,
		Width:     w,
		Height:    h,
		PNG:       out.Bytes(),
		DirtyRect: mrdp.Rect{X: 0, Y: 0, W: w, H: h},
	}, nil
}

func (b *WindowsCaptureBackend) LatestFrame() *FrameSnapshot    { return b.buf.Load() }
func (b *WindowsCaptureBackend) DirtyEvents() <-chan DirtyEvent { return b.dirtyCh }
func (b *WindowsCaptureBackend) SupportsResize() bool           { return false }

func (b *WindowsCaptureBackend) Resize(int, int, int) error {
	return errors.New("rdpd: dynamic resize is not supported on physical Windows displays")
}

func (b *WindowsCaptureBackend) Monitors() []mrdp.Monitor {
	b.mu.RLock()
	w, h := b.width, b.height
	b.mu.RUnlock()
	return []mrdp.Monitor{{ID: "primary", Name: "DISPLAY1", Width: w, Height: h, ScaleFactor: 1.0, Primary: true}}
}

func (b *WindowsCaptureBackend) Close() error {
	if b.cancel != nil {
		b.cancel()
	}
	b.wg.Wait()
	if b.dxgi != nil {
		b.dxgi.Close()
	}
	return nil
}
