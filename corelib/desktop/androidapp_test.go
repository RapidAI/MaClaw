package desktop

import (
	"strings"
	"testing"
)

func TestAndroidAppValidationAndADBArgs(t *testing.T) {
	if !ValidCtlOp(CtlAndroidApp) {
		t.Fatalf("%q must be a valid ctl op", CtlAndroidApp)
	}
	if !IsCtlBotOp(CtlAndroidApp) {
		t.Fatalf("%q must be a bot ctl op", CtlAndroidApp)
	}
	if !IsCtlHubOnlyOp(CtlAndroidApp) {
		t.Fatalf("%q must be a hub-only ctl op", CtlAndroidApp)
	}

	if !ValidAndroidPackageName("com.maclaw.angry_birds") {
		t.Fatal("expected valid package name")
	}
	for _, bad := range []string{"", "singleword", "com.bad;rm", "-flag", "com..empty"} {
		if ValidAndroidPackageName(bad) {
			t.Fatalf("expected invalid package %q", bad)
		}
	}

	if _, err := ValidateAndroidAPKPath("/home/desktop/work/app-release.apk"); err != nil {
		t.Fatalf("valid apk path rejected: %v", err)
	}
	if _, err := ValidateAndroidAPKPath("/home/desktop/work/app-release.zip"); err == nil {
		t.Fatal("non-apk path should be rejected")
	}

	inst, err := AndroidAppInstallADBArgs(28450, "/tmp/app.apk")
	if err != nil {
		t.Fatalf("install args err=%v", err)
	}
	if got := strings.Join(inst, " "); got != "adb -s 127.0.0.1:28450 install -r -d /tmp/app.apk" {
		t.Fatalf("install args=%q", got)
	}

	launch, err := AndroidAppLaunchADBArgs(28450, "com.maclaw.angry_birds", "")
	if err != nil {
		t.Fatalf("launch args err=%v", err)
	}
	if got := strings.Join(launch, " "); !strings.Contains(got, "monkey -p com.maclaw.angry_birds") {
		t.Fatalf("launch args=%q", got)
	}

	launchAct, err := AndroidAppLaunchADBArgs(28450, "com.maclaw.angry_birds", ".MainActivity")
	if err != nil {
		t.Fatalf("launch activity args err=%v", err)
	}
	if got := strings.Join(launchAct, " "); got != "adb -s 127.0.0.1:28450 shell am start -n com.maclaw.angry_birds/.MainActivity" {
		t.Fatalf("launch activity args=%q", got)
	}

	stop, err := AndroidAppStopADBArgs(28450, "com.maclaw.angry_birds")
	if err != nil {
		t.Fatalf("stop args err=%v", err)
	}
	if got := strings.Join(stop, " "); got != "adb -s 127.0.0.1:28450 shell am force-stop com.maclaw.angry_birds" {
		t.Fatalf("stop args=%q", got)
	}
}
