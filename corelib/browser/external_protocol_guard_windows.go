//go:build windows

package browser

import (
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows counterpart of the Linux external-protocol watchdog in
// desktopd/image/desktop_supervisor.py.
//
// Chromium asks before it hands an external scheme to the OS. On Windows it
// draws that question as an owned top-level window of the browser window:
// class Chrome_WidgetWin_1, no caption, a short strip along the bottom-left
// edge of the browser window. It is not a modal dialog and it does not
// block a CDP-driven page, but it stays on the page until it is answered,
// and a managed browser has nobody to answer it.
//
// The prompt carries no Win32 text — WM_GETTEXT on it returns an empty
// string, and only UI Automation can read the URL it shows — so it is
// identified by its owner, its class, and where it sits. Closing it is a
// WM_CLOSE to that window: it needs no focus and takes none.
//
// The guard only looks at the browsers this process started. It never
// touches a person's own Chrome.

const (
	// externalGuardPoll is the pause between checks. The prompt waits for
	// an answer, so a slow check costs nothing.
	externalGuardPoll = 750 * time.Millisecond
	// externalGuardPIDCacheAge is how long a process list stays usable.
	// The guard only needs to know which windows the managed browser owns.
	externalGuardPIDCacheAge = 2 * time.Second
	// externalGuardMaxHeight is the height of the prompt strip. Chromium
	// draws it as a single line, however long the URL is; on a scaled
	// display the line is taller, so the limit leaves room for that.
	externalGuardMaxHeight = 96
	// externalGuardWidthSlack is how much wider than the browser window
	// the prompt may be. A long deep link makes the strip span the
	// window; it never grows past it.
	externalGuardWidthSlack = 64
	// externalGuardDismissTTL keeps a window that ignored the close from
	// being closed again on every poll.
	externalGuardDismissTTL = 5 * time.Second
	// externalGuardMissingAfter drops a profile whose browser has been
	// gone this long.
	externalGuardMissingAfter = 30 * time.Second
)

// The prompt sits in the bottom-left corner of the browser window. These
// are how far it may sit from that corner, measured on Chrome 158
// (2026-12-08): a parked browser at [-1400,0,-120,800] carried the prompt
// at [-1401,778,-1074,801], an on-screen window at [120,120,1400,920]
// carried it at [126,892,523,915].
const (
	externalPromptLeftBehind   = 32
	externalPromptLeftAhead    = 64
	externalPromptBottomBehind = 64
	externalPromptBottomAhead  = 32
)

const (
	guardGWOwner      = 4
	guardWMClose      = 0x0010
	guardChromeWidget = "Chrome_WidgetWin_1"
)

var (
	user32Guard                  = windows.NewLazySystemDLL("user32.dll")
	procEnumWindowsGuard         = user32Guard.NewProc("EnumWindows")
	procGetWindowThreadProcGuard = user32Guard.NewProc("GetWindowThreadProcessId")
	procGetClassNameGuard        = user32Guard.NewProc("GetClassNameW")
	procIsWindowVisibleGuard     = user32Guard.NewProc("IsWindowVisible")
	procGetWindowTextGuard       = user32Guard.NewProc("GetWindowTextW")
	procGetWindowRectGuard       = user32Guard.NewProc("GetWindowRect")
	procGetWindowOwnerGuard      = user32Guard.NewProc("GetWindow")
	procPostMessageGuard         = user32Guard.NewProc("PostMessageW")
)

// guardRect is a window rectangle in screen pixels.
type guardRect struct {
	left, top, right, bottom int32
}

func (r guardRect) width() int32  { return r.right - r.left }
func (r guardRect) height() int32 { return r.bottom - r.top }

// guardWindow is one top-level window of the desktop. The class and the
// caption are only ever needed as answers, so the callback decides them
// instead of building strings: the guard reads the whole desktop on every
// tick and a busy desktop carries hundreds of windows.
type guardWindow struct {
	hwnd         uintptr
	pid          uint32
	owner        uintptr
	visible      bool
	chromeWidget bool
	hasCaption   bool
	rect         guardRect
}

var (
	guardEnumOnce  sync.Once
	guardEnumCB    uintptr
	guardEnumMu    sync.Mutex
	guardEnumOut   []guardWindow
	guardEnumClass [64]uint16
	guardEnumTitle [256]uint16
)

// guardWindows lists every top-level window on the desktop.
func guardWindows() []guardWindow {
	guardEnumOnce.Do(func() {
		guardEnumCB = windows.NewCallback(enumGuardWindow)
	})
	guardEnumMu.Lock()
	defer guardEnumMu.Unlock()
	guardEnumOut = guardEnumOut[:0]
	procEnumWindowsGuard.Call(guardEnumCB, 0)
	out := make([]guardWindow, len(guardEnumOut))
	copy(out, guardEnumOut)
	return out
}

func enumGuardWindow(hwnd uintptr, _ uintptr) uintptr {
	var pid uint32
	procGetWindowThreadProcGuard.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	w := guardWindow{hwnd: hwnd, pid: pid}
	if vis, _, _ := procIsWindowVisibleGuard.Call(hwnd); vis != 0 {
		w.visible = true
	}
	if owner, _, _ := procGetWindowOwnerGuard.Call(hwnd, guardGWOwner); owner != 0 {
		w.owner = owner
	}
	if n, _, _ := procGetClassNameGuard.Call(hwnd, uintptr(unsafe.Pointer(&guardEnumClass[0])), uintptr(len(guardEnumClass))); n > 0 {
		w.chromeWidget = utf16Equals(guardEnumClass[:n], guardChromeWidget)
	}
	if n, _, _ := procGetWindowTextGuard.Call(hwnd, uintptr(unsafe.Pointer(&guardEnumTitle[0])), uintptr(len(guardEnumTitle))); n > 0 {
		w.hasCaption = true
	}
	var r guardRect
	if ok, _, _ := procGetWindowRectGuard.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
		w.rect = r
	}
	guardEnumOut = append(guardEnumOut, w)
	return 1
}

