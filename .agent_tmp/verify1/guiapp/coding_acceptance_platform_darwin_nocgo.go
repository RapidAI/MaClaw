//go:build darwin && !cgo

package guiapp

// A cgo-less macOS build has no ApplicationServices, so it cannot name a
// window of the started process or post a key to that process. Acceptance
// stops before launch.
func platformDesktopAcceptanceSession() (desktopAcceptanceSession, string) {
	return nil, "当前构建没有辅助功能接口，不能验收窗口程序。没有发送键鼠。"
}

func platformAcceptanceListens(project string) []acceptanceListen {
	return nil
}
