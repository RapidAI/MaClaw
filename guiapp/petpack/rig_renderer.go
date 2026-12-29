package petpack

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RigRenderer owns decoded texture assets for one resolved pack. Textures and
// bone layout stay fixed, so a render loop can share the renderer. Adornment
// visibility is the one snapshot the host replaces when a rearing stage changes.
type RigRenderer struct {
	rig          *Rig
	textures     map[string]*image.NRGBA
	parentOrder  []int
	slots        []RigSlot
	boneIndex    map[string]int
	clips        map[string]*RigClip
	fallbackClip *RigClip
	// adornments is nil when the pack declares no props. owned never changes.
	// visible is replaced as a whole; the maps are not mutated in place.
	adornments atomic.Pointer[adornmentView]
	// multiHead is true when the pack uses expression-head paper-doll slots
	// (head_*.png / h_idle…). Join aids only activate for these packs unless
	// rig.join.auto is forced on/off.
	multiHead bool
	// join resolved once at load (defaults applied).
	join effectiveJoin
	// collarCoverTex is a precomputed top-of-body strip (or nil when unused /
	// explicit overlay). Built once at load so frames do not re-scan body pixels.
	collarCoverTex *image.NRGBA

	// Precompiled fast-path tables built once at load (or lazily on first draw
	// for struct-literal test renderers). Zero per-frame map lookups.
	compileOnce   sync.Once
	compiled      *compiledRig
	renderMetrics renderMetrics
}

type compiledSlot struct {
	slot           RigSlot
	boneIdx        int
	tex            *premulTexture
	pivotX, pivotY float64
	sameBoneAsSlot bool
	isExprHead     bool
	isHair         bool
	isIdleExpr     bool
	isBodySlot     bool
	exprState      string
}

type compiledClip struct {
	clip            *RigClip
	boneTracks      [][]RigKeyframe
	slotTracks      [][]RigKeyframe
	drivesExprAlpha bool
}

type compiledRig struct {
	parentIdx           []int
	slots               []compiledSlot
	premulTex           map[string]*premulTexture
	clips               map[*RigClip]*compiledClip
	headBoneIdx         int
	collarCoverPremul   *premulTexture
	collarOverlayPremul *premulTexture
}

type rigSlotPose struct {
	local               rigTransform
	alpha               float64
	tintR, tintG, tintB uint8
	tinted              bool
	tex                 *premulTexture
	visible             bool
}

type rigPose struct {
	boneCount  int
	slotCount  int
	bones      [maxRigBones]rigTransform
	slots      [maxRigSlots]rigSlotPose
	exprDriven bool
}

// effectiveJoin is the resolved join policy after defaults.
type effectiveJoin struct {
	enabled            bool
	collarCover        bool
	collarCoverFrac    float64
	collarOverlay      string
	headNeckFadePx     int
	headNeckFadeCenter float64
	stateHeadOffset    map[string]RigHeadOffset
	// bodySlot / headBone used for auto collar cover and state offsets.
	bodySlot  string
	bodyBone  string
	headBone  string
	headSlots []string // expression head slot names
}

type rigTransform struct{ x, y, rotation, sx, sy, skewX, skewY float64 }

// NewRigRenderer loads the rig plus all declared textures once. Any failure is
// intentionally recoverable by callers through native/idle fallback frames.
func NewRigRenderer(resolved *ResolvedPack) (*RigRenderer, error) {
	if resolved == nil || (resolved.Renderer != RendererSkeleton && resolved.Renderer != RendererCharacter) {
		return nil, nil
	}
	rig, err := LoadRig(resolved)
	if err != nil || rig == nil {
		return nil, err
	}
	textureData, err := ReadRigTextureData(resolved.AssetFS, resolved.Rig)
	if err != nil {
		return nil, err
	}
	textures := make(map[string]*image.NRGBA, len(textureData))
	for rel, raw := range textureData {
		img, _, decodeErr := image.Decode(bytes.NewReader(raw))
		if decodeErr != nil {
			return nil, fmt.Errorf("decode rig texture %s: %w", rel, decodeErr)
		}
		textures[rel] = copyToNRGBA(img)
	}
	parentOrder, boneIndex, err := rigParentOrder(rig)
	if err != nil {
		return nil, err
	}
	clips, fallbackClip := rigClips(rig)
	slots := rig.SortedSlots()
	multiHead := detectMultiHeadPack(slots)
	join := resolveJoin(rig, slots, multiHead)
	// Pre-bake neck fade into full heads / face ovals (not fixed hair).
	if join.enabled && join.headNeckFadePx > 0 {
		for _, name := range join.headSlots {
			for i := range slots {
				if slots[i].Name != name {
					continue
				}
				// Never fade the fixed hair layer — it is the stable silhouette.
				if isHairSlot(slots[i]) {
					continue
				}
				key := safeRel(slots[i].Texture)
				if tex := textures[key]; tex != nil {
					// Face-only layers use a milder center fade (already short chin).
					fadePx := join.headNeckFadePx
					if isExpressionFaceSlot(slots[i]) && fadePx > 6 {
						fadePx = 6
					}
					textures[key] = applyHeadNeckFade(tex, fadePx, join.headNeckFadeCenter)
				}
			}
		}
	}
	rr := &RigRenderer{
		rig:          rig,
		textures:     textures,
		parentOrder:  parentOrder,
		slots:        slots,
		boneIndex:    boneIndex,
		clips:        clips,
		fallbackClip: fallbackClip,
		multiHead:    multiHead,
		join:         join,
	}
	// Precompute collar cover strip once (hot path is per-frame).
	if join.enabled && join.collarCover && join.collarOverlay == "" && join.bodySlot != "" {
		for i := range slots {
			if slots[i].Name != join.bodySlot {
				continue
			}
			if tex := textures[safeRel(slots[i].Texture)]; tex != nil {
				rr.collarCoverTex = bodyTopStrip(tex, join.collarCoverFrac)
			}
			break
		}
	}
	if owned := adornmentSlotSet(resolved.Manifest); len(owned) > 0 {
		rr.adornments.Store(&adornmentView{owned: owned, visible: map[string]bool{}})
	}
	rr.ensureCompiled()
	return rr, nil
}

// Metrics returns render timing telemetry for this rig renderer.
func (r *RigRenderer) Metrics() RenderMetricsSnapshot {
	if r == nil {
		return RenderMetricsSnapshot{}
	}
	return r.renderMetrics.snapshot()
}

func (r *RigRenderer) ensureCompiled() *compiledRig {
	if r == nil || r.rig == nil {
		return nil
	}
	r.compileOnce.Do(func() {
		r.compiled = r.buildCompiledRig()
	})
	return r.compiled
}

func (r *RigRenderer) buildCompiledRig() *compiledRig {
	if r == nil || r.rig == nil {
		return nil
	}
	boneCount := len(r.rig.Bones)
	parentIdx := make([]int, boneCount)
	for i, bone := range r.rig.Bones {
		if bone.Parent != "" {
			if idx, ok := r.boneIndex[bone.Parent]; ok {
				parentIdx[i] = idx
			} else {
				parentIdx[i] = -1
			}
		} else {
			parentIdx[i] = -1
		}
	}
	premulTex := make(map[string]*premulTexture, len(r.textures))
	for k, img := range r.textures {
		if img != nil {
			premulTex[safeRel(k)] = newPremulTexture(img)
		}
	}
	cSlots := make([]compiledSlot, len(r.slots))
	exprKeys := make(map[string]bool, len(r.slots)*2)
	for i, slot := range r.slots {
		bIdx, ok := r.boneIndex[slot.Bone]
		if !ok {
			bIdx = -1
		}
		px, py := slot.PivotX, slot.PivotY
		if px <= 0 || px > 1 {
			px = 0.5
		}
		if py <= 0 || py > 1 {
			py = 0.5
		}
		isExpr := isExpressionHeadSlot(slot)
		isHair := isHairSlot(slot)
		if isExpr && !isHair {
			if slot.Name != "" {
				exprKeys[slot.Name] = true
			}
			if slot.Bone != "" {
				exprKeys[slot.Bone] = true
			}
		}
		cSlots[i] = compiledSlot{
			slot:           slot,
			boneIdx:        bIdx,
			tex:            premulTex[safeRel(slot.Texture)],
			pivotX:         px,
			pivotY:         py,
			sameBoneAsSlot: slot.Bone == "" || slot.Bone == slot.Name,
			isExprHead:     isExpr,
			isHair:         isHair,
			isIdleExpr:     isIdleExpressionSlot(slot),
			isBodySlot:     r.join.enabled && slot.Name == r.join.bodySlot,
			exprState:      expressionSlotToState(slot.Name),
		}
	}

	cClips := make(map[*RigClip]*compiledClip, len(r.clips))
	for _, clip := range r.clips {
		if clip == nil {
			continue
		}
		cClips[clip] = compileOneClip(clip, r.rig.Bones, cSlots, exprKeys)
	}
	headBoneIdx := -1
	if r.join.enabled && r.join.headBone != "" {
		if idx, ok := r.boneIndex[r.join.headBone]; ok {
			headBoneIdx = idx
		}
	}
	var collarCoverPremul, collarOverlayPremul *premulTexture
	if r.collarCoverTex != nil {
		collarCoverPremul = newPremulTexture(r.collarCoverTex)
	}
	if r.join.collarOverlay != "" {
		collarOverlayPremul = premulTex[r.join.collarOverlay]
	}
	return &compiledRig{
		parentIdx:           parentIdx,
		slots:               cSlots,
		premulTex:           premulTex,
		clips:               cClips,
		headBoneIdx:         headBoneIdx,
		collarCoverPremul:   collarCoverPremul,
		collarOverlayPremul: collarOverlayPremul,
	}
}

func compileOneClip(clip *RigClip, bones []RigBone, slots []compiledSlot, exprKeys map[string]bool) *compiledClip {
	cc := &compiledClip{
		clip:       clip,
		boneTracks: make([][]RigKeyframe, len(bones)),
		slotTracks: make([][]RigKeyframe, len(slots)),
	}
	if clip == nil || len(clip.Tracks) == 0 {
		return cc
	}
	for i, bone := range bones {
		if frames := clip.Tracks[bone.Name]; len(frames) > 0 {
			cc.boneTracks[i] = frames
		}
	}
	for i, cs := range slots {
		if frames := clip.Tracks[cs.slot.Name]; len(frames) > 0 {
			cc.slotTracks[i] = frames
		}
	}
	for name, frames := range clip.Tracks {
		if exprKeys[name] && len(frames) > 0 {
			cc.drivesExprAlpha = true
			break
		}
	}
	return cc
}

// adornmentView is one published set of prop slots. A slot in owned stays
// hidden until a rearing stage lists it in visible.
type adornmentView struct {
	owned   map[string]bool
	visible map[string]bool
}

