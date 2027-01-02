//go:build windows

package rdpd

import (
	"fmt"
	"image"
	"log"
	"math"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	xdraw "golang.org/x/image/draw"
)

var (
	winD3D11                = syscall.NewLazyDLL("d3d11.dll")
	winDXGI                 = syscall.NewLazyDLL("dxgi.dll")
	procD3D11CreateDevice   = winD3D11.NewProc("D3D11CreateDevice")
	procCreateDXGIFactory1  = winDXGI.NewProc("CreateDXGIFactory1")
)

const (
	d3dDriverTypeHardware   = 1
	d3d11SDKVersion         = 7
	d3d11CreateBGRADevice   = 0x20
	d3d11CreateVideoSupport = 0x800
	d3d11UsageStaging       = 3
	d3d11CPUAccessRead      = 0x20000
	d3d11MapRead            = 1
	dxgiErrorAccessLost     = 0x887A0026
	dxgiErrorWaitTimeout    = 0x887A0027
	dxgiErrorInvalidCall    = 0x887A0001
	winErrAccessDeniedHR    = 0x80070005
	dxgiFormatB8G8R8A8UNorm = 87
)

var (
	iidIDXGIFactory1    = winGUID{0x770AAE78, 0xF26F, 0x4DBA, [8]byte{0xA8, 0x29, 0x25, 0x3C, 0x83, 0xD1, 0xB3, 0x87}}
	iidIDXGIDevice      = winGUID{0x54EC77FA, 0x1377, 0x44E6, [8]byte{0x8C, 0x32, 0x88, 0xFD, 0x5F, 0x44, 0xC8, 0x4C}}
	iidIDXGIOutput1     = winGUID{0x00CDDEA8, 0x939B, 0x4B83, [8]byte{0xA3, 0x40, 0xA6, 0x85, 0x22, 0x66, 0x66, 0xCC}}
	iidID3D11Texture2D  = winGUID{0x6F15AAF2, 0xD208, 0x4E89, [8]byte{0x9A, 0xB4, 0x48, 0x95, 0x35, 0xD3, 0x4F, 0x9C}}
)

type dxgiRect struct {
	Left, Top, Right, Bottom int32
}

type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates dxgiRect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            uintptr
}

type dxgiAdapterDesc struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuidLow        uint32
	AdapterLuidHigh       int32
}

type dxgiTexture2DDesc struct {
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleCount    uint32
	SampleQuality  uint32
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

type dxgiOutduplFrameInfo struct {
	LastPresentTime           int64
	LastMouseUpdateTime       int64
	AccumulatedFrames         uint32
	RectsCoalesced            int32
	ProtectedContentMaskedOut int32
	PointerX                  int32
	PointerY                  int32
	PointerVisible            int32
	TotalMetadataBufferSize   uint32
	PointerShapeBufferSize    uint32
}

type d3d11MappedSubresource struct {
	Data       uintptr
	RowPitch   uint32
	DepthPitch uint32
}

// DXGIDuplicator captures the primary Windows display directly from GPU memory
// via pure-Go Direct3D 11 + IDXGIOutputDuplication COM vtables (zero CGO).
// It automatically handles DXGI_ERROR_WAIT_TIMEOUT (reusing the cached frame)
// and DXGI_ERROR_ACCESS_LOST (reinitializing on next capture).
type DXGIDuplicator struct {
	mu            sync.Mutex
	device        uintptr
	ctx           uintptr
	dupl          uintptr
	staging       uintptr
	width           int
	height          int
	targetRect      dxgiRect
	hasTargetRect   bool
	last            *image.RGBA
	ring            [3]*image.RGBA
	ringSlot        int
	initFailCount   int
	initFailUntil   time.Time
	inRemoteSession bool
}

// NewDXGIDuplicator creates a lazy-initialized DXGIDuplicator.
func NewDXGIDuplicator() *DXGIDuplicator {
	return &DXGIDuplicator{}
}

// SetTargetRect selects a specific desktop monitor rectangle (left, top, width,
// height) for DXGI output duplication. Passing w<=0 || h<=0 resets to primary.
func (d *DXGIDuplicator) SetTargetRect(x, y, w, h int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w <= 0 || h <= 0 {
		if d.hasTargetRect {
			d.hasTargetRect = false
			d.targetRect = dxgiRect{}
			d.releaseLocked()
		}
		return
	}
	next := dxgiRect{
		Left:   int32(x),
		Top:    int32(y),
		Right:  int32(x + w),
		Bottom: int32(y + h),
	}
	if !d.hasTargetRect || d.targetRect != next {
		d.hasTargetRect = true
		d.targetRect = next
		d.releaseLocked()
	}
}

// Close releases all held COM interfaces.
func (d *DXGIDuplicator) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseLocked()
}

