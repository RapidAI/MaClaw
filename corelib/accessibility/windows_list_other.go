//go:build !windows

package accessibility

// WindowInfo describes one top-level window the agent may target.
type WindowInfo struct {
	// ID is the platform window id. It is 0 where the platform does not
	// name windows.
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

// ListWindows enumerates the windows this platform can name. Outside
// Windows only the foreground window is known, so the list holds one
// entry: enough to confirm which app the agent is looking at.
func ListWindows() []WindowInfo {
	title := foregroundWindowTitle()
	if title == "" {
		return nil
	}
	info := WindowInfo{Title: title, ID: foregroundWindowID(), Foreground: true}
	if bounds, ok := foregroundWindowBounds(); ok {
		info.Bounds = bounds
		info.Visible = true
	}
	return []WindowInfo{info}
}
