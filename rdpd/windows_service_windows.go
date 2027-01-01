//go:build windows

package rdpd

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// DefaultWindowsServiceName is the SCM service name for maclaw-rdpd on Windows.
const DefaultWindowsServiceName = "MaClawRDPD"

var (
	winAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	winWtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")
	winUserenv  = syscall.NewLazyDLL("userenv.dll")

	procOpenSCManagerW               = winAdvapi32.NewProc("OpenSCManagerW")
	procCloseServiceHandle           = winAdvapi32.NewProc("CloseServiceHandle")
	procCreateServiceW               = winAdvapi32.NewProc("CreateServiceW")
	procOpenServiceW                 = winAdvapi32.NewProc("OpenServiceW")
	procDeleteService                = winAdvapi32.NewProc("DeleteService")
	procStartServiceW                = winAdvapi32.NewProc("StartServiceW")
	procControlService               = winAdvapi32.NewProc("ControlService")
	procStartServiceCtrlDispatcherW  = winAdvapi32.NewProc("StartServiceCtrlDispatcherW")
	procRegisterServiceCtrlHandlerEx = winAdvapi32.NewProc("RegisterServiceCtrlHandlerExW")
	procSetServiceStatus             = winAdvapi32.NewProc("SetServiceStatus")
	procDuplicateTokenEx             = winAdvapi32.NewProc("DuplicateTokenEx")
	procOpenProcessToken             = winAdvapi32.NewProc("OpenProcessToken")
	procSetTokenInformation          = winAdvapi32.NewProc("SetTokenInformation")
	procCreateProcessAsUserW         = winAdvapi32.NewProc("CreateProcessAsUserW")
	procGetCurrentProcess            = winKernel32.NewProc("GetCurrentProcess")

	procWTSGetActiveConsoleSessionId = winKernel32.NewProc("WTSGetActiveConsoleSessionId")
	procWTSEnumerateSessionsW        = winWtsapi32.NewProc("WTSEnumerateSessionsW")
	procWTSFreeMemory                = winWtsapi32.NewProc("WTSFreeMemory")
	procWTSQueryUserToken            = winWtsapi32.NewProc("WTSQueryUserToken")
	procCreateEnvironmentBlock       = winUserenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock      = winUserenv.NewProc("DestroyEnvironmentBlock")
)

const (
	scManagerAllAccess    = 0xF003F
	serviceAllAccess      = 0xF01FF
	serviceWin32OwnProc   = 0x00000010
	serviceAutoStart      = 0x00000002
	serviceErrorNormal    = 0x00000001
	serviceControlStop    = 0x00000001
	serviceControlShutdwn = 0x00000005

	serviceStopped      = 1
	serviceStartPending = 2
	serviceStopPending  = 3
	serviceRunning      = 4

	serviceAcceptStop     = 0x00000001
	serviceAcceptShutdown = 0x00000004

	securityImpersonation = 2
	tokenPrimary          = 1
	tokenAllAccess        = 0xF01FF
	tokenSessionIDClass   = 12
	createUnicodeEnv      = 0x00000400
	createNoWindow        = 0x08000000
)

type winServiceTableEntry struct {
	ServiceName *uint16
	ServiceProc uintptr
}

type winServiceStatus struct {
	ServiceType             uint32
	CurrentState            uint32
	ControlsAccepted        uint32
	Win32ExitCode           uint32
	ServiceSpecificExitCode uint32
	CheckPoint              uint32
	WaitHint                uint32
}

var (
	activeSvcMu     sync.Mutex
	activeSvcHandle uintptr
	activeSvcStop   chan struct{}
	activeSvcRun    func(stop <-chan struct{})
	activeSvcName   string
)

// InstallWindowsService registers maclaw-rdpd as an auto-start Windows NT Service.
func InstallWindowsService(serviceName, displayName, exePath, args string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultWindowsServiceName
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = "MaClaw Remote Desktop Service (MRDP/2)"
	}
	cmdLine := `"` + exePath + `"`
	if strings.TrimSpace(args) != "" {
		cmdLine += " " + strings.TrimSpace(args)
	}
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager failed: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)

	namePtr, _ := syscall.UTF16PtrFromString(serviceName)
	dispPtr, _ := syscall.UTF16PtrFromString(displayName)
	cmdPtr, _ := syscall.UTF16PtrFromString(cmdLine)

	svc, _, cerr := procCreateServiceW.Call(
		scm,
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(dispPtr)),
		serviceAllAccess,
		serviceWin32OwnProc,
		serviceAutoStart,
		serviceErrorNormal,
		uintptr(unsafe.Pointer(cmdPtr)),
		0, 0, 0, 0, 0,
	)
	if svc == 0 {
		return fmt.Errorf("CreateService(%s) failed: %v", serviceName, cerr)
	}
	defer procCloseServiceHandle.Call(svc)
	return nil
}

