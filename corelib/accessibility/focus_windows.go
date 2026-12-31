//go:build windows

package accessibility

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

var (
	user32Enum                   = syscall.NewLazyDLL("user32.dll")
	procEnumWindows              = user32Enum.NewProc("EnumWindows")
	procInternalGetWindowText    = user32Enum.NewProc("InternalGetWindowText")
	procIsWindowVisible          = user32Enum.NewProc("IsWindowVisible")
	procSetForegroundWindow      = user32Enum.NewProc("SetForegroundWindow")
	procBringWindowToTop         = user32Enum.NewProc("BringWindowToTop")
	procSetActiveWindow          = user32Enum.NewProc("SetActiveWindow")
	procSwitchToThisWindow       = user32Enum.NewProc("SwitchToThisWindow")
	procAllowSetForegroundWindow = user32Enum.NewProc("AllowSetForegroundWindow")
	procShowWindow               = user32Enum.NewProc("ShowWindow")
	procGetForegroundWindow      = user32Enum.NewProc("GetForegroundWindow")
	procKeybdEvent               = user32Enum.NewProc("keybd_event")
	procIsIconic                 = user32Enum.NewProc("IsIconic")
	procIsZoomed                 = user32Enum.NewProc("IsZoomed")
	procPeekMessage              = user32Enum.NewProc("PeekMessageW")
	procIsHungAppWindow          = user32Enum.NewProc("IsHungAppWindow")
	procGetWindowPlacement       = user32Enum.NewProc("GetWindowPlacement")
	procSetWindowPos             = user32Enum.NewProc("SetWindowPos")
	procGetWindowRect            = user32Enum.NewProc("GetWindowRect")
	procGetWindowLongPtrW        = user32Enum.NewProc("GetWindowLongPtrW")
	procGetWindow                = user32Enum.NewProc("GetWindow")
	procWindowFromPoint          = user32Enum.NewProc("WindowFromPoint")
	procGetAncestor              = user32Enum.NewProc("GetAncestor")
	procAttachThreadInput        = user32Enum.NewProc("AttachThreadInput")
	procGetWindowThreadProcessId = user32Enum.NewProc("GetWindowThreadProcessId")
	procGetGUIThreadInfo         = user32Enum.NewProc("GetGUIThreadInfo")
	procGetClassNameW            = user32Enum.NewProc("GetClassNameW")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")
	dwmapiFocus                  = syscall.NewLazyDLL("dwmapi.dll")
	procDwmGetWindowAttribute    = dwmapiFocus.NewProc("DwmGetWindowAttribute")
)

const (
	swMaximize = 3
	// swShow activates a visible window and keeps its current size.
	// swRestore on a maximized window turns it into a normal rectangle.
	swShow     = 5
	swMinimize = 6
	swRestore  = 9
	// pmNoRemove leaves the message queue open without taking a message.
	pmNoRemove = 0x0000
	// wpfRestoreToMaximized is WINDOWPLACEMENT.Flags, not a ShowWindow command.
	wpfRestoreToMaximized = 0x0002
	swpNoMove             = 0x0002
	swpNoSize             = 0x0001
	swpShowWindow         = 0x0040
	vkMenu                = 0x12
	keyeventfKeyup        = 0x0002
	wsExToolWindow        = 0x00000080
	gwOwner               = 4
	dwmwaCloaked          = 14
)

// gwlExStyleArg is GWL_EXSTYLE (-20) in a pointer-sized two's complement
// value. A signed conversion to uintptr does not compile.
const gwlExStyleArg = ^uintptr(19)

type visibleWindow struct {
	hwnd    uintptr
	title   string
	visible bool
	owned   bool
}