// utf16Equals compares a UTF-16 buffer with an ASCII string. It does not
// allocate, and the desktop scan runs on every tick.
func utf16Equals(buf []uint16, s string) bool {
	if len(buf) != len(s) {
		return false
	}
	for i, c := range buf {
		if c != uint16(s[i]) {
			return false
		}
	}
	return true
}

// externalPromptMatches reports whether an owned window is the browser's
// external-protocol prompt.
//
// The prompt has no caption, sits in the bottom-left corner of the browser
// window it belongs to, and is one line high. The omnibox dropdown is
// anchored under the toolbar instead, a page that opened a popup carries
// that popup's title, and a Chrome bubble that is not this prompt has
// another shape; none of them pass this test.
func externalPromptMatches(prompt, owner guardRect) bool {
	width := prompt.width()
	height := prompt.height()
	if width <= 0 || height <= 0 {
		return false
	}
	if height > externalGuardMaxHeight {
		return false
	}
	if ownerHeight := owner.height(); ownerHeight > 0 && height*2 > ownerHeight {
		return false
	}
	if ownerWidth := owner.width(); ownerWidth > 0 && width > ownerWidth+externalGuardWidthSlack {
		return false
	}
	if prompt.left < owner.left-externalPromptLeftBehind || prompt.left > owner.left+externalPromptLeftAhead {
		return false
	}
	if prompt.bottom < owner.bottom-externalPromptBottomBehind || prompt.bottom > owner.bottom+externalPromptBottomAhead {
		return false
	}
	if prompt.top < owner.top {
		return false
	}
	return true
}

type externalGuardProfile struct {
	path     string
	lastSeen time.Time
}

var (
	externalGuardMu        sync.Mutex
	externalGuardProfiles  = map[string]externalGuardProfile{}
	externalGuardDismissed = map[uintptr]time.Time{}
)

func init() {
	go externalProtocolGuardLoop()
}

// externalProtocolGuardLoop watches the managed browsers this process
// started and cancels their external-protocol prompt.
func externalProtocolGuardLoop() {
	ticker := time.NewTicker(externalGuardPoll)
	defer ticker.Stop()
	for range ticker.C {
		externalProtocolGuardTick()
	}
}

func externalProtocolGuardTick() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[browser] external protocol guard recovered: %v", r)
		}
	}()
	profiles := externalGuardWatchedProfiles()
	if len(profiles) == 0 {
		return
	}
	// One desktop scan serves every profile.
	windows := guardWindows()
	if len(windows) == 0 {
		return
	}
	for _, profile := range profiles {
		externalProtocolGuardProfile(profile, windows)
	}
}

