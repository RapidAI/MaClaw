//go:build !windows

package guiapp

import "fmt"

func skydiveLaunchAppOS(app string) (string, error) {
	return "", fmt.Errorf("computer_launch unsupported on this platform (%s)", app)
}
