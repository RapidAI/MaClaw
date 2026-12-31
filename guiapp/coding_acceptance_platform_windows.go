//go:build windows

package guiapp

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
	"golang.org/x/sys/windows"
)

func platformDesktopAcceptanceSession() (desktopAcceptanceSession, string) {
	if testing.Testing() {
		return nil, acceptanceReasonTestNoDesktop
	}
	return &realDesktopSession{}, ""
}

// platformAcceptanceProgramOwnsWindow reports whether the started program
// owns a visible top-level window of its own. A console program has none:
// the console window belongs to conhost, not to the program.
func platformAcceptanceProgramOwnsWindow(ctx context.Context, pid int) bool {
	if ctx.Err() != nil {
		return false
	}
	_, _, err := acceptanceInspectProcessWindow(pid, false)
	return err == nil
}

func platformAcceptanceListens(project string) []acceptanceListen {
	if testing.Testing() {
		return nil
	}
	rows, err := acceptanceLoopbackListeners()
	if err != nil {
		return nil
	}
	var out []acceptanceListen
	seen := map[string]bool{}
	for _, row := range rows {
		if row.pid == 0 || int(row.pid) == os.Getpid() {
			continue
		}
		image, ok := acceptanceProcessImage(row.pid)
		if !ok || image == "" || acceptanceImageIsMaClaw(image) || !pathWithin(project, image) {
			continue
		}
		key := acceptancePathKey(image) + ":" + strconv.Itoa(row.port)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, acceptanceListen{Host: row.host, Port: row.port, Image: image})
	}
	return out
}

type realDesktopSession struct {
	exe     string
	cleanup func()
	claimed uintptr
}

func (s *realDesktopSession) Start(ctx context.Context, exe, dir string) (int, func(), error) {
	if testing.Testing() {
		return 0, nil, errors.New("refusing to launch a window under test")
	}
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return 0, nil, errors.New("empty executable")
	}
	cmdLine := acceptanceQuoteWindowsArg(exe)
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	err := windows.CreateProcess(
		windows.StringToUTF16Ptr(exe),
		windows.StringToUTF16Ptr(cmdLine),
		nil,
		nil,
		false,
		windows.CREATE_NEW_PROCESS_GROUP,
		nil,
		windows.StringToUTF16Ptr(dir),
		&si,
		&pi,
	)
	if err != nil {
		return 0, nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	proc := pi.Process
	pid := int(pi.ProcessId)
	if pid == 0 || pid == os.Getpid() {
		_ = windows.CloseHandle(proc)
		return 0, nil, errors.New("refusing process id")
	}
	allowAcceptanceChildForeground(uint32(pid))
	s.exe = exe
	s.cleanup = registerAcceptanceComputerUse(exe)
	var once sync.Once
	kill := func() {
		once.Do(func() {
			if s.cleanup != nil {
				s.cleanup()
			}
			cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
			_ = cmd.Run()
			_ = windows.CloseHandle(proc)
		})
	}
	if err := acceptanceWaitOwnedWindow(ctx, pid, exe); err != nil {
		kill()
		return 0, nil, err
	}
	return pid, kill, nil
}

func allowAcceptanceChildForeground(pid uint32) {
	if pid == 0 || testing.Testing() {
		return
	}
	_, _, _ = acceptanceAllowSetFG.Call(uintptr(pid))
}

