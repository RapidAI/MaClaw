package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"
)

func skydiveTestDiagEntries() []skydiveDiagEntry {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	out := make([]skydiveDiagEntry, len(skydiveRT.diagRing))
	copy(out, skydiveRT.diagRing)
	return out
}

func skydiveTestStatusReason() string {
	r, _ := skydiveStatusSnapshot()["reason"].(string)
	return r
}

func skydiveTestMakePNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// N3b: when the previous action had no visible effect or failed, a check
// verdict claiming done:true without concrete evidence must be downgraded
// to done_unverified instead of disarming the session.
func TestSkydiveConsumeCheckEvidenceGate(t *testing.T) {
	t.Run("blocks_done_after_no_effect_without_evidence", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRT.mu.Lock()
		skydiveRT.lastNoEffect = true
		actorGen := skydiveRT.actorGen
		observeGen := skydiveRT.observeGen
		skydiveRT.mu.Unlock()

		skydiveConsumeCheck(nil, `{"done":true,"continue":false,"say":"好了"}`, false, actorGen, observeGen)
		if armed, _ := skydiveRuntimeSnapshot(); !armed {
			t.Fatal("session disarmed despite lastNoEffect and empty evidence")
		}
		found := false
		for _, e := range skydiveTestDiagEntries() {
			if e.Phase == "check" && e.CheckVerdict == "done_unverified" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing done_unverified diagnostic in %+v", skydiveTestDiagEntries())
		}
	})

	t.Run("blocks_done_after_failed_beat_without_evidence", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRT.mu.Lock()
		skydiveRT.recentBeats = []skydiveBeatRecord{{Tool: "computer_click", ResultOK: false}}
		actorGen := skydiveRT.actorGen
		observeGen := skydiveRT.observeGen
		skydiveRT.mu.Unlock()

		skydiveConsumeCheck(nil, `{"done":true,"continue":false,"say":"好了"}`, false, actorGen, observeGen)
		if armed, _ := skydiveRuntimeSnapshot(); !armed {
			t.Fatal("session disarmed despite failed last beat and empty evidence")
		}
	})

	t.Run("allows_done_after_no_effect_when_evidence_present", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRT.mu.Lock()
		skydiveRT.lastNoEffect = true
		actorGen := skydiveRT.actorGen
		observeGen := skydiveRT.observeGen
		skydiveRT.mu.Unlock()

		skydiveConsumeCheck(nil, `{"done":true,"continue":false,"evidence":"保存成功提示已显示","say":"已完成"}`, false, actorGen, observeGen)
		if armed, _ := skydiveRuntimeSnapshot(); armed || skydiveTestStatusReason() != skydiveReasonDone {
			t.Fatalf("armed=%v reason=%q, want disarmed with done when evidence supplied", armed, skydiveTestStatusReason())
		}
	})

	t.Run("allows_done_when_no_contradiction", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRT.mu.Lock()
		skydiveRT.recentBeats = []skydiveBeatRecord{{Tool: "computer_click", ResultOK: true}}
		actorGen := skydiveRT.actorGen
		observeGen := skydiveRT.observeGen
		skydiveRT.mu.Unlock()

		skydiveConsumeCheck(nil, `{"done":true,"continue":false,"say":"已完成"}`, false, actorGen, observeGen)
		if armed, _ := skydiveRuntimeSnapshot(); armed || skydiveTestStatusReason() != skydiveReasonDone {
			t.Fatalf("armed=%v reason=%q, want disarmed with done", armed, skydiveTestStatusReason())
		}
	})
}