func (d *DXGIDuplicator) releaseLocked() {
	if d.staging != 0 {
		comRelease(d.staging)
		d.staging = 0
	}
	if d.dupl != 0 {
		comRelease(d.dupl)
		d.dupl = 0
	}
	if d.ctx != 0 {
		comRelease(d.ctx)
		d.ctx = 0
	}
	if d.device != 0 {
		comRelease(d.device)
		d.device = 0
	}
	d.width = 0
	d.height = 0
	d.last = nil
	d.ring = [3]*image.RGBA{}
	d.ringSlot = 0
}

func (d *DXGIDuplicator) noteInitFail() {
	d.initFailCount++
	backoff := 2 * time.Second
	switch {
	case d.initFailCount >= 4:
		backoff = 60 * time.Second
	case d.initFailCount == 3:
		backoff = 15 * time.Second
	case d.initFailCount == 2:
		backoff = 5 * time.Second
	}
	d.initFailUntil = time.Now().Add(backoff)
}

func duplicateOutputWithDesktopRetry(output1, dev uintptr) (dupl, hr uintptr) {
	hr, _, _ = syscall.SyscallN(comMethod(output1, 22), output1, dev, uintptr(unsafe.Pointer(&dupl)))
	if (uint32(hr) == 0x8000ffff || uint32(hr) == winErrAccessDeniedHR) && dupl == 0 {
		// Session 1+ services often hit E_UNEXPECTED/E_ACCESSDENIED when DuplicateOutput
		// runs on a thread whose desktop is stale or already holds GDI DCs. Retry once
		// on a clean OS thread attached to the active input desktop.
		done := make(chan struct{})
		go func() {
			defer close(done)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			prevDesk, hInput := attachCurrentThreadToInputDesktop()
			defer detachCurrentThreadFromInputDesktop(prevDesk, hInput)
			hr, _, _ = syscall.SyscallN(comMethod(output1, 22), output1, dev, uintptr(unsafe.Pointer(&dupl)))
		}()
		<-done
	}
	return dupl, hr
}

