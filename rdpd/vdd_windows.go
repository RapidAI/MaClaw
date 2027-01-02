//go:build windows

package rdpd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// ParsecVDD IOCTL codes (from open-source parsec-vdd / Parsec Virtual Display Adapter).
const (
	parsecVDDIOCTLAdd    = 0x0022e004
	parsecVDDIOCTLRemove = 0x0022e008
	parsecVDDIOCTLUpdate = 0x0022a00c

	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010
)

var (
	parsecVDDInterfaceGUID = winGUID{0x00b41627, 0x04c4, 0x429e, [8]byte{0xa2, 0x6e, 0x02, 0x65, 0xcf, 0x50, 0xc8, 0xfa}}

	modSetupAPI                        = syscall.NewLazyDLL("setupapi.dll")
	procSetupDiGetClassDevsW           = modSetupAPI.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces    = modSetupAPI.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDetW  = modSetupAPI.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList   = modSetupAPI.NewProc("SetupDiDestroyDeviceInfoList")
)

type spDeviceInterfaceData struct {
	CbSize             uint32
	InterfaceClassGuid winGUID
	Flags              uint32
	Reserved           uintptr
}

// OpenParsecVDD locates the active Parsec Virtual Display Adapter interface
// via SetupAPI GUID {00b41627-04c4-429e-a26e-0265cf50c8fa} and opens its handle.
func OpenParsecVDD() (*ParsecVDDDevice, error) {
	if procSetupDiGetClassDevsW.Find() != nil {
		return nil, errors.New("vdd: setupapi.dll unavailable")
	}
	devInfo, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&parsecVDDInterfaceGUID)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if devInfo == 0 || devInfo == uintptr(syscall.InvalidHandle) {
		return nil, err
	}
	defer procSetupDiDestroyDeviceInfoList.Call(devInfo)

	var ifData spDeviceInterfaceData
	ifData.CbSize = uint32(unsafe.Sizeof(ifData))
	ok, _, enumErr := procSetupDiEnumDeviceInterfaces.Call(
		devInfo,
		0,
		uintptr(unsafe.Pointer(&parsecVDDInterfaceGUID)),
		0,
		uintptr(unsafe.Pointer(&ifData)),
	)
	if ok == 0 {
		return nil, enumErr
	}

	var reqSize uint32
	_, _, _ = procSetupDiGetDeviceInterfaceDetW.Call(
		devInfo,
		uintptr(unsafe.Pointer(&ifData)),
		0,
		0,
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if reqSize < 8 || reqSize > 4096 {
		return nil, errors.New("vdd: invalid device interface detail size")
	}
	buf := make([]byte, reqSize)
	// On 64-bit Windows, SP_DEVICE_INTERFACE_DETAIL_DATA_W.cbSize is 8 bytes.
	*(*uint32)(unsafe.Pointer(&buf[0])) = 8
	ok, _, detErr := procSetupDiGetDeviceInterfaceDetW.Call(
		devInfo,
		uintptr(unsafe.Pointer(&ifData)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(reqSize),
		0,
		0,
	)
	if ok == 0 {
		return nil, detErr
	}
	pathPtr := (*uint16)(unsafe.Pointer(&buf[4]))
	handle, openErr := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if openErr != nil || handle == syscall.InvalidHandle {
		return nil, openErr
	}
	return &ParsecVDDDevice{handle: handle}, nil
}

// ParsecVDDDevice wraps a device handle to the installed Parsec Virtual Display
// Adapter for runtime headless display creation, removal, and keepalive updates.
type ParsecVDDDevice struct {
	handle syscall.Handle
}

// ParsecVDDAddDisplay sends IOCTL_ADD to create a virtual monitor index.
// Callers must pass an opened adapter handle (via DeviceInterface GUID
// {00b41627-04c4-429e-a26e-0265cf50c8fa}) and invoke Update periodically.
func (d *ParsecVDDDevice) AddDisplay() (byte, error) {
	if d == nil || d.handle == 0 || d.handle == syscall.InvalidHandle {
		return 0, errors.New("vdd: device handle not open")
	}
	var inBuf [32]byte
	var outBuf [4]byte
	var returned uint32
	if err := syscall.DeviceIoControl(
		d.handle,
		parsecVDDIOCTLAdd,
		&inBuf[0], uint32(len(inBuf)),
		&outBuf[0], uint32(len(outBuf)),
		&returned,
		nil,
	); err != nil {
		return 0, err
	}
	return outBuf[0], nil
}

// RemoveDisplay sends IOCTL_REMOVE for the given virtual monitor index.
func (d *ParsecVDDDevice) RemoveDisplay(index byte) error {
	if d == nil || d.handle == 0 || d.handle == syscall.InvalidHandle {
		return errors.New("vdd: device handle not open")
	}
	var inBuf [32]byte
	inBuf[1] = index
	var returned uint32
	return syscall.DeviceIoControl(
		d.handle,
		parsecVDDIOCTLRemove,
		&inBuf[0], uint32(len(inBuf)),
		nil, 0,
		&returned,
		nil,
	)
}

// Update sends the IOCTL_UPDATE keepalive heartbeat required by ParsecVDD.
func (d *ParsecVDDDevice) Update() error {
	if d == nil || d.handle == 0 || d.handle == syscall.InvalidHandle {
		return errors.New("vdd: device handle not open")
	}
	var inBuf [32]byte
	var returned uint32
	_ = unsafe.Sizeof(inBuf)
	return syscall.DeviceIoControl(
		d.handle,
		parsecVDDIOCTLUpdate,
		&inBuf[0], uint32(len(inBuf)),
		nil, 0,
		&returned,
		nil,
	)
}

// Close closes the underlying ParsecVDD device handle.
func (d *ParsecVDDDevice) Close() error {
	if d == nil || d.handle == 0 || d.handle == syscall.InvalidHandle {
		return nil
	}
	err := syscall.CloseHandle(d.handle)
	d.handle = 0
	return err
}

var (
	headlessVDDMu   sync.Mutex
	headlessVDDRefs int
	headlessVDDDev  *ParsecVDDDevice
	headlessVDDStop chan struct{}
	headlessVDDDone chan struct{}
)

// StartHeadlessVDDIfNeeded attaches a ref-counted ParsecVDD virtual display for
// the duration of a remote session when the host is on the local console (not an
// active mstsc RDP session) and stuck at the headless <=1024x768 fallback.
// Concurrent sessions share a single virtual display; the last session detaches
// and waits for RemoveDisplay + Close cleanly.
func StartHeadlessVDDIfNeeded(ctx context.Context, srcW, srcH int) (func(), bool) {
	if srcW > 1024 || srcH > 768 {
		return func() {}, false
	}
	if r, _, _ := procWinGetSystemMetrics.Call(0x1000); r != 0 {
		return func() {}, false
	}

	headlessVDDMu.Lock()
	if headlessVDDRefs > 0 && headlessVDDDev != nil {
		headlessVDDRefs++
		headlessVDDMu.Unlock()
	} else {
		dev, err := OpenParsecVDD()
		if err != nil {
			headlessVDDMu.Unlock()
			if IsParsecVDDInstalled() {
				log.Printf("[rdpd-vdd] ParsecVDD installed but OpenParsecVDD failed: %v", err)
			}
			return func() {}, false
		}
		idx, err := dev.AddDisplay()
		if err != nil {
			headlessVDDMu.Unlock()
			log.Printf("[rdpd-vdd] ParsecVDD AddDisplay failed: %v", err)
			_ = dev.Close()
			return func() {}, false
		}
		log.Printf("[rdpd-vdd] attached ParsecVDD virtual display index=%d (was headless %dx%d)", idx, srcW, srcH)
		_ = dev.Update()
		// Wake Windows display / LogonUI after virtual monitor hotplug so a
		// locked headless host immediately paints the full 1920x1080 login UI
		// instead of showing a stale 1024x768 blue quadrant until the user clicks.
		go wakeDisplayAfterVDDAttach()

		stopCh := make(chan struct{})
		doneCh := make(chan struct{})
		headlessVDDDev = dev
		headlessVDDStop = stopCh
		headlessVDDDone = doneCh
		headlessVDDRefs = 1
		headlessVDDMu.Unlock()

		go func() {
			defer close(doneCh)
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			defer func() {
				if err := dev.RemoveDisplay(idx); err != nil {
					log.Printf("[rdpd-vdd] RemoveDisplay index=%d err=%v", idx, err)
				} else {
					log.Printf("[rdpd-vdd] detached ParsecVDD virtual display index=%d", idx)
				}
				_ = dev.Close()
			}()
			for {
				select {
				case <-stopCh:
					return
				case <-ticker.C:
					_ = dev.Update()
				}
			}
		}()
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			headlessVDDMu.Lock()
			if headlessVDDRefs <= 0 {
				headlessVDDMu.Unlock()
				return
			}
			headlessVDDRefs--
			if headlessVDDRefs > 0 {
				headlessVDDMu.Unlock()
				return
			}
			stopCh := headlessVDDStop
			doneCh := headlessVDDDone
			headlessVDDDev = nil
			headlessVDDStop = nil
			headlessVDDDone = nil
			if stopCh != nil {
				close(stopCh)
			}
			if doneCh != nil {
				// Keep headlessVDDMu held until RemoveDisplay+Close finishes (capped at 2s)
				// so a rapid reconnect cannot race OpenParsecVDD/AddDisplay against teardown.
				select {
				case <-doneCh:
				case <-time.After(2 * time.Second):
				}
			}
			headlessVDDMu.Unlock()
		})
	}
	go func() {
		<-ctx.Done()
		release()
	}()
	return release, true
}

