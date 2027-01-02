package rdpd

import (
	"image"
	"time"
)

const (
	bwGridCols       = 8
	bwGridRows       = 6
	bwGridTiles      = bwGridCols * bwGridRows
	bwSampleStepPX   = 16
	bwMaxFocusW      = 640
	bwMaxFocusH      = 480
	bwMaxFullPolish  = 1280 * 720
	bwIdleInputGrace = 1500 * time.Millisecond
	bwWANIdlePace    = 140 * time.Millisecond // ~7fps when idle over public WAN/relay
)

// tileGridHasher tracks an 8x6 tile grid of subsampled FNV-1a hashes across
// RGBA frames with zero per-frame heap allocations (~0.15ms at 1080p).
// It reports both whether the frame changed at all (enabling 0-bandwidth static
// skip on idle WAN/GDI streams) and the bounding box of changed tiles (feeding
// local lossless PolishRect).
type tileGridHasher struct {
	hashes [bwGridTiles]uint64
	valid  bool
	w, h   int
}

func (g *tileGridHasher) Reset() {
	g.valid = false
	g.w, g.h = 0, 0
}

func (g *tileGridHasher) Update(pix []byte, w, h int) (changed bool, dirty image.Rectangle) {
	if w <= 0 || h <= 0 || len(pix) < w*h*4 {
		return true, image.Rect(0, 0, w, h)
	}
	stride := w * 4
	firstFrame := !g.valid || g.w != w || g.h != h
	g.w, g.h = w, h

	for ty := 0; ty < bwGridRows; ty++ {
		y0 := ty * h / bwGridRows
		y1 := (ty + 1) * h / bwGridRows
		if y1 <= y0 {
			continue
		}
		for tx := 0; tx < bwGridCols; tx++ {
			x0 := tx * w / bwGridCols
			x1 := (tx + 1) * w / bwGridCols
			if x1 <= x0 {
				continue
			}
			var hash uint64 = 14695981039346656037
			for y := y0; y < y1; y += bwSampleStepPX {
				rowOff := y * stride
				for x := x0; x < x1; x += bwSampleStepPX {
					off := rowOff + x*4
					px := uint64(pix[off]) | (uint64(pix[off+1]) << 8) | (uint64(pix[off+2]) << 16)
					hash ^= px
					hash *= 1099511628211
				}
			}
			idx := ty*bwGridCols + tx
			if firstFrame || g.hashes[idx] != hash {
				g.hashes[idx] = hash
				changed = true
				tileRect := image.Rect(x0, y0, x1, y1)
				if dirty.Empty() {
					dirty = tileRect
				} else {
					dirty = dirty.Union(tileRect)
				}
			}
		}
	}
	g.valid = true
	if firstFrame {
		return true, image.Rect(0, 0, w, h)
	}
	return changed, dirty
}

// mrdp3FramePace computes the inter-frame pacing interval and whether static
// frames (zero changed tiles) should be skipped.
// - During active user input (<1.5s): ultra-low-latency 16ms cap, never skip.
// - While idle over public WAN / Hub relay (isRelay || rttMS >= 30): ~7fps cap
//   + skip static frames, cutting office bandwidth by 50-70% without hurting
//   click/type feel.
// - While idle on LAN: keep normal minInterval and skip truly static frames.
func mrdp3FramePace(minInterval time.Duration, isRelay bool, rttMS int64, sinceInput time.Duration) (pace time.Duration, skipStatic bool) {
	if sinceInput < bwIdleInputGrace {
		pace = minInterval
		if pace > 16*time.Millisecond {
			pace = 16 * time.Millisecond
		}
		return pace, false
	}
	if isRelay || rttMS >= 30 {
		pace = bwWANIdlePace
		if minInterval > pace {
			pace = minInterval
		}
		return pace, true
	}
	return minInterval, true
}

// choosePolishRect selects a bounded region for idle lossless PNG polishing:
// - <=720p: full frame (fits comfortably under 600KB).
// - >720p (1080p/2K/4K): uses the accumulated dirty rectangle if <=640x480,
//   otherwise centers a 640x480 lossless focus window on the user's cursor (or
//   screen center), keeping payload ~30-90KB and PNG encode <15ms.
func choosePolishRect(targetW, targetH int, dirty image.Rectangle, hasCursor bool, cursorNX, cursorNY float64) image.Rectangle {
	if targetW <= 0 || targetH <= 0 {
		return image.Rectangle{}
	}
	full := image.Rect(0, 0, targetW, targetH)
	if targetW*targetH <= bwMaxFullPolish {
		return full
	}
	clampedDirty := dirty.Intersect(full)
	if !clampedDirty.Empty() && clampedDirty.Dx()*clampedDirty.Dy() <= bwMaxFocusW*bwMaxFocusH {
		return alignEvenRect(clampedDirty, targetW, targetH)
	}
	w := bwMaxFocusW
	if w > targetW {
		w = targetW
	}
	h := bwMaxFocusH
	if h > targetH {
		h = targetH
	}
	cx, cy := targetW/2, targetH/2
	if hasCursor {
		if cursorNX < 0 {
			cursorNX = 0
		} else if cursorNX > 1 {
			cursorNX = 1
		}
		if cursorNY < 0 {
			cursorNY = 0
		} else if cursorNY > 1 {
			cursorNY = 1
		}
		cx = int(cursorNX * float64(targetW))
		cy = int(cursorNY * float64(targetH))
	}
	x0 := cx - w/2
	y0 := cy - h/2
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x0+w > targetW {
		x0 = targetW - w
	}
	if y0+h > targetH {
		y0 = targetH - h
	}
	return alignEvenRect(image.Rect(x0, y0, x0+w, y0+h), targetW, targetH)
}

func alignEvenRect(r image.Rectangle, maxW, maxH int) image.Rectangle {
	x0 := r.Min.X &^ 1
	y0 := r.Min.Y &^ 1
	x1 := (r.Max.X + 1) &^ 1
	y1 := (r.Max.Y + 1) &^ 1
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > maxW {
		x1 = maxW &^ 1
	}
	if y1 > maxH {
		y1 = maxH &^ 1
	}
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

// scaleDirtyRect maps a dirty rectangle from source capture coordinates into
// target encoder coordinates so static-frame detection can run BEFORE scaling.
func scaleDirtyRect(r image.Rectangle, srcW, srcH, dstW, dstH int) image.Rectangle {
	if r.Empty() || srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return image.Rectangle{}
	}
	if srcW == dstW && srcH == dstH {
		return r.Intersect(image.Rect(0, 0, dstW, dstH))
	}
	x0 := r.Min.X * dstW / srcW
	y0 := r.Min.Y * dstH / srcH
	x1 := (r.Max.X*dstW + srcW - 1) / srcW
	y1 := (r.Max.Y*dstH + srcH - 1) / srcH
	return image.Rect(x0, y0, x1, y1).Intersect(image.Rect(0, 0, dstW, dstH))
}