// acceptanceWaitOwnedWindow waits until the started process has a visible
// window of this executable and that window's thread dispatches messages.
// CreateWindow returns before the message loop runs. SendInput and a
// caption read both wait on that loop, so a visible window is not enough.
// The wait stays inside acceptanceAttachWindow. A window that never
// answers is errAcceptanceHung.
func acceptanceWaitOwnedWindow(ctx context.Context, pid int, exe string) error {
	deadline := acceptanceNow().Add(acceptanceAttachWindow)
	sawWindow := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		inspect := acceptanceInspectOwned
		if inspect == nil {
			inspect = acceptanceInspectProcessWindow
		}
		hwnd, obs, err := inspect(pid, false)
		ready := err == nil && hwnd != 0 && acceptanceSameImage(obs.Image, exe)
		if ready || errors.Is(err, errAcceptanceHung) {
			sawWindow = true
		}
		if ready && acceptanceWindowPumps(hwnd) {
			return nil
		}
		if !acceptanceNow().Before(deadline) {
			if sawWindow {
				return errAcceptanceHung
			}
			return errors.New("没有等到该进程的可见窗口")
		}
		acceptanceWait(50 * time.Millisecond)
	}
}

// acceptanceWindowPumps reports whether the window thread dispatched one
// WM_NULL. The probe is bounded, and a test hook is the only caller under
// go test.
func acceptanceWindowPumps(hwnd uintptr) bool {
	if acceptanceWindowPumpsHook != nil {
		return acceptanceWindowPumpsHook(hwnd)
	}
	if hwnd == 0 || testing.Testing() {
		return false
	}
	var result uintptr
	r, _, _ := acceptanceSendMessageTimeout.Call(
		hwnd,
		acceptanceWMNull,
		0,
		0,
		acceptanceSMTOAbortIfHung,
		uintptr(acceptancePumpWaitMS),
		uintptr(unsafe.Pointer(&result)),
	)
	runtime.KeepAlive(&result)
	return r != 0
}

func (s *realDesktopSession) Observe(ctx context.Context, pid int) (desktopObservation, error) {
	if err := ctx.Err(); err != nil {
		return desktopObservation{}, err
	}
	// The window of the process this session started. claimOwned activates
	// it immediately before input.
	if acceptanceObserveOwned != nil {
		obs, ok := acceptanceObserveOwned(pid)
		if !ok {
			return desktopObservation{}, errors.New("没有可见窗口")
		}
		return obs, nil
	}
	_, obs, err := acceptanceInspectProcessWindow(pid, true)
	if err != nil {
		return desktopObservation{}, err
	}
	return obs, nil
}

func (s *realDesktopSession) Click(ctx context.Context, pid, x, y int) error {
	obs, err := s.authorizeClaimed(ctx, pid, "")
	if err != nil {
		return err
	}
	if why := acceptanceClickOutside(obs, x, y); why != "" {
		return &acceptanceDesktopDriveFault{detail: "click_outside", reason: why}
	}
	return acceptanceSendDesktopClick(x, y)
}

// authorizeClaimed activates the started process window, then reads the
// foreground once. That read is the send authority. A later read must not
// authorize a different window whose rectangle still contains the point.
// The process id on that read must be the process this session started,
// and the window must be the one just activated. Caption collection runs
// inside the read and can take long enough for focus to move, so the
// foreground is checked again immediately before the caller sends input.
func (s *realDesktopSession) authorizeClaimed(ctx context.Context, pid int, key string) (desktopObservation, error) {
	if err := ctx.Err(); err != nil {
		return desktopObservation{}, err
	}
	if err := s.claimOwned(ctx, pid); err != nil {
		return desktopObservation{}, err
	}
	obs, ok := s.foreground()
	if obs.unresponsive {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "observe_failed",
			reason: "观察窗口失败：窗口没有响应。没有发送键鼠。",
		}
	}
	if err := acceptanceDesktopAuthorize(obs, ok, s.exe, key); err != nil {
		return desktopObservation{}, err
	}
	if !acceptanceClaimedProcess(obs, pid) {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台映像路径与刚构建的程序不一致，没有点击也没有按键。",
		}
	}
	if !acceptanceClaimedWindow(obs, s.claimed) {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台窗口不是刚激活的那个，没有点击也没有按键。",
		}
	}
	return acceptanceConfirmForegroundStill(obs)
}

