//go:build linux

package guiapp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// captureBugReportWindowPNG photographs the screen before the report dialog
// opens. Linux has no portable per-window capture: X11 tools differ by
// desktop and Wayland hides global window coordinates from clients, so the
// screenshot is the full screen taken with whichever helper the session
// provides. The dialog itself is not in the picture because capture runs
// before it opens.
func captureBugReportWindowPNG() ([]byte, error) {
	wayland, hasDisplay := bugReportLinuxDisplayMode(os.Getenv("WAYLAND_DISPLAY"), os.Getenv("DISPLAY"))
	if !hasDisplay {
		return nil, fmt.Errorf("screenshot requires a graphical display environment")
	}
	tmpFile, err := os.CreateTemp("", "maclaw-bugreport-*.png")
	if err != nil {
		return nil, fmt.Errorf("prepare main window screenshot: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	var tried []string
	var lastErr error
	for _, tool := range bugReportLinuxCaptureTools(wayland) {
		bin, lookErr := exec.LookPath(tool.Name)
		if lookErr != nil {
			continue
		}
		tried = append(tried, tool.Name)
		_ = os.Remove(tmpPath)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, bin, tool.Args(tmpPath)...)
		// A child that outlives the deadline or leaves a grandchild holding
		// the output pipe must not hang the binding goroutine.
		cmd.WaitDelay = 2 * time.Second
		output, runErr := cmd.CombinedOutput()
		timedOut := ctx.Err() == context.DeadlineExceeded
		cancel()
		if runErr != nil {
			if timedOut {
				lastErr = fmt.Errorf("%s timed out", tool.Name)
				continue
			}
			if msg := strings.TrimSpace(string(output)); msg != "" {
				lastErr = fmt.Errorf("%s failed: %v (%s)", tool.Name, runErr, msg)
			} else {
				lastErr = fmt.Errorf("%s failed: %v", tool.Name, runErr)
			}
			continue
		}
		data, readErr := os.ReadFile(tmpPath)
		if readErr != nil || len(data) == 0 {
			lastErr = fmt.Errorf("%s produced no screenshot", tool.Name)
			continue
		}
		if err := validateGUIBugReportScreenshot(data); err != nil {
			lastErr = fmt.Errorf("%s returned an unusable screenshot: %w", tool.Name, err)
			continue
		}
		return data, nil
	}
	if len(tried) == 0 {
		return nil, fmt.Errorf("no screenshot tool found on Linux (install scrot or ImageMagick import for X11; grim, gnome-screenshot, or spectacle for Wayland)")
	}
	if lastErr != nil {
		return nil, fmt.Errorf("main window screenshot failed: %w", lastErr)
	}
	return nil, fmt.Errorf("main window screenshot failed")
}
