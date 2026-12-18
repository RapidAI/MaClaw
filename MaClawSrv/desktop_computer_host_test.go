package main

import (
	"context"
	"strings"
	"testing"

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
