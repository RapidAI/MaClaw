package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The touch is in the vocabulary the model reads: without it there is no
// way for a bot to act on its own tablet.
func TestDesktopVocabularyCarriesTheAndroidTouch(t *testing.T) {
	if !desktopActionAllowed("android_input") {
		t.Fatal("android_input is not in the action vocabulary")
	}
	if !desktopAndroidActionAllowed("android_input") {
		t.Fatal("android_input is not allowed on an Android device")
	}
	if desktopPlanActionAllowed("android_input") {
		t.Fatal("a touch must not be a plan-phase action")
	}
}

// A touch on a phone or tablet goes to that device over adb.
func TestDesktopAndroidRoundTouchesItsOwnScreen(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	previousSession := desktopRemoteSession
	previousCtl := desktopRemoteCtl
	t.Cleanup(func() {
		desktopRemoteSession = previousSession
		desktopRemoteCtl = previousCtl
		resetBotScreens()
	})
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{Display: "127.0.0.1:44714", Device: desktop.BotDesktopTypeAndroidTablet}, nil
	}
	var sent map[string]any
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		sent = request
		return map[string]any{"ok": true, "desktop_type": desktop.BotDesktopTypeAndroidTablet, "action": "tap"}, nil
	}
	scope := agentruntime.Scope{TenantID: "tenant-android", UserID: "alice::desk::bot_a", InstanceID: "android-bot", RunID: "round-touch"}
	markBotScreen(scope.RunID)

	text, err := operateDesktop(context.Background(), scope, map[string]any{
		"action": "android_input", "input": "tap", "x": 120, "y": 240,
	})
	if err != nil {
		t.Fatalf("android_input err=%v", err)
	}
	if sent == nil {
		t.Fatal("the touch never reached the control request")
	}
	if sent["op"] != desktop.CtlAndroidInput {
		t.Fatalf("op=%v", sent["op"])
	}
	if sent["action"] != desktop.AndroidInputTap {
		t.Fatalf("action=%v", sent["action"])
	}
	if sent["x"] != 120 || sent["y"] != 240 {
		t.Fatalf("x,y=%v,%v", sent["x"], sent["y"])
	}
	if !strings.Contains(text, "tap") {
		t.Fatalf("answer %q does not name the action", text)
	}
}

// A touch needs a device. On a Linux desktop it is refused instead of
// falling through to the supervisor, which knows nothing about it.
func TestDesktopLinuxRoundRefusesTheAndroidTouch(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	previousSession := desktopRemoteSession
	previousCtl := desktopRemoteCtl
	t.Cleanup(func() {
		desktopRemoteSession = previousSession
		desktopRemoteCtl = previousCtl
		resetBotScreens()
	})
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{CDP: "http://127.0.0.1:9222/", Display: ":22"}, nil
	}
	desktopRemoteCtl = func(context.Context, string, string, string, map[string]any) (map[string]any, error) {
		t.Fatal("a touch reached the control request of a Linux desktop")
		return nil, nil
	}
	scope := agentruntime.Scope{TenantID: "tenant-linux", UserID: "alice", InstanceID: "linux-bot", RunID: "round-linux-touch"}
	markBotScreen(scope.RunID)

	_, err := operateDesktop(context.Background(), scope, map[string]any{
		"action": "android_input", "input": "tap", "x": 10, "y": 10,
	})
	if err == nil || !strings.Contains(err.Error(), "Android device") {
		t.Fatalf("err=%v", err)
	}
}

// The answer names the device the touch landed on. An answer without a
// device kind must not claim a Linux desktop: a touch can only be on an
// Android one, and telling the model otherwise sends it down the wrong
// path.
func TestDesktopAndroidAnswerNamesTheDevice(t *testing.T) {
	answer := desktopAndroidInputText(map[string]any{
		"ok":           true,
		"action":       desktop.AndroidInputTap,
		"desktop_type": desktop.BotDesktopTypeAndroidTablet,
	})
	if !strings.Contains(answer, "Android 平板") {
		t.Fatalf("answer %q does not name the tablet", answer)
	}
	unknown := desktopAndroidInputText(map[string]any{"ok": true, "action": desktop.AndroidInputTap})
	if strings.Contains(unknown, "Linux") {
		t.Fatalf("answer %q claims a Linux desktop for an Android touch", unknown)
	}
	if !strings.Contains(unknown, "Android") {
		t.Fatalf("answer %q does not name the device", unknown)
	}
}

// The published key list is the table itself: a key name the model cannot
// see is a key name it will never write.
func TestDesktopSchemaNamesEveryAndroidKey(t *testing.T) {
	t.Setenv(desktopCDPEnv, "http://127.0.0.1:9/")
	def := desktopComputerTools(t, map[string]string{"bot_phase": "execute"})
	props := desktopComputerProps(t, def)
	property, _ := props["key"].(map[string]any)
	if property == nil {
		t.Fatal("the key parameter is missing")
	}
	description, _ := property["description"].(string)
	want := "one of " + strings.Join(desktop.AndroidKeyNames(), ", ") + "."
	if !strings.Contains(description, want) {
		t.Fatalf("the key description does not publish the table: %q", description)
	}
}
