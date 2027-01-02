package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"testing"
)

func TestCropAndEncodeDesktopImageROI(t *testing.T) {
	// 400x200 image: top-left quadrant red, bottom-right quadrant blue.
	full := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			if x >= 200 && y >= 100 {
				full.SetRGBA(x, y, color.RGBA{0, 0, 255, 255})
			} else {
				full.SetRGBA(x, y, color.RGBA{255, 0, 0, 255})
			}
		}
	}
	res, err := cropAndEncodeDesktopImage(full, 400, 200, desktopFrameRequest{
		MaxWidth: 1600,
		Quality:  94,
		Format:   "png",
		CropX:    0.5,
		CropY:    0.5,
		CropW:    0.5,
		CropH:    0.5,
	})
	if err != nil {
		t.Fatalf("cropAndEncodeDesktopImage: %v", err)
	}
	if res.Width != 200 || res.Height != 100 {
		t.Fatalf("crop size=%dx%d, want 200x100", res.Width, res.Height)
	}
	if res.SrcWidth != 400 || res.SrcHeight != 200 {
		t.Fatalf("src size=%dx%d, want 400x200", res.SrcWidth, res.SrcHeight)
	}
	if res.MIME != "image/png" {
		t.Fatalf("mime=%q, want image/png", res.MIME)
	}
	raw, err := base64.StdEncoding.DecodeString(res.JPEGBase64)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	decoded, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("image decode: %v", err)
	}
	r, g, b, _ := decoded.At(50, 50).RGBA()
	if b>>8 < 250 || r>>8 > 5 || g>>8 > 5 {
		t.Fatalf("cropped pixel=(%d,%d,%d), want blue", r>>8, g>>8, b>>8)
	}
}

func TestCropAndEncodeDesktopImageAutoROI(t *testing.T) {
	// Solid UI-like region compresses tiny in PNG -> auto_roi picks lossless image/png.
	uiImg := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			uiImg.SetRGBA(x, y, color.RGBA{245, 245, 245, 255})
		}
	}
	res, err := cropAndEncodeDesktopImage(uiImg, 800, 600, desktopFrameRequest{
		MaxWidth: 1600,
		Quality:  94,
		Format:   "auto_roi",
		CropX:    0.25,
		CropY:    0.25,
		CropW:    0.5,
		CropH:    0.5,
	})
	if err != nil {
		t.Fatalf("auto_roi encode: %v", err)
	}
	if res.MIME != "image/png" {
		t.Fatalf("auto_roi UI MIME=%q, want image/png", res.MIME)
	}
	if res.Width != 400 || res.Height != 300 {
		t.Fatalf("auto_roi size=%dx%d, want 400x300", res.Width, res.Height)
	}
}

func TestCropPrimaryMonitorRect(t *testing.T) {
	// Secondary monitor on the left (-2736,0) + 4K primary at (0,0) -> virtual 6576x2160.
	r, ok := cropPrimaryMonitorRect(6576, 2160, 3840, 2160, -2736, 0)
	if !ok || r != image.Rect(2736, 0, 6576, 2160) {
		t.Fatalf("left-secondary got (%v, %v), want (2736,0)-(6576,2160)", r, ok)
	}
	// Secondary monitor on the right (0,0) -> primary at origin.
	r2, ok2 := cropPrimaryMonitorRect(6576, 2160, 3840, 2160, 0, 0)
	if !ok2 || r2 != image.Rect(0, 0, 3840, 2160) {
		t.Fatalf("right-secondary got (%v, %v), want (0,0)-(3840,2160)", r2, ok2)
	}
	// Single monitor -> no crop needed.
	if _, ok3 := cropPrimaryMonitorRect(3840, 2160, 3840, 2160, 0, 0); ok3 {
		t.Fatal("single monitor should not crop")
	}
}
