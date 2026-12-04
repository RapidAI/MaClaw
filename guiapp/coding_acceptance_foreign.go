package guiapp

import (
	"context"
	"errors"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// errAcceptanceWayland means this session has no X11 window for the process
// that was started. A Wayland compositor does not give another program a
// window id or a way to deliver a key to that window.
var errAcceptanceWayland = errors.New("当前会话是 Wayland，没有这个进程的 X11 窗口")

// errAcceptanceNoDisplay means there is no X11 display to ask.
var errAcceptanceNoDisplay = errors.New("没有 X11 显示，不能验收窗口程序")

// errAcceptanceNoXdotool means the X11 driver is not installed. ydotool is
// not a substitute: it injects keys into the seat, not into one window.
var errAcceptanceNoXdotool = errors.New("没有 xdotool，不能验收窗口程序")

// errAcceptanceNoAX means macOS will not let this process raise a window
// or post a key to the started process.
var errAcceptanceNoAX = errors.New("没有辅助功能权限，不能把按键送进刚构建的窗口")

const acceptanceForeignCommandWait = 400 * time.Millisecond

// acceptanceForeignControlWait is how long a healthy accessibility walk
// may take, including starting the interpreter. It is longer than one
// xdotool query on purpose. A walk that misses this deadline is not the
// input pump: the key still goes out, and the same walk is not started
// again until acceptanceForeignControlCooldown has passed.
const acceptanceForeignControlWait = 1500 * time.Millisecond

const acceptanceForeignControlCooldown = 30 * time.Second

// acceptanceForeignFocusWait is how long activation may take to make the
// owned window the foreground. The first read that already matches returns
// immediately. The wait is the same 20ms step Windows uses inside
// requestForeground.
const acceptanceForeignFocusWait = 500 * time.Millisecond

// acceptanceForeignFocusSlice is one foreground sample. A tool call may
// use only this long, so the first read cannot spend the whole focus wait.
const acceptanceForeignFocusSlice = 100 * time.Millisecond

// acceptanceForegroundMinArea is the smallest on-screen window that can be
// the foreground while a larger window is also listed. A smaller window is
// an overlay, on any layer. It is the foreground only when every listed
// window is smaller.
const acceptanceForegroundMinArea = 32 * 32

// acceptanceForeignControls is the caption set of one owned window.
// Password is a real password control. The text inside it is not copied.
type acceptanceForeignControls struct {
	Labels    []string
	Focused   string
	FocusKind string
	Password  bool
}

// acceptanceForeignWindow is one visible top-level window. An empty title
// is still a window: games often have none. Identity is the process and
// the window id.
type acceptanceForeignWindow struct {
	ID            uintptr
	PID           int
	Area          int
	Frame         bool
	Title         string
	Class         string
	Image         string
	Left, Top     int
	Right, Bottom int
	Covers        bool
}

// acceptanceForeignScan is one listing of the started process.
type acceptanceForeignScan struct {
	Windows []acceptanceForeignWindow
	Wayland bool
	Secure  bool
	ScreenW int
	ScreenH int
}

// Hooks replace the operating-system calls. Production leaves them nil.
// A test is the only caller on Windows, where the macOS and Linux files
// are not compiled.
var (
	acceptanceForeignLaunchHook     func(ctx context.Context, exe, dir string) (int, func(), error)
	acceptanceForeignWindowsHook    func(ctx context.Context, pid int) (acceptanceForeignScan, error)
	acceptanceForeignAnswersHook    func(pid int, id uintptr) bool
	acceptanceForeignActivateHook   func(pid int, id uintptr) error
	acceptanceForeignForegroundHook func() (desktopObservation, bool)
	acceptanceForeignConfirmHook    func() (uintptr, bool)
	acceptanceForeignControlsHook   func(pid int, id uintptr) (acceptanceForeignControls, error)
	acceptanceForeignKeyHook        func(pid int, key string) error
	acceptanceForeignClickHook      func(pid, x, y int) error
	acceptanceForeignDisplayHook    func() error

	acceptanceForeignOSLaunch     func(ctx context.Context, exe, dir string) (int, func(), error)
	acceptanceForeignOSDisplay    func() error
	acceptanceForeignOSWindows    func(ctx context.Context, pid int) (acceptanceForeignScan, error)
	acceptanceForeignOSAnswers    func(pid int, id uintptr) bool
	acceptanceForeignOSActivate   func(pid int, id uintptr) error
	acceptanceForeignOSForeground func() (desktopObservation, bool)
	acceptanceForeignOSConfirm    func() (uintptr, bool)
	acceptanceForeignOSRect       func(id uintptr) (left, top, right, bottom int, ok bool)
	acceptanceForeignOSControls   func(pid int, id uintptr) (acceptanceForeignControls, error)
	acceptanceForeignOSKey        func(pid int, key string) error
	acceptanceForeignOSClick      func(pid, x, y int) error
)

// foreignDesktopSession drives a windowed program on macOS or Linux.
// The window it owns is the one the started process created. A key is
// sent only after that same window is in front.
type foreignDesktopSession struct {
	exe     string
	cleanup func()
	claimed uintptr
}

func (s *foreignDesktopSession) Start(ctx context.Context, exe, dir string) (int, func(), error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	if err := acceptanceForeignDisplay(); err != nil {
		return 0, nil, err
	}
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return 0, nil, errors.New("empty executable")
	}
	pid, procKill, err := acceptanceForeignLaunch(ctx, exe, dir)
	if err != nil || pid <= 0 {
		if procKill != nil {
			procKill()
		}
		if err == nil {
			err = errors.New("refusing process id")
		}
		return 0, nil, err
	}
	if pid == os.Getpid() {
		if procKill != nil {
			procKill()
		}
		return 0, nil, errors.New("refusing process id")
	}
	s.exe = exe
	s.cleanup = registerAcceptanceComputerUse(exe)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			if s.cleanup != nil {
				s.cleanup()
				s.cleanup = nil
			}
			if procKill != nil {
				procKill()
			}
		})
	}
	if err := acceptanceForeignWaitOwned(ctx, pid, exe); err != nil {
		stop()
		return 0, nil, err
	}
	return pid, stop, nil
}

