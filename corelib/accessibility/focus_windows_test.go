//go:build windows

package accessibility

import (
	"testing"
	"time"
	"unsafe"
)

func TestGUIThreadInfoMatchesWindowsLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(winGUIThreadInfo{}) != 72 {
		t.Fatalf("GUITHREADINFO size = %d", unsafe.Sizeof(winGUIThreadInfo{}))
	}
}

func TestWindowTextEmptyHandle(t *testing.T) {
	if windowText(0) != "" {
		t.Fatal("a missing window has no caption")
	}
}

func TestConsoleHostClassIsNotAnApplicationFrame(t *testing.T) {
	if !consoleHostClass("ConsoleWindowClass") || !consoleHostClass("PseudoConsoleWindow") {
		t.Fatal("a command prompt is not an application frame")
	}
	if consoleHostClass("Chrome_WidgetWin_0") || consoleHostClass("CASCADIA_HOSTING_WINDOW_CLASS") {
		t.Fatal("an application window and a terminal the person is using stay frames")
	}
}

func TestAppFrameEligibleSkipsToolAndCloakedWindows(t *testing.T) {
	if !appFrameEligible("微信", 0, false) {
		t.Fatal("a hidden main frame is still a frame")
	}
	if appFrameEligible("微信", wsExToolWindow, false) {
		t.Fatal("a tool window is not a frame")
	}
	if appFrameEligible("微信", 0, true) {
		t.Fatal("a cloaked window is not a frame")
	}
	if appFrameEligible("  ", 0, false) {
		t.Fatal("an empty title is not a frame")
	}
}

func TestHiddenFrameNeedsAppActivation(t *testing.T) {
	if !hiddenFrameNeedsAppActivation("蓝信", false, false) {
		t.Fatal("a declared single-instance tray app must use application activation")
	}
	for _, hint := range []string{"记事本", "微信", "unknown application"} {
		if hiddenFrameNeedsAppActivation(hint, false, false) {
			t.Fatalf("undeclared app %q would start another process", hint)
		}
	}
	for _, state := range [][2]bool{{true, false}, {false, true}, {true, true}} {
		if hiddenFrameNeedsAppActivation("蓝信", state[0], state[1]) {
			t.Fatalf("visible/iconic state %v must not start another activation", state)
		}
	}
}

func TestRestoreShowCommandKeepsMaximizedState(t *testing.T) {
	if got := restoreShowCommand(true, false); got != swMaximize {
		t.Fatalf("zoomed restore command = %d, want SW_MAXIMIZE", got)
	}
	if got := restoreShowCommand(false, true); got != swMaximize {
		t.Fatalf("restore-to-maximized command = %d, want SW_MAXIMIZE", got)
	}
	if got := restoreShowCommand(false, false); got != swRestore {
		t.Fatalf("normal restore command = %d, want SW_RESTORE", got)
	}
}

func TestPickFrameUsesAHiddenFrame(t *testing.T) {
	hits := []visibleWindow{
		{title: "Program Manager", visible: true},
		{title: "dist - 文件资源管理器", visible: true},
		{title: "蓝信", visible: false},
	}
	got, ok := pickFrame("蓝信", hits)
	if !ok || got.title != "蓝信" || got.visible {
		t.Fatalf("hidden 蓝信 = %+v ok=%v", got, ok)
	}
	if _, ok := pickFrame("Program Manager", hits); !ok {
		t.Fatal("an ordinary visible title still matches")
	}
}

func TestWaitUntilForegroundForZeroHandleReturnsFalse(t *testing.T) {
	called := false
	if waitUntilForegroundFor(0, focusPollInterval, func() { called = true }) {
		t.Fatal("zero hwnd must never report foreground")
	}
	if called {
		t.Fatal("zero hwnd must bail before running trigger")
	}
}

func TestRestoreForegroundWaitCoversShellAnimation(t *testing.T) {
	if restoreForegroundWait < 300*time.Millisecond {
		t.Fatalf("restoreForegroundWait = %v, too short for DWM restore animation", restoreForegroundWait)
	}
}

func TestSwitchToWindowForegroundZeroHandle(t *testing.T) {
	if switchToWindowForeground(0) {
		t.Fatal("zero hwnd must not attempt SwitchToThisWindow")
	}
}
