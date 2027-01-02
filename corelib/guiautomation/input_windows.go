//go:build windows

package guiautomation

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// windowsInputSimulator drives mouse/keyboard via user32 (no PowerShell per action).
type windowsInputSimulator struct{}

func NewInputSimulator() InputSimulator { return &windowsInputSimulator{} }

var (
	user32                         = syscall.NewLazyDLL("user32.dll")
	procSetCursorPos               = user32.NewProc("SetCursorPos")
	procGetSystemMetrics           = user32.NewProc("GetSystemMetrics")
	procGetCursorPos               = user32.NewProc("GetCursorPos")
	procSendInput                  = user32.NewProc("SendInput")
	procOpenClipboard              = user32.NewProc("OpenClipboard")
	procCloseClipboard             = user32.NewProc("CloseClipboard")
	procEmptyClipboard             = user32.NewProc("EmptyClipboard")
	procSetClipboardData           = user32.NewProc("SetClipboardData")
	procGetClipboardData           = user32.NewProc("GetClipboardData")
	procGetClipboardOwner          = user32.NewProc("GetClipboardOwner")
	procRegisterClipboardFormatW   = user32.NewProc("RegisterClipboardFormatW")
	procCountClipboardFormats      = user32.NewProc("CountClipboardFormats")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterClassExW           = user32.NewProc("RegisterClassExW")
	procCreateWindowExW            = user32.NewProc("CreateWindowExW")
	procDestroyWindow              = user32.NewProc("DestroyWindow")
	procDefWindowProcW             = user32.NewProc("DefWindowProcW")
	procGetMessageW                = user32.NewProc("GetMessageW")
	procTranslateMessage           = user32.NewProc("TranslateMessage")
	procDispatchMessageW           = user32.NewProc("DispatchMessageW")
	procPostMessageW               = user32.NewProc("PostMessageW")
	procSetTimer                   = user32.NewProc("SetTimer")
	procKillTimer                  = user32.NewProc("KillTimer")
	procSendMessageTimeoutW        = user32.NewProc("SendMessageTimeoutW")
	procWindowFromPoint            = user32.NewProc("WindowFromPoint")
	procGetForegroundWindow        = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId   = user32.NewProc("GetWindowThreadProcessId")
	kernel32Clip                   = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW           = kernel32Clip.NewProc("GetModuleHandleW")
	procOpenProcess                = kernel32Clip.NewProc("OpenProcess")
	procCloseHandle                = kernel32Clip.NewProc("CloseHandle")
	advapi32Input                  = syscall.NewLazyDLL("advapi32.dll")
	procOpenProcessToken           = advapi32Input.NewProc("OpenProcessToken")
	procGetTokenInformation        = advapi32Input.NewProc("GetTokenInformation")
	procGlobalAlloc                = kernel32Clip.NewProc("GlobalAlloc")
	procGlobalLock                 = kernel32Clip.NewProc("GlobalLock")
	procGlobalUnlock               = kernel32Clip.NewProc("GlobalUnlock")
	procGlobalFree                 = kernel32Clip.NewProc("GlobalFree")
)

const (
	mouseEventMove        = 0x0001
	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDown   = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventWheel       = 0x0800
	mouseEventHWheel      = 0x01000
	mouseEventVirtualDesk = 0x4000
	mouseEventAbsolute    = 0x8000
	inputMouse           = 0
	inputKeyboard        = 1
	keyeventfExtendedKey = 0x0001
	keyeventfKeyUp       = 0x0002
	keyeventfUnicode     = 0x0004
	keyeventfScancode    = 0x0008
	smCXScreen           = 0
	smCYScreen           = 1
	smXVirtualScreen     = 76
	smYVirtualScreen     = 77
	smCXVirtualScreen    = 78
	smCYVirtualScreen    = 79
	cfUnicodeText        = 13
	gmemMoveable         = 0x0002
	hwndMessage          = ^uintptr(2) // (HWND)-3
	wmNull               = 0x0000
	wmTimer              = 0x0113
	wmRenderFormat       = 0x0305
	wmRenderAllFormats   = 0x0306
	wmDestroyClipboard   = 0x0307
	wmAppClipDone        = 0x8001
	smtoAbortIfHung      = 0x0002
)

