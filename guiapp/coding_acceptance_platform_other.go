//go:build !windows && !darwin && !linux

package guiapp

import "context"

func platformDesktopAcceptanceSession() (desktopAcceptanceSession, string) {
	return nil, "当前系统还没有窗口程序验收"
}

// platformAcceptanceProgramOwnsWindow has no window system to ask on this
// platform, so no console candidate is treated as a windowed program.
func platformAcceptanceProgramOwnsWindow(ctx context.Context, pid int) bool {
	return false
}

func platformAcceptanceListens(project string) []acceptanceListen {
	return nil
}
