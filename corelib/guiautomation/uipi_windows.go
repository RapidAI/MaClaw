//go:build windows

package guiautomation

import (
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// UIPI (User Interface Privilege Isolation) silently drops synthetic
// input aimed at a process whose integrity level is higher than the
// caller's. CheckUIPIAllowed lets a caller refuse with a readable reason
// before the input is lost, instead of reporting a success that never
// landed.

var (
	uipiKernel32 = syscall.NewLazyDLL("kernel32.dll")
	uipiUser32   = syscall.NewLazyDLL("user32.dll")
	uipiAdvapi32  = syscall.NewLazyDLL("advapi32.dll")

	uipiProcOpenProcess                = uipiKernel32.NewProc("OpenProcess")
	uipiProcCloseHandle                = uipiKernel32.NewProc("CloseHandle")
	uipiProcGetCurrentProcess          = uipiKernel32.NewProc("GetCurrentProcess")
	uipiProcQueryFullProcessImageNameW  = uipiKernel32.NewProc("QueryFullProcessImageNameW")
	uipiProcWindowFromPoint            = uipiUser32.NewProc("WindowFromPoint")
	uipiProcGetAncestor                = uipiUser32.NewProc("GetAncestor")
	uipiProcGetForegroundWindow        = uipiUser32.NewProc("GetForegroundWindow")
	uipiProcGetWindowThreadProcessId   = uipiUser32.NewProc("GetWindowThreadProcessId")
	uipiProcGetWindowTextW             = uipiUser32.NewProc("GetWindowTextW")
	uipiProcOpenProcessToken           = uipiAdvapi32.NewProc("OpenProcessToken")
	uipiProcGetTokenInformation         = uipiAdvapi32.NewProc("GetTokenInformation")
)

const (
	uipiIntegrityLow       uint32 = 0x1000
	uipiIntegrityMedium     uint32 = 0x2000
	uipiIntegrityMediumPlus uint32 = 0x2100
	uipiIntegrityHigh       uint32 = 0x3000
	uipiIntegritySystem     uint32 = 0x4000
	uipiIntegrityUIAccess   uint32 = 0x5000

	uipiTokenIntegrityLevel uint32 = 25
	uipiTokenQuery          uint32 = 0x0008
	uipiProcessQueryLimited uint32 = 0x1000
	uipiGA_ROOT             uint32 = 2
	uipiErrInsufficientBuf         = syscall.Errno(122)
)

type uipiPOINT struct {
	X, Y int32
}

// uipiSID mirrors the Windows SID layout; only the last sub-authority
// (the integrity RID) is read.
type uipiSID struct {
	Revision          uint8
	SubAuthorityCount uint8
	Authority         [6]byte
	SubAuthority      [8]uint32
}

// uipiTokenMandatoryLabel mirrors TOKEN_MANDATORY_LABEL.
type uipiTokenMandatoryLabel struct {
	Sid        *uipiSID
	Attributes uint32
}

// CheckUIPIAllowed reports whether synthetic input aimed at the window
// under (px, py) — or at the foreground window when hasPoint is false —
// would reach a process whose integrity level exceeds this process's.
// A false result carries a human-readable reason. When the integrity
// APIs are unavailable the check fails open: an unusable probe must not
// become a total gate.
func CheckUIPIAllowed(px, py int, hasPoint bool) (bool, string) {
	own, err := uipiOwnIntegrity()
	if err != nil || own >= uipiIntegrityHigh {
		return true, ""
	}
	var targets []uintptr
	if hasPoint {
		if h := uipiWindowFromPoint(px, py); h != 0 {
			targets = append(targets, h)
			if root := uipiGetAncestor(h, uipiGA_ROOT); root != 0 && root != h {
				targets = append(targets, root)
			}
		}
	}
	// No window under the point (or no point at all): fall back to the
	// foreground window instead of allowing blind.
	if len(targets) == 0 {
		if h := uipiGetForegroundWindow(); h != 0 {
			targets = append(targets, h)
		}
	}
	if len(targets) == 0 {
		return true, ""
	}
	for _, h := range targets {
		if reason, denied := uipiWindowDenied(h, own); denied {
			return false, reason
		}
	}
	return true, ""
}

func uipiWindowDenied(hwnd uintptr, own uint32) (string, bool) {
	var pid uint32
	r, _, _ := uipiProcGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if r == 0 || pid == 0 {
		return "", false
	}
	rid, exe, err := uipiProcessIntegrity(pid)
	if err != nil {
		// An unreadable target token is treated as higher integrity:
		// the input would be dropped anyway, and guessing access is
		// worse than refusing loudly.
		return fmt.Sprintf("目标窗口进程（%s）的完整性无法读取，按高完整性处理：请手动接管或重启为管理员", uipiWindowTitle(hwnd)), true
	}
	if rid > own {
		label := uipiIntegrityLabel(rid)
		return fmt.Sprintf("目标窗口（%s，进程 %s，完整性 %s）高于当前进程，输入会被 UIPI 静默丢弃：请手动接管或重启为管理员", uipiWindowTitle(hwnd), exe, label), true
	}
	return "", false
}

func uipiOwnIntegrity() (uint32, error) {
	h, _, _ := uipiProcGetCurrentProcess.Call()
	if h == 0 {
		return 0, fmt.Errorf("GetCurrentProcess failed")
	}
	return uipiTokenIntegrity(h)
}

func uipiTokenIntegrity(process uintptr) (uint32, error) {
	var token uintptr
	ok, _, _ := uipiProcOpenProcessToken.Call(process, uintptr(uipiTokenQuery), uintptr(unsafe.Pointer(&token)))
	if ok == 0 || token == 0 {
		return 0, fmt.Errorf("OpenProcessToken failed")
	}
	defer uipiProcCloseHandle.Call(token)
	var bufLen uint32
	// First call with a nil buffer and 0 length to size it; Windows returns
	// FALSE with ERROR_INSUFFICIENT_BUFFER (122) and writes bufLen.
	ok, _, lastErr := uipiProcGetTokenInformation.Call(token, uintptr(uipiTokenIntegrityLevel), 0, 0, uintptr(unsafe.Pointer(&bufLen)))
	if ok == 0 && lastErr != uipiErrInsufficientBuf {
		return 0, fmt.Errorf("GetTokenInformation sizing failed: %v", lastErr)
	}
	if bufLen == 0 {
		return 0, fmt.Errorf("GetTokenInformation returned zero length")
	}
	buf := make([]byte, bufLen)
	ok, _, _ = uipiProcGetTokenInformation.Call(token, uintptr(uipiTokenIntegrityLevel), uintptr(unsafe.Pointer(&buf[0])), uintptr(bufLen), uintptr(unsafe.Pointer(&bufLen)))
	if ok == 0 {
		return 0, fmt.Errorf("GetTokenInformation failed")
	}
	label := (*uipiTokenMandatoryLabel)(unsafe.Pointer(&buf[0]))
	if label.Sid == nil || label.Sid.SubAuthorityCount == 0 || label.Sid.SubAuthorityCount > uint8(len(label.Sid.SubAuthority)) {
		return 0, fmt.Errorf("token integrity label has no SID")
	}
	return label.Sid.SubAuthority[label.Sid.SubAuthorityCount-1], nil
}

func uipiProcessIntegrity(pid uint32) (uint32, string, error) {
	h, _, lastErr := uipiProcOpenProcess.Call(uintptr(uipiProcessQueryLimited), 0, uintptr(pid))
	if h == 0 {
		return 0, "", lastErr
	}
	defer uipiProcCloseHandle.Call(h)
	var exe string
	if buf := make([]uint16, 512); len(buf) > 0 {
		var count uint32 = uint32(len(buf))
		if ok, _, _ := uipiProcQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&count))); ok != 0 {
			exe = syscall.UTF16ToString(buf)
		}
	}
	rid, err := uipiTokenIntegrity(h)
	if err != nil {
		return 0, exe, err
	}
	return rid, exe, nil
}

