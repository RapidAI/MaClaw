package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"log"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// computerUseVisionMaxEdge is the long-edge cap for screenshots sent to a
// vision chat model (Claude computer-use recommendation is 1568).
const computerUseVisionMaxEdge = 1568

// computerUseVisionMaxBytes is a decoded-size cap after the edge resize.
const computerUseVisionMaxBytes = 1_200_000

// computerUseVisionFn reports whether the current assistant model accepts
// images. Tests leave this false so observe stays on OmniParser/OCR.
var computerUseVisionFn = func() bool { return false }

// skydiveVisionOverrides binds a goroutine-local vision flag while Skydive
// observes or builds model messages, so Skydive honors its own pinned LLM
// profile's SupportsVision instead of leaking the main assistant/computer_use
// profile's vision capability into Skydive (or vice versa).
var (
	skydiveVisionOverrideMu sync.Mutex
	skydiveVisionOverrides  = map[uint64][]bool{}
)

func pushSkydiveVisionOverride(supports bool) {
	id := computerUseGoroutineID()
	if id == 0 {
		return
	}
	skydiveVisionOverrideMu.Lock()
	skydiveVisionOverrides[id] = append(skydiveVisionOverrides[id], supports)
	skydiveVisionOverrideMu.Unlock()
}

func popSkydiveVisionOverride() {
	id := computerUseGoroutineID()
	if id == 0 {
		return
	}
	skydiveVisionOverrideMu.Lock()
	stack := skydiveVisionOverrides[id]
	if len(stack) <= 1 {
		delete(skydiveVisionOverrides, id)
	} else {
		skydiveVisionOverrides[id] = stack[:len(stack)-1]
	}
	skydiveVisionOverrideMu.Unlock()
}

func boundSkydiveVisionOverride() (bool, bool) {
	id := computerUseGoroutineID()
	if id == 0 {
		return false, false
	}
	skydiveVisionOverrideMu.Lock()
	defer skydiveVisionOverrideMu.Unlock()
	stack := skydiveVisionOverrides[id]
	if len(stack) == 0 {
		return false, false
	}
	return stack[len(stack)-1], true
}

func callWithSkydiveVision(supports bool, fn func()) {
	pushSkydiveVisionOverride(supports)
	defer popSkydiveVisionOverride()
	fn()
}

// observeContexts binds a goroutine-local cancellation context while a
// real-time observe (e.g. Skydive) is running so downstream stages (YOLO/a11y/
// OCR/vision-OCR HTTP) can abort immediately when the caller times out or
// disarms without breaking the existing OCRProvider/observe signatures.
var (
	observeContextMu sync.Mutex
	observeContexts  = map[uint64][]context.Context{}
)

func callWithObserveContext(ctx context.Context, fn func()) {
	if ctx == nil {
		fn()
		return
	}
	id := computerUseGoroutineID()
	if id == 0 {
		fn()
		return
	}
	observeContextMu.Lock()
	observeContexts[id] = append(observeContexts[id], ctx)
	observeContextMu.Unlock()
	defer func() {
		observeContextMu.Lock()
		stack := observeContexts[id]
		if len(stack) <= 1 {
			delete(observeContexts, id)
		} else {
			observeContexts[id] = stack[:len(stack)-1]
		}
		observeContextMu.Unlock()
	}()
	fn()
}

func currentObserveContext() context.Context {
	id := computerUseGoroutineID()
	if id == 0 {
		return context.Background()
	}
	observeContextMu.Lock()
	defer observeContextMu.Unlock()
	stack := observeContexts[id]
	if len(stack) == 0 || stack[len(stack)-1] == nil {
		return context.Background()
	}
	return stack[len(stack)-1]
}

func currentComputerUseTurnVision() (known, supports bool) {
	globalComputerUse.mu.Lock()
	known = globalComputerUse.turnVisionKnown
	supports = globalComputerUse.turnVision
	globalComputerUse.mu.Unlock()
	return known, supports
}

func computerUseLLMSupportsVision() bool {
	if v, ok := boundSkydiveVisionOverride(); ok {
		return v
	}
	if known, turn := currentComputerUseTurnVision(); known {
		return turn
	}
	if computerUseVisionFn == nil {
		return false
	}
	return computerUseVisionFn()
}

