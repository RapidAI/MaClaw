//go:build linux && cgo

package rdpd

import (
	"os"
	"testing"
)

func TestX11ShmX264CaptureLive(t *testing.T) {
	disp := os.Getenv("MRDP_LIVE_DISPLAY")
	if disp == "" {
		t.Skip("set MRDP_LIVE_DISPLAY (e.g. :99) to run live XShm+libx264 test")
	}
	w, h, hasRR, err := X11Probe(disp)
	if err != nil {
		t.Fatalf("X11Probe(%s): %v", disp, err)
	}
	t.Logf("probed %s: %dx%d xrandr=%v", disp, w, h, hasRR)

	capObj, err := OpenX11ShmX264Capture(disp, 15)
	if err != nil {
		t.Fatalf("OpenX11ShmX264Capture: %v", err)
	}
	defer capObj.Close()
	if !capObj.HasShm || !capObj.HasDmg {
		t.Fatalf("expected XShm and XDamage enabled, got shm=%v dmg=%v", capObj.HasShm, capObj.HasDmg)
	}

	nal, isKey, err := capObj.GrabAndEncode(true)
	if err != nil {
		t.Fatalf("GrabAndEncode: %v", err)
	}
	if len(nal) == 0 || !isKey {
		t.Fatalf("expected non-empty IDR Annex B frame, got len=%d key=%v", len(nal), isKey)
	}
	t.Logf("captured & encoded IDR frame: %d bytes (first 4 bytes: % x)", len(nal), nal[:4])
}
