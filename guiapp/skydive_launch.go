package guiapp

import (
	"fmt"
	"log"
	"strings"
)

// skydiveAppAliases maps common spoken app names (Chinese and English) to
// canonical executable names. Only safe, argument-free desktop app launches
// are allowed — never arbitrary shell commands.
var skydiveAppAliases = map[string]string{
	"word":            "winword.exe",
	"microsoft word":  "winword.exe",
	"微软word":          "winword.exe",
	"word文档":          "winword.exe",
	"winword":         "winword.exe",
	"excel":           "excel.exe",
	"microsoft excel": "excel.exe",
	"excel表格":         "excel.exe",
	"powerpoint":      "powerpnt.exe",
	"microsoft powerpoint": "powerpnt.exe",
	"ppt":             "powerpnt.exe",
	"幻灯片":             "powerpnt.exe",
	"notepad":         "notepad.exe",
	"记事本":             "notepad.exe",
	"记事板":             "notepad.exe",
	"记事版":             "notepad.exe",
	"计事本":             "notepad.exe",
	"calc":            "calc.exe",
	"calculator":      "calc.exe",
	"计算器":             "calc.exe",
	"edge":            "msedge.exe",
	"microsoft edge":  "msedge.exe",
	"浏览器":             "msedge.exe",
	"chrome":          "chrome.exe",
	"google chrome":   "chrome.exe",
	"谷歌浏览器":           "chrome.exe",
	"explorer":        "explorer.exe",
	"文件资源管理器":         "explorer.exe",
	"资源管理器":           "explorer.exe",
	"paint":           "mspaint.exe",
	"画图":              "mspaint.exe",
	"wps":             "wps.exe",
	"微信":              "WeChat.exe",
	"wechat":          "WeChat.exe",
	"钉钉":              "DingTalk.exe",
	"飞书":              "Feishu.exe",
	// Windows built-in UWP/MSIX system apps launched via registered URI schemes
	// (no .exe in App Paths and no Start Menu .lnk).
	"时钟":      "ms-clock:",
	"闹钟":      "ms-clock:",
	"计时器":     "ms-clock:",
	"闹钟和时钟":   "ms-clock:",
	"闹钟与时钟":   "ms-clock:",
	"秒表":      "ms-clock:",
	"clock":   "ms-clock:",
	"timer":   "ms-clock:",
	"alarm":   "ms-clock:",
	"设置":      "ms-settings:",
	"系统设置":    "ms-settings:",
	"settings": "ms-settings:",
	"照片":      "ms-photos:",
	"相机":      "microsoft.windows.camera:",
	"截图工具":    "ms-screenclip:",
	"日历":      "outlookcal:",
	"calendar": "outlookcal:",
	"商店":      "ms-windows-store:",
	"应用商店":    "ms-windows-store:",
	"store":   "ms-windows-store:",
	"终端":      "wt.exe",
	"terminal": "wt.exe",
	"windows terminal": "wt.exe",
	"录音机":     "ms-soundrecorder:",
	"天气":      "bingweather:",
	"便笺":      "ms-stickynotes:",
	"便利贴":     "ms-stickynotes:",
}

// skydiveIsSelfHUDWindow reports whether a foreground window title belongs to
// Skydive's own floating HUD windows (work card / pointer label / paint canvas).
// Automatic diff-wakes must never observe and issue LLM calls against Skydive's
// own overlay.
func skydiveIsSelfHUDWindow(title string) bool {
	lower := strings.ToLower(strings.TrimSpace(title))
	if lower == "" {
		return false
	}
	return strings.HasSuffix(lower, " skydive") ||
		strings.HasSuffix(lower, " skydive label") ||
		strings.HasSuffix(lower, " skydive paint") ||
		lower == "skydive"
}

// skydiveLaunchAppFn is the OS-specific app launcher hook (replaced in tests).
var skydiveLaunchAppFn = skydiveLaunchAppOS

// skydiveLaunchApp brings an already-running window matching appName to the
// foreground, or safely launches the resolved desktop application when no
// matching window is open.
func skydiveLaunchApp(args map[string]interface{}) string {
	app := skydiveArgString(args, "app")
	if app == "" {
		app = skydiveArgString(args, "name")
	}
	if app == "" {
		app = skydiveArgString(args, "title")
	}
	if app == "" {
		return "computer_launch: missing app name"
	}
	// If a window matching the app name is already open, focus it instead of
	// spawning a duplicate instance.
	if out := cuHandleFocus(map[string]interface{}{"window": app, "title": app}); out != "" && !skydiveToolOutFailed(out) {
		return out
	}
	target, err := skydiveLaunchAppFn(app)
	if err != nil {
		log.Printf("[skydive] launch failed app=%q err=%v", app, err)
		return fmt.Sprintf("computer_launch: failed to open %s: %v", app, err)
	}
	log.Printf("[skydive] launched app=%q target=%q", app, target)
	return fmt.Sprintf("computer_launch: launched %s", app)
}

// skydiveFocusOrLaunch runs cuHandleFocus first; if no visible window matches
// (the target app is not open yet) and a safe local executable or Start Menu
// shortcut resolves for that name, it launches the app instead of failing.
func skydiveFocusOrLaunch(args map[string]interface{}) string {
	out := cuHandleFocus(args)
	if out != "" && !skydiveToolOutFailed(out) {
		return out
	}
	if !strings.Contains(strings.ToLower(out), "no visible window") {
		return out
	}
	app := skydiveArgString(args, "window")
	if app == "" {
		app = skydiveArgString(args, "title")
	}
	if app == "" {
		return out
	}
	target, err := skydiveLaunchAppFn(app)
	if err != nil {
		return out
	}
	log.Printf("[skydive] focus fallback launched app=%q target=%q", app, target)
	return fmt.Sprintf("computer_launch: launched %s", app)
}

func skydiveResolveAppAlias(app string) string {
	key := strings.ToLower(strings.TrimSpace(app))
	key = strings.TrimRight(key, "。，、！？…,.!?;；:：")
	return skydiveAppAliases[strings.TrimSpace(key)]
}