// winInput matches the Windows INPUT structure (amd64 size 40).
// Layout: DWORD type + 4-byte pad + 32-byte union (KEYBDINPUT padded).
type winInput struct {
	Type uint32
	_    uint32
	Ki   winKeybdInput
}

type winKeybdInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
	// Pad KEYBDINPUT (20/24) up to MOUSEINPUT union size (32 on amd64).
	_ [8]byte
}

// winMouseInput is MOUSEINPUT. Go inserts 4 bytes before ExtraInfo so the
// struct is 32 bytes, matching the INPUT union on amd64.
type winMouseInput struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type winInputMouse struct {
	Type uint32
	_    uint32
	Mi   winMouseInput
}

func systemMetric(idx uintptr) int {
	r, _, _ := procGetSystemMetrics.Call(idx)
	return int(int32(r))
}

func clampXY(x, y int) (int, int) {
	vx := systemMetric(smXVirtualScreen)
	vy := systemMetric(smYVirtualScreen)
	vw := systemMetric(smCXVirtualScreen)
	vh := systemMetric(smCYVirtualScreen)
	if vw <= 0 || vh <= 0 {
		vx, vy = 0, 0
		vw = systemMetric(smCXScreen)
		vh = systemMetric(smCYScreen)
	}
	return clampToVirtual(x, y, vx, vy, vw, vh)
}

func sendMouseAbsoluteMove(x, y int) error {
	vx := systemMetric(smXVirtualScreen)
	vy := systemMetric(smYVirtualScreen)
	vw := systemMetric(smCXVirtualScreen)
	vh := systemMetric(smCYVirtualScreen)
	flags := uint32(mouseEventMove | mouseEventAbsolute)
	if vw > 1 && vh > 1 {
		flags |= mouseEventVirtualDesk
	} else {
		vx, vy = 0, 0
		vw = systemMetric(smCXScreen)
		vh = systemMetric(smCYScreen)
	}
	if vw < 2 || vh < 2 {
		return fmt.Errorf("SendInput mouse: invalid screen size %dx%d", vw, vh)
	}
	dx := int32(math.Round(float64(x-vx) * 65535.0 / float64(vw-1)))
	dy := int32(math.Round(float64(y-vy) * 65535.0 / float64(vh-1)))
	in := winInputMouse{
		Type: inputMouse,
		Mi: winMouseInput{
			Dx:    dx,
			Dy:    dy,
			Flags: flags,
		},
	}
	n, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if int(n) != 1 {
		return inputOSError("SendInput mouse", int(n), 1, err)
	}
	return nil
}

func setCursor(x, y int) error {
	x, y = clampXY(x, y)
	r, _, err := procSetCursorPos.Call(uintptr(x), uintptr(y))
	if r == 0 {
		// Some virtual/RDP display setups reject SetCursorPos while still
		// accepting SendInput with absolute virtual-desktop coordinates.
		if sendErr := sendMouseAbsoluteMove(x, y); sendErr == nil {
			return nil
		}
		return inputOSError("SetCursorPos", 0, 1, err)
	}
	return nil
}

// desktopInputDenied reports a cursor or input call the desktop rejected
// outright. A zero return with last error 0 is the "completed successfully"
// failure. ERROR_ACCESS_DENIED is privilege isolation. A delivered event,
// and a rejected coordinate (ERROR_INVALID_PARAMETER), are not this.
func desktopInputDenied(sent uintptr, err error) bool {
	if sent != 0 {
		return false
	}
	if err == nil {
		return true
	}
	errno, ok := err.(syscall.Errno)
	if !ok {
		return false
	}
	return errno == 0 || errno == syscall.ERROR_ACCESS_DENIED
}

func inputOSError(op string, sent, want int, err error) error {
	denied := desktopInputDenied(uintptr(sent), err)
	switch op {
	case "SetCursorPos":
		if denied {
			return fmt.Errorf("SetCursorPos: %v: %w", err, ErrInputDenied)
		}
		return fmt.Errorf("SetCursorPos: %v", err)
	case "SendInput mouse":
		if denied {
			return fmt.Errorf("SendInput mouse: %v: %w", err, ErrInputDenied)
		}
		return fmt.Errorf("SendInput mouse: %v", err)
	default:
		if denied {
			return fmt.Errorf("SendInput: sent %d/%d: %v: %w", sent, want, err, ErrInputDenied)
		}
		return fmt.Errorf("SendInput: sent %d/%d: %v", sent, want, err)
	}
}

