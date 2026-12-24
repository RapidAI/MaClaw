package guiapp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"math"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// skydiveDiffGridW and skydiveDiffGridH are the luminance grid the diff
// counts on. 64×36 with a luminance tolerance of 15 matches MiniSkydive's
// _visual_diff_ratio; the grid is independent of the capture pixel size.
const (
	skydiveDiffGridW        = 64
	skydiveDiffGridH        = 36
	skydiveDiffLumTolerance = 15
)

// Starting numbers from the live-desktop plan. They are not an API.
// skydiveIdleChange/skydiveActingChange are calibrated on the 64×36 grid
// with |ΔL|>=15 (a cell counts only when its luminance moved by 15 or more);
// the PNG fixture frames in the tests use the same grid size so the ratios
// keep their meaning.
var (
	skydiveIdleChange   = 0.03
	skydiveIdleGap      = 600 * time.Millisecond
	skydiveActingChange = 0.012
	skydiveActingGap    = 120 * time.Millisecond
	skydiveDiffTick     = 120 * time.Millisecond
)

// Backoff knobs for the diff loop. Without fresh speech the loop captures
// slower; after 3 consecutive no-op decisions the change threshold rises to
// skydiveNoopChange and the capture gap grows; after 6 it only archives
// frames at the slow cadence until new speech arrives.
var (
	skydiveNoVoiceCaptureGap = 400 * time.Millisecond
	skydiveNoopBackoffGap    = 800 * time.Millisecond
	skydiveArchiveCaptureGap = time.Second
	skydiveNoopRaiseAt       = 3
	skydiveNoopArchiveAt     = 6
	skydiveNoopChange        = 0.15
)

// skydiveRect is a screen-space rectangle.
type skydiveRect struct {
	X, Y, W, H int
}

// skydiveFrame is one foreground crop. The diff uses pixels, the capture
// meta and the precomputed mask. It does not call cuSession and it does not
// call a model. at is the completion time of the capture and feeds the
// fresh-frame wait.
type skydiveFrame struct {
	pixels []byte
	at     time.Time
	// source names the capture path that produced the frame ("thumb" or "png").
	source string
	// meta describes the screen region the grid was sampled from. The zero
	// value means unknown (some unit-test frames), which disables masking and
	// maps changed rects in grid space only.
	meta computeruse.ScreenMeta
	// mask marks grid cells excluded from the diff (0 = excluded, 1 = counted).
	// nil means no mask.
	mask []byte
	// changed rect and ratio of the comparison that produced this frame
	// (screen coordinates when meta is known).
	changed      skydiveRect
	changedRatio float64
	// N3a: top-level foreground root handle at effect-capture time; 0 when unknown.
	foregroundRoot uintptr
}

// skydiveCaptureFrame reads the current foreground crop. Tests replace it.
// Production prefers the GDI thumbnail path (no PNG/base64 round trip) and
// falls back to the same window crop computer_observe uses when no window is
// named. It does not raise that window.
var skydiveCaptureFrame = func() (skydiveFrame, error) {
	if pixels, meta, ok := captureComputerUseThumb(0, "", true, skydiveDiffGridW, skydiveDiffGridH); ok {
		return skydiveFrame{pixels: pixels, meta: meta, source: "thumb"}, nil
	}
	cap, err := captureComputerUseScreen(0, "", true)
	if err != nil {
		return skydiveFrame{}, err
	}
	pixels, err := skydivePixelsFromPNG(cap.PNG)
	if err != nil {
		return skydiveFrame{}, err
	}
	return skydiveFrame{pixels: pixels, meta: cap.Meta, source: "png"}, nil
}

func skydivePixelsFromPNG(pngB64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(pngB64)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return skydiveDownsample(img), nil
}