func (d *DXGIDuplicator) initLocked() error {
	if d.dupl != 0 && d.device != 0 && d.ctx != 0 {
		return nil
	}
	// SM_REMOTESESSION (0x1000): Windows blocks IDXGIOutput1::DuplicateOutput
	// with E_UNEXPECTED (0x8000ffff) inside an active RDP (mstsc) session.
	// Check this cheap syscall before initFailUntil so that the moment the user
	// disconnects RDP back to the console (SM_REMOTESESSION flips 1 -> 0), DXGI
	// recovers immediately instead of waiting out a 5-minute backoff.
	if r, _, _ := procWinGetSystemMetrics.Call(0x1000); r != 0 {
		if !d.inRemoteSession || time.Now().After(d.initFailUntil) {
			d.inRemoteSession = true
			d.initFailUntil = time.Now().Add(5 * time.Minute)
			log.Printf("[rdpd-dxgi] active Windows RDP session (SM_REMOTESESSION=%d): DXGI Desktop Duplication is blocked by OS; using GDI capture", r)
		}
		return fmt.Errorf("active Windows RDP session (SM_REMOTESESSION=%d)", r)
	}
	if d.inRemoteSession {
		d.inRemoteSession = false
		d.initFailCount = 0
		d.initFailUntil = time.Time{}
	}
	if !d.initFailUntil.IsZero() && time.Now().Before(d.initFailUntil) {
		return fmt.Errorf("DXGI init in backoff until %s", d.initFailUntil.Format(time.RFC3339))
	}
	d.releaseLocked()

	flagCandidates := []uintptr{
		d3d11CreateBGRADevice | d3d11CreateVideoSupport,
		d3d11CreateBGRADevice,
		0,
	}

	// Prefer CreateDXGIFactory1 multi-adapter/output enumeration so laptops with
	// hybrid GPUs or ParsecVDD virtual displays pick the active desktop output.
	if procCreateDXGIFactory1.Find() == nil {
		var factory uintptr
		hrF, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory)))
		if uint32(hrF) != 0 || factory == 0 {
			log.Printf("[rdpd-dxgi] CreateDXGIFactory1 failed hr=0x%x", uint32(hrF))
		} else {
			defer comRelease(factory)
			// Pass 0: prefer the primary desktop output at origin (0,0) so mouse
			// SendInput (0..65535) maps 1:1 on multi-monitor / hybrid-GPU hosts.
			// Pass 1: fall back to any other attached output if primary failed.
			maxPass := 2
			if d.hasTargetRect {
				// When targeting a specific secondary monitor, never silently fall back
				// to a different monitor in Pass 1; let caller fall back to exact GDI BitBlt.
				maxPass = 1
			}
			for pass := 0; pass < maxPass; pass++ {
				for ai := uintptr(0); ai < 8; ai++ {
					var adapter uintptr
					// IDXGIFactory1::EnumAdapters1 is vtable slot 12.
					hrA, _, _ := syscall.SyscallN(comMethod(factory, 12), factory, ai, uintptr(unsafe.Pointer(&adapter)))
					if uint32(hrA) != 0 || adapter == 0 {
						break
					}
					var aDesc dxgiAdapterDesc
					// IDXGIAdapter::GetDesc is vtable slot 8.
					_, _, _ = syscall.SyscallN(comMethod(adapter, 8), adapter, uintptr(unsafe.Pointer(&aDesc)))
					adapterName := syscall.UTF16ToString(aDesc.Description[:])

					foundOutput := false
					for oi := uintptr(0); oi < 8; oi++ {
						var output uintptr
						// IDXGIAdapter::EnumOutputs is vtable slot 7.
						hrO, _, _ := syscall.SyscallN(comMethod(adapter, 7), adapter, oi, uintptr(unsafe.Pointer(&output)))
						if uint32(hrO) != 0 || output == 0 {
							break
						}
						foundOutput = true
						var desc dxgiOutputDesc
						// IDXGIOutput::GetDesc is vtable slot 7.
						_, _, _ = syscall.SyscallN(comMethod(output, 7), output, uintptr(unsafe.Pointer(&desc)))
						devName := syscall.UTF16ToString(desc.DeviceName[:])
						if desc.AttachedToDesktop == 0 {
							if pass == 0 {
								log.Printf("[rdpd-dxgi] adapter#%d=%q output#%d=%q attached=0 (skip)", ai, adapterName, oi, devName)
							}
							comRelease(output)
							continue
						}
						var isPreferred bool
						if d.hasTargetRect {
							isPreferred = desc.DesktopCoordinates == d.targetRect
						} else {
							isPreferred = desc.DesktopCoordinates.Left == 0 && desc.DesktopCoordinates.Top == 0
						}
						if (pass == 0 && !isPreferred) || (pass == 1 && isPreferred) {
							comRelease(output)
							continue
						}
						var output1 uintptr
						hr1, _, _ := syscall.SyscallN(comMethod(output, 0), output, uintptr(unsafe.Pointer(&iidIDXGIOutput1)), uintptr(unsafe.Pointer(&output1)))
						comRelease(output)
						if uint32(hr1) != 0 || output1 == 0 {
							log.Printf("[rdpd-dxgi] adapter#%d=%q output#%d=%q QueryInterface(IDXGIOutput1) hr=0x%x", ai, adapterName, oi, devName, uint32(hr1))
							continue
						}

						for _, flags := range flagCandidates {
							var dev, ctx, dupl uintptr
							var fl uint32
							// Use D3D_DRIVER_TYPE_UNKNOWN (0) when passing an explicit IDXGIAdapter.
							hrD, _, _ := procD3D11CreateDevice.Call(adapter, 0, 0, flags, 0, 0, d3d11SDKVersion, uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&ctx)))
							if uint32(hrD) != 0 || dev == 0 || ctx == 0 {
								log.Printf("[rdpd-dxgi] adapter#%d=%q output#%d=%q rect=(%d,%d,%d,%d) flags=0x%x D3D11CreateDevice hr=0x%x",
									ai, adapterName, oi, devName,
									desc.DesktopCoordinates.Left, desc.DesktopCoordinates.Top, desc.DesktopCoordinates.Right, desc.DesktopCoordinates.Bottom,
									uint32(flags), uint32(hrD))
								continue
							}
							var hrDup uintptr
							dupl, hrDup = duplicateOutputWithDesktopRetry(output1, dev)
							if uint32(hrDup) == 0 && dupl != 0 {
								var mt uintptr
								if hrMT, _, _ := syscall.SyscallN(comMethod(ctx, 0), ctx, uintptr(unsafe.Pointer(&iidID3D10Multithread)), uintptr(unsafe.Pointer(&mt))); uint32(hrMT) == 0 && mt != 0 {
									// ID3D10Multithread::SetMultithreadProtected is vtable slot 6.
									_, _, _ = syscall.SyscallN(comMethod(mt, 6), mt, 1)
									comRelease(mt)
								}
								log.Printf("[rdpd-dxgi] initialized adapter#%d=%q output#%d=%q rect=(%d,%d,%d,%d) flags=0x%x fl=0x%x",
									ai, adapterName, oi, devName,
									desc.DesktopCoordinates.Left, desc.DesktopCoordinates.Top, desc.DesktopCoordinates.Right, desc.DesktopCoordinates.Bottom,
									uint32(flags), fl)
								comRelease(output1)
								comRelease(adapter)
								d.device, d.ctx, d.dupl = dev, ctx, dupl
								d.initFailCount = 0
								d.initFailUntil = time.Time{}
								return nil
							}
							log.Printf("[rdpd-dxgi] adapter#%d=%q output#%d=%q rect=(%d,%d,%d,%d) flags=0x%x fl=0x%x DuplicateOutput hr=0x%x",
								ai, adapterName, oi, devName,
								desc.DesktopCoordinates.Left, desc.DesktopCoordinates.Top, desc.DesktopCoordinates.Right, desc.DesktopCoordinates.Bottom,
								uint32(flags), fl, uint32(hrDup))
							comRelease(ctx)
							comRelease(dev)
						}
						comRelease(output1)
					}
					if !foundOutput && pass == 0 {
						log.Printf("[rdpd-dxgi] adapter#%d=%q has 0 outputs", ai, adapterName)
					}
					comRelease(adapter)
				}
			}
		}
	}

	var lastErr error
	for _, flags := range flagCandidates {
		var featureLevel uint32
		hr, _, _ := procD3D11CreateDevice.Call(
			0,
			d3dDriverTypeHardware,
			0,
			flags,
			0,
			0,
			d3d11SDKVersion,
			uintptr(unsafe.Pointer(&d.device)),
			uintptr(unsafe.Pointer(&featureLevel)),
			uintptr(unsafe.Pointer(&d.ctx)),
		)
		if uint32(hr) != 0 || d.device == 0 || d.ctx == 0 {
			lastErr = fmt.Errorf("D3D11CreateDevice(flags=0x%x): 0x%x", uint32(flags), uint32(hr))
			d.releaseLocked()
			continue
		}
		var mt uintptr
		if hrMT, _, _ := syscall.SyscallN(comMethod(d.ctx, 0), d.ctx, uintptr(unsafe.Pointer(&iidID3D10Multithread)), uintptr(unsafe.Pointer(&mt))); uint32(hrMT) == 0 && mt != 0 {
			_, _, _ = syscall.SyscallN(comMethod(mt, 6), mt, 1)
			comRelease(mt)
		}

		var dxgiDev uintptr
		hr, _, _ = syscall.SyscallN(comMethod(d.device, 0), d.device, uintptr(unsafe.Pointer(&iidIDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDev)))
		if uint32(hr) != 0 || dxgiDev == 0 {
			lastErr = fmt.Errorf("QueryInterface(IDXGIDevice): 0x%x", uint32(hr))
			d.releaseLocked()
			continue
		}

		var adapter uintptr
		hr, _, _ = syscall.SyscallN(comMethod(dxgiDev, 7), dxgiDev, uintptr(unsafe.Pointer(&adapter)))
		comRelease(dxgiDev)
		if uint32(hr) != 0 || adapter == 0 {
			lastErr = fmt.Errorf("IDXGIDevice.GetAdapter: 0x%x", uint32(hr))
			d.releaseLocked()
			continue
		}

		var output uintptr
		hr, _, _ = syscall.SyscallN(comMethod(adapter, 7), adapter, 0, uintptr(unsafe.Pointer(&output)))
		comRelease(adapter)
		if uint32(hr) != 0 || output == 0 {
			lastErr = fmt.Errorf("IDXGIAdapter.EnumOutputs(0): 0x%x", uint32(hr))
			d.releaseLocked()
			continue
		}

		var output1 uintptr
		hr, _, _ = syscall.SyscallN(comMethod(output, 0), output, uintptr(unsafe.Pointer(&iidIDXGIOutput1)), uintptr(unsafe.Pointer(&output1)))
		comRelease(output)
		if uint32(hr) != 0 || output1 == 0 {
			lastErr = fmt.Errorf("QueryInterface(IDXGIOutput1): 0x%x", uint32(hr))
			d.releaseLocked()
			continue
		}

		d.dupl, hr = duplicateOutputWithDesktopRetry(output1, d.device)
		comRelease(output1)
		if uint32(hr) == 0 && d.dupl != 0 {
			log.Printf("[rdpd-dxgi] initialized default hardware adapter flags=0x%x fl=0x%x", uint32(flags), featureLevel)
			d.initFailCount = 0
			d.initFailUntil = time.Time{}
			return nil
		}
		lastErr = fmt.Errorf("IDXGIOutput1.DuplicateOutput(flags=0x%x): 0x%x", uint32(flags), uint32(hr))
		d.releaseLocked()
	}
	d.noteInitFail()
	if lastErr == nil {
		lastErr = fmt.Errorf("DXGI initialization failed")
	}
	return lastErr
}