func sendMouse(flags uint32, data int32) error {
	in := winInputMouse{
		Type: inputMouse,
		Mi: winMouseInput{
			Flags:     flags,
			MouseData: uint32(data),
		},
	}
	n, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if int(n) != 1 {
		return inputOSError("SendInput mouse", int(n), 1, err)
	}
	return nil
}

func clickButtons(down, up uint32) error {
	if err := sendMouse(down, 0); err != nil {
		return err
	}
	// A short gap lets Qt, WeChat, and Office observe the press.
	time.Sleep(15 * time.Millisecond)
	return sendMouse(up, 0)
}

func cursorPosition() (int, int, error) {
	var pt struct {
		X, Y int32
	}
	r, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return 0, 0, fmt.Errorf("GetCursorPos: %v", err)
	}
	return int(pt.X), int(pt.Y), nil
}

func (w *windowsInputSimulator) Move(x, y int) error {
	return setCursor(x, y)
}

func (w *windowsInputSimulator) DragPath(points [][2]int) error {
	if len(points) < 2 {
		return fmt.Errorf("drag path needs at least two points")
	}
	if err := setCursor(points[0][0], points[0][1]); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	if err := sendMouse(mouseEventLeftDown, 0); err != nil {
		return err
	}
	for i := 1; i < len(points); i++ {
		time.Sleep(30 * time.Millisecond)
		if err := setCursor(points[i][0], points[i][1]); err != nil {
			_ = sendMouse(mouseEventLeftUp, 0)
			return err
		}
	}
	time.Sleep(30 * time.Millisecond)
	return sendMouse(mouseEventLeftUp, 0)
}

var (
	selfElevationOnce sync.Once
	selfElevated      bool
)

