//go:build windows

package rdpd

import "testing"

func TestBGRAToRGBARangeWordSwap(t *testing.T) {
	// 3x2 image with padded row pitch (16 bytes instead of 12 bytes).
	srcPitch := 16
	dstStride := 12
	src := make([]byte, srcPitch*2)
	// Row 0: (B=10,G=20,R=30,A=0), (B=40,G=50,R=60,A=128), (B=70,G=80,R=90,A=255)
	copy(src[0:12], []byte{10, 20, 30, 0, 40, 50, 60, 128, 70, 80, 90, 255})
	// Row 1: (B=1,G=2,R=3,A=4), (B=5,G=6,R=7,A=8), (B=255,G=128,R=0,A=99)
	copy(src[srcPitch:srcPitch+12], []byte{1, 2, 3, 4, 5, 6, 7, 8, 255, 128, 0, 99})

	dst := make([]byte, dstStride*2)
	bgraToRGBARange(src, srcPitch, dst, dstStride, 3, 0, 2)

	want := []byte{
		30, 20, 10, 255, 60, 50, 40, 255, 90, 80, 70, 255,
		3, 2, 1, 255, 7, 6, 5, 255, 0, 128, 255, 255,
	}
	for i := range want {
		if dst[i] != want[i] {
			t.Fatalf("dst[%d]=%d, want %d", i, dst[i], want[i])
		}
	}
}

func TestDXGIDuplicatorRingReuse(t *testing.T) {
	d := NewDXGIDuplicator()
	b0 := d.nextFrameBuf(64, 32)
	b1 := d.nextFrameBuf(64, 32)
	b2 := d.nextFrameBuf(64, 32)
	b3 := d.nextFrameBuf(64, 32)
	if b0 == b1 || b1 == b2 || b0 == b2 {
		t.Fatal("expected 3 distinct ring slots")
	}
	if b3 != b0 {
		t.Fatal("expected 4th call to reuse slot 0 without reallocating")
	}
	// Resize reallocates cleanly.
	bResized := d.nextFrameBuf(128, 64)
	if bResized.Bounds().Dx() != 128 || bResized.Bounds().Dy() != 64 {
		t.Fatalf("unexpected resized bounds: %v", bResized.Bounds())
	}
}

func TestRGBAToNV12EvenFastPath(t *testing.T) {
	// 4x2 pure white + pure black 2x2 blocks to verify BT.601 Y (235/16) and neutral UV (128/128).
	w, h := 4, 2
	rgba := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < 2; x++ {
			off := (y*w + x) * 4
			rgba[off], rgba[off+1], rgba[off+2], rgba[off+3] = 255, 255, 255, 255
		}
		for x := 2; x < 4; x++ {
			off := (y*w + x) * 4
			rgba[off], rgba[off+1], rgba[off+2], rgba[off+3] = 0, 0, 0, 255
		}
	}
	nv12 := make([]byte, w*h*3/2)
	rgbaToNV12(rgba, nv12, w, h)
	// Row 0 & Row 1 Y: [235, 235, 16, 16]
	for _, row := range []int{0, 1} {
		base := row * w
		if nv12[base] != 235 || nv12[base+1] != 235 || nv12[base+2] != 16 || nv12[base+3] != 16 {
			t.Fatalf("row %d Y=%v, want [235 235 16 16]", row, nv12[base:base+w])
		}
	}
	uv := nv12[w*h:]
	if uv[0] != 128 || uv[1] != 128 || uv[2] != 128 || uv[3] != 128 {
		t.Fatalf("UV=%v, want [128 128 128 128]", uv)
	}
}
