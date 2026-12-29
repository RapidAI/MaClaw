package petpack

import (
	"image"
	"testing"
)

func loadRagdollForBench(b *testing.B) (*RigRenderer, *CharacterRenderer) {
	b.Helper()
	reg := NewRegistry(b.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		b.Fatal(err)
	}
	resolved, err := reg.Resolve(DefaultPackID, VariantDefault)
	if err != nil {
		b.Fatal(err)
	}
	rr, err := NewRigRenderer(resolved)
	if err != nil || rr == nil {
		b.Fatalf("NewRigRenderer: %v", err)
	}
	cr, err := NewCharacterRenderer(resolved)
	if err != nil || cr == nil {
		b.Fatalf("NewCharacterRenderer: %v", err)
	}
	return rr, cr
}

func BenchmarkRagdollRigRender88(b *testing.B) {
	rr, _ := loadRagdollForBench(b)
	clips := []string{"walk_loop", "expr_calm", "gaze_wander", "secondary_idle"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if frame := rr.RenderClips(clips, (i*33)%640, 88); frame == nil {
			b.Fatal("nil frame")
		}
	}
}

func BenchmarkRagdollRigRender240(b *testing.B) {
	rr, _ := loadRagdollForBench(b)
	clips := []string{"walk_loop", "expr_calm", "gaze_wander", "secondary_idle"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if frame := rr.RenderClips(clips, (i*33)%640, 240); frame == nil {
			b.Fatal("nil frame")
		}
	}
}

func BenchmarkRagdollCharacterSteady240(b *testing.B) {
	_, cr := loadRagdollForBench(b)
	_ = cr.RenderState(StateIdle, 0, 240)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if frame := cr.RenderState(StateIdle, int64(i*33), 240); frame == nil {
			b.Fatal("nil frame")
		}
	}
}

func BenchmarkRagdollCharacterCrossfade240(b *testing.B) {
	_, cr := loadRagdollForBench(b)
	_ = cr.RenderState(StateIdle, 0, 240)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ts := int64(i * 1000)
		// Trigger a transition every call so crossfade path is exercised.
		if i%2 == 0 {
			_ = cr.RenderState(StateThinking, ts, 240)
			if frame := cr.RenderState(StateThinking, ts+80, 240); frame == nil {
				b.Fatal("nil frame")
			}
		} else {
			_ = cr.RenderState(StateListening, ts, 240)
			if frame := cr.RenderState(StateListening, ts+80, 240); frame == nil {
				b.Fatal("nil frame")
			}
		}
	}
}

func BenchmarkRagdollCharacterSteadyInto240(b *testing.B) {
	_, cr := loadRagdollForBench(b)
	dst := image.NewNRGBA(image.Rect(0, 0, 240, 240))
	_ = cr.RenderStateInto(dst, StateIdle, 0, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !cr.RenderStateInto(dst, StateIdle, int64(i*33), false) {
			b.Fatal("render failed")
		}
	}
}
