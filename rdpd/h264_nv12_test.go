//go:build windows

package rdpd

import (
	"testing"
	"unsafe"
)

func TestRGBAToNV12CancelsClearTypeFringes(t *testing.T) {
	// 2x2 block simulating opposing Windows ClearType subpixel edges:
	// left column warm red fringe (255,128,0), right column cool blue fringe (0,128,255).
	rgba := []byte{
		255, 128, 0, 255, 0, 128, 255, 255,
		255, 128, 0, 255, 0, 128, 255, 255,
	}
	nv12 := make([]byte, 2*2*3/2)
	rgbaToNV12Range(rgba, nv12, 2, 2, 0, 2)
	u := int(nv12[4])
	v := int(nv12[5])
	// Box-filtered average is neutral gray (128,128,128) -> U=128, V=128 (zero rainbow).
	if u < 126 || u > 130 || v < 126 || v > 130 {
		t.Fatalf("expected neutral UV (~128,128) after 2x2 box filter, got U=%d V=%d", u, v)
	}
}

func TestIsAV1KeyframeOBU(t *testing.T) {
	// Temporal delimiter (type=2, hasSize=1, size=0) + Sequence Header (type=1, hasSize=1, size=2).
	keyAU := []byte{0x12, 0x00, 0x0A, 0x02, 0x01, 0x02}
	if !isAV1KeyframeOBU(keyAU) {
		t.Fatal("expected AV1 AU with OBU_SEQUENCE_HEADER to be detected as keyframe")
	}
	// Temporal delimiter + OBU_FRAME (type=6, hasSize=1, size=4) whose entropy payload
	// contains 0x08/0x0A bytes that would have triggered a naive byte scan.
	deltaAU := []byte{0x12, 0x00, 0x32, 0x04, 0x08, 0x0A, 0x0C, 0x0E}
	if isAV1KeyframeOBU(deltaAU) {
		t.Fatal("expected AV1 delta AU with 0x08/0x0A payload bytes NOT to be detected as keyframe")
	}
}

func TestWinDevModeWLayout(t *testing.T) {
	var dm winDevModeW
	if got := unsafe.Sizeof(dm); got != 220 {
		t.Fatalf("winDevModeW size = %d, want 220 (Win32 DEVMODEW)", got)
	}
	if got := unsafe.Offsetof(dm.DmPelsWidth); got != 172 {
		t.Fatalf("DmPelsWidth offset = %d, want 172", got)
	}
	if got := unsafe.Offsetof(dm.DmPelsHeight); got != 176 {
		t.Fatalf("DmPelsHeight offset = %d, want 176", got)
	}
}

func TestPickNearestDisplayMode(t *testing.T) {
	modes := []displayModeCandidate{
		{W: 1024, H: 768, Freq: 60},  // 4:3 should be skipped
		{W: 1366, H: 768, Freq: 60},  // closest widescreen to 1280x720
		{W: 1600, H: 900, Freq: 60},
		{W: 1920, H: 1080, Freq: 60},
		{W: 2560, H: 1440, Freq: 60},
		{W: 3840, H: 2160, Freq: 60},
	}
	got, ok := pickNearestDisplayMode(modes, 1280, 720)
	if !ok || got.W != 1366 || got.H != 768 {
		t.Fatalf("expected 1366x768 for missing 1280x720, got %+v ok=%v", got, ok)
	}
	got2, ok2 := pickNearestDisplayMode(modes, 2560, 1440)
	if !ok2 || got2.W != 2560 || got2.H != 1440 {
		t.Fatalf("expected exact 2560x1440, got %+v ok=%v", got2, ok2)
	}
}