func (s *foreignDesktopSession) Observe(ctx context.Context, pid int) (desktopObservation, error) {
	if err := ctx.Err(); err != nil {
		return desktopObservation{}, err
	}
	scan, err := acceptanceForeignScanWindows(ctx, pid)
	// The turn ended during the list. That is a cancel, including when the
	// list also came back hung or empty.
	if ctx.Err() != nil {
		return desktopObservation{}, ctx.Err()
	}
	if errors.Is(err, errAcceptanceHung) {
		return desktopObservation{}, errAcceptanceHung
	}
	if err != nil {
		return desktopObservation{}, errors.New("没有可见窗口")
	}
	win, ok := acceptanceForeignPick(scan.Windows, pid)
	if !ok {
		return desktopObservation{}, errors.New("没有可见窗口")
	}
	if !acceptanceForeignWindowAnswers(pid, win.ID) {
		if ctx.Err() != nil {
			return desktopObservation{}, ctx.Err()
		}
		return desktopObservation{}, errAcceptanceHung
	}
	obs := win.observation(scan.ScreenW, scan.ScreenH)
	if scan.Secure {
		obs.PasswordEdit = true
	}
	controls, cerr := acceptanceForeignReadControls(pid, win.ID)
	if ctx.Err() != nil {
		return desktopObservation{}, ctx.Err()
	}
	if errors.Is(cerr, errAcceptanceHung) {
		return desktopObservation{}, errAcceptanceHung
	}
	if cerr == nil {
		obs = acceptanceApplyForeignControls(obs, controls)
	}
	return obs, nil
}

func (s *foreignDesktopSession) Click(ctx context.Context, pid, x, y int) error {
	obs, err := s.authorize(ctx, pid, "")
	if err != nil {
		return err
	}
	if why := acceptanceClickOutside(obs, x, y); why != "" {
		return &acceptanceDesktopDriveFault{detail: "click_outside", reason: why}
	}
	return acceptanceForeignSendClick(pid, x, y)
}

func (s *foreignDesktopSession) Key(ctx context.Context, pid int, key string) error {
	if _, err := s.authorize(ctx, pid, key); err != nil {
		return err
	}
	return acceptanceForeignSendKey(pid, key)
}

// authorize raises the owned window and reads the foreground once.
// The key goes out only when that read is still the window just raised
// and still the process this session started.
func (s *foreignDesktopSession) authorize(ctx context.Context, pid int, key string) (desktopObservation, error) {
	if err := ctx.Err(); err != nil {
		return desktopObservation{}, err
	}
	if err := s.claim(ctx, pid); err != nil {
		return desktopObservation{}, err
	}
	obs, ok := acceptanceForeignReadForeground()
	if fault := acceptanceForeignUnresponsiveFault(obs, pid, s.claimed); fault != nil {
		return desktopObservation{}, fault
	}
	if err := acceptanceDesktopAuthorize(obs, ok, s.exe, key); err != nil {
		return desktopObservation{}, err
	}
	if obs.processID != pid {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台映像路径与刚构建的程序不一致，没有点击也没有按键。",
		}
	}
	if s.claimed == 0 || obs.windowID != s.claimed {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台窗口不是刚激活的那个，没有点击也没有按键。",
		}
	}
	return acceptanceForeignStillForeground(obs)
}

func (s *foreignDesktopSession) claim(ctx context.Context, pid int) error {
	s.claimed = 0
	if err := ctx.Err(); err != nil {
		return err
	}
	scan, err := acceptanceForeignScanWindows(ctx, pid)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errAcceptanceHung) || (err == nil && !acceptanceForeignPickOK(scan, pid)) {
		reason := "观察窗口失败：没有可见窗口。没有发送键鼠。"
		if errors.Is(err, errAcceptanceHung) {
			reason = "观察窗口失败：窗口没有响应。没有发送键鼠。"
		}
		return &acceptanceDesktopDriveFault{detail: "observe_failed", reason: reason}
	}
	if err != nil {
		return &acceptanceDesktopDriveFault{
			detail: "observe_failed",
			reason: "观察窗口失败：没有可见窗口。没有发送键鼠。",
		}
	}
	win, _ := acceptanceForeignPick(scan.Windows, pid)
	activate := acceptanceForeignActivateHook
	if activate == nil && !testing.Testing() {
		activate = acceptanceForeignOSActivate
	}
	if activate == nil {
		if testing.Testing() {
			s.claimed = win.ID
			return nil
		}
		return &acceptanceDesktopDriveFault{
			detail: "focus_failed",
			reason: acceptanceReasonNotForeground,
		}
	}
	if err := activate(pid, win.ID); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errAcceptanceHung) {
			return &acceptanceDesktopDriveFault{
				detail: "observe_failed",
				reason: "观察窗口失败：窗口没有响应。没有发送键鼠。",
			}
		}
		var fault *acceptanceDesktopDriveFault
		if errors.As(err, &fault) {
			return err
		}
		log.Printf("[coding-acceptance] desktop pid=%d window=%d focus: %v", pid, win.ID, err)
		return &acceptanceDesktopDriveFault{
			detail: "focus_failed",
			reason: acceptanceReasonNotForeground,
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.claimed = win.ID
	return nil
}

