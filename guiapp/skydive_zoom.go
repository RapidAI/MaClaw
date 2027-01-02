package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"strings"
	"time"
)

// N5: local read-only screenshot zoom/crop (inspired by NVIDIA NOCA's
// visual_tools.zoom_screenshot). When a high-DPI or dense UI makes a small
// target hard to read, the model may emit one read-only `zoom X Y W H`
// step in vision-space coordinates. Skydive crops the already-captured
// screenshot in memory (preferring the full-resolution capture when
// available), enlarges it up to skydiveZoomMaxEdge, asks the model once
// more on the magnified crop without touching A5's reference-image slot,
// and deterministically remaps the returned coordinates back to the
// original vision space in Go code.

const (
	skydiveZoomMaxEdge      = 1024
	skydiveZoomMinRemaining = 3 * time.Second
	skydiveZoomMinDim       = 32
)

// skydiveZoomRectFromCenter converts a semantic center zoom request
// (center_x, center_y, size=small|medium|large) into a vision-space crop
// rectangle. Out-of-bounds centers or unknown sizes are rejected.
func skydiveZoomRectFromCenter(cx, cy int, size string, visionW, visionH int) (skydiveRect, bool) {
	if visionW <= 0 || visionH <= 0 || cx < 0 || cy < 0 || cx >= visionW || cy >= visionH {
		return skydiveRect{}, false
	}
	var div int
	switch strings.ToLower(strings.TrimSpace(size)) {
	case "", "medium":
		div = 3
	case "small":
		div = 6
	case "large":
		div = 2
	default:
		return skydiveRect{}, false
	}
	w := visionW / div
	if w < skydiveZoomMinDim {
		w = skydiveZoomMinDim
	}
	if w > visionW {
		w = visionW
	}
	h := visionH / div
	if h < skydiveZoomMinDim {
		h = skydiveZoomMinDim
	}
	if h > visionH {
		h = visionH
	}
	x := cx - w/2
	if x < 0 {
		x = 0
	} else if x+w > visionW {
		x = visionW - w
	}
	y := cy - h/2
	if y < 0 {
		y = 0
	} else if y+h > visionH {
		y = visionH - h
	}
	return skydiveClampZoomRect(x, y, w, h, visionW, visionH)
}

func skydiveZoomEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_ZOOM")), "off")
}

// skydiveAskModelZoom is the follow-up model call seam for N5 zoom.
// It deliberately bypasses skydiveNoteModelImageSent and passes an empty
// reference image so a local crop never pollutes A5's reference slot.
var skydiveAskModelZoom = func(ctx context.Context, a *App, prompt, observeText, cropImage string, cropW, cropH int) ([]skydiveToolCall, error) {
	if skydiveSingleSeamReplaced() {
		call, err := skydiveAskModel(ctx, a, prompt, observeText, cropImage, cropW, cropH)
		if err != nil {
			return nil, err
		}
		return []skydiveToolCall{call}, nil
	}
	return skydiveAskModelBatch(ctx, a, prompt, observeText, cropImage, cropW, cropH, "")
}

// skydiveZoomSourceImage returns the highest-resolution base64 PNG
// available for the current observation when its capture metadata matches
// visionW x visionH and its decoded dimensions match Meta.Width x Meta.Height
// (preventing geometric mismatch against a stale or different crop).
func skydiveZoomSourceImage(modelImage string, visionW, visionH int) string {
	if sess := skydiveActiveSession(); sess != nil {
		if last := sess.LastObserve(); last != nil && strings.TrimSpace(last.ScreenshotB64) != "" &&
			last.Meta.VisionWidth == visionW && last.Meta.VisionHeight == visionH {
			if w, h, ok := decodeImageSizeB64(last.ScreenshotB64); ok &&
				w == last.Meta.Width && h == last.Meta.Height && (w > visionW || h > visionH) {
				return last.ScreenshotB64
			}
		}
	}
	return modelImage
}

