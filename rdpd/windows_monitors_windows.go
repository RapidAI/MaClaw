//go:build windows

package rdpd

import (
	"fmt"
	"sort"
	"sync"
	"syscall"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

var (
	procWinEnumDisplayMonitors = winUser32.NewProc("EnumDisplayMonitors")
	procWinGetMonitorInfoW     = winUser32.NewProc("GetMonitorInfoW")
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winMonitorInfoExW struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
	SzDevice  [32]uint16
}

const (
	winMonitorInfoPrimary = 0x00000001
	winSMXVirtualScreen   = 76
	winSMYVirtualScreen   = 77
	winSMCXVirtualScreen  = 78
	winSMCYVirtualScreen  = 79
)

var (
	enumMonitorsMu  sync.Mutex
	enumMonitorsOut []mrdp.Monitor
	enumMonitorCB   = syscall.NewCallback(func(hMon, hdcMon, lprcMon, dwData uintptr) uintptr {
		var mi winMonitorInfoExW
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procWinGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			w := int(mi.RcMonitor.Right - mi.RcMonitor.Left)
			h := int(mi.RcMonitor.Bottom - mi.RcMonitor.Top)
			if w > 0 && h > 0 {
				enumMonitorsOut = append(enumMonitorsOut, mrdp.Monitor{
					Name:        syscall.UTF16ToString(mi.SzDevice[:]),
					X:           int(mi.RcMonitor.Left),
					Y:           int(mi.RcMonitor.Top),
					Width:       w,
					Height:      h,
					ScaleFactor: 1.0,
					Primary:     (mi.DwFlags & winMonitorInfoPrimary) != 0,
				})
			}
		}
		return 1
	})
)

// EnumWindowsMonitors returns all active Windows display monitors sorted with
// the primary monitor first (ID="0") followed by secondary monitors sorted by
// (X, Y) position (ID="1", "2", ...).
func EnumWindowsMonitors() []mrdp.Monitor {
	enumMonitorsMu.Lock()
	enumMonitorsOut = enumMonitorsOut[:0]
	if procWinEnumDisplayMonitors.Find() == nil && procWinGetMonitorInfoW.Find() == nil {
		_, _, _ = procWinEnumDisplayMonitors.Call(0, 0, enumMonitorCB, 0)
	}
	res := append([]mrdp.Monitor(nil), enumMonitorsOut...)
	enumMonitorsMu.Unlock()

	if len(res) == 0 {
		w, h := winScreenSize()
		if w > 0 && h > 0 {
			return []mrdp.Monitor{{
				ID:          "0",
				Name:        "DISPLAY1",
				X:           0,
				Y:           0,
				Width:       w,
				Height:      h,
				ScaleFactor: 1.0,
				Primary:     true,
			}}
		}
		return nil
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Primary != res[j].Primary {
			return res[i].Primary
		}
		if res[i].X != res[j].X {
			return res[i].X < res[j].X
		}
		return res[i].Y < res[j].Y
	})
	for i := range res {
		res[i].ID = fmt.Sprintf("%d", i)
	}
	return res
}

// VirtualDesktopBounds returns the bounding box of the Windows virtual desktop
// spanning all attached monitors.
func VirtualDesktopBounds() (x, y, w, h int) {
	rx, _, _ := procWinGetSystemMetrics.Call(winSMXVirtualScreen)
	ry, _, _ := procWinGetSystemMetrics.Call(winSMYVirtualScreen)
	rw, _, _ := procWinGetSystemMetrics.Call(winSMCXVirtualScreen)
	rh, _, _ := procWinGetSystemMetrics.Call(winSMCYVirtualScreen)
	return int(int32(rx)), int(int32(ry)), int(int32(rw)), int(int32(rh))
}
