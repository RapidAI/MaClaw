package petpack

import (
	"math"
	"sync/atomic"
)

// RenderMetricsSnapshot reports lightweight runtime performance telemetry for
// the pet animation engine (safe to read from settings UI / diagnostics).
type RenderMetricsSnapshot struct {
	FramesRendered uint64  `json:"frames_rendered"`
	AvgRenderUS    float64 `json:"avg_render_us"`
	LastRenderUS   int64   `json:"last_render_us"`
	PeakRenderUS   int64   `json:"peak_render_us"`
	PoseCrossfades uint64  `json:"pose_crossfades"`
}

type renderMetrics struct {
	frames         atomic.Uint64
	totalNS        atomic.Int64
	lastNS         atomic.Int64
	peakNS         atomic.Int64
	poseCrossfades atomic.Uint64
}

func (m *renderMetrics) record(elapsedNS int64, crossfaded bool) {
	if m == nil || elapsedNS < 0 {
		return
	}
	m.frames.Add(1)
	m.totalNS.Add(elapsedNS)
	m.lastNS.Store(elapsedNS)
	for {
		cur := m.peakNS.Load()
		if elapsedNS <= cur || m.peakNS.CompareAndSwap(cur, elapsedNS) {
			break
		}
	}
	if crossfaded {
		m.poseCrossfades.Add(1)
	}
}

func (m *renderMetrics) snapshot() RenderMetricsSnapshot {
	if m == nil {
		return RenderMetricsSnapshot{}
	}
	n := m.frames.Load()
	total := m.totalNS.Load()
	avgUS := 0.0
	if n > 0 {
		avgUS = float64(total) / float64(n) / 1000.0
	}
	return RenderMetricsSnapshot{
		FramesRendered: n,
		AvgRenderUS:    math.Round(avgUS*10) / 10,
		LastRenderUS:   m.lastNS.Load() / 1000,
		PeakRenderUS:   m.peakNS.Load() / 1000,
		PoseCrossfades: m.poseCrossfades.Load(),
	}
}

// springState holds the live 2nd-order angular spring-damper state for one
// declared RigSpring bone.
type springState struct {
	boneIdx    int
	parentIdx  int
	stiffness  float64
	damping    float64
	maxAngle   float64
	dragFactor float64
	gravity    float64
	windAmp    float64
	windFreq   float64
	windPhase  float64

	angle          float64
	vel            float64
	prevParentRot  float64
	prevParentInit bool
}

// microLifeState adds organic, non-scripted procedural motion layers on top of
// authored skeletal poses:
//   - Declarative spring-damper secondary physics (hair, ears, tail, charms)
//   - Smooth cursor gaze look-at (eyes + subtle head & ear follow)
//   - Autonomous natural blinking (irregular interval + occasional double-blink)
//   - Real-time speech energy lip-sync modulation
//   - Timed emotional expression overlay (for care actions / celebrations)
type microLifeState struct {
	springs   []springState
	lastNowMS int64

	// External look target in normalized [-1..1] coordinates relative to pet center.
	targetLookX float64
	targetLookY float64
	lookX       float64
	lookY       float64
	lookActive  bool

	// External locomotion / drag velocity in design-pixels per second.
	extVelX float64
	extVelY float64

	// Speech / singing RMS energy in [0..1] for real-time lip-sync modulation.
	speechLevel float64

	// Autonomous natural blink scheduler.
	blinkEnabled    bool
	blinkSeed       uint64
	nextBlinkMS     int64
	blinkStartMS    int64
	blinkDoubleNext bool

	// Timed emotional expression / gaze overlay (e.g., petting, feeding, level-up).
	tempExpr    string
	tempGaze    string
	tempUntilMS int64

	// Cached bone indices for micro-life channels (-1 if absent in this pack).
	headBoneIdx  int
	eyesBoneIdx  int
	mouthBoneIdx int
	earLBoneIdx  int
	earRBoneIdx  int
}