func isProcessElevated(handle uintptr) bool {
	if handle == 0 {
		return false
	}
	var token uintptr
	const tokenQuery = 0x0008
	const tokenElevation = 20
	r, _, _ := procOpenProcessToken.Call(handle, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r == 0 || token == 0 {
		return false
	}
	defer procCloseHandle.Call(token)
	var elev uint32
	var retLen uint32
	r, _, _ = procGetTokenInformation.Call(token, tokenElevation, uintptr(unsafe.Pointer(&elev)), 4, uintptr(unsafe.Pointer(&retLen)))
	return r != 0 && elev != 0
}

func isSelfElevated() bool {
	selfElevationOnce.Do(func() {
		const currentProcessPseudoHandle = ^uintptr(0)
		selfElevated = isProcessElevated(currentProcessPseudoHandle)
	})
	return selfElevated
}

// targetWindowElevated reports whether the window at (x,y) (or the foreground
// window when usePoint is false) runs elevated while this process does not,
// in which case Windows UIPI silently drops SendInput without returning an error.
func targetWindowElevated(x, y int, usePoint bool) bool {
	if isSelfElevated() {
		return false
	}
	var hwnd uintptr
	if usePoint {
		if unsafe.Sizeof(uintptr(0)) == 8 {
			// On 64-bit Windows, POINT (two int32s) is passed packed in one register.
			packed := uint64(uint32(int32(x))) | (uint64(uint32(int32(y))) << 32)
			hwnd, _, _ = procWindowFromPoint.Call(uintptr(packed))
		} else {
			hwnd, _, _ = procWindowFromPoint.Call(uintptr(uint32(int32(x))), uintptr(uint32(int32(y))))
		}
	} else {
		hwnd, _, _ = procGetForegroundWindow.Call()
	}
	if hwnd == 0 {
		return false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || int(pid) == os.Getpid() {
		return false
	}
	const processQueryLimitedInformation = 0x1000
	hProc, _, err := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if hProc == 0 {
		if errno, ok := err.(syscall.Errno); ok && errno == syscall.ERROR_ACCESS_DENIED {
			return true
		}
		return false
	}
	defer procCloseHandle.Call(hProc)
	return isProcessElevated(hProc)
}

func (w *windowsInputSimulator) Click(x, y int) error {
	if targetWindowElevated(x, y, true) {
		return ErrElevatedTarget
	}
	if err := setCursor(x, y); err != nil {
		return err
	}
	return clickButtons(mouseEventLeftDown, mouseEventLeftUp)
}

func (w *windowsInputSimulator) RightClick(x, y int) error {
	if targetWindowElevated(x, y, true) {
		return ErrElevatedTarget
	}
	if err := setCursor(x, y); err != nil {
		return err
	}
	return clickButtons(mouseEventRightDown, mouseEventRightUp)
}

func (w *windowsInputSimulator) DoubleClick(x, y int) error {
	if targetWindowElevated(x, y, true) {
		return ErrElevatedTarget
	}
	if err := setCursor(x, y); err != nil {
		return err
	}
	if err := clickButtons(mouseEventLeftDown, mouseEventLeftUp); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	return clickButtons(mouseEventLeftDown, mouseEventLeftUp)
}

func sendInputs(inputs []winInput) error {
	if len(inputs) == 0 {
		return nil
	}
	n, _, err := procSendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		uintptr(unsafe.Sizeof(inputs[0])),
	)
	if int(n) != len(inputs) {
		return inputOSError("SendInput", int(n), len(inputs), err)
	}
	return nil
}

func (w *windowsInputSimulator) Type(text string) error {
	if text == "" {
		return nil
	}
	if targetWindowElevated(0, 0, false) {
		return ErrElevatedTarget
	}
	if typeUsesClipboard(text) {
		if err := w.pasteChord(text, "ctrl", "v"); err == nil {
			return nil
		}
		// Clipboard busy or holding a file/image: fall back to keystrokes.
	}
	// KEYEVENTF_UNICODE wants UTF-16 code units.
	units := utf16.Encode([]rune(text))
	inputs := make([]winInput, 0, len(units)*2)
	for _, u := range units {
		inputs = append(inputs, winInput{
			Type: inputKeyboard,
			Ki:   winKeybdInput{Scan: u, Flags: keyeventfUnicode},
		})
		inputs = append(inputs, winInput{
			Type: inputKeyboard,
			Ki:   winKeybdInput{Scan: u, Flags: keyeventfUnicode | keyeventfKeyUp},
		})
	}
	// Chunk to avoid huge stacks / driver limits.
	const chunk = 64
	for i := 0; i < len(inputs); i += chunk {
		j := i + chunk
		if j > len(inputs) {
			j = len(inputs)
		}
		if err := sendInputs(inputs[i:j]); err != nil {
			return err
		}
	}
	return nil
}

var vkMap = map[string]byte{
	"ctrl": 0x11, "control": 0x11, "alt": 0x12, "shift": 0x10, "win": 0x5B, "meta": 0x5B, "cmd": 0x5B, "command": 0x5B, "tab": 0x09,
	"enter": 0x0D, "return": 0x0D, "esc": 0x1B, "escape": 0x1B, "backspace": 0x08,
	"delete": 0x2E, "del": 0x2E, "space": 0x20, "insert": 0x2D,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22, "printscreen": 0x2C,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
}

func resolveVK(key string) (byte, error) {
	k := strings.ToLower(strings.TrimSpace(key))
	if vk, ok := vkMap[k]; ok {
		return vk, nil
	}
	if len(k) == 1 {
		c := k[0]
		if c >= 'a' && c <= 'z' {
			return c - 32, nil
		}
		if c >= '0' && c <= '9' {
			return c, nil
		}
	}
	return 0, fmt.Errorf("unknown key: %q", key)
}

// keyNeedsExtendedFlag reports virtual keys whose down and up events must
// carry KEYEVENTF_EXTENDEDKEY. Arrow keys and the navigation cluster are in
// that set. A plain Vk without the flag is a numpad key on many layouts.
func keyNeedsExtendedFlag(vk byte) bool {
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E:
		return true
	default:
		return false
	}
}

