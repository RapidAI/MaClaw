package desktopd

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestBinderFSMountedReadsTheMountTable(t *testing.T) {
	mounts := "sysfs /sys sysfs rw 0 0\nnone /dev/binderfs binder rw,relatime 0 0\n"
	if !binderFSMounted(mounts, "/dev/binderfs") {
		t.Fatal("the binderfs mount was not found")
	}
	if binderFSMounted(mounts, "/dev/other") {
		t.Fatal("a binderfs was reported at a path it is not mounted on")
	}
	if binderFSMounted("none /dev/binderfs tmpfs rw 0 0\n", "/dev/binderfs") {
		t.Fatal("another filesystem was read as a binderfs")
	}
}

// A present host binderfs is the only instance Android containers bind.
// ensureBinderFS must not mount a second instance for one container: that
// path is not in the recreate check, and swapping the bind stops a running
// phone. The shared mount stays until a maintenance rebuild.
func TestEnsureBinderFSKeepsTheSharedHostInstance(t *testing.T) {
	mounts := "none " + binderFSPath + " binder rw,relatime 0 0\n"
	if !binderFSMounted(mounts, binderFSPath) {
		t.Fatal("the shared host binderfs was not recognized")
	}
	previous := binderFSMountsFile
	path := t.TempDir() + "/mounts"
	if err := os.WriteFile(path, []byte(mounts), 0o600); err != nil {
		t.Fatal(err)
	}
	binderFSMountsFile = path
	t.Cleanup(func() { binderFSMountsFile = previous })

	var ran []string
	svc := &Service{RunHost: func(ctx context.Context, args ...string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		return "", nil
	}}
	got, err := svc.ensureBinderFS(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != binderFSPath {
		t.Fatalf("ensureBinderFS returned %q, want the shared %s", got, binderFSPath)
	}
	if len(ran) != 0 {
		t.Fatalf("a present binderfs was mounted again: %v", ran)
	}
}

// The shared host binderfs is not a recreate reason. A running phone whose
// device, image, adb port, and GPU still match must keep its container even
// though every container bind-mounts that one host instance. Per-container
// binderfs would need a new mount, and that mount can only land at create.
func TestSharedBinderFSDoesNotRecreate(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID:    "tenant",
		DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
	})
	if err != nil {
		t.Fatal(err)
	}
	current := redroidState{
		Exists:      true,
		Running:     true,
		Image:       resolved.Spec.Image,
		Device:      string(resolved.Kind),
		Orientation: string(resolved.Orient),
		ADBPort:     strconv.Itoa(resolved.ADBPort),
		GPUMode:     redroidGPUModeGuest,
	}
	if reason := redroidRecreateReason(current, resolved, redroidGPUChoice{Mode: redroidGPUModeGuest}); reason != "" {
		t.Fatalf("shared binderfs recreate reason = %q, want none", reason)
	}
}
