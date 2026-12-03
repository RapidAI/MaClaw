//go:build !windows

package guiapp

import "os"

func windowsEditionName() string { return "" }

func interactiveSessionCount() int { return 1 }

func osUserName() string {
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	return os.Getenv("LOGNAME")
}
