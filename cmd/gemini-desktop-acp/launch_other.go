//go:build !windows

package main

import (
	"context"
	"errors"
	"time"
)

func launchGeminiDesktop(string) error {
	return errors.New("Gemini 桌面端仅支持 Windows")
}

func waitForGeminiWindow(context.Context, UIDriver, time.Duration) (UIStatus, error) {
	return UIStatus{}, errors.New("Gemini 桌面端仅支持 Windows")
}
