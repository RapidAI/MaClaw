package main

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestDesktopProgramHintDropsAWindowsPathAndExe(t *testing.T) {
	if got := desktopProgramHint(`C:\Windows\System32\notepad.exe`); got != "notepad" {
		t.Fatalf("hint %q", got)
	}
	if got := desktopProgramHint("chrome.exe"); got != "chrome" {
		t.Fatalf("hint %q", got)
	}
}

func TestDesktopWindowsNowKeepsAStringIDAndDropsANumber(t *testing.T) {
	old := desktopRemoteCtl
	desktopRemoteCtl = func(context.Context, string, string, string, map[string]any) (map[string]any, error) {
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"id": "0000000000000011", "title": "无标题 - 记事本", "class": "notepad.exe", "active": true},
			map[string]any{"id": float64(17), "title": "数字", "class": "x", "active": true},
			map[string]any{"id": "0000000000000022", "title": "后台", "class": "cmd.exe", "active": "true"},
		}}, nil
	}
	t.Cleanup(func() { desktopRemoteCtl = old })
	seen, err := desktopWindowsNow(context.Background(), agentruntime.Scope{}, ":gui")
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0].id != "0000000000000011" || !seen[0].active || seen[0].class != "notepad.exe" {
		t.Fatalf("first %#v", seen)
	}
	if seen[1].id != "0000000000000022" || seen[1].active {
		t.Fatalf("string active was treated as foreground: %#v", seen[1])
	}
}

func TestHostRaisePrefersTheTopNewWindowAndSkipsABrowser(t *testing.T) {
	oldCtl := desktopRemoteCtl
	phase := 0
	activated := ""
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		switch request["op"] {
		case "windows":
			if phase == 0 {
				return map[string]any{"ok": true, "windows": []any{
					map[string]any{"id": "bottom", "title": "下面", "class": "notepad.exe", "active": false},
					map[string]any{"id": "top", "title": "上面", "class": "notepad.exe", "active": false},
				}}, nil
			}
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"id": "note", "title": "记事本", "class": "notepad.exe", "active": false},
				map[string]any{"id": "edge", "title": "Edge", "class": "msedge", "active": false},
			}}, nil
		case "window":
			activated, _ = request["id"].(string)
			return map[string]any{"ok": true}, nil
		default:
			return map[string]any{"ok": false, "error": "unexpected"}, nil
		}
	}
	t.Cleanup(func() { desktopRemoteCtl = oldCtl })
	if note := desktopRaiseNewWindow(context.Background(), agentruntime.Scope{}, ":gui", map[string]bool{}, "notepad"); activated != "top" {
		t.Fatalf("activated %q note %q", activated, note)
	}
	phase = 1
	activated = ""
	if note := desktopRaiseNewWindow(context.Background(), agentruntime.Scope{}, ":gui", map[string]bool{"old": true}, "notepad"); activated != "note" {
		t.Fatalf("browser was raised: %q note %q", activated, note)
	}
}

func TestHostRaiseActivatesAnExistingClassWithoutTheFullWait(t *testing.T) {
	oldWait, oldPoll, oldCtl := desktopRaiseWait, desktopRaisePoll, desktopRemoteCtl
	desktopRaiseWait = 2 * time.Second
	desktopRaisePoll = time.Millisecond
	lists := 0
	activated := ""
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		switch request["op"] {
		case "windows":
			lists++
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"id": "aa", "title": "无标题 - 记事本", "class": "notepad.exe", "active": false},
			}}, nil
		case "window":
			activated, _ = request["id"].(string)
			return map[string]any{"ok": true}, nil
		default:
			return map[string]any{"ok": false, "error": "unexpected"}, nil
		}
	}
	t.Cleanup(func() {
		desktopRaiseWait, desktopRaisePoll, desktopRemoteCtl = oldWait, oldPoll, oldCtl
	})
	note := desktopRaiseNewWindow(context.Background(), agentruntime.Scope{}, ":gui", map[string]bool{"aa": true}, "notepad")
	if activated != "aa" {
		t.Fatalf("activated %q note %q", activated, note)
	}
	if lists > 3 {
		t.Fatalf("window lists %d, host should not wait out the deadline", lists)
	}
}

func TestCloudRaiseStillWaitsForANewWindow(t *testing.T) {
	oldWait, oldPoll, oldCtl := desktopRaiseWait, desktopRaisePoll, desktopRemoteCtl
	desktopRaiseWait = 40 * time.Millisecond
	desktopRaisePoll = 10 * time.Millisecond
	lists := 0
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] == "windows" {
			lists++
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"id": "aa", "title": "gedit", "class": "gedit", "active": true},
			}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	t.Cleanup(func() {
		desktopRaiseWait, desktopRaisePoll, desktopRemoteCtl = oldWait, oldPoll, oldCtl
	})
	_ = desktopRaiseNewWindow(context.Background(), agentruntime.Scope{}, ":20", map[string]bool{"aa": true}, "gedit")
	if lists < 2 {
		t.Fatalf("cloud lists %d, want the full wait", lists)
	}
}
