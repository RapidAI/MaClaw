//go:build windows

package rdpd

import (
	"context"
	"fmt"
	"log"
	"math"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

var (
	procWinSetCursorPos = winUser32.NewProc("SetCursorPos")
	procWinMouseEvent   = winUser32.NewProc("mouse_event")
	procWinKeybdEvent   = winUser32.NewProc("keybd_event")
	procWinSendInput    = winUser32.NewProc("SendInput")
)

const (
	winMouseMove       = 0x0001
	winMouseLeftDown   = 0x0002
	winMouseLeftUp     = 0x0004
	winMouseRightDown  = 0x0008
	winMouseRightUp    = 0x0010
	winMouseMiddleDown = 0x0020
	winMouseMiddleUp   = 0x0040
	winMouseWheel      = 0x0800
	winMouseAbsolute   = 0x8000

	winKeyExtended = 0x0001
	winKeyUp       = 0x0002
	winKeyUnicode  = 0x0004
	winInputMouse  = 0
	winInputKeybd  = 1
)

type winMouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

type winMouseInputWrap struct {
	Type uint32
	_    uint32
	Mi   winMouseInput
}

type winKeybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winInput struct {
	Type uint32
	_    uint32
	Ki   winKeybdInput
	_    [8]byte
}

// WindowsInputBackend injects mouse, keyboard, and Unicode text commits via Win32 APIs.
type WindowsInputBackend struct{}

// NewWindowsInputBackend constructs a WindowsInputBackend.
func NewWindowsInputBackend() *WindowsInputBackend { return &WindowsInputBackend{} }

func attachCurrentThreadToInputDesktop() (prevDesk, hInput uintptr) {
	tid, _, _ := procWinGetCurrentTID.Call()
	prevDesk, _, _ = procWinGetThreadDesktop.Call(tid)
	const desktopAllAccess = 0x01FF
	hInput, _, _ = procWinOpenInputDesktop.Call(0, 0, desktopAllAccess)
	if hInput == 0 {
		hInput, _, _ = procWinOpenInputDesktop.Call(0, 0, winDesktopReadObject|winDesktopWriteObj)
	}
	if hInput != 0 {
		if ok, _, _ := procWinSetThreadDesktop.Call(hInput); ok == 0 {
			_, _, _ = procWinCloseDesktop.Call(hInput)
			return 0, 0
		}
	}
	return prevDesk, hInput
}

func detachCurrentThreadFromInputDesktop(prevDesk, hInput uintptr) {
	if prevDesk != 0 && hInput != 0 {
		_, _, _ = procWinSetThreadDesktop.Call(prevDesk)
	}
	if hInput != 0 {
		_, _, _ = procWinCloseDesktop.Call(hInput)
	}
}

func withWinInputDesktop(fn func()) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid, _, _ := procWinGetCurrentTID.Call()
	prevDesk, _, _ := procWinGetThreadDesktop.Call(tid)
	const desktopAllAccess = 0x01FF
	var diag string
	hInput, _, openErr := procWinOpenInputDesktop.Call(0, 0, desktopAllAccess)
	if hInput == 0 {
		hInput, _, openErr = procWinOpenInputDesktop.Call(0, 0, winDesktopReadObject|winDesktopWriteObj)
	}
	if hInput != 0 {
		if ok, _, setErr := procWinSetThreadDesktop.Call(hInput); ok != 0 {
			if prevDesk != 0 {
				defer procWinSetThreadDesktop.Call(prevDesk)
			}
		} else {
			diag = fmt.Sprintf("SetThreadDesktop=%v", setErr)
			log.Printf("[rdpd-input] SetThreadDesktop failed: %v", setErr)
		}
		defer procWinCloseDesktop.Call(hInput)
	} else {
		diag = fmt.Sprintf("OpenInputDesktop=%v", openErr)
		log.Printf("[rdpd-input] OpenInputDesktop failed: %v", openErr)
	}
	fn()
	return diag
}

func (w *WindowsInputBackend) ExecuteAction(_ context.Context, act mrdp.BotAction, _ []mrdp.UINode) error {
	// 1. Try current worker thread directly first (worker is already launched on
	// winsta0\default in the WTSActive session).
	if err := w.executeActionOnDesktop(act); err == nil {
		return nil
	} else {
		// 2. Fallback: attach to active input desktop and retry once.
		var retryErr error
		var deskDiag string
		done := make(chan struct{})
		go func() {
			defer close(done)
			deskDiag = withWinInputDesktop(func() {
				retryErr = w.executeActionOnDesktop(act)
			})
		}()
		<-done
		if retryErr == nil {
			return nil
		}
		if deskDiag != "" {
			return fmt.Errorf("%v (input_desktop retry [%s]: %v)", err, deskDiag, retryErr)
		}
		return fmt.Errorf("%v (input_desktop retry: %v)", err, retryErr)
	}
}