// KeyComboInputs builds the press and release records for a chord.
// It does not call SendInput. Arrow keys and the navigation cluster set
// KEYEVENTF_EXTENDEDKEY on both the press and the release.
func KeyComboInputs(keys ...string) ([]winInput, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	vks := make([]byte, 0, len(keys))
	for _, k := range keys {
		vk, err := resolveVK(k)
		if err != nil {
			return nil, err
		}
		vks = append(vks, vk)
	}
	inputs := make([]winInput, 0, len(vks)*2)
	for _, vk := range vks {
		var flags uint32
		if keyNeedsExtendedFlag(vk) {
			flags = keyeventfExtendedKey
		}
		inputs = append(inputs, winInput{
			Type: inputKeyboard,
			Ki:   winKeybdInput{Vk: uint16(vk), Flags: flags},
		})
	}
	for i := len(vks) - 1; i >= 0; i-- {
		var flags uint32 = keyeventfKeyUp
		if keyNeedsExtendedFlag(vks[i]) {
			flags |= keyeventfExtendedKey
		}
		inputs = append(inputs, winInput{
			Type: inputKeyboard,
			Ki:   winKeybdInput{Vk: uint16(vks[i]), Flags: flags},
		})
	}
	return inputs, nil
}

// KeyComboFlagWords returns the KEYBDINPUT.Flags of each record
// KeyComboInputs builds. It does not call SendInput. Callers outside this
// package cannot read the unexported INPUT layout, so acceptance tests use
// these words to check KEYEVENTF_EXTENDEDKEY.
func KeyComboFlagWords(keys ...string) ([]uint32, error) {
	inputs, err := KeyComboInputs(keys...)
	if err != nil {
		return nil, err
	}
	out := make([]uint32, len(inputs))
	for i, in := range inputs {
		out[i] = in.Ki.Flags
	}
	return out, nil
}

func (w *windowsInputSimulator) KeyCombo(keys ...string) error {
	inputs, err := KeyComboInputs(keys...)
	if err != nil || len(inputs) == 0 {
		return err
	}
	if targetWindowElevated(0, 0, false) {
		return ErrElevatedTarget
	}
	return sendInputs(inputs)
}

func (w *windowsInputSimulator) Scroll(x, y, deltaX, deltaY int) error {
	if targetWindowElevated(x, y, true) {
		return ErrElevatedTarget
	}
	if err := setCursor(x, y); err != nil {
		return err
	}
	if deltaY != 0 {
		// WHEEL_DELTA = 120 per notch
		if err := sendMouse(mouseEventWheel, int32(deltaY*120)); err != nil {
			return err
		}
	}
	if deltaX != 0 {
		if err := sendMouse(mouseEventHWheel, int32(deltaX*120)); err != nil {
			return err
		}
	}
	return nil
}

func (w *windowsInputSimulator) DragDrop(fromX, fromY, toX, toY int) error {
	if targetWindowElevated(fromX, fromY, true) {
		return ErrElevatedTarget
	}
	if err := setCursor(fromX, fromY); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	if err := sendMouse(mouseEventLeftDown, 0); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	if err := setCursor(toX, toY); err != nil {
		_ = sendMouse(mouseEventLeftUp, 0)
		return err
	}
	time.Sleep(30 * time.Millisecond)
	return sendMouse(mouseEventLeftUp, 0)
}

func openClipboardFor(hwnd uintptr) bool {
	for i := 0; i < 8; i++ {
		r, _, _ := procOpenClipboard.Call(hwnd)
		if r != 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func openClipboard() bool {
	return openClipboardFor(0)
}

func closeClipboard() {
	procCloseClipboard.Call()
}

func clipboardReadText() (string, bool) {
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", false
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", false
	}
	defer procGlobalUnlock.Call(h)
	var units []uint16
	for i := 0; i < 1<<20; i++ {
		u := *(*uint16)(unsafe.Pointer(ptr + uintptr(i*2)))
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	return string(utf16.Decode(units)), true
}

func clipboardSetText(text string) error {
	units := utf16.Encode([]rune(text))
	n := (len(units) + 1) * 2
	h, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(n))
	if h == 0 {
		return fmt.Errorf("GlobalAlloc: %v", err)
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("GlobalLock: %v", err)
	}
	for i, u := range units {
		*(*uint16)(unsafe.Pointer(ptr + uintptr(i*2))) = u
	}
	*(*uint16)(unsafe.Pointer(ptr + uintptr(len(units)*2))) = 0
	procGlobalUnlock.Call(h)
	if r, _, err := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("SetClipboardData: %v", err)
	}
	return nil
}

// clipboardTextWriteBlocked reports that replacing the clipboard would
// destroy a file or an image. A copied file usually also has its path as
// text, so text on its own is not enough to allow the write. An empty
// clipboard is writable.
func clipboardTextWriteBlocked(fileOrImage, hadText bool, formats uintptr) bool {
	if fileOrImage {
		return true
	}
	return formats > 0 && !hadText
}

