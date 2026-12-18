package computeruse

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestElementFallbackUsesActAndKeepsScreenPixels(t *testing.T) {
	var acted []Step
	executed := false
	env := Env{
		Frame: func() (desktop.Shot, desktop.ShotOptions) {
			return desktop.Shot{
				Scale: 1, Region: desktop.ShotRegion{X: 1920, Y: 0, Width: 1920, Height: 1080},
				ScreenWidth: 3840, ScreenHeight: 1080,
			}, desktop.ShotOptions{}
		},
		Exec: func([][]string) (string, error) {
			executed = true
			return "", nil
		},
		Act: func(step Step) (string, error) {
			acted = append(acted, step)
			return "", nil
		},
		Ctl: func(req map[string]any) (map[string]any, error) {
			if req["text"] == "kept" {
				return map[string]any{"ok": true, "method": "value", "role": "Edit", "name": "box"}, nil
			}
			return map[string]any{
				"ok": true, "method": "locate", "role": "Edit", "name": "box",
				"center": []any{float64(120), float64(80)},
			}, nil
		},
	}
	if _, _, err := Run(env, []Step{{Kind: "set_text", ID: 2, Text: "kept"}}, true); err != nil || executed || len(acted) != 0 {
		t.Fatalf("value path err=%v exec=%v acted=%d", err, executed, len(acted))
	}
	acted = nil
	if _, _, err := Run(env, []Step{{Kind: "set_text", ID: 2, Text: "hello --delay"}}, true); err != nil {
		t.Fatal(err)
	}
	if executed || len(acted) != 3 {
		t.Fatalf("exec %v steps %#v", executed, acted)
	}
	click, keys, typed := acted[0], acted[1], acted[2]
	if click.Kind != "click" || !click.ScreenPixels || click.ID != 0 || click.X != 120 || click.Y != 80 || click.Button != 1 {
		t.Fatalf("click %#v", click)
	}
	if keys.Kind != "key" || len(keys.Keys) != 1 || keys.Keys[0] != "ctrl+a" {
		t.Fatalf("keys %#v", keys)
	}
	if typed.Kind != "type" || typed.Text != "hello --delay" || strings.Contains(typed.Text, "--delay 20") {
		t.Fatalf("type %#v", typed)
	}
	acted = nil
	if _, _, err := Run(env, []Step{{Kind: "set_text", ID: 2, Text: ""}}, true); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 3 || acted[2].Kind != "key" || len(acted[2].Keys) != 1 || acted[2].Keys[0] != "BackSpace" {
		t.Fatalf("empty %#v", acted)
	}
	acted = nil
	if _, _, err := Run(env, []Step{{Kind: "set_text", ID: 2, Text: "  "}}, true); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 3 || acted[2].Kind != "type" || acted[2].Text != "  " {
		t.Fatalf("spaces are text, not a clear: %#v", acted)
	}
	var argv [][]string
	execEnv := env
	execEnv.Act = nil
	execEnv.Exec = func(steps [][]string) (string, error) {
		argv = append(argv, steps...)
		return "", nil
	}
	if _, _, err := Run(execEnv, []Step{{Kind: "set_text", ID: 2, Text: "  "}}, true); err != nil {
		t.Fatal(err)
	}
	if len(argv) == 0 {
		t.Fatal("the xdotool fallback ran no command")
	}
	last := argv[len(argv)-1]
	if len(last) != 4 || last[0] != "type" || last[1] != "--delay" || last[2] != "20" || last[3] != "  " {
		t.Fatalf("xdotool fallback argv %#v", argv)
	}
	acted = nil
	if _, _, err := Run(env, []Step{{Kind: "click", ID: 4, Button: 3, Clicks: 1}}, true); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 1 || acted[0].Kind != "click" || acted[0].Button != 3 || acted[0].Clicks != 1 || !acted[0].ScreenPixels || acted[0].X != 120 {
		t.Fatalf("right click %#v", acted)
	}
}

func TestWaitSleepsOnTheServerAndIsNotSentAsAStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	acted := false
	executed := false
	env := Env{
		Ctx: ctx,
		Frame: func() (desktop.Shot, desktop.ShotOptions) {
			return desktop.Shot{Scale: 1}, desktop.ShotOptions{}
		},
		Act: func(Step) (string, error) {
			acted = true
			return "", nil
		},
		Exec: func([][]string) (string, error) {
			executed = true
			return "", nil
		},
	}
	_, _, err := Run(env, []Step{{Kind: "wait", Duration: 30}}, true)
	if err == nil || acted || executed {
		t.Fatalf("err=%v acted=%v executed=%v", err, acted, executed)
	}
}

func TestProbeTextNamesABooleanTruncationAndListsStates(t *testing.T) {
	out := map[string]any{
		"windows":   float64(1),
		"truncated": true,
		"elements": []any{map[string]any{
			"id":     float64(1),
			"role":   "Button",
			"name":   "Save",
			"bounds": []any{float64(1), float64(2), float64(3), float64(4)},
			"states": []any{"Value", "Invoke"},
		}},
	}
	text := ProbeText(out, desktop.Shot{Scale: 1})
	if !strings.Contains(text, "truncated:") || !strings.Contains(text, "[Invoke,Value]") {
		t.Fatalf("text %q", text)
	}
	out["truncated"] = "true"
	plain := ProbeText(out, desktop.Shot{Scale: 1})
	if strings.Contains(plain, "truncated:") {
		t.Fatalf("a string is not the boolean: %q", plain)
	}
}
