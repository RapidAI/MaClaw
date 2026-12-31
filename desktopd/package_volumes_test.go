package desktopd

import (
	"strings"
	"testing"
)

func TestMRDPVolumeAssetScriptTargets(t *testing.T) {
	usr := mrdpVolumeAssetScript("/usr")
	if !strings.Contains(usr, "libmaclaw_ime.so") || !strings.Contains(usr, "maclaw-ime.conf") || !strings.Contains(usr, "/seed/bin/Xorg") {
		t.Fatalf("unexpected /usr migration script: %s", usr)
	}
	etc := mrdpVolumeAssetScript("/etc")
	if !strings.Contains(etc, "xorg-dummy.conf") || !strings.Contains(etc, "/seed/maclaw") {
		t.Fatalf("unexpected /etc migration script: %s", etc)
	}
	if other := mrdpVolumeAssetScript("/opt"); other != "" {
		t.Fatalf("expected empty script for /opt, got %q", other)
	}
}