// Device returns the shared D3D11 device and immediate context (with
// ID3D10Multithread protection enabled when supported) for D3D11ZeroCopyVP.
func (d *DXGIDuplicator) Device() (dev, ctx uintptr, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.initLocked(); err != nil {
		return 0, 0, err
	}
	return d.device, d.ctx, nil
}

// AcquireGPUTexture acquires the current desktop frame as a GPU-resident
// ID3D11Texture2D (BGRA) with zero CPU copy. Callers MUST invoke release()
// once VideoProcessorBlt finishes reading the texture.
func (d *DXGIDuplicator) AcquireGPUTexture(timeoutMS uint32) (srcTex uintptr, w, h int, changed bool, release func(), err error) {
	d.mu.Lock()
	if err := d.initLocked(); err != nil {
		d.mu.Unlock()
		return 0, 0, 0, false, nil, err
	}
	var frameInfo dxgiOutduplFrameInfo
	var resource uintptr
	hr, _, _ := syscall.SyscallN(
		comMethod(d.dupl, 8), // AcquireNextFrame
		d.dupl,
		uintptr(timeoutMS),
		uintptr(unsafe.Pointer(&frameInfo)),
		uintptr(unsafe.Pointer(&resource)),
	)
	hrCode := uint32(hr)
	if hrCode == dxgiErrorWaitTimeout {
		d.mu.Unlock()
		return 0, d.width, d.height, false, nil, nil
	}
	if hrCode == dxgiErrorAccessLost || hrCode == dxgiErrorInvalidCall || hrCode == winErrAccessDeniedHR || hrCode == 0x8000ffff {
		d.releaseLocked()
		d.mu.Unlock()
		return 0, 0, 0, false, nil, fmt.Errorf("IDXGIOutputDuplication reset (hr=0x%x)", hrCode)
	}
	if hr != 0 || resource == 0 {
		d.mu.Unlock()
		return 0, 0, 0, false, nil, fmt.Errorf("AcquireNextFrame: 0x%x", hrCode)
	}
	if frameInfo.LastPresentTime == 0 {
		comRelease(resource)
		_, _, _ = syscall.SyscallN(comMethod(d.dupl, 14), d.dupl) // ReleaseFrame
		d.mu.Unlock()
		return 0, d.width, d.height, false, nil, nil
	}
	hr, _, _ = syscall.SyscallN(comMethod(resource, 0), resource, uintptr(unsafe.Pointer(&iidID3D11Texture2D)), uintptr(unsafe.Pointer(&srcTex)))
	if hr != 0 || srcTex == 0 {
		comRelease(resource)
		_, _, _ = syscall.SyscallN(comMethod(d.dupl, 14), d.dupl) // ReleaseFrame
		d.mu.Unlock()
		return 0, 0, 0, false, nil, fmt.Errorf("QueryInterface(ID3D11Texture2D): 0x%x", hr)
	}
	var desc dxgiTexture2DDesc
	_, _, _ = syscall.SyscallN(comMethod(srcTex, 10), srcTex, uintptr(unsafe.Pointer(&desc)))
	w, h = int(desc.Width), int(desc.Height)
	d.width, d.height = w, h
	dupl := d.dupl
	var once sync.Once
	release = func() {
		once.Do(func() {
			comRelease(srcTex)
			comRelease(resource)
			_, _, _ = syscall.SyscallN(comMethod(dupl, 14), dupl) // ReleaseFrame
			d.mu.Unlock()
		})
	}
	return srcTex, w, h, true, release, nil
}

