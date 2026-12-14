//go:build windows

package accessibility

import "unsafe"

// WindowInfo describes one top-level window the agent may target.
type WindowInfo struct {
	// ID is the platform window id (an HWND on Windows). It is what
	// computer_focus id=... takes.
	ID uint64
	// Title is the window caption.
	Title string
	// PID is the process that owns the window.
	PID int
	// Bounds is the window rectangle in virtual-desktop coordinates.
	Bounds WindowBounds
	// Visible reports whether the window is on screen.
	Visible bool
	// Foreground marks the window that currently has focus.
	Foreground bool
}

// ListWindows enumerates the top-level application frames, foreground first
// is not guaranteed: EnumWindows returns them topmost-first.
func ListWindows() []WindowInfo {
	frames := listAppFrames()
	fg := foregroundWindowID()
	out := make([]WindowInfo, 0, len(frames))
	for _, f := range frames {
		bounds, _ := hwndWindowBounds(f.hwnd)
		out = append(out, WindowInfo{
			ID:         uint64(f.hwnd),
			Title:      f.title,
			PID:        windowPID(f.hwnd),
			Bounds:     bounds,
			Visible:    f.visible,
			Foreground: uint64(f.hwnd) == fg,
		})
	}
	return out
}

// windowPID reads the process that owns a window.
func windowPID(hwnd uintptr) int {
	var pid uint32
	if _, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid))); pid == 0 {
		return 0
	}
	return int(pid)
}
