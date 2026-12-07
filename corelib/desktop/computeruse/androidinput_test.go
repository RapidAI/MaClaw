package computeruse

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The touch a bot makes on its own Android screen travels as one control
// request: the op desktopd answers itself, the inner action, and the
// fields that action needs.
func TestCtlRequestBuildsAnAndroidTap(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input": "tap",
		"x":     120,
		"y":     240,
	}, desktop.Shot{Scale: 1, ScreenWidth: 1920, ScreenHeight: 1200})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["op"] != desktop.CtlAndroidInput {
		t.Fatalf("op=%v", req["op"])
	}
	if req["action"] != desktop.AndroidInputTap {
		t.Fatalf("action=%v", req["action"])
	}
	if req["x"] != 120 || req["y"] != 240 {
		t.Fatalf("x,y=%v,%v", req["x"], req["y"])
	}
}

// The coordinates are pixels of the last screenshot, so they are scaled to
// screen pixels the same way a click is.
func TestCtlRequestScalesAnAndroidTap(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input": "tap",
		"x":     50,
		"y":     25,
	}, desktop.Shot{Scale: 0.5, ScreenWidth: 1920, ScreenHeight: 1200})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["x"] != 100 || req["y"] != 50 {
		t.Fatalf("x,y=%v,%v", req["x"], req["y"])
	}
}

func TestCtlRequestBuildsAnAndroidSwipe(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input":       "swipe",
		"x1":          10,
		"y1":          20,
		"x2":          30,
		"y2":          40,
		"duration_ms": 500,
	}, desktop.Shot{Scale: 1, ScreenWidth: 1920, ScreenHeight: 1200})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["action"] != desktop.AndroidInputSwipe {
		t.Fatalf("action=%v", req["action"])
	}
	if req["x1"] != 10 || req["y1"] != 20 || req["x2"] != 30 || req["y2"] != 40 {
		t.Fatalf("swipe=%v", req)
	}
	if req["duration_ms"] != 500 {
		t.Fatalf("duration=%v", req["duration_ms"])
	}
}

func TestCtlRequestBuildsAnAndroidText(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input": "text",
		"text":  "你好",
	}, desktop.Shot{Scale: 1})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["action"] != desktop.AndroidInputText {
		t.Fatalf("action=%v", req["action"])
	}
	if req["text"] != "你好" {
		t.Fatalf("text=%v", req["text"])
	}
}

// The model writes a key name; desktopd wants the keyevent number.
func TestCtlRequestBuildsAnAndroidKey(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input": "key",
		"key":   "back",
	}, desktop.Shot{Scale: 1})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["action"] != desktop.AndroidInputKey {
		t.Fatalf("action=%v", req["action"])
	}
	if req["code"] != 4 {
		t.Fatalf("code=%v", req["code"])
	}
}

func TestCtlRequestBuildsAnAndroidKeyFromACode(t *testing.T) {
	req, err := CtlRequest("android_input", map[string]any{
		"input": "key",
		"code":  66,
	}, desktop.Shot{Scale: 1})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if req["code"] != 66 {
		t.Fatalf("code=%v", req["code"])
	}
}

// A touch without its action, or without the fields the action needs, is
// refused here: the device would answer with a confusing adb error.
func TestCtlRequestRefusesAnIncompleteAndroidTouch(t *testing.T) {
	cases := []map[string]any{
		{},
		{"input": "tap"},
		{"input": "tap", "x": 10},
		{"input": "swipe", "x1": 10, "y1": 10},
		{"input": "text"},
		{"input": "key", "key": "no-such-key"},
	}
	for _, args := range cases {
		if _, err := CtlRequest("android_input", args, desktop.Shot{Scale: 1}); err == nil {
			t.Fatalf("args %v were accepted", args)
		}
	}
}