// IsHeadlessVDDActive reports whether a ParsecVDD virtual display is currently
// attached by maclaw-rdpd.
func IsHeadlessVDDActive() bool {
	headlessVDDMu.Lock()
	active := headlessVDDRefs > 0 && headlessVDDDev != nil
	headlessVDDMu.Unlock()
	return active
}

var (
	procWinEnumDisplaySettingsW    = winUser32.NewProc("EnumDisplaySettingsW")
	procWinChangeDisplaySettingsEx = winUser32.NewProc("ChangeDisplaySettingsExW")
	procWinSetThreadExecutionState = winKernel32.NewProc("SetThreadExecutionState")
)

func wakeDisplayAfterVDDAttach() {
	// ParsecVDD PnP enumeration + DWM mode-set typically completes ~800-950ms
	// after AddDisplay(). Firing too early (e.g. 450ms) misses the new monitor.
	time.Sleep(950 * time.Millisecond)
	const (
		esSystemRequired  = 0x00000001
		esDisplayRequired = 0x00000002
		vkShift           = 0x10
		keyEventFKeyUp    = 0x0002
	)
	if procWinSetThreadExecutionState.Find() == nil {
		_, _, _ = procWinSetThreadExecutionState.Call(esSystemRequired | esDisplayRequired)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	prevDesk, hDesk := attachCurrentThreadToInputDesktop()
	defer detachCurrentThreadFromInputDesktop(prevDesk, hDesk)
	// A harmless Shift tap + gentle mouse nudge dismisses the Windows Lock Screen
	// curtain so LogonUI immediately repaints at the full virtual monitor size,
	// while remaining a complete no-op on an already-unlocked desktop.
	_, _, _ = procWinMouseEvent.Call(0x0001, 2, 0, 0, 0) // MOUSEEVENTF_MOVE (+2, 0)
	time.Sleep(25 * time.Millisecond)
	_, _, _ = procWinMouseEvent.Call(0x0001, ^uintptr(1), 0, 0, 0) // MOUSEEVENTF_MOVE (-2, 0)
	if procWinKeybdEvent.Find() == nil {
		_, _, _ = procWinKeybdEvent.Call(vkShift, 0, 0, 0)
		time.Sleep(20 * time.Millisecond)
		_, _, _ = procWinKeybdEvent.Call(vkShift, 0, keyEventFKeyUp, 0)
	}
}

type winDevModeW struct {
	DmDeviceName       [32]uint16
	DmSpecVersion      uint16
	DmDriverVersion    uint16
	DmSize             uint16
	DmDriverExtra      uint16
	DmFields           uint32
	DmPositionX        int32
	DmPositionY        int32
	DmDisplayOrient    uint32
	DmDisplayFixedOut  uint32
	DmColor            int16
	DmDuplex           int16
	DmYResolution      int16
	DmTTOption         int16
	DmCollate          int16
	DmFormName         [32]uint16
	DmLogPixels        uint16
	DmBitsPerPel       uint32
	DmPelsWidth        uint32
	DmPelsHeight       uint32
	DmDisplayFlags     uint32
	DmDisplayFrequency uint32
	DmICMMethod        uint32
	DmICMIntent        uint32
	DmMediaType        uint32
	DmDitherType       uint32
	DmReserved1        uint32
	DmReserved2        uint32
	DmPanningWidth     uint32
	DmPanningHeight    uint32
}

type displayModeCandidate struct {
	W, H, Freq int
}

// pickNearestDisplayMode selects the closest supported widescreen mode to
// (wantW, wantH), preferring exact matches and skipping 4:3 fallback modes
// like 1024x768 so virtual displays never shrink 4K text 3x into 720p.
func pickNearestDisplayMode(modes []displayModeCandidate, wantW, wantH int) (displayModeCandidate, bool) {
	var best displayModeCandidate
	bestScore := int(^uint(0) >> 1)
	found := false
	for _, m := range modes {
		if m.W < 1024 || m.H < 600 || m.W > 3840 || m.H > 2160 {
			continue
		}
		// Require widescreen aspect ratio (>= ~16:10, i.e. W/H >= 1.55) to avoid 4:3 1024x768.
		if m.W*100 < m.H*155 {
			continue
		}
		dw := m.W - wantW
		if dw < 0 {
			dw = -dw
		}
		dh := m.H - wantH
		if dh < 0 {
			dh = -dh
		}
		score := dw*10 + dh*10
		if m.Freq < 59 {
			score += 5
		}
		if !found || score < bestScore {
			best = m
			bestScore = score
			found = true
		}
	}
	return best, found
}

// SetPrimaryDisplayResolution switches the active primary display (e.g. a
// ParsecVDD virtual monitor) to w x h via ChangeDisplaySettingsExW on a thread
// attached to the interactive input desktop, returning the actual (w, h) applied.
// If (w, h) returns DISP_CHANGE_BADMODE (e.g. 1280x720 absent from ParsecVDD's
// preset table), it enumerates supported modes via EnumDisplaySettingsW and
// switches to the closest native widescreen mode.
func SetPrimaryDisplayResolution(w, h int) (actualW, actualH int, err error) {
	if w < 640 || h < 480 || w > 3840 || h > 2160 {
		return 0, 0, errors.New("vdd: unsupported display resolution")
	}
	// Never override display geometry inside an active Windows RDP (mstsc) session.
	if r, _, _ := procWinGetSystemMetrics.Call(0x1000); r != 0 {
		return 0, 0, errors.New("vdd: skipped display resize in active RDP session")
	}
	const (
		enumCurrentSettings = ^uintptr(0) // (DWORD)-1
		dmPelsWidthFlag     = 0x00080000
		dmPelsHeightFlag    = 0x00100000
		dispChangeSuccess   = 0
	)
	var outErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevDesk, hDesk := attachCurrentThreadToInputDesktop()
		defer detachCurrentThreadFromInputDesktop(prevDesk, hDesk)

		var dm winDevModeW
		dm.DmSize = uint16(unsafe.Sizeof(dm))
		ok, _, enumErr := procWinEnumDisplaySettingsW.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&dm)))
		if ok == 0 {
			outErr = fmt.Errorf("vdd: EnumDisplaySettingsW failed: %v", enumErr)
			return
		}
		curW, curH := int(dm.DmPelsWidth), int(dm.DmPelsHeight)
		if curW == w && curH == h {
			actualW, actualH = curW, curH
			return
		}
		dm.DmFields = dmPelsWidthFlag | dmPelsHeightFlag
		dm.DmPelsWidth = uint32(w)
		dm.DmPelsHeight = uint32(h)
		rc, _, _ := procWinChangeDisplaySettingsEx.Call(0, uintptr(unsafe.Pointer(&dm)), 0, 0, 0)
		if int32(rc) == dispChangeSuccess {
			actualW, actualH = w, h
			log.Printf("[rdpd-vdd] switched primary virtual display mode to %dx%d", w, h)
			return
		}

		// Exact mode rejected (e.g. DISP_CHANGE_BADMODE): enumerate supported modes
		// and switch to the nearest native widescreen mode so Windows renders crisp
		// native text instead of software-downscaling 4K by 3x.
		var candidates []displayModeCandidate
		for modeNum := uintptr(0); modeNum < 256; modeNum++ {
			var cm winDevModeW
			cm.DmSize = uint16(unsafe.Sizeof(cm))
			okM, _, _ := procWinEnumDisplaySettingsW.Call(0, modeNum, uintptr(unsafe.Pointer(&cm)))
			if okM == 0 {
				break
			}
			if cm.DmBitsPerPel != 0 && cm.DmBitsPerPel != 32 {
				continue
			}
			candidates = append(candidates, displayModeCandidate{
				W:    int(cm.DmPelsWidth),
				H:    int(cm.DmPelsHeight),
				Freq: int(cm.DmDisplayFrequency),
			})
		}
		best, found := pickNearestDisplayMode(candidates, w, h)
		if !found || (best.W == w && best.H == h) {
			outErr = fmt.Errorf("vdd: ChangeDisplaySettingsExW(%dx%d) rc=%d", w, h, int32(rc))
			return
		}
		if best.W == curW && best.H == curH {
			actualW, actualH = curW, curH
			return
		}
		dm.DmFields = dmPelsWidthFlag | dmPelsHeightFlag
		dm.DmPelsWidth = uint32(best.W)
		dm.DmPelsHeight = uint32(best.H)
		rc2, _, _ := procWinChangeDisplaySettingsEx.Call(0, uintptr(unsafe.Pointer(&dm)), 0, 0, 0)
		if int32(rc2) != dispChangeSuccess {
			outErr = fmt.Errorf("vdd: ChangeDisplaySettingsExW(%dx%d -> nearest %dx%d) rc=%d", w, h, best.W, best.H, int32(rc2))
			return
		}
		actualW, actualH = best.W, best.H
		log.Printf("[rdpd-vdd] switched primary virtual display mode to nearest native %dx%d (requested %dx%d)", best.W, best.H, w, h)
	}()
	<-done
	return actualW, actualH, outErr
}

// IsParsecVDDInstalled reports whether the Parsec Virtual Display Adapter
// (HardwareID: Root\Parsec\VDA under ROOT\DISPLAY\*) is installed on this host.
func IsParsecVDDInstalled() bool {
	if root, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\ROOT\DISPLAY`, registry.ENUMERATE_SUB_KEYS); err == nil {
		names, rErr := root.ReadSubKeyNames(-1)
		_ = root.Close()
		if rErr == nil {
			for _, name := range names {
				sub, sErr := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\ROOT\DISPLAY\`+name, registry.QUERY_VALUE)
				if sErr != nil {
					continue
				}
				hwIDs, _, vErr := sub.GetStringsValue("HardwareID")
				_ = sub.Close()
				if vErr == nil {
					for _, id := range hwIDs {
						if strings.EqualFold(strings.TrimSpace(id), `Root\Parsec\VDA`) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}
