//go:build !windows

package main

import "os/exec"

func hideHelpGitWindow(cmd *exec.Cmd) {}
