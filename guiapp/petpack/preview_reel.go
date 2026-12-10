package petpack

import "image"

// The settings live preview used to show one rest pose and then scale or
// tilt that still. These constants sample the same character renderer the
// desktop pet uses, often enough that a step, a jump, and a sung phrase
// read as her motion instead of a posed card.
const (
	previewReelFrameMS = 50
	previewReelSize    = 160
	previewReelMaxMS   = 16000
	// previewLoopCapMS bounds a skeleton clip. Character loops stay a whole
	// cycle: their exits are authored from the loop's rest pose, and a
	// mid-cycle cut fades that exit in from the wrong pose.
	previewLoopCapMS  = 1400
	previewStateMaxMS = 4800
)

// Actions the ragdoll is known for, played before the rest of the idle pool
// so the preview opens on a full step instead of a long breathe.
var previewSignature = []string{
	"idle_walk", "idle_run", "idle_jump", "idle_bend", "idle_sing",
	"idle_breathe", "idle_blink", "idle_look_left", "idle_stretch", "idle_rest",
}

type previewSpan struct {
	body string
	ms   int
	// hardCut skips the crossfade into this span. The desktop restarts a
	// loop from its enter with no blend; the following exit still fades
	// from the loop seam.
	hardCut bool
	step    PerformanceStep
}

// RenderPreviewReel returns PNG frames of the pack's own performance for the
// settings stage. A pack without a live rig returns no frames; the stage
// then keeps its still. frameMS is how long each frame holds.
func (r *Registry) RenderPreviewReel(packID, variant, state string) (frames [][]byte, frameMS int) {
	images := r.previewMotion(packID, variant, state, previewReelSize)
	if len(previewSigs(images)) < 2 {
		return nil, 0
	}
	out := make([][]byte, 0, len(images))
	for _, img := range images {
		png, err := encodePNG(img)
		if err != nil || len(png) == 0 {
			continue
		}
		out = append(out, png)
	}
	if len(previewPNGSigs(out)) < 2 {
		return nil, 0
	}
	return out, previewReelFrameMS
}

func (r *Registry) previewMotion(packID, variant, state string, size int) []*image.NRGBA {
	if r == nil || size <= 0 {
		return nil
	}
	resolved, err := r.Resolve(packID, variant)
	if err != nil || resolved == nil {
		return nil
	}
	st := NormalizeState(state)
	switch resolved.Renderer {
	case RendererCharacter:
		cr, err := NewCharacterRenderer(resolved)
		if err != nil || cr == nil || cr.director == nil || cr.director.performer == nil {
			return nil
		}
		if st == StateIdle && len(cr.director.performer.States["idle"].BehaviorPool) > 0 {
			return samplePreviewSpans(cr, previewIdleSpans(cr), size)
		}
		return samplePreviewState(cr, st, size)
	case RendererSkeleton:
		rr, err := NewRigRenderer(resolved)
		if err != nil || rr == nil {
			return nil
		}
		return sampleSkeletonClip(rr, st, size)
	default:
		return nil
	}
}

func previewIdleSpans(cr *CharacterRenderer) []previewSpan {
	if cr == nil || cr.director == nil || cr.director.performer == nil || cr.director.rig == nil {
		return nil
	}
	performer := cr.director.performer
	idle := performer.States["idle"]
	order := previewBehaviorOrder(idle.BehaviorPool)
	cross := performer.Rules.CrossfadeMS
	var spans []previewSpan
	spent := 0
	for _, name := range order {
		if spent >= previewReelMaxMS {
			break
		}
		behavior, ok := performer.Behaviors[name]
		if !ok {
			continue
		}
		for _, part := range []struct {
			body    string
			hardCut bool
		}{
			{behavior.Enter, false},
			{behavior.Loop, true},
			{behavior.Exit, false},
		} {
			ms := previewClipMS(cr.director.rig, part.body)
			if ms < 1 {
				continue
			}
			if spent >= previewReelMaxMS {
				break
			}
			spans = append(spans, previewSpan{
				body:    part.body,
				ms:      ms,
				hardCut: part.hardCut,
				step: PerformanceStep{
					Body:        part.body,
					Expression:  idle.Expression,
					Gaze:        idle.Gaze,
					Secondary:   idle.Secondary,
					CrossfadeMS: cross,
				},
			})
			spent += ms
		}
	}
	return spans
}

func previewBehaviorOrder(pool []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(pool))
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	inPool := map[string]bool{}
	for _, name := range pool {
		inPool[name] = true
	}
	for _, name := range previewSignature {
		if inPool[name] {
			add(name)
		}
	}
	for _, name := range pool {
		add(name)
	}
	return out
}