func clipboardHoldsFileOrImage() bool {
	for _, format := range []uintptr{2, 8, 15, 17} { // bitmap, DIB, HDROP, DIBV5
		r, _, _ := procIsClipboardFormatAvailable.Call(format)
		if r != 0 {
			return true
		}
	}
	return false
}

func pasteChord(sim InputSimulator, text string, keys ...string) error {
	w, ok := sim.(*windowsInputSimulator)
	if !ok || len(keys) == 0 {
		return ErrPasteChordUnavailable
	}
	return w.pasteChord(text, keys...)
}

type clipWndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type clipWinMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

type clipPasteState struct {
	text      string
	rendered  bool
	destroyed bool
	aborted   bool
}

var (
	clipPasteMu         sync.Mutex
	clipStateMu         sync.Mutex
	clipStates          = map[uintptr]*clipPasteState{}
	clipClassOnce       sync.Once
	clipClassErr        error
	clipClassNameUTF16  *uint16
	clipExcludeMonitor  uintptr
	clipExcludeHistory  uintptr
	clipExcludeInitOnce sync.Once
	clipWndProcCallback = syscall.NewCallback(clipOwnerWndProc)
)

func clipOwnerWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmRenderFormat:
		if wParam == cfUnicodeText {
			clipStateMu.Lock()
			st := clipStates[hwnd]
			text := ""
			if st != nil {
				text = st.text
				st.rendered = true
			}
			clipStateMu.Unlock()
			if st != nil {
				_ = clipboardSetText(text)
				procPostMessageW.Call(hwnd, wmAppClipDone, 0, 0)
			}
			return 0
		}
	case wmRenderAllFormats:
		clipStateMu.Lock()
		st := clipStates[hwnd]
		text := ""
		shouldRender := false
		if st != nil && !st.rendered && !st.aborted {
			text = st.text
			st.rendered = true
			shouldRender = true
		}
		clipStateMu.Unlock()
		if shouldRender {
			if openClipboardFor(hwnd) {
				_ = clipboardSetText(text)
				closeClipboard()
			}
		}
		return 0
	case wmDestroyClipboard:
		clipStateMu.Lock()
		if st := clipStates[hwnd]; st != nil {
			st.destroyed = true
		}
		clipStateMu.Unlock()
		procPostMessageW.Call(hwnd, wmAppClipDone, 0, 0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func ensureClipOwnerClass() error {
	clipClassOnce.Do(func() {
		name, err := syscall.UTF16PtrFromString("MaClawClipPasteOwner")
		if err != nil {
			clipClassErr = err
			return
		}
		clipClassNameUTF16 = name
		inst, _, _ := procGetModuleHandleW.Call(0)
		wc := clipWndClassExW{
			Size:      uint32(unsafe.Sizeof(clipWndClassExW{})),
			WndProc:   clipWndProcCallback,
			Instance:  inst,
			ClassName: name,
		}
		if atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
			clipClassErr = fmt.Errorf("RegisterClassExW: %v", regErr)
		}
	})
	return clipClassErr
}

func registerClipPrivacyFormats() {
	clipExcludeInitOnce.Do(func() {
		if p, err := syscall.UTF16PtrFromString("ExcludeClipboardContentFromMonitorProcessing"); err == nil {
			clipExcludeMonitor, _, _ = procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
		}
		if p, err := syscall.UTF16PtrFromString("CanIncludeInClipboardHistory"); err == nil {
			clipExcludeHistory, _, _ = procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
		}
	})
}

func clipboardSetDWORD(format uintptr, val uint32) {
	if format == 0 {
		return
	}
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, 4)
	if h == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		procGlobalFree.Call(h)
		return
	}
	*(*uint32)(unsafe.Pointer(ptr)) = val
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(format, h); r == 0 {
		procGlobalFree.Call(h)
	}
}

// pasteChordWaitTimeout is the upper-bound fallback when the focused window
// ignores Ctrl+V and never requests CF_UNICODETEXT via WM_RENDERFORMAT.
var pasteChordWaitTimeout = 1500 * time.Millisecond