// acceptanceConfirmForegroundStill refuses when focus left the window the
// authorizing read named. It does not adopt whatever is in front now.
// A test foreground hook never calls GetForegroundWindow.
func acceptanceConfirmForegroundStill(obs desktopObservation) (desktopObservation, error) {
	if acceptanceReadForeground != nil {
		return obs, nil
	}
	live := acceptanceLiveForegroundHWND()
	if !acceptanceClaimedWindow(obs, live) {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台窗口不是刚激活的那个，没有点击也没有按键。",
		}
	}
	return acceptanceRefreshOwnedRect(obs, live), nil
}

func acceptanceLiveForegroundHWND() uintptr {
	hwnd, _, _ := acceptanceGetForegroundWindow.Call()
	return hwnd
}

// acceptanceRefreshOwnedRect replaces the click rectangle with the one the
// window has at send time. The caption walk can outlast a move or resize.
func acceptanceRefreshOwnedRect(obs desktopObservation, hwnd uintptr) desktopObservation {
	left, top, right, bottom, ok := acceptanceWindowRect(hwnd)
	if !ok {
		return obs
	}
	obs.Left, obs.Top, obs.Right, obs.Bottom = left, top, right, bottom
	obs.HasBounds = right > left && bottom > top
	obs.Covers = acceptanceRectCovers(left, top, right, bottom)
	return obs
}

// acceptanceClaimedWindow reports whether this foreground read is the
// top-level window claimOwned just activated. A test hook does not record
// a window id.
func acceptanceClaimedWindow(obs desktopObservation, hwnd uintptr) bool {
	if acceptanceReadForeground != nil {
		return true
	}
	return hwnd != 0 && obs.windowID == hwnd
}

// acceptanceClaimedProcess reports whether this foreground read belongs to
// the process the session started. A test hook supplies the observation and
// does not record a process id.
func acceptanceClaimedProcess(obs desktopObservation, pid int) bool {
	if acceptanceReadForeground != nil {
		return true
	}
	return pid > 0 && obs.processID == pid
}

// claimOwned makes the started process's window the foreground. SendInput
// is delivered to the foreground window, and the authorizing read runs
// after this returns.
func (s *realDesktopSession) claimOwned(ctx context.Context, pid int) error {
	s.claimed = 0
	if err := ctx.Err(); err != nil {
		return err
	}
	if acceptanceActivateOwned != nil {
		return acceptanceActivateOwned(pid)
	}
	if testing.Testing() {
		return nil
	}
	hwnd, err := acceptanceClaimProcessWindow(pid)
	if err != nil {
		return err
	}
	s.claimed = hwnd
	return nil
}

func acceptanceClaimProcessWindow(pid int) (uintptr, error) {
	hwnd, _, err := acceptanceInspectProcessWindow(pid, false)
	if err != nil || hwnd == 0 {
		log.Printf("[coding-acceptance] desktop pid=%d window: %v", pid, err)
		reason := "观察窗口失败：没有可见窗口。没有发送键鼠。"
		if errors.Is(err, errAcceptanceHung) {
			reason = "观察窗口失败：窗口没有响应。没有发送键鼠。"
		}
		return 0, &acceptanceDesktopDriveFault{detail: "observe_failed", reason: reason}
	}
	if err := accessibility.ActivateWindow(uint64(hwnd)); err != nil {
		log.Printf("[coding-acceptance] desktop pid=%d focus: %v", pid, err)
		return 0, &acceptanceDesktopDriveFault{
			detail: "focus_failed",
			reason: acceptanceReasonNotForeground,
		}
	}
	return hwnd, nil
}

func (s *realDesktopSession) foreground() (desktopObservation, bool) {
	if acceptanceReadForeground != nil {
		return acceptanceReadForeground()
	}
	return acceptanceForegroundObservation()
}

func acceptanceSendDesktopClick(x, y int) error {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if acceptanceDesktopClickHook != nil {
		return acceptanceDesktopClickHook(x, y)
	}
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	return guiautomation.NewInputSimulator().Click(x, y)
}