func acceptanceForeignPickOK(scan acceptanceForeignScan, pid int) bool {
	_, ok := acceptanceForeignPick(scan.Windows, pid)
	return ok
}

func acceptanceForeignStillForeground(obs desktopObservation) (desktopObservation, error) {
	confirm := acceptanceForeignConfirmHook
	if confirm == nil {
		if testing.Testing() || acceptanceForeignOSConfirm == nil {
			return obs, nil
		}
		confirm = acceptanceForeignOSConfirm
	}
	live, ok := confirm()
	if !ok || live == 0 || live != obs.windowID {
		return desktopObservation{}, &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台窗口不是刚激活的那个，没有点击也没有按键。",
		}
	}
	if testing.Testing() || acceptanceForeignOSRect == nil {
		return obs, nil
	}
	left, top, right, bottom, rectOK := acceptanceForeignOSRect(live)
	if !rectOK {
		return obs, nil
	}
	obs.Left, obs.Top, obs.Right, obs.Bottom = left, top, right, bottom
	obs.HasBounds = right > left && bottom > top
	return obs, nil
}

// acceptanceForeignWaitOwned waits until the started process has a visible
// window of this executable and that window answers a bounded query.
// The wait stays inside acceptanceAttachWindow. A window that never
// answers is errAcceptanceHung. Wayland with no X11 window of this
// process is errAcceptanceWayland.
func acceptanceForeignWaitOwned(ctx context.Context, pid int, exe string) error {
	deadline := acceptanceNow().Add(acceptanceAttachWindow)
	sawWindow := false
	sawWayland := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		scan, err := acceptanceForeignScanWindows(ctx, pid)
		if scan.Wayland {
			sawWayland = true
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if _, blocked := acceptanceForeignStartReason(err); blocked {
				return err
			}
		}
		win, picked := acceptanceForeignPick(scan.Windows, pid)
		ready := err == nil && picked && acceptanceSameImage(win.Image, exe)
		if ready || errors.Is(err, errAcceptanceHung) {
			sawWindow = true
		}
		if ready && acceptanceForeignWindowAnswers(pid, win.ID) {
			return nil
		}
		if !acceptanceNow().Before(deadline) {
			return acceptanceForeignMissReason(sawWindow, sawWayland)
		}
		acceptanceWait(50 * time.Millisecond)
	}
}

func acceptanceForeignMissReason(sawWindow, wayland bool) error {
	if sawWindow {
		return errAcceptanceHung
	}
	if wayland {
		return errAcceptanceWayland
	}
	return errors.New("没有等到该进程的可见窗口")
}

func acceptanceForeignStartReason(err error) (string, bool) {
	switch {
	case errors.Is(err, errAcceptanceWayland):
		return errAcceptanceWayland.Error() + "。没有发送键鼠。", true
	case errors.Is(err, errAcceptanceNoDisplay):
		return errAcceptanceNoDisplay.Error() + "。没有发送键鼠。", true
	case errors.Is(err, errAcceptanceNoXdotool):
		return errAcceptanceNoXdotool.Error() + "。没有发送键鼠。", true
	case errors.Is(err, errAcceptanceNoAX):
		return errAcceptanceNoAX.Error() + "。没有发送键鼠。", true
	default:
		return "", false
	}
}

// acceptanceForeignPick chooses the window acceptance will own. Another
// process's window is ignored. An empty title does not disqualify a window.
func acceptanceForeignPick(windows []acceptanceForeignWindow, pid int) (acceptanceForeignWindow, bool) {
	var best acceptanceForeignWindow
	var bestRank acceptanceOwnedRank
	have := false
	for _, w := range windows {
		if pid > 0 && w.PID != pid {
			continue
		}
		if w.ID == 0 || w.Area <= 0 {
			continue
		}
		next := acceptanceOwnedRank{frame: w.Frame, area: w.Area}
		if !acceptancePreferOwnedWindow(have, bestRank, next) {
			continue
		}
		best = w
		bestRank = next
		have = true
	}
	return best, have
}

func (w acceptanceForeignWindow) observation(screenW, screenH int) desktopObservation {
	obs := desktopObservation{
		Image:     w.Image,
		Title:     w.Title,
		Class:     w.Class,
		HasBounds: w.Right > w.Left && w.Bottom > w.Top,
		Left:      w.Left,
		Top:       w.Top,
		Right:     w.Right,
		Bottom:    w.Bottom,
		processID: w.PID,
		windowID:  w.ID,
		Covers:    w.Covers,
	}
	if screenW > 0 && screenH > 0 && obs.HasBounds {
		width := obs.Right - obs.Left
		height := obs.Bottom - obs.Top
		obs.Covers = int64(width)*int64(height)*10 >= int64(screenW)*int64(screenH)*9
	}
	return obs
}