// listAppFrames lists top-level application frames, including a hidden one.
// A tray app keeps its main frame alive with IsWindowVisible false. Skipping
// those frames is why focus cannot find the app while it is still running.
// Tool windows and cloaked windows are not frames.
func listAppFrames() []visibleWindow {
	var hits []visibleWindow
	cb := syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		title := windowText(hwnd)
		ex, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyleArg)
		if !appFrameEligible(title, ex, windowCloaked(hwnd)) || consoleHostClass(windowClass(hwnd)) || computeruse.ExecutablePathTitle(title) {
			return 1
		}
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		hits = append(hits, visibleWindow{
			hwnd:    hwnd,
			title:   title,
			visible: vis != 0,
			owned:   windowOwned(hwnd),
		})
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return hits
}

func appFrameEligible(title string, exStyle uintptr, cloaked bool) bool {
	if strings.TrimSpace(title) == "" || cloaked {
		return false
	}
	return exStyle&wsExToolWindow == 0
}

// consoleHostClass is a command-prompt window. Focusing it puts a black
// console in front of the application the person is using.
func consoleHostClass(class string) bool {
	switch class {
	case "ConsoleWindowClass", "PseudoConsoleWindow":
		return true
	default:
		return false
	}
}

func windowCloaked(hwnd uintptr) bool {
	var cloaked int32
	r, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	if r != 0 {
		return false
	}
	return cloaked != 0
}

func windowOwned(hwnd uintptr) bool {
	owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
	return owner != 0
}

// pickBestVisible chooses the frame whose title best answers hint.
// A visible frame beats a hidden one on a tie. EnumWindows is topmost-first.
func pickBestVisible(hint string) (visibleWindow, bool) {
	hits := listAppFrames()
	return pickFrame(hint, hits)
}

func pickFrame(hint string, hits []visibleWindow) (visibleWindow, bool) {
	if len(hits) == 0 {
		return visibleWindow{}, false
	}
	frames := make([]computeruse.AppFrame, len(hits))
	for i, hit := range hits {
		frames[i] = computeruse.AppFrame{Title: hit.title, Visible: hit.visible, Owned: hit.owned}
	}
	idx, ok := computeruse.BestAppFrame(hint, frames)
	if !ok {
		return visibleWindow{}, false
	}
	return hits[idx], true
}

func focusWindow(titleSubstring string) error {
	titleSubstring = strings.TrimSpace(titleSubstring)
	if titleSubstring == "" {
		return fmt.Errorf("window title required")
	}
	// AttachThreadInput and SetForegroundWindow only take effect on the thread
	// that attached the input queues. Go may move the goroutine to another OS
	// thread between those calls and silently drop the transfer, so pin it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	picked, ok := pickBestVisible(titleSubstring)
	if !ok {
		if err := launchDesktopApp(titleSubstring); err != nil {
			if errors.Is(err, errNoInstalledApp) {
				return fmt.Errorf("no visible window matching %q", titleSubstring)
			}
			return fmt.Errorf("no visible window matching %q: %v", titleSubstring, err)
		}
		picked, ok = waitForAppFrame(titleSubstring)
		if !ok {
			return fmt.Errorf("started %q but no window appeared", titleSubstring)
		}
	}
	found := picked.hwnd
	iconic := windowIconic(found)
	if hiddenFrameNeedsAppActivation(titleSubstring, picked.visible, iconic) {
		if err := launchDesktopApp(titleSubstring); err != nil {
			return fmt.Errorf("could not activate hidden application %q: %w", titleSubstring, err)
		}
		if restored, ok := waitForVisibleAppFrame(titleSubstring); ok {
			picked = restored
			found = picked.hwnd
			iconic = windowIconic(found)
		} else {
			return fmt.Errorf("application did not restore its hidden window %q", titleSubstring)
		}
	}

	// A visible window is activated with SW_SHOW and keeps its size, including
	// maximized. SW_RESTORE is only for a minimized window, and one that was
	// maximized comes back maximized.
	if foregroundIs(found) {
		return nil
	}
	if cmd, ok := focusShowCommand(iconic, iconic && windowRestoreToMaximized(found)); ok {
		procShowWindow.Call(found, cmd)
		if foregroundIs(found) {
			return nil
		}
	}
	if bringToForeground(found) {
		return nil
	}
	return errors.New("window stayed in the background")
}

