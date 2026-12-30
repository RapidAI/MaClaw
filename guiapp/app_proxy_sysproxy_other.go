//go:build !windows

package guiapp

func detectPlatformSystemProxy() (detectedProxyInfo, bool) {
	return detectEnvSystemProxy()
}