// pasteChord pastes text with the given chord using Win32 delayed rendering
// (WM_RENDERFORMAT) + a synchronous WM_NULL message-queue fence on the target
// foreground window, then restores the previous text clipboard only if our
// hidden owner window still owns the clipboard. Fast apps complete in ~10ms;
// slow apps like Microsoft Word finish reading the pasted text deterministically
// before the previous clipboard is restored.
func (w *windowsInputSimulator) pasteChord(text string, keys ...string) error {
	clipPasteMu.Lock()
	defer clipPasteMu.Unlock()

	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		errCh <- w.pasteChordOnThread(text, keys...)
	}()
	return <-errCh
}

func (w *windowsInputSimulator) pasteChordOnThread(text string, keys ...string) error {
	if err := ensureClipOwnerClass(); err != nil {
		return err
	}
	inst, _, _ := procGetModuleHandleW.Call(0)
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clipClassNameUTF16)),
		0,
		0,
		0, 0, 0, 0,
		hwndMessage,
		0,
		inst,
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %v", createErr)
	}
	st := &clipPasteState{text: text}
	clipStateMu.Lock()
	clipStates[hwnd] = st
	clipStateMu.Unlock()
	// Defer LIFO order: DestroyWindow must run BEFORE deleting clipStates[hwnd]
	// so any synchronous WM_RENDERALLFORMATS/WM_DESTROY still sees st.
	defer func() {
		clipStateMu.Lock()
		delete(clipStates, hwnd)
		clipStateMu.Unlock()
	}()
	defer procDestroyWindow.Call(hwnd)

	fgHwnd, _, _ := procGetForegroundWindow.Call()

	if !openClipboardFor(hwnd) {
		return fmt.Errorf("clipboard busy")
	}
	formats, _, _ := procCountClipboardFormats.Call()
	prev, hadText := clipboardReadText()
	if clipboardTextWriteBlocked(clipboardHoldsFileOrImage(), hadText, formats) {
		closeClipboard()
		return ErrClipboardUnchanged
	}
	procEmptyClipboard.Call()
	registerClipPrivacyFormats()
	clipboardSetDWORD(clipExcludeMonitor, 1)
	clipboardSetDWORD(clipExcludeHistory, 0)
	// Delayed rendering: Windows calls WM_RENDERFORMAT on hwnd the exact moment
	// the target application calls GetClipboardData(CF_UNICODETEXT).
	procSetClipboardData.Call(cfUnicodeText, 0)
	closeClipboard()

	err := w.KeyCombo(keys...)
	if err == nil {
		ms := uintptr(pasteChordWaitTimeout.Milliseconds())
		if ms == 0 {
			ms = 1500
		}
		procSetTimer.Call(hwnd, 1, ms, 0)
		var msg clipWinMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0, 0)
			if int32(r) <= 0 {
				break
			}
			if msg.Message == wmAppClipDone || msg.Message == wmTimer {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
		procKillTimer.Call(hwnd, 1)

		clipStateMu.Lock()
		rendered := st.rendered
		clipStateMu.Unlock()
		if rendered {
			if cur, _, _ := procGetForegroundWindow.Call(); cur != 0 {
				fgHwnd = cur
			}
			if fgHwnd != 0 {
				// Message-queue fence: wait until fgHwnd finishes processing the
				// queued Ctrl+V / WM_PASTE message before restoring prev.
				var fenceRes uintptr
				procSendMessageTimeoutW.Call(fgHwnd, wmNull, 0, 0, smtoAbortIfHung, 500, uintptr(unsafe.Pointer(&fenceRes)))
			}
		}
	}

	// Mark aborted before teardown so DestroyWindow's WM_RENDERALLFORMATS
	// never materializes unpasted text if clipboard restore cannot acquire lock.
	clipStateMu.Lock()
	st.aborted = true
	clipStateMu.Unlock()

	// Restore previous clipboard only while our owner window still owns it.
	if owner, _, _ := procGetClipboardOwner.Call(); owner == hwnd {
		if openClipboardFor(hwnd) {
			procEmptyClipboard.Call()
			if hadText {
				clipboardSetDWORD(clipExcludeMonitor, 1)
				clipboardSetDWORD(clipExcludeHistory, 0)
				_ = clipboardSetText(prev)
			}
			closeClipboard()
		}
	}
	return err
}