// activateWindow is the same foreground transfer as focusWindow, aimed at
// a window the caller already holds. A new process often paints a visible
// window while the foreground slot is still empty; SendInput only reaches
// a window after this transfer.
func activateWindow(id uint64) error {
	found := uintptr(id)
	if found == 0 {
		return errors.New("window id required")
	}
	// Keep the attach and the foreground call on one OS thread; a goroutine
	// that migrates between them loses the input-queue attachment.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if foregroundIs(found) {
		return nil
	}
	iconic := windowIconic(found)
	if cmd, ok := focusShowCommand(iconic, iconic && windowRestoreToMaximized(found)); ok {
		procShowWindow.Call(found, cmd)
		if foregroundIs(found) {
			return nil
		}
	}
	if bringToForeground(found) {
		return nil
	}
	return errors.New("window stayed in the background")
}

// bringToForeground transfers the foreground to found. SetForegroundWindow
// can return success while the previous window stays in front, so every
// attempt is checked against GetForegroundWindow. The attempts escalate:
// first the attached input queues, then an Alt tap that makes this process
// the last input source, then SwitchToThisWindow, and finally the shell's
// restore activation, which still works when Windows refuses to attach to a
// foreground window of a higher integrity level (AttachThreadInput returns
// access denied and the injected Alt key is dropped by UIPI).
func bringToForeground(found uintptr) bool {
	if found == 0 {
		return false
	}
	var last foregroundAttempt
	if waitUntilForegroundFor(found, focusStepWait, func() { last = requestForeground(found, false) }) {
		return true
	}
	if waitUntilForegroundFor(found, focusStepWait, func() { last = requestForeground(found, true) }) {
		log.Printf("[computer-use] focus raised without moving")
		return true
	}
	if switchToWindowForeground(found) {
		log.Printf("[computer-use] focus raised via SwitchToThisWindow")
		return true
	}
	if restoreForegroundActivation(found) {
		return true
	}
	logFocusFailure(found, last)
	return false
}

const (
	focusStepWait         = 100 * time.Millisecond
	restoreForegroundWait = 400 * time.Millisecond
	focusPollInterval     = 20 * time.Millisecond
)

type foregroundAttempt struct {
	fgBefore        uintptr
	fgPID           uint32
	targetPID       uint32
	attachFGErr     error
	attachTargetErr error
	setFGRet        uintptr
}

func switchToWindowForeground(found uintptr) bool {
	if found == 0 || procSwitchToThisWindow.Find() != nil {
		return false
	}
	procSwitchToThisWindow.Call(found, 1)
	return waitUntilForegroundFor(found, focusStepWait, nil)
}

// restoreForegroundActivation minimizes and restores the window. Activating
// a window restored from the minimized state is handled by the shell and is
// not gated on the calling process's foreground permission, so it reaches a
// window a background process otherwise cannot activate. A maximized window
// comes back maximized; a normal window keeps its size.
func restoreForegroundActivation(found uintptr) bool {
	if found == 0 {
		return false
	}
	zoomed, _, _ := procIsZoomed.Call(found)
	if !windowIconic(found) {
		procShowWindow.Call(found, swMinimize)
		waitUntilIconic(found)
	}
	procShowWindow.Call(found, restoreShowCommand(zoomed != 0, windowRestoreToMaximized(found)))
	procSetForegroundWindow.Call(found)
	return waitUntilForegroundFor(found, restoreForegroundWait, nil)
}

