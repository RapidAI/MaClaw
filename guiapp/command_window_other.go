//go:build !windows

package guiapp

import "os/exec"

func hideCommandWindow(_ *exec.Cmd) {}

func applyExplorerSelect(_ *exec.Cmd, _, _ string) {}