func uipiWindowFromPoint(px, py int) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		r, _, _ := uipiProcWindowFromPoint.Call(uintptr(uint32(int32(px))), uintptr(uint32(int32(py))))
		return r
	}
	pt := uintptr(uint32(int32(px))) | (uintptr(uint32(int32(py))) << 32)
	r, _, _ := uipiProcWindowFromPoint.Call(pt)
	return r
}

func uipiGetAncestor(hwnd uintptr, flags uint32) uintptr {
	r, _, _ := uipiProcGetAncestor.Call(hwnd, uintptr(flags))
	return r
}

func uipiGetForegroundWindow() uintptr {
	r, _, _ := uipiProcGetForegroundWindow.Call()
	return r
}

func uipiWindowTitle(hwnd uintptr) string {
	buf := make([]uint16, 256)
	r, _, _ := uipiProcGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return string(utf16.Decode(buf[:r]))
}

func uipiIntegrityLabel(rid uint32) string {
	switch rid {
	case uipiIntegrityLow:
		return "Low"
	case uipiIntegrityMedium:
		return "Medium"
	case uipiIntegrityMediumPlus:
		return "MediumPlus"
	case uipiIntegrityHigh:
		return "High"
	case uipiIntegritySystem:
		return "System"
	case uipiIntegrityUIAccess:
		return "UIAccess"
	default:
		return fmt.Sprintf("0x%x", rid)
	}
}