func logFocusFailure(found uintptr, last foregroundAttempt) {
	fgAfter, _, _ := procGetForegroundWindow.Call()
	var fgAfterPID uint32
	if fgAfter != 0 {
		procGetWindowThreadProcessId.Call(fgAfter, uintptr(unsafe.Pointer(&fgAfterPID)))
	}
	vis, _, _ := procIsWindowVisible.Call(found)
	exStyle, _, _ := procGetWindowLongPtrW.Call(found, gwlExStyleArg)
	log.Printf(
		"[computer-use] focus failed hwnd=0x%x target_pid=%d target_class=%q ex=0x%x vis=%v iconic=%v hung=%v fg_before=0x%x fg_before_pid=%d fg_after=0x%x fg_after_pid=%d fg_class=%q attach_fg_err=%v attach_target_err=%v set_fg=%d",
		found,
		last.targetPID,
		windowClass(found),
		exStyle,
		vis != 0,
		windowIconic(found),
		windowIsHung(uint64(found)),
		last.fgBefore,
		last.fgPID,
		fgAfter,
		fgAfterPID,
		windowClass(fgAfter),
		last.attachFGErr,
		last.attachTargetErr,
		last.setFGRet,
	)
}

// restoreShowCommand keeps a maximized window maximized when the shell
// restore path brings it back from SW_MINIMIZE.
func restoreShowCommand(zoomed, restoreToMaximized bool) uintptr {
	if zoomed || restoreToMaximized {
		return swMaximize
	}
	return swRestore
}

func waitUntilIconic(hwnd uintptr) bool {
	for i := 0; i < 20; i++ {
		if windowIconic(hwnd) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func hiddenFrameNeedsAppActivation(hint string, visible, iconic bool) bool {
	return !visible && !iconic && computeruse.DesktopAppSupportsSingleInstanceActivation(hint)
}

// focusShowCommand chooses a ShowWindow command that does not turn a
// maximized window into a restored rectangle. A visible window uses SW_SHOW,
// which activates it in its current size. A minimized window uses SW_MAXIMIZE
// when it was maximized, otherwise SW_RESTORE.
func focusShowCommand(iconic, restoreToMaximized bool) (uintptr, bool) {
	if !iconic {
		return swShow, true
	}
	if restoreToMaximized {
		return swMaximize, true
	}
	return swRestore, true
}

func focusRaiseFlags() uintptr {
	return swpNoMove | swpNoSize
}

// focusRaiseInsertAfter is HWND_TOP. HWND_TOPMOST then HWND_NOTOPMOST is not
// used: the second call can drop the window behind another one, and a failed
// second call leaves it always on top.
func focusRaiseInsertAfter() uintptr {
	return 0
}

func windowIconic(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

func windowRestoreToMaximized(hwnd uintptr) bool {
	var place focusPlacement
	place.Length = uint32(unsafe.Sizeof(place))
	r, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&place)))
	if r == 0 {
		return false
	}
	return place.Flags&wpfRestoreToMaximized != 0
}

func raiseWindowInPlace(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procSetWindowPos.Call(hwnd, focusRaiseInsertAfter(), 0, 0, 0, 0, uintptr(focusRaiseFlags()))
}

type focusPlacement struct {
	Length         uint32
	Flags          uint32
	ShowCmd        uint32
	MinPosition    focusPoint
	MaxPosition    focusPoint
	NormalPosition focusRect
}

type focusPoint struct {
	X, Y int32
}

type focusRect struct {
	Left, Top, Right, Bottom int32
}

func foregroundIs(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	fg, _, _ := procGetForegroundWindow.Call()
	return fg == hwnd
}

func waitUntilForegroundFor(hwnd uintptr, timeout time.Duration, trigger func()) bool {
	if hwnd == 0 {
		return false
	}
	if trigger != nil {
		trigger()
	}
	if foregroundIs(hwnd) {
		return true
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(focusPollInterval)
		if foregroundIs(hwnd) {
			return true
		}
	}
	return false
}

// winMessage is MSG. PeekMessage only needs a valid buffer; the queue it
// creates is what AttachThreadInput requires.
type winMessage struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      focusPoint
}

// ensureInputQueue gives the calling thread a message queue before it
// attaches to another thread's input queue. AttachThreadInput refuses a
// calling thread that has no message queue.
func ensureInputQueue() {
	var msg winMessage
	procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)
}