// N4: conservative argument repair for stringified coordinates/args across
// single JSON, JSON array, embedded JSON and DSL, plus vision-space sanity.
func TestSkydiveN4ArgRepairAndValidation(t *testing.T) {
	c := skydiveParseAction(`{"tool":"computer_click","x":"320","y":240.6}`)
	if c.Tool != "computer_click" || c.Args["x"] != 320 || c.Args["y"] != 241 {
		t.Fatalf("single JSON repair failed: %+v", c)
	}
	c2 := skydiveParseAction(`{"tool":"computer_click","args":"{\"x\":\"100\",\"y\":200}"}`)
	if c2.Tool != "computer_click" || c2.Args["x"] != 100 || c2.Args["y"] != 200 {
		t.Fatalf("stringified args repair failed: %+v", c2)
	}
	batch := skydiveParseActions(`[{"tool":"computer_scroll","delta_y":"-3"},{"tool":"computer_scroll","delta_y":3.0}]`)
	if len(batch) != 2 || batch[0].Args["delta_y"] != -3 || batch[1].Args["delta_y"] != 3 {
		t.Fatalf("array repair failed: %+v", batch)
	}
	emb := skydiveParseActions("好的：\n{\"tool\":\"computer_click\",\"args\":\"{\\\"x\\\":50,\\\"y\\\":60}\"}")
	if len(emb) != 1 || emb[0].Args["x"] != 50 || emb[0].Args["y"] != 60 {
		t.Fatalf("embedded JSON repair failed: %+v", emb)
	}
	dsl := skydiveParseActions("click 320, 240.0")
	if len(dsl) != 1 || dsl[0].Args["x"] != 320 || dsl[0].Args["y"] != 240 {
		t.Fatalf("DSL float/comma repair failed: %+v", dsl)
	}
	// Malformed non-numeric coordinate must be rejected as none rather than
	// silently defaulting to (0, 0), both at top-level and inside args.
	if bad := skydiveParseAction(`{"tool":"computer_click","x":"abc","y":10}`); bad.Tool != "none" {
		t.Fatalf("malformed x accepted: %+v", bad)
	}
	if bad := skydiveParseAction(`{"tool":"computer_click","args":{"x":"abc","y":10}}`); bad.Tool != "none" {
		t.Fatalf("malformed nested args.x accepted: %+v", bad)
	}
	// Explicit (0, 0) coordinates in JSON zoom must be preserved in Args.
	z0 := skydiveParseAction(`{"tool":"zoom","x":0,"y":0,"width":100,"height":100}`)
	if z0.Tool != "zoom" || z0.Args["x"] != 0 || z0.Args["y"] != 0 || z0.Args["width"] != 100 {
		t.Fatalf("JSON zoom at (0,0) lost origin coords: %+v", z0)
	}
	// JSON template placeholder x:0, y:0 alongside ref must not shadow ref.
	refWithZero := skydiveParseAction(`{"tool":"computer_click","ref":"e3","x":0,"y":0}`)
	if refWithZero.Tool != "computer_click" || refWithZero.Args["ref"] != "e3" {
		t.Fatalf("ref click with zero placeholder failed: %+v", refWithZero)
	}
	if _, hasX := refWithZero.Args["x"]; hasX {
		t.Fatalf("placeholder x:0 leaked onto ref click: %+v", refWithZero.Args)
	}
	if skydiveToolArgsValid(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": -1, "y": 10}}) {
		t.Fatal("negative click x accepted")
	}
	if skydiveToolArgsValid(skydiveToolCall{Tool: "computer_drag", Args: map[string]interface{}{"from_x": 10, "from_y": 20, "to_x": 10, "to_y": 20}}) {
		t.Fatal("zero-distance drag accepted")
	}
	if !skydiveToolArgsValid(skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{}}) {
		t.Fatal("default scroll rejected")
	}
}

