//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// appBundleFromPath finds the enclosing .app bundle of a path (the executable
// inside Contents/MacOS or the bundle itself). Returns "" when none exists.
func appBundleFromPath(p string) string {
	p = strings.TrimSpace(strings.Trim(p, `"`))
	if p == "" {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(p), "/")
	for i, part := range parts {
		if strings.HasSuffix(strings.ToLower(part), ".app") {
			if i == 0 {
				return strings.Join(parts[:i+1], "/")
			}
			return "/" + strings.Join(parts[:i+1], "/")
		}
	}
	return ""
}

// findGeminiDesktopApp locates the Gemini for macOS desktop app bundle.
func findGeminiDesktopApp(exeHint string) string {
	var candidates []string
	for _, env := range []string{"GEMINI_DESKTOP_APP", "GEMINI_DESKTOP_EXE"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			candidates = append(candidates, v)
		}
	}
	if v := strings.TrimSpace(exeHint); v != "" {
		candidates = append(candidates, v)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, "Applications", "Gemini.app"))
	}
	candidates = append(candidates,
		"/Applications/Gemini.app",
		"/Applications/Google Gemini.app",
	)
	for _, c := range candidates {
		c = strings.TrimSpace(strings.Trim(c, `"`))
		if c == "" {
			continue
		}
		if app := appBundleFromPath(c); app != "" {
			if st, err := os.Stat(app); err == nil && st.IsDir() {
				return app
			}
			continue
		}
		if st, err := os.Stat(c); err == nil && st.IsDir() && strings.HasSuffix(strings.ToLower(c), ".app") {
			return c
		}
	}
	return ""
}

// launchGeminiDesktop starts Gemini for macOS detached from this process.
func launchGeminiDesktop(exeHint string) error {
	app := findGeminiDesktopApp(exeHint)
	if app == "" {
		return fmt.Errorf("未找到 Gemini 桌面端应用（可用 -gemini-exe 或 GEMINI_DESKTOP_APP 指定 Gemini.app 路径）")
	}
	cmd := exec.Command("/usr/bin/open", "-a", app)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("启动 Gemini 桌面端失败: %w (%s)", err, msg)
		}
		return fmt.Errorf("启动 Gemini 桌面端失败: %w", err)
	}
	debugf("launched Gemini desktop app %s", app)
	return nil
}

// waitForGeminiWindow polls the driver until the Gemini window appears.
func waitForGeminiWindow(ctx context.Context, d UIDriver, timeout time.Duration) (UIStatus, error) {
	deadline := time.Now().Add(timeout)
	for {
		st, err := d.Status(ctx)
		if err == nil && st.Found {
			return st, nil
		}
		if err != nil {
			// Driver Status errors (permission denied, AX framework failure,
			// cancelled context) will not resolve by waiting.
			return UIStatus{}, err
		}
		if time.Now().After(deadline) {
			return UIStatus{}, fmt.Errorf("等待 Gemini 桌面端窗口超时")
		}
		select {
		case <-ctx.Done():
			return UIStatus{}, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}
