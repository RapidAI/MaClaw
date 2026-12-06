package desktop

import (
	"strings"
	"testing"
)

func TestFDroidADBArgs(t *testing.T) {
	path := FDroidPackagePathADBArgs(23456)
	if got := strings.Join(path, " "); got != "adb -s 127.0.0.1:23456 shell pm path org.fdroid.fdroid" {
		t.Fatalf("pm path: %s", got)
	}
	list := FDroidPackageListADBArgs(23456)
	if got := strings.Join(list, " "); got != "adb -s 127.0.0.1:23456 shell pm list packages org.fdroid.fdroid" {
		t.Fatalf("pm list packages: %s", got)
	}
	ver := FDroidVersionCodeADBArgs(23456)
	if got := strings.Join(ver, " "); got != "adb -s 127.0.0.1:23456 shell dumpsys package org.fdroid.fdroid" {
		t.Fatalf("dumpsys: %s", got)
	}
	inst, err := FDroidInstallADBArgs(23456, `C:\cache\F-Droid.apk`)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(inst, " "); got != `adb -s 127.0.0.1:23456 install -r C:\cache\F-Droid.apk` {
		t.Fatalf("install: %s", got)
	}
}

func TestFDroidInstallADBArgsRejectsDangerousPath(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"-r",
		"/tmp/evil\napk",
		"/tmp/evil\rapk",
		"/tmp/evil\x00.apk",
	}
	for _, p := range bad {
		if _, err := FDroidInstallADBArgs(23456, p); err == nil {
			t.Fatalf("accepted dangerous path %q", p)
		}
	}
	// Spaces are allowed: the runner is argv, not a shell.
	if _, err := FDroidInstallADBArgs(23456, `C:\Program Data\F-Droid.apk`); err != nil {
		t.Fatal(err)
	}
	if _, err := FDroidInstallADBArgs(23456, `C:relative\F-Droid.apk`); err == nil {
		t.Fatal("drive-relative path accepted")
	}
	if _, err := FDroidInstallADBArgs(23456, `C:\cache\..\evil.apk`); err == nil {
		t.Fatal("unclean path accepted")
	}
}

func TestParseFDroidPackagePresent(t *testing.T) {
	if !ParseFDroidPackagePresent("package:/data/app/org.fdroid.fdroid/base.apk\n") {
		t.Fatal("installed path rejected")
	}
	if ParseFDroidPackagePresent("") || ParseFDroidPackagePresent("Error: package not found\n") {
		t.Fatal("missing package treated as present")
	}
	if ParseFDroidPackagePresent("package:\n") {
		t.Fatal("empty package path treated as present")
	}
}

func TestParseFDroidVersionCode(t *testing.T) {
	out := "    versionCode=2000053 minSdk=21 targetSdk=34\n"
	n, ok := ParseFDroidVersionCode(out)
	if !ok || n != 2000053 {
		t.Fatalf("got %d ok=%v", n, ok)
	}
	if _, ok := ParseFDroidVersionCode("versionCode=100\n"); ok {
		t.Fatal("row without minSdk must not count as the installed client")
	}
	if _, ok := ParseFDroidVersionCode("versionCode=null minSdk=21\n    versionCode=999 targetSdk=34"); ok {
		t.Fatal("hidden-api row must not win")
	}
	if _, ok := ParseFDroidVersionCode("no version here"); ok {
		t.Fatal("missing version parsed")
	}
	if _, ok := ParseFDroidVersionCode("versionCode=abc"); ok {
		t.Fatal("non-numeric version parsed")
	}
}

func TestFDroidPins(t *testing.T) {
	if FDroidPackage != "org.fdroid.fdroid" {
		t.Fatal(FDroidPackage)
	}
	if FDroidMinVersionCode != 2000053 {
		t.Fatal(FDroidMinVersionCode)
	}
	if FDroidAPKURL != "https://f-droid.org/F-Droid.apk" {
		t.Fatal(FDroidAPKURL)
	}
	if FDroidAPKSHA256 != "dac55a0d17b1edf7e7286b48cfbd70c7c52fbb32a00af062c68830a437c47959" {
		t.Fatal(FDroidAPKSHA256)
	}
}