func acceptanceApplyForeignControls(obs desktopObservation, controls acceptanceForeignControls) desktopObservation {
	if len(controls.Labels) > 0 {
		obs.Labels = append([]string(nil), controls.Labels...)
	}
	obs.Focused = controls.Focused
	obs.FocusKind = controls.FocusKind
	if controls.Password {
		obs.PasswordEdit = true
	}
	return obs
}

func acceptanceForeignDisplay() error {
	if acceptanceForeignDisplayHook != nil {
		return acceptanceForeignDisplayHook()
	}
	if testing.Testing() {
		return nil
	}
	if acceptanceForeignOSDisplay != nil {
		return acceptanceForeignOSDisplay()
	}
	return errors.New("当前系统还没有窗口程序验收")
}

func acceptanceForeignLaunch(ctx context.Context, exe, dir string) (int, func(), error) {
	if acceptanceForeignLaunchHook != nil {
		return acceptanceForeignLaunchHook(ctx, exe, dir)
	}
	if testing.Testing() {
		return 0, nil, errors.New("refusing to launch a window under test")
	}
	if acceptanceForeignOSLaunch == nil {
		return 0, nil, errors.New("当前系统还没有窗口程序验收")
	}
	return acceptanceForeignOSLaunch(ctx, exe, dir)
}

func acceptanceForeignScanWindows(ctx context.Context, pid int) (acceptanceForeignScan, error) {
	if acceptanceForeignWindowsHook != nil {
		return acceptanceForeignWindowsHook(ctx, pid)
	}
	if testing.Testing() {
		return acceptanceForeignScan{}, nil
	}
	if acceptanceForeignOSWindows == nil {
		return acceptanceForeignScan{}, errors.New("没有可见窗口")
	}
	return acceptanceForeignOSWindows(ctx, pid)
}

func acceptanceForeignWindowAnswers(pid int, id uintptr) bool {
	if acceptanceForeignAnswersHook != nil {
		return acceptanceForeignAnswersHook(pid, id)
	}
	if id == 0 || testing.Testing() {
		return false
	}
	if acceptanceForeignOSAnswers == nil {
		return false
	}
	return acceptanceForeignOSAnswers(pid, id)
}

func acceptanceForeignReadForeground() (desktopObservation, bool) {
	if acceptanceForeignForegroundHook != nil {
		return acceptanceForeignForegroundHook()
	}
	if testing.Testing() {
		return desktopObservation{}, false
	}
	if acceptanceForeignOSForeground == nil {
		return desktopObservation{}, false
	}
	return acceptanceForeignOSForeground()
}

func acceptanceForeignReadControls(pid int, id uintptr) (acceptanceForeignControls, error) {
	if acceptanceForeignControlsHook != nil {
		return acceptanceForeignControlsHook(pid, id)
	}
	if testing.Testing() {
		return acceptanceForeignControls{}, nil
	}
	if acceptanceForeignOSControls == nil {
		return acceptanceForeignControls{}, nil
	}
	return acceptanceForeignOSControls(pid, id)
}

func acceptanceForeignSendKey(pid int, key string) error {
	if acceptanceForeignKeyHook != nil {
		return acceptanceForeignKeyHook(pid, key)
	}
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if acceptanceForeignOSKey == nil {
		return errors.New("refusing to send input")
	}
	return acceptanceForeignOSKey(pid, key)
}

func acceptanceForeignSendClick(pid, x, y int) error {
	if acceptanceForeignClickHook != nil {
		return acceptanceForeignClickHook(pid, x, y)
	}
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if acceptanceForeignOSClick == nil {
		return errors.New("refusing to send input")
	}
	return acceptanceForeignOSClick(pid, x, y)
}

func acceptanceSessionIsWayland(session string) bool {
	return strings.EqualFold(strings.TrimSpace(session), "wayland")
}

// acceptanceForeignWaylandSession reports a compositor that can hide a
// native window from X11. An explicit x11 session stays X11 when
// WAYLAND_DISPLAY is left over. An empty session with WAYLAND_DISPLAY set
// is Wayland even when DISPLAY is also set. The flag only explains a miss
// when search never sees that process.
func acceptanceForeignWaylandSession(session, _ string, waylandDisplay string) bool {
	session = strings.TrimSpace(session)
	if acceptanceSessionIsWayland(session) {
		return true
	}
	if strings.EqualFold(session, "x11") {
		return false
	}
	return strings.TrimSpace(waylandDisplay) != ""
}

// acceptanceLinuxExePath is the executable path from /proc/<pid>/exe.
// Linux appends " (deleted)" when the file was replaced after exec.
func acceptanceLinuxExePath(link string) string {
	link = strings.TrimSpace(link)
	const deleted = " (deleted)"
	if strings.HasSuffix(link, deleted) {
		return strings.TrimSpace(strings.TrimSuffix(link, deleted))
	}
	return link
}

