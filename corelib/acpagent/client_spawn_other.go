//go:build !windows

package acpagent

import "os/exec"

// applySpawnAttributes keeps POSIX defaults for spawned agent processes.
func applySpawnAttributes(cmd *exec.Cmd) {}