// CaptureRGBA captures the primary display and returns an RGBA image (scaled to
// maxWidth if > 0) along with the native screen dimensions.
func (d *DXGIDuplicator) CaptureRGBA(maxWidth int) (*image.RGBA, int, int, error) {
	img, w, h, _, err := d.CaptureRGBADirty(maxWidth)
	return img, w, h, err
}

// CaptureRGBADirty captures the primary display and also reports whether the
// frame actually changed since the previous capture (false on wait timeout).
func (d *DXGIDuplicator) CaptureRGBADirty(maxWidth int) (*image.RGBA, int, int, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.initLocked(); err != nil {
		return nil, 0, 0, false, err
	}

	timeoutMS := uintptr(33) // 33ms (1 frame @30fps): wakes immediately on DWM present
	if d.last == nil {
		timeoutMS = 150 // give DWM slightly more time for the very first frame on a quiet desktop
	}
	var frameInfo dxgiOutduplFrameInfo
	var resource uintptr
	hr, _, _ := syscall.SyscallN(
		comMethod(d.dupl, 8), // AcquireNextFrame
		d.dupl,
		timeoutMS,
		uintptr(unsafe.Pointer(&frameInfo)),
		uintptr(unsafe.Pointer(&resource)),
	)
	hrCode := uint32(hr)
	if hrCode == dxgiErrorWaitTimeout {
		if d.last != nil {
			img, sw, sh := scaleRGBAIfNeeded(d.last, maxWidth)
			return img, sw, sh, false, nil
		}
		return nil, 0, 0, false, fmt.Errorf("AcquireNextFrame timeout (no initial frame)")
	}
	if hrCode == dxgiErrorAccessLost || hrCode == dxgiErrorInvalidCall || hrCode == winErrAccessDeniedHR || hrCode == 0x8000ffff {
		d.releaseLocked()
		return nil, 0, 0, false, fmt.Errorf("IDXGIOutputDuplication reset (hr=0x%x)", hrCode)
	}
	if hr != 0 || resource == 0 {
		return nil, 0, 0, false, fmt.Errorf("AcquireNextFrame: 0x%x", hrCode)
	}
	defer func() {
		comRelease(resource)
		_, _, _ = syscall.SyscallN(comMethod(d.dupl, 14), d.dupl) // ReleaseFrame
	}()

	// Pointer-only update (no desktop pixel changes): NEVER copy srcTex when
	// LastPresentTime == 0 because Windows DXGI leaves the desktop surface
	// uninitialized/all-black on pointer-only updates (causes ~0.5Hz black flash
	// on ARM64 / quiet desktops right after DXGI init or ACCESS_LOST reset).
	if frameInfo.LastPresentTime == 0 {
		if d.last != nil {
			img, sw, sh := scaleRGBAIfNeeded(d.last, maxWidth)
			return img, sw, sh, false, nil
		}
		return nil, 0, 0, false, fmt.Errorf("AcquireNextFrame pointer-only (no initial desktop image)")
	}

	var srcTex uintptr
	hr, _, _ = syscall.SyscallN(comMethod(resource, 0), resource, uintptr(unsafe.Pointer(&iidID3D11Texture2D)), uintptr(unsafe.Pointer(&srcTex)))
	if hr != 0 || srcTex == 0 {
		return nil, 0, 0, false, fmt.Errorf("QueryInterface(ID3D11Texture2D): 0x%x", hr)
	}
	defer comRelease(srcTex)

	var desc dxgiTexture2DDesc
	_, _, _ = syscall.SyscallN(comMethod(srcTex, 10), srcTex, uintptr(unsafe.Pointer(&desc))) // GetDesc
	w, h := int(desc.Width), int(desc.Height)
	if w <= 0 || h <= 0 {
		return nil, 0, 0, false, fmt.Errorf("invalid DXGI texture size: %dx%d", w, h)
	}
	if desc.Format != dxgiFormatB8G8R8A8UNorm {
		return nil, w, h, false, fmt.Errorf("unsupported DXGI format: %d", desc.Format)
	}

	if d.staging == 0 || d.width != w || d.height != h {
		if d.staging != 0 {
			comRelease(d.staging)
			d.staging = 0
		}
		sdesc := dxgiTexture2DDesc{
			Width:          uint32(w),
			Height:         uint32(h),
			MipLevels:      1,
			ArraySize:      1,
			Format:         dxgiFormatB8G8R8A8UNorm,
			SampleCount:    1,
			SampleQuality:  0,
			Usage:          d3d11UsageStaging,
			BindFlags:      0,
			CPUAccessFlags: d3d11CPUAccessRead,
			MiscFlags:      0,
		}
		hr, _, _ = syscall.SyscallN(comMethod(d.device, 5), d.device, uintptr(unsafe.Pointer(&sdesc)), 0, uintptr(unsafe.Pointer(&d.staging)))
		if hr != 0 || d.staging == 0 {
			return nil, w, h, false, fmt.Errorf("CreateTexture2D(staging): 0x%x", hr)
		}
		d.width = w
		d.height = h
	}

	_, _, _ = syscall.SyscallN(comMethod(d.ctx, 47), d.ctx, d.staging, srcTex) // CopyResource

	var mapped d3d11MappedSubresource
	hr, _, _ = syscall.SyscallN(comMethod(d.ctx, 14), d.ctx, d.staging, 0, d3d11MapRead, 0, uintptr(unsafe.Pointer(&mapped)))
	if hr != 0 || mapped.Data == 0 {
		return nil, w, h, false, fmt.Errorf("ID3D11DeviceContext.Map: 0x%x", hr)
	}
	defer func() {
		_, _, _ = syscall.SyscallN(comMethod(d.ctx, 15), d.ctx, d.staging, 0) // Unmap
	}()

	pitch := int(mapped.RowPitch)
	if pitch < w*4 {
		return nil, w, h, false, fmt.Errorf("invalid DXGI row pitch: %d < %d", pitch, w*4)
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(mapped.Data)), pitch*h)
	full := d.nextFrameBuf(w, h)
	bgraToRGBAParallel(src, pitch, full.Pix, full.Stride, w, h)
	d.last = full

	img, sw, sh := scaleRGBAIfNeeded(full, maxWidth)
	return img, sw, sh, true, nil
}

