package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"math"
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

func TestParseXrandrMonitors(t *testing.T) {
	sample := `Screen 0: minimum 320 x 200, current 4920 x 2160, maximum 16384 x 16384
HDMI-1 connected 1080x1920+-1080+0 left (normal left inverted right x axis y axis)
DP-1 connected primary 3840x2160+0+0 (normal left inverted right x axis y axis)
DP-2 disconnected (normal left inverted right x axis y axis)`
	mons := parseXrandrMonitors(sample)
	if len(mons) != 2 {
		t.Fatalf("got %d monitors, want 2", len(mons))
	}
	if !mons[0].Primary || mons[0].ID != "0" || mons[0].Name != "DP-1" || mons[0].Width != 3840 || mons[0].Height != 2160 {
		t.Fatalf("primary monitor mismatch: %+v", mons[0])
	}
	if mons[1].Primary || mons[1].ID != "1" || mons[1].Name != "HDMI-1" || mons[1].X != -1080 || mons[1].Width != 1080 || mons[1].Height != 1920 {
		t.Fatalf("secondary portrait monitor mismatch: %+v", mons[1])
	}
}

func TestMapCodeToX11KeysymAndUTF16Chunking(t *testing.T) {
	if got := mapCodeToX11Keysym("F12", "F12"); got != "F12" {
		t.Fatalf("F12 -> %q", got)
	}
	if got := mapCodeToX11Keysym("Foo", ""); got != "" {
		t.Fatalf("invalid F-prefix should be rejected, got %q", got)
	}
	if got := mapCodeToX11Keysym("Minus", "-"); got != "minus" {
		t.Fatalf("Minus -> %q", got)
	}
	// Surrogate pair boundary check: 15 BMP runes + 1 emoji (2 UTF-16 units) = 17 units.
	// Chunk size 16 must NOT split the surrogate pair at index 15/16.
	u16 := make([]uint16, 17)
	for i := 0; i < 15; i++ {
		u16[i] = 'a'
	}
	u16[15] = 0xD83D // high surrogate
	u16[16] = 0xDE00 // low surrogate
	chunks := chunkUTF16ForCGEvent(u16, 16)
	if len(chunks) != 2 || len(chunks[0]) != 15 || len(chunks[1]) != 2 {
		t.Fatalf("surrogate pair split: chunks=%v", chunks)
	}
	if clampNormCoord(math.NaN()) != 0 || clampNormCoord(math.Inf(1)) != 0 || clampNormCoord(-0.5) != 0 || clampNormCoord(1.5) != 1 || clampNormCoord(0.25) != 0.25 {
		t.Fatal("clampNormCoord failed")
	}
	if scrollStepsFromDeltaY(0) != 0 || scrollStepsFromDeltaY(math.NaN()) != 0 || scrollStepsFromDeltaY(30) != 1 || scrollStepsFromDeltaY(-300) != 3 || scrollStepsFromDeltaY(9999) != 5 {
		t.Fatal("scrollStepsFromDeltaY failed")
	}
	if got := rcTruncateInputRunes("你好世界abc", 4); got != "你好世界" {
		t.Fatalf("rcTruncateInputRunes got %q", got)
	}
}