func (w *WindowsInputBackend) executeActionOnDesktop(act mrdp.BotAction) error {
	down, up := winMouseFlags(act.Button)
	switch strings.ToLower(strings.TrimSpace(act.Kind)) {
	case "move":
		if err := winMoveCursorErr(act.X, act.Y); err != nil {
			return fmt.Errorf("move cursor failed at (%.0f, %.0f): %w", act.X, act.Y, err)
		}
	case "down":
		if err := winMoveCursorErr(act.X, act.Y); err != nil {
			return fmt.Errorf("move cursor failed before down: %w", err)
		}
		if err := winSendMouseAbsErr(act.X, act.Y, down, 0); err != nil {
			return fmt.Errorf("SendInput(down) failed: %w", err)
		}
	case "up":
		if err := winMoveCursorErr(act.X, act.Y); err != nil {
			return fmt.Errorf("move cursor failed before up: %w", err)
		}
		if err := winSendMouseAbsErr(act.X, act.Y, up, 0); err != nil {
			return fmt.Errorf("SendInput(up) failed: %w", err)
		}
	case "click":
		if err := winMoveCursorErr(act.X, act.Y); err != nil {
			return fmt.Errorf("move cursor failed before click: %w", err)
		}
		if err := winSendMouseAbsErr(act.X, act.Y, down, 0); err != nil {
			return fmt.Errorf("SendInput(click down) failed: %w", err)
		}
		if err := winSendMouseAbsErr(act.X, act.Y, up, 0); err != nil {
			return fmt.Errorf("SendInput(click up) failed: %w", err)
		}
	case "double_click":
		if err := winMoveCursorErr(act.X, act.Y); err != nil {
			return fmt.Errorf("move cursor failed before double_click: %w", err)
		}
		for i := 0; i < 2; i++ {
			if err := winSendMouseAbsErr(act.X, act.Y, down, 0); err != nil {
				return fmt.Errorf("SendInput(double_click down) failed: %w", err)
			}
			if err := winSendMouseAbsErr(act.X, act.Y, up, 0); err != nil {
				return fmt.Errorf("SendInput(double_click up) failed: %w", err)
			}
		}
	case "wheel":
		delta := int32(-math.Round(act.DeltaY * 1.2))
		if delta != 0 {
			if err := winSendMouseAbsErr(act.X, act.Y, winMouseWheel, uint32(delta)); err != nil {
				return fmt.Errorf("SendInput(wheel) failed: %w", err)
			}
		}
	case "key":
		if strings.Contains(act.Code, "+") {
			parts := strings.Split(act.Code, "+")
			type vkPair struct {
				vk  uint16
				ext bool
			}
			var seq []vkPair
			for _, p := range parts {
				vk, ext := winMapCodeToVK(p)
				if vk == 0 {
					return fmt.Errorf("unmapped key code %q in combo %q", p, act.Code)
				}
				seq = append(seq, vkPair{vk: vk, ext: ext})
			}
			for _, k := range seq {
				var flags uint32
				if k.ext {
					flags |= winKeyExtended
				}
				_, _, _ = procWinKeybdEvent.Call(uintptr(k.vk), 0, uintptr(flags), 0)
			}
			for i := len(seq) - 1; i >= 0; i-- {
				var flags uint32 = winKeyUp
				if seq[i].ext {
					flags |= winKeyExtended
				}
				_, _, _ = procWinKeybdEvent.Call(uintptr(seq[i].vk), 0, uintptr(flags), 0)
			}
			return nil
		}
		vk, ext := winMapCodeToVK(act.Code)
		if vk == 0 {
			return fmt.Errorf("unmapped key code %q", act.Code)
		}
		var flags uint32
		if ext {
			flags |= winKeyExtended
		}
		_, _, _ = procWinKeybdEvent.Call(uintptr(vk), 0, uintptr(flags), 0)
		_, _, _ = procWinKeybdEvent.Call(uintptr(vk), 0, uintptr(flags|winKeyUp), 0)
	case "text_commit":
		return w.TextCommit(context.Background(), mrdp.TextCommit{TextUTF8: act.Text})
	}
	return nil
}

func (w *WindowsInputBackend) TextCommit(_ context.Context, commit mrdp.TextCommit) error {
	if commit.TextUTF8 == "" {
		return nil
	}
	units := utf16.Encode([]rune(commit.TextUTF8))
	if len(units) == 0 {
		return nil
	}
	inputs := make([]winInput, 0, len(units)*2)
	for _, u := range units {
		inputs = append(inputs,
			winInput{Type: winInputKeybd, Ki: winKeybdInput{WScan: u, DwFlags: winKeyUnicode}},
			winInput{Type: winInputKeybd, Ki: winKeybdInput{WScan: u, DwFlags: winKeyUnicode | winKeyUp}},
		)
	}
	_, _, _ = procWinSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	return nil
}

func (w *WindowsInputBackend) ReleaseAll() error {
	for _, flag := range []uint32{winMouseLeftUp, winMouseRightUp, winMouseMiddleUp} {
		_, _, _ = procWinMouseEvent.Call(uintptr(flag), 0, 0, 0, 0)
	}
	for _, vk := range []uint16{0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5, 0x5B, 0x5C} {
		_, _, _ = procWinKeybdEvent.Call(uintptr(vk), 0, winKeyUp, 0)
	}
	return nil
}

func (w *WindowsInputBackend) Close() error { return nil }

