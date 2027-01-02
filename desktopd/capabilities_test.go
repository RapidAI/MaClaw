package desktopd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// capabilitiesService builds a service with a fixed mount table, so the
// binder answer does not depend on the machine the test runs on.
func capabilitiesService(t *testing.T, dockerRun Runner, hostRun Runner, mounts string) *Service {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mounts")
	if err := os.WriteFile(path, []byte(mounts), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := binderFSMountsFile
	binderFSMountsFile = path
	t.Cleanup(func() { binderFSMountsFile = prev })
	return &Service{Run: dockerRun, RunHost: hostRun, ImageSources: map[string]string{
		DefaultImage:         testSource,
		desktop.RedroidImage: DefaultRedroidImageSource,
		desktop.WindowsImage: DefaultWindowsImageSource,
	}}
}

func TestCapabilitiesNameTheMissingAndroidPrerequisites(t *testing.T) {
	// The Android image is there; only the host prerequisites are not.
	f := newPullDocker(desktop.RedroidImage)
	svc := capabilitiesService(t, f.run, func(context.Context, ...string) (string, error) {
		return "", errors.New("executable file not found in $PATH")
	}, "")
	caps := svc.Capabilities(context.Background())
	if caps.ADB.Available {
		t.Fatalf("a host without adb reported it available: %+v", caps.ADB)
	}
	if caps.Binder.Available {
		t.Fatalf("a host without binderfs reported it available: %+v", caps.Binder)
	}
	for _, item := range caps.DesktopTypes {
		if item.Type != desktop.BotDesktopTypeAndroidPhone {
			continue
		}
		if item.Supported {
			t.Fatal("an Android phone was reported supported without adb")
		}
		if !strings.Contains(item.Reason, "adb") {
			t.Fatalf("the reason does not name the missing adb: %q", item.Reason)
		}
	}
}

func TestCapabilitiesReportAFullyEquippedAndroidHost(t *testing.T) {
	f := newPullDocker(desktop.RedroidImage, DefaultImage, desktop.WindowsImage)
	svc := capabilitiesService(t, f.run, func(context.Context, ...string) (string, error) {
		return "Android Debug Bridge version 1.0.41\nVersion 34.0.5-debian\n", nil
	}, "none /dev/binderfs binder rw,relatime 0 0\n")
	caps := svc.Capabilities(context.Background())
	if !caps.ADB.Available || !caps.Binder.Available {
		t.Fatalf("an equipped host reported missing prerequisites: %+v", caps)
	}
	for _, item := range caps.DesktopTypes {
		if item.Type == desktop.BotDesktopTypeMacOS {
			if item.Supported || !strings.Contains(item.Reason, "arm64") {
				t.Fatalf("macos must stay unsupported unless the daemon is ARM64: %+v", item)
			}
			continue
		}
		if !item.Supported {
			t.Fatalf("%s was reported unsupported on an equipped host: %q", item.Type, item.Reason)
		}
	}
}