func (s *realDesktopSession) Key(ctx context.Context, pid int, key string) error {
	if err := s.allowInput(ctx, pid, key); err != nil {
		return err
	}
	return acceptanceSendDesktopKey(key)
}

func acceptanceSendDesktopKey(key string) error {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	return guiautomation.NewInputSimulator().KeyCombo(key)
}

func (s *realDesktopSession) allowInput(ctx context.Context, pid int, key string) error {
	_, err := s.authorizeClaimed(ctx, pid, key)
	return err
}

type acceptanceListenRow struct {
	host string
	port int
	pid  uint32
}

func acceptanceLoopbackListeners() ([]acceptanceListenRow, error) {
	raw, err := acceptanceTCPTable(2) // AF_INET
	if err != nil {
		return nil, err
	}
	rows := parseAcceptanceTCP4(raw)
	if raw6, err6 := acceptanceTCPTable(23); err6 == nil {
		rows = append(rows, parseAcceptanceTCP6(raw6)...)
	}
	return rows, nil
}

func acceptanceTCPTable(family uintptr) ([]byte, error) {
	iphlp := windows.NewLazySystemDLL("iphlpapi.dll")
	proc := iphlp.NewProc("GetExtendedTcpTable")
	var size uint32
	// TCP_TABLE_OWNER_PID_LISTENER = 3
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 1, family, 3, 0)
	if r != 122 && r != 0 { // ERROR_INSUFFICIENT_BUFFER
		return nil, errors.New("GetExtendedTcpTable size")
	}
	if size == 0 || size > 8<<20 {
		return nil, errors.New("GetExtendedTcpTable size")
	}
	buf := make([]byte, size)
	r, _, _ = proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 1, family, 3, 0)
	if r != 0 {
		return nil, errors.New("GetExtendedTcpTable")
	}
	if int(size) < len(buf) {
		buf = buf[:size]
	}
	return buf, nil
}

