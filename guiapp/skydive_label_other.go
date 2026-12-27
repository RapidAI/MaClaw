//go:build !windows

package guiapp

import "github.com/wailsapp/wails/v3/pkg/application"

func skydiveLabelWindowsOptions() application.WindowsWindow {
	return application.WindowsWindow{}
}
