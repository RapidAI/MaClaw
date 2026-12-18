//go:build windows

package guiapp

import "golang.org/x/sys/windows"

func desktopEnvProcessImage(pid int) string {
	if pid <= 0 {
		return ""
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &n); err != nil || n == 0 {
		return ""
	}
	if int(n) > len(buf) {
		n = uint32(len(buf))
	}
	return windows.UTF16ToString(buf[:n])
}