func adornmentSlotSet(m *PetPackManifest) map[string]bool {
	if m == nil {
		return nil
	}
	var owned map[string]bool
	for _, item := range m.Adornments {
		for _, slot := range item.Slots {
			if owned == nil {
				owned = make(map[string]bool)
			}
			owned[slot] = true
		}
	}
	return owned
}

// SetVisibleAdornmentSlots shows the prop slots a rearing stage is wearing.
// Slots the pack did not declare as adornments are unchanged. An empty list
// hides every prop. The call replaces the snapshot; it does not edit textures.
func (r *RigRenderer) SetVisibleAdornmentSlots(slots []string) {
	if r == nil {
		return
	}
	cur := r.adornments.Load()
	if cur == nil || len(cur.owned) == 0 {
		return
	}
	if adornmentVisibleMatches(cur, slots) {
		return
	}
	visible := make(map[string]bool)
	for _, name := range slots {
		if cur.owned[name] {
			visible[name] = true
		}
	}
	r.adornments.Store(&adornmentView{owned: cur.owned, visible: visible})
}

func adornmentVisibleMatches(cur *adornmentView, slots []string) bool {
	n := 0
	for _, name := range slots {
		if !cur.owned[name] {
			continue
		}
		if !cur.visible[name] {
			return false
		}
		n++
	}
	return n == len(cur.visible)
}

func detectMultiHeadPack(slots []RigSlot) bool {
	heads := 0
	faces := 0
	hasHair := false
	for _, slot := range slots {
		if isExpressionHeadSlot(slot) {
			heads++
		}
		if isExpressionFaceSlot(slot) {
			faces++
		}
		if isHairSlot(slot) {
			hasHair = true
		}
	}
	// Classic body+head_* paper-doll, or hair+face_* layout.
	return heads >= 2 || (hasHair && faces >= 2) || faces >= 2
}

func isExpressionHeadSlot(slot RigSlot) bool {
	tex := strings.ToLower(filepath.Base(safeRel(slot.Texture)))
	name := strings.ToLower(slot.Name)
	if strings.HasPrefix(tex, "head_") || strings.Contains(tex, "head_idle") || strings.Contains(tex, "head_speak") {
		return true
	}
	if strings.HasPrefix(name, "h_") || strings.HasPrefix(name, "slot_h_") || strings.Contains(name, "head_") {
		return true
	}
	// face_* is handled separately for fade policy, but still counts as expression layer.
	return isExpressionFaceSlot(slot)
}

// isExpressionFaceSlot is the hair+face layout: only the face oval swaps by mood.
func isExpressionFaceSlot(slot RigSlot) bool {
	tex := strings.ToLower(filepath.Base(safeRel(slot.Texture)))
	name := strings.ToLower(slot.Name)
	if strings.HasPrefix(tex, "face_") {
		return true
	}
	if strings.HasPrefix(name, "f_") || strings.HasPrefix(name, "slot_f_") || strings.Contains(name, "face_") {
		return true
	}
	return false
}

func isHairSlot(slot RigSlot) bool {
	tex := strings.ToLower(filepath.Base(safeRel(slot.Texture)))
	name := strings.ToLower(slot.Name)
	return tex == "hair.png" || strings.HasSuffix(tex, "/hair.png") || name == "hair" || name == "slot_hair"
}

// isIdleExpressionSlot is the default-visible face/head when no expression
// clip is driving alpha (body-only pose).
func isIdleExpressionSlot(slot RigSlot) bool {
	tex := strings.ToLower(filepath.Base(safeRel(slot.Texture)))
	name := strings.ToLower(slot.Name)
	if strings.Contains(tex, "idle") || strings.HasSuffix(name, "_idle") || name == "h_idle" || name == "f_idle" || name == "slot_h_idle" || name == "slot_f_idle" {
		return isExpressionHeadSlot(slot)
	}
	return false
}

// clipsDriveExpressionAlpha reports whether any active clip keys alpha (or any
// track) on an expression head/face slot or its bone — i.e. performer expression
// layer is present. Body-only clips leave this false.
func clipsDriveExpressionAlpha(clips []*RigClip, slots []RigSlot) bool {
	if len(clips) == 0 || len(slots) == 0 {
		return false
	}
	exprKeys := make(map[string]bool, len(slots)*2)
	for _, slot := range slots {
		if !isExpressionHeadSlot(slot) || isHairSlot(slot) {
			continue
		}
		if slot.Name != "" {
			exprKeys[slot.Name] = true
		}
		if slot.Bone != "" {
			exprKeys[slot.Bone] = true
		}
	}
	if len(exprKeys) == 0 {
		return false
	}
	for _, clip := range clips {
		if clip == nil {
			continue
		}
		for name, frames := range clip.Tracks {
			if !exprKeys[name] || len(frames) == 0 {
				continue
			}
			// Any keyframed track on an expression bone/slot counts as driven
			// (alpha or transform). Packs put expression visibility on alpha.
			return true
		}
	}
	return false
}

func resolveJoin(rig *Rig, slots []RigSlot, multiHead bool) effectiveJoin {
	ej := effectiveJoin{
		collarCoverFrac:    0.18,
		headNeckFadePx:     10,
		headNeckFadeCenter: 0.42,
		stateHeadOffset:    map[string]RigHeadOffset{},
	}
	// Locate body + head bone + head slots.
	for _, slot := range slots {
		if isExpressionHeadSlot(slot) {
			ej.headSlots = append(ej.headSlots, slot.Name)
			if ej.headBone == "" {
				// Prefer parent of expression bone if present (h_idle → head).
				if bone := findBone(rig, slot.Bone); bone != nil && bone.Parent != "" {
					ej.headBone = bone.Parent
				} else {
					ej.headBone = slot.Bone
				}
			}
		}
		tex := strings.ToLower(filepath.Base(safeRel(slot.Texture)))
		if ej.bodySlot == "" && (tex == "body.png" || strings.HasSuffix(tex, "/body.png") || slot.Name == "body" || slot.Name == "slot_body") {
			ej.bodySlot = slot.Name
			ej.bodyBone = slot.Bone
		}
	}
	if ej.bodySlot == "" {
		// Fallback: lowest-z non-head slot as body.
		for _, slot := range slots {
			if !isExpressionHeadSlot(slot) {
				ej.bodySlot = slot.Name
				ej.bodyBone = slot.Bone
				break
			}
		}
	}
	cfg := rig.Join
	auto := multiHead
	if cfg != nil && cfg.Auto != nil {
		auto = *cfg.Auto
	}
	ej.enabled = auto
	if !ej.enabled {
		return ej
	}
	ej.collarCover = multiHead
	if cfg != nil {
		if cfg.CollarCover != nil {
			ej.collarCover = *cfg.CollarCover
		}
		if cfg.CollarCoverFrac > 0 {
			ej.collarCoverFrac = cfg.CollarCoverFrac
		}
		if cfg.CollarOverlay != "" {
			ej.collarOverlay = safeRel(cfg.CollarOverlay)
			ej.collarCover = true
		}
		if cfg.HeadNeckFadePx > 0 {
			ej.headNeckFadePx = cfg.HeadNeckFadePx
		}
		if cfg.HeadNeckFadeCenter > 0 {
			ej.headNeckFadeCenter = cfg.HeadNeckFadeCenter
		}
		for k, v := range cfg.StateHeadOffset {
			ej.stateHeadOffset[k] = v
		}
	}
	// No body → nothing to cover with.
	if ej.bodySlot == "" || ej.bodyBone == "" {
		ej.collarCover = false
	}
	return ej
}

func findBone(rig *Rig, name string) *RigBone {
	if rig == nil {
		return nil
	}
	for i := range rig.Bones {
		if rig.Bones[i].Name == name {
			return &rig.Bones[i]
		}
	}
	return nil
}

// applyHeadNeckFade soft-clears the center-bottom of an expression head so a
// long flesh neck stump is less likely to stick out of the collar. Side hair
// is preserved. Operates on a copy.
func applyHeadNeckFade(src *image.NRGBA, fadePx int, centerFrac float64) *image.NRGBA {
	if src == nil || fadePx < 1 {
		return src
	}
	if centerFrac < 0.15 {
		centerFrac = 0.42
	}
	b := src.Bounds()
	out := image.NewNRGBA(b)
	copy(out.Pix, src.Pix)
	w, h := b.Dx(), b.Dy()
	if fadePx > h/3 {
		fadePx = h / 3
	}
	cx := float64(w) / 2
	half := float64(w) * centerFrac / 2
	if half < 1 {
		half = 1
	}
	// Find content bottom via raw alpha.
	pix := out.Pix
	stride := out.Stride
	bot := -1
	for y := h - 1; y >= 0; y-- {
		row := y * stride
		for x := 0; x < w; x++ {
			if pix[row+x*4+3] > 20 {
				bot = y
				break
			}
		}
		if bot >= 0 {
			break
		}
	}
	if bot < 0 {
		return out
	}
	start := bot - fadePx + 1
	if start < 0 {
		start = 0
	}
	for y := start; y <= bot; y++ {
		t := float64(bot-y) / float64(fadePx) // 1 at top of fade, 0 at bottom
		row := y * stride
		for x := 0; x < w; x++ {
			nx := math.Abs(float64(x)-cx) / half
			if nx >= 1 {
				continue // side hair untouched
			}
			// Center weight: 1 at middle, 0 at edge of center band.
			centerW := 1 - nx
			// Fade amount grows toward bottom.
			fade := (1 - t) * (0.35 + 0.65*centerW)
			if fade <= 0 {
				continue
			}
			ai := row + x*4 + 3
			a := pix[ai]
			if a == 0 {
				continue
			}
			na := int(float64(a)*(1-fade) + 0.5)
			if na < 0 {
				na = 0
			}
			if na > 255 {
				na = 255
			}
			pix[ai] = uint8(na)
		}
	}
	return out
}

// CharacterRenderer runs the restricted v3 performance director over a
// validated rig renderer. It owns no external capability: semantic state and
// allowlisted events are its only inputs.
type CharacterRenderer struct {
	rig              *RigRenderer
	director         *PerformanceDirector
	mu               sync.Mutex
	state            PetRuntimeState
	step             PerformanceStep
	startedMS        int64
	looping          bool
	pending          *PerformanceStep
	pendingAfterLoop bool
	// pendingSinceMS is set only for an after_loop event. It makes the
	// performer rule's max_interrupt_ms an actual upper bound rather than a
	// decorative schema field when a render loop misses a natural boundary.
	pendingSinceMS int64
	// deferredEvent preserves the newest allowlisted host event that arrives
	// before a caller has selected the first semantic state.
	deferredEvent   string
	exiting         bool
	previous        PerformanceStep
	previousAt      int64
	previousElapsed int64
	idleSinceMS     int64
	// layerSince is the first time each expression, gaze, and secondary clip
	// was shown. Body enter, loop, and exit restart startedMS; these layers
	// must keep their own phase or the eyes and braids snap back to frame 0.
	layerSince map[string]int64
	// soundClip / soundLoops remember which body clip already played its cue,
	// including how many loop wraps have sounded. Expression layers do not.
	soundClip  string
	soundLoops int
	// heldExpression and heldGaze replace the state's face while the host
	// is holding a companionship feeling. They are not a new performer state.
	// heldMood is the same hold, applied to idle selection. Empty means the
	// pack's own face and mood.
	heldExpression string
	heldGaze       string
	heldMood       string
	// microLife runs procedural spring physics, gaze follow, natural blinking,
	// speech lip-sync, and timed emotion overlays.
	microLife     microLifeState
	microLifeInit bool
	metrics       renderMetrics
}

