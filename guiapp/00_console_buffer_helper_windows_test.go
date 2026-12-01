//go:build windows

package guiapp

import "os"

// The acceptance helper re-execs this test binary. Exit before the rest of
// the package init so the child does not open databases or paint a window.
func init() {
	if len(os.Args) > 1 && os.Args[1] == "console-buffer" {
		os.Exit(runConsoleBufferCommand(os.Args))
	}
}
