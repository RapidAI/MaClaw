//go:build !windows

package main

func readMachineEnvFallback(string) string {
	return ""
}
