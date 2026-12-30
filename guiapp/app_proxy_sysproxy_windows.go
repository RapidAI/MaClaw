//go:build windows

package guiapp

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

func detectPlatformSystemProxy() (detectedProxyInfo, bool) {
	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return detectEnvSystemProxy()
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return detectEnvSystemProxy()
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(server) == "" {
		return detectEnvSystemProxy()
	}
	override, _, _ := key.GetStringValue("ProxyOverride")

	info, ok := parseWindowsProxyServer(server, override)
	if !ok {
		return detectEnvSystemProxy()
	}
	info.Source = "windows_system"
	return info, true
}