// externalGuardWatchedProfiles is the profiles the guard watches: every
// browser this process started, plus the ones a caller registered directly.
func externalGuardWatchedProfiles() []string {
	managedBrowserMu.Lock()
	managed := make([]string, 0, len(managedBrowserProcs))
	for key := range managedBrowserProcs {
		managed = append(managed, key)
	}
	managedBrowserMu.Unlock()

	externalGuardMu.Lock()
	defer externalGuardMu.Unlock()
	for _, key := range managed {
		if _, ok := externalGuardProfiles[key]; !ok {
			externalGuardProfiles[key] = externalGuardProfile{path: key, lastSeen: time.Now()}
		}
	}
	out := make([]string, 0, len(externalGuardProfiles))
	for key := range externalGuardProfiles {
		out = append(out, key)
	}
	return out
}

// externalGuardWatch registers a profile for the guard.
func externalGuardWatch(profile string) {
	profile = managedBrowserKey(strings.TrimSpace(profile))
	if profile == "" {
		return
	}
	externalGuardMu.Lock()
	externalGuardProfiles[profile] = externalGuardProfile{path: profile, lastSeen: time.Now()}
	externalGuardMu.Unlock()
}

func externalProtocolGuardProfile(profile string, windows []guardWindow) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return
	}
	pids, _ := cachedProfileProcessIDs(profile, externalGuardPIDCacheAge)
	if len(pids) == 0 {
		externalGuardNoteMissing(profile)
		return
	}
	externalGuardNoteSeen(profile)

	// The browser window the prompt belongs to: a visible Chrome window of
	// this profile that owns nothing itself.
	type ownedWindow struct {
		hwnd uintptr
		rect guardRect
	}
	owners := make([]ownedWindow, 0, 4)
	for _, w := range windows {
		if _, ok := pids[w.pid]; !ok {
			continue
		}
		if !w.chromeWidget || !w.visible || w.owner != 0 {
			continue
		}
		owners = append(owners, ownedWindow{hwnd: w.hwnd, rect: w.rect})
	}
	if len(owners) == 0 {
		return
	}
	for _, w := range windows {
		if !w.chromeWidget || !w.visible || w.hasCaption {
			continue
		}
		var ownerRect guardRect
		owned := false
		for _, o := range owners {
			if o.hwnd == w.owner {
				ownerRect = o.rect
				owned = true
				break
			}
		}
		if !owned {
			continue
		}
		if !externalPromptMatches(w.rect, ownerRect) {
			continue
		}
		if !externalGuardClaim(w.hwnd) {
			continue
		}
		procPostMessageGuard.Call(w.hwnd, guardWMClose, 0, 0)
		log.Printf("[browser] cancelled the external protocol prompt of the managed browser (%s) rect=%v",
			filepath.Base(profile), w.rect)
	}
}

// externalGuardClaim reports whether this window may be closed now. A window
// that ignored the close is not closed again until the cooldown is over.
func externalGuardClaim(hwnd uintptr) bool {
	externalGuardMu.Lock()
	defer externalGuardMu.Unlock()
	now := time.Now()
	if last, ok := externalGuardDismissed[hwnd]; ok && now.Sub(last) < externalGuardDismissTTL {
		return false
	}
	externalGuardDismissed[hwnd] = now
	for h, at := range externalGuardDismissed {
		if now.Sub(at) > externalGuardDismissTTL {
			delete(externalGuardDismissed, h)
		}
	}
	return true
}

func externalGuardNoteSeen(profile string) {
	externalGuardMu.Lock()
	externalGuardProfiles[profile] = externalGuardProfile{path: profile, lastSeen: time.Now()}
	externalGuardMu.Unlock()
}

func externalGuardNoteMissing(profile string) {
	externalGuardMu.Lock()
	defer externalGuardMu.Unlock()
	entry, ok := externalGuardProfiles[profile]
	if !ok {
		return
	}
	if time.Since(entry.lastSeen) < externalGuardMissingAfter {
		return
	}
	delete(externalGuardProfiles, profile)
}