func NewCharacterRenderer(resolved *ResolvedPack) (*CharacterRenderer, error) {
	if resolved == nil || resolved.Renderer != RendererCharacter || resolved.Character == nil {
		return nil, nil
	}
	rigRenderer, err := NewRigRenderer(resolved)
	if err != nil || rigRenderer == nil {
		return nil, err
	}
	raw, err := readAsset(resolved, resolved.Character.Definition)
	if err != nil {
		return nil, fmt.Errorf("read character definition: %w", err)
	}
	performer, err := ParsePerformer(raw)
	if err != nil {
		return nil, err
	}
	if err := ValidatePerformer(performer, rigRenderer.rig); err != nil {
		return nil, err
	}
	seed := uint64(1469598103934665603)
	for _, b := range []byte(resolved.Manifest.ID) {
		seed ^= uint64(b)
		seed *= 1099511628211
	}
	cr := &CharacterRenderer{
		rig:           rigRenderer,
		director:      NewPerformanceDirector(performer, rigRenderer.rig, seed),
		microLife:     newMicroLifeState(rigRenderer, seed),
		microLifeInit: true,
	}
	return cr, nil
}

func (r *CharacterRenderer) ensureMicroLifeLocked() {
	if !r.microLifeInit {
		r.microLife = newMicroLifeState(r.rig, 1469598103934665603)
		r.microLifeInit = true
	}
}

// SetLookTarget sets the normalized cursor gaze target in [-1..1] relative to
// the pet center. When active is false, the gaze relaxes back to center.
func (r *CharacterRenderer) SetLookTarget(nx, ny float64, active bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	r.microLife.targetLookX = clampFloat(nx, -1, 1)
	r.microLife.targetLookY = clampFloat(ny, -1, 1)
	r.microLife.lookActive = active
	r.mu.Unlock()
}

// SetExternalVelocity feeds window drag or roaming velocity (design px/sec)
// into declared spring-damper bones for organic hair/tail/ear inertia.
func (r *CharacterRenderer) SetExternalVelocity(vx, vy float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	r.microLife.extVelX = clampFloat(vx, -1200, 1200)
	r.microLife.extVelY = clampFloat(vy, -1200, 1200)
	r.mu.Unlock()
}

// SetSpeechLevel feeds normalized voice/singing energy [0..1] for real-time
// mouth lip-sync modulation.
func (r *CharacterRenderer) SetSpeechLevel(level float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	r.microLife.speechLevel = clampFloat(level, 0, 1)
	r.mu.Unlock()
}

// SetAutoBlink enables or disables autonomous natural blinking.
func (r *CharacterRenderer) SetAutoBlink(enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	r.microLife.blinkEnabled = enabled
	r.mu.Unlock()
}

// SetTimedEmotion holds a temporary expression/gaze overlay (e.g. heart blush
// after petting or sparkles after feeding) until nowMS + durationMS.
func (r *CharacterRenderer) SetTimedEmotion(expression, gaze string, durationMS, nowMS int64) bool {
	if r == nil || durationMS <= 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureMicroLifeLocked()
	if expression != "" && (r.rig == nil || r.rig.Clip(expression) == nil) {
		expression = ""
	}
	if gaze != "" && (r.rig == nil || r.rig.Clip(gaze) == nil) {
		gaze = ""
	}
	if expression == "" && gaze == "" {
		return false
	}
	r.microLife.tempExpr = expression
	r.microLife.tempGaze = gaze
	r.microLife.tempUntilMS = nowMS + durationMS
	// Restart the emotion/FX clip phase at t=0 so repeated care actions always
	// play their pop-in heart/sparkle/Zzz animation from the beginning.
	if r.layerSince == nil {
		r.layerSince = make(map[string]int64)
	}
	if expression != "" {
		r.layerSince[expression] = nowMS
	}
	if gaze != "" {
		r.layerSince[gaze] = nowMS
	}
	return true
}

// Metrics returns lightweight frame timing telemetry for this character renderer.
func (r *CharacterRenderer) Metrics() RenderMetricsSnapshot {
	if r == nil {
		return RenderMetricsSnapshot{}
	}
	return r.metrics.snapshot()
}

// SpringCount returns the number of active spring-damper physics bones.
func (r *CharacterRenderer) SpringCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	n := len(r.microLife.springs)
	r.mu.Unlock()
	return n
}

// IsLively reports whether the character is currently performing a high-motion
// sequence (non-idle state, active crossfade, one-shot reaction, timed emotion,
// or significant external drag velocity) that benefits from 30 FPS cadence.
func (r *CharacterRenderer) IsLively(nowMS int64) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != StateIdle && r.state != StateQuiet && r.state != "" {
		return true
	}
	if (r.step.Body != "" && r.step.Loop == "") || !r.looping || r.exiting {
		return true
	}
	if r.previousAt > 0 && nowMS-r.previousAt < 300 {
		return true
	}
	if r.microLifeInit {
		if r.microLife.tempUntilMS > nowMS {
			return true
		}
		if math.Abs(r.microLife.extVelX) > 25 || math.Abs(r.microLife.extVelY) > 25 {
			return true
		}
		if r.microLife.speechLevel > 0.05 {
			return true
		}
	}
	return false
}

// SetCompanionFeel holds a face and an idle mood for as long as the host
// asks. A clip the pack did not author is ignored, and an unknown mood is
// cleared. The body one-shot still ends on its own; this only keeps the
// face and the quieter idle. Changed reports whether the hold moved.
func (r *CharacterRenderer) SetCompanionFeel(expression, gaze, mood string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if expression != "" && (r.rig == nil || r.rig.Clip(expression) == nil) {
		expression = ""
	}
	if gaze != "" && (r.rig == nil || r.rig.Clip(gaze) == nil) {
		gaze = ""
	}
	if mood != "" && !allowedPerformerMoods[mood] {
		mood = ""
	}
	if expression == r.heldExpression && gaze == r.heldGaze && mood == r.heldMood {
		return false
	}
	r.heldExpression = expression
	r.heldGaze = gaze
	r.heldMood = mood
	if r.director != nil {
		r.director.SetPinnedMood(mood)
	}
	return true
}

// SetVisibleAdornmentSlots forwards the rearing prop set to the rig. Props
// stay hidden until a stage lists them.
func (r *CharacterRenderer) SetVisibleAdornmentSlots(slots []string) {
	if r == nil || r.rig == nil {
		return
	}
	r.rig.SetVisibleAdornmentSlots(slots)
}

// RenderState selects a behavior only when a semantic state starts or its
// selected behavior expires, avoiding per-frame randomization and mechanical
// repetition. Four declared layers are composed in stable order.
func (r *CharacterRenderer) RenderState(state PetRuntimeState, nowMS int64, size int) *image.NRGBA {
	return r.RenderStateFlipped(state, nowMS, size, false)
}