// acceptanceX11SearchMiss classifies one xdotool search. A cancelled or
// already-expired parent is returned. A missing xdotool is returned. A
// child-only 400ms timeout is a miss the wait can retry. Empty output with
// a normal exit error means this process has no X11 window. Output plus
// any other error is returned.
func acceptanceX11SearchMiss(parent, child error, output string) error {
	if parent != nil {
		return parent
	}
	if child == nil {
		return nil
	}
	if errors.Is(child, errAcceptanceNoXdotool) || errors.Is(child, context.Canceled) {
		return child
	}
	if errors.Is(child, context.DeadlineExceeded) {
		return nil
	}
	if strings.TrimSpace(output) == "" {
		return nil
	}
	return child
}

// acceptanceX11PidReply checks one getwindowpid answer. A timed-out query
// is the same hung window the caption probe reports. A parse failure or a
// different process is an identity mismatch. A matching pid is nil.
func acceptanceX11PidReply(pid int, text string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errAcceptanceHung) {
		return errAcceptanceHung
	}
	if err != nil {
		return err
	}
	got, conv := strconv.Atoi(strings.TrimSpace(text))
	if conv != nil || got != pid {
		return errors.New("window pid mismatch")
	}
	return nil
}

// acceptanceForeignSizableCount counts windows large enough to take a scan
// slot. A smaller window must not fill the 16 slots ahead of one.
func acceptanceForeignSizableCount(windows []acceptanceForeignWindow) int {
	n := 0
	for _, w := range windows {
		if w.ID != 0 && w.Area >= acceptanceForegroundMinArea {
			n++
		}
	}
	return n
}

func acceptanceForeignWindowRank(w acceptanceForeignWindow) acceptanceOwnedRank {
	return acceptanceOwnedRank{frame: w.Frame, area: w.Area}
}

// acceptanceForeignWorstWindow is the stored window the ranker would give
// up. Equal area does not count as preferred, so the earlier of a tie is
// the one a strictly better window replaces.
func acceptanceForeignWorstWindow(windows []acceptanceForeignWindow) int {
	worst := 0
	for i := 1; i < len(windows); i++ {
		if acceptancePreferOwnedWindow(true, acceptanceForeignWindowRank(windows[i]), acceptanceForeignWindowRank(windows[worst])) {
			worst = i
		}
	}
	return worst
}

func acceptanceForeignReplaceIfPreferred(windows []acceptanceForeignWindow, next acceptanceForeignWindow) []acceptanceForeignWindow {
	if len(windows) == 0 {
		return append(windows, next)
	}
	worst := acceptanceForeignWorstWindow(windows)
	if !acceptancePreferOwnedWindow(true, acceptanceForeignWindowRank(windows[worst]), acceptanceForeignWindowRank(next)) {
		return windows
	}
	replaced := append([]acceptanceForeignWindow(nil), windows...)
	replaced[worst] = next
	return replaced
}

// acceptanceForeignRememberWindow keeps the windows the ranker is allowed
// to see. Up to 16 windows of at least 32×32 are kept. A later window the
// ranker prefers replaces the least preferred one, so the first 16 found
// are not frozen. Smaller windows are kept only while none of that size
// has been found, with the same replacement, and they are dropped when the
// first larger window arrives.
func acceptanceForeignRememberWindow(windows []acceptanceForeignWindow, next acceptanceForeignWindow) []acceptanceForeignWindow {
	if next.ID == 0 || next.Area <= 0 {
		return windows
	}
	if next.Area < acceptanceForegroundMinArea {
		if acceptanceForeignSizableCount(windows) > 0 {
			return windows
		}
		if len(windows) >= 16 {
			return acceptanceForeignReplaceIfPreferred(windows, next)
		}
		return append(windows, next)
	}
	if acceptanceForeignSizableCount(windows) == 0 {
		windows = windows[:0]
	}
	if len(windows) >= 16 {
		return acceptanceForeignReplaceIfPreferred(windows, next)
	}
	return append(windows, next)
}

// acceptanceForeignTypeProbeOrder lists kept windows whose type can change
// which window is owned. The largest window is first. A smaller window is
// listed only when a frame of its size would beat that largest window if
// the largest were a shadow. One window, or a set where nothing is large
// enough to take the lead from the biggest, needs no type query: missing
// types are already normal frames, and the largest frame wins.
func acceptanceForeignTypeProbeOrder(windows []acceptanceForeignWindow) []int {
	largest := -1
	for i, w := range windows {
		if w.ID == 0 || w.Area < acceptanceForegroundMinArea {
			continue
		}
		if largest < 0 || w.Area > windows[largest].Area {
			largest = i
		}
	}
	if largest < 0 {
		return nil
	}
	biggest := windows[largest].Area
	var rest []int
	for i, w := range windows {
		if i == largest || w.ID == 0 || w.Area < acceptanceForegroundMinArea {
			continue
		}
		if acceptanceFrameBeatsShadow(w.Area, biggest) {
			rest = append(rest, i)
		}
	}
	if len(rest) == 0 {
		return nil
	}
	sort.SliceStable(rest, func(a, b int) bool {
		return windows[rest[a]].Area > windows[rest[b]].Area
	})
	return append([]int{largest}, rest...)
}

