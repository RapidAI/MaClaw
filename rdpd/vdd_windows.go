//go:build windows

package rdpd

import (
	"context"
	"errors"
	"log"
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

// StartHeadlessVDDIfNeeded attaches a ParsecVDD virtual display for the
// duration of a remote session when the host is on the local console (not an
// active mstsc RDP session) and stuck at the headless <=1024x768 fallback.
// It runs the required 100ms IOCTL_UPDATE keepalive and detaches on stop/ctx.Done.
func StartHeadlessVDDIfNeeded(ctx context.Context, srcW, srcH int) func() {
	if srcW > 1024 || srcH > 768 {
		return func() {}
	}
	if r, _, _ := procWinGetSystemMetrics.Call(0x1000); r != 0 {
		return func() {}
	}
	dev, err := OpenParsecVDD()
	if err != nil {
		if IsParsecVDDInstalled() {
			log.Printf("[rdpd-vdd] ParsecVDD installed but OpenParsecVDD failed: %v", err)
		}
		return func() {}
	}
	idx, err := dev.AddDisplay()
	if err != nil {
		log.Printf("[rdpd-vdd] ParsecVDD AddDisplay failed: %v", err)
		_ = dev.Close()
		return func() {}
	}
	log.Printf("[rdpd-vdd] attached ParsecVDD virtual display index=%d (was headless %dx%d)", idx, srcW, srcH)
	_ = dev.Update()

	done := make(chan struct{})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
		})
	}
	go func() {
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
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = dev.Update()
			}
		}
	}()
	return stop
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