// RenderStateFlipped renders the current state, optionally mirrored horizontally
// in a single raster pass (avoiding a second full-image allocation for mirror).
func (r *CharacterRenderer) RenderStateFlipped(state PetRuntimeState, nowMS int64, size int, flipX bool) *image.NRGBA {
	if r == nil || r.rig == nil || r.director == nil || size <= 0 {
		return nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if !r.RenderStateInto(dst, state, nowMS, flipX) {
		return nil
	}
	return dst
}

// RenderStateInto draws the current character state directly into a caller-owned
// square NRGBA buffer, eliminating per-frame output image allocation.
func (r *CharacterRenderer) RenderStateInto(dst *image.NRGBA, state PetRuntimeState, nowMS int64, flipX bool) bool {
	if r == nil || r.rig == nil || r.director == nil || dst == nil {
		return false
	}
	size := dst.Bounds().Dx()
	if size <= 0 || dst.Bounds().Dy() != size {
		return false
	}
	startT := time.Now()
	r.mu.Lock()
	r.ensureMicroLifeLocked()
	if state == "" {
		state = StateIdle
	}
	if r.step.Body == "" || r.state != state {
		wasIdle := r.state == StateIdle
		// The semantic state is the desired destination, even while an authored
		// exit is playing. Keep the pending target intact on later timer frames;
		// otherwise RenderState would repeatedly cancel the exit and restart it.
		if r.state != state || r.step.Body == "" {
			// A task reminder is a one-shot on top of the pose that arrives
			// with it. Replacing the clip here dropped the gesture on the
			// next frame. Keep it until it finishes, then enter the new state.
			holdingReaction := r.step.Body != "" && r.step.Loop == "" && r.step.Exit == "" && !r.exiting && r.step.DurationMS > 0 && nowMS-r.startedMS < int64(r.step.DurationMS)
			r.state = state
			if !holdingReaction {
				target := r.director.SelectState(state, nowMS)
				if r.exiting {
					// Preserve the exit already on screen, but let a newer semantic
					// state retarget where it lands instead of using stale intent.
					copy := target
					r.pending = &copy
				} else if !target.isZero() {
					r.pending = nil
					r.pendingAfterLoop = false
					r.pendingSinceMS = 0
					r.transitionToLocked(target, nowMS)
				}
			}
		}
		if state == StateIdle && !wasIdle {
			r.idleSinceMS = nowMS
		} else if state != StateIdle {
			r.idleSinceMS = 0
		}
	} else if state == StateIdle && r.idleSinceMS == 0 {
		r.idleSinceMS = nowMS
	}
	if r.deferredEvent != "" && r.step.Body != "" {
		event := r.deferredEvent
		r.deferredEvent = ""
		r.triggerEventLocked(event, nowMS)
	}
	// A direct/soft reaction may have replaced a semantic transition above.
	// Its duration is measured from this frame, so do not immediately advance
	// the newly installed step through the rest of the state machine.
	if !(r.step.Body != "" && r.startedMS == nowMS && !r.exiting) {
		if r.exiting && r.step.DurationMS > 0 && nowMS-r.startedMS >= int64(r.step.DurationMS) {
			target := r.pending
			r.pending = nil
			r.pendingAfterLoop = false
			r.pendingSinceMS = 0
			r.exiting = false
			if target != nil {
				r.transitionToLocked(*target, nowMS)
			}
		} else if !r.exiting && r.pending != nil && r.pendingAfterLoop && (r.canFinishCurrentStep(nowMS) || r.afterLoopDeadlineReached(nowMS)) {
			target := *r.pending
			r.pending = nil
			r.pendingAfterLoop = false
			r.pendingSinceMS = 0
			r.transitionToLocked(target, nowMS)
		} else if !r.looping && r.step.Loop != "" && nowMS-r.startedMS >= int64(r.step.EntryMS) {
			r.step.Body = r.step.Loop
			r.step.DurationMS = r.step.DwellMS
			r.startedMS = nowMS
			r.looping = true
		} else if !r.looping && r.step.Loop == "" && r.step.DurationMS > 0 && nowMS-r.startedMS >= int64(r.step.DurationMS) {
			// One-shot event reactions settle back into the current semantic state
			// instead of leaving their final pose on screen indefinitely.
			r.transitionToLocked(r.director.SelectState(state, nowMS), nowMS)
		} else if r.looping && state == StateIdle && r.step.DwellMS > 0 && nowMS-r.startedMS >= int64(r.step.DwellMS) && r.idleLoopReadyToExit(nowMS) {
			// Dwell is a minimum. Exit clips are authored from the loop's rest pose,
			// so leave on the next seam instead of starting that exit from mid-cycle.
			r.transitionToLocked(r.director.SelectState(state, nowMS), nowMS)
		}
		if state == StateIdle && r.idleSinceMS > 0 && nowMS-r.idleSinceMS >= 20000 && r.pending == nil && !r.exiting && r.canFinishCurrentStep(nowMS) {
			r.triggerEventLocked("long_idle", nowMS)
			r.idleSinceMS = nowMS
		}
	}

	step, started, previous, previousAt, previousElapsed := r.snapshotStepLocked(nowMS)
	var pose rigPose
	crossfaded := false
	ok := r.evaluatePerformancePoseLocked(step, started, previous, previousAt, previousElapsed, nowMS, &pose, &crossfaded)
	if ok {
		r.microLife.step(nowMS, &pose, state)
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	r.rig.rasterizePoseIntoNRGBA(dst, &pose, flipX)
	r.metrics.record(time.Since(startT).Nanoseconds(), crossfaded)
	return true
}

// snapshotStepLocked copies the step that will be drawn and applies the
// companionship face (or active timed care emotion). Caller holds r.mu.
func (r *CharacterRenderer) snapshotStepLocked(nowMS int64) (PerformanceStep, int64, PerformanceStep, int64, int64) {
	step := r.step
	previous := r.previous
	if r.microLife.tempUntilMS > 0 && nowMS < r.microLife.tempUntilMS {
		if r.microLife.tempExpr != "" {
			step.Expression = r.microLife.tempExpr
			previous.Expression = r.microLife.tempExpr
		}
		if r.microLife.tempGaze != "" {
			step.Gaze = r.microLife.tempGaze
			previous.Gaze = r.microLife.tempGaze
		}
		return step, r.startedMS, previous, r.previousAt, r.previousElapsed
	}
	if r.heldExpression != "" {
		step.Expression = r.heldExpression
		previous.Expression = r.heldExpression
	}
	if r.heldGaze != "" {
		step.Gaze = r.heldGaze
		previous.Gaze = r.heldGaze
	}
	return step, r.startedMS, previous, r.previousAt, r.previousElapsed
}

// Clip returns the validated clip pointer for a body-track name.
func (r *RigRenderer) Clip(name string) *RigClip {
	if r == nil {
		return nil
	}
	return r.clips[name]
}

// DesktopTravelDesignPerMS is the active body clip's locomotion in design
// pixels per millisecond. X is right and Y is down. A zero vector means the
// action stays in place. The host uses the length as speed and chooses
// horizontal, vertical, and diagonal headings.
//
// Only the idle pose wanders. Thinking, listening, speaking, done, and alert
// stay where they are, even when a pack authored travel on that clip.
func (r *CharacterRenderer) DesktopTravelDesignPerMS(nowMS int64) (vx, vy float64) {
	if r == nil || r.rig == nil {
		return 0, 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = nowMS
	if r.state != StateIdle {
		return 0, 0
	}
	clip := r.rig.Clip(r.step.Body)
	if clip == nil || clip.DurationMS < 1 || (clip.TravelX == 0 && clip.TravelY == 0) {
		return 0, 0
	}
	d := float64(clip.DurationMS)
	return clip.TravelX / d, clip.TravelY / d
}

// TakeActionSound reports the body clip's cue the first time that clip starts,
// and again on each wrap when the clip sets sound_loop. Calling it consumes
// the edge, so a muted frame still advances the latch.
func (r *CharacterRenderer) TakeActionSound(nowMS int64) (cue string, tones []RigTone) {
	if r == nil || r.rig == nil {
		return "", nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	name := r.step.Body
	clip := r.rig.Clip(name)
	loops := 0
	if clip != nil && r.looping && clip.SoundLoop && clip.DurationMS > 0 {
		elapsed := nowMS - r.startedMS
		if elapsed > 0 {
			loops = int(elapsed / int64(clip.DurationMS))
		}
	}
	if clip == nil || (clip.Cue == "" && len(clip.Sound) == 0) {
		if r.soundClip != name {
			r.soundClip = name
			r.soundLoops = 0
		}
		return "", nil
	}
	if name == r.soundClip {
		if !clip.SoundLoop || loops <= r.soundLoops {
			r.soundLoops = loops
			return "", nil
		}
		r.soundLoops = loops
		return clip.Cue, append([]RigTone(nil), clip.Sound...)
	}
	r.soundClip = name
	r.soundLoops = loops
	return clip.Cue, append([]RigTone(nil), clip.Sound...)
}

func (r *CharacterRenderer) renderPerformanceStep(step PerformanceStep, started int64, previous PerformanceStep, previousAt, previousElapsed, nowMS int64, size int) *image.NRGBA {
	if r == nil || r.rig == nil || size <= 0 {
		return nil
	}
	var pose rigPose
	crossfaded := false
	r.mu.Lock()
	ok := r.evaluatePerformancePoseLocked(step, started, previous, previousAt, previousElapsed, nowMS, &pose, &crossfaded)
	r.mu.Unlock()
	if !ok {
		return nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	r.rig.rasterizePoseIntoNRGBA(dst, &pose, false)
	return dst
}

// evaluatePerformancePoseLocked computes the skeletal pose for step and, when
// inside a crossfade window, blends previous and current poses in bone/slot
// space rather than rasterizing twice and alpha-ghosting full frames.
func (r *CharacterRenderer) evaluatePerformancePoseLocked(step PerformanceStep, started int64, previous PerformanceStep, previousAt, previousElapsed, nowMS int64, out *rigPose, crossfaded *bool) bool {
	if r == nil || r.rig == nil {
		return false
	}
	var curPose rigPose
	if !r.evaluateStepPoseLocked(step, int(nowMS-started), nowMS, &curPose) {
		return false
	}
	if previous.Body == "" || step.CrossfadeMS < 1 || nowMS-previousAt >= int64(step.CrossfadeMS) {
		*out = curPose
		return true
	}
	var prevPose rigPose
	if !r.evaluateStepPoseLocked(previous, int(previousElapsed+nowMS-previousAt), nowMS, &prevPose) {
		*out = curPose
		return true
	}
	progress := float64(nowMS-previousAt) / float64(step.CrossfadeMS)
	lerpRigPose(&prevPose, &curPose, progress, out)
	if crossfaded != nil {
		*crossfaded = true
	}
	return true
}

func (r *CharacterRenderer) evaluateStepPoseLocked(step PerformanceStep, bodyElapsed int, nowMS int64, out *rigPose) bool {
	if r == nil || r.rig == nil {
		return false
	}
	var clipsBuf [4]*RigClip
	var timesBuf [4]int
	n := 0
	if step.Body != "" {
		if clip := r.rig.clips[step.Body]; clip != nil {
			clipsBuf[n] = clip
			timesBuf[n] = rigClipTime(clip, bodyElapsed)
			n++
		}
	}
	for _, name := range [3]string{step.Expression, step.Gaze, step.Secondary} {
		if name == "" || name == step.Body {
			continue
		}
		clip := r.rig.clips[name]
		if clip == nil || len(clip.Tracks) == 0 {
			continue
		}
		clipsBuf[n] = clip
		timesBuf[n] = rigClipTime(clip, r.layerElapsed(name, nowMS))
		n++
	}
	if n == 0 {
		return false
	}
	return r.rig.evaluateClipsPose(clipsBuf[:n], timesBuf[:n], out)
}

// renderStepFrame samples the body on the phase clock and the expression,
// gaze, and secondary clips on the clocks started the first time each clip
// was shown. A body-only reaction leaves those clocks untouched.
func (r *CharacterRenderer) renderStepFrame(step PerformanceStep, bodyElapsed int, nowMS int64, size int) *image.NRGBA {
	if r == nil || r.rig == nil || size <= 0 {
		return nil
	}
	var pose rigPose
	if !r.evaluateStepPoseLocked(step, bodyElapsed, nowMS, &pose) {
		return nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	r.rig.rasterizePoseIntoNRGBA(dst, &pose, false)
	return dst
}

// layerElapsed is the time since this layer clip was first shown. Later body
// phases and reactions that omit the clip do not move the mark.
func (r *CharacterRenderer) layerElapsed(name string, nowMS int64) int {
	if name == "" {
		return 0
	}
	if r.layerSince == nil {
		r.layerSince = make(map[string]int64)
	}
	since, ok := r.layerSince[name]
	if !ok {
		r.layerSince[name] = nowMS
		return 0
	}
	if nowMS <= since {
		return 0
	}
	return int(nowMS - since)
}

// performanceStepClips lists body + layer clips that actually carry tracks.
// Packs declare empty gaze_*/secondary_* placeholders; including them only
// multiplies default alpha=1 and wastes a full bone pass.
func performanceStepClips(rr *RigRenderer, step PerformanceStep) []string {
	clips := make([]string, 0, 4)
	if step.Body != "" {
		clips = append(clips, step.Body)
	}
	for _, name := range []string{step.Expression, step.Gaze, step.Secondary} {
		if name == "" || name == step.Body {
			continue
		}
		if rr == nil || rr.clips == nil {
			clips = append(clips, name)
			continue
		}
		clip := rr.clips[name]
		if clip == nil {
			continue
		}
		if len(clip.Tracks) == 0 {
			continue
		}
		clips = append(clips, name)
	}
	return clips
}

func blendRigFrames(previous, current *image.NRGBA, progress float64) *image.NRGBA {
	if previous == nil || current == nil || !previous.Bounds().Eq(current.Bounds()) {
		return current
	}
	progress = math.Max(0, math.Min(1, progress))
	if progress <= 0 {
		dup := image.NewNRGBA(previous.Bounds())
		copy(dup.Pix, previous.Pix)
		return dup
	}
	if progress >= 1 {
		dup := image.NewNRGBA(current.Bounds())
		copy(dup.Pix, current.Pix)
		return dup
	}
	out := image.NewNRGBA(current.Bounds())
	// Straight-alpha lerp (NRGBA is not premultiplied). Naive per-channel
	// blends darken transparent edges during behavior crossfades.
	// Fixed-point: w = progress in 0..256, weights scaled by alpha.
	w := int(progress*256 + 0.5)
	if w < 0 {
		w = 0
	}
	if w > 256 {
		w = 256
	}
	iw := 256 - w
	pp, cp, op := previous.Pix, current.Pix, out.Pix
	for i := 0; i+3 < len(op); i += 4 {
		pa, ca := int(pp[i+3]), int(cp[i+3])
		// outA = pa*(1-t) + ca*t
		oa := (pa*iw + ca*w + 128) >> 8
		if oa > 255 {
			oa = 255
		}
		op[i+3] = byte(oa)
		if oa == 0 {
			op[i], op[i+1], op[i+2] = 0, 0, 0
			continue
		}
		// outC = (c1*a1*(1-t) + c2*a2*t) / outA  (rounded, clamped)
		den := oa * 256
		half := den / 2
		for c := 0; c < 3; c++ {
			v := (int(pp[i+c])*pa*iw + int(cp[i+c])*ca*w + half) / den
			if v > 255 {
				v = 255
			}
			op[i+c] = byte(v)
		}
	}
	return out
}

// EventCue reports the cue bound to a host event without starting it.
func (r *CharacterRenderer) EventCue(event string) (string, bool) {
	if r == nil || r.director == nil {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.director.EventCue(event)
}

// TriggerClip plays one authored body clip as a one-shot. An unknown clip
// returns false and leaves the current performance alone. This does not add
// a host event: the performer vocabulary stays fixed, and the host chooses
// the clip for a gesture it already classified.
func (r *CharacterRenderer) TriggerClip(clip string, nowMS int64) bool {
	if r == nil || r.rig == nil || clip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	body := r.rig.Clip(clip)
	if body == nil || body.DurationMS < 1 {
		return false
	}
	if r.state == "" {
		r.state = StateIdle
	}
	step := PerformanceStep{
		Body:       clip,
		Interrupt:  "soft",
		DurationMS: body.DurationMS,
	}
	if r.director != nil && r.director.performer != nil {
		step.CrossfadeMS = r.director.performer.Rules.CrossfadeMS
	}
	if r.director != nil && r.director.currentMood != "" {
		step.Mood = r.director.currentMood
	}
	r.pending = nil
	r.pendingAfterLoop = false
	r.pendingSinceMS = 0
	// A host event queued before the first pose is replayed by the next
	// RenderState. This clip is the newer instruction, so that event must
	// not replace it on the following frame.
	r.deferredEvent = ""
	r.transitionToLockedWithoutExit(step, nowMS)
	return true
}

// ClipCue returns the authored sound cue name for clip, or empty if none.
func (r *CharacterRenderer) ClipCue(clip string) string {
	if r == nil || r.rig == nil || clip == "" {
		return ""
	}
	c := r.rig.Clip(clip)
	if c == nil {
		return ""
	}
	return c.Cue
}

// PlayingBody is the body clip on screen. The drag hold uses it so a long
// pick-up is not restarted on every frame.
func (r *CharacterRenderer) PlayingBody() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.step.Body
}

// TriggerEvent starts one validated short reaction. It is intentionally a
// separate method so host windows can map only allowlisted local events.
func (r *CharacterRenderer) TriggerEvent(event string, nowMS int64) bool {
	if r == nil || r.director == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.step.Body == "" {
		if !IsAllowedPerformerEvent(event) {
			return false
		}
		// Keep only the latest semantic interaction while the first state is
		// assembled. This bounds memory and prevents an old hover from replaying
		// after a newer task transition.
		r.deferredEvent = event
		return true
	}
	return r.triggerEventLocked(event, nowMS)
}

func (r *CharacterRenderer) triggerEventLocked(event string, nowMS int64) bool {
	step := r.director.SelectEvent(event, nowMS)
	if step.Body == "" {
		return false
	}
	// Reactions are deliberately one-shots. The semantic state renderer resumes
	// after DurationMS, preserving the former loop as the visual baseline.
	step.Loop = ""
	step.Exit = ""
	if step.Interrupt == "after_loop" && r.step.Body != "" && !r.canFinishCurrentStep(nowMS) {
		copy := step
		r.pending = &copy
		r.pendingAfterLoop = true
		r.pendingSinceMS = nowMS
		return true
	}
	// Soft interactions are direct and interruptible. An after-loop reaction
	// reaches this path only at a natural loop boundary, so it first gets the
	// authored exit of the current behavior.
	r.pending = nil
	r.pendingAfterLoop = false
	r.pendingSinceMS = 0
	if step.Interrupt == "after_loop" {
		r.transitionToLocked(step, nowMS)
	} else {
		r.transitionToLockedWithoutExit(step, nowMS)
	}
	return true
}

// transitionToLocked respects an authored exit clip before entering the next
// semantic behavior. It keeps state changes and after-loop reactions spatially
// continuous, while soft direct interactions can still respond immediately.
func (r *CharacterRenderer) transitionToLocked(target PerformanceStep, nowMS int64) {
	if target.Body == "" {
		return
	}
	previous, previousElapsed := r.step, nowMS-r.startedMS
	if previous.Body != "" && previous.Exit != "" {
		exit := previous
		exit.Body = previous.Exit
		exit.Loop = ""
		exit.Exit = ""
		exit.EntryMS = 0
		exit.DwellMS = 0
		exit.DurationMS = clipDuration(r.rig.rig, exit.Body)
		r.step, r.startedMS = exit, nowMS
		r.looping = false
		copy := target
		r.pending = &copy
		r.pendingAfterLoop = false
		r.pendingSinceMS = 0
		r.exiting = true
		r.setPrevious(previous, previousElapsed, nowMS)
		return
	}
	r.transitionToLockedWithoutExit(target, nowMS)
}

// afterLoopDeadlineReached bounds the latency of an after_loop event. Natural
// boundaries still win, but an irregular render cadence or a very long loop
// must not defer a meaningful local response indefinitely.
func (r *CharacterRenderer) afterLoopDeadlineReached(nowMS int64) bool {
	if r == nil || !r.pendingAfterLoop || r.pendingSinceMS <= 0 || r.director == nil || r.director.performer == nil {
		return false
	}
	return nowMS-r.pendingSinceMS >= int64(r.director.performer.Rules.MaxInterruptMS)
}

func (r *CharacterRenderer) transitionToLockedWithoutExit(target PerformanceStep, nowMS int64) {
	previous, previousElapsed := r.step, nowMS-r.startedMS
	r.step, r.startedMS = target, nowMS
	r.looping = false
	r.exiting = false
	r.setPrevious(previous, previousElapsed, nowMS)
}

func (r *CharacterRenderer) setPrevious(step PerformanceStep, elapsedMS, nowMS int64) {
	if step.Body == "" || r == nil || r.director == nil || r.director.performer == nil || r.director.performer.Rules.CrossfadeMS < 1 {
		r.previous = PerformanceStep{}
		r.previousAt = 0
		r.previousElapsed = 0
		return
	}
	r.previous, r.previousAt, r.previousElapsed = step, nowMS, elapsedMS
}

// idleLoopReadyToExit reports that the looping idle body is on the pose its
// exit was authored from. A missed seam does not wait through a second cycle.
func (r *CharacterRenderer) idleLoopReadyToExit(nowMS int64) bool {
	if r == nil || r.canFinishCurrentStep(nowMS) {
		return true
	}
	clip := r.rig.clips[r.step.Body]
	if clip == nil || clip.DurationMS < 1 {
		return true
	}
	sinceDwell := nowMS - r.startedMS - int64(r.step.DwellMS)
	return sinceDwell >= int64(clip.DurationMS)
}

func (r *CharacterRenderer) canFinishCurrentStep(nowMS int64) bool {
	if r == nil || r.step.Body == "" {
		return true
	}
	if !r.looping {
		// A one-shot reaction has no entry/loop split. Its interrupt boundary is
		// the end of its authored clip, not time zero (EntryMS is intentionally
		// zero for reactions). This prevents an after_loop event from cutting a
		// click/hover response off on the very next frame.
		if r.step.Loop == "" && r.step.DurationMS > 0 {
			return nowMS-r.startedMS >= int64(r.step.DurationMS)
		}
		return nowMS-r.startedMS >= int64(r.step.EntryMS)
	}
	clip := r.rig.clips[r.step.Body]
	if clip == nil || clip.DurationMS < 1 {
		return true
	}
	return (nowMS-r.startedMS)%int64(clip.DurationMS) < 50
}

// IsLooping reports whether the effective state clip loops. Callers can keep
// looping idle phases stable across a state switch while one-shot gestures
// still start when their semantic state is entered.
func (r *RigRenderer) IsLooping(state PetRuntimeState) bool {
	clip := r.clipForState(state)
	return clip != nil && clip.Loop
}

// Render composes a clip at elapsedMS into a square NRGBA image. Rig design
// coordinates use a 256×256 reference canvas; rendering is scaled to pet size.
func (r *RigRenderer) Render(state PetRuntimeState, elapsedMS, size int) *image.NRGBA {
	if r == nil || r.rig == nil || size <= 0 {
		return nil
	}
	// Multi-part packs need body + expression; body-only would stack every face
	// (trackAlpha defaults to 1). Prefer the same pairing as settings preview.
	if r.multiHead {
		bodyClip := bodyClipForState(r, state)
		exprClip := expressionClipForState(r, state)
		if bodyClip != "" && exprClip != "" {
			return r.RenderClips([]string{bodyClip, exprClip}, elapsedMS, size)
		}
		if bodyClip != "" {
			return r.RenderClip(bodyClip, elapsedMS, size)
		}
	}
	clip := r.clipForState(state)
	return r.renderClip(clip, elapsedMS, size)
}

// RenderClip renders one named, validated rig clip. It is used by the v3
// performance director; an absent clip returns nil so callers retain fallback.
func (r *RigRenderer) RenderClip(name string, elapsedMS, size int) *image.NRGBA {
	if r == nil {
		return nil
	}
	return r.renderClip(r.clips[name], elapsedMS, size)
}

// RenderClips composes local transform tracks from body, expression, gaze,
// and secondary layers into one pose instead of alpha-stacking whole pets.
func (r *RigRenderer) RenderClips(names []string, elapsedMS, size int) *image.NRGBA {
	if r == nil {
		return nil
	}
	clips := make([]*RigClip, 0, len(names))
	for _, name := range names {
		if clip := r.clips[name]; clip != nil {
			clips = append(clips, clip)
		}
	}
	return r.renderClips(clips, elapsedMS, size)
}

func (r *RigRenderer) renderClip(clip *RigClip, elapsedMS, size int) *image.NRGBA {
	return r.renderClips([]*RigClip{clip}, elapsedMS, size)
}

func (r *RigRenderer) renderClips(clips []*RigClip, elapsedMS, size int) *image.NRGBA {
	if r == nil || r.rig == nil || size <= 0 || len(clips) == 0 {
		return nil
	}
	times := make([]int, len(clips))
	for i, clip := range clips {
		if clip == nil {
			return nil
		}
		times[i] = rigClipTime(clip, elapsedMS)
	}
	return r.renderClipsTimed(clips, times, size)
}

func (r *RigRenderer) renderClipsTimed(clips []*RigClip, times []int, size int) *image.NRGBA {
	if r == nil || r.rig == nil || size <= 0 || len(clips) == 0 || len(times) != len(clips) {
		return nil
	}
	startT := time.Now()
	var pose rigPose
	if !r.evaluateClipsPose(clips, times, &pose) {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	r.rasterizePoseIntoNRGBA(out, &pose, false)
	r.renderMetrics.record(time.Since(startT).Nanoseconds(), false)
	return out
}

// evaluateClipsPose evaluates bone local transforms and slot states into a
// stack-allocated rigPose using precompiled clip track indices (zero map
// lookups and zero heap allocations per frame).
func (r *RigRenderer) evaluateClipsPose(clips []*RigClip, times []int, out *rigPose) bool {
	if r == nil || r.rig == nil || out == nil || len(clips) == 0 || len(times) != len(clips) {
		return false
	}
	cr := r.ensureCompiled()
	if cr == nil {
		return false
	}
	boneCount := len(r.rig.Bones)
	slotCount := len(cr.slots)
	if boneCount > maxRigBones {
		boneCount = maxRigBones
	}
	if slotCount > maxRigSlots {
		slotCount = maxRigSlots
	}

	var cClipsBuf [8]*compiledClip
	n := len(clips)
	if n > len(cClipsBuf) {
		n = len(cClipsBuf)
	}
	exprDriven := false
	for i := 0; i < n; i++ {
		clip := clips[i]
		if clip == nil {
			return false
		}
		cc := cr.clips[clip]
		if cc == nil {
			// Rare fallback for dynamically synthesized clips not in r.clips.
			cc = compileOneClip(clip, r.rig.Bones, cr.slots, nil)
		}
		cClipsBuf[i] = cc
		if cc.drivesExprAlpha {
			exprDriven = true
		}
	}
	cClips := cClipsBuf[:n]

	out.boneCount = boneCount
	out.slotCount = slotCount
	out.exprDriven = exprDriven

	// 1. Evaluate bone local transforms (prior to parent hierarchy combination,
	// so pose-space crossfade and micro-life springs operate cleanly in local space).
	for i := 0; i < boneCount; i++ {
		bone := r.rig.Bones[i]
		local := rigTransform{x: bone.X, y: bone.Y, rotation: bone.Rotate, sx: nonZero(bone.ScaleX), sy: nonZero(bone.ScaleY)}
		for ci := 0; ci < n; ci++ {
			if frames := cClips[ci].boneTracks[i]; len(frames) > 0 {
				local = applyRigTrack(local, frames, times[ci])
			}
		}
		out.bones[i] = local
	}

	// 2. Evaluate slot local transforms, alphas, tints, and optional texture swaps.
	adorn := r.adornments.Load()
	bestHeadAlpha := 0.0
	bestHeadState := ""
	needHeadOff := r.join.enabled && len(r.join.stateHeadOffset) > 0 && cr.headBoneIdx >= 0

	for i := 0; i < slotCount; i++ {
		cs := &cr.slots[i]
		sp := &out.slots[i]
		sp.visible = false
		if cs.boneIdx < 0 || cs.boneIdx >= boneCount || cs.tex == nil {
			continue
		}
		if adorn != nil && adorn.owned[cs.slot.Name] && !adorn.visible[cs.slot.Name] {
			continue
		}
		if r.multiHead && !exprDriven && cs.isExprHead && !cs.isHair && !cs.isIdleExpr {
			continue
		}

		local := rigTransform{x: cs.slot.X, y: cs.slot.Y, rotation: cs.slot.Rotate, sx: nonZero(cs.slot.ScaleX), sy: nonZero(cs.slot.ScaleY)}
		alpha := 1.0
		tintR, tintG, tintB := uint8(255), uint8(255), uint8(255)
		tinted := false
		tex := cs.tex

		for ci := 0; ci < n; ci++ {
			cc := cClips[ci]
			tAt := times[ci]
			if frames := cc.slotTracks[i]; len(frames) > 0 {
				local, alpha, tintR, tintG, tintB, tinted, tex = applySlotTrack(local, alpha, tintR, tintG, tintB, tinted, tex, frames, tAt, cr.premulTex)
			}
			if !cs.sameBoneAsSlot {
				if frames := cc.boneTracks[cs.boneIdx]; len(frames) > 0 {
					local, alpha, tintR, tintG, tintB, tinted, tex = applySlotTrack(local, alpha, tintR, tintG, tintB, tinted, tex, frames, tAt, cr.premulTex)
				}
			}
		}
		if needHeadOff && cs.isExprHead && !cs.isHair && cs.exprState != "" && alpha > bestHeadAlpha {
			bestHeadAlpha = alpha
			bestHeadState = cs.exprState
		}
		sp.local = local
		sp.alpha = alpha
		sp.tintR = tintR
		sp.tintG = tintG
		sp.tintB = tintB
		sp.tinted = tinted
		sp.tex = tex
		sp.visible = alpha >= 0.02
	}

	if needHeadOff && bestHeadAlpha >= 0.5 && bestHeadState != "" {
		if off, ok := r.join.stateHeadOffset[bestHeadState]; ok {
			out.bones[cr.headBoneIdx].x += off.X
			out.bones[cr.headBoneIdx].y += off.Y
		}
	}
	return true
}

// lerpRigPose blends two evaluated local poses in bone/slot space using a
// smooth ease-in-out curve and shortest-path angular interpolation.
func lerpRigPose(prev, cur *rigPose, progress float64, out *rigPose) {
	t := easeRig(progress, "ease-in-out")
	out.boneCount = cur.boneCount
	out.slotCount = cur.slotCount
	out.exprDriven = cur.exprDriven || prev.exprDriven

	for i := 0; i < cur.boneCount; i++ {
		if i < prev.boneCount {
			a, b := prev.bones[i], cur.bones[i]
			out.bones[i] = rigTransform{
				x:        lerp(a.x, b.x, t),
				y:        lerp(a.y, b.y, t),
				rotation: lerpAngleDeg(a.rotation, b.rotation, t),
				sx:       lerp(a.sx, b.sx, t),
				sy:       lerp(a.sy, b.sy, t),
				skewX:    lerp(a.skewX, b.skewX, t),
				skewY:    lerp(a.skewY, b.skewY, t),
			}
		} else {
			out.bones[i] = cur.bones[i]
		}
	}
	for i := 0; i < cur.slotCount; i++ {
		b := cur.slots[i]
		if i >= prev.slotCount {
			out.slots[i] = b
			continue
		}
		a := prev.slots[i]
		if !a.visible && !b.visible {
			out.slots[i].visible = false
			continue
		}
		aa, ba := a.alpha, b.alpha
		if !a.visible {
			aa = 0
		}
		if !b.visible {
			ba = 0
		}
		alpha := lerp(aa, ba, t)
		if alpha < 0.02 {
			out.slots[i].visible = false
			continue
		}
		var sp rigSlotPose
		if !a.visible {
			sp = b
			sp.alpha = alpha
		} else if !b.visible {
			sp = a
			sp.alpha = alpha
		} else {
			sp.local = rigTransform{
				x:        lerp(a.local.x, b.local.x, t),
				y:        lerp(a.local.y, b.local.y, t),
				rotation: lerpAngleDeg(a.local.rotation, b.local.rotation, t),
				sx:       lerp(a.local.sx, b.local.sx, t),
				sy:       lerp(a.local.sy, b.local.sy, t),
				skewX:    lerp(a.local.skewX, b.local.skewX, t),
				skewY:    lerp(a.local.skewY, b.local.skewY, t),
			}
			sp.alpha = alpha
			if a.tinted || b.tinted {
				sp.tinted = true
				sp.tintR = uint8(lerp(float64(a.tintR), float64(b.tintR), t) + 0.5)
				sp.tintG = uint8(lerp(float64(a.tintG), float64(b.tintG), t) + 0.5)
				sp.tintB = uint8(lerp(float64(a.tintB), float64(b.tintB), t) + 0.5)
			} else {
				sp.tintR, sp.tintG, sp.tintB = 255, 255, 255
			}
			if t < 0.5 && a.tex != nil {
				sp.tex = a.tex
			} else {
				sp.tex = b.tex
			}
		}
		sp.visible = true
		out.slots[i] = sp
	}
}

func lerpAngleDeg(a, b, t float64) float64 {
	delta := b - a
	for delta > 180 {
		delta -= 360
	}
	for delta < -180 {
		delta += 360
	}
	return a + delta*t
}

// rasterizePoseIntoNRGBA combines the bone hierarchy once and composites every
// visible slot onto a pooled premultiplied canvas before unpacking into dst.
func (r *RigRenderer) rasterizePoseIntoNRGBA(dst *image.NRGBA, pose *rigPose, flipX bool) {
	if r == nil || dst == nil || pose == nil {
		return
	}
	cr := r.ensureCompiled()
	if cr == nil {
		return
	}
	size := dst.Bounds().Dx()
	if size <= 0 || dst.Bounds().Dy() != size {
		return
	}

	var worldBones [maxRigBones]rigTransform
	for _, index := range r.parentOrder {
		if index < 0 || index >= pose.boneCount {
			continue
		}
		local := pose.bones[index]
		if p := cr.parentIdx[index]; p >= 0 && p < pose.boneCount {
			local = combineRigTransform(worldBones[p], local)
		}
		worldBones[index] = local
	}

	poolPtr, premul := borrowPremulCanvas(size)
	defer releasePremulCanvas(poolPtr)

	var bodyWorld rigTransform
	var bodyAlpha float64
	var bodyPivotX, bodyPivotY float64
	haveBody := false

	dirtyMinX, dirtyMinY := size, size
	dirtyMaxX, dirtyMaxY := 0, 0
	anyDrew := false
	expandDirty := func(x0, y0, x1, y1 int, ok bool) {
		if !ok {
			return
		}
		anyDrew = true
		if x0 < dirtyMinX {
			dirtyMinX = x0
		}
		if y0 < dirtyMinY {
			dirtyMinY = y0
		}
		if x1 > dirtyMaxX {
			dirtyMaxX = x1
		}
		if y1 > dirtyMaxY {
			dirtyMaxY = y1
		}
	}

	for i := 0; i < pose.slotCount; i++ {
		sp := &pose.slots[i]
		if !sp.visible || sp.tex == nil || sp.alpha < 0.02 {
			continue
		}
		cs := &cr.slots[i]
		world := combineRigTransform(worldBones[cs.boneIdx], sp.local)
		if cs.isBodySlot {
			bodyWorld = world
			bodyAlpha = sp.alpha
			bodyPivotX, bodyPivotY = cs.pivotX, cs.pivotY
			haveBody = true
		}
		expandDirty(drawPremulTexture(premul, size, size, sp.tex, world, cs.pivotX, cs.pivotY, sp.alpha, sp.tintR, sp.tintG, sp.tintB, sp.tinted, flipX))
	}

	// Collar cover: re-draw upper body (or explicit overlay) on top of heads so
	// clothing hides residual neck plugs — the #1 multi-part failure mode.
	if r.join.enabled && r.join.collarCover && haveBody && bodyAlpha > 0 {
		cover := cr.collarOverlayPremul
		if cover == nil {
			cover = cr.collarCoverPremul
		}
		if cover != nil {
			expandDirty(drawPremulTexture(premul, size, size, cover, bodyWorld, bodyPivotX, bodyPivotY, bodyAlpha, 255, 255, 255, false, flipX))
		}
	}

	if !anyDrew {
		clear(dst.Pix)
		return
	}
	premulToNRGBARect(dst.Pix, premul, size, dirtyMinX, dirtyMinY, dirtyMaxX, dirtyMaxY)
}

// joinHeadOffsetForClips returns a head bone offset when exactly one expression
// head is visible and join.state_head_offset names that expression's state.
func (r *RigRenderer) joinHeadOffsetForClips(clips []*RigClip, times []int) RigHeadOffset {
	if r == nil || !r.join.enabled || len(r.join.stateHeadOffset) == 0 || len(r.join.headSlots) == 0 {
		return RigHeadOffset{}
	}
	// Match draw path: body-only multi-head treats only idle expression as visible.
	exprDriven := clipsDriveExpressionAlpha(clips, r.slots)
	// Find the active expression head slot (highest alpha among head slots).
	active := ""
	best := 0.0
	for _, name := range r.join.headSlots {
		var slot *RigSlot
		for i := range r.slots {
			if r.slots[i].Name == name {
				slot = &r.slots[i]
				break
			}
		}
		if slot == nil || isHairSlot(*slot) {
			continue
		}
		if r.multiHead && !exprDriven && !isIdleExpressionSlot(*slot) {
			continue
		}
		a := 1.0
		bone := slot.Bone
		for i, clip := range clips {
			if clip == nil {
				continue
			}
			a *= trackAlpha(clip.Tracks[name], times[i])
			if bone != "" && bone != name {
				a *= trackAlpha(clip.Tracks[bone], times[i])
			}
		}
		if a > best {
			best = a
			active = name
		}
	}
	if best < 0.5 || active == "" {
		return RigHeadOffset{}
	}
	state := expressionSlotToState(active)
	if state == "" {
		return RigHeadOffset{}
	}
	return r.join.stateHeadOffset[state]
}

func expressionSlotToState(slot string) string {
	s := strings.ToLower(slot)
	// Common patterns: h_idle, slot_h_listen, head_speak, f_think, face_alert
	pairs := []struct{ key, state string }{
		{"listen", "listening"},
		{"think", "thinking"},
		{"speak", "speaking"},
		{"done", "done"},
		{"alert", "alert"},
		{"quiet", "quiet"},
		{"idle", "idle"},
	}
	for _, p := range pairs {
		if strings.Contains(s, p.key) {
			return p.state
		}
	}
	return ""
}

func (r *RigRenderer) drawCollarCover(dst *image.NRGBA, bodyWorld rigTransform, bodyTex *image.NRGBA, alpha float64) {
	if dst == nil || alpha <= 0 {
		return
	}
	// Prefer explicit overlay texture when declared.
	if r.join.collarOverlay != "" {
		if overlay := r.textures[r.join.collarOverlay]; overlay != nil {
			drawRigTexture(dst, overlay, bodyWorld, alpha)
			return
		}
	}
	cover := r.collarCoverTex
	if cover == nil && bodyTex != nil {
		// Fallback if load path skipped cache (should be rare).
		frac := r.join.collarCoverFrac
		if frac <= 0 {
			frac = 0.18
		}
		cover = bodyTopStrip(bodyTex, frac)
	}
	if cover == nil {
		return
	}
	drawRigTexture(dst, cover, bodyWorld, alpha)
}

// bodyTopStrip returns a same-size copy of src with only the top frac kept
// opaque (soft feather at the strip bottom). Used to re-cover the neck join.
func bodyTopStrip(src *image.NRGBA, frac float64) *image.NRGBA {
	if src == nil {
		return nil
	}
	if frac < 0.05 {
		frac = 0.05
	}
	if frac > 0.40 {
		frac = 0.40
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewNRGBA(b)
	// Content top/bottom via raw alpha (once at load).
	pix := src.Pix
	stride := src.Stride
	top, bot := -1, -1
	for y := 0; y < h; y++ {
		row := y * stride
		for x := 0; x < w; x++ {
			if pix[row+x*4+3] > 16 {
				if top < 0 {
					top = y
				}
				bot = y
				break
			}
		}
	}
	if top < 0 || bot < top {
		return nil
	}
	contentH := bot - top + 1
	stripH := int(math.Round(float64(contentH) * frac))
	if stripH < 4 {
		stripH = 4
	}
	end := top + stripH
	if end > h {
		end = h
	}
	feather := stripH / 4
	if feather < 2 {
		feather = 2
	}
	outPix := out.Pix
	outStride := out.Stride
	for y := top; y < end; y++ {
		fade := 1.0
		if y > end-feather {
			fade = float64(end-y) / float64(feather)
		}
		si := y * stride
		di := y * outStride
		for x := 0; x < w; x++ {
			o := x * 4
			a := pix[si+o+3]
			if a == 0 {
				continue
			}
			outPix[di+o] = pix[si+o]
			outPix[di+o+1] = pix[si+o+1]
			outPix[di+o+2] = pix[si+o+2]
			outPix[di+o+3] = uint8(float64(a)*fade + 0.5)
		}
	}
	return out
}

func rigClipTime(clip *RigClip, elapsedMS int) int {
	if clip == nil || clip.DurationMS < 1 {
		return 0
	}
	if clip.Loop {
		elapsedMS %= clip.DurationMS
	}
	if elapsedMS < 0 {
		return 0
	}
	if elapsedMS > clip.DurationMS {
		return clip.DurationMS
	}
	return elapsedMS
}

func rigParentOrder(rig *Rig) ([]int, map[string]int, error) {
	if rig == nil {
		return nil, nil, fmt.Errorf("nil rig")
	}
	index := make(map[string]int, len(rig.Bones))
	for i, bone := range rig.Bones {
		index[bone.Name] = i
	}
	order := make([]int, 0, len(rig.Bones))
	added := make([]bool, len(rig.Bones))
	for len(order) < len(rig.Bones) {
		progress := false
		for i, bone := range rig.Bones {
			if added[i] || (bone.Parent != "" && !added[index[bone.Parent]]) {
				continue
			}
			added[i] = true
			order = append(order, i)
			progress = true
		}
		if !progress {
			return nil, nil, fmt.Errorf("invalid cyclic rig hierarchy")
		}
	}
	return order, index, nil
}

func (r *RigRenderer) clipForState(state PetRuntimeState) *RigClip {
	if r == nil {
		return nil
	}
	// Prefer explicit state name, then common v3 loop naming (listening_loop).
	st := string(state)
	for _, name := range []string{st, st + "_loop", st + "_in"} {
		if clip := r.clips[name]; clip != nil {
			return clip
		}
	}
	if name := bodyClipForState(r, state); name != "" {
		if clip := r.clips[name]; clip != nil {
			return clip
		}
	}
	if clip := r.clips["idle"]; clip != nil {
		return clip
	}
	return r.fallbackClip
}

// rigClips turns map values into stable pointers once at load time. This
// removes per-frame slice allocation, sorting, and value copying when a pack
// falls back from an unsupported state clip.
func rigClips(rig *Rig) (map[string]*RigClip, *RigClip) {
	clips := make(map[string]*RigClip, len(rig.Clips))
	keys := make([]string, 0, len(rig.Clips))
	for name, clip := range rig.Clips {
		copy := clip
		clips[name] = &copy
		keys = append(keys, name)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return clips, nil
	}
	// Prefer a calm idle loop over alphabetically first clip (often alert_in).
	for _, prefer := range []string{
		"idle_breathe_loop",
		"idle_breathe",
		"idle",
		"idle_breathe_in",
	} {
		if c := clips[prefer]; c != nil {
			return clips, c
		}
	}
	return clips, clips[keys[0]]
}

func nonZero(v float64) float64 {
	if v == 0 {
		return 1
	}
	return v
}

func combineRigTransform(parent, local rigTransform) rigTransform {
	radians := parent.rotation * math.Pi / 180
	cos, sin := math.Cos(radians), math.Sin(radians)
	x := local.x * parent.sx
	y := local.y * parent.sy
	return rigTransform{
		x:        parent.x + x*cos - y*sin,
		y:        parent.y + x*sin + y*cos,
		rotation: parent.rotation + local.rotation,
		sx:       parent.sx * local.sx,
		sy:       parent.sy * local.sy,
		skewX:    parent.skewX + local.skewX,
		skewY:    parent.skewY + local.skewY,
	}
}

func findKeyframeSpan(frames []RigKeyframe, at int) (before, after RigKeyframe) {
	n := len(frames)
	if at >= frames[n-1].AtMS {
		last := frames[n-1]
		return last, last
	}
	if n <= 8 {
		for i := 1; i < n; i++ {
			if frames[i].AtMS >= at {
				return frames[i-1], frames[i]
			}
		}
		last := frames[n-1]
		return last, last
	}
	lo, hi := 1, n-1
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if frames[mid].AtMS < at {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return frames[lo-1], frames[lo]
}

func applyRigTrack(base rigTransform, frames []RigKeyframe, at int) rigTransform {
	if len(frames) == 0 {
		return base
	}
	if at <= frames[0].AtMS {
		first := frames[0]
		base.x += first.X
		base.y += first.Y
		base.rotation += first.Rotate
		base.sx *= nonZero(first.ScaleX)
		base.sy *= nonZero(first.ScaleY)
		base.skewX += first.SkewX
		base.skewY += first.SkewY
		return base
	}
	before, after := findKeyframeSpan(frames, at)
	t := 0.0
	if after.AtMS > before.AtMS {
		t = float64(at-before.AtMS) / float64(after.AtMS-before.AtMS)
	}
	t = easeRig(t, after.Ease)
	base.x += lerp(before.X, after.X, t)
	base.y += lerp(before.Y, after.Y, t)
	base.rotation += lerp(before.Rotate, after.Rotate, t)
	base.sx *= nonZero(lerp(nonZero(before.ScaleX), nonZero(after.ScaleX), t))
	base.sy *= nonZero(lerp(nonZero(before.ScaleY), nonZero(after.ScaleY), t))
	base.skewX += lerp(before.SkewX, after.SkewX, t)
	base.skewY += lerp(before.SkewY, after.SkewY, t)
	return base
}

func lookupSwapTex(texMap map[string]*premulTexture, name string) *premulTexture {
	if texMap == nil || name == "" {
		return nil
	}
	if swap := texMap[name]; swap != nil {
		return swap
	}
	return texMap[safeRel(name)]
}

// applySlotTrack evaluates transform, alpha, tint, and texture swap in a single
// keyframe lookup pass per track.
func applySlotTrack(
	base rigTransform,
	alpha float64,
	tintR, tintG, tintB uint8,
	tinted bool,
	tex *premulTexture,
	frames []RigKeyframe,
	at int,
	texMap map[string]*premulTexture,
) (rigTransform, float64, uint8, uint8, uint8, bool, *premulTexture) {
	if len(frames) == 0 {
		return base, alpha, tintR, tintG, tintB, tinted, tex
	}
	if at <= frames[0].AtMS {
		first := frames[0]
		base.x += first.X
		base.y += first.Y
		base.rotation += first.Rotate
		base.sx *= nonZero(first.ScaleX)
		base.sy *= nonZero(first.ScaleY)
		base.skewX += first.SkewX
		base.skewY += first.SkewY
		if first.Alpha != nil {
			alpha *= math.Max(0, math.Min(1, *first.Alpha))
		}
		if first.Tint != "" {
			if r, g, b, ok := parseHexTint(first.Tint); ok {
				tintR, tintG, tintB = mulTint(tintR, r), mulTint(tintG, g), mulTint(tintB, b)
				tinted = true
			}
		}
		if swap := lookupSwapTex(texMap, first.Texture); swap != nil {
			tex = swap
		}
		return base, alpha, tintR, tintG, tintB, tinted, tex
	}
	before, after := findKeyframeSpan(frames, at)
	rawT := 0.0
	if after.AtMS > before.AtMS {
		rawT = float64(at-before.AtMS) / float64(after.AtMS-before.AtMS)
	}
	t := easeRig(rawT, after.Ease)
	base.x += lerp(before.X, after.X, t)
	base.y += lerp(before.Y, after.Y, t)
	base.rotation += lerp(before.Rotate, after.Rotate, t)
	base.sx *= nonZero(lerp(nonZero(before.ScaleX), nonZero(after.ScaleX), t))
	base.sy *= nonZero(lerp(nonZero(before.ScaleY), nonZero(after.ScaleY), t))
	base.skewX += lerp(before.SkewX, after.SkewX, t)
	base.skewY += lerp(before.SkewY, after.SkewY, t)

	if before.Alpha != nil || after.Alpha != nil {
		a, b := 1.0, 1.0
		if before.Alpha != nil {
			a = *before.Alpha
		}
		if after.Alpha != nil {
			b = *after.Alpha
		}
		alpha *= math.Max(0, math.Min(1, lerp(a, b, t)))
	}
	if before.Tint != "" || after.Tint != "" {
		r1, g1, b1 := uint8(255), uint8(255), uint8(255)
		r2, g2, b2 := uint8(255), uint8(255), uint8(255)
		ok1, ok2 := false, false
		if before.Tint != "" {
			r1, g1, b1, ok1 = parseHexTint(before.Tint)
		}
		if after.Tint != "" {
			r2, g2, b2, ok2 = parseHexTint(after.Tint)
		}
		if ok1 || ok2 {
			mr := uint8(clampFloat(lerp(float64(r1), float64(r2), t)+0.5, 0, 255))
			mg := uint8(clampFloat(lerp(float64(g1), float64(g2), t)+0.5, 0, 255))
			mb := uint8(clampFloat(lerp(float64(b1), float64(b2), t)+0.5, 0, 255))
			tintR, tintG, tintB = mulTint(tintR, mr), mulTint(tintG, mg), mulTint(tintB, mb)
			tinted = true
		}
	}
	if (before.Texture != "" || after.Texture != "") && texMap != nil {
		pick := before.Texture
		if rawT >= 1 && after.Texture != "" {
			pick = after.Texture
		} else if pick == "" && rawT >= 0.5 {
			pick = after.Texture
		}
		if swap := lookupSwapTex(texMap, pick); swap != nil {
			tex = swap
		}
	}
	return base, alpha, tintR, tintG, tintB, tinted, tex
}

func mulTint(a, b uint8) uint8 {
	return uint8((uint32(a)*uint32(b) + 127) / 255)
}

func trackAlpha(frames []RigKeyframe, at int) float64 {
	if len(frames) == 0 {
		return 1
	}
	if at <= frames[0].AtMS {
		if frames[0].Alpha != nil {
			return math.Max(0, math.Min(1, *frames[0].Alpha))
		}
		return 1
	}
	before, after := findKeyframeSpan(frames, at)
	a, b := 1.0, 1.0
	if before.Alpha != nil {
		a = *before.Alpha
	}
	if after.Alpha != nil {
		b = *after.Alpha
	}
	t := 0.0
	if after.AtMS > before.AtMS {
		t = easeRig(float64(at-before.AtMS)/float64(after.AtMS-before.AtMS), after.Ease)
	}
	return math.Max(0, math.Min(1, lerp(a, b, t)))
}

func easeRig(t float64, mode string) float64 {
	t = math.Max(0, math.Min(1, t))
	switch mode {
	case "", "linear":
		return t
	case "ease-in":
		return t * t * t
	case "ease-out":
		u := 1 - t
		return 1 - u*u*u
	case "ease-in-out":
		return t * t * (3 - 2*t)
	case "spring":
		// Damped harmonic overshoot: smooth arrival with lively follow-through.
		if t <= 0 {
			return 0
		}
		if t >= 1 {
			return 1
		}
		return 1.0 - math.Exp(-6.0*t)*math.Cos(2.5*math.Pi*t)
	case "bounce":
		// Elastic settle curve suited for jumps, hops, and cheerful pops.
		const n1 = 7.5625
		const d1 = 2.75
		switch {
		case t < 1/d1:
			return n1 * t * t
		case t < 2/d1:
			u := t - 1.5/d1
			return n1*u*u + 0.75
		case t < 2.5/d1:
			u := t - 2.25/d1
			return n1*u*u + 0.9375
		default:
			u := t - 2.625/d1
			return n1*u*u + 0.984375
		}
	case "step":
		if t >= 1 {
			return 1
		}
		return 0
	default:
		lower := strings.ToLower(mode)
		if lower != mode {
			return easeRig(t, lower)
		}
		return t
	}
}
func lerp(a, b, t float64) float64 { return a + (b-a)*t }

// copyToNRGBA preserves a texture's natural aspect ratio. Rig slots anchor to
// the centre of their source image, so coercing a 2:1 claw texture into a
// square changes the intended character silhouette before animation starts.
func copyToNRGBA(src image.Image) *image.NRGBA {
	if src == nil {
		return nil
	}
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)
	return dst
}

func drawRigTexture(dst, src *image.NRGBA, tr rigTransform, alpha float64) {
	if dst == nil || src == nil || alpha <= 0 {
		return
	}
	scale := float64(dst.Bounds().Dx()) / 256
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	cx, cy := float64(sw)/2, float64(sh)/2
	angle := tr.rotation * math.Pi / 180
	cos, sin := math.Cos(angle), math.Sin(angle)
	sx, sy := tr.sx*scale, tr.sy*scale
	if sx == 0 || sy == 0 {
		return
	}
	dx, dy := tr.x*scale, tr.y*scale

	// AABB of the four texture corners in destination space — multi-part packs
	// draw 8–11 slots; full-canvas inverse maps were ~9× more work than needed.
	minX, minY := math.MaxInt32, math.MaxInt32
	maxX, maxY := math.MinInt32, math.MinInt32
	for _, corner := range [4][2]float64{
		{0, 0},
		{float64(sw), 0},
		{0, float64(sh)},
		{float64(sw), float64(sh)},
	} {
		ux := (corner[0] - cx) * sx
		uy := (corner[1] - cy) * sy
		x := ux*cos - uy*sin + dx
		y := ux*sin + uy*cos + dy
		// pad 1px for floor sampling
		ix0, iy0 := int(math.Floor(x))-1, int(math.Floor(y))-1
		ix1, iy1 := int(math.Ceil(x))+1, int(math.Ceil(y))+1
		if ix0 < minX {
			minX = ix0
		}
		if iy0 < minY {
			minY = iy0
		}
		if ix1 > maxX {
			maxX = ix1
		}
		if iy1 > maxY {
			maxY = iy1
		}
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX > dw {
		maxX = dw
	}
	if maxY > dh {
		maxY = dh
	}
	if minX >= maxX || minY >= maxY {
		return
	}

	srcPix := src.Pix
	srcStride := src.Stride
	dstPix := dst.Pix
	dstStride := dst.Stride
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			px, py := float64(x)-dx, float64(y)-dy
			lx := (px*cos+py*sin)/sx + cx
			ly := (-px*sin+py*cos)/sy + cy
			ix, iy := int(math.Floor(lx)), int(math.Floor(ly))
			if ix < 0 || iy < 0 || ix >= sw || iy >= sh {
				continue
			}
			si := iy*srcStride + ix*4
			sa8 := srcPix[si+3]
			if sa8 == 0 {
				continue
			}
			// Premultiply slot alpha into source alpha (same as prior path).
			sa8 = uint8(float64(sa8) * alpha)
			if sa8 == 0 {
				continue
			}
			di := y*dstStride + x*4
			overRigPixelPix(dstPix, di, srcPix[si], srcPix[si+1], srcPix[si+2], sa8)
		}
	}
}

func overRigPixel(dst *image.NRGBA, x, y int, src color.NRGBA) {
	if dst == nil {
		return
	}
	overRigPixelPix(dst.Pix, dst.PixOffset(x, y), src.R, src.G, src.B, src.A)
}

// overRigPixelPix blends one straight-alpha NRGBA source over dst at byte offset i.
func overRigPixelPix(dstPix []uint8, i int, sr, sg, sb, sa8 uint8) {
	if sa8 == 0 {
		return
	}
	if sa8 == 255 {
		dstPix[i] = sr
		dstPix[i+1] = sg
		dstPix[i+2] = sb
		dstPix[i+3] = 255
		return
	}
	sa := float64(sa8) / 255
	da := float64(dstPix[i+3]) / 255
	oa := sa + da*(1-sa)
	if oa == 0 {
		return
	}
	inv := 1 / oa
	dstPix[i] = uint8(((float64(sr)/255)*sa+(float64(dstPix[i])/255)*da*(1-sa))*inv*255 + 0.5)
	dstPix[i+1] = uint8(((float64(sg)/255)*sa+(float64(dstPix[i+1])/255)*da*(1-sa))*inv*255 + 0.5)
	dstPix[i+2] = uint8(((float64(sb)/255)*sa+(float64(dstPix[i+2])/255)*da*(1-sa))*inv*255 + 0.5)
	dstPix[i+3] = uint8(oa*255 + 0.5)
}
