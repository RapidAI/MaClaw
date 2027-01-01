//go:build windows

package guiapp

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

func readMachineEnvFallback(name string) string {
	k, err := registry.OpenKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\Session Manager\Environment`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func remoteDesktopNormalizedToPixels(nx, ny float64) (float64, float64) {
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
	wPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCxScreen))
	hPtr, _, _ := procGetSystemMetrics.Call(uintptr(smCyScreen))
	w, h := int(wPtr), int(hPtr)
	if w <= 1 || h <= 1 {
		return nx, ny
	}
	return float64(int(nx*float64(w-1) + 0.5)), float64(int(ny*float64(h-1) + 0.5))
}
