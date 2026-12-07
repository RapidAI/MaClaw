package desktop

import (
	"strings"
	"testing"
)

func redroidResolvedForTest() RedroidResolved {
	return RedroidResolved{
		Spec: RedroidSpec{
			TenantID: "tenant", DesktopUser: "alice::desk::bot_1",
			Image: RedroidImage, Memory: "2g", CPUs: "1", ShmSize: "1g",
		},
		Kind: RedroidDevicePhone, Profile: redroidPhoneProfile, Orient: RedroidPortrait,
		Container: "maclaw-redroid-test", ADBPort: 23456, Volume: "maclaw-redroid-data-test",
		BootWidth: 1080, BootHeight: 2400,
	}
}

func TestRedroidRunArgsBindTheHostBinderFS(t *testing.T) {
	resolved := redroidResolvedForTest()
	resolved.BinderFSPath = RedroidBinderFSPath
	args, err := RedroidRunArgs(resolved, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--mount type=bind,source="+RedroidBinderFSPath+",target="+RedroidBinderFSPath) {
		t.Fatalf("the binderfs bind is missing: %s", joined)
	}
}

func TestRedroidRunArgsWithoutBinderFSBindNothing(t *testing.T) {
	args, err := RedroidRunArgs(redroidResolvedForTest(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), "type=bind") {
		t.Fatalf("a bind mount was added without a binderfs: %v", args)
	}
}

func TestRedroidRunArgsRefuseABinderFSPathWithAComma(t *testing.T) {
	resolved := redroidResolvedForTest()
	resolved.BinderFSPath = "/dev/a,b"
	if _, err := RedroidRunArgs(resolved, "127.0.0.1"); err == nil {
		t.Fatal("a path with a comma was accepted")
	}
}
