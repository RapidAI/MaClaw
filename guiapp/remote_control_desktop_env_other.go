//go:build !windows

package guiapp

func readMachineEnvFallback(string) string {
	return ""
}