// acceptanceForeignTypeProbeStop reports that another type query cannot
// change the owned window. known is true once that window's type was read.
// A missing type stays a frame. The largest confirmed frame ends the probe.
// While the largest is a shadow, an unread challenger can still be the frame
// that should win. A frame of the same area as one already found also has to
// be read: an unread window stays a frame, and the earlier one keeps the slot.
func acceptanceForeignTypeProbeStop(windows []acceptanceForeignWindow, order []int, known []bool) bool {
	if len(order) == 0 {
		return true
	}
	largest := order[0]
	if largest < 0 || largest >= len(windows) || largest >= len(known) || !known[largest] {
		return false
	}
	if windows[largest].Frame {
		return true
	}
	beating := 0
	seenBeat := false
	for _, idx := range order[1:] {
		if idx < 0 || idx >= len(windows) || idx >= len(known) {
			continue
		}
		if !known[idx] {
			if seenBeat && windows[idx].Area < beating {
				continue
			}
			return false
		}
		if windows[idx].Frame && acceptanceFrameBeatsShadow(windows[idx].Area, windows[largest].Area) {
			if !seenBeat || windows[idx].Area > beating {
				beating = windows[idx].Area
				seenBeat = true
			}
		}
	}
	return true
}

// acceptanceForeignApplyProbedType records one type read and reports whether
// the probe is settled. frame is the value from a successful read. A failed
// read passes true, the same as a missing type.
func acceptanceForeignApplyProbedType(windows []acceptanceForeignWindow, order []int, known []bool, idx int, frame bool) bool {
	if idx < 0 || idx >= len(windows) || idx >= len(known) {
		return false
	}
	windows[idx].Frame = frame
	known[idx] = true
	return acceptanceForeignTypeProbeStop(windows, order, known)
}

// acceptanceForeignClearUnsettledTypes puts every window back to a frame.
// The caller uses it when the probe stopped before it settled, so a shadow
// already read cannot hand the lead to a window whose type was never read.
func acceptanceForeignClearUnsettledTypes(windows []acceptanceForeignWindow) {
	for i := range windows {
		windows[i].Frame = true
	}
}

func acceptanceForeignControlCooling(failedAt, now time.Time) bool {
	if failedAt.IsZero() {
		return false
	}
	return now.Before(failedAt.Add(acceptanceForeignControlCooldown))
}

var (
	acceptanceControlMu       sync.Mutex
	acceptanceControlFailedAt time.Time
)

func acceptanceForeignControlSkip(now time.Time) bool {
	acceptanceControlMu.Lock()
	defer acceptanceControlMu.Unlock()
	return acceptanceForeignControlCooling(acceptanceControlFailedAt, now)
}

func acceptanceForeignNoteControlTimeout(now time.Time) {
	acceptanceControlMu.Lock()
	acceptanceControlFailedAt = now
	acceptanceControlMu.Unlock()
}

func acceptanceForeignNoteControlAnswer() {
	acceptanceControlMu.Lock()
	acceptanceControlFailedAt = time.Time{}
	acceptanceControlMu.Unlock()
}

// acceptanceForeignScanBudgetOpen reports whether another window query may
// start. started is wall time. A zero start is the foreground read, which
// bounds each query on its own. One query already in flight may finish.
func acceptanceForeignScanBudgetOpen(started, now time.Time) bool {
	if started.IsZero() {
		return true
	}
	return now.Before(started.Add(acceptanceAttachWindow))
}

// acceptancePollForeground waits until read reports want. The operating
// system activate functions call it after a successful raise. The portable
// claim path does not: a test that supplies the foreground directly still
// compares that read with the window just chosen.
func acceptancePollForeground(want uintptr, read func(limit time.Duration) (uintptr, bool)) error {
	if want == 0 || read == nil {
		return errors.New("window did not become foreground")
	}
	deadline := acceptanceNow().Add(acceptanceForeignFocusWait)
	for {
		remain := deadline.Sub(acceptanceNow())
		if remain <= 0 {
			return errors.New("window did not become foreground")
		}
		slice := remain
		if slice > acceptanceForeignFocusSlice {
			slice = acceptanceForeignFocusSlice
		}
		id, ok := read(slice)
		if ok && id == want {
			return nil
		}
		if !acceptanceNow().Before(deadline) {
			return errors.New("window did not become foreground")
		}
		acceptanceWait(20 * time.Millisecond)
	}
}

// acceptanceForeignUnresponsiveFault classifies a foreground read that did
// not answer. A different process or a different window is an identity
// failure. Hung is only the owned window, or a read that named neither.
func acceptanceForeignUnresponsiveFault(obs desktopObservation, pid int, claimed uintptr) *acceptanceDesktopDriveFault {
	if !obs.unresponsive {
		return nil
	}
	if obs.processID > 0 && obs.processID != pid {
		return &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台映像路径与刚构建的程序不一致，没有点击也没有按键。",
		}
	}
	if obs.windowID != 0 && obs.windowID != claimed {
		return &acceptanceDesktopDriveFault{
			detail: "image_mismatch",
			reason: "前台窗口不是刚激活的那个，没有点击也没有按键。",
		}
	}
	return &acceptanceDesktopDriveFault{
		detail: "observe_failed",
		reason: "观察窗口失败：窗口没有响应。没有发送键鼠。",
	}
}

