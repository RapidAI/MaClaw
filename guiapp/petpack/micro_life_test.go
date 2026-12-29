package petpack

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestRigNewFeaturesValidationAndRendering(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "rig"), 0o755); err != nil {
		t.Fatal(err)
	}
	red := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	blue := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			red.SetNRGBA(x, y, color.NRGBA{R: 220, G: 60, B: 60, A: 255})
			blue.SetNRGBA(x, y, color.NRGBA{R: 60, G: 100, B: 230, A: 255})
		}
	}
	writePNG(t, filepath.Join(dir, "rig", "red.png"), red)
	writePNG(t, filepath.Join(dir, "rig", "blue.png"), blue)

	rigJSON := `{
	  "version": 1,
	  "bones": [
	    {"name":"root","x":128,"y":128},
	    {"name":"tail","parent":"root","y":20}
	  ],
	  "slots": [
	    {"name":"body","bone":"root","texture":"rig/red.png","pivot_x":0.5,"pivot_y":0.25,"z":1},
	    {"name":"tail","bone":"tail","texture":"rig/red.png","z":0}
	  ],
	  "springs": [
	    {"bone":"tail","stiffness":160,"damping":10,"max_angle":30,"drag_factor":0.8,"wind_amp":3,"wind_freq":0.8}
	  ],
	  "clips": {
	    "idle": {
	      "duration_ms": 1000,
	      "loop": true,
	      "tracks": {
	        "root": [
	          {"at_ms":0,"skew_x":0,"rotate":0},
	          {"at_ms":500,"skew_x":15,"rotate":10,"ease":"spring"},
	          {"at_ms":1000,"skew_x":0,"rotate":0,"ease":"bounce"}
	        ],
	        "body": [
	          {"at_ms":0,"tint":"#FFFFFF","texture":"rig/red.png"},
	          {"at_ms":600,"tint":"#80C0FF","texture":"rig/blue.png","ease":"step"},
	          {"at_ms":1000,"tint":"#80C0FF","texture":"rig/blue.png"}
	        ]
	      }
	    }
	  }
	}`
	if err := os.WriteFile(filepath.Join(dir, "rig", "test.pet-rig.json"), []byte(rigJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	assets := &PetPackRigAssets{
		Definition: "rig/test.pet-rig.json",
		Textures:   []string{"rig/red.png", "rig/blue.png"},
	}
	resolved := &ResolvedPack{Renderer: RendererSkeleton, Rig: assets, AssetFS: os.DirFS(dir)}
	rr, err := NewRigRenderer(resolved)
	if err != nil || rr == nil {
		t.Fatalf("NewRigRenderer failed: %v", err)
	}
	early := rr.RenderClip("idle", 100, 128)
	late := rr.RenderClip("idle", 700, 128)
	if early == nil || late == nil {
		t.Fatal("nil rendered frames")
	}
	// At t=100, texture is red; at t=700, texture swapped to blue with blue tint.
	var earlyR, earlyB, lateR, lateB int64
	for i := 0; i+3 < len(early.Pix); i += 4 {
		if early.Pix[i+3] > 200 {
			earlyR += int64(early.Pix[i])
			earlyB += int64(early.Pix[i+2])
		}
		if late.Pix[i+3] > 200 {
			lateR += int64(late.Pix[i])
			lateB += int64(late.Pix[i+2])
		}
	}
	if earlyR <= earlyB {
		t.Fatalf("expected red-dominant early frame, got R=%d B=%d", earlyR, earlyB)
	}
	if lateB <= lateR {
		t.Fatalf("expected blue-dominant swapped/tinted late frame, got R=%d B=%d", lateR, lateB)
	}
	if m := rr.Metrics(); m.FramesRendered < 2 {
		t.Fatalf("expected >=2 frames recorded in metrics, got %+v", m)
	}
}

func TestRigValidationRejectsInvalidNewFields(t *testing.T) {
	assets := &PetPackRigAssets{Definition: "rig/pet-rig.json", Textures: []string{"rig/body.png"}}
	base := func() *Rig {
		return &Rig{
			Version: 1,
			Bones:   []RigBone{{Name: "root"}},
			Slots:   []RigSlot{{Name: "body", Bone: "root", Texture: "rig/body.png"}},
			Clips:   map[string]RigClip{"idle": {DurationMS: 500, Loop: true}},
		}
	}
	// Bad pivot
	r := base()
	r.Slots[0].PivotX = 1.5
	if err := ValidateRig(r, assets); err == nil {
		t.Fatal("expected invalid pivot_x rejection")
	}
	// Bad skew
	r = base()
	r.Clips["idle"] = RigClip{DurationMS: 500, Tracks: map[string][]RigKeyframe{"root": {{AtMS: 0, SkewX: 80}}}}
	if err := ValidateRig(r, assets); err == nil {
		t.Fatal("expected invalid skew_x rejection")
	}
	// Bad tint
	r = base()
	r.Clips["idle"] = RigClip{DurationMS: 500, Tracks: map[string][]RigKeyframe{"body": {{AtMS: 0, Tint: "pink"}}}}
	if err := ValidateRig(r, assets); err == nil {
		t.Fatal("expected invalid tint rejection")
	}
	// Undeclared swap texture
	r = base()
	r.Clips["idle"] = RigClip{DurationMS: 500, Tracks: map[string][]RigKeyframe{"body": {{AtMS: 0, Texture: "rig/evil.png"}}}}
	if err := ValidateRig(r, assets); err == nil {
		t.Fatal("expected undeclared texture swap rejection")
	}
	// Invalid spring bone
	r = base()
	r.Springs = []RigSpring{{Bone: "missing"}}
	if err := ValidateRig(r, assets); err == nil {
		t.Fatal("expected missing spring bone rejection")
	}
}

func TestMicroLifeLookAtSpringsAndSpeech(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		t.Fatal(err)
	}
	resolved, err := reg.Resolve(DefaultPackID, VariantDefault)
	if err != nil {
		t.Fatal(err)
	}
	cr, err := NewCharacterRenderer(resolved)
	if err != nil || cr == nil {
		t.Fatal(err)
	}
	cr.SetAutoBlink(false)

	base := cr.RenderState(StateIdle, 1000, 128)
	if base == nil {
		t.Fatal("nil base frame")
	}

	// Cursor look-at right should shift head/eyes smoothly.
	cr.SetLookTarget(1.0, -0.5, true)
	var looked *image.NRGBA
	for step := 1; step <= 8; step++ {
		looked = cr.RenderState(StateIdle, 1000+int64(step*33), 128)
	}
	if n, _, _, _, _ := changedPixelBox(base, looked); n < 40 {
		t.Fatalf("look-at produced too little visual change: %d pixels", n)
	}

	// Speech lip-sync should modulate mouth scale when speaking.
	cr.SetLookTarget(0, 0, false)
	cr.SetSpeechLevel(0.9)
	spoke := cr.RenderState(StateSpeaking, 2000, 128)
	if spoke == nil {
		t.Fatal("nil speaking frame")
	}

	// Timed emotion should override face until expiry, clear, and restart from t=0 on repeat.
	if !cr.SetTimedEmotion("expr_pout", "gaze_center", 500, 3000) {
		t.Fatal("SetTimedEmotion rejected valid expression")
	}
	if cr.layerSince["expr_pout"] != 3000 {
		t.Fatalf("layerSince[expr_pout] = %d, want 3000", cr.layerSince["expr_pout"])
	}
	pouting := cr.RenderState(StateIdle, 3100, 128)
	recovered := cr.RenderState(StateIdle, 3600, 128)
	if pouting == nil || recovered == nil {
		t.Fatal("nil timed emotion frames")
	}
	if !cr.SetTimedEmotion("expr_pout", "gaze_center", 500, 9000) {
		t.Fatal("repeat SetTimedEmotion failed")
	}
	if cr.layerSince["expr_pout"] != 9000 {
		t.Fatalf("repeat SetTimedEmotion did not reset layerSince: got %d, want 9000", cr.layerSince["expr_pout"])
	}

	// RenderStateInto should match RenderStateFlipped and honor flipX.
	bufA := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	if !cr.RenderStateInto(bufA, StateIdle, 4000, false) {
		t.Fatal("RenderStateInto returned false")
	}
	bufB := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	if !cr.RenderStateInto(bufB, StateIdle, 4000, true) {
		t.Fatal("RenderStateInto flipped returned false")
	}
	if opaquePixels(bufA) == 0 || opaquePixels(bufB) == 0 {
		t.Fatal("empty RenderStateInto frames")
	}
	if math.Abs(float64(opaquePixels(bufA)-opaquePixels(bufB))) > 120 {
		t.Fatalf("flipped pixel count diverged: normal=%d flipped=%d", opaquePixels(bufA), opaquePixels(bufB))
	}
	if m := cr.Metrics(); m.FramesRendered < 5 {
		t.Fatalf("character metrics not populated: %+v", m)
	}
}

