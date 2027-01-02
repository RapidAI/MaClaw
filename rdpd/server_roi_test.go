package rdpd

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"testing"
)

func TestEncodeRGBAROIFrameAutoLosslessPNG(t *testing.T) {
	// 400x200 image: bottom-right quadrant blue, rest light gray.
	src := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			if x >= 200 && y >= 100 {
				src.SetRGBA(x, y, color.RGBA{0, 80, 255, 255})
			} else {
				src.SetRGBA(x, y, color.RGBA{240, 240, 240, 255})
			}
		}
	}
	res, ok := encodeRGBAROIFrame(src, 42, 1600, 94, "auto_roi", 0.5, 0.5, 0.5, 0.5)
	if !ok {
		t.Fatal("encodeRGBAROIFrame returned ok=false")
	}
	if res["mime"] != "image/png" {
		t.Fatalf("mime=%v, want image/png", res["mime"])
	}
	if res["width"] != 200 || res["height"] != 100 {
		t.Fatalf("size=%vx%v, want 200x100", res["width"], res["height"])
	}
	if res["src_width"] != 400 || res["src_height"] != 200 {
		t.Fatalf("src=%vx%v, want 400x200", res["src_width"], res["src_height"])
	}
	b64, _ := res["png_b64"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("image decode: %v", err)
	}
	r, g, b, _ := img.At(50, 50).RGBA()
	if r>>8 != 0 || g>>8 != 80 || b>>8 != 255 {
		t.Fatalf("pixel=(%d,%d,%d), want (0,80,255)", r>>8, g>>8, b>>8)
	}
}

func TestEncodeRGBAJPEGBilinearDownscale(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			src.SetRGBA(x, y, color.RGBA{120, 180, 220, 255})
		}
	}
	raw, dw, dh, err := encodeRGBAJPEG(src, 160, 88)
	if err != nil {
		t.Fatalf("encodeRGBAJPEG: %v", err)
	}
	if dw != 160 || dh != 90 || len(raw) == 0 {
		t.Fatalf("got %dx%d len=%d, want 160x90 non-empty", dw, dh, len(raw))
	}
}
