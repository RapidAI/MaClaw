package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopVocabularyCarriesAndroidApp(t *testing.T) {
	if !desktopActionAllowed("android_app") {
		t.Fatal("android_app is not in the action vocabulary")
	}
	if !desktopAndroidActionAllowed("android_app") {
		t.Fatal("android_app is not allowed on an Android device")
	}
	if desktopPlanActionAllowed("android_app") {
		t.Fatal("android_app must not be a plan-phase action")
	}
}

func TestDesktopAndroidRoundInstallsAndLaunchesAPK(t *testing.T) {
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
		return desktopEndpoint{Display: "127.0.0.1:28450", Device: desktop.BotDesktopTypeAndroidTablet}, nil
	}
	var sent map[string]any
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		sent = request
		return map[string]any{
			"ok":           true,
			"desktop_type": desktop.BotDesktopTypeAndroidTablet,
			"action":       desktop.AndroidAppInstall,
			"path":         "/home/desktop/work/angry_birds/build/app/outputs/flutter-apk/app-release.apk",
			"package":      "com.maclaw.angry_birds",
			"launched":     true,
			"output":       "Success",
		}, nil
	}
	scope := agentruntime.Scope{TenantID: "tenant-android", UserID: "alice::desk::bot_a", InstanceID: "android-bot", RunID: "round-apk"}
	markBotScreen(scope.RunID)

	text, err := operateDesktop(context.Background(), scope, map[string]any{
		"action":  "android_app",
		"op":      "install",
		"path":    "/home/desktop/work/angry_birds/build/app/outputs/flutter-apk/app-release.apk",
		"package": "com.maclaw.angry_birds",
	})
	if err != nil {
		t.Fatalf("android_app err=%v", err)
	}
	if sent == nil || sent["op"] != desktop.CtlAndroidApp || sent["action"] != desktop.AndroidAppInstall {
		t.Fatalf("unexpected sent=%v", sent)
	}
	if !strings.Contains(text, "Android 平板") || !strings.Contains(text, "com.maclaw.angry_birds") {
		t.Fatalf("unexpected text=%q", text)
	}
}

func TestDesktopLinuxRoundRefusesAndroidApp(t *testing.T) {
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
		t.Fatal("android_app reached the control request of a Linux desktop")
		return nil, nil
	}
	scope := agentruntime.Scope{TenantID: "tenant-linux", UserID: "alice", InstanceID: "linux-bot", RunID: "round-linux-apk"}
	markBotScreen(scope.RunID)

	_, err := operateDesktop(context.Background(), scope, map[string]any{
		"action":  "android_app",
		"op":      "launch",
		"package": "com.maclaw.angry_birds",
	})
	if err == nil || !strings.Contains(err.Error(), "Android device") {
		t.Fatalf("err=%v", err)
	}
}

func TestContributePromptIdentifiesAndroidTabletBot(t *testing.T) {
	t.Setenv(desktopCDPEnv, "http://127.0.0.1:9222")
	androidTurn := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{
			Instance: agentservice.Instance{
				ID: "inst-tablet",
				Metadata: map[string]string{
					"hub_bot":                         "1",
					desktop.BotDesktopTypeMetadataKey: desktop.BotDesktopTypeAndroidTablet,
				},
			},
		},
	}
	prompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), androidTurn)
	if err != nil {
		t.Fatalf("ContributePrompt err=%v", err)
	}
	for _, want := range []string{"[Android Device Identity]", "android_tablet", "android_app", "op=install", "NEVER build a Linux desktop binary"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("android prompt missing %q", want)
		}
	}

	linuxTurn := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{
			Instance: agentservice.Instance{
				ID:       "inst-linux",
				Metadata: map[string]string{"hub_bot": "1"},
			},
		},
	}
	linuxPrompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), linuxTurn)
	if err != nil {
		t.Fatalf("linux ContributePrompt err=%v", err)
	}
	if strings.Contains(linuxPrompt, "[Android Device Identity]") {
		t.Fatal("linux bot must not receive Android device identity prompt")
	}
}