// UninstallWindowsService stops and deletes the maclaw-rdpd NT Service.
func UninstallWindowsService(serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultWindowsServiceName
	}
	_ = StopWindowsService(serviceName)
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager failed: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)

	namePtr, _ := syscall.UTF16PtrFromString(serviceName)
	svc, _, oerr := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(namePtr)), serviceAllAccess)
	if svc == 0 {
		return fmt.Errorf("OpenService(%s) failed: %v", serviceName, oerr)
	}
	defer procCloseServiceHandle.Call(svc)

	ok, _, derr := procDeleteService.Call(svc)
	if ok == 0 {
		return fmt.Errorf("DeleteService(%s) failed: %v", serviceName, derr)
	}
	return nil
}

// StartWindowsService starts the registered NT Service via SCM.
func StartWindowsService(serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultWindowsServiceName
	}
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager failed: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)

	namePtr, _ := syscall.UTF16PtrFromString(serviceName)
	svc, _, oerr := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(namePtr)), serviceAllAccess)
	if svc == 0 {
		return fmt.Errorf("OpenService(%s) failed: %v", serviceName, oerr)
	}
	defer procCloseServiceHandle.Call(svc)

	ok, _, serr := procStartServiceW.Call(svc, 0, 0)
	if ok == 0 {
		return fmt.Errorf("StartService(%s) failed: %v", serviceName, serr)
	}
	return nil
}

// StopWindowsService sends SERVICE_CONTROL_STOP to the registered NT Service.
func StopWindowsService(serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultWindowsServiceName
	}
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager failed: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)

	namePtr, _ := syscall.UTF16PtrFromString(serviceName)
	svc, _, oerr := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(namePtr)), serviceAllAccess)
	if svc == 0 {
		return fmt.Errorf("OpenService(%s) failed: %v", serviceName, oerr)
	}
	defer procCloseServiceHandle.Call(svc)

	var st winServiceStatus
	ok, _, cerr := procControlService.Call(svc, serviceControlStop, uintptr(unsafe.Pointer(&st)))
	if ok == 0 {
		return fmt.Errorf("ControlService(STOP, %s) failed: %v", serviceName, cerr)
	}
	return nil
}

// RunWindowsService runs fn under the Windows Service Control Manager (Session 0).
// It blocks until SCM sends STOP or SHUTDOWN and fn exits.
func RunWindowsService(serviceName string, fn func(stop <-chan struct{})) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultWindowsServiceName
	}
	activeSvcMu.Lock()
	activeSvcName = serviceName
	activeSvcRun = fn
	activeSvcStop = make(chan struct{})
	activeSvcMu.Unlock()

	namePtr, _ := syscall.UTF16PtrFromString(serviceName)
	table := []winServiceTableEntry{
		{ServiceName: namePtr, ServiceProc: syscall.NewCallback(winServiceMain)},
		{},
	}
	ok, _, err := procStartServiceCtrlDispatcherW.Call(uintptr(unsafe.Pointer(&table[0])))
	if ok == 0 {
		return fmt.Errorf("StartServiceCtrlDispatcher failed: %v", err)
	}
	return nil
}

func setWinServiceState(handle uintptr, state, accepted uint32) {
	if handle == 0 {
		return
	}
	st := winServiceStatus{
		ServiceType:      serviceWin32OwnProc,
		CurrentState:     state,
		ControlsAccepted: accepted,
	}
	_, _, _ = procSetServiceStatus.Call(handle, uintptr(unsafe.Pointer(&st)))
}