func winSendMouseAbs(x, y float64, flags, mouseData uint32) bool {
	return winSendMouseAbsErr(x, y, flags, mouseData) == nil
}

func winSendMouseAbsErr(x, y float64, flags, mouseData uint32) error {
	const winMouseVirtualDesk = 0x4000
	w, h := winScreenSize()
	if w <= 1 || h <= 1 {
		return fmt.Errorf("invalid screen size %dx%d", w, h)
	}
	extraFlags := uint32(0)
	var nx, ny float64
	if x < 0 || y < 0 || x >= float64(w) || y >= float64(h) {
		vx, vy, vw, vh := VirtualDesktopBounds()
		if vw > 1 && vh > 1 {
			nx = (x - float64(vx)) / float64(vw-1)
			ny = (y - float64(vy)) / float64(vh-1)
			extraFlags = winMouseVirtualDesk
		} else {
			nx = x / float64(w-1)
			ny = y / float64(h-1)
		}
	} else {
		nx = x / float64(w-1)
		ny = y / float64(h-1)
	}
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	in := winMouseInputWrap{
		Type: winInputMouse,
		Mi: winMouseInput{
			Dx:        int32(math.Round(nx * 65535)),
			Dy:        int32(math.Round(ny * 65535)),
			MouseData: mouseData,
			DwFlags:   flags | winMouseMove | winMouseAbsolute | extraFlags,
		},
	}
	ret, _, err := procWinSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if ret == 0 {
		log.Printf("[rdpd-input] SendInput(mouse) failed x=%.0f y=%.0f flags=0x%x err=%v", x, y, flags, err)
		return err
	}
	return nil
}

func winMoveCursor(x, y float64) bool {
	return winMoveCursorErr(x, y) == nil
}

func winMoveCursorErr(x, y float64) error {
	ret, _, err := procWinSetCursorPos.Call(uintptr(int(math.Round(x))), uintptr(int(math.Round(y))))
	if ret != 0 {
		return nil
	}
	sendErr := winSendMouseAbsErr(x, y, 0, 0)
	if sendErr == nil {
		return nil
	}
	log.Printf("[rdpd-input] SetCursorPos(%.0f, %.0f) failed: %v (SendInput: %v)", x, y, err, sendErr)
	return fmt.Errorf("SetCursorPos=%v SendInput=%v", err, sendErr)
}

func winMouseFlags(button int) (down, up uint32) {
	switch button {
	case 2:
		return winMouseRightDown, winMouseRightUp
	case 1:
		return winMouseMiddleDown, winMouseMiddleUp
	default:
		return winMouseLeftDown, winMouseLeftUp
	}
}

func winMapCodeToVK(code string) (uint16, bool) {
	c := strings.TrimSpace(code)
	if len(c) == 4 && strings.HasPrefix(c, "Key") && c[3] >= 'A' && c[3] <= 'Z' {
		return uint16(c[3]), false
	}
	if len(c) == 6 && strings.HasPrefix(c, "Digit") && c[5] >= '0' && c[5] <= '9' {
		return uint16(c[5]), false
	}
	if len(c) == 1 {
		ch := c[0]
		if ch >= 'a' && ch <= 'z' {
			return uint16(ch - 'a' + 'A'), false
		}
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return uint16(ch), false
		}
	}
	switch strings.ToLower(c) {
	case "enter", "return":
		return 0x0D, false
	case "backspace":
		return 0x08, false
	case "tab":
		return 0x09, false
	case "escape", "esc":
		return 0x1B, false
	case "space", " ":
		return 0x20, false
	case "delete", "del":
		return 0x2E, true
	case "insert", "ins":
		return 0x2D, true
	case "home":
		return 0x24, true
	case "end":
		return 0x23, true
	case "pageup", "page_up", "pgup":
		return 0x21, true
	case "pagedown", "page_down", "pgdn":
		return 0x22, true
	case "arrowleft", "left":
		return 0x25, true
	case "arrowup", "up":
		return 0x26, true
	case "arrowright", "right":
		return 0x27, true
	case "arrowdown", "down":
		return 0x28, true
	case "ctrl", "control", "controlleft", "lctrl":
		return 0xA2, false
	case "controlright", "rctrl":
		return 0xA3, true
	case "alt", "altleft", "lalt":
		return 0xA4, false
	case "altright", "ralt":
		return 0xA5, true
	case "shift", "shiftleft", "lshift":
		return 0xA0, false
	case "shiftright", "rshift":
		return 0xA1, false
	case "meta", "metaleft", "win", "cmd", "super", "lwin":
		return 0x5B, true
	case "metaright", "rwin":
		return 0x5C, true
	case "f1":
		return 0x70, false
	case "f2":
		return 0x71, false
	case "f3":
		return 0x72, false
	case "f4":
		return 0x73, false
	case "f5":
		return 0x74, false
	case "f6":
		return 0x75, false
	case "f7":
		return 0x76, false
	case "f8":
		return 0x77, false
	case "f9":
		return 0x78, false
	case "f10":
		return 0x79, false
	case "f11":
		return 0x7A, false
	case "f12":
		return 0x7B, false
	}
	return 0, false
}
