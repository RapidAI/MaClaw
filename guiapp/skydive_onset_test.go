package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"sync/atomic"
	"testing"
	"time"
)

func skydiveTestSetLastModelImage(t *testing.T, value string) {
	t.Helper()
	globalComputerUse.mu.Lock()
	prev := globalComputerUse.lastModelImage
	globalComputerUse.lastModelImage = value
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.lastModelImage = prev
		globalComputerUse.mu.Unlock()
	})
}

func TestSkydiveReferenceFrameFreshAndFingerprint(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveTestSetLastModelImage(t, "ref-image")
	skydiveNoteModelImageSent("ref-image")
	if got := skydiveReferenceFrame("new-image"); got != "ref-image" {
		t.Fatalf("fresh reference=%q, want ref-image", got)
	}
	// Another flow replaced the shared slot: fingerprint mismatch.
	skydiveTestSetLastModelImage(t, "other-image")
	if got := skydiveReferenceFrame("new-image"); got != "" {
		t.Fatalf("foreign image attached: %q", got)
	}
	skydiveTestSetLastModelImage(t, "ref-image")
	// Stale metadata: outside the freshness window.
	skydiveRT.mu.Lock()
	skydiveRT.lastModelImageAt = skydiveNowFn().Add(-2 * time.Second)
	skydiveRT.mu.Unlock()
	if got := skydiveReferenceFrame("new-image"); got != "" {
		t.Fatalf("stale reference attached: %q", got)
	}
	skydiveRT.mu.Lock()
	skydiveRT.lastModelImageAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
	// The current image itself is not a reference.
	if got := skydiveReferenceFrame("ref-image"); got != "" {
		t.Fatalf("current image used as reference: %q", got)
	}
}

func TestSkydiveReferenceAttachedThroughCallModel(t *testing.T) {
	app := skydiveLocalArm(t)
	skydiveTestSetLastModelImage(t, "prev-image")
	skydiveNoteModelImageSent("prev-image")
	prevWithRef := skydiveAskModelWithReference
	t.Cleanup(func() { skydiveAskModelWithReference = prevWithRef })
	var plainCalls, refCalls atomic.Int64
	var gotRef atomic.Value
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		plainCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveAskModelWithReference = func(_ context.Context, _ *App, _, _ string, _ string, _, _ int, reference string) (skydiveToolCall, error) {
		refCalls.Add(1)
		gotRef.Store(reference)
		return skydiveToolCall{Tool: "none"}, nil
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, err := skydiveCallModel(beat, context.Background(), app, skydiveSourceVoice, "prompt", "observed", "new-image", 100, 100); err != nil {
		t.Fatal(err)
	}
	if refCalls.Load() != 1 || plainCalls.Load() != 0 {
		t.Fatalf("plain=%d withRef=%d", plainCalls.Load(), refCalls.Load())
	}
	if got, _ := gotRef.Load().(string); got != "prev-image" {
		t.Fatalf("reference=%q, want prev-image", got)
	}
	// The current image is now the next reference candidate.
	skydiveRT.mu.Lock()
	hash := skydiveRT.lastModelImageHash
	skydiveRT.mu.Unlock()
	if hash != skydiveImageFingerprint("new-image") {
		t.Fatalf("recorded hash=%q", hash)
	}
}

// A test that stubs only the single-action seam must not fall through to
// the reference seam when a fresh reference frame is available: the
// reference seam's default issues a real model request.
func TestSkydiveCallModelStubbedSeamWinsOverReference(t *testing.T) {
	app := skydiveLocalArm(t)
	skydiveTestSetLastModelImage(t, "prev-image")
	skydiveNoteModelImageSent("prev-image")
	var plainCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		plainCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, err := skydiveCallModel(beat, context.Background(), app, skydiveSourceVoice, "prompt", "observed", "new-image", 100, 100); err != nil {
		t.Fatal(err)
	}
	if plainCalls.Load() != 1 {
		t.Fatalf("stubbed seam called %d times, want 1", plainCalls.Load())
	}
}

func TestSkydiveReferenceDisabledByEnv(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_REFERENCE", "off")
	app := skydiveLocalArm(t)
	skydiveTestSetLastModelImage(t, "prev-image")
	skydiveNoteModelImageSent("prev-image")
	prevWithRef := skydiveAskModelWithReference
	t.Cleanup(func() { skydiveAskModelWithReference = prevWithRef })
	var plainCalls, refCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		plainCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveAskModelWithReference = func(context.Context, *App, string, string, string, int, int, string) (skydiveToolCall, error) {
		refCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, err := skydiveCallModel(beat, context.Background(), app, skydiveSourceVoice, "prompt", "observed", "new-image", 100, 100); err != nil {
		t.Fatal(err)
	}
	if plainCalls.Load() != 1 || refCalls.Load() != 0 {
		t.Fatalf("plain=%d withRef=%d", plainCalls.Load(), refCalls.Load())
	}
}

func TestSkydiveDisarmClearsReferenceMetadata(t *testing.T) {
	skydiveLocalArm(t)
	skydiveNoteModelImageSent("some-image")
	skydiveDisarmFromControl()
	skydiveRT.mu.Lock()
	at, hash := skydiveRT.lastModelImageAt, skydiveRT.lastModelImageHash
	skydiveRT.mu.Unlock()
	if !at.IsZero() || hash != "" {
		t.Fatalf("disarm left reference metadata: at=%v hash=%q", at, hash)
	}
}

func skydiveTestPNGBase64(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestSkydiveModelMessagesWithReference(t *testing.T) {
	globalComputerUse.mu.Lock()
	prevKnown, prevTurn := globalComputerUse.turnVisionKnown, globalComputerUse.turnVision
	globalComputerUse.turnVisionKnown = true
	globalComputerUse.turnVision = true
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.turnVisionKnown = prevKnown
		globalComputerUse.turnVision = prevTurn
		globalComputerUse.mu.Unlock()
	})
	latest := skydiveTestPNGBase64(t, 2, 2)
	reference := skydiveTestPNGBase64(t, 1, 1)
	messages, drop := skydiveModelMessagesWithReference("prompt", "observed", latest, 2, 2, reference)
	if drop != "" || len(messages) != 2 {
		t.Fatalf("messages=%d drop=%q", len(messages), drop)
	}
	user, ok := messages[1].(map[string]interface{})
	if !ok {
		t.Fatalf("user message type %T", messages[1])
	}
	parts, ok := user["content"].([]interface{})
	if !ok || len(parts) != 4 {
		t.Fatalf("content parts=%v, want 4 (text, latest, marker, reference)", parts)
	}
	marker, _ := parts[2].(map[string]interface{})["text"].(string)
	if marker != skydiveReferenceMarkerText {
		t.Fatalf("marker=%q", marker)
	}
	refPart, _ := parts[3].(map[string]interface{})
	if refPart["type"] != "image_url" {
		t.Fatalf("reference part=%v", parts[3])
	}
}