func requestForeground(found uintptr, tapAlt bool) foregroundAttempt {
	fg, _, _ := procGetForegroundWindow.Call()
	var fgPID, targetPID uint32
	var fgTID, targetTID uintptr
	if fg != 0 && fg != found {
		fgTID, _, _ = procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
	}
	targetTID, _, _ = procGetWindowThreadProcessId.Call(found, uintptr(unsafe.Pointer(&targetPID)))
	attempt := foregroundAttempt{
		fgBefore:  fg,
		fgPID:     fgPID,
		targetPID: targetPID,
	}
	curTID, _, _ := procGetCurrentThreadId.Call()
	ensureInputQueue()
	if fgTID != 0 && fgTID != curTID {
		// An attach refused by UIPI is not an error condition here: the
		// foreground window can belong to a higher-integrity process, and
		// the caller still gets its SetForegroundWindow attempt (which
		// succeeds when the foreground lock is not held).
		if r, _, err := procAttachThreadInput.Call(curTID, fgTID, 1); r != 0 {
			defer procAttachThreadInput.Call(curTID, fgTID, 0)
		} else {
			attempt.attachFGErr = err
		}
	}
	if targetTID != 0 && targetTID != curTID && targetTID != fgTID {
		if r, _, err := procAttachThreadInput.Call(curTID, targetTID, 1); r != 0 {
			defer procAttachThreadInput.Call(curTID, targetTID, 0)
		} else {
			attempt.attachTargetErr = err
		}
	}
	procAllowSetForegroundWindow.Call(^uintptr(0))
	if tapAlt {
		// Finish the tap before activation. Holding Alt down across
		// SetForegroundWindow delivers it to the app, and the next Enter
		// hits the menu instead of the text box.
		focusAltTap()
	}
	// Z-order while the threads are attached. After detach, SetForegroundWindow is ignored.
	raiseWindowInPlace(found)
	procBringWindowToTop.Call(found)
	procSetActiveWindow.Call(found)
	attempt.setFGRet, _, _ = procSetForegroundWindow.Call(found)
	return attempt
}

// focusAltTapEvents is keybd_event flags for one Alt press. The release is
// in the list so the key is up before the window is activated.
func focusAltTapEvents() []uintptr {
	return []uintptr{0, keyeventfKeyup}
}

func focusAltTap() {
	for _, flags := range focusAltTapEvents() {
		procKeybdEvent.Call(uintptr(vkMenu), 0, flags, 0)
	}
}

// foregroundWindowTitle returns the foreground window title ("" when none).
func foregroundWindowTitle() string {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return ""
	}
	return windowText(hwnd)
}

func foregroundWindowID() uint64 {
	hwnd, _, _ := procGetForegroundWindow.Call()
	return uint64(hwnd)
}

func windowIsHung(id uint64) bool {
	if id == 0 {
		return false
	}
	r, _, _ := procIsHungAppWindow.Call(uintptr(id))
	return r != 0
}

// winGUIThreadInfo is GUITHREADINFO. On amd64 the first HWND is 8-aligned,
// so four bytes of padding sit between Flags and HwndActive. cbSize is 72.
type winGUIThreadInfo struct {
	CbSize        uint32
	Flags         uint32
	HwndActive    uintptr
	HwndFocus     uintptr
	HwndCapture   uintptr
	HwndMenuOwner uintptr
	HwndMoveSize  uintptr
	HwndCaret     uintptr
	RcLeft        int32
	RcTop         int32
	RcRight       int32
	RcBottom      int32
}

func foregroundAcceptsText() bool {
	return foregroundKeyboardTarget().AcceptsText()
}

// foregroundKeyboardTarget reads the foreground thread. It does not activate
// a window or send input. A missing foreground window is not a text target.
func foregroundKeyboardTarget() KeyboardTextTarget {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return KeyboardTextTarget{}
	}
	var pid uint32
	tid, _, _ := procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if tid == 0 {
		return KeyboardTextTarget{Foreground: uint64(hwnd)}
	}
	info := winGUIThreadInfo{CbSize: uint32(unsafe.Sizeof(winGUIThreadInfo{}))}
	r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return KeyboardTextTarget{Foreground: uint64(hwnd)}
	}
	return KeyboardTextTarget{
		Foreground: uint64(hwnd),
		Focus:      uint64(info.HwndFocus),
		Caret:      uint64(info.HwndCaret),
		FocusClass: windowClass(info.HwndFocus),
	}
}