// skydiveDownsample reduces an image to a 64×36 luminance grid. Each cell
// averages four sub-samples of its source rectangle, which is smooth enough
// for the luminance threshold and cheap enough for the diff loop.
func skydiveDownsample(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	out := make([]byte, skydiveDiffGridW*skydiveDiffGridH)
	for gy := 0; gy < skydiveDiffGridH; gy++ {
		y0 := b.Min.Y + gy*h/skydiveDiffGridH
		y1 := b.Min.Y + (gy+1)*h/skydiveDiffGridH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for gx := 0; gx < skydiveDiffGridW; gx++ {
			x0 := b.Min.X + gx*w/skydiveDiffGridW
			x1 := b.Min.X + (gx+1)*w/skydiveDiffGridW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sum uint64
			for sy := 0; sy < 2; sy++ {
				py := y0 + (2*sy+1)*(y1-y0)/4
				for sx := 0; sx < 2; sx++ {
					px := x0 + (2*sx+1)*(x1-x0)/4
					r, g, bl, _ := img.At(px, py).RGBA()
					sum += uint64(((r + g + bl) / 3) >> 8)
				}
			}
			out[gy*skydiveDiffGridW+gx] = byte(sum / 4)
		}
	}
	return out
}

// skydiveOnDiffWake runs when a foreground change clears the threshold.
// Empty means the loop opens one host wake. Tests that only count crossings
// set this and the loop does not call the model.
var skydiveOnDiffWake func()

// skydiveObserveForWakeRect is the optional changed-rect observe seam. nil
// falls back to skydiveObserveForWake (25 tests pin that signature). The
// diff records the changed rect in frame/runtime metadata; wiring a small
// changed rect into observe is a later step.
var skydiveObserveForWakeRect func(window string, x, y, w, h int) (msg, image string, visionW, visionH int)

var (
	skydiveHideCircle = func() {}
	skydiveShowCircle = func() {}
)

func skydiveActingNow() bool {
	until := skydiveActingUntil.Load()
	if until == 0 {
		return false
	}
	return skydiveNowFn().UnixNano() < until
}

func skydiveMarkActing() {
	skydiveActingUntil.Store(skydiveNowFn().Add(skydiveActingWindow).UnixNano())
}

func skydiveResetActingForTest() {
	skydiveActingUntil.Store(0)
}

// skydiveReadForeground reads the current foreground crop for the diff and
// effect loops. The default capture path is the GDI thumbnail (BitBlt without
// CAPTUREBLT), which never includes the WS_EX_LAYERED overlays: the work card
// and the click circle therefore stay on screen for the whole capture —
// hiding the card on every diff tick made it visibly blink off and on while
// Skydive listened, and hiding the circle could flash it mid-click. The
// thumbnail scope snapshots the circle's screen rect (which masks the grid as
// a backstop if the overlay is ever visible in the frame) and hides nothing.
//
// If the thumbnail fails and skydiveCaptureFrame falls back to the PNG path,
// captureComputerUseScreen keeps the work card visible: it tries non-layered
// GDI first and masks the card rectangle on a CAPTUREBLT fallback.
func skydiveReadForeground() (skydiveFrame, error) {
	circle, circleOK := skydiveCaptureExclusionEnterThumbnail()
	defer skydiveCaptureExclusionLeave()
	if skydiveCaptureFrame == nil {
		return skydiveFrame{}, errors.New("no capture")
	}
	frame, err := skydiveCaptureFrame()
	if err == nil {
		frame.at = skydiveNowFn()
		frame.mask = skydiveBuildDiffMask(frame.meta, circle, circleOK)
	}
	return frame, err
}

