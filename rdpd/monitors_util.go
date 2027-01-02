package rdpd

import (
	"math"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// ResolveMonitor selects the monitor matching displayID ("" or "primary" picks
// the primary monitor; otherwise matches ID or Name, falling back to index 0).
func ResolveMonitor(monitors []mrdp.Monitor, displayID string) (mrdp.Monitor, bool) {
	if len(monitors) == 0 {
		return mrdp.Monitor{}, false
	}
	id := strings.TrimSpace(displayID)
	if id == "" || strings.EqualFold(id, "primary") {
		for _, m := range monitors {
			if m.Primary {
				return m, true
			}
		}
		return monitors[0], true
	}
	for _, m := range monitors {
		if strings.EqualFold(m.ID, id) || strings.EqualFold(m.Name, id) {
			return m, true
		}
	}
	for _, m := range monitors {
		if m.Primary {
			return m, true
		}
	}
	return monitors[0], true
}

// MonitorNormToVirtualAbs maps normalized [0..1] coordinates on monitor mon
// into Windows MOUSEEVENTF_VIRTUALDESK absolute [0..65535] coordinates across
// the virtual desktop (vx, vy, vw, vh).
func MonitorNormToVirtualAbs(mon mrdp.Monitor, nx, ny float64, vx, vy, vw, vh int) (absX, absY int32) {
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
	if vw <= 1 || vh <= 1 || mon.Width <= 0 || mon.Height <= 0 {
		return int32(math.Round(nx * 65535)), int32(math.Round(ny * 65535))
	}
	px := float64(mon.X) + nx*float64(mon.Width-1)
	py := float64(mon.Y) + ny*float64(mon.Height-1)
	vnx := (px - float64(vx)) / float64(vw-1)
	vny := (py - float64(vy)) / float64(vh-1)
	if vnx < 0 {
		vnx = 0
	} else if vnx > 1 {
		vnx = 1
	}
	if vny < 0 {
		vny = 0
	} else if vny > 1 {
		vny = 1
	}
	return int32(math.Round(vnx * 65535)), int32(math.Round(vny * 65535))
}
