package petpack

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestTitleWalkReelFramesDiffer(t *testing.T) {
	reel, err := RenderTitleStrollReel(96)
	if err != nil {
		t.Fatal(err)
	}
	if reel == nil || reel.Stand == nil || opaqueCount(reel.Stand) < 80 {
		t.Fatal("stand frame is empty")
	}
	standH := opaqueSpan(reel.Stand).Dy()
	t.Logf("stand opaque height %d of 96", standH)
	assertReel(t, "walk", reel.Walk, TitleWalkFrameCount)
	assertReel(t, "rest", reel.Rest, 8)
	assertReel(t, "turn", reel.Turn, 6)
	assertReel(t, "bend", reel.Bend, 6)
	assertReel(t, "jump", reel.Jump, 6)
	if _, ok := pixSet(reel.Walk)[pixKey(reel.Stand)]; ok {
		t.Fatal("stand pose is one of the walk frames")
	}
	dir := os.Getenv("BUBAO_TITLE_OUT")
	if dir == "" {
		return
	}
	if err := writeTitleStrollReel(dir, reel); err != nil {
		t.Fatal(err)
	}
	if standH < 55 {
		t.Fatalf("stand opaque height %d is under 55; the shared crop shrank the walk", standH)
	}
}

func assertReel(t *testing.T, name string, frames []*image.NRGBA, want int) {
	t.Helper()
	if len(frames) != want {
		t.Fatalf("%s frames = %d, want %d", name, len(frames), want)
	}
	seen := pixSet(frames)
	for i, frame := range frames {
		if frame == nil || opaqueCount(frame) < 80 {
			t.Fatalf("%s frame %d is empty", name, i)
		}
		if frame.Bounds().Dx() != 96 || frame.Bounds().Dy() != 96 {
			t.Fatalf("%s frame %d bounds = %v", name, i, frame.Bounds())
		}
	}
	minDistinct := 3
	if want >= 8 {
		minDistinct = 4
	}
	if len(seen) < minDistinct {
		t.Fatalf("%s cycle collapsed to %d distinct frames", name, len(seen))
	}
}

func pixSet(frames []*image.NRGBA) map[uint64]int {
	seen := map[uint64]int{}
	for i, frame := range frames {
		if frame == nil {
			continue
		}
		seen[pixKey(frame)] = i
	}
	return seen
}

func writeTitleStrollReel(dir string, reel *TitleStrollReel) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeTitlePNG(filepath.Join(dir, "stand.png"), reel.Stand); err != nil {
		return err
	}
	groups := []struct {
		prefix string
		frames []*image.NRGBA
	}{
		{"walk", reel.Walk},
		{"rest", reel.Rest},
		{"turn", reel.Turn},
		{"bend", reel.Bend},
		{"jump", reel.Jump},
	}
	for _, group := range groups {
		for i, frame := range group.frames {
			name := fmt.Sprintf("%s-%02d.png", group.prefix, i+1)
			if err := writeTitlePNG(filepath.Join(dir, name), frame); err != nil {
				return err
			}
		}
	}
	return nil
}

func opaqueSpan(img *image.NRGBA) image.Rectangle {
	if img == nil {
		return image.Rectangle{}
	}
	b := img.Bounds()
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.Pix[img.PixOffset(x, y)+3] <= titleWalkAlphaMin {
				continue
			}
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

func writeTitlePNG(path string, img *image.NRGBA) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func opaqueCount(img *image.NRGBA) int {
	if img == nil {
		return 0
	}
	n := 0
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] > titleWalkAlphaMin {
			n++
		}
	}
	return n
}

func pixKey(img *image.NRGBA) uint64 {
	var h uint64 = 14695981039346656037
	for _, b := range img.Pix {
		h ^= uint64(b)
		h *= 1099511628211
	}
	return h
}