// skydiveBuildDiffMask returns the grid mask for one capture. A window crop
// masks the 8px capture margin around the crop and the intersection of the
// circle screen rect with the crop; it never masks the top rows, because a
// browser address bar or the first document line is real content. A
// full-screen fallback masks the clock strip (top ~4%) and the taskbar
// (bottom ~8%). A zero meta (unit-test frames) returns nil (no mask).
func skydiveBuildDiffMask(meta computeruse.ScreenMeta, circle skydiveRect, circleOK bool) []byte {
	if meta.Width <= 0 || meta.Height <= 0 {
		return nil
	}
	mask := make([]byte, skydiveDiffGridW*skydiveDiffGridH)
	for i := range mask {
		mask[i] = 1
	}
	if meta.CropTitle != "" {
		margin := computerUseCropMargin
		for gy := 0; gy < skydiveDiffGridH; gy++ {
			cy := (2*gy + 1) * meta.Height / (2 * skydiveDiffGridH)
			for gx := 0; gx < skydiveDiffGridW; gx++ {
				cx := (2*gx + 1) * meta.Width / (2 * skydiveDiffGridW)
				if cx < margin || cy < margin || cx >= meta.Width-margin || cy >= meta.Height-margin {
					mask[gy*skydiveDiffGridW+gx] = 0
				}
			}
		}
	} else {
		topRows := int(math.Ceil(skydiveDiffGridH * 0.04))
		bottomRows := int(math.Ceil(skydiveDiffGridH * 0.08))
		for gy := 0; gy < topRows && gy < skydiveDiffGridH; gy++ {
			for gx := 0; gx < skydiveDiffGridW; gx++ {
				mask[gy*skydiveDiffGridW+gx] = 0
			}
		}
		for gy := skydiveDiffGridH - bottomRows; gy < skydiveDiffGridH; gy++ {
			if gy < 0 {
				continue
			}
			for gx := 0; gx < skydiveDiffGridW; gx++ {
				mask[gy*skydiveDiffGridW+gx] = 0
			}
		}
	}
	if circleOK && circle.W > 0 && circle.H > 0 {
		for gy := 0; gy < skydiveDiffGridH; gy++ {
			for gx := 0; gx < skydiveDiffGridW; gx++ {
				cell := skydiveGridCellScreenRect(meta, gx, gy)
				if skydiveRectsOverlap(cell, circle) {
					mask[gy*skydiveDiffGridW+gx] = 0
				}
			}
		}
	}
	return mask
}

