package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

var skydiveWorkMaskColor = color.RGBA{R: 0x8a, G: 0x92, B: 0x9e, A: 0xff}

// maskWorkCardInCapture covers the on-screen work card's rectangle in a
// CAPTUREBLT/PrintWindow fallback frame so the card never has to be hidden.
// The primary full-size path (non-CAPTUREBLT GDI) does not need this because
// Windows already excludes WS_EX_LAYERED windows from the bitmap.
func maskWorkCardInCapture(pngB64 string, meta computeruse.ScreenMeta) (string, bool) {
	rect, ok := skydiveWorkCardScreenRect()
	if !ok || pngB64 == "" {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(pngB64)
	if err != nil {
		return "", false
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	dst, ok := img.(draw.Image)
	if !ok {
		return "", false
	}
	x0, y0 := computeruse.MapScreenToCapture(meta, rect.X, rect.Y)
	x1, y1 := computeruse.MapScreenToCapture(meta, rect.X+rect.W, rect.Y+rect.H)
	bounds := img.Bounds()
	box := image.Rect(bounds.Min.X+x0, bounds.Min.Y+y0, bounds.Min.X+x1, bounds.Min.Y+y1).Intersect(bounds)
	if box.Empty() {
		return "", false
	}
	draw.Draw(dst, box, &image.Uniform{C: skydiveWorkMaskColor}, image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(out.Bytes()), true
}
