//go:build windows

package guiapp

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

// Tray balloons are rendered as toast notifications on Windows 10+, and the
// toast's attribution line (top-left) shows the app display name the shell
// resolves from the process AUMID. The name only appears when a Start Menu
// shortcut carries System.AppUserModel.ID set to that AUMID; without it the
// shell falls back to the raw exe file name ("MaClaw_amd64.exe"). The NSIS
// installer's CreateShortcut does not set that property, so this helper loads
// the existing shortcut (all-users first, then per-user), sets the property
// and the current exe target, and saves it back — creating a per-user
// shortcut when no candidate exists.
//
// Everything is verified by reading the file back before and after: a load
// that returns an empty target for a substantial file is treated as an
// unreadable shortcut (some hardening/sandbox products neuter shell-link APIs
// for spawned processes) and is left untouched rather than overwritten with
// what we failed to read. It runs once per launch on the tray goroutine;
// every failure is logged and swallowed so the balloon keeps working with the
// exe-name attribution it had before.
func ensureToastAppIdentity(appID, displayName string) {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("[tray] toast identity: executable path: %v", err)
		return
	}
	ensureToastAppIdentityFor(exePath, appID, displayName)
}

func ensureToastAppIdentityFor(exePath, appID, displayName string) {
	if appID == "" || displayName == "" || testing.Testing() {
		return
	}
	name := strings.TrimSpace(displayName)
	if name == "" || strings.ContainsAny(name, `/\:*?"<>|`) {
		return
	}
	lnkName := name + ".lnk"
	programs := []string{
		filepath.Join(os.Getenv("ProgramData"), `Microsoft\Windows\Start Menu\Programs`), // installer (all users)
		filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`),     // per user
	}
	candidates := make([]string, 0, len(programs))
	for _, dir := range programs {
		if dir != "" {
			candidates = append(candidates, filepath.Join(dir, lnkName))
		}
	}
	if len(candidates) == 0 {
		return
	}
	ensureToastAppIdentityAt(candidates, exePath, appID)
}

// vtable slots shared by every COM interface (IUnknown part).
const comQueryInterface = 0

// vtable slots of the three COM interfaces this helper drives.
const (
	propStoreGetValue = 5
	propStoreSetValue = 6
	propStoreCommit   = 7

	persistFileLoad = 4
	persistFileSave = 6

	shellLinkGetPath             = 9
	shellLinkSetWorkingDirectory = 15
	shellLinkSetIconLocation     = 23
	shellLinkSetPath             = 26
)

const vtLPWSTR = 31

// toastShortcutMinRealBytes is the smallest .lnk that plausibly carries a
// real shortcut: header plus terminal block alone is 80 bytes, and anything
// with a target or an AUMID block lands well above this. A file above the
// threshold whose shell reads come back empty is treated as unreadable
// (hardening/sandbox), not as target-less.
const toastShortcutMinRealBytes = 256

const (
	clsctxInProcServer = 1
	rpcEChangedMode    = 0x80010106
)

var procCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

var (
	guidShellLinkClass = ole.NewGUID("{00021401-0000-0000-C000-000000000046}")
	guidShellLinkIface = ole.NewGUID("{000214F9-0000-0000-C000-000000000046}")
	guidPropertyStore  = ole.NewGUID("{886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99}")
	guidPersistFile    = ole.NewGUID("{0000010B-0000-0000-C000-000000000046}")
)

// appUserModelIDKey is System.AppUserModel.ID (PROPERTYKEY, pid 5).
var appUserModelIDKey = propertyKey{
	fmtid: ole.GUID{
		Data1: 0x9F4C2855,
		Data2: 0x9F79,
		Data3: 0x4B39,
		Data4: [8]byte{0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3},
	},
	pid: 5,
}

type propertyKey struct {
	fmtid ole.GUID
	pid   uint32
}

// propVariant is the VT_LPWSTR / VT_EMPTY slice of Windows PROPVARIANT:
// 4 header words, then the 8-byte union holding a wchar pointer.
type propVariant struct {
	vt      uint16
	_res1   uint16
	_res2   uint16
	_res3   uint16
	pointer uintptr
}

// comIface is a raw COM interface pointer; calls go through the vtable
// directly. The ShellLink must be created with CLSCTX_INPROC_SERVER:
// go-ole's CreateInstance pins CLSCTX_SERVER, whose out-of-proc activation
// hands back a proxy that cannot service raw vtable calls.
type comIface struct {
	ptr unsafe.Pointer
}

// canonicalCOMPtr reports whether p is a plausible user-mode address. A
// neutered or half-initialized ShellLink activation (seen on Windows 10 RDP
// sessions) hands back an object whose vtable slots hold values like 0x1;
// calling through such a slot is an instant 0xc0000005 that kills the whole
// process — and this helper runs on the tray goroutine, before the tray is
// even up. Every raw vtable dereference in this file validates first.
func canonicalCOMPtr(p uintptr) bool {
	return p >= 0x10000 && p < 0x00007FFFFFFFFFFF
}

// comCallBadIface is the failure HRESULT returned when a vtable slot looked
// uncallable; int32(<0) so the existing check sites treat it as an error.
const comCallBadIface = 0x80004005

// comReleaseSlot is IUnknown::Release, the third vtable slot.
const comReleaseSlot = 2

func (c comIface) call(index int, args ...uintptr) uintptr {
	if !canonicalCOMPtr(uintptr(c.ptr)) {
		return comCallBadIface
	}
	vtable := *(*uintptr)(c.ptr)
	if !canonicalCOMPtr(vtable) {
		return comCallBadIface
	}
	method := *(*uintptr)(unsafe.Pointer(vtable + uintptr(index)*unsafe.Sizeof(vtable)))
	if !canonicalCOMPtr(method) {
		return comCallBadIface
	}
	hr, _, _ := syscall.SyscallN(method, append([]uintptr{uintptr(c.ptr)}, args...)...)
	return hr
}

func (c comIface) queryInterface(iid *ole.GUID) (comIface, error) {
	var out comIface
	if hr := c.call(comQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); hr != 0 {
		return comIface{}, ole.NewError(hr)
	}
	return out, nil
}

func (c comIface) release() {
	if canonicalCOMPtr(uintptr(c.ptr)) {
		c.call(comReleaseSlot)
	}
}

func coCreateShellLink() (comIface, error) {
	var link comIface
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(guidShellLinkClass)),
		0,
		clsctxInProcServer,
		uintptr(unsafe.Pointer(guidShellLinkIface)),
		uintptr(unsafe.Pointer(&link)))
	if hr != 0 {
		return comIface{}, ole.NewError(hr)
	}
	if !canonicalCOMPtr(uintptr(link.ptr)) {
		return comIface{}, ole.NewError(comCallBadIface)
	}
	return link, nil
}

// toastIdentityWorkerFlag re-execs this binary so the ShellLink COM patch
// runs in a child process. A neutered shell-link COM environment (the
// Windows 10 RDP class) can raise an access violation inside shell32/ole32
// that no Go recover() catches; in the tray process that takes the whole
// launch down (0xc0000005 on the tray goroutine). In a child, only the child
// dies and the tray keeps its exe-name attribution.
const toastIdentityWorkerFlag = "--toast-identity-worker"

func isToastIdentityWorkerCommand(args []string) bool {
	return len(args) > 1 && args[1] == toastIdentityWorkerFlag
}

func runToastIdentityWorker(args []string) int {
	if len(args) < 3 {
		return 2
	}
	ensureToastAppIdentityFor(args[0], args[1], args[2])
	return 0
}

func spawnToastIdentityWorker(appID, displayName string) bool {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("[tray] toast identity: executable path: %v", err)
		return false
	}
	cmd := exec.Command(exePath, toastIdentityWorkerFlag, exePath, appID, displayName)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		log.Printf("[tray] toast identity worker spawn failed (%v); running in-process", err)
		return false
	}
	go cmd.Wait()
	return true
}

type shellLinkSession struct {
	link        comIface
	propStore   comIface
	persistFile comIface
}

func openShellLinkSession() (*shellLinkSession, error) {
	link, err := coCreateShellLink()
	if err != nil {
		return nil, err
	}
	s := &shellLinkSession{link: link}
	if s.propStore, err = link.queryInterface(guidPropertyStore); err != nil {
		link.release()
		return nil, err
	}
	if s.persistFile, err = link.queryInterface(guidPersistFile); err != nil {
		s.propStore.release()
		link.release()
		return nil, err
	}
	return s, nil
}

func (s *shellLinkSession) release() {
	s.persistFile.release()
	s.propStore.release()
	s.link.release()
}

// load reads lnkPath into the link object.
func (s *shellLinkSession) load(lnkPath string) bool {
	lnkPtr, err := windows.UTF16PtrFromString(lnkPath)
	if err != nil {
		return false
	}
	return int32(s.persistFile.call(persistFileLoad, uintptr(unsafe.Pointer(lnkPtr)), 0)) >= 0
}

// target returns the shortcut's target path ("" when unreadable).
func (s *shellLinkSession) target() string {
	var buf [1024]uint16
	var cch int32 = int32(len(buf))
	if int32(s.link.call(shellLinkGetPath,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&cch)), 0, 0)) < 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

// appID returns the System.AppUserModel.ID property ("" when unset/unreadable).
func (s *shellLinkSession) appID() string {
	var pv propVariant
	if int32(s.propStore.call(propStoreGetValue,
		uintptr(unsafe.Pointer(&appUserModelIDKey)), uintptr(unsafe.Pointer(&pv)))) < 0 {
		return ""
	}
	defer ole.CoTaskMemFree(pv.pointer)
	if pv.vt != vtLPWSTR || pv.pointer == 0 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(pv.pointer)), 1024))
}

// matches reports whether the loaded shortcut already carries exePath + appID.
func (s *shellLinkSession) matches(exePath, appID string) bool {
	return matchesValues(s.target(), s.appID(), exePath, appID)
}

func matchesValues(target, gotAppID, exePath, wantAppID string) bool {
	return strings.EqualFold(filepath.Clean(target), filepath.Clean(exePath)) && gotAppID == wantAppID
}

// rewrite sets target, icon and AUMID on the link object and saves it to
// lnkPath. It never loads: the caller decides between a loaded link (patch)
// and a fresh object (create).
func (s *shellLinkSession) rewrite(lnkPath, exePath, appID string) bool {
	exePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return false
	}
	if int32(s.link.call(shellLinkSetPath, uintptr(unsafe.Pointer(exePtr)))) < 0 {
		return false
	}
	// Launches should start in the exe's directory: a shortcut without a
	// working directory inherits the Start Menu folder it lives in. Icon and
	// working directory are best-effort; only the target gates the rewrite.
	if dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath)); err == nil {
		s.link.call(shellLinkSetWorkingDirectory, uintptr(unsafe.Pointer(dirPtr)))
	}
	s.link.call(shellLinkSetIconLocation, uintptr(unsafe.Pointer(exePtr)), 0)
	idPtr, err := windows.UTF16PtrFromString(appID)
	if err != nil {
		return false
	}
	// The property store copies the string; nothing to free for the input.
	pv := propVariant{vt: vtLPWSTR, pointer: uintptr(unsafe.Pointer(idPtr))}
	if int32(s.propStore.call(propStoreSetValue,
		uintptr(unsafe.Pointer(&appUserModelIDKey)), uintptr(unsafe.Pointer(&pv)))) < 0 {
		return false
	}
	if int32(s.propStore.call(propStoreCommit)) < 0 {
		return false
	}
	// Save to a sibling temp file and rename over the target: a process exit
	// mid-save then truncates the temp file, never the user's shortcut.
	tmpPath := lnkPath + ".maclaw-tmp"
	os.Remove(tmpPath) // clear a crash leftover from an earlier cycle
	tmpPtr, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return false
	}
	if int32(s.persistFile.call(persistFileSave, uintptr(unsafe.Pointer(tmpPtr)), 1)) < 0 {
		os.Remove(tmpPath)
		return false
	}
	if renameErr := os.Rename(tmpPath, lnkPath); renameErr != nil {
		os.Remove(tmpPath)
		return false
	}
	return true
}

// ensureToastAppIdentityAt patches the first candidate shortcut it can read
// and write, creating the last candidate when none exists, and reports
// whether the shell can now resolve the AUMID display name. Split from
// ensureToastAppIdentity so tests can point candidates at a temp directory.
func ensureToastAppIdentityAt(candidates []string, exePath, appID string) bool {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[tray] toast identity panic suppressed: %v", r)
		}
	}()

	// go-ole's CoInitializeEx inside CreateInstance is not called, so this
	// helper owns the apartment. RPC_E_CHANGED_MODE means COM already runs on
	// this thread in another mode; the in-proc ShellLink works either way.
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		if oleErrorCode(err) != rpcEChangedMode {
			log.Printf("[tray] toast identity: CoInitializeEx: %v", err)
			return false
		}
	} else {
		defer ole.CoUninitialize()
	}

	s, err := openShellLinkSession()
	if err != nil {
		log.Printf("[tray] toast identity: ShellLink: %v", err)
		return false
	}
	defer s.release()

	for _, lnkPath := range candidates {
		if lnkPath == "" {
			continue
		}
		info, err := os.Stat(lnkPath)
		if err != nil {
			continue
		}
		if !s.load(lnkPath) {
			continue
		}
		target := s.target()
		if target == "" && info.Size() > toastShortcutMinRealBytes {
			// The file has real content but the shell gave us nothing back:
			// shell-link reads are neutered here (hardening/sandbox). Do not
			// overwrite what we cannot read.
			log.Printf("[tray] toast identity: cannot read %s; leaving it untouched", lnkPath)
			continue
		}
		if matchesValues(target, s.appID(), exePath, appID) {
			return true // already carries the identity; do not touch the file
		}
		// Keep the original bytes: a rewrite whose verification fails gets
		// rolled back instead of leaving half-written shortcut content. The
		// rollback only runs when the rewrite actually saved — a rewrite that
		// fails before Save leaves the file untouched.
		backup, backupErr := os.ReadFile(lnkPath)
		saved := s.rewrite(lnkPath, exePath, appID)
		if saved && s.verify(lnkPath, exePath, appID) {
			log.Printf("[tray] toast identity refreshed: %s", lnkPath)
			return true
		}
		if saved && backupErr == nil && backup != nil {
			if restoreErr := os.WriteFile(lnkPath, backup, info.Mode()); restoreErr != nil {
				log.Printf("[tray] toast identity: rollback of %s failed: %v", lnkPath, restoreErr)
			}
		}
		log.Printf("[tray] toast identity: cannot update %s", lnkPath)
	}

	// Nothing patched: create the per-user shortcut on a FRESH object — the
	// loop above may have left a loaded candidate's state on the session.
	// Only when the file does not exist (or holds no real content): a present
	// but unreadable shortcut was skipped by the guard above and must not be
	// replaced through this backdoor either.
	perUser := candidates[len(candidates)-1]
	if perUser == "" {
		return false
	}
	perUserPreExisted := false
	var perUserMode os.FileMode
	var perUserBackup []byte
	if info, err := os.Stat(perUser); err == nil {
		perUserPreExisted = true
		perUserMode = info.Mode()
		if info.Size() > toastShortcutMinRealBytes {
			return false
		}
		if perUserBackup, err = os.ReadFile(perUser); err != nil {
			perUserBackup = nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(perUser), 0o755); err != nil {
		log.Printf("[tray] toast identity: %v", err)
		return false
	}
	fresh, err := openShellLinkSession()
	if err != nil {
		log.Printf("[tray] toast identity: ShellLink: %v", err)
		return false
	}
	defer fresh.release()
	if fresh.rewrite(perUser, exePath, appID) && fresh.verify(perUser, exePath, appID) {
		log.Printf("[tray] toast identity created: %s", perUser)
		return true
	}
	// Roll back what this run touched: restore a pre-existing file's bytes,
	// remove a stub this run created. Never leave half-written content.
	if perUserPreExisted {
		if perUserBackup != nil {
			if restoreErr := os.WriteFile(perUser, perUserBackup, perUserMode); restoreErr != nil {
				log.Printf("[tray] toast identity: rollback of %s failed: %v", perUser, restoreErr)
			}
		}
	} else if removeErr := os.Remove(perUser); removeErr != nil && !os.IsNotExist(removeErr) {
		log.Printf("[tray] toast identity: cleanup of %s failed: %v", perUser, removeErr)
	}
	log.Printf("[tray] toast identity unavailable; toasts keep the exe-name attribution")
	return false
}

// verify re-loads lnkPath and confirms the written identity stuck.
func (s *shellLinkSession) verify(lnkPath, exePath, appID string) bool {
	if !s.load(lnkPath) {
		return false
	}
	return s.matches(exePath, appID)
}

// readToastShortcutIdentity opens an existing .lnk in its own COM session and
// reports its target plus System.AppUserModel.ID property. Test/diagnostic
// counterpart to ensureToastAppIdentityAt.
func readToastShortcutIdentity(lnkPath string) (target, appID string) {
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err == nil {
		defer ole.CoUninitialize()
	}
	s, err := openShellLinkSession()
	if err != nil {
		return "", ""
	}
	defer s.release()
	if !s.load(lnkPath) {
		return "", ""
	}
	return s.target(), s.appID()
}

func oleErrorCode(err error) uint32 {
	if oe, ok := err.(interface{ Code() uintptr }); ok {
		return uint32(oe.Code())
	}
	return 0
}
