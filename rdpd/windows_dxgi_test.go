//go:build windows

package rdpd

import (
	"image"
	"testing"
)

func TestScaleRGBAIfNeeded(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	same, sw, sh := scaleRGBAIfNeeded(src, 0)
	if same != src || sw != 1920 || sh != 1080 {
		t.Fatalf("expected unscaled image, got %dx%d", sw, sh)
	}
	scaled, sw2, sh2 := scaleRGBAIfNeeded(src, 1280)
	if scaled.Bounds().Dx() != 1280 || scaled.Bounds().Dy() != 720 || sw2 != 1920 || sh2 != 1080 {
		t.Fatalf("unexpected scaled result: dst=%dx%d src=%dx%d", scaled.Bounds().Dx(), scaled.Bounds().Dy(), sw2, sh2)
	}
}