func TestEaseRigCurvesBounds(t *testing.T) {
	for _, mode := range []string{"", "linear", "ease-in", "ease-out", "ease-in-out", "spring", "bounce", "step"} {
		if got := easeRig(0, mode); math.Abs(got) > 1e-6 {
			t.Fatalf("easeRig(0, %q) = %v, want 0", mode, got)
		}
		if got := easeRig(1, mode); math.Abs(got-1) > 1e-6 {
			t.Fatalf("easeRig(1, %q) = %v, want 1", mode, got)
		}
		mid := easeRig(0.5, mode)
		if math.IsNaN(mid) || math.IsInf(mid, 0) {
			t.Fatalf("easeRig(0.5, %q) = %v", mode, mid)
		}
	}
	// Spring should overshoot > 1 slightly around t=0.4.
	if easeRig(0.4, "spring") <= 1.0 {
		t.Fatalf("expected spring easing overshoot > 1 at t=0.4, got %v", easeRig(0.4, "spring"))
	}
	// Step should hold 0 until t=1.
	if easeRig(0.99, "step") != 0 {
		t.Fatalf("expected step easing to hold 0 at 0.99, got %v", easeRig(0.99, "step"))
	}
	// Mixed-case ease mode falls back cleanly to lowercase match.
	if got, want := easeRig(0.4, "Spring"), easeRig(0.4, "spring"); math.Abs(got-want) > 1e-9 {
		t.Fatalf("easeRig(0.4, \"Spring\") = %v, want %v", got, want)
	}
}