func samplePreviewSpans(cr *CharacterRenderer, spans []previewSpan, size int) []*image.NRGBA {
	if cr == nil || len(spans) == 0 {
		return nil
	}
	var (
		frames       []*image.NRGBA
		now          int64
		prev         PerformanceStep
		prevElapsed  int
		havePrevious bool
	)
	for _, span := range spans {
		if span.ms < 1 || span.step.Body == "" {
			continue
		}
		// Elapsed 0 of a real crossfade is a pixel copy of the previous
		// span's inclusive end, which this film already drew. Drawing it
		// again holds that pose for a second 50ms slot. A hard cut, the
		// first span, and a pack with no crossfade still draw t=0: that
		// frame is the new pose, not a copy.
		blend := havePrevious && !span.hardCut && span.step.CrossfadeMS >= 1
		for _, elapsed := range previewSampleTimes(span.ms) {
			if blend && elapsed == 0 {
				continue
			}
			at := now + int64(elapsed)
			var img *image.NRGBA
			if blend {
				img = cr.renderPerformanceStep(span.step, at-int64(elapsed), prev, now, int64(prevElapsed), at, size)
			} else {
				img = cr.renderPerformanceStep(span.step, at-int64(elapsed), PerformanceStep{}, 0, 0, at, size)
			}
			if img != nil {
				frames = append(frames, img)
			}
		}
		prev = span.step
		prevElapsed = span.ms
		havePrevious = true
		now += int64(span.ms)
	}
	return frames
}

func samplePreviewState(cr *CharacterRenderer, state PetRuntimeState, size int) []*image.NRGBA {
	if cr == nil || cr.director == nil || cr.director.performer == nil {
		return nil
	}
	total := previewStateMS(cr, state)
	frames := make([]*image.NRGBA, 0, total/previewReelFrameMS+1)
	for elapsed := 0; elapsed < total; elapsed += previewReelFrameMS {
		if img := cr.RenderState(state, int64(elapsed), size); img != nil {
			frames = append(frames, img)
		}
	}
	return frames
}

func previewStateMS(cr *CharacterRenderer, state PetRuntimeState) int {
	s := cr.director.performer.States[string(state)]
	total := previewClipMS(cr.director.rig, s.Enter) + 2*previewClipMS(cr.director.rig, s.Loop)
	if s.Loop == "" {
		total = previewClipMS(cr.director.rig, s.Enter)
	}
	if total < 800 {
		total = 2400
	}
	if total > previewStateMaxMS {
		total = previewStateMaxMS
	}
	return total
}

func sampleSkeletonClip(rr *RigRenderer, state PetRuntimeState, size int) []*image.NRGBA {
	if rr == nil {
		return nil
	}
	name := bodyClipForState(rr, state)
	ms := 0
	if clip := rr.Clip(name); clip != nil {
		ms = clip.DurationMS
	}
	if ms < 1 {
		ms = 2000
	}
	if ms > previewLoopCapMS*2 {
		ms = previewLoopCapMS * 2
	}
	frames := make([]*image.NRGBA, 0, ms/previewReelFrameMS+1)
	for elapsed := 0; elapsed < ms; elapsed += previewReelFrameMS {
		var img *image.NRGBA
		if name != "" {
			img = rr.RenderClip(name, elapsed, size)
		}
		if img == nil {
			img = rr.Render(state, elapsed, size)
		}
		if img != nil {
			frames = append(frames, img)
		}
	}
	return frames
}

// previewSampleTimes is the 50ms grid through a span, including the authored
// end. The film used to stop one slot early and then blend from the pose it
// never drew.
func previewSampleTimes(ms int) []int {
	if ms < 1 {
		return nil
	}
	times := make([]int, 0, ms/previewReelFrameMS+2)
	for elapsed := 0; elapsed < ms; elapsed += previewReelFrameMS {
		times = append(times, elapsed)
	}
	if len(times) == 0 || times[len(times)-1] != ms {
		times = append(times, ms)
	}
	return times
}

func previewClipMS(rig *Rig, name string) int {
	if rig == nil || name == "" || rig.Clips == nil {
		return 0
	}
	clip, ok := rig.Clips[name]
	if !ok || clip.DurationMS < 1 {
		return 0
	}
	return clip.DurationMS
}

func previewSigs(frames []*image.NRGBA) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, frame := range frames {
		if frame == nil || len(frame.Pix) < 4 {
			continue
		}
		var sig uint64 = 1469598103934665603
		step := len(frame.Pix) / 64
		if step < 4 {
			step = 4
		}
		for i := 0; i+3 < len(frame.Pix); i += step {
			sig ^= uint64(frame.Pix[i]) | uint64(frame.Pix[i+1])<<8 | uint64(frame.Pix[i+2])<<16 | uint64(frame.Pix[i+3])<<24
			sig *= 1099511628211
		}
		out[sig] = struct{}{}
	}
	return out
}

func previewPNGSigs(frames [][]byte) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, frame := range frames {
		var sig uint64 = 1469598103934665603
		for _, b := range frame {
			sig ^= uint64(b)
			sig *= 1099511628211
		}
		out[sig] = struct{}{}
	}
	return out
}