func skydiveGridCellScreenRect(meta computeruse.ScreenMeta, gx, gy int) skydiveRect {
	x0 := meta.OriginX + gx*meta.Width/skydiveDiffGridW
	y0 := meta.OriginY + gy*meta.Height/skydiveDiffGridH
	x1 := meta.OriginX + (gx+1)*meta.Width/skydiveDiffGridW
	y1 := meta.OriginY + (gy+1)*meta.Height/skydiveDiffGridH
	return skydiveRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func skydiveRectsOverlap(a, b skydiveRect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// skydiveFrameKeep is how many recent crops stay in memory while Skydive is
// armed. The diff itself only needs the previous tick, which the loop holds.
// Keeping every tick until disarm retains a full afternoon of crops. B3's
// recent-frame thumbnail reuses the newest entry of this ring (with its
// source/meta/changed metadata) instead of adding a second ring.
const skydiveFrameKeep = 32

func skydiveRememberFrame(frame skydiveFrame) {
	if frame.at.IsZero() {
		frame.at = skydiveNowFn()
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if len(frame.pixels) > 0 {
		skydiveRT.lastFrameAt = frame.at
	}
	skydiveRT.frames = append(skydiveRT.frames, frame)
	extra := len(skydiveRT.frames) - skydiveFrameKeep
	if extra <= 0 {
		return
	}
	copy(skydiveRT.frames, skydiveRT.frames[extra:])
	for i := skydiveFrameKeep; i < len(skydiveRT.frames); i++ {
		skydiveRT.frames[i] = skydiveFrame{}
	}
	skydiveRT.frames = skydiveRT.frames[:skydiveFrameKeep]
}

func skydiveCurrentApp() *App {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.app
}

func skydiveMaskedAt(mask []byte, i int) bool {
	return mask != nil && i < len(mask) && mask[i] == 0
}

// skydiveDiffTally counts changed cells among the cells neither mask
// excludes. A cell counts when its luminance differs by at least
// skydiveDiffLumTolerance. The rect is the bounding box of changed cells in
// grid coordinates (zero when the slices are not grid-sized).
func skydiveDiffTally(prev, next, prevMask, nextMask []byte) (changed, total int, rect skydiveRect) {
	if len(prev) == 0 || len(next) == 0 || len(prev) != len(next) {
		return 0, 0, skydiveRect{}
	}
	gridSized := len(prev) == skydiveDiffGridW*skydiveDiffGridH
	minX, minY, maxX, maxY := -1, -1, -1, -1
	for i := range prev {
		if skydiveMaskedAt(prevMask, i) || skydiveMaskedAt(nextMask, i) {
			continue
		}
		total++
		diff := int(next[i]) - int(prev[i])
		if diff < 0 {
			diff = -diff
		}
		if diff < skydiveDiffLumTolerance {
			continue
		}
		changed++
		if gridSized {
			gx := i % skydiveDiffGridW
			gy := i / skydiveDiffGridW
			if minX < 0 || gx < minX {
				minX = gx
			}
			if maxX < 0 || gx > maxX {
				maxX = gx
			}
			if minY < 0 || gy < minY {
				minY = gy
			}
			if maxY < 0 || gy > maxY {
				maxY = gy
			}
		}
	}
	if minX >= 0 {
		rect = skydiveRect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1}
	}
	return changed, total, rect
}

func skydiveGridRectToScreen(meta computeruse.ScreenMeta, g skydiveRect) skydiveRect {
	if g.W <= 0 || g.H <= 0 {
		return skydiveRect{}
	}
	if meta.Width <= 0 || meta.Height <= 0 {
		return g
	}
	x0 := meta.OriginX + g.X*meta.Width/skydiveDiffGridW
	y0 := meta.OriginY + g.Y*meta.Height/skydiveDiffGridH
	x1 := meta.OriginX + (g.X+g.W)*meta.Width/skydiveDiffGridW
	y1 := meta.OriginY + (g.Y+g.H)*meta.Height/skydiveDiffGridH
	return skydiveRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// skydiveDiffWakes is the scalar entry kept for callers and tests that pass
// plain grids without capture metadata. It applies no mask and the normal
// idle/acting thresholds.
// skydiveDiffLegacyEnabled honors the documented rollback switch
// MACLAW_SKYDIVE_DIFF=legacy: the pre-B1 32×32 grid with exact inequality, no
// masks and no no-op threshold raise. Default is the 64×36 luminance diff.
func skydiveDiffLegacyEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DIFF")), "legacy")
}

// skydiveDiffLegacy32 reduces the captured grid to a 32×32 sample set (the
// old algorithm's grid) so the rollback compares at the old resolution.
func skydiveDiffLegacy32(pixels []byte) []byte {
	if len(pixels) != skydiveDiffGridW*skydiveDiffGridH {
		return pixels
	}
	const n = 32
	out := make([]byte, n*n)
	for y := 0; y < n; y++ {
		sy := y * skydiveDiffGridH / n
		for x := 0; x < n; x++ {
			sx := x * skydiveDiffGridW / n
			out[y*n+x] = pixels[sy*skydiveDiffGridW+sx]
		}
	}
	return out
}

func skydiveDiffFramesLegacy(prev, next skydiveFrame, since time.Duration, acting bool) (bool, float64, skydiveRect) {
	a := skydiveDiffLegacy32(prev.pixels)
	b := skydiveDiffLegacy32(next.pixels)
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return false, 0, skydiveRect{}
	}
	changed := 0
	for i := range a {
		if a[i] != b[i] {
			changed++
		}
	}
	ratio := float64(changed) / float64(len(a))
	if acting {
		return ratio >= skydiveActingChange && since >= skydiveActingGap, ratio, skydiveRect{}
	}
	return ratio >= skydiveIdleChange && since >= skydiveIdleGap, ratio, skydiveRect{}
}

func skydiveDiffWakes(prev, next []byte, since time.Duration, acting bool) bool {
	changed, total, _ := skydiveDiffTally(prev, next, nil, nil)
	if total == 0 {
		return false
	}
	ratio := float64(changed) / float64(total)
	if acting {
		return ratio >= skydiveActingChange && since >= skydiveActingGap
	}
	return ratio >= skydiveIdleChange && since >= skydiveIdleGap
}

// skydiveDiffFrames compares two frames with their masks and returns whether
// the threshold was crossed, the changed ratio and the changed rect in screen
// coordinates. raised applies the no-op backoff threshold.
func skydiveDiffFrames(prev, next skydiveFrame, since time.Duration, acting, raised bool) (bool, float64, skydiveRect) {
	if skydiveDiffLegacyEnabled() {
		return skydiveDiffFramesLegacy(prev, next, since, acting)
	}
	changed, total, gridRect := skydiveDiffTally(prev.pixels, next.pixels, prev.mask, next.mask)
	if total == 0 {
		return false, 0, skydiveRect{}
	}
	ratio := float64(changed) / float64(total)
	threshold := skydiveIdleChange
	gap := skydiveIdleGap
	if acting {
		threshold = skydiveActingChange
		gap = skydiveActingGap
	}
	if raised && threshold < skydiveNoopChange {
		threshold = skydiveNoopChange
	}
	return ratio >= threshold && since >= gap, ratio, skydiveGridRectToScreen(next.meta, gridRect)
}
