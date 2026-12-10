package petpack

import (
	"bytes"
	"image"
	"strings"
	"testing"
)

func TestPreviewReelRagdollPlaysHerOwnActions(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		t.Fatal(err)
	}
	resolved, err := reg.Resolve(DefaultPackID, VariantDefault)
	if err != nil || resolved == nil {
		t.Fatalf("resolve ragdoll: %v", err)
	}
	cr, err := NewCharacterRenderer(resolved)
	if err != nil || cr == nil {
		t.Fatalf("character renderer: %v", err)
	}
	spans := previewIdleSpans(cr)
	var bodies []string
	for _, span := range spans {
		bodies = append(bodies, span.body)
	}
	joined := strings.Join(bodies, " ")
	for _, want := range []string{"walk_loop", "run_loop", "jump_loop", "bend_loop", "sing_loop"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("preview plan %q is missing %s", joined, want)
		}
	}
	frames := samplePreviewSpans(cr, spans, 96)
	if len(frames) < 40 {
		t.Fatalf("preview frames = %d, want a full pass of her actions", len(frames))
	}
	if len(previewSigs(frames)) < 8 {
		t.Fatalf("preview collapsed to %d poses", len(previewSigs(frames)))
	}
	walkAt := 0
	havePrevious := false
	for _, span := range spans {
		n := previewDrawnSamples(span, havePrevious)
		if span.body == "walk_loop" {
			walkAt += n / 2
			break
		}
		walkAt += n
		if span.ms >= 1 && span.step.Body != "" {
			havePrevious = true
		}
	}
	if walkAt <= 0 || walkAt >= len(frames) {
		t.Fatalf("walk frame %d outside %d frames", walkAt, len(frames))
	}
	if len(previewSigs([]*image.NRGBA{frames[0], frames[walkAt]})) < 2 {
		t.Fatal("the walk frame matches the opening pose")
	}
}

func TestPreviewReelDoesNotReplayTheSeam(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		t.Fatal(err)
	}
	resolved, err := reg.Resolve(DefaultPackID, VariantDefault)
	if err != nil || resolved == nil {
		t.Fatalf("resolve ragdoll: %v", err)
	}
	cr, err := NewCharacterRenderer(resolved)
	if err != nil || cr == nil {
		t.Fatalf("character renderer: %v", err)
	}
	spans := previewIdleSpans(cr)
	frames := samplePreviewSpans(cr, spans, 96)
	raw := 0
	replayed := 0
	havePrevious := false
	cursor := 0
	var seam, after *image.NRGBA
	for _, span := range spans {
		if span.ms < 1 || span.step.Body == "" {
			continue
		}
		times := previewSampleTimes(span.ms)
		raw += len(times)
		drawn := previewDrawnSamples(span, havePrevious)
		if drawn < len(times) {
			replayed++
		}
		if span.body == "walk_loop" && drawn > 0 {
			seam = frames[cursor+drawn-1]
		}
		if seam != nil && after == nil && span.body == "walk_out" && drawn > 0 {
			after = frames[cursor]
		}
		cursor += drawn
		havePrevious = true
	}
	if replayed < 1 {
		t.Fatal("preview never crossfades, so the seam copy was not exercised")
	}
	if len(frames) != raw-replayed {
		t.Fatalf("frames = %d, want %d samples minus %d seam copies", len(frames), raw, replayed)
	}
	if seam == nil || after == nil || len(seam.Pix) == 0 || len(after.Pix) == 0 {
		t.Fatal("walk seam or the first drawn exit frame is missing")
	}
	if bytes.Equal(seam.Pix, after.Pix) {
		t.Fatal("the frame after the walk seam is the seam again")
	}
}

// previewDrawnSamples counts frames the film keeps. A crossfade's elapsed 0
// is the previous span's inclusive end copied again, and that copy is not drawn.
func previewDrawnSamples(span previewSpan, havePrevious bool) int {
	n := len(previewSampleTimes(span.ms))
	if span.ms < 1 || span.step.Body == "" {
		return 0
	}
	if havePrevious && !span.hardCut && span.step.CrossfadeMS >= 1 && n > 0 {
		return n - 1
	}
	return n
}

func TestPreviewReelLeavesLoopsOnASeam(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		t.Fatal(err)
	}
	resolved, err := reg.Resolve(DefaultPackID, VariantDefault)
	if err != nil || resolved == nil {
		t.Fatalf("resolve ragdoll: %v", err)
	}
	cr, err := NewCharacterRenderer(resolved)
	if err != nil || cr == nil || cr.director == nil || cr.director.rig == nil {
		t.Fatalf("character renderer: %v", err)
	}
	spans := previewIdleSpans(cr)
	breathe := 0
	for _, span := range spans {
		clip, ok := cr.director.rig.Clips[span.body]
		if !ok {
			t.Fatalf("span %s is not a clip", span.body)
		}
		if span.hardCut {
			if !clip.Loop {
				t.Fatalf("%s is a hard cut but not a loop", span.body)
			}
			if span.ms < clip.DurationMS || span.ms%clip.DurationMS != 0 {
				t.Fatalf("%s plays %dms of a %dms loop", span.body, span.ms, clip.DurationMS)
			}
		}
		if span.body == "idle_breathe_loop" {
			breathe = span.ms
			if !span.hardCut {
				t.Fatal("breathe loop crossfades in from its enter")
			}
		}
	}
	if breathe != 3200 {
		t.Fatalf("idle_breathe_loop = %dms, want one full cycle", breathe)
	}
	for _, ms := range []int{3200, 640, 360} {
		times := previewSampleTimes(ms)
		if len(times) == 0 || times[len(times)-1] != ms {
			t.Fatalf("sample times for %dms end at %v", ms, times)
		}
	}
}

func TestPreviewReelRagdollSpeakingMoves(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if err := reg.Scan(); err != nil {
		t.Fatal(err)
	}
	frames := reg.previewMotion(DefaultPackID, VariantDefault, string(StateSpeaking), 96)
	if len(previewSigs(frames)) < 4 {
		t.Fatalf("speaking preview poses = %d", len(previewSigs(frames)))
	}
}

func TestPreviewReelRasterPackHasNoLiveFilm(t *testing.T) {
	reg := NewRegistry(t.TempDir(), BundledFS())
	if frames := reg.previewMotion("missing-pack", VariantDefault, "idle", 96); len(frames) != 0 {
		t.Fatalf("missing pack produced %d frames", len(frames))
	}
}
