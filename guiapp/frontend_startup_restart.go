package guiapp

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Startup relaunch cooldown.
//
// A relaunch is the operator's proven escape from a main window whose WebView
// never loads index.html at all (the injected "正在准备环境" splash stays on
// screen forever, while kill + reopen loads normally). The watchdog performs
// that same relaunch automatically, but a machine whose WebView2 runtime is
// genuinely broken would otherwise relaunch in an endless loop. The marker
// lives beside the WebView profile (same brand-isolated directory as the GPU
// failure marker) and records the last attempt; a fresh marker suppresses
// another relaunch until the cooldown passes or a frontend really loads.
const (
	webviewStartupRestartMarkerName = ".maclaw-webview-startup-restart"
	webviewStartupRestartCooldown   = 10 * time.Minute
)

func webviewStartupRestartMarkerPath(profile string) string {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return ""
	}
	return filepath.Join(profile, webviewStartupRestartMarkerName)
}

// webviewStartupRestartMarkerFresh reports whether a relaunch was attempted
// inside the cooldown window. A marker timestamp further in the future than a
// minute is treated as a clock change, not a fresh attempt.
func webviewStartupRestartMarkerFresh(profile string, now time.Time) bool {
	path := webviewStartupRestartMarkerPath(profile)
	if path == "" {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return false
	}
	at := time.Unix(seconds, 0)
	if at.After(now.Add(time.Minute)) {
		return false
	}
	return now.Sub(at) < webviewStartupRestartCooldown
}

// writeWebviewStartupRestartMarker records an attempt BEFORE the process is
// asked to quit. A failed write returns false: without a durable cooldown the
// watchdog could relaunch until the machine runs out of processes.
func writeWebviewStartupRestartMarker(profile string, now time.Time) bool {
	path := webviewStartupRestartMarkerPath(profile)
	if path == "" {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false
	}
	return os.WriteFile(path, []byte(strconv.FormatInt(now.Unix(), 10)), 0o644) == nil
}

// clearWebviewStartupRestartMarker ends the cooldown once a frontend really
// loaded, so a later unrelated stall gets a fresh relaunch budget.
func clearWebviewStartupRestartMarker(profile string) {
	path := webviewStartupRestartMarkerPath(profile)
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("[startup] clearing relaunch marker %q: %v", path, err)
	}
}