func TestFindKeyframeSpanTailHold(t *testing.T) {
	// Verify both short (<= 8, linear scan) and long (> 8, binary search)
	// tracks consistently hold the final keyframe when at >= last.AtMS,
	// rather than leaking frames[0] as `before`.
	for _, count := range []int{2, 5, 8, 9, 16} {
		frames := make([]RigKeyframe, count)
		for i := range frames {
			frames[i] = RigKeyframe{
				AtMS:    i * 100,
				X:       float64(i),
				Texture: "",
			}
		}
		frames[0].Texture = "first.png"
		last := frames[count-1]

		before, after := findKeyframeSpan(frames, last.AtMS)
		if before.AtMS != last.AtMS || after.AtMS != last.AtMS {
			t.Fatalf("count=%d at=last: got (%d, %d), want (%d, %d)", count, before.AtMS, after.AtMS, last.AtMS, last.AtMS)
		}
		if before.Texture != "" {
			t.Fatalf("count=%d at=last leaked first keyframe texture %q", count, before.Texture)
		}

		before, after = findKeyframeSpan(frames, last.AtMS+500)
		if before.AtMS != last.AtMS || after.AtMS != last.AtMS {
			t.Fatalf("count=%d at>last: got (%d, %d), want (%d, %d)", count, before.AtMS, after.AtMS, last.AtMS, last.AtMS)
		}

		// Mid-track lookup should bracket strictly between adjacent keyframes.
		midIdx := count / 2
		before, after = findKeyframeSpan(frames, frames[midIdx].AtMS-25)
		if before.AtMS != frames[midIdx-1].AtMS || after.AtMS != frames[midIdx].AtMS {
			t.Fatalf("count=%d mid: got (%d, %d), want (%d, %d)", count, before.AtMS, after.AtMS, frames[midIdx-1].AtMS, frames[midIdx].AtMS)
		}
	}
}
