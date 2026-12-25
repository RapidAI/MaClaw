package desktopd

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestRedroidAppCtlInstallLaunchStopList(t *testing.T) {
	var dockerCalls []string
	var hostCalls []string
	svc := newRedroidViewService()
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		dockerCalls = append(dockerCalls, strings.Join(args, " "))
		return "", nil
	}
	svc.RunHost = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		hostCalls = append(hostCalls, line)
		if strings.Contains(line, "pm list packages -3") {
			return "package:com.maclaw.angry_birds\npackage:com.example.demo\n", nil
		}
		return "Success\n", nil
	}
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	// 1. install + auto-launch
	out, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":      desktop.CtlAndroidApp,
		"action":  desktop.AndroidAppInstall,
		"path":    "/home/desktop/work/app-release.apk",
		"package": "com.maclaw.angry_birds",
	})
	if err != nil {
		t.Fatalf("install err=%v", err)
	}
	if launched, _ := out["launched"].(bool); !launched {
		t.Fatalf("expected launched=true, got %v", out)
	}
	if len(dockerCalls) == 0 || !strings.Contains(dockerCalls[0], "cp -L ") || !strings.Contains(dockerCalls[0], "/home/desktop/work/app-release.apk") {
		t.Fatalf("expected docker cp -L, got %v", dockerCalls)
	}
	joinedHost := strings.Join(hostCalls, "\n")
	if !strings.Contains(joinedHost, "install -r") || !strings.Contains(joinedHost, "monkey -p com.maclaw.angry_birds") {
		t.Fatalf("expected adb install and launch, got:\n%s", joinedHost)
	}

	// 2. list (sorted)
	out, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":     desktop.CtlAndroidApp,
		"action": desktop.AndroidAppList,
	})
	if err != nil {
		t.Fatalf("list err=%v", err)
	}
	pkgs, _ := out["packages"].([]string)
	if len(pkgs) != 2 || pkgs[0] != "com.example.demo" || pkgs[1] != "com.maclaw.angry_birds" {
		t.Fatalf("unexpected sorted packages=%v", pkgs)
	}

	// 3. stop
	_, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":      desktop.CtlAndroidApp,
		"action":  desktop.AndroidAppStop,
		"package": "com.maclaw.angry_birds",
	})
	if err != nil {
		t.Fatalf("stop err=%v", err)
	}
	if !strings.Contains(hostCalls[len(hostCalls)-1], "am force-stop com.maclaw.angry_birds") {
		t.Fatalf("unexpected stop call=%q", hostCalls[len(hostCalls)-1])
	}
}

func TestRedroidAppCtlSurfacesSilentInstallAndLaunchFailures(t *testing.T) {
	svc := newRedroidViewService()
	svc.Run = func(_ context.Context, args ...string) (string, error) { return "", nil }
	svc.RunHost = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "install -r") {
			return "Performing Streamed Install\nadb: failed to install: Failure [INSTALL_FAILED_NO_MATCHING_ABIS: Failed to extract native libraries]", nil
		}
		if strings.Contains(line, "monkey -p") {
			return "** No activities found to run, monkey aborted.", nil
		}
		return "", nil
	}
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	_, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":     desktop.CtlAndroidApp,
		"action": desktop.AndroidAppInstall,
		"path":   "/home/desktop/work/arm-only.apk",
	})
	if err == nil || !strings.Contains(err.Error(), "INSTALL_FAILED_NO_MATCHING_ABIS") || !strings.Contains(err.Error(), "x86_64") {
		t.Fatalf("expected ABI failure with x86_64 hint, got %v", err)
	}

	_, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":      desktop.CtlAndroidApp,
		"action":  desktop.AndroidAppLaunch,
		"package": "com.missing.app",
	})
	if err == nil || !strings.Contains(err.Error(), "No activities found") {
		t.Fatalf("expected monkey launch error, got %v", err)
	}
}
