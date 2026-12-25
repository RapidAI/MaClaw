package computeruse

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestCtlRequestAndroidApp(t *testing.T) {
	req, err := CtlRequest("android_app", map[string]any{
		"op":      "install",
		"path":    "/home/desktop/work/angry_birds/build/app/outputs/flutter-apk/app-release.apk",
		"package": "com.maclaw.angry_birds",
	}, desktop.Shot{Scale: 1})
	if err != nil {
		t.Fatalf("install err=%v", err)
	}
	if req["op"] != desktop.CtlAndroidApp || req["action"] != desktop.AndroidAppInstall || req["package"] != "com.maclaw.angry_birds" {
		t.Fatalf("unexpected req=%v", req)
	}

	req, err = CtlRequest("android_app", map[string]any{
		"op":       "launch",
		"package":  "com.maclaw.angry_birds",
		"activity": ".MainActivity",
	}, desktop.Shot{Scale: 1})
	if err != nil {
		t.Fatalf("launch err=%v", err)
	}
	if req["action"] != desktop.AndroidAppLaunch || req["activity"] != ".MainActivity" {
		t.Fatalf("unexpected launch req=%v", req)
	}

	req, err = CtlRequest("android_app", map[string]any{"op": "list"}, desktop.Shot{Scale: 1})
	if err != nil || req["action"] != desktop.AndroidAppList {
		t.Fatalf("list req=%v err=%v", req, err)
	}

	if _, err := CtlRequest("android_app", map[string]any{"op": "install", "path": "/home/desktop/work/a.zip"}, desktop.Shot{Scale: 1}); err == nil {
		t.Fatal("expected error for non-apk install path")
	}
	if _, err := CtlRequest("android_app", map[string]any{"op": "launch", "package": "bad;cmd"}, desktop.Shot{Scale: 1}); err == nil {
		t.Fatal("expected error for invalid package")
	}
}