func newMicroLifeState(rr *RigRenderer, seed uint64) microLifeState {
	ml := microLifeState{
		blinkEnabled: true,
		blinkSeed:    seed ^ 0x9e3779b97f4a7c15,
		headBoneIdx:  -1,
		eyesBoneIdx:  -1,
		mouthBoneIdx: -1,
		earLBoneIdx:  -1,
		earRBoneIdx:  -1,
	}
	if rr == nil || rr.rig == nil {
		return ml
	}
	if idx, ok := rr.boneIndex["head"]; ok {
		ml.headBoneIdx = idx
	}
	if idx, ok := rr.boneIndex["eyes"]; ok {
		ml.eyesBoneIdx = idx
	}
	if idx, ok := rr.boneIndex["mouth"]; ok {
		ml.mouthBoneIdx = idx
	}
	if idx, ok := rr.boneIndex["ear_l"]; ok {
		ml.earLBoneIdx = idx
	}
	if idx, ok := rr.boneIndex["ear_r"]; ok {
		ml.earRBoneIdx = idx
	}
	if len(rr.rig.Springs) > 0 {
		ml.springs = make([]springState, 0, len(rr.rig.Springs))
		for i, sp := range rr.rig.Springs {
			bIdx, ok := rr.boneIndex[sp.Bone]
			if !ok {
				continue
			}
			pIdx := -1
			if p := rr.rig.Bones[bIdx].Parent; p != "" {
				if idx, pok := rr.boneIndex[p]; pok {
					pIdx = idx
				}
			}
			stiff := sp.Stiffness
			if stiff <= 0 {
				stiff = 140
			}
			damp := sp.Damping
			if damp <= 0 {
				damp = 12
			}
			maxAng := sp.MaxAngle
			if maxAng <= 0 {
				maxAng = 24
			}
			drag := sp.DragFactor
			if drag == 0 {
				drag = 0.6
			}
			wFreq := sp.WindFreq
			if wFreq <= 0 {
				wFreq = 0.6
			}
			ml.springs = append(ml.springs, springState{
				boneIdx:    bIdx,
				parentIdx:  pIdx,
				stiffness:  stiff,
				damping:    damp,
				maxAngle:   maxAng,
				dragFactor: drag,
				gravity:    sp.Gravity,
				windAmp:    sp.WindAmp,
				windFreq:   wFreq,
				windPhase:  float64(i) * 1.37,
			})
		}
	}
	return ml
}

// step advances procedural springs, gaze damping, and autonomous blink timers.
// Time deltas are clamped to [0, 60ms] so window hides or wall-clock jumps
// never destabilize the integrator.
func (ml *microLifeState) step(nowMS int64, pose *rigPose, state PetRuntimeState) {
	if ml == nil || pose == nil {
		return
	}
	dtMS := int64(0)
	if ml.lastNowMS > 0 && nowMS > ml.lastNowMS {
		dtMS = nowMS - ml.lastNowMS
		if dtMS > 60 {
			dtMS = 60
		}
	}
	ml.lastNowMS = nowMS
	dt := float64(dtMS) / 1000.0

	// Clear expired temporary emotion overlay.
	if ml.tempUntilMS > 0 && nowMS >= ml.tempUntilMS {
		ml.tempExpr = ""
		ml.tempGaze = ""
		ml.tempUntilMS = 0
	}

	// 1. Cursor gaze look-at (smooth exponential follow, relaxed during quiet).
	tx, ty := 0.0, 0.0
	if ml.lookActive && state != StateQuiet {
		tx, ty = ml.targetLookX, ml.targetLookY
	}
	if dt > 0 {
		alpha := 1.0 - math.Exp(-dt*10.0)
		ml.lookX += (tx - ml.lookX) * alpha
		ml.lookY += (ty - ml.lookY) * alpha
		if math.Abs(ml.lookX) < 0.002 && tx == 0 {
			ml.lookX = 0
		}
		if math.Abs(ml.lookY) < 0.002 && ty == 0 {
			ml.lookY = 0
		}
	}
	if ml.lookX != 0 || ml.lookY != 0 {
		if ml.eyesBoneIdx >= 0 && ml.eyesBoneIdx < pose.boneCount {
			pose.bones[ml.eyesBoneIdx].x += ml.lookX * 3.2
			pose.bones[ml.eyesBoneIdx].y += ml.lookY * 2.2
		}
		if ml.headBoneIdx >= 0 && ml.headBoneIdx < pose.boneCount {
			pose.bones[ml.headBoneIdx].rotation += ml.lookX * 5.5
			pose.bones[ml.headBoneIdx].y += ml.lookY * 1.4
		}
		if ml.earLBoneIdx >= 0 && ml.earLBoneIdx < pose.boneCount {
			pose.bones[ml.earLBoneIdx].rotation += ml.lookX*3.0 - ml.lookY*2.5
		}
		if ml.earRBoneIdx >= 0 && ml.earRBoneIdx < pose.boneCount {
			pose.bones[ml.earRBoneIdx].rotation += ml.lookX*3.0 + ml.lookY*2.5
		}
	}

	// 2. Autonomous natural blinking (only when eyes are open and not sleeping).
	if ml.blinkEnabled && state != StateQuiet && ml.eyesBoneIdx >= 0 && ml.eyesBoneIdx < pose.boneCount {
		eyeSY := pose.bones[ml.eyesBoneIdx].sy
		if eyeSY > 0.65 {
			blinkScale := ml.sampleBlinkScale(nowMS)
			if blinkScale < 0.999 {
				pose.bones[ml.eyesBoneIdx].sy *= blinkScale
			}
		}
	}

	// 3. Real-time speech / singing lip-sync modulation.
	if ml.speechLevel > 0.02 && ml.mouthBoneIdx >= 0 && ml.mouthBoneIdx < pose.boneCount {
		lvl := clampFloat(ml.speechLevel, 0, 1)
		// Preserve sign (negative scaleY is used by frown/pout expressions).
		if pose.bones[ml.mouthBoneIdx].sy >= 0 {
			pose.bones[ml.mouthBoneIdx].sy *= 1.0 + lvl*0.55
			pose.bones[ml.mouthBoneIdx].sx *= 1.0 + lvl*0.12
		}
	}

	// 4. Declarative spring-damper physics on secondary bones.
	if len(ml.springs) > 0 && dt > 0 {
		// Decay external velocity smoothly if the host stops updating it.
		velDecay := math.Exp(-dt * 8.0)
		evx := ml.extVelX
		evy := ml.extVelY
		ml.extVelX *= velDecay
		ml.extVelY *= velDecay
		if math.Abs(ml.extVelX) < 0.1 {
			ml.extVelX = 0
		}
		if math.Abs(ml.extVelY) < 0.1 {
			ml.extVelY = 0
		}

		tSec := float64(nowMS) / 1000.0
		for i := range ml.springs {
			sp := &ml.springs[i]
			if sp.boneIdx < 0 || sp.boneIdx >= pose.boneCount {
				continue
			}
			// Parent rotation impulse: sudden head/torso turns kick the spring in
			// the opposite direction for natural follow-through.
			parentRot := 0.0
			if sp.parentIdx >= 0 && sp.parentIdx < pose.boneCount {
				parentRot = pose.bones[sp.parentIdx].rotation
			}
			parentDelta := 0.0
			if sp.prevParentInit {
				parentDelta = parentRot - sp.prevParentRot
			}
			sp.prevParentRot = parentRot
			sp.prevParentInit = true

			// Target rest angle from ambient wind + gravity droop + external drag.
			target := 0.0
			if sp.windAmp > 0 {
				target += sp.windAmp * math.Sin(2*math.Pi*sp.windFreq*tSec+sp.windPhase)
			}
			if sp.gravity != 0 {
				target -= parentRot * sp.gravity * 0.25
			}
			if sp.dragFactor > 0 {
				target += clampFloat(-evx*0.045*sp.dragFactor, -sp.maxAngle*0.75, sp.maxAngle*0.75)
				target += clampFloat(evy*0.025*sp.dragFactor, -sp.maxAngle*0.4, sp.maxAngle*0.4)
			}

			// Kick angular velocity inversely to parent rotation change (clamped
			// so rapid back-to-back redraws never spike the spring integrator).
			if parentDelta != 0 && sp.dragFactor > 0 {
				parentVel := clampFloat(parentDelta/dt, -420, 420)
				sp.vel -= parentVel * 0.22 * sp.dragFactor
			}

			// Semi-implicit Euler integration (stable for dt <= 0.06s with substeps).
			const substeps = 2
			subDt := dt / substeps
			for s := 0; s < substeps; s++ {
				acc := sp.stiffness*(target-sp.angle) - sp.damping*sp.vel
				sp.vel += acc * subDt
				sp.angle += sp.vel * subDt
				if sp.angle > sp.maxAngle {
					sp.angle = sp.maxAngle
					if sp.vel > 0 {
						sp.vel *= -0.25
					}
				} else if sp.angle < -sp.maxAngle {
					sp.angle = -sp.maxAngle
					if sp.vel < 0 {
						sp.vel *= -0.25
					}
				}
			}

			pose.bones[sp.boneIdx].rotation += sp.angle
		}
	}
}

