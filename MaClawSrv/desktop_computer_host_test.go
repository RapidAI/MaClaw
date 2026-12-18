package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

func TestHostWindowClassReadsTheWindowList(t *testing.T) {
	oldCtl, oldApp := desktopRemoteCtl, desktopRemoteApp
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] != "windows" {
			t.Fatalf("class read used %v", request["op"])
		}
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"class": "notepad.exe", "active": true},
		}}, nil
	}
	desktopRemoteApp = func(context.Context, string, string, string, []string) (string, error) {
		t.Fatal("host class read called xdotool")
		return "", nil
	}
	t.Cleanup(func() {
		desktopRemoteCtl = oldCtl
		desktopRemoteApp = oldApp
	})
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host"}, ":gui", &desktopFrame{}, nil, nil, nil, true)
	if got := env.WindowClass(); got != "notepad.exe" {
		t.Fatalf("class %q", got)
	}
}

func TestHostActSendsAStepAndAnEmptyClassDoesNotDemandAProbe(t *testing.T) {
	oldCtl, oldApp := desktopRemoteCtl, desktopRemoteApp
	var ops []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		ops = append(ops, request["op"].(string))
		if request["op"] == "windows" {
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"class": "", "active": true},
			}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	desktopRemoteApp = func(_ context.Context, _, _, _ string, args []string) (string, error) {
		t.Fatalf("xdotool %v", args)
		return "", nil
	}
	t.Cleanup(func() {
		desktopRemoteCtl = oldCtl
		desktopRemoteApp = oldApp
	})
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-act"}, ":gui", &desktopFrame{}, nil, nil, nil, true)
	env.StructureFirst = true
	steps, err := computeruse.ParseSteps([]any{
		map[string]any{"action": "left_click", "coordinate": []any{10.0, 20.0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, runErr := computeruse.Run(env, steps, true)
	if runErr != nil {
		t.Fatal(runErr)
	}
	if strings.Contains(strings.Join(ops, " "), "mousemove") {
		t.Fatalf("ops %v", ops)
	}
	if len(ops) < 2 || ops[0] != "windows" || ops[1] != "computer_step" {
		t.Fatalf("ops %v", ops)
	}
}

func TestHostComputerAndLegacyAppRunSendSteps(t *testing.T) {
	oldSession, oldCtl, oldApp, oldShot, oldWait := desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopRemoteShot, desktopAppWait
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{HostKind: "gui", Display: ":gui"}, nil
	}
	var kinds []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] == "computer_step" {
			kinds = append(kinds, fmt.Sprint(request["kind"]))
			if request["kind"] == "type" && request["text"] != "hello" {
				t.Fatalf("type body %#v", request)
			}
		}
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"class": "", "active": true},
		}}, nil
	}
	desktopRemoteApp = func(_ context.Context, _, _, _ string, args []string) (string, error) {
		t.Fatalf("xdotool %v", args)
		return "", nil
	}
	desktopRemoteShot = func(context.Context, string, string, string, desktop.ShotOptions) (desktop.Shot, error) {
		return desktop.Shot{Data: desktopTestPNG(t, 4, 4, false), MIME: "image/png", Scale: 1, ImageWidth: 4, ImageHeight: 4}, nil
	}
	desktopAppWait = func(context.Context, time.Duration) {}
	t.Cleanup(func() {
		desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopRemoteShot, desktopAppWait = oldSession, oldCtl, oldApp, oldShot, oldWait
	})
	scope := agentruntime.Scope{TenantID: "t", UserID: "host-entry"}
	text, err := operateDesktop(context.Background(), scope, map[string]any{
		"action": "computer",
		"actions": []any{
			map[string]any{"action": "type", "text": "hello"},
		},
	})
	if err != nil || strings.Contains(text, "no browser") || strings.Contains(text, "未生效") {
		t.Fatalf("computer text=%q err=%v", text, err)
	}
	if len(kinds) != 1 || kinds[0] != "type" {
		t.Fatalf("computer kinds %v", kinds)
	}
	kinds = nil
	runScope := agentruntime.Scope{TenantID: "t", UserID: "host-legacy-run"}
	text, err = operateDesktop(context.Background(), runScope, map[string]any{
		"action": "app_run",
		"steps":  []any{map[string]any{"action": "click", "x": 4, "y": 5}},
	})
	if err != nil || strings.Contains(text, "no browser") {
		t.Fatalf("app_run text=%q err=%v", text, err)
	}
	if len(kinds) != 1 || kinds[0] != "click" {
		t.Fatalf("app_run kinds %v", kinds)
	}
}

