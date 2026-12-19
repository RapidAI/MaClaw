package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// Skydive circle window styles. A region-clipped circle must stay layered,
// or the cut-out composites as a black block. The window is topmost and
// does not take activation or clicks.
const (
	skydiveExTopmost     = 0x00000008
	skydiveExLayered     = 0x00080000
	skydiveExToolwindow  = 0x00000080
	skydiveExTransparent = 0x00000020
	skydiveExNoactivate  = 0x08000000
)

func skydiveCircleExStyle() uint32 {
	return skydiveExTopmost | skydiveExLayered | skydiveExToolwindow | skydiveExTransparent | skydiveExNoactivate
}

var (
	skydiveLandingMu    sync.Mutex
	skydiveLandingSet   bool
	skydiveLandingX     int
	skydiveLandingY     int
	skydiveCirclePlaced bool
)

// skydivePlaceCircle moves the on-screen circle to the point that is about
// to be clicked. The circle is not the click.
var skydivePlaceCircle = func(x, y int) {}

func skydivePreviewClick(x, y int) {
	skydiveMarkActionTime()
	skydiveLandingMu.Lock()
	skydiveLandingSet = true
	skydiveLandingX = x
	skydiveLandingY = y
	skydiveCirclePlaced = true
	skydiveLandingMu.Unlock()
	if skydivePlaceCircle != nil {
		skydivePlaceCircle(x, y)
	}
	if skydiveShowCircle != nil {
		skydiveShowCircle()
	}
}

// skydiveCircleWindowSize is the on-screen circle window size in screen
// pixels. It lives here, not in the Windows-only file, because the diff mask
// maps the circle screen rectangle on every platform.
const skydiveCircleWindowSize = 48

// skydiveCircleScreenRect returns the screen rectangle the circle window
// covers while it is placed. The diff snapshots it before hiding the circle
// and masks the intersection with the crop.
func skydiveCircleScreenRect() (x, y, w, h int, ok bool) {
	skydiveLandingMu.Lock()
	placed := skydiveCirclePlaced
	lx, ly := skydiveLandingX, skydiveLandingY
	skydiveLandingMu.Unlock()
	if !placed {
		return 0, 0, 0, 0, false
	}
	return lx - skydiveCircleWindowSize/2, ly - skydiveCircleWindowSize/2, skydiveCircleWindowSize, skydiveCircleWindowSize, true
}

// skydiveCircleIsPlaced keeps the on-screen circle hidden until a click has
// actually been previewed. The diff loop hides and shows the circle around
// every crop, and showing it before a preview created it at (0,0).
func skydiveCircleIsPlaced() bool {
	skydiveLandingMu.Lock()
	defer skydiveLandingMu.Unlock()
	return skydiveCirclePlaced
}

func skydiveClearLanding() {
	skydiveLandingMu.Lock()
	skydiveLandingSet = false
	skydiveCirclePlaced = false
	skydiveLandingMu.Unlock()
}

func skydiveConsumeLanding() {
	skydiveLandingMu.Lock()
	skydiveLandingSet = false
	skydiveLandingMu.Unlock()
}

func skydiveForgetPlacedCircle() {
	skydiveLandingMu.Lock()
	skydiveCirclePlaced = false
	skydiveLandingMu.Unlock()
}

// skydiveStampLanding marks the pointer's landing on the refresh crop.
// The marked image is what ApplyRefreshCapture stores.
func skydiveStampLanding(pngB64 string, meta computeruse.ScreenMeta) string {
	skydiveLandingMu.Lock()
	set := skydiveLandingSet
	lx, ly := skydiveLandingX, skydiveLandingY
	skydiveLandingMu.Unlock()
	if !set || pngB64 == "" {
		return pngB64
	}
	raw, err := base64.StdEncoding.DecodeString(pngB64)
	if err != nil {
		return pngB64
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return pngB64
	}
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	sx := lx - meta.OriginX
	sy := ly - meta.OriginY
	if meta.Width > 0 && meta.Height > 0 && (b.Dx() != meta.Width || b.Dy() != meta.Height) {
		sx = sx * b.Dx() / meta.Width
		sy = sy * b.Dy() / meta.Height
	}
	markSkydiveRing(dst, sx, sy)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return pngB64
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func markSkydiveRing(dst *image.NRGBA, cx, cy int) {
	red := color.NRGBA{R: 220, G: 40, B: 40, A: 255}
	for y := cy - 8; y <= cy+8; y++ {
		for x := cx - 8; x <= cx+8; x++ {
			dx, dy := x-cx, y-cy
			d2 := dx*dx + dy*dy
			if d2 >= 36 && d2 <= 64 {
				if image.Pt(x, y).In(dst.Bounds()) {
					dst.SetNRGBA(x, y, red)
				}
			}
		}
	}
}

func skydiveApplyRefresh(meta computeruse.ScreenMeta, pngB64 string) {
	if skydiveBound() {
		pngB64 = skydiveStampLanding(pngB64, meta)
		skydiveConsumeLanding()
		skydiveForgetPlacedCircle()
		if skydiveHideCircle != nil {
			skydiveHideCircle()
		}
	}
	cuSession().ApplyRefreshCapture(meta, pngB64)
}
