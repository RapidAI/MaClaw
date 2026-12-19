//go:build !windows

package guiapp

// The toast-identity worker is a Windows ShellLink COM concern; off Windows
// the tray goroutine never spawns it and the flag is inert.
func isToastIdentityWorkerCommand(args []string) bool { return false }

func runToastIdentityWorker(args []string) int { return 0 }
