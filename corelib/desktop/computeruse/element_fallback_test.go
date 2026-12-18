package computeruse

import (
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
	if _, _, err := Run(env, []Step{{Kind: "set_text", ID: 2, Text: "  "}}, true); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 3 || acted[2].Kind != "key" || len(acted[2].Keys) != 1 || acted[2].Keys[0] != "BackSpace" {
		t.Fatalf("empty %#v", acted)
	}
	acted = nil
	if _, _, err := Run(env, []Step{{Kind: "click", ID: 4, Button: 3, Clicks: 1}}, true); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 1 || acted[0].Kind != "click" || acted[0].Button != 3 || acted[0].Clicks != 1 || !acted[0].ScreenPixels || acted[0].X != 120 {
		t.Fatalf("right click %#v", acted)
	}
}
