//go:build !windows

package rdpd

import "github.com/RapidAI/CodeClaw/corelib/mrdp"

// EnumWindowsMonitors returns nil on non-Windows platforms.
func EnumWindowsMonitors() []mrdp.Monitor { return nil }

// VirtualDesktopBounds returns zero bounds on non-Windows platforms.
func VirtualDesktopBounds() (x, y, w, h int) { return 0, 0, 0, 0 }