// skydiveClampZoomRect clamps a requested vision-space crop rectangle to
// [0, visionW] x [0, visionH]. Returns ok=false when the resulting box is empty.
func skydiveClampZoomRect(x, y, w, h, visionW, visionH int) (skydiveRect, bool) {
	if visionW <= 0 || visionH <= 0 || w <= 0 || h <= 0 {
		return skydiveRect{}, false
	}
	x0 := x
	y0 := y
	x1 := x + w
	y1 := y + h
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > visionW {
		x1 = visionW
	}
	if y1 > visionH {
		y1 = visionH
	}
	if x1 <= x0 || y1 <= y0 {
		return skydiveRect{}, false
	}
	return skydiveRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

// skydiveZoomCropImage crops the requested vision-space box out of
// sourceB64 (scaling proportionally when sourceB64 is higher resolution
// than visionW x visionH) and resizes it with bilinear interpolation up to
// skydiveZoomMaxEdge on the long edge.
func skydiveZoomCropImage(sourceB64 string, visionW, visionH, x, y, w, h int) (cropB64 string, cropRect skydiveRect, outW, outH int, ok bool) {
	cropRect, ok = skydiveClampZoomRect(x, y, w, h, visionW, visionH)
	if !ok || strings.TrimSpace(sourceB64) == "" {
		return "", skydiveRect{}, 0, 0, false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sourceB64))
	if err != nil {
		return "", skydiveRect{}, 0, 0, false
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", skydiveRect{}, 0, 0, false
	}
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	if srcW <= 0 || srcH <= 0 {
		return "", skydiveRect{}, 0, 0, false
	}
	sx0 := sb.Min.X + int(math.Floor(float64(cropRect.X)*float64(srcW)/float64(visionW)))
	sy0 := sb.Min.Y + int(math.Floor(float64(cropRect.Y)*float64(srcH)/float64(visionH)))
	sx1 := sb.Min.X + int(math.Ceil(float64(cropRect.X+cropRect.W)*float64(srcW)/float64(visionW)))
	sy1 := sb.Min.Y + int(math.Ceil(float64(cropRect.Y+cropRect.H)*float64(srcH)/float64(visionH)))
	if sx0 < sb.Min.X {
		sx0 = sb.Min.X
	}
	if sy0 < sb.Min.Y {
		sy0 = sb.Min.Y
	}
	if sx1 > sb.Max.X {
		sx1 = sb.Max.X
	}
	if sy1 > sb.Max.Y {
		sy1 = sb.Max.Y
	}
	cw := sx1 - sx0
	ch := sy1 - sy0
	if cw <= 0 || ch <= 0 {
		return "", skydiveRect{}, 0, 0, false
	}
	// Scale so the long edge reaches skydiveZoomMaxEdge (up to 4x upscale
	// to avoid bloated images for tiny boxes) while staying within 1024x1024.
	scale := float64(skydiveZoomMaxEdge) / float64(maxInt(cw, ch))
	if scale > 4.0 {
		scale = 4.0
	}
	outW = int(math.Round(float64(cw) * scale))
	outH = int(math.Round(float64(ch) * scale))
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	if outW > skydiveZoomMaxEdge {
		outW = skydiveZoomMaxEdge
	}
	if outH > skydiveZoomMaxEdge {
		outH = skydiveZoomMaxEdge
	}
	dst := skydiveResizeBilinear(src, image.Rect(sx0, sy0, sx1, sy1), outW, outH)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return "", skydiveRect{}, 0, 0, false
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), cropRect, outW, outH, true
}

func maxInt(a, b int) int {
	if a >= b {
		return a
	}
	return b
}

