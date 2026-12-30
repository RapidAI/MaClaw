//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// findGeminiDesktopExe locates the installed Gemini for Windows executable.
func findGeminiDesktopExe() string {
	if v := strings.TrimSpace(os.Getenv("GEMINI_DESKTOP_EXE")); v != "" {
		if st, err := os.Stat(v); err == nil && !st.IsDir() {
			return v
		}
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	base := filepath.Join(local, "Google", "Gemini")
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "app-") {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		p := filepath.Join(base, d, "Gemini.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// launchGeminiDesktop starts Gemini for Windows detached from this process.
func launchGeminiDesktop(exe string) error {
	if exe == "" {
		exe = findGeminiDesktopExe()
	}
	if exe == "" {
		return fmt.Errorf("未找到 Gemini 桌面端安装路径（可用 -gemini-exe 或 GEMINI_DESKTOP_EXE 指定）")
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 Gemini 桌面端失败: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// waitForGeminiWindow polls the driver until the Gemini window appears.
func waitForGeminiWindow(ctx context.Context, d UIDriver, timeout time.Duration) (UIStatus, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		st, err := d.Status(ctx)
		if err == nil && st.Found {
			return st, nil
		}
		if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return UIStatus{}, lastErr
			}
			return UIStatus{}, fmt.Errorf("等待 Gemini 桌面端窗口超时")
		}
		select {
		case <-ctx.Done():
			return UIStatus{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
