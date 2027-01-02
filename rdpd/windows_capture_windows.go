//go:build windows

package rdpd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"log"
	"runtime"
	"strings"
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
	procWinCreateDIBSection = winGdi32.NewProc("CreateDIBSection")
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

func init() {
	// Mark maclaw-rdpd Per-Monitor DPI Aware v2 BEFORE any GetSystemMetrics,
	// GetDC/BitBlt, or SetCursorPos call so high-DPI 4K monitors (150%/200%
	// Windows scaling) capture the full physical screen instead of a cropped
	// top-left logical quadrant.
	if proc := winUser32.NewProc("SetProcessDpiAwarenessContext"); proc.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
		if r, _, _ := proc.Call(^uintptr(3)); r != 0 {
			return
		}
	}
	if proc := winUser32.NewProc("SetProcessDPIAware"); proc.Find() == nil {
		_, _, _ = proc.Call()
	}
}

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

// winGDIDIBCache keeps a reusable memory DC + CreateDIBSection across frames
// on the capture goroutine's locked OS thread, eliminating per-frame 33MB
// CreateCompatibleBitmap allocation and GetDIBits copy on 4K displays.
type winGDIDIBCache struct {
	memDC  uintptr
	bitmap uintptr
	oldObj uintptr
	bits   uintptr
	w, h   int
	ring   [3][]byte
	slot   int
}

func (c *winGDIDIBCache) nextRGBA(size int) []byte {
	buf := c.ring[c.slot]
	if len(buf) != size {
		buf = make([]byte, size)
		c.ring[c.slot] = buf
	}
	c.slot = (c.slot + 1) % len(c.ring)
	return buf
}

func (c *winGDIDIBCache) release() {
	if c.memDC != 0 && c.oldObj != 0 {
		_, _, _ = procWinSelectObject.Call(c.memDC, c.oldObj)
		c.oldObj = 0
	}
	if c.bitmap != 0 {
		_, _, _ = procWinDeleteObject.Call(c.bitmap)
		c.bitmap = 0
	}
	if c.memDC != 0 {
		_, _, _ = procWinDeleteDC.Call(c.memDC)
		c.memDC = 0
	}
	c.bits = 0
	c.w, c.h = 0, 0
}

func (c *winGDIDIBCache) ensure(hDC uintptr, w, h int) error {
	if c.memDC != 0 && c.bitmap != 0 && c.bits != 0 && c.w == w && c.h == h {
		return nil
	}
	c.release()
	memDC, _, _ := procWinCreateCompatDC.Call(hDC)
	if memDC == 0 {
		return errors.New("rdpd: CreateCompatibleDC failed")
	}
	bmi := winBitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h), // top-down DIB
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: winBiRGB,
	}
	var bits uintptr
	hBitmap, _, _ := procWinCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bmi)),
		winDIBRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hBitmap == 0 || bits == 0 {
		_, _, _ = procWinDeleteDC.Call(memDC)
		return errors.New("rdpd: CreateDIBSection failed")
	}
	oldObj, _, _ := procWinSelectObject.Call(memDC, hBitmap)
	c.memDC = memDC
	c.bitmap = hBitmap
	c.oldObj = oldObj
	c.bits = bits
	c.w, c.h = w, h
	return nil
}

// WindowsCaptureBackend captures the active Windows input desktop using pure-Go
// DXGI Desktop Duplication with a reusable CreateDIBSection GDI fallback on a
// dedicated OS thread, publishing immutable FrameSnapshots into a lock-free FrameBuffer.
type WindowsCaptureBackend struct {
	buf     FrameBuffer
	dirtyCh chan DirtyEvent
	seq     atomic.Uint64

	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.RWMutex
	width     int
	height    int
	displayID string
	dxgi      *DXGIDuplicator
	gdi       winGDIDIBCache

	lastCapMS     atomic.Int64
	lastCapMethod atomic.Value // string: "dxgi", "gdi", "printwindow"
	lastDXGILog   atomic.Int64

	notifyMu sync.Mutex
	notifyCh chan struct{}
}

// CaptureStats returns the latest capture method and duration in milliseconds.
func (b *WindowsCaptureBackend) CaptureStats() (method string, capMS int64) {
	if v, ok := b.lastCapMethod.Load().(string); ok {
		method = v
	}
	return method, b.lastCapMS.Load()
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
		dirtyCh:  make(chan DirtyEvent, 32),
		cancel:   cancel,
		width:    w,
		height:   h,
		dxgi:     NewDXGIDuplicator(),
		notifyCh: make(chan struct{}),
	}
	b.wg.Add(1)
	go b.loop(ctx, time.Second/time.Duration(targetFPS))
	return b
}