func parseAcceptanceTCP4(buf []byte) []acceptanceListenRow {
	if len(buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(buf[:4]))
	const row = 24
	var out []acceptanceListenRow
	for i := 0; i < n; i++ {
		off := 4 + i*row
		if off+row > len(buf) {
			break
		}
		addr := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		port := ntohs(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		pid := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		if addr != 0x0100007f || port <= 0 {
			continue
		}
		out = append(out, acceptanceListenRow{host: "127.0.0.1", port: port, pid: pid})
	}
	return out
}

func parseAcceptanceTCP6(buf []byte) []acceptanceListenRow {
	if len(buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(buf[:4]))
	// MIB_TCP6ROW_OWNER_PID: 16+4+4+16+4+4+4+4 = 56
	const row = 56
	var out []acceptanceListenRow
	for i := 0; i < n; i++ {
		off := 4 + i*row
		if off+row > len(buf) {
			break
		}
		addr := buf[off : off+16]
		if !acceptanceIsIPv6Loopback(addr) {
			continue
		}
		port := ntohs(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		pid := binary.LittleEndian.Uint32(buf[off+52 : off+56])
		if port <= 0 {
			continue
		}
		out = append(out, acceptanceListenRow{host: "::1", port: port, pid: pid})
	}
	return out
}

func acceptanceIsIPv6Loopback(addr []byte) bool {
	if len(addr) != 16 {
		return false
	}
	for i := 0; i < 15; i++ {
		if addr[i] != 0 {
			return false
		}
	}
	return addr[15] == 1
}

func ntohs(v uint32) int {
	return int((v&0xff)<<8 | (v>>8)&0xff)
}

func acceptanceProcessImage(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	var buf [32768]uint16
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", false
	}
	return windows.UTF16ToString(buf[:n]), true
}

var (
	acceptanceUser32                = windows.NewLazySystemDLL("user32.dll")
	acceptanceEnumWindows           = acceptanceUser32.NewProc("EnumWindows")
	acceptanceGetWindowThreadPID    = acceptanceUser32.NewProc("GetWindowThreadProcessId")
	acceptanceIsWindowVisible       = acceptanceUser32.NewProc("IsWindowVisible")
	acceptanceSendMessageTimeout    = acceptanceUser32.NewProc("SendMessageTimeoutW")
	acceptanceInternalGetWindowText = acceptanceUser32.NewProc("InternalGetWindowText")
	acceptanceGetClassName          = acceptanceUser32.NewProc("GetClassNameW")
	acceptanceGetWindowRect         = acceptanceUser32.NewProc("GetWindowRect")
	acceptanceGetSystemMetrics      = acceptanceUser32.NewProc("GetSystemMetrics")
	acceptanceGetForegroundWindow   = acceptanceUser32.NewProc("GetForegroundWindow")
	acceptanceAllowSetFG            = acceptanceUser32.NewProc("AllowSetForegroundWindow")
	acceptanceEnumChildWindows      = acceptanceUser32.NewProc("EnumChildWindows")
	acceptanceGetGUIThreadInfo      = acceptanceUser32.NewProc("GetGUIThreadInfo")
	acceptanceGetWindowLong         = acceptanceUser32.NewProc("GetWindowLongW")
	acceptanceIsHungAppWindow       = acceptanceUser32.NewProc("IsHungAppWindow")
	acceptanceDwm                   = windows.NewLazySystemDLL("dwmapi.dll")
	acceptanceDwmGetWindowAttribute = acceptanceDwm.NewProc("DwmGetWindowAttribute")
	acceptanceWindowEnumMu          sync.Mutex
	acceptanceChildLabelsSlot       []string
	acceptanceSawPasswordEdit       bool
	acceptanceChildCaptionHung      bool
	acceptanceChildEnumCB           = windows.NewCallback(acceptanceCollectChildLabel)
	// NewCallback pins a thunk for the process lifetime. The window wait calls
	// EnumWindows every 50ms, so this one callback is reused.
	acceptanceEnumWindowsCB = windows.NewCallback(acceptanceEnumTopWindow)
)

const (
	acceptanceESPassword      = 0x0020
	acceptanceWSExToolWindow  = 0x00000080
	acceptanceWSExNoActivate  = 0x08000000
	acceptanceWMNull          = 0x0000
	acceptanceWMGetText       = 0x000D
	acceptanceSMTOAbortIfHung = 0x0002
	acceptanceCaptionWaitMS   = 500
	acceptancePumpWaitMS      = 50
	// acceptanceGWLExStyle is GWL_EXSTYLE (-20). A signed conversion to
	// uintptr does not compile.
	acceptanceGWLExStyle = ^uintptr(19)
	acceptanceDWMCloaked = 14
)

var errAcceptanceNoWindow = errors.New("没有可见窗口")

type acceptanceWinScan struct {
	pid     int
	hwnd    uintptr
	tid     uintptr
	area    int
	frame   bool
	obs     desktopObservation
	found   bool
	sawHung bool
}

func acceptanceEnumTopWindow(hwnd, lparam uintptr) uintptr {
	target := (*acceptanceWinScan)(unsafe.Pointer(lparam))
	var winPID uint32
	tid, _, _ := acceptanceGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
	runtime.KeepAlive(&winPID)
	if int(winPID) != target.pid {
		return 1
	}
	// Geometry and style only. GetWindowText sends WM_GETTEXT and would
	// stall this callback, and the attach poll, on a thread that is not
	// pumping messages yet. Hidden windows return before the hung and
	// cloak queries; a hung or empty window returns before the cloak query.
	vis, _, _ := acceptanceIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	left, top, right, bottom, area := acceptanceWindowArea(hwnd)
	hung := acceptanceWindowHung(hwnd)
	if hung && area > 0 {
		target.sawHung = true
	}
	if hung || area <= 0 || acceptanceWindowCloaked(hwnd) {
		return 1
	}
	next := acceptanceOwnedRank{frame: acceptanceWindowIsFrame(hwnd), area: area}
	best := acceptanceOwnedRank{frame: target.frame, area: target.area}
	if !acceptancePreferOwnedWindow(target.found, best, next) {
		return 1
	}
	target.hwnd = hwnd
	target.tid = tid
	target.area = area
	target.frame = next.frame
	target.obs = desktopObservation{
		HasBounds: true,
		Left:      left,
		Top:       top,
		Right:     right,
		Bottom:    bottom,
	}
	target.found = true
	return 1
}

func acceptanceObservePID(pid int) (desktopObservation, bool) {
	_, obs, err := acceptanceInspectProcessWindow(pid, false)
	return obs, err == nil
}

// acceptanceInspectProcessWindow finds the visible top-level window of pid.
// controls also reads that window's caption, child captions, and keyboard
// focus. Those asks go to the window's thread and stay off the attach poll.
func acceptanceInspectProcessWindow(pid int, controls bool) (uintptr, desktopObservation, error) {
	acceptanceWindowEnumMu.Lock()
	defer acceptanceWindowEnumMu.Unlock()
	scan := &acceptanceWinScan{pid: pid}
	acceptanceEnumWindows.Call(acceptanceEnumWindowsCB, uintptr(unsafe.Pointer(scan)))
	if !scan.found || scan.hwnd == 0 {
		if scan.sawHung {
			return 0, desktopObservation{}, errAcceptanceHung
		}
		return 0, desktopObservation{}, errAcceptanceNoWindow
	}
	if acceptanceWindowHung(scan.hwnd) {
		return 0, desktopObservation{}, errAcceptanceHung
	}
	obs, ok := acceptanceDescribeOwnedWindow(scan.hwnd, scan.tid, scan.obs, controls)
	if !ok {
		return 0, desktopObservation{}, errAcceptanceHung
	}
	if image, okImage := acceptanceProcessImage(uint32(pid)); okImage {
		obs.Image = image
	}
	return scan.hwnd, obs, nil
}

func acceptanceWindowArea(hwnd uintptr) (left, top, right, bottom, area int) {
	left, top, right, bottom, ok := acceptanceWindowRect(hwnd)
	if !ok || right <= left || bottom <= top {
		return left, top, right, bottom, 0
	}
	return left, top, right, bottom, (right - left) * (bottom - top)
}

func acceptanceWindowHung(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := acceptanceIsHungAppWindow.Call(hwnd)
	return r != 0
}

func acceptanceWindowCloaked(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var cloaked int32
	r, _, _ := acceptanceDwmGetWindowAttribute.Call(hwnd, acceptanceDWMCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	runtime.KeepAlive(&cloaked)
	if r != 0 {
		return false
	}
	return cloaked != 0
}

func acceptanceWindowIsFrame(hwnd uintptr) bool {
	ex, _, _ := acceptanceGetWindowLong.Call(hwnd, acceptanceGWLExStyle)
	return ex&acceptanceWSExToolWindow == 0 && ex&acceptanceWSExNoActivate == 0
}

// acceptanceDescribeOwnedWindow reads the caption after the window has been
// chosen. Class and the screen-coverage flag do not send a window message.
func acceptanceDescribeOwnedWindow(hwnd, tid uintptr, obs desktopObservation, controls bool) (desktopObservation, bool) {
	if hwnd == 0 || acceptanceWindowHung(hwnd) {
		return desktopObservation{}, false
	}
	obs.Class = acceptanceWindowText(acceptanceGetClassName, hwnd, 256)
	obs.Covers = acceptanceRectCovers(obs.Left, obs.Top, obs.Right, obs.Bottom)
	if !controls {
		return obs, true
	}
	title, answered := acceptanceWindowCaption(hwnd, 512)
	if !answered {
		return desktopObservation{}, false
	}
	obs.Title = title
	labels, password, hung := acceptanceChildLabels(hwnd)
	if hung {
		return desktopObservation{}, false
	}
	focused, focusPassword, hung := acceptanceFocusedText(tid)
	if hung {
		return desktopObservation{}, false
	}
	obs.Labels = labels
	obs.Focused = focused
	obs.PasswordEdit = password || focusPassword
	return obs, true
}

// acceptanceWindowCaption reads WM_GETTEXT with a bounded wait. GetWindowText
// waits on the window thread with no timeout, so a game that has not entered
// its message loop would stall the whole acceptance turn.
func acceptanceWindowCaption(hwnd uintptr, n int) (string, bool) {
	if hwnd == 0 || n <= 1 {
		return "", false
	}
	// Text already stored on the window does not need a cross-thread
	// message. Owner-draw controls keep that storage empty and still
	// answer WM_GETTEXT, so an empty internal read falls through.
	if text, ok := acceptanceInternalCaption(hwnd, n); ok {
		return text, true
	}
	buf := make([]uint16, n)
	var copied uintptr
	r, _, _ := acceptanceSendMessageTimeout.Call(
		hwnd,
		acceptanceWMGetText,
		uintptr(n),
		uintptr(unsafe.Pointer(&buf[0])),
		acceptanceSMTOAbortIfHung,
		acceptanceCaptionWaitMS,
		uintptr(unsafe.Pointer(&copied)),
	)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(&copied)
	if r == 0 {
		return "", false
	}
	if copied == 0 {
		return "", true
	}
	if copied > uintptr(n) {
		copied = uintptr(n)
	}
	return windows.UTF16ToString(buf[:copied]), true
}

func acceptanceInternalCaption(hwnd uintptr, n int) (string, bool) {
	if acceptanceInternalGetWindowText.Find() != nil {
		return "", false
	}
	buf := make([]uint16, n)
	got, _, _ := acceptanceInternalGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(n))
	runtime.KeepAlive(buf)
	if got == 0 || int(got) >= n {
		return "", false
	}
	text := windows.UTF16ToString(buf[:got])
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}

func acceptanceWindowText(proc *windows.LazyProc, hwnd uintptr, n int) string {
	buf := make([]uint16, n)
	got, _, _ := proc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(n))
	runtime.KeepAlive(buf)
	if got == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:got])
}