func setComputerUseTurnVision(supports bool) {
	globalComputerUse.mu.Lock()
	globalComputerUse.turnVisionKnown = true
	globalComputerUse.turnVision = supports
	globalComputerUse.mu.Unlock()
}

func setPendingComputerUseModelImage(pngB64 string) {
	globalComputerUse.mu.Lock()
	globalComputerUse.pendingModelImage = strings.TrimSpace(pngB64)
	if globalComputerUse.pendingModelImage != "" {
		globalComputerUse.lastModelImage = globalComputerUse.pendingModelImage
	}
	skydiveNoteWrittenImagesLocked()
	globalComputerUse.mu.Unlock()
}

func skydiveNoteWrittenImagesLocked() {
	if !skydiveBound() {
		return
	}
	skydiveWrote.pending = globalComputerUse.pendingModelImage
	skydiveWrote.last = globalComputerUse.lastModelImage
	skydiveWrote.ok = true
}

// clearComputerUseModelImages drops both the image about to be attached and
// the one a later target click would ground on. A full-monitor fallback is
// not a picture of the window just operated, so neither image stays current.
func clearComputerUseModelImages() {
	globalComputerUse.mu.Lock()
	globalComputerUse.pendingModelImage = ""
	globalComputerUse.lastModelImage = ""
	skydiveNoteWrittenImagesLocked()
	globalComputerUse.mu.Unlock()
}

func takePendingComputerUseModelImage() (string, bool) {
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	img := globalComputerUse.pendingModelImage
	globalComputerUse.pendingModelImage = ""
	skydiveNoteWrittenImagesLocked()
	if img == "" {
		return "", false
	}
	return img, true
}

func attachPendingComputerUseModelImage(result agent.ToolExecutionResult) agent.ToolExecutionResult {
	img, ok := takePendingComputerUseModelImage()
	if !ok {
		return result
	}
	result.ModelImages = append(result.ModelImages, agent.ToolModelImage{
		MIME:   "image/png",
		Base64: img,
	})
	return result
}

// prepareVisionScreenshot resizes a capture for the chat model and returns
// the (possibly smaller) PNG plus the image pixel size the model will see.
func prepareVisionScreenshot(pngB64 string) (out string, vw, vh int) {
	out = pngB64
	if w, h, ok := decodeImageSizeB64(pngB64); ok {
		vw, vh = w, h
	}
	resized, rw, rh, err := resizePNGBase64MaxEdge(pngB64, computerUseVisionMaxEdge)
	if err != nil {
		log.Printf("[computer-use] vision resize: %v", err)
		return out, vw, vh
	}
	out, vw, vh = resized, rw, rh
	if ExceedsImageSizeLimit(out, computerUseVisionMaxBytes) {
		if ds, err := remote.DownsizeScreenshotBase64(out, computerUseVisionMaxBytes); err == nil {
			out = ds
			if w, h, ok := decodeImageSizeB64(out); ok {
				vw, vh = w, h
			}
		}
	}
	return out, vw, vh
}

func resizePNGBase64MaxEdge(pngB64 string, maxEdge int) (string, int, int, error) {
	if maxEdge <= 0 {
		maxEdge = computerUseVisionMaxEdge
	}
	raw, err := base64.StdEncoding.DecodeString(pngB64)
	if err != nil {
		return "", 0, 0, fmt.Errorf("decode: %w", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, fmt.Errorf("png: %w", err)
	}
	b := img.Bounds()
	origW, origH := b.Dx(), b.Dy()
	if origW <= 0 || origH <= 0 {
		return pngB64, origW, origH, nil
	}
	long := origW
	if origH > long {
		long = origH
	}
	if long <= maxEdge {
		return pngB64, origW, origH, nil
	}
	newW := origW * maxEdge / long
	newH := origH * maxEdge / long
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	for y := 0; y < newH; y++ {
		srcY := b.Min.Y + y*origH/newH
		for x := 0; x < newW; x++ {
			srcX := b.Min.X + x*origW/newW
			dst.Set(x, y, img.At(srcX, srcY))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return "", 0, 0, err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), newW, newH, nil
}
