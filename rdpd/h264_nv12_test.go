//go:build windows

package rdpd

import "testing"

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
