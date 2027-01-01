//go:build !windows

package guiapp

func readMachineEnvFallback(string) string {
	return ""
}

func remoteDesktopNormalizedToPixels(nx, ny float64) (float64, float64) {
	return nx, ny
}