func (ml *microLifeState) sampleBlinkScale(nowMS int64) float64 {
	const blinkDurationMS = 160
	if ml.nextBlinkMS == 0 {
		ml.scheduleNextBlink(nowMS)
		return 1.0
	}
	if ml.blinkStartMS == 0 && nowMS >= ml.nextBlinkMS {
		ml.blinkStartMS = nowMS
	}
	if ml.blinkStartMS == 0 {
		return 1.0
	}
	elapsed := nowMS - ml.blinkStartMS
	if elapsed < 0 || elapsed >= blinkDurationMS {
		ml.blinkStartMS = 0
		if ml.blinkDoubleNext {
			ml.blinkDoubleNext = false
			ml.nextBlinkMS = nowMS + 140
		} else {
			ml.scheduleNextBlink(nowMS)
		}
		return 1.0
	}
	// Quick snap close (0..65ms), smooth reopen (65..160ms).
	if elapsed < 65 {
		t := float64(elapsed) / 65.0
		return 1.0 - 0.86*easeRig(t, "ease-out")
	}
	t := float64(elapsed-65) / float64(blinkDurationMS-65)
	return 0.14 + 0.86*easeRig(t, "ease-in-out")
}

func (ml *microLifeState) scheduleNextBlink(nowMS int64) {
	ml.blinkSeed = ml.blinkSeed*6364136223846793005 + 1442695040888963407
	// Natural blink cadence: 2.6s to 6.2s.
	interval := int64(2600 + (ml.blinkSeed>>16)%3600)
	ml.nextBlinkMS = nowMS + interval
	// ~18% chance of an expressive double blink.
	ml.blinkDoubleNext = ((ml.blinkSeed >> 8) % 100) < 18
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
