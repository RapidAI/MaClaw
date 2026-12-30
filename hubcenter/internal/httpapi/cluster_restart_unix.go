//go:build unix

package httpapi

import (
	"log"
	"os"
	"syscall"
)

func clusterExecSelf() {
	exe, err := os.Executable()
	if err != nil {
		log.Printf("[cluster] cannot find executable path: %v, falling back to os.Exit", err)
		os.Exit(0)
		return
	}
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		log.Printf("[cluster] syscall.Exec failed: %v, falling back to os.Exit", err)
		os.Exit(0)
	}
}