func TestHostAppListReadsTheWindowList(t *testing.T) {
	oldSession, oldCtl, oldApp, oldPages := desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopOpenPages
	host := true
	var ops []string
	var argv []string
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		if host {
			return desktopEndpoint{HostKind: "gui", Display: ":gui"}, nil
		}
		return desktopEndpoint{CDP: "http://10.0.0.8:9222", Display: ":20"}, nil
	}
	desktopRemoteCtl = func(_ context.Context, _, _, display string, request map[string]any) (map[string]any, error) {
		ops = append(ops, display+" "+fmt.Sprint(request["op"]))
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"id": "0000000000000011", "title": "记事本", "class": "notepad.exe", "pid": float64(4), "x": float64(10), "y": float64(20), "width": float64(800), "height": float64(600), "active": true},
		}}, nil
	}
	desktopRemoteApp = func(_ context.Context, _, _, _ string, args []string) (string, error) {
		argv = append(argv, strings.Join(args, " "))
		return "Notes", nil
	}
	desktopOpenPages = func(string, string) string { return "" }
	t.Cleanup(func() {
		desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopOpenPages = oldSession, oldCtl, oldApp, oldPages
	})
	scope := agentruntime.Scope{TenantID: "t", UserID: "host-app-list"}
	text, err := operateDesktop(context.Background(), scope, map[string]any{"action": "app_list"})
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) != 0 || len(ops) != 1 || ops[0] != ":gui windows" {
		t.Fatalf("ops %v argv %v", ops, argv)
	}
	if !strings.Contains(text, "记事本") || !strings.Contains(text, "notepad.exe") || !strings.Contains(text, "1 window(s)") {
		t.Fatalf("text %s", text)
	}
	host = false
	ops = nil
	text, err = operateDesktop(context.Background(), scope, map[string]any{"action": "app_list"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 0 || len(argv) != 1 || !strings.Contains(argv[0], "search") {
		t.Fatalf("cloud ops %v argv %v text %s", ops, argv, text)
	}
}

func TestHostPlainShotKeepsTheDisplayRectangle(t *testing.T) {
	old := desktopRemoteShot
	desktopRemoteShot = func(context.Context, string, string, string, desktop.ShotOptions) (desktop.Shot, error) {
		return desktop.Shot{
			Data: desktopTestPNG(t, 8, 8, false), MIME: "image/png",
			Scale: 1, Region: desktop.ShotRegion{X: 1920, Y: 0, Width: 1920, Height: 1080},
			ScreenWidth: 3840, ScreenHeight: 1080, ImageWidth: 8, ImageHeight: 8,
		}, nil
	}
	t.Cleanup(func() { desktopRemoteShot = old })
	scope := agentruntime.Scope{TenantID: "t", UserID: "host-plain-shot"}
	text, shot, err := desktopCaptureShot(context.Background(), scope, ":gui", "", desktop.ShotOptions{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if shot.Region.X != 1920 || shot.Scale != 1 {
		t.Fatalf("returned shot %+v", shot.Region)
	}
	if !strings.Contains(text, "region x=1920 y=0 1920x1080") {
		t.Fatalf("text %s", text)
	}
	kept, _ := desktopFrameFor(scope, ":gui").get()
	if kept.Region.X != 1920 || kept.Region.Width != 1920 || kept.Scale != 1 {
		t.Fatalf("stored frame %+v scale %v", kept.Region, kept.Scale)
	}
	other, _ := desktopFrameFor(scope, ":20").get()
	if other.Region.X != 0 || other.Region.Width != 0 {
		t.Fatalf("cloud frame took the host rectangle: %+v", other.Region)
	}
}

func TestHostClickUsesScreenPixelsAndOmitsAMissingCoordinate(t *testing.T) {
	oldCtl := desktopRemoteCtl
	var requests []map[string]any
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		copied := map[string]any{}
		for k, v := range request {
			copied[k] = v
		}
		requests = append(requests, copied)
		if request["op"] == "windows" {
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"class": "", "active": true},
			}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	t.Cleanup(func() { desktopRemoteCtl = oldCtl })
	frame := &desktopFrame{}
	frame.set(desktop.Shot{
		Scale: 1, Region: desktop.ShotRegion{X: 1920, Y: 0, Width: 1920, Height: 1080},
		ScreenWidth: 3840, ScreenHeight: 1080,
	}, desktop.ShotOptions{})
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-pixels"}, ":gui", frame, nil, nil, nil, true)
	steps, err := computeruse.ParseSteps([]any{
		map[string]any{"action": "left_click", "coordinate": []any{10.0, 20.0}},
		map[string]any{"action": "left_click"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, runErr := computeruse.Run(env, steps, true); runErr != nil {
		t.Fatal(runErr)
	}
	var clicks []map[string]any
	for _, req := range requests {
		if req["kind"] == "click" {
			clicks = append(clicks, req)
		}
	}
	if len(clicks) != 2 {
		t.Fatalf("clicks %#v", requests)
	}
	if clicks[0]["x"] != 1930 || clicks[0]["y"] != 20 {
		t.Fatalf("screen pixels %#v", clicks[0])
	}
	if _, sent := clicks[1]["x"]; sent {
		t.Fatalf("a click without a coordinate sent x: %#v", clicks[1])
	}
	if _, sent := clicks[1]["y"]; sent {
		t.Fatalf("a click without a coordinate sent y: %#v", clicks[1])
	}
}

func TestHostClassRefusesABareClickAndABrowserElement(t *testing.T) {
	oldCtl := desktopRemoteCtl
	class := "notepad.exe"
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] == "computer_step" {
			t.Fatalf("refused batch still sent %#v", request)
		}
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"class": class, "active": true},
		}}, nil
	}
	t.Cleanup(func() { desktopRemoteCtl = oldCtl })
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-class"}, ":gui", &desktopFrame{}, nil, nil, nil, true)
	env.StructureFirst = true
	bare, err := computeruse.ParseSteps([]any{
		map[string]any{"action": "left_click", "coordinate": []any{10.0, 20.0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, runErr := computeruse.Run(env, bare, true); runErr == nil || !strings.Contains(runErr.Error(), computeruse.ProbeFirst) {
		t.Fatalf("bare click %v", runErr)
	}
	class = "chrome"
	named, err := computeruse.ParseSteps([]any{
		map[string]any{"action": "left_click", "id": 2.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, runErr := computeruse.Run(env, named, true); runErr == nil || !strings.Contains(runErr.Error(), computeruse.BrowserNoPixel) {
		t.Fatalf("browser element %v", runErr)
	}
}

func TestHostPasteAndPageUpStayKeySteps(t *testing.T) {
	oldCtl, oldApp := desktopRemoteCtl, desktopRemoteApp
	var requests []map[string]any
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		copied := map[string]any{}
		for k, v := range request {
			copied[k] = v
		}
		requests = append(requests, copied)
		if request["op"] == "windows" {
			return map[string]any{"ok": true, "windows": []any{
				map[string]any{"class": "notepad.exe", "active": true},
			}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	desktopRemoteApp = func(_ context.Context, _, _, _ string, args []string) (string, error) {
		t.Fatalf("xdotool %v", args)
		return "", nil
	}
	t.Cleanup(func() {
		desktopRemoteCtl = oldCtl
		desktopRemoteApp = oldApp
	})
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-keys"}, ":gui", &desktopFrame{}, nil, nil, nil, true)
	steps, err := computeruse.ParseSteps([]any{
		map[string]any{"action": "paste", "text": "hi"},
		map[string]any{"action": "key", "text": "Page_Up"},
		map[string]any{"action": "left_click", "coordinate": []any{4.0, 5.0}, "text": "ctrl"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, runErr := computeruse.Run(env, steps, true); runErr != nil {
		t.Fatal(runErr)
	}
	var paste, page bool
	var sawModifiedClick bool
	for _, req := range requests {
		if req["op"] != "computer_step" {
			continue
		}
		keys, _ := req["keys"].([]string)
		switch req["kind"] {
		case "key":
			if len(keys) == 1 && keys[0] == "ctrl+v" {
				paste = true
			}
			if len(keys) == 1 && keys[0] == "Page_Up" {
				page = true
			}
		case "click":
			mods, _ := req["modifiers"].([]string)
			if len(mods) == 1 && mods[0] == "ctrl" {
				sawModifiedClick = true
			}
		}
	}
	if !paste || !page || !sawModifiedClick {
		t.Fatalf("requests %#v", requests)
	}
}

func TestHostScreenInfoNamesThePictureNotTheFarEdge(t *testing.T) {
	oldSession, oldCtl := desktopRemoteSession, desktopRemoteCtl
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{HostKind: "gui", Display: ":gui"}, nil
	}
	desktopRemoteCtl = func(context.Context, string, string, string, map[string]any) (map[string]any, error) {
		return map[string]any{
			"ok": true, "width": 3840, "height": 1920,
			"image_width": 1080, "image_height": 1920, "scale": 1,
			"device_name": "computer", "orientation": "portrait", "orientation_name": "竖屏",
			"region": map[string]any{"x": 1920, "y": 0, "width": 1080, "height": 1920},
		}, nil
	}
	t.Cleanup(func() {
		desktopRemoteSession, desktopRemoteCtl = oldSession, oldCtl
	})
	text, err := operateDesktop(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-screen-info"}, map[string]any{"action": "screen_info"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Screen image 1080x1920, region x=1920 y=0 1080x1920.") || strings.Contains(text, "Screen 3840x1920") {
		t.Fatalf("screen text %q", text)
	}
}

func TestHostCursorPositionIsConvertedOnceFromScreenPixels(t *testing.T) {
	oldCtl := desktopRemoteCtl
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] != "computer_step" || request["kind"] != "cursor_position" {
			t.Fatalf("request %#v", request)
		}
		if _, ok := request["x"]; ok {
			t.Fatalf("cursor request carried a coordinate %#v", request)
		}
		return map[string]any{"ok": true, "x": float64(1930), "y": float64(20)}, nil
	}
	t.Cleanup(func() { desktopRemoteCtl = oldCtl })
	frame := &desktopFrame{}
	frame.set(desktop.Shot{
		Scale: 1, Region: desktop.ShotRegion{X: 1920, Y: 0, Width: 1920, Height: 1080},
		ScreenWidth: 3840, ScreenHeight: 1080, ImageWidth: 1920, ImageHeight: 1080,
	}, desktop.ShotOptions{})
	env := desktopComputerEnv(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "host-cursor"}, ":gui", frame, nil, nil, nil, true)
	steps, err := computeruse.ParseSteps([]any{map[string]any{"action": "cursor_position"}})
	if err != nil {
		t.Fatal(err)
	}
	results, _, runErr := computeruse.Run(env, steps, true)
	if runErr != nil || len(results) != 1 {
		t.Fatalf("results %#v err=%v", results, runErr)
	}
	if results[0].Detail != "cursor at (10, 20) in screenshot pixels; screen (1930, 20)" {
		t.Fatalf("detail %q", results[0].Detail)
	}
}
