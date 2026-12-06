//go:build windows

package guiapp

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// relaunchAfterStuckFrontendStartup is the last-resort recovery for a click
// launch whose WebView never becomes ready (no main-window asset progress for
// the watchdog's restart budget): relaunch the executable, exactly what the
// operator does by hand when the injected "正在准备环境" splash never goes
// away.
//
// Only a process whose data-directory migration and config load finished may
// call this (watchStuckFrontendStartup gates it): an interrupted migration is
// worse than a stuck splash the operator can close. Returns true when the
// relaunch was started and the caller must stop.
func relaunchAfterStuckFrontendStartup(a *App) bool {
	if a == nil || a.ctx == nil || testing.Testing() || a.startupSuperseded.Load() {
		// startupSuperseded means the operator already closed the app while the
		// watchdog was deciding; relaunching here would reopen what they just
		// closed.
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_STARTUP_RESTART"))) {
	case "off", "0", "false", "no", "disable", "disabled":
		bootLog("frontend startup: relaunch disabled by MACLAW_STARTUP_RESTART")
		return false
	}
	profile := defaultWebviewUserDataPath()
	if profile == "" {
		return false
	}
	if webviewStartupRestartMarkerFresh(profile, time.Now()) {
		bootLog("frontend startup: relaunch skipped, a recent attempt is still cooling down (%s)", webviewStartupRestartMarkerName)
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		bootLog("frontend startup: relaunch skipped, executable path unavailable: %v", err)
		return false
	}
	if !writeWebviewStartupRestartMarker(profile, time.Now()) {
		bootLog("frontend startup: relaunch skipped, cooldown marker not writable under %q", profile)
		return false
	}
	if !spawnRelaunchAfterExit(exe, os.Args[1:]) {
		// No relaunch happened, so do not burn the cooldown on it: a manual
		// kill + reopen inside the next 10 minutes should still load.
		clearWebviewStartupRestartMarker(profile)
		bootLog("frontend startup: relaunch helper did not start; leaving the splash for a manual restart")
		return false
	}
	bootLog("frontend startup: relaunching %q after the stuck splash", exe)
	requestAppQuit(a.ctx)
	return true
}

// spawnRelaunchAfterExit starts a detached PowerShell helper that waits for
// this PID to exit before launching the executable again.
//
// Starting the new process immediately would race the single-instance lock:
// it would arrive while this process still owns the mutex, hand its args to
// the dying instance and exit — leaving no app running at all. The helper is
// detached from the app's lifetime, so it survives the quit. The short sleep
// after the wait gives WebView2's msedgewebview2 children time to release the
// user-data folder, or the relaunched process would fail environment creation
// and burn the cooldown window.
func spawnRelaunchAfterExit(exe string, args []string) bool {
	argList := ""
	if len(args) > 0 {
		quoted := make([]string, 0, len(args))
		for _, arg := range args {
			quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", "''")+"'")
		}
		argList = " -ArgumentList @(" + strings.Join(quoted, ", ") + ")"
	}
	script := fmt.Sprintf(
		"$p=%d; Wait-Process -Id $p -Timeout 30 -ErrorAction SilentlyContinue; "+
			"if (-not (Get-Process -Id $p -ErrorAction SilentlyContinue)) { "+
			"Start-Sleep -Milliseconds 2000; "+
			"Start-Process -FilePath '%s' -WorkingDirectory '%s'%s }",
		os.Getpid(), strings.ReplaceAll(exe, "'", "''"), strings.ReplaceAll(filepath.Dir(exe), "'", "''"), argList)
	cmd := exec.Command(powershellExecutable(), "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		log.Printf("[startup] relaunch helper start failed: %v", err)
		return false
	}
	// Nobody waits on the helper: release the process handle now instead of
	// leaving it to the GC.
	_ = cmd.Process.Release()
	return true
}

// powershellExecutable resolves Windows PowerShell from SystemRoot before
// trusting PATH: a GUI process launched from an unusual environment may not
// have %SystemRoot%\System32 on PATH, which is where powershell.exe lives on
// every supported Windows version.
func powershellExecutable() string {
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		candidate := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "powershell.exe"
}