// acceptanceForeignSecureFault is the handoff used when secure input
// appears after the authorizing read and before the key is posted.
func acceptanceForeignSecureFault() error {
	return &acceptanceDesktopDriveFault{
		detail: "handoff_refused",
		reason: "秘密、支付或系统安全界面已拒绝。没有点击，没有按键，也没有等待确认。",
	}
}

// linuxATSPIScript reads control names for one process. A password control
// sets a flag and its accessible name is not copied. The walk continues
// after 24 labels so a later password is still seen. Import failure exits
// 2, which the caller treats as "no accessibility tree". A timeout is also
// an empty tree: AT-SPI is not the input pump.
const linuxATSPIScript = `
import json, os, sys
try:
    import pyatspi
except Exception:
    sys.exit(2)
pid = int(os.environ.get("MACLAW_ACCEPT_PID", "0"))
try:
    desktop = pyatspi.Registry.getDesktop(0)
except Exception:
    sys.exit(2)
labels = []
password = False
focused = ""
role = ""
def walk(node, depth):
    global password, focused, role
    if depth > 5:
        return
    try:
        name = node.name or ""
        rname = node.getRoleName() or ""
    except Exception:
        return
    secret = rname == "password text"
    if secret:
        password = True
    elif name and len(labels) < 24:
        labels.append(name)
    try:
        st = node.getState()
        if st.contains(pyatspi.STATE_FOCUSED):
            role = rname
            if not secret:
                focused = name
    except Exception:
        pass
    try:
        count = node.childCount
    except Exception:
        return
    if count > 40:
        count = 40
    for i in range(count):
        try:
            child = node.getChildAtIndex(i)
        except Exception:
            continue
        walk(child, depth + 1)
try:
    apps = desktop.childCount
except Exception:
    apps = 0
for i in range(apps):
    try:
        app = desktop.getChildAtIndex(i)
        if app.get_process_id() != pid:
            continue
    except Exception:
        continue
    walk(app, 0)
sys.stdout.write(json.dumps({"labels": labels, "password": password, "focused": focused, "role": role}))
`

// acceptanceDarwinFrontChoice picks the foreground from a front-to-back
// on-screen list. The first window of at least 32×32 is the foreground, on
// any layer: activation raises that window and the poll has to see it. A
// smaller window is used only when every window is that small. A layer-0
// window wins among those, otherwise the first small window does.
func acceptanceDarwinFrontChoice(windows []acceptanceForeignWindow) (acceptanceForeignWindow, bool) {
	var tiny acceptanceForeignWindow
	haveTiny := false
	var tinyFrame acceptanceForeignWindow
	haveTinyFrame := false
	for _, w := range windows {
		if w.ID == 0 || w.Area <= 0 {
			continue
		}
		if w.Area < acceptanceForegroundMinArea {
			if !haveTiny {
				tiny = w
				haveTiny = true
			}
			if w.Frame && !haveTinyFrame {
				tinyFrame = w
				haveTinyFrame = true
			}
			continue
		}
		return w, true
	}
	if haveTinyFrame {
		return tinyFrame, true
	}
	if haveTiny {
		return tiny, true
	}
	return acceptanceForeignWindow{}, false
}

// acceptanceX11DisplayBlock decides whether an X11 acceptance can start.
// Wayland without a display is refused here. Wayland with a display still
// starts; the wait refuses it when the process has no X11 window.
func acceptanceX11DisplayBlock(haveXdotool, haveDisplay bool, session string) error {
	if !haveXdotool {
		return errAcceptanceNoXdotool
	}
	if !haveDisplay {
		if acceptanceSessionIsWayland(session) {
			return errAcceptanceWayland
		}
		return errAcceptanceNoDisplay
	}
	return nil
}

// acceptanceX11SearchArgs asks xdotool for the visible windows of one
// process. The title is not part of the query.
func acceptanceX11SearchArgs(pid int) []string {
	return []string{"search", "--onlyvisible", "--pid", strconv.Itoa(pid)}
}

// acceptanceX11SearchGeometryArgs is one xdotool process that prints a
// rectangle for every visible window of pid. Stock search consumes the next
// positional as its pattern, so a bare "getwindowgeometry" would be the
// pattern and would never run. --all --name .* keeps the pid filter: .*
// matches an empty title, and --all stops the name from adding other
// processes. %@ asks for every window on the resulting stack. The default
// %1 would describe only the first hit.
func acceptanceX11SearchGeometryArgs(pid int) []string {
	base := acceptanceX11SearchArgs(pid)
	out := make([]string, 0, len(base)+6)
	out = append(out, base[0], "--all")
	out = append(out, base[1:]...)
	out = append(out, "--name", ".*", "getwindowgeometry", "--shell", "%@")
	return out
}

// acceptanceX11GeometryWindow is one complete rectangle from a chained
// getwindowgeometry --shell transcript. A block that ends before WIDTH and
// HEIGHT is not a window.
type acceptanceX11GeometryWindow struct {
	ID         uintptr
	X, Y, W, H int
}