func (d *DXGIDuplicator) nextFrameBuf(w, h int) *image.RGBA {
	buf := d.ring[d.ringSlot]
	if buf == nil || buf.Bounds().Dx() != w || buf.Bounds().Dy() != h {
		buf = image.NewRGBA(image.Rect(0, 0, w, h))
		d.ring[d.ringSlot] = buf
	}
	d.ringSlot = (d.ringSlot + 1) % len(d.ring)
	return buf
}

func bgraToRGBAParallel(src []byte, srcPitch int, dst []byte, dstStride, w, h int) {
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || h < 64 {
		bgraToRGBARange(src, srcPitch, dst, dstStride, w, 0, h)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		y0 := i * h / workers
		y1 := (i + 1) * h / workers
		go func(startY, endY int) {
			defer wg.Done()
			bgraToRGBARange(src, srcPitch, dst, dstStride, w, startY, endY)
		}(y0, y1)
	}
	wg.Wait()
}

func bgraToRGBARange(src []byte, srcPitch int, dst []byte, dstStride, w, y0, y1 int) {
	if w <= 0 || y0 >= y1 {
		return
	}
	rowBytes := w * 4
	for y := y0; y < y1; y++ {
		sRow := src[y*srcPitch : y*srcPitch+rowBytes]
		dRow := dst[y*dstStride : y*dstStride+rowBytes]
		// Little-endian uint32 word swap: BGRA (B|G<<8|R<<16|A<<24) -> RGBA (R|G<<8|B<<16|0xFF<<24)
		// eliminates 8x per-pixel byte bounds checks (~3-4x faster on 4K frames).
		sWords := unsafe.Slice((*uint32)(unsafe.Pointer(&sRow[0])), w)
		dWords := unsafe.Slice((*uint32)(unsafe.Pointer(&dRow[0])), w)
		_ = dWords[w-1]
		for x, px := range sWords {
			dWords[x] = ((px >> 16) & 0xFF) | (px & 0x0000FF00) | ((px & 0xFF) << 16) | 0xFF000000
		}
	}
}

func scaleRGBAIfNeeded(full *image.RGBA, maxWidth int) (*image.RGBA, int, int) {
	b := full.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if maxWidth <= 0 || srcW <= maxWidth {
		return full, srcW, srcH
	}
	dstW := maxWidth
	dstH := int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), full, full.Bounds(), xdraw.Src, nil)
	return dst, srcW, srcH
}