// FrameNotify returns a channel that is closed as soon as the next new frame
// is published, allowing H.264 encoders to wake with 0ms polling beat delay.
func (b *WindowsCaptureBackend) FrameNotify() <-chan struct{} {
	b.notifyMu.Lock()
	ch := b.notifyCh
	b.notifyMu.Unlock()
	return ch
}

func (b *WindowsCaptureBackend) broadcastFrame() {
	b.notifyMu.Lock()
	close(b.notifyCh)
	b.notifyCh = make(chan struct{})
	b.notifyMu.Unlock()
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
	defer boostThreadMMCSS("Capture")()
	defer b.gdi.release()

	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		usedDXGI := b.captureOnce()
		elapsed := time.Since(start)
		// When DXGI AcquireNextFrame is active, it already blocks until DWM
		// presents a new frame (or 33ms timeout), so only enforce a short
		// 16ms floor (~60fps cap) instead of adding an extra 33ms ticker wait.
		wait := interval - elapsed
		if usedDXGI {
			wait = 16*time.Millisecond - elapsed
		} else if elapsed > 80*time.Millisecond && wait < 20*time.Millisecond {
			// In slow software GDI fallback (e.g. 4K inside RDP), leave a brief
			// 20ms yield between captures so parallel BGRA->RGBA conversion does
			// not starve the H.264 encoder and scaler on low-core CPUs.
			wait = 20 * time.Millisecond
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

func (b *WindowsCaptureBackend) captureOnce() bool {
	capStart := time.Now()
	var snap *FrameSnapshot
	var err error
	usedDXGI := false
	method := ""
	if b.dxgi != nil {
		img, w, h, changed, dxErr := b.dxgi.CaptureRGBADirty(0)
		if dxErr == nil && img != nil {
			usedDXGI = true
			if !changed && b.buf.Load() != nil {
				// Desktop unchanged during AcquireNextFrame wait: skip duplicate snapshot.
				return true
			}
			method = "dxgi"
			seq := b.seq.Add(1)
			snap = &FrameSnapshot{
				Seq:       seq,
				Width:     w,
				Height:    h,
				RGBA:      img.Pix,
				DirtyRect: mrdp.Rect{X: 0, Y: 0, W: w, H: h},
			}
		} else if dxErr != nil && b.lastDXGILog.Add(0) <= time.Now().Add(-10*time.Second).UnixNano() {
			b.lastDXGILog.Store(time.Now().UnixNano())
			log.Printf("[rdpd-cap] dxgi unavailable, falling back to gdi: %v", dxErr)
		}
	}
	if snap == nil {
		seq := b.seq.Add(1)
		snap, err = b.winCaptureFrameGDIDIB(seq)
		if err == nil && snap != nil {
			method = "gdi"
		} else {
			// Final fallback: PrintWindow composite (works on WDDM indirect
			// displays / RDP sessions where both DXGI and BitBlt are denied).
			if b64, pwErr := remote.NativeScreenshot(); pwErr == nil && b64 != "" {
				if raw, decErr := base64.StdEncoding.DecodeString(b64); decErr == nil {
					if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(raw)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 {
						method = "printwindow"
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
				return usedDXGI
			}
		}
	}
	b.lastCapMS.Store(time.Since(capStart).Milliseconds())
	if method != "" {
		b.lastCapMethod.Store(method)
	}
	b.mu.Lock()
	b.width = snap.Width
	b.height = snap.Height
	b.mu.Unlock()
	b.buf.Store(snap)
	b.broadcastFrame()
	select {
	case b.dirtyCh <- DirtyEvent{Rect: snap.DirtyRect}:
	default:
	}
	return usedDXGI
}

func (b *WindowsCaptureBackend) winCaptureFrameGDIDIB(seq uint64) (*FrameSnapshot, error) {
	// 1. Try current thread desktop directly first (switching thread desktop
	// unconditionally can trigger ERROR_ACCESS_DENIED on some Windows hosts).
	if snap, err := b.winCaptureFrameGDIDIBCurrentDesktop(seq); err == nil {
		return snap, nil
	} else {
		// 2. Fallback: attach to the active input desktop for worker sessions
		// and desktop switches (e.g. default <-> winlogon/UAC when elevated).
		tid, _, _ := procWinGetCurrentTID.Call()
		prevDesk, _, _ := procWinGetThreadDesktop.Call(tid)
		hInput, _, _ := procWinOpenInputDesktop.Call(0, 0, winDesktopReadObject|winDesktopWriteObj)
		if hInput != 0 {
			if ok, _, _ := procWinSetThreadDesktop.Call(hInput); ok != 0 && prevDesk != 0 {
				b.gdi.release()
				defer procWinSetThreadDesktop.Call(prevDesk)
			}
			defer procWinCloseDesktop.Call(hInput)
		}
		if snap2, err2 := b.winCaptureFrameGDIDIBCurrentDesktop(seq); err2 == nil {
			return snap2, nil
		} else {
			return nil, fmt.Errorf("%v (input_desktop fallback: %v)", err, err2)
		}
	}
}

func (b *WindowsCaptureBackend) winCaptureFrameGDIDIBCurrentDesktop(seq uint64) (*FrameSnapshot, error) {
	b.mu.RLock()
	did := b.displayID
	b.mu.RUnlock()
	originX, originY := 0, 0
	w, h := winScreenSize()
	if mon, ok := ResolveMonitor(EnumWindowsMonitors(), did); ok && mon.Width > 0 && mon.Height > 0 {
		originX, originY, w, h = mon.X, mon.Y, mon.Width, mon.Height
	}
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

	if err := b.gdi.ensure(hDC, w, h); err != nil {
		return nil, err
	}
	sx, sy := uintptr(int32(originX)), uintptr(int32(originY))
	ret, _, berr := procWinBitBlt.Call(b.gdi.memDC, 0, 0, uintptr(w), uintptr(h), hDC, sx, sy, winSrcCopy)
	if ret == 0 {
		ret, _, berr = procWinBitBlt.Call(b.gdi.memDC, 0, 0, uintptr(w), uintptr(h), hDC, sx, sy, winSrcCopy|winCaptureBlt)
	}
	if ret == 0 {
		b.gdi.release()
		return nil, fmt.Errorf("rdpd: BitBlt failed: %v", berr)
	}
	// BitBlt wrote directly into the persistent DIBSection memory (zero GetDIBits copy).
	// Convert BGRA -> RGBA in parallel into a 3-slot ring buffer (zero 33MB GC alloc/frame).
	src := unsafe.Slice((*byte)(unsafe.Pointer(b.gdi.bits)), w*h*4)
	pixelData := b.gdi.nextRGBA(w * h * 4)
	bgraToRGBAParallel(src, w*4, pixelData, w*4, w, h)
	return &FrameSnapshot{
		Seq:       seq,
		Width:     w,
		Height:    h,
		RGBA:      pixelData,
		DirtyRect: mrdp.Rect{X: 0, Y: 0, W: w, H: h},
	}, nil
}

func (b *WindowsCaptureBackend) LatestFrame() *FrameSnapshot    { return b.buf.Load() }
func (b *WindowsCaptureBackend) DirtyEvents() <-chan DirtyEvent { return b.dirtyCh }
func (b *WindowsCaptureBackend) SupportsResize() bool           { return false }

func (b *WindowsCaptureBackend) Resize(int, int, int) error {
	return errors.New("rdpd: dynamic resize is not supported on physical Windows displays")
}

func (b *WindowsCaptureBackend) SetDisplayID(id string) {
	b.mu.Lock()
	b.displayID = strings.TrimSpace(id)
	b.mu.Unlock()
	if b.dxgi != nil {
		if mon, ok := ResolveMonitor(EnumWindowsMonitors(), id); ok && mon.Width > 0 && mon.Height > 0 {
			b.dxgi.SetTargetRect(mon.X, mon.Y, mon.Width, mon.Height)
		} else {
			b.dxgi.SetTargetRect(0, 0, 0, 0)
		}
	}
}

func (b *WindowsCaptureBackend) Monitors() []mrdp.Monitor {
	if mons := EnumWindowsMonitors(); len(mons) > 0 {
		return mons
	}
	b.mu.RLock()
	w, h := b.width, b.height
	b.mu.RUnlock()
	return []mrdp.Monitor{{ID: "0", Name: "DISPLAY1", Width: w, Height: h, ScaleFactor: 1.0, Primary: true}}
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