// N5: local screenshot zoom crops in memory, remaps pixel coordinates back
// to original vision space deterministically, blocks recursive zoom, blocks
// partial-source zoom, and never touches A5's reference-image slot.
func TestSkydiveN5ZoomCropAndRemap(t *testing.T) {
	// DSL parsing for zoom verb.
	parsed := skydiveParseActions("zoom 100 200 300 200")
	if len(parsed) != 1 || parsed[0].Tool != "zoom" ||
		parsed[0].Args["x"] != 100 || parsed[0].Args["y"] != 200 ||
		parsed[0].Args["width"] != 300 || parsed[0].Args["height"] != 200 {
		t.Fatalf("zoom DSL parse failed: %+v", parsed)
	}

	// Crop + deterministic remap check.
	imgB64 := skydiveTestMakePNG(t, 1000, 800)
	cropB64, cropRect, outW, outH, ok := skydiveZoomCropImage(imgB64, 1000, 800, 100, 200, 200, 100)
	if !ok || cropB64 == "" || cropRect != (skydiveRect{X: 100, Y: 200, W: 200, H: 100}) {
		t.Fatalf("crop failed: ok=%v rect=%+v", ok, cropRect)
	}
	if outW != 800 || outH != 400 {
		t.Fatalf("expected 4x capped upscale 800x400, got %dx%d", outW, outH)
	}
	// Center of crop (400, 200) must map back to (100+100, 200+50) = (200, 250).
	vx, vy := skydiveZoomRemapPoint(400, 200, cropRect, outW, outH, 1000, 800)
	if vx != 200 || vy != 250 {
		t.Fatalf("remap center=(%d,%d), want (200,250)", vx, vy)
	}

	// End-to-end skydiveResolveZoom: remaps click, preserves A5 reference hash,
	// blocks recursive zoom, and refuses partial source.
	skydiveV6Arm(t)
	prevZoom := skydiveAskModelZoom
	t.Cleanup(func() { skydiveAskModelZoom = prevZoom })

	skydiveRT.mu.Lock()
	skydiveRT.lastModelImageHash = "orig-hash"
	skydiveRT.mu.Unlock()

	skydiveAskModelZoom = func(ctx context.Context, a *App, prompt, observeText, cropImg string, cw, ch int) ([]skydiveToolCall, error) {
		if cropImg == "" || cw != 800 || ch != 400 {
			t.Fatalf("unexpected crop dimensions %dx%d", cw, ch)
		}
		return []skydiveToolCall{{Tool: "computer_click", Args: map[string]interface{}{"x": 400, "y": 200}}}, nil
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	zoomCall := []skydiveToolCall{{Tool: "zoom", Args: map[string]interface{}{"x": 100, "y": 200, "width": 200, "height": 100}}}
	res, used, err := skydiveResolveZoom(beat, context.Background(), nil, skydiveSourceVoice, "base", "obs", imgB64, 1000, 800, zoomCall)
	if err != nil || !used || len(res) != 1 || res[0].Tool != "computer_click" {
		t.Fatalf("resolve zoom failed: res=%+v used=%v err=%v", res, used, err)
	}
	if res[0].Args["x"] != 200 || res[0].Args["y"] != 250 {
		t.Fatalf("remapped click=(%v,%v), want (200,250)", res[0].Args["x"], res[0].Args["y"])
	}
	skydiveRT.mu.Lock()
	gotHash := skydiveRT.lastModelImageHash
	skydiveRT.mu.Unlock()
	if gotHash != "orig-hash" {
		t.Fatalf("zoom polluted A5 reference hash: got %q want orig-hash", gotHash)
	}

	// Recursive zoom is downgraded to none.
	skydiveAskModelZoom = func(ctx context.Context, a *App, prompt, observeText, cropImg string, cw, ch int) ([]skydiveToolCall, error) {
		return []skydiveToolCall{{Tool: "zoom", Args: map[string]interface{}{"x": 0, "y": 0, "width": 50, "height": 50}}}, nil
	}
	res, _, err = skydiveResolveZoom(beat, context.Background(), nil, skydiveSourceVoice, "base", "obs", imgB64, 1000, 800, zoomCall)
	if err != nil || len(res) != 1 || res[0].Tool != "none" {
		t.Fatalf("recursive zoom not downgraded to none: res=%+v err=%v", res, err)
	}

	// Partial source never zooms.
	res, used, err = skydiveResolveZoom(beat, context.Background(), nil, skydiveSourcePartial, "base", "obs", imgB64, 1000, 800, zoomCall)
	if err != nil || used || len(res) != 1 || res[0].Tool != "none" {
		t.Fatalf("partial source zoom not blocked: res=%+v used=%v err=%v", res, used, err)
	}

	// Zoom model error advances consecutive model failure count.
	skydiveAskModelZoom = func(ctx context.Context, a *App, prompt, observeText, cropImg string, cw, ch int) ([]skydiveToolCall, error) {
		return nil, errors.New("zoom provider error")
	}
	skydiveRT.mu.Lock()
	skydiveRT.modelFailures = 0
	skydiveRT.mu.Unlock()
	if _, _, err := skydiveResolveZoom(beat, context.Background(), nil, skydiveSourceVoice, "base", "obs", imgB64, 1000, 800, zoomCall); err == nil {
		t.Fatal("expected zoom error")
	}
	skydiveRT.mu.Lock()
	fails := skydiveRT.modelFailures
	skydiveRT.mu.Unlock()
	if fails != 1 {
		t.Fatalf("zoom model error modelFailures=%d, want 1", fails)
	}
}

// N6: transient model errors (e.g. 503) retry at most once on voice/wake
// without recording failure or double-counting Phase:"model", while 401 and
// partial source do not retry.
func TestSkydiveN6TransientModelRetry(t *testing.T) {
	skydiveV6Arm(t)
	prevAsk := skydiveAskModel
	prevSleep := skydiveRetrySleepFn
	t.Cleanup(func() {
		skydiveAskModel = prevAsk
		skydiveRetrySleepFn = prevSleep
	})
	skydiveRetrySleepFn = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }

	// 1. Voice + transient 503 -> retries once and succeeds; modelFailures stays 0;
	// only one Phase:"model" entry plus one Phase:"model_retry" entry.
	attempts := 0
	skydiveAskModel = func(ctx context.Context, a *App, prompt, observeText, image string, vw, vh int) (skydiveToolCall, error) {
		attempts++
		if attempts == 1 {
			return skydiveToolCall{}, errors.New("HTTP 503 Service Unavailable")
		}
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	calls, err := skydiveCallModel(beat, context.Background(), nil, skydiveSourceVoice, "p", "o", "", 0, 0)
	if err != nil || attempts != 2 || len(calls) != 1 || calls[0].Tool != "computer_click" {
		t.Fatalf("transient retry failed: calls=%+v attempts=%d err=%v", calls, attempts, err)
	}
	modelEntries, retryEntries := 0, 0
	for _, e := range skydiveTestDiagEntries() {
		if e.Phase == "model" {
			modelEntries++
		}
		if e.Phase == "model_retry" {
			retryEntries++
		}
	}
	if modelEntries != 1 || retryEntries != 1 {
		t.Fatalf("diag counts model=%d retry=%d, want 1 and 1", modelEntries, retryEntries)
	}

	// 2. Permanent 401 -> no retry.
	attempts = 0
	skydiveAskModel = func(ctx context.Context, a *App, prompt, observeText, image string, vw, vh int) (skydiveToolCall, error) {
		attempts++
		return skydiveToolCall{}, errors.New("HTTP 401 Unauthorized")
	}
	if _, err := skydiveCallModel(beat, context.Background(), nil, skydiveSourceVoice, "p", "o", "", 0, 0); err == nil || attempts != 1 {
		t.Fatalf("401 should not retry: attempts=%d err=%v", attempts, err)
	}

	// 3. Partial source -> no retry even on 503.
	attempts = 0
	skydiveAskModel = func(ctx context.Context, a *App, prompt, observeText, image string, vw, vh int) (skydiveToolCall, error) {
		attempts++
		return skydiveToolCall{}, errors.New("HTTP 503 Service Unavailable")
	}
	if _, err := skydiveCallModel(beat, context.Background(), nil, skydiveSourcePartial, "p", "o", "", 0, 0); err == nil || attempts != 1 {
		t.Fatalf("partial should not retry: attempts=%d err=%v", attempts, err)
	}

	// 4. Error message containing "typeof" must not false-match EOF transient retry.
	if skydiveIsTransientModelErr(errors.New("invalid typeof value")) {
		t.Fatal("typeof error falsely classified as transient")
	}
}
