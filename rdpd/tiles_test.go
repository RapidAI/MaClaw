package rdpd

import (
	"image"
	"image/color"
	"testing"
)

func TestTileDifferIncremental(t *testing.T) {
	d := NewTileDiffer(64)
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	// 2x2 grid = 4 tiles.
	f1 := d.Diff(img, 60, false)
	if !f1.Full || len(f1.Tiles) != 4 || f1.Unchanged {
		t.Fatalf("expected full 4-tile first frame, got %+v", f1)
	}

	// Identical frame -> unchanged, 0 tiles.
	f2 := d.Diff(img, 60, false)
	if !f2.Unchanged || len(f2.Tiles) != 0 || f2.Full {
		t.Fatalf("expected unchanged frame, got %+v", f2)
	}

	// Mutate a single pixel in bottom-right tile (64,64).
	img.SetRGBA(70, 70, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	f3 := d.Diff(img, 60, false)
	if f3.Full || f3.Unchanged || len(f3.Tiles) != 1 {
		t.Fatalf("expected exactly 1 dirty tile, got %+v", f3)
	}
	if f3.Tiles[0].X != 64 || f3.Tiles[0].Y != 64 || f3.Tiles[0].W != 64 || f3.Tiles[0].H != 64 {
		t.Fatalf("unexpected dirty tile bounds: %+v", f3.Tiles[0])
	}

	// Resize -> forces full frame with new dimensions.
	img2 := image.NewRGBA(image.Rect(0, 0, 192, 64))
	f4 := d.Diff(img2, 60, false)
	if !f4.Full || len(f4.Tiles) != 3 || f4.Width != 192 || f4.Height != 64 {
		t.Fatalf("expected full 3-tile frame after resize, got %+v", f4)
	}
}