func skydiveResizeBilinear(src image.Image, crop image.Rectangle, dstW, dstH int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	srcW := crop.Dx()
	srcH := crop.Dy()
	for dy := 0; dy < dstH; dy++ {
		fy := (float64(dy)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if fy < 0 {
			fy = 0
		}
		if fy > float64(srcH-1) {
			fy = float64(srcH - 1)
		}
		y0 := int(math.Floor(fy))
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := fy - float64(y0)
		for dx := 0; dx < dstW; dx++ {
			fx := (float64(dx)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if fx < 0 {
				fx = 0
			}
			if fx > float64(srcW-1) {
				fx = float64(srcW - 1)
			}
			x0 := int(math.Floor(fx))
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := fx - float64(x0)

			r00, g00, b00, a00 := src.At(crop.Min.X+x0, crop.Min.Y+y0).RGBA()
			r10, g10, b10, a10 := src.At(crop.Min.X+x1, crop.Min.Y+y0).RGBA()
			r01, g01, b01, a01 := src.At(crop.Min.X+x0, crop.Min.Y+y1).RGBA()
			r11, g11, b11, a11 := src.At(crop.Min.X+x1, crop.Min.Y+y1).RGBA()

			blend := func(c00, c10, c01, c11 uint32) uint8 {
				top := float64(c00)*(1-wx) + float64(c10)*wx
				bot := float64(c01)*(1-wx) + float64(c11)*wx
				v := (top*(1-wy) + bot*wy) / 257.0
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(math.Round(v))
			}
			dst.SetRGBA(dx, dy, color.RGBA{
				R: blend(r00, r10, r01, r11),
				G: blend(g00, g10, g01, g11),
				B: blend(b00, b10, b01, b11),
				A: blend(a00, a10, a01, a11),
			})
		}
	}
	return dst
}

// skydiveZoomRemapPoint deterministically maps a pixel coordinate in the
// magnified crop back to the original vision space, clamped to cropRect.
func skydiveZoomRemapPoint(cx, cy int, cropRect skydiveRect, outW, outH, visionW, visionH int) (int, int) {
	if outW <= 0 || outH <= 0 {
		return cx, cy
	}
	if cx < 0 {
		cx = 0
	} else if cx >= outW {
		cx = outW - 1
	}
	if cy < 0 {
		cy = 0
	} else if cy >= outH {
		cy = outH - 1
	}
	vx := cropRect.X + int(math.Round(float64(cx)*float64(cropRect.W)/float64(outW)))
	vy := cropRect.Y + int(math.Round(float64(cy)*float64(cropRect.H)/float64(outH)))
	if cropRect.W > 0 && vx >= cropRect.X+cropRect.W {
		vx = cropRect.X + cropRect.W - 1
	}
	if cropRect.H > 0 && vy >= cropRect.Y+cropRect.H {
		vy = cropRect.Y + cropRect.H - 1
	}
	if visionW > 0 {
		if vx < 0 {
			vx = 0
		} else if vx >= visionW {
			vx = visionW - 1
		}
	}
	if visionH > 0 {
		if vy < 0 {
			vy = 0
		} else if vy >= visionH {
			vy = visionH - 1
		}
	}
	return vx, vy
}

// skydiveZoomRemapCall remaps any pixel coordinates on a follow-up action
// from crop space back to the original vision space. Semantic ref actions
// are returned unchanged.
func skydiveZoomRemapCall(call skydiveToolCall, cropRect skydiveRect, outW, outH, visionW, visionH int) skydiveToolCall {
	if len(call.Args) == 0 || skydiveCallUsesRef(call) {
		return call
	}
	cloned := make(map[string]interface{}, len(call.Args))
	for k, v := range call.Args {
		cloned[k] = v
	}
	remapPair := func(kx, ky string) {
		if cx, cy, ok := skydiveNumericPoint(cloned, kx, ky); ok {
			vx, vy := skydiveZoomRemapPoint(cx, cy, cropRect, outW, outH, visionW, visionH)
			cloned[kx] = vx
			cloned[ky] = vy
		}
	}
	remapPair("x", "y")
	remapPair("from_x", "from_y")
	remapPair("to_x", "to_y")
	remapPair("x1", "y1")
	remapPair("x2", "y2")
	call.Args = cloned
	return call
}

func skydiveZoomFollowUpPrompt(basePrompt string, cropRect skydiveRect, outW, outH int) string {
	return basePrompt + fmt.Sprintf(
		"\n[局部放大图] 当前截图是原画面区域 (%d,%d,%d,%d) 的局部放大图，尺寸为 %dx%d。请直接给出最终动作（坐标直接填放大图上的像素坐标，程序会自动换算回原图，或使用 ref:eN），禁止再次输出 zoom。",
		cropRect.X, cropRect.Y, cropRect.W, cropRect.H, outW, outH,
	)
}

// skydiveResolveZoom handles a single read-only `zoom X Y W H` reply on
// voice/wake beats. It never runs for partial beats, allows at most one
// zoom per beat, respects cancellation/remaining deadline, and remaps
// returned pixel coordinates back to vision space deterministically.
func skydiveResolveZoom(beat *skydiveBeat, ctx context.Context, a *App, source, basePrompt, observed, image string, visionW, visionH int, calls []skydiveToolCall) ([]skydiveToolCall, bool, error) {
	if len(calls) == 0 || calls[0].Tool != "zoom" {
		return calls, false, nil
	}
	if !skydiveZoomEnabled() || source == skydiveSourcePartial || strings.TrimSpace(image) == "" || visionW <= 0 || visionH <= 0 {
		return []skydiveToolCall{{Tool: "none"}}, false, nil
	}
	if (beat != nil && !beat.commitAllowed()) || (ctx != nil && ctx.Err() != nil) {
		return nil, false, nil
	}
	if ctx != nil {
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline && time.Until(deadline) < skydiveZoomMinRemaining {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "deadline_too_short", ZoomUsed: true})
			return []skydiveToolCall{{Tool: "none"}}, true, nil
		}
	}
	var x, y, w, h int
	_, hasCX := calls[0].Args["center_x"]
	_, hasCY := calls[0].Args["center_y"]
	if hasCX || hasCY {
		_, hasW := calls[0].Args["width"]
		_, hasH := calls[0].Args["height"]
		if hasW || hasH {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "invalid_bounds", ZoomUsed: true})
			return []skydiveToolCall{{Tool: "none"}}, true, nil
		}
		cx, okCX := skydivePointInt(calls[0].Args["center_x"])
		cy, okCY := skydivePointInt(calls[0].Args["center_y"])
		sizeStr, _ := calls[0].Args["size"].(string)
		rect, okCenter := skydiveZoomRectFromCenter(cx, cy, sizeStr, visionW, visionH)
		if !okCX || !okCY || !okCenter {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "invalid_bounds", ZoomUsed: true})
			return []skydiveToolCall{{Tool: "none"}}, true, nil
		}
		x, y, w, h = rect.X, rect.Y, rect.W, rect.H
	} else {
		var okX, okY, okW, okH bool
		x, okX = skydivePointInt(calls[0].Args["x"])
		y, okY = skydivePointInt(calls[0].Args["y"])
		w, okW = skydivePointInt(calls[0].Args["width"])
		h, okH = skydivePointInt(calls[0].Args["height"])
		if !okX || !okY || !okW || !okH {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "invalid_bounds", ZoomUsed: true})
			return []skydiveToolCall{{Tool: "none"}}, true, nil
		}
	}
	srcB64 := skydiveZoomSourceImage(image, visionW, visionH)
	cropB64, cropRect, outW, outH, ok := skydiveZoomCropImage(srcB64, visionW, visionH, x, y, w, h)
	if !ok {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "crop_failed", ZoomUsed: true})
		return []skydiveToolCall{{Tool: "none"}}, true, nil
	}
	if (beat != nil && !beat.commitAllowed()) || (ctx != nil && ctx.Err() != nil) {
		return nil, true, nil
	}
	route := skydiveRouteFromContext(ctx)
	zoomBase := skydiveModelTimeoutPartial
	if route.Mode == skydiveSpeedSlow {
		zoomBase = skydiveModelTimeoutWake
	}
	zoomTimeout := skydiveModelTimeoutForRoute(skydiveModelSpeedFor(a), route.Mode, zoomBase)
	zoomCtx := ctx
	if zoomCtx == nil {
		zoomCtx = context.Background()
	}
	zoomCtx, cancelZoom := context.WithTimeout(zoomCtx, zoomTimeout)
	defer cancelZoom()
	started := skydiveNowFn()
	followPrompt := skydiveZoomFollowUpPrompt(basePrompt, cropRect, outW, outH)
	followCalls, err := skydiveAskModelZoom(zoomCtx, a, followPrompt, skydiveUntrustedObserve(observed), cropB64, outW, outH)
	elapsed := skydiveNowFn().Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}
	if err != nil {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "error", ModelMs: elapsed.Milliseconds(), ZoomUsed: true, SpeedMode: string(route.Mode)})
		if skydiveCallFailureCounts(ctx, beat, err) {
			skydiveRecordModelFailureErr(a, err)
		}
		return nil, true, err
	}
	skydiveRecordModelSuccess()
	if len(followCalls) == 0 || followCalls[0].Tool == "zoom" {
		// Hard anti-recursion cap: a second zoom is downgraded to none.
		skydiveDiagRecord(skydiveDiagEntry{Phase: "zoom", Source: source, Reason: "recursive_zoom_blocked", ModelMs: elapsed.Milliseconds(), ZoomUsed: true, SpeedMode: string(route.Mode)})
		return []skydiveToolCall{{Tool: "none"}}, true, nil
	}
	remapped := make([]skydiveToolCall, 0, len(followCalls))
	for _, c := range followCalls {
		if c.Tool == "zoom" {
			break
		}
		remapped = append(remapped, skydiveZoomRemapCall(c, cropRect, outW, outH, visionW, visionH))
	}
	toolName := ""
	if len(remapped) > 0 {
		toolName = remapped[0].Tool
	}
	log.Printf("[skydive] zoom resolved source=%s crop=(%d,%d,%d,%d)->%dx%d elapsed_ms=%d tool=%s speed=%s",
		source, cropRect.X, cropRect.Y, cropRect.W, cropRect.H, outW, outH, elapsed.Milliseconds(), toolName, route.Mode)
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:         "zoom",
		Source:        source,
		Tool:          toolName,
		ModelMs:       elapsed.Milliseconds(),
		ImageIncluded: true,
		ResultOK:      toolName != "" && toolName != "none",
		ZoomUsed:      true,
		SpeedMode:     string(route.Mode),
	})
	return remapped, true, nil
}
