//go:build !windows

package main

import "fmt"

func handlePlatformServiceFlags(svcName, action, workerArgs string, runHTTP func(stop <-chan struct{})) (handled bool, err error) {
	if action == "" {
		return false, nil
	}
	return true, fmt.Errorf("windows service action %q is only supported on Windows", action)
}
