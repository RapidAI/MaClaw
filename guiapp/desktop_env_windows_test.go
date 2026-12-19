package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopEnvWindowClassKeepsNotepadAndStripsBrowsers(t *testing.T) {
	if got := desktopEnvWindowClassName(`C:\Windows\notepad.exe`); got != "notepad.exe" {
		t.Fatalf("notepad class %q", got)
	}
	if got := desktopEnvWindowClassName(`C:\Program Files\Google\Chrome\Application\chrome.exe`); got != "chrome" {
		t.Fatalf("chrome class %q", got)
	}
	if got := desktopEnvWindowClassName(`msedge.exe`); got != "msedge" {
		t.Fatalf("edge class %q", got)
	}
	for _, browser := range []string{"chromium.exe", "google-chrome.exe", "microsoft-edge.exe", "firefox-esr.exe"} {
		if got := desktopEnvWindowClassName(browser); got != strings.TrimSuffix(browser, ".exe") {
			t.Fatalf("%s class %q", browser, got)
		}
	}
	if got := desktopEnvWindowClassName(""); got != "" {
		t.Fatalf("empty class %q", got)
	}
}

func TestDesktopEnvWindowsPutsTheTopmostWindowLast(t *testing.T) {
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 0x10, Title: "top", Class: "notepad.exe", PID: 4, X: 1, Y: 2, W: 30, H: 40, Active: true},
			{ID: 0x20, Title: "under", Class: "other.exe", PID: 5, X: 0, Y: 0, W: 8, H: 8, Active: false},
		}
	}
	t.Cleanup(func() { desktopEnvHostWindows = desktopEnvHostWindowsFromOS })
	body := desktopEnvWindowsBody(desktopEnvHostWindows())
	if body["ok"] != true {
		t.Fatalf("ok %#v", body["ok"])
	}
	windows, _ := body["windows"].([]any)
	if len(windows) != 2 {
		t.Fatalf("windows %#v", windows)
	}
	first, _ := windows[0].(map[string]any)
	last, _ := windows[1].(map[string]any)
	if first["id"] != "0000000000000020" || first["active"] != false {
		t.Fatalf("first %#v", first)
	}
	if last["id"] != "0000000000000010" || last["active"] != true || last["width"] != 30 {
		t.Fatalf("last %#v", last)
	}
}

func TestDesktopEnvCtlWindowRefusesAnIDThatIsNotListed(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	activated := false
	origWindows, origActivate := desktopEnvHostWindows, desktopEnvActivateWindow
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{ID: 0x10, Title: "记事本", Class: "notepad.exe"}}
	}
	desktopEnvActivateWindow = func(uint64) error {
		activated = true
		return nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = origWindows
		desktopEnvActivateWindow = origActivate
	})
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWindow, "do": "activate", "id": "0000000000000099"},
	})
	if out["ok"] != false || activated {
		t.Fatalf("response %#v activated %v", out, activated)
	}
}

func TestHostWindowListOmitsThisProcessAndBlockedTitles(t *testing.T) {
	for _, w := range desktopEnvHostWindowsFromOS() {
		if accessibility.WindowOwnedBySelf(w.ID) {
			t.Fatalf("this process is listed: %+v", w)
		}
		if computeruse.TitleBlocked(w.Title) {
			t.Fatalf("blocked title is listed: %+v", w)
		}
	}
}

func TestDesktopEnvCtlFocusOfAClosedNameDoesNotStartAProgram(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	activated := false
	started := ""
	origWindows, origActivate, origStart := desktopEnvHostWindows, desktopEnvActivateWindow, desktopEnvStartProgram
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{ID: 1, Title: "记事本"}}
	}
	desktopEnvActivateWindow = func(uint64) error {
		activated = true
		return nil
	}
	desktopEnvStartProgram = func(program string, _ []string) error {
		started = program
		return nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = origWindows
		desktopEnvActivateWindow = origActivate
		desktopEnvStartProgram = origStart
	})
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "focus", "name": "计算器"},
	})
	if out["ok"] != false || activated || started != "" {
		t.Fatalf("response %#v activated %v started %q", out, activated, started)
	}
}

func TestDesktopEnvCtlFocusRefusesATieAndDoesNotActivate(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	svc.input = &stepRecordingInput{}
	activated := false
	origWindows, origActivate := desktopEnvHostWindows, desktopEnvActivateWindow
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 1, Title: "无标题 - 记事本"},
			{ID: 2, Title: "无标题 - 记事本"},
		}
	}
	desktopEnvActivateWindow = func(uint64) error {
		activated = true
		return nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = origWindows
		desktopEnvActivateWindow = origActivate
	})
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "focus", "name": "记事本"},
	})
	if out["ok"] != false || activated {
		t.Fatalf("response %#v activated %v", out, activated)
	}
}

func TestDesktopEnvCtlWindowRefusesMinimizeMaximizeMoveAndClose(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	activated := false
	origWindows, origActivate := desktopEnvHostWindows, desktopEnvActivateWindow
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{ID: 0x10, Title: "记事本", Class: "notepad.exe"}}
	}
	desktopEnvActivateWindow = func(uint64) error {
		activated = true
		return nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = origWindows
		desktopEnvActivateWindow = origActivate
	})
	for _, do := range []string{"minimize", "maximize", "move", "close"} {
		out := desktopEnvCtlPost(t, svc, map[string]any{
			"user_id": desktopEnvCtlHeld,
			"request": map[string]any{"op": desktop.CtlWindow, "do": do, "id": "0000000000000010"},
		})
		reason, _ := out["error"].(string)
		if out["ok"] != false || activated || !strings.Contains(reason, "cannot") {
			t.Fatalf("%s %#v activated %v", do, out, activated)
		}
	}
}

func TestHostWindowListOmitsHiddenWindows(t *testing.T) {
	if _, ok := desktopEnvHostWindowFromInfo(accessibility.WindowInfo{ID: 0x10, Title: "托盘应用", Visible: false}); ok {
		t.Fatal("hidden window is listed")
	}
	if _, ok := desktopEnvHostWindowFromInfo(accessibility.WindowInfo{ID: 0x10, Title: "记事本", Visible: true}); !ok {
		t.Fatal("visible window is not listed")
	}
	if _, ok := desktopEnvHostWindowFromInfo(accessibility.WindowInfo{Title: "记事本", Visible: true}); ok {
		t.Fatal("window without an id is listed")
	}
}