// acceptanceParseX11GeometryList reads every complete window block. The
// next WINDOW line closes the previous block. A truncated trailing block
// is dropped and the earlier windows stay.
func acceptanceParseX11GeometryList(text string) []acceptanceX11GeometryWindow {
	var out []acceptanceX11GeometryWindow
	var cur acceptanceX11GeometryWindow
	have := false
	gotW := false
	gotH := false
	flush := func() {
		if have && cur.ID != 0 && gotW && gotH && cur.W > 0 && cur.H > 0 {
			out = append(out, cur)
		}
		cur = acceptanceX11GeometryWindow{}
		have = false
		gotW = false
		gotH = false
	}
	for _, line := range strings.Split(text, "\n") {
		key, val, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		raw := strings.TrimSpace(val)
		if key == "WINDOW" {
			flush()
			id64, err := strconv.ParseUint(raw, 10, 64)
			if err != nil || id64 == 0 {
				continue
			}
			cur.ID = uintptr(id64)
			have = true
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || !have {
			continue
		}
		switch key {
		case "X":
			cur.X = n
		case "Y":
			cur.Y = n
		case "WIDTH":
			cur.W = n
			gotW = true
		case "HEIGHT":
			cur.H = n
			gotH = true
		}
	}
	flush()
	return out
}

// acceptanceForeignPixelArea is width times height, clamped so a broken
// rectangle cannot overflow into a tiny or negative area and lose the rank.
// The product is refused before the multiplication, because a wrapped
// negative value is not greater than the maximum.
func acceptanceForeignPixelArea(w, h int) int {
	if w <= 0 || h <= 0 {
		return 0
	}
	max := int64(^uint(0) >> 1)
	ww := int64(w)
	hh := int64(h)
	if ww > max/hh {
		return int(max)
	}
	return int(ww * hh)
}

// acceptanceForeignCorner is origin plus extent. A sum that does not fit in
// an int, or that does not move past the origin, is not a usable edge.
func acceptanceForeignCorner(origin, extent int) (int, bool) {
	if extent <= 0 {
		return origin, false
	}
	sum := int64(origin) + int64(extent)
	max := int64(^uint(0) >> 1)
	min := -max - 1
	if sum < min || sum > max || sum <= int64(origin) {
		return origin, false
	}
	return int(sum), true
}

// acceptanceX11ActivateArgs raises one window id. It does not search by name.
func acceptanceX11ActivateArgs(id uintptr) []string {
	return []string{"windowactivate", "--sync", strconv.FormatUint(uint64(id), 10)}
}

// acceptanceX11KeyArgs is an XTEST key for the focused window. It is not
// an XSendEvent aimed at a window id, and it is not a ydotool command.
func acceptanceX11KeyArgs(key string) ([]string, error) {
	name, err := acceptanceX11KeyName(key)
	if err != nil {
		return nil, err
	}
	return []string{"key", "--clearmodifiers", name}, nil
}

func acceptanceX11KeyName(key string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "left":
		return "Left", nil
	case "right":
		return "Right", nil
	case "up":
		return "Up", nil
	case "down":
		return "Down", nil
	case "space":
		return "space", nil
	case "enter":
		return "Return", nil
	case "z", "x", "c":
		return strings.ToLower(strings.TrimSpace(key)), nil
	default:
		return "", errors.New("unknown key")
	}
}

// acceptanceX11ClickArgs moves and clicks in one xdotool invocation, after
// the foreground check has already succeeded.
func acceptanceX11ClickArgs(x, y int) []string {
	return []string{"mousemove", "--sync", strconv.Itoa(x), strconv.Itoa(y), "click", "1"}
}

func acceptanceParseX11Geometry(text string) (x, y, w, h int, ok bool) {
	gotW := false
	gotH := false
	for _, line := range strings.Split(text, "\n") {
		key, val, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "X":
			x = n
		case "Y":
			y = n
		case "WIDTH":
			w = n
			gotW = true
		case "HEIGHT":
			h = n
			gotH = true
		}
	}
	if !gotW || !gotH || w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	return x, y, w, h, true
}

// acceptanceX11Frame reports whether a _NET_WM_WINDOW_TYPE value can take
// focus the way a normal or dialog window can. An unspecified type can.
func acceptanceX11Frame(windowType string) bool {
	kind := strings.ToUpper(windowType)
	if strings.TrimSpace(kind) == "" {
		return true
	}
	for _, shadow := range []string{
		"DESKTOP", "DOCK", "UTILITY", "TOOLTIP", "MENU", "SPLASH",
		"DROPDOWN", "POPUP", "NOTIFICATION", "COMBO", "DND",
	} {
		if strings.Contains(kind, shadow) {
			return false
		}
	}
	return true
}

func acceptanceX11Class(prop string) string {
	var parts []string
	rest := prop
	for {
		i := strings.Index(rest, `"`)
		if i < 0 {
			break
		}
		rest = rest[i+1:]
		j := strings.Index(rest, `"`)
		if j < 0 {
			break
		}
		parts = append(parts, rest[:j])
		rest = rest[j+1:]
	}
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

// acceptanceDarwinKeyCode is the ANSI virtual key posted to one process
// with CGEventPostToPid. The set is the acceptance key list.
func acceptanceDarwinKeyCode(key string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "left":
		return 123, true
	case "right":
		return 124, true
	case "down":
		return 125, true
	case "up":
		return 126, true
	case "space":
		return 49, true
	case "enter":
		return 36, true
	case "z":
		return 6, true
	case "x":
		return 7, true
	case "c":
		return 8, true
	default:
		return 0, false
	}
}
