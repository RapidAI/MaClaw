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

func TestRedroidRunArgsPassAHostRenderNode(t *testing.T) {
	resolved := redroidResolvedForTest()
	resolved.GPUMode = "host"
	resolved.GPUNode = "/dev/dri/renderD129"
	args, err := RedroidRunArgs(resolved, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--device /dev/dri/renderD129:/dev/dri/renderD129",
		"androidboot.redroid_gpu_mode=host",
		"androidboot.redroid_gpu_node=/dev/dri/renderD129",
		RedroidGPUModeLabel + "=host",
		RedroidGPUNodeLabel + "=/dev/dri/renderD129",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("guest mode stayed in a host argv: %s", joined)
	}
	deviceAt, imageAt := -1, -1
	for i, arg := range args {
		if arg == "--device" {
			deviceAt = i
		}
		if arg == resolved.Spec.Image {
			imageAt = i
		}
	}
	if deviceAt < 0 || imageAt < 0 || deviceAt > imageAt || args[deviceAt+1] != "/dev/dri/renderD129:/dev/dri/renderD129" {
		t.Fatalf("device must be the selected node mapped onto itself, before the image: %v", args)
	}
	if strings.Contains(joined, "renderD128") {
		t.Fatalf("host node fell back to renderD128: %s", joined)
	}
}

func TestRedroidRunArgsRefuseARenderNodeOutsideDRI(t *testing.T) {
	resolved := redroidResolvedForTest()
	resolved.GPUMode = "host"
	for _, node := range []string{"/tmp/renderD128", "/dev/dri/card0", "/dev/dri/../dri/renderD128", "renderD128"} {
		resolved.GPUNode = node
		if _, err := RedroidRunArgs(resolved, "127.0.0.1"); err == nil {
			t.Fatalf("node %q was accepted", node)
		}
	}
}
