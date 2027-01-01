//go:build windows

package rdpd

import (
	"context"
	"math"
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
	winMouseLeftDown   = 0x0002
	winMouseLeftUp     = 0x0004
	winMouseRightDown  = 0x0008
	winMouseRightUp    = 0x0010
	winMouseMiddleDown = 0x0020
	winMouseMiddleUp   = 0x0040
	winMouseWheel      = 0x0800

	winKeyExtended = 0x0001
	winKeyUp       = 0x0002
	winKeyUnicode  = 0x0004
	winInputKeybd  = 1
)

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

func (w *WindowsInputBackend) ExecuteAction(_ context.Context, act mrdp.BotAction, _ []mrdp.UINode) error {
	down, up := winMouseFlags(act.Button)
	switch strings.ToLower(strings.TrimSpace(act.Kind)) {
	case "move":
		winMoveCursor(act.X, act.Y)
	case "down":
		winMoveCursor(act.X, act.Y)
		_, _, _ = procWinMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
	case "up":
		winMoveCursor(act.X, act.Y)
		_, _, _ = procWinMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
	case "click":
		winMoveCursor(act.X, act.Y)
		_, _, _ = procWinMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
		_, _, _ = procWinMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
	case "double_click":
		winMoveCursor(act.X, act.Y)
		for i := 0; i < 2; i++ {
			_, _, _ = procWinMouseEvent.Call(uintptr(down), 0, 0, 0, 0)
			_, _, _ = procWinMouseEvent.Call(uintptr(up), 0, 0, 0, 0)
		}
	case "wheel":
		winMoveCursor(act.X, act.Y)
		delta := int32(-math.Round(act.DeltaY * 1.2))
		if delta != 0 {
			_, _, _ = procWinMouseEvent.Call(uintptr(winMouseWheel), 0, 0, uintptr(uint32(delta)), 0)
		}
	case "key":
		vk, ext := winMapCodeToVK(act.Code)
		if vk != 0 {
			var flags uint32
			if ext {
				flags |= winKeyExtended
			}
			_, _, _ = procWinKeybdEvent.Call(uintptr(vk), 0, uintptr(flags), 0)
			_, _, _ = procWinKeybdEvent.Call(uintptr(vk), 0, uintptr(flags|winKeyUp), 0)
		}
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

func winMoveCursor(x, y float64) {
	_, _, _ = procWinSetCursorPos.Call(uintptr(int(math.Round(x))), uintptr(int(math.Round(y))))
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
	switch c {
	case "Enter":
		return 0x0D, false
	case "Backspace":
		return 0x08, false
	case "Tab":
		return 0x09, false
	case "Escape":
		return 0x1B, false
	case "Space":
		return 0x20, false
	case "Delete":
		return 0x2E, true
	case "ArrowLeft":
		return 0x25, true
	case "ArrowUp":
		return 0x26, true
	case "ArrowRight":
		return 0x27, true
	case "ArrowDown":
		return 0x28, true
	}
	return 0, false
}