func acceptanceWindowRect(hwnd uintptr) (left, top, right, bottom int, ok bool) {
	var rect [4]int32
	r, _, _ := acceptanceGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect[0])))
	runtime.KeepAlive(&rect)
	if r == 0 {
		return 0, 0, 0, 0, false
	}
	return int(rect[0]), int(rect[1]), int(rect[2]), int(rect[3]), true
}

func acceptanceRectCovers(left, top, right, bottom int) bool {
	width := right - left
	height := bottom - top
	if width <= 0 || height <= 0 {
		return false
	}
	cx, _, _ := acceptanceGetSystemMetrics.Call(0)
	cy, _, _ := acceptanceGetSystemMetrics.Call(1)
	if cx == 0 || cy == 0 {
		return false
	}
	return width*height*10 >= int(cx)*int(cy)*9
}

type acceptanceGUIThreadInfo struct {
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

// acceptanceForegroundObservation reads the foreground window. Clicks and
// keys are refused unless this image is the executable just built.
func acceptanceForegroundObservation() (desktopObservation, bool) {
	acceptanceWindowEnumMu.Lock()
	defer acceptanceWindowEnumMu.Unlock()
	hwnd, _, _ := acceptanceGetForegroundWindow.Call()
	if hwnd == 0 {
		return desktopObservation{}, false
	}
	if acceptanceWindowHung(hwnd) {
		return desktopObservation{unresponsive: true}, false
	}
	var winPID uint32
	tid, _, _ := acceptanceGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
	runtime.KeepAlive(&winPID)
	title, answered := acceptanceWindowCaption(hwnd, 512)
	if !answered {
		return desktopObservation{unresponsive: true}, false
	}
	class := acceptanceWindowText(acceptanceGetClassName, hwnd, 256)
	labels, passwordEdit, childHung := acceptanceChildLabels(hwnd)
	if childHung {
		return desktopObservation{unresponsive: true}, false
	}
	focused, focusPassword, focusHung := acceptanceFocusedText(tid)
	if focusHung {
		return desktopObservation{unresponsive: true}, false
	}
	obs := desktopObservation{
		Title:        title,
		Class:        class,
		Labels:       labels,
		Focused:      focused,
		PasswordEdit: passwordEdit || focusPassword,
		windowID:     hwnd,
	}
	if left, top, right, bottom, okRect := acceptanceWindowRect(hwnd); okRect {
		obs.Left, obs.Top, obs.Right, obs.Bottom = left, top, right, bottom
		obs.HasBounds = right > left && bottom > top
		obs.Covers = acceptanceRectCovers(left, top, right, bottom)
	}
	obs.processID = int(winPID)
	if image, ok := acceptanceProcessImage(winPID); ok {
		obs.Image = image
	}
	if obs.Image == "" && obs.Title == "" && obs.Class == "" {
		return desktopObservation{}, false
	}
	return obs, true
}

func acceptanceCollectChildLabel(hwnd, _ uintptr) uintptr {
	if acceptanceChildCaptionHung {
		return 0
	}
	if acceptanceHWNDPasswordEdit(hwnd) {
		acceptanceSawPasswordEdit = true
		return 1
	}
	if len(acceptanceChildLabelsSlot) >= 40 {
		return 1
	}
	text, answered := acceptanceWindowCaption(hwnd, 128)
	if !answered {
		acceptanceChildCaptionHung = true
		return 0
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 80 {
		return 1
	}
	acceptanceChildLabelsSlot = append(acceptanceChildLabelsSlot, text)
	return 1
}

func acceptanceChildLabels(hwnd uintptr) ([]string, bool, bool) {
	acceptanceChildLabelsSlot = nil
	acceptanceSawPasswordEdit = false
	acceptanceChildCaptionHung = false
	acceptanceEnumChildWindows.Call(hwnd, acceptanceChildEnumCB, 0)
	out := append([]string(nil), acceptanceChildLabelsSlot...)
	saw := acceptanceSawPasswordEdit
	hung := acceptanceChildCaptionHung
	acceptanceChildLabelsSlot = nil
	acceptanceSawPasswordEdit = false
	acceptanceChildCaptionHung = false
	return out, saw, hung
}

func acceptanceFocusedText(thread uintptr) (string, bool, bool) {
	if thread == 0 {
		return "", false, false
	}
	info := acceptanceGUIThreadInfo{CbSize: uint32(unsafe.Sizeof(acceptanceGUIThreadInfo{}))}
	r, _, _ := acceptanceGetGUIThreadInfo.Call(thread, uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if r == 0 || info.HwndFocus == 0 {
		return "", false, false
	}
	if acceptanceHWNDPasswordEdit(info.HwndFocus) {
		return "", true, false
	}
	text, answered := acceptanceWindowCaption(info.HwndFocus, 128)
	if !answered {
		return "", false, true
	}
	return strings.TrimSpace(text), false, false
}

// acceptancePasswordEditClass reports an edit control whose style is the
// password style. The text of that control is not an observation.
func acceptancePasswordEditClass(class string, style uintptr) bool {
	c := strings.ToLower(strings.TrimSpace(class))
	if c != "edit" && !strings.Contains(c, "richedit") {
		return false
	}
	return style&acceptanceESPassword != 0
}

func acceptanceHWNDPasswordEdit(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	class := acceptanceWindowText(acceptanceGetClassName, hwnd, 64)
	style, _, _ := acceptanceGetWindowLong.Call(hwnd, ^uintptr(15))
	return acceptancePasswordEditClass(class, style)
}