func winServiceCtrlHandler(control, eventType uint32, eventData, context uintptr) uintptr {
	switch control {
	case serviceControlStop, serviceControlShutdwn:
		activeSvcMu.Lock()
		h := activeSvcHandle
		ch := activeSvcStop
		activeSvcMu.Unlock()
		setWinServiceState(h, serviceStopPending, 0)
		if ch != nil {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
		return 0
	default:
		return 0
	}
}

func winServiceMain(argc uint32, argv **uint16) uintptr {
	activeSvcMu.Lock()
	name := activeSvcName
	run := activeSvcRun
	stop := activeSvcStop
	activeSvcMu.Unlock()

	namePtr, _ := syscall.UTF16PtrFromString(name)
	h, _, _ := procRegisterServiceCtrlHandlerEx.Call(
		uintptr(unsafe.Pointer(namePtr)),
		syscall.NewCallback(winServiceCtrlHandler),
		0,
	)
	if h == 0 {
		return 1
	}
	activeSvcMu.Lock()
	activeSvcHandle = h
	activeSvcMu.Unlock()

	setWinServiceState(h, serviceStartPending, 0)
	setWinServiceState(h, serviceRunning, serviceAcceptStop|serviceAcceptShutdown)
	if run != nil {
		run(stop)
	}
	setWinServiceState(h, serviceStopped, 0)
	return 0
}

type wtsSessionInfoW struct {
	SessionID      uint32
	WinStationName *uint16
	State          uint32
}

const wtsStateActive = 0

// ActiveInteractiveSessionID returns the real active user session ID
// (supports both physical console and active RDP sessions, unlike
// WTSGetActiveConsoleSessionId which stays on a disconnected console).
func ActiveInteractiveSessionID() uint32 {
	var pInfo uintptr
	var count uint32
	if ok, _, _ := procWTSEnumerateSessionsW.Call(0, 0, 1, uintptr(unsafe.Pointer(&pInfo)), uintptr(unsafe.Pointer(&count))); ok != 0 && pInfo != 0 && count > 0 {
		defer procWTSFreeMemory.Call(pInfo)
		sessions := unsafe.Slice((*wtsSessionInfoW)(unsafe.Pointer(pInfo)), count)
		for _, s := range sessions {
			if s.SessionID != 0 && s.State == wtsStateActive {
				return s.SessionID
			}
		}
	}
	sessID, _, _ := procWTSGetActiveConsoleSessionId.Call()
	return uint32(sessID)
}

// LaunchWorkerInActiveSession spawns a Session 1+ interactive worker process
// from the Session 0 NT Service. It prefers duplicating the service's own
// LocalSystem token and binding TokenSessionId to the active interactive session
// (so SendInput and capture work even across elevated windows, services.msc,
// RDP sessions, and UAC), falling back to WTSQueryUserToken when not running as LocalSystem.
func LaunchWorkerInActiveSession(exePath, args string) (syscall.Handle, uint32, error) {
	activeSess := ActiveInteractiveSessionID()
	sessID := uintptr(activeSess)
	if activeSess == 0xFFFFFFFF {
		return 0, 0, fmt.Errorf("no active interactive session")
	}

	var primaryToken syscall.Handle
	// Preferred: LocalSystem token bound to active interactive session.
	var selfToken syscall.Handle
	currProc, _, _ := procGetCurrentProcess.Call()
	if ok, _, _ := procOpenProcessToken.Call(currProc, tokenAllAccess, uintptr(unsafe.Pointer(&selfToken))); ok != 0 {
		var dup syscall.Handle
		if ok2, _, _ := procDuplicateTokenEx.Call(
			uintptr(selfToken),
			tokenAllAccess,
			0,
			securityImpersonation,
			tokenPrimary,
			uintptr(unsafe.Pointer(&dup)),
		); ok2 != 0 {
			if ok3, _, _ := procSetTokenInformation.Call(
				uintptr(dup),
				tokenSessionIDClass,
				uintptr(unsafe.Pointer(&activeSess)),
				unsafe.Sizeof(activeSess),
			); ok3 != 0 {
				primaryToken = dup
				log.Printf("[maclaw-rdpd-svc] LaunchWorkerInActiveSession using LocalSystem token bound to session=%d", activeSess)
			} else {
				_ = syscall.CloseHandle(dup)
			}
		}
		_ = syscall.CloseHandle(selfToken)
	}

	// Fallback: logged-on user token via WTSQueryUserToken.
	if primaryToken == 0 {
		var userToken syscall.Handle
		ok, _, err := procWTSQueryUserToken.Call(sessID, uintptr(unsafe.Pointer(&userToken)))
		if ok == 0 {
			return 0, 0, fmt.Errorf("WTSQueryUserToken(session=%d) failed: %v", activeSess, err)
		}
		defer syscall.CloseHandle(userToken)

		ok, _, err = procDuplicateTokenEx.Call(
			uintptr(userToken),
			tokenAllAccess,
			0,
			securityImpersonation,
			tokenPrimary,
			uintptr(unsafe.Pointer(&primaryToken)),
		)
		if ok == 0 {
			return 0, 0, fmt.Errorf("DuplicateTokenEx failed: %v", err)
		}
	}
	defer syscall.CloseHandle(primaryToken)

	var envBlock uintptr
	_, _, _ = procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&envBlock)), uintptr(primaryToken), 0)
	if envBlock != 0 {
		defer procDestroyEnvironmentBlock.Call(envBlock)
	}

	desktopPtr, _ := syscall.UTF16PtrFromString(`winsta0\default`)
	cmdLine := `"` + exePath + `"`
	if strings.TrimSpace(args) != "" {
		cmdLine += " " + strings.TrimSpace(args)
	}
	cmdPtr, _ := syscall.UTF16PtrFromString(cmdLine)

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	var pi syscall.ProcessInformation

	ok, _, err := procCreateProcessAsUserW.Call(
		uintptr(primaryToken),
		0,
		uintptr(unsafe.Pointer(cmdPtr)),
		0, 0, 0,
		createUnicodeEnv|createNoWindow,
		envBlock,
		0,
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if ok == 0 {
		return 0, 0, fmt.Errorf("CreateProcessAsUserW(session=%d) failed: %v", uint32(sessID), err)
	}
	_ = syscall.CloseHandle(pi.Thread)
	return pi.Process, pi.ProcessId, nil
}