// windowClass reads the window class. GetClassName does not send WM_GETTEXT.
func windowClass(hwnd uintptr) string {
	if hwnd == 0 || procGetClassNameW.Find() != nil {
		return ""
	}
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(buf)
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

func fullWindowRect(id uint64) (WindowBounds, bool) {
	if id == 0 {
		return WindowBounds{}, false
	}
	var r winRect
	ok, _, _ := procGetWindowRect.Call(uintptr(id), uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return WindowBounds{}, false
	}
	return WindowBounds{
		X:      int(r.Left),
		Y:      int(r.Top),
		Width:  int(r.Right - r.Left),
		Height: int(r.Bottom - r.Top),
	}, true
}

func hwndWindowBounds(hwnd uintptr) (WindowBounds, bool) {
	if hwnd == 0 {
		return WindowBounds{}, false
	}
	var r winRect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return WindowBounds{}, false
	}
	w := int(r.Right - r.Left)
	h := int(r.Bottom - r.Top)
	if w < 64 || h < 64 {
		return WindowBounds{}, false
	}
	return WindowBounds{
		X:      int(r.Left),
		Y:      int(r.Top),
		Width:  w,
		Height: h,
		Title:  windowText(hwnd),
	}, true
}

func foregroundWindowBounds() (WindowBounds, bool) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	return hwndWindowBounds(hwnd)
}

func namedWindowBounds(titleSubstring string) (WindowBounds, bool) {
	titleSubstring = strings.TrimSpace(titleSubstring)
	if titleSubstring == "" {
		return WindowBounds{}, false
	}
	picked, ok := pickBestVisible(titleSubstring)
	if !ok {
		return WindowBounds{}, false
	}
	return hwndWindowBounds(picked.hwnd)
}

func namedWindowID(titleSubstring string) uint64 {
	titleSubstring = strings.TrimSpace(titleSubstring)
	if titleSubstring == "" {
		return 0
	}
	picked, ok := pickBestVisible(titleSubstring)
	if !ok {
		return 0
	}
	return uint64(picked.hwnd)
}

func windowOwnedBySelf(id uint64) bool {
	if id == 0 {
		return false
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(uintptr(id), uintptr(unsafe.Pointer(&pid)))
	return pid != 0 && int(pid) == os.Getpid()
}

// windowTitleAtPoint resolves the top-level window owning screen point (x,y)
// and returns its title ("" when none).
func rootWindowAtPoint(x, y int) uintptr {
	// POINT by value: two int32 packed into one uintptr on x64.
	hwnd, _, _ := procWindowFromPoint.Call(uintptr(uint32(x)) | uintptr(uint32(y))<<32)
	if hwnd == 0 {
		return 0
	}
	if root, _, _ := procGetAncestor.Call(hwnd, 2 /*GA_ROOT*/); root != 0 {
		hwnd = root
	}
	return hwnd
}

func windowTitleAtPoint(x, y int) string {
	hwnd := rootWindowAtPoint(x, y)
	if hwnd == 0 {
		return ""
	}
	return windowText(hwnd)
}

func windowIDAtPoint(x, y int) uint64 {
	return uint64(rootWindowAtPoint(x, y))
}

// windowText reads the caption without sending WM_GETTEXT.
// GetWindowText asks the target thread, so a higher-integrity window answers
// with an empty caption and a hung window never answers. An empty caption
// must not be treated as "this is the window we are driving".
func windowText(hwnd uintptr) string {
	if hwnd == 0 || procInternalGetWindowText.Find() != nil {
		return ""
	}
	buf := make([]uint16, 512)
	n, _, _ := procInternalGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(buf)
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}
