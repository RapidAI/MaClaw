package guiapp

import (
	"context"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

const skydiveOwner = "skydive"

// skydiveFreshFrameWait is how long a Skydive refresh waits for a frame
// newer than the last action before it captures. It is not added to the
// shared post-action settle used by ordinary computer use.
var skydiveFreshFrameWait = 400 * time.Millisecond

// skydiveFreshFramePoll is how often the refresh wait rechecks the frame
// completion time. Tests replace skydiveNowFn/skydiveSleepFn instead.
var skydiveFreshFramePoll = 15 * time.Millisecond

// skydiveNowFn and skydiveSleepFn are the clock seams for fresh-frame waits,
// utterance TTL, backoff and acting windows. Tests replace them.
var (
	skydiveNowFn   = time.Now
	skydiveSleepFn = func(d time.Duration) {
		if d > 0 {
			time.Sleep(d)
		}
	}
	// skydiveGOOS is the platform seam for the darwin-only Screen Recording
	// arm-gate guidance. Tests replace it to pin both branches on one machine.
	skydiveGOOS = func() string { return runtime.GOOS }
	// skydiveAccessibilityTrusted reports that the OS will actually deliver
	// injected input events. On macOS CGEventPost silently DROPS events while
	// the Accessibility TCC permission is missing — every Skydive whitelist
	// action (click/type/key/scroll) would no-op behind a listening chip
	// until the effect check gives up with no_visible_effect. Generic
	// Computer Use keeps that a warning (YOLO/pixel paths degrade), but
	// Skydive's contract is to act, so the arm gate refuses. Other platforms
	// deliver events without such a gate and keep this default; the darwin
	// build overrides it (skydive_accessibility_darwin.go — there is no
	// _other stub to read, the pairing note lives here) and tests flip it
	// directly.
	skydiveAccessibilityTrusted = func() bool { return true }
)

// Thresholds from the live-desktop plan. They are not an API.
const (
	skydiveVoiceTTL            = 60 * time.Second
	skydiveModelTimeoutWake    = 45 * time.Second
	skydiveModelTimeoutPartial = 15 * time.Second
	skydiveBackoffAfter        = 3
	skydiveBackoffBase         = 30 * time.Second
	skydiveBackoffMax          = 5 * time.Minute
	skydiveModelFailLimit      = 6
	skydiveNoVoiceActionLimit  = 5
	skydiveActingWindow        = 2 * time.Second
	skydiveObserveHandoffTTL   = 5 * time.Second
	skydiveObserveCacheTTL     = 15 * time.Second
)

// skydiveObserveHandoff holds one fresh, unused observation from a beat that
// was preempted by newer speech (partial -> voice, voice -> partial, or
// wake -> partial) before it could act. The preempting beat consumes it once
// on the same arm epoch and foreground window instead of spending another
// full screenshot + UIA + OCR cycle on the unchanged screen.
type skydiveObserveHandoff struct {
	epoch        uint64
	window       string
	observed     string
	image        string
	visionW      int
	visionH      int
	observedRoot uintptr
	observedRect skydiveRect
	at           time.Time
}

// skydiveStatusDimension is a fixed list of status reasons. Keeping the
// taxonomy in one place keeps logs and tests aligned.
const (
	skydiveReasonDisarmed       = "disarmed"
	skydiveReasonPaused         = "paused"
	skydiveReasonStopped        = "stopped"
	skydiveReasonLeaseLost      = "lease_lost"
	skydiveReasonStepsExhausted = "steps_exhausted"
	skydiveReasonWindowHung     = "window_hung"
	skydiveReasonInputDenied    = "input_denied"
	skydiveReasonMicFailed      = "mic_failed"
	skydiveReasonChatBusy       = "chat_busy"
	skydiveReasonBackoff        = "backoff"
	skydiveReasonWhitelist      = "whitelist_denied"
	skydiveReasonStaleObserve   = "stale_observe"
	skydiveReasonPartialBudget  = "partial_budget"
	skydiveReasonNoVoice        = "no_voice"
	skydiveReasonDone           = "done"
	skydiveReasonSecurityWindow = "security_window"
	skydiveReasonEscalated      = "escalated"
	skydiveReasonRepeatFailed   = "repeat_failed"
	skydiveReasonTakeover       = "human_takeover"
	skydiveReasonPointerMoved   = "pointer_moved"
	skydiveReasonNoEffect       = "no_visible_effect"
	skydiveReasonWindowChanged         = "window_changed"
	skydiveReasonWindowGeometryChanged = "window_geometry_changed"
	skydiveReasonConfirmPending        = "confirm_pending"
	skydiveReasonDestructive           = "destructive_denied"
	skydiveReasonUIPIBlocked           = "uipi_blocked"
	skydiveReasonObserveTimeout        = "observe_timeout"
	skydiveReasonObserveBusy           = "observe_busy"
	skydiveReasonScrollBlocked         = "scroll_blocked"
	skydiveReasonProtectedFrame        = "protected_black_frame"
)

var errSkydiveSecurityWindow = errors.New("skydive: security window")
var errSkydiveBackoff = errors.New("skydive: model backoff")

// skydivePreflightDefault prepares and checks the prerequisites before
// arming. Operator-fixable checks come first, so a refused arm persists no
// side effects and starts no provisioning: a missing model service (the arm
// cannot configure the operator's LLM endpoint) rejects before the ASR
// prerequisite is ESTABLISHED — Skydive is voice-driven, so arming
// re-enables the ASR switch and provisions a missing model
// (ensureSkydiveASR) instead of refusing with a dead-end "还没准备好".
// skydivePreflightFn is the replaceable indirection tests stub the whole
// gate through.
func skydivePreflightDefault(a *App) error {
	if a == nil {
		return errors.New("应用尚未就绪")
	}
	cfg := skydiveLLMConfig(a)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return errors.New("模型服务还没有配置")
	}
	return a.ensureSkydiveASR()
}

var skydivePreflightFn = skydivePreflightDefault

// skydiveProbeForeground tries one foreground crop before arming. A failure
// leaves the switch off. Tests replace it; production captures the crop.
//
// On Windows the probe first tries the same GDI thumbnail path the diff loop
// uses. That proves the foreground crop is readable without the PNG encode
// (and the PrintWindow composite a blank GDI frame falls back to), which used
// to sit synchronously in front of the arm result and add seconds to startup.
// When the fast path is unavailable or fails, the full capture keeps the old
// error semantics.
var skydiveProbeForeground = func() error {
	if computeruse.TitleBlocked(cuForegroundTitle()) {
		return errSkydiveSecurityWindow
	}
	if _, _, ok := captureComputerUseThumb(0, "", true, skydiveDiffGridW, skydiveDiffGridH); ok {
		return nil
	}
	_, err := captureComputerUseScreen(0, "", true)
	return err
}

// skydiveLeasePathFn is the lease file ReadLease checks. Arm does not create
// that file and does not take the process lease.
var skydiveLeasePathFn = computerUseLeasePath

// skydiveObservedByG records the observation generation for the current
// goroutine. A pixel click on a goroutine that has not observed in this
// generation must not run MapVisionClick. With a single decision maker only
// one actor observes at a time; the per-goroutine table still keeps observe
// and dispatch on the same goroutine honest.
var (
	skydiveObservedMu  sync.Mutex
	skydiveObservedByG = map[uint64]uint64{}
)

// skydiveMarkWakeObserved records the generation of this observation for the
// current goroutine and returns it. A beat commits only while its generation
// is still the newest one.
func skydiveMarkWakeObserved() uint64 {
	skydiveRT.mu.Lock()
	skydiveRT.observeGen++
	gen := skydiveRT.observeGen
	// A2: a new model observation starts a fresh effect round. Signature
	// marks recorded under the previous round are stale by definition.
	// The consecutive-unchanged streak and the prompt fact deliberately
	// survive: the next beat's prompt is built after this observe, and
	// the disarm rule counts consecutive unchanged actions, not rounds.
	skydiveRT.observeRound++
	skydiveRT.noEffectSigs = map[string]int{}
	skydiveRT.mu.Unlock()
	skydiveObservedMu.Lock()
	skydiveObservedByG[computerUseGoroutineID()] = gen
	skydiveObservedMu.Unlock()
	return gen
}

func skydiveClearWakeObserved() {
	skydiveObservedMu.Lock()
	delete(skydiveObservedByG, computerUseGoroutineID())
	skydiveObservedMu.Unlock()
}

func skydiveClearAllWakeObserved() {
	skydiveObservedMu.Lock()
	skydiveObservedByG = map[uint64]uint64{}
	skydiveObservedMu.Unlock()
}

func skydiveCurrentObserveGen() uint64 {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.observeGen
}

func skydiveBumpObserveGen() {
	skydiveRT.mu.Lock()
	skydiveRT.observeGen++
	skydiveRT.mu.Unlock()
}

func skydiveWakeSawObserve() bool {
	gen := skydiveCurrentObserveGen()
	if gen == 0 {
		return false
	}
	skydiveObservedMu.Lock()
	ok := skydiveObservedByG[computerUseGoroutineID()] == gen
	skydiveObservedMu.Unlock()
	return ok
}

// skydiveWrote remembers the model-image pair this Skydive call last stored.
// The snapshot is written back only while the slots still hold that pair.
var skydiveWrote struct {
	pending string
	last    string
	ok      bool
}

// skydiveQuiet is set only while a Skydive tool call holds the inject lock.
// Other owners are refused at the guard, so a chat tool is not inside that
// window. Events and metrics that already shipped cannot be unsent; Skydive
// does not emit them.
var skydiveQuiet atomic.Bool

// skydiveActorMu serialises observe -> model -> commit. A new voice partial
// preempts a running wake by cancelling its actor context and bumping
// actorGen; the worker still holds the mutex until it notices the stale beat
// and releases.
var skydiveActorMu sync.Mutex

type skydiveRuntime struct {
	mu          sync.Mutex
	armed       bool
	epoch       uint64
	actorGen    uint64
	observeGen  uint64
	sessionKey  string
	utterance   string
	utteranceAt time.Time
	// A4: this round's target sentence (finalized instructions only; partials
	// never write it) and whether a foreground action has committed, so a
	// mid-task question is answered read-only instead of becoming a command.
	goal       string
	taskActive bool
	// M2: pending watch items (operator utterances the model judged
	// "no action" for). Prompt context only; cleared on Arm/Disarm/new goal
	// and pruned after skydiveWatchItemTTL.
	watchItems   []string
	watchItemsAt map[string]time.Time
	// #6/#10: deterministic user-speaking state and monotonic final-utterance
	// sequence to suppress diff-wakes mid-speech and drop out-of-order finishes.
	userSpeaking     bool
	speakingSince    time.Time
	lastFinalSeq     uint64
	lastModelErrAt   time.Time
	lastError        string
	lastErrorDetail  string
	actionCount int
	// A5: fingerprint and time of the last image Skydive itself sent to
	// the model. The picture stays in globalComputerUse.lastModelImage;
	// only this metadata is skydive's. Disarm clears the metadata, never
	// the picture (snap/restore owns it).
	lastModelImageAt   time.Time
	lastModelImageHash string
	// A6: the last successful local scroll, reusable by contextual repeats
	// for skydiveLocalScrollMemory. Cleared on Arm, Disarm and by any other
	// local command.
	lastLocalScrollDX int
	lastLocalScrollDY int
	lastLocalScrollAt time.Time
	// S1: directional scroll cooldown on an unchanged screen so hitting a
	// scroll boundary does not disarm the session or burn redundant wheels.
	scrollBlockedDir   string
	scrollBlockedRoot  uintptr
	scrollBlockedFrame skydiveFrame
	scrollBlockedUntil time.Time
	// S4a: rate-limits the protected black-frame toast to once per arm epoch.
	protectedFrameNotified bool
	// SC1/SC2: SkyCUA-inspired dual-speed routing and bounded short plan.
	slowRescueArmed       bool
	slowRescueReason      string
	slowRescueUsedInRound int
	shortPlan             string
	shortPlanStepsLeft    int
	shortPlanSetAt        time.Time
	app                   *App
	cancel            context.CancelFunc
	actorCancel       context.CancelFunc
	actorCtx          context.Context
	ctx               context.Context
	frames            []skydiveFrame
	lastAction        string
	lastFrameAt       time.Time
	actionAt          time.Time
	inFlightTools     int
	pendingRelease    bool
	pendingForget     bool
	pendingEpoch      uint64

	statusSeq   uint64
	reason      string
	pendingWake bool
	wakeRunning bool
	wakeEpoch   uint64
	// wakeCancelSeq is the control cancel sequence the running wake was
	// claimed at. A cancel-mark phrase or a soft pause that lands before the
	// worker starts (or while it observes) bumps cancelSeq, so the stale wake
	// aborts instead of starting a fresh actor.
	wakeCancelSeq uint64
	loopDones     []chan struct{}

	voiceRunning     bool
	voiceWorkerEpoch uint64
	// voiceActiveKey tracks the normalised text of the currently executing
	// voice decision so repeating the same utterance while the model is still
	// thinking does not cancel and restart the in-flight request.
	voiceActiveKey   string
	// voicePartialGen is the partial generation at sentence finish; a newer
	// partial bumps partialGen and preempts this voice decision.
	voicePartialGen  uint64
	voicePendingText string
	voicePendingHas  bool
	handoffObserve   *skydiveObserveHandoff
	cachedObserve    *skydiveObserveHandoff

	partialGen         uint64
	partialText        string
	partialHas         bool
	partialWorker      bool
	partialWorkerEpoch uint64
	partialCount       int
	partialLastActed   string
	partialLastSent    string

	modelFailures   int
	backoffUntil    time.Time
	noVoiceActions  int
	roundRequestID  string
	imageDropReason string
	noopStreak      int
	lastChangedRect skydiveRect
	lastDiffRatio   float64
	// M4: duration of the last dispatch, taken by skydiveRecordBeatOutcome.
	lastDispatchMs int64
	// M5: outcome of the last disarm, exposed by SkydiveDiagnostics.
	lastOutcome string

	// Bounded decision memory (B3): cleared on Arm and Disarm.
	recentBeats []skydiveBeatRecord
	recentSigs  []string
	failedSigs  map[string]int
	escalated   bool

	// Diagnostic ring (C3): survives Arm/Disarm, evicts by capacity only.
	diagRing []skydiveDiagEntry

	// Soft pause (C4a): armed stays true, decisions are dropped.
	pausedUntil time.Time

	// G6: painting annotation mode. Armed stays true and listening
	// continues, but no decisions dispatch (the canvas needs the
	// pointer). Esc in the canvas exits.
	painting bool

	// A14: a voice action parked for confirmation (Enter/delete keys).
	// Consumed by a confirm phrase or dropped on expiry.
	pendingConfirm     *skydivePendingConfirm
	confirmConsumedAt  time.Time
	confirmConsumedKey string

	// G2: whether the stop chord was registered for this arm, and the
	// chord attempted. Reported in the status payload so a
	// registration failure is visible.
	stopShortcutAvailable  bool
	stopShortcutChord      string
	textInputShortcutChord string
	paintShortcutChord     string

	// A1 human takeover: consecutive hard takeovers, and the pointer
	// anchor the displacement check compares against. The anchor is the
	// agent's own last known pointer position, not the position at
	// observe time.
	takeoverStreak int

	// A2 effect check: observeRound counts model-initiated observations
	// only (skydiveMarkWakeObserved). No-effect marks live until the
	// next round; a successful commit bumps observeGen, never this.
	observeRound   uint64
	noEffectSigs   map[string]int
	noEffectStreak int
	lastNoEffect   bool
	pointerBaseX   int
	pointerBaseY   int
	pointerBaseSet bool

	// cancelSeq counts control cancellations (cancel-mark phrase, soft pause,
	// disarm). A decision snapshots it when it starts; worker paths check the
	// snapshot before starting an actor and before queueing a replay, so a
	// cancellation always wins over an in-flight decision. Speech preemption
	// (a newer partial or a sentence finish) does not bump it; partialGen and
	// voicePartialGen track that instead. It is never reset on Arm so a stale
	// snapshot can never alias a newer session.
	cancelSeq uint64
}

var skydiveRT skydiveRuntime

var skydiveActingUntil atomic.Int64

func skydiveRuntimeSnapshot() (armed bool, epoch uint64) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed, skydiveRT.epoch
}

func skydiveRuntimeEpochValid(epoch uint64) bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed && epoch != 0 && skydiveRT.epoch == epoch
}

func skydiveModelContext() context.Context {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if !skydiveRT.armed || skydiveRT.ctx == nil {
		return nil
	}
	return skydiveRT.ctx
}

// skydiveBeginActor starts a new decision. It bumps actorGen and derives a
// cancellable context used for the model call so a voice partial or a disarm
// can cancel the in-flight request.
func skydiveBeginActorLocked(epoch uint64) (gen uint64, ctx context.Context, cancel context.CancelFunc) {
	if !skydiveRT.armed || skydiveRT.epoch != epoch || skydiveRT.ctx == nil {
		return 0, nil, nil
	}
	skydiveRT.actorGen++
	gen = skydiveRT.actorGen
	ctx, cancel = context.WithCancel(skydiveRT.ctx)
	skydiveRT.actorCancel = cancel
	skydiveRT.actorCtx = ctx
	return gen, ctx, cancel
}

func skydiveBeginActor(epoch uint64) (gen uint64, ctx context.Context, cancel context.CancelFunc) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveBeginActorLocked(epoch)
}

// skydiveBeginActorSince refuses to start a decision when a control
// cancellation (cancel-mark phrase, soft pause, disarm) landed after the
// decision snapshotted its cancel sequence. Without it a cancellation that
// arrives while the worker observes cancels no actor and the worker would
// then start a brand-new actor that commitAllowed accepts.
func skydiveBeginActorSince(epoch, cancelSeq uint64) (gen uint64, ctx context.Context, cancel context.CancelFunc) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.cancelSeq != cancelSeq {
		return 0, nil, nil
	}
	return skydiveBeginActorLocked(epoch)
}

func skydiveEndActor(gen uint64, cancel context.CancelFunc) {
	if cancel != nil {
		cancel()
	}
	skydiveRT.mu.Lock()
	if skydiveRT.actorGen == gen {
		skydiveRT.actorCancel = nil
		skydiveRT.actorCtx = nil
	}
	skydiveRT.mu.Unlock()
}

func skydiveCancelActorLocked() {
	skydiveRT.actorGen++
	if skydiveRT.actorCancel != nil {
		skydiveRT.actorCancel()
		skydiveRT.actorCancel = nil
	}
	skydiveRT.actorCtx = nil
}

// skydiveCancelForControlLocked is the control-path cancellation used by the
// cancel-mark phrase, soft pause and disarm. It cancels the in-flight actor
// and bumps cancelSeq so a decision that has not started its actor yet also
// aborts instead of cancelling nothing.
func skydiveCancelForControlLocked() {
	skydiveRT.cancelSeq++
	skydiveCancelActorLocked()
}

func skydiveEnterTool() {
	skydiveRT.mu.Lock()
	skydiveRT.inFlightTools++
	skydiveRT.mu.Unlock()
}

// skydiveLeaveTool runs after the tool snapshot is restored. Release and
// forget wait for the last in-flight tool so another owner's sticky mark is
// never dropped while a Skydive snapshot still has to write it back.
func skydiveLeaveTool() {
	skydiveRT.mu.Lock()
	if skydiveRT.inFlightTools > 0 {
		skydiveRT.inFlightTools--
	}
	cleanupRelease := skydiveRT.inFlightTools == 0 && skydiveRT.pendingRelease &&
		skydiveRT.pendingEpoch == skydiveRT.epoch && !skydiveRT.armed
	cleanupForget := false
	if cleanupRelease {
		cleanupForget = skydiveRT.pendingForget
		skydiveRT.pendingRelease = false
		skydiveRT.pendingForget = false
	}
	skydiveRT.mu.Unlock()
	if !cleanupRelease {
		return
	}
	releaseComputerUseSessionForOwner(skydiveOwner)
	if cleanupForget {
		skydiveForgetSessionIfClean()
	}
}

func skydiveArmed() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed
}

func skydiveBound() bool {
	owner, ok := boundComputerUseCallOwner()
	return ok && owner == skydiveOwner
}

func skydiveToolAllowedWhileArmed(tool string) bool {
	switch tool {
	case "computer_windows", "computer_playbook", "computer_done":
		return true
	default:
		return false
	}
}

// skydiveGuardOtherOwner refuses every interactive and observe tool from an
// owner that is not the Skydive goroutine. It runs before cuAttemptFinished
// and before the lease helper, so a refusal does not allocate a session and
// does not create the lease file. An unbound call is not Skydive.
func skydiveGuardOtherOwner(tool string) string {
	if !skydiveArmed() {
		return ""
	}
	if tool == "computer_script" {
		return tool + ": the desktop is in use by Skydive"
	}
	if skydiveToolAllowedWhileArmed(tool) {
		return ""
	}
	if skydiveBound() {
		return ""
	}
	return tool + ": the desktop is in use by Skydive"
}

func skydiveControlLatch() (paused, stopped bool) {
	forEachComputerUseSession(func(sess *computeruse.Session) {
		p, s := sess.ControlState()
		paused = paused || p
		stopped = stopped || s
	})
	return paused, stopped
}

func skydiveForeignLease() bool {
	path := ""
	if skydiveLeasePathFn != nil {
		path = skydiveLeasePathFn()
	}
	state, ok := computeruse.ReadLease(path)
	if !ok {
		return false
	}
	holder := strings.TrimSpace(state.Provider)
	return holder != "" && holder != computerUseLeaseProvider
}

// skydiveLeaseLost reports that this process's own desktop lease was taken
// over. Skydive does not acquire that lease; it only notices a hold that
// already exists.
func skydiveLeaseLost() bool {
	computerUseLeaseMu.Lock()
	lease := computerUseLease
	computerUseLeaseMu.Unlock()
	return lease != nil && lease.Lost()
}

// skydiveWatchLease stops the loop when another program holds the desktop
// or this process has lost the lease it already held.
func skydiveWatchLease() bool {
	if !skydiveForeignLease() && !skydiveLeaseLost() {
		return false
	}
	skydiveDisarmControl(skydiveReasonLeaseLost)
	return true
}

// skydiveVoiceFresh reports whether the operator said something within the
// freshness TTL. Never spoken or expired speech is not fresh.
func skydiveVoiceFresh() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveUtteranceFreshLocked(skydiveNowFn())
}

func skydiveUtteranceFreshLocked(now time.Time) bool {
	if strings.TrimSpace(skydiveRT.utterance) == "" || skydiveRT.utteranceAt.IsZero() {
		return false
	}
	return !now.After(skydiveRT.utteranceAt.Add(skydiveVoiceTTL))
}

func skydiveBackoffBlocked() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveBackoffBlockedLocked(skydiveNowFn())
}

func skydiveBackoffBlockedLocked(now time.Time) bool {
	return !skydiveRT.backoffUntil.IsZero() && now.Before(skydiveRT.backoffUntil)
}

// skydivePausedLocked reports an active soft pause. A pause keeps the session
// armed and the microphone listening, but drops partial/diff decisions
// instead of queueing them.
func skydivePausedLocked(now time.Time) bool {
	return !skydiveRT.pausedUntil.IsZero() && now.Before(skydiveRT.pausedUntil)
}

func skydivePaused() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydivePausedLocked(skydiveNowFn())
}

func skydiveStatusLocked() map[string]any {
	phase := "off"
	if skydiveRT.armed {
		phase = "on"
		if skydiveActingNow() {
			phase = "acting"
		}
	}
	var pausedUntil int64
	if !skydiveRT.pausedUntil.IsZero() && skydiveNowFn().Before(skydiveRT.pausedUntil) {
		pausedUntil = skydiveRT.pausedUntil.Unix()
	}
	st := map[string]any{
		"seq":          skydiveRT.statusSeq,
		"armed":        skydiveRT.armed,
		"phase":        phase,
		"reason":       skydiveRT.reason,
		"pending_wake": skydiveRT.pendingWake,
		"session_key":  skydiveRT.sessionKey,
		"paused_until": pausedUntil,
		// Friendly system/LLM error shown on the work card so the operator
		// knows why Skydive is not responding.
		"last_error":        skydiveRT.lastError,
		"last_error_detail": skydiveRT.lastErrorDetail,
		// The freshest heard text, so the work card renders it without
		// waiting for a skydive:partial event (it mounts mid-listening).
		"utterance": skydiveRT.utterance,
		// G2: stop chord (Ctrl+Shift+M) bound for this arm. False
		// while armed means the third stop insurance is unavailable.
		"stop_shortcut_available": skydiveRT.stopShortcutAvailable,
		"stop_shortcut":           skydiveRT.stopShortcutChord,
		// G6: painting annotation mode suppresses dispatch.
		"painting": skydiveRT.painting,
		// G5: mini-bar preference, read by the work card.
		"work_card_compact": skydiveWorkCompactGet(),
		// Capture mode ("continuous" or "ptt"), read by the rail & work card.
		"capture_mode": skydiveCaptureModeGet(),
	}
	// The parked confirmation, when one is waiting. The key is omitted
	// entirely when nothing is parked (a typed nil map would read as
	// present); the work card renders the summary and counts down from
	// expires_at client-side.
	if skydiveRT.pendingConfirm != nil {
		st["pending_confirm"] = map[string]any{
			"tool":       skydiveRT.pendingConfirm.call.Tool,
			"summary":    skydivePendingConfirmSummary(skydiveRT.pendingConfirm.call),
			"expires_at": skydiveRT.pendingConfirm.expiresAt.Unix(),
		}
	}
	return st
}

func skydiveBumpStatusLocked() map[string]any {
	skydiveRT.statusSeq++
	return skydiveStatusLocked()
}

func skydiveEmitStatusPayload(st map[string]any, app *App) {
	if st == nil {
		return
	}
	if app == nil {
		app = skydiveCurrentApp()
	}
	if app != nil {
		app.emitEvent("skydive:status", st)
		app.skydiveWorkWindowSyncStatus(st)
	}
}

// skydivePublishStatus bumps the status sequence and emits skydive:status.
// It must be called without skydiveRT.mu held.
func skydivePublishStatus() map[string]any {
	skydiveRT.mu.Lock()
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	skydiveEmitStatusPayload(st, app)
	return st
}

// skydiveSetReason records a status reason and emits the new status when it
// changed. Transient errors while disarmed are ignored.
func skydiveSetReason(reason string) {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed && reason != skydiveReasonDisarmed {
		skydiveRT.mu.Unlock()
		return
	}
	if skydiveRT.reason == reason {
		skydiveRT.mu.Unlock()
		return
	}
	skydiveRT.reason = reason
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	skydiveEmitStatusPayload(st, app)
}

func skydiveStatusSnapshot() map[string]any {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveStatusLocked()
}

// skydiveSetLastError updates the friendly error shown on the work card and
// emits a status update when armed and changed.
func skydiveSetLastError(short, detail string) {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed {
		skydiveRT.mu.Unlock()
		return
	}
	if skydiveRT.lastError == short && skydiveRT.lastErrorDetail == detail {
		skydiveRT.mu.Unlock()
		return
	}
	skydiveRT.lastError = short
	skydiveRT.lastErrorDetail = detail
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	skydiveEmitStatusPayload(st, app)
}

func skydiveResetPartialsLocked() {
	skydiveRT.partialGen++
	skydiveRT.partialText = ""
	skydiveRT.partialHas = false
	skydiveRT.partialCount = 0
	skydiveRT.partialLastActed = ""
	skydiveRT.partialLastSent = ""
	skydiveRT.userSpeaking = false
	skydiveRT.speakingSince = time.Time{}
	skydiveRT.voicePendingText = ""
	skydiveRT.voicePendingHas = false
	skydiveRT.handoffObserve = nil
	skydiveRT.cachedObserve = nil
}

func skydiveInvalidateObserveCache() {
	skydiveRT.mu.Lock()
	skydiveRT.cachedObserve = nil
	skydiveRT.mu.Unlock()
}

func skydiveStoreObserveCache(epoch uint64, window, observed, image string, visionW, visionH int, observedRoot uintptr, observedRect skydiveRect, at time.Time) {
	if observedRoot == 0 || strings.TrimSpace(observed) == "" {
		return
	}
	if at.IsZero() {
		at = skydiveNowFn()
	}
	skydiveRT.mu.Lock()
	if skydiveRT.armed && skydiveRT.epoch == epoch {
		skydiveRT.cachedObserve = &skydiveObserveHandoff{
			epoch:        epoch,
			window:       window,
			observed:     observed,
			image:        image,
			visionW:      visionW,
			visionH:      visionH,
			observedRoot: observedRoot,
			observedRect: observedRect,
			at:           at,
		}
	}
	skydiveRT.mu.Unlock()
}

func skydiveTakeCachedObserve(epoch uint64, window, source string) (observed, image string, visionW, visionH int, observedRoot uintptr, observedRect skydiveRect, at time.Time, ok bool) {
	curRoot, curRect := skydiveSnapshotForeground()
	if curRoot == 0 {
		return "", "", 0, 0, 0, skydiveRect{}, time.Time{}, false
	}
	skydiveRT.mu.Lock()
	c := skydiveRT.cachedObserve
	now := skydiveNowFn()
	valid := c != nil && skydiveRT.armed && skydiveRT.epoch == epoch && c.epoch == epoch &&
		c.window == window && c.observedRoot == curRoot && c.observedRect == curRect &&
		strings.TrimSpace(c.observed) != "" &&
		now.Sub(c.at) >= 0 && now.Sub(c.at) <= skydiveObserveCacheTTL
	skydiveRT.mu.Unlock()
	if !valid {
		return "", "", 0, 0, 0, skydiveRect{}, time.Time{}, false
	}
	skydiveDiagRecord(skydiveDiagEntry{Phase: "coalesce", Source: source, Reason: "observe_cache"})
	return c.observed, c.image, c.visionW, c.visionH, c.observedRoot, c.observedRect, c.at, true
}

func skydiveStashHandoffObserveLocked(epoch uint64, window, observed, image string, visionW, visionH int, observedRoot uintptr, observedRect skydiveRect, at time.Time) {
	if !skydiveRT.armed || skydiveRT.epoch != epoch || strings.TrimSpace(observed) == "" {
		return
	}
	if at.IsZero() {
		at = skydiveNowFn()
	}
	skydiveRT.handoffObserve = &skydiveObserveHandoff{
		epoch:        epoch,
		window:       window,
		observed:     observed,
		image:        image,
		visionW:      visionW,
		visionH:      visionH,
		observedRoot: observedRoot,
		observedRect: observedRect,
		at:           at,
	}
}

func skydiveStashHandoffOnSpeechCancel(epoch, cancelSeq uint64, ctx context.Context, err error, window, observed, image string, visionW, visionH int, observedRoot uintptr, observedRect skydiveRect, observeAt time.Time) {
	if !errors.Is(err, context.Canceled) && (ctx == nil || !errors.Is(ctx.Err(), context.Canceled)) {
		return
	}
	skydiveRT.mu.Lock()
	if skydiveRT.armed && skydiveRT.epoch == epoch && skydiveRT.cancelSeq == cancelSeq && !skydiveDecisionSuppressedLocked(skydiveNowFn()) {
		skydiveStashHandoffObserveLocked(epoch, window, observed, image, visionW, visionH, observedRoot, observedRect, observeAt)
	}
	skydiveRT.mu.Unlock()
}

func skydiveTakeHandoffObserve(epoch uint64, window, source string) (observed, image string, visionW, visionH int, observedRoot uintptr, observedRect skydiveRect, at time.Time, ok bool) {
	skydiveRT.mu.Lock()
	h := skydiveRT.handoffObserve
	skydiveRT.handoffObserve = nil
	now := skydiveNowFn()
	valid := h != nil && skydiveRT.armed && skydiveRT.epoch == epoch && h.epoch == epoch &&
		h.window == window && strings.TrimSpace(h.observed) != "" &&
		now.Sub(h.at) >= 0 && now.Sub(h.at) <= skydiveObserveHandoffTTL
	skydiveRT.mu.Unlock()
	if !valid {
		return "", "", 0, 0, 0, skydiveRect{}, time.Time{}, false
	}
	skydiveDiagRecord(skydiveDiagEntry{Phase: "coalesce", Source: source, Reason: "observe_handoff"})
	return h.observed, h.image, h.visionW, h.visionH, h.observedRoot, h.observedRect, h.at, true
}

// skydiveReleaseVoiceSlot finishes the current voice worker's turn. If a
// newer finalized utterance arrived while this worker was still unwinding
// (for example blocked behind a slow partial observe), hand the voice slot
// straight to that utterance instead of dropping it or downgrading it to a
// diff wake (which cannot type or press keys).
func skydiveReleaseVoiceSlot(a *App, epoch uint64) {
	skydiveRT.mu.Lock()
	if skydiveRT.voiceWorkerEpoch != epoch {
		skydiveRT.mu.Unlock()
		return
	}
	now := skydiveNowFn()
	voiceFn := skydiveRunVoiceBeat
	if skydiveRT.armed && skydiveRT.epoch == epoch && skydiveRT.voicePendingHas &&
		strings.TrimSpace(skydiveRT.voicePendingText) != "" &&
		voiceFn != nil && skydiveVoiceBeatEnabled() &&
		!skydiveDecisionSuppressedLocked(now) && !skydiveBackoffBlockedLocked(now) &&
		!skydiveRT.partialHas && skydiveRT.partialGen == skydiveRT.voicePartialGen {
		nextText := skydiveRT.voicePendingText
		skydiveRT.voicePendingText = ""
		skydiveRT.voicePendingHas = false
		skydiveRT.voiceActiveKey = skydivePartialTextKey(nextText)
		if a == nil {
			a = skydiveRT.app
		}
		skydiveRT.mu.Unlock()
		go voiceFn(a, epoch, nextText)
		return
	}
	skydiveRT.voicePendingText = ""
	skydiveRT.voicePendingHas = false
	skydiveRT.voiceActiveKey = ""
	skydiveRT.voiceRunning = false
	rerunWake := false
	if skydiveRT.armed && skydiveRT.epoch == epoch && skydiveRT.pendingWake &&
		!skydiveRT.wakeRunning && !skydiveRT.partialHas && !skydiveRT.partialWorker &&
		!skydiveDecisionSuppressedLocked(now) && !skydiveBackoffBlockedLocked(now) &&
		skydiveUtteranceFreshLocked(now) && !skydiveScreenBusy() {
		skydiveRT.wakeRunning = true
		skydiveRT.wakeEpoch = epoch
		skydiveRT.wakeCancelSeq = skydiveRT.cancelSeq
		skydiveRT.pendingWake = false
		rerunWake = true
		if a == nil {
			a = skydiveRT.app
		}
	}
	skydiveRT.mu.Unlock()
	if rerunWake {
		go skydiveWakeLoop(a, epoch)
	}
}

func skydiveResetPartials() {
	skydiveRT.mu.Lock()
	skydiveResetPartialsLocked()
	skydiveRT.mu.Unlock()
}

// skydiveResolveSessionKey keeps Skydive out of dedicated coding workbench
// tabs. Arming Skydive while a coding tab is focused must never write
// "Skydive" bubbles or escalations into that coding session's transcript;
// route those sessions to the general desktop assistant session instead.
func skydiveResolveSessionKey(a *App, sessionKey string) string {
	key := strings.TrimSpace(sessionKey)
	if key == "" || key == desktopUserID || a == nil {
		return key
	}
	if skydiveIsCodingWorkbenchSession(a, key) {
		return desktopUserID
	}
	return key
}

func skydiveIsCodingWorkbenchSession(a *App, sessionKey string) bool {
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return false
	}
	if strings.HasPrefix(key, acpAssistantSessionOwnerPrefix) {
		return true
	}
	if a == nil {
		return false
	}
	projectPath := projectPathFromSessionOwnerID(key)
	// The frontend passes forward-slash normalized keys (desktop-user:C:/...)
	// while imHandler's sticky coding map keys by OS-normalized paths.
	canonicalOwner := ""
	if projectPath != "" {
		if c := desktopUserID + ":" + projectPath; c != key {
			canonicalOwner = c
		}
	}
	if a.isDesktopCodingWorkbenchSession(key, projectPath) {
		return true
	}
	if canonicalOwner != "" && a.isDesktopCodingWorkbenchSession(canonicalOwner, projectPath) {
		return true
	}
	if hubClient := a.hubClient(); hubClient != nil && hubClient.imHandler != nil && hubClient.imHandler != a.imHandler {
		if hubClient.imHandler.isPureCodingWorkbenchSession(key) {
			return true
		}
		if canonicalOwner != "" && hubClient.imHandler.isPureCodingWorkbenchSession(canonicalOwner) {
			return true
		}
	}
	return false
}

// SkydiveArm turns the live loop on. It does not take the process lease,
// does not bind the global computer-use owner, and does not create a session
// in order to skip a pause or a stop.
func (a *App) SkydiveArm(sessionKey string, voiceListening bool) (map[string]any, error) {
	if voiceListening {
		return skydiveStatusSnapshot(), errors.New("麦克风正被助手占用")
	}
	if !computerUseToolsEnabled() {
		return skydiveStatusSnapshot(), errors.New("Computer Use 已关闭，先在设置里打开")
	}
	if skydivePreflightFn != nil {
		if err := skydivePreflightFn(a); err != nil {
			return skydiveStatusSnapshot(), err
		}
	}
	if paused, stopped := skydiveControlLatch(); paused {
		return skydiveStatusSnapshot(), errors.New("Computer Use 已暂停，先恢复后再开 Skydive")
	} else if stopped {
		return skydiveStatusSnapshot(), errors.New("Computer Use 已停止，先重置后再开 Skydive")
	}
	if skydiveForeignLease() || skydiveLeaseLost() {
		return skydiveStatusSnapshot(), errors.New("另一台程序正在操作这台电脑")
	}
	if skydiveProbeForeground != nil {
		if err := skydiveProbeForeground(); err != nil {
			if errors.Is(err, errSkydiveSecurityWindow) {
				return skydiveStatusSnapshot(), errors.New("当前是安全窗口，不能开启 Skydive")
			}
			// macOS gates the observe capture behind the Screen Recording TCC
			// permission and captureDesktopScreenshot names it in its error;
			// the Linux EnsureScreenRecordingPermission path returns the same
			// wording, so the guidance stays darwin-only. The generic
			// 读不到前台窗口 would send the operator hunting for a window
			// problem when the fix is a system-settings toggle.
			if skydiveGOOS() == "darwin" && strings.Contains(err.Error(), "screen recording") {
				return skydiveStatusSnapshot(), errors.New("需要「屏幕录制」权限才能读取屏幕：请在 系统设置 → 隐私与安全性 → 屏幕录制 中允许 MaClaw，再开启 Skydive")
			}
			return skydiveStatusSnapshot(), errors.New("读不到前台窗口")
		}
	}
	// macOS drops injected events without the Accessibility TCC permission;
	// arming would promise actions the OS silently throws away. Other
	// platforms report trusted through the default seam.
	if !skydiveAccessibilityTrusted() {
		return skydiveStatusSnapshot(), errors.New("需要「辅助功能」权限才能操作窗口：请在 系统设置 → 隐私与安全性 → 辅助功能 中允许 MaClaw，再开启 Skydive")
	}
	// G2: bind the global stop chord before the fresh arm commits, so
	// the first status payload already reports whether it is live.
	// Failure does not block the arm; the status flag surfaces it.
	stopShortcutChord := skydiveStopShortcutChordFor(a)
	stopShortcutOK := skydiveRegisterStopShortcut(stopShortcutChord)
	textInputShortcutChord := skydiveTextInputShortcutChordFor(a)
	skydiveRegisterTextInputShortcut(textInputShortcutChord)
	paintShortcutChord := skydivePaintShortcutChordFor(a)
	skydiveRegisterPaintShortcut(paintShortcutChord)
	resolvedSessionKey := skydiveResolveSessionKey(a, sessionKey)
	skydiveRT.mu.Lock()
	if skydiveRT.armed {
		skydiveRT.sessionKey = resolvedSessionKey
		// The chords were re-registered above; keep the tracked values
		// in step so disarm unregisters what is actually held.
		skydiveRT.stopShortcutAvailable = stopShortcutOK
		skydiveRT.stopShortcutChord = stopShortcutChord
		skydiveRT.textInputShortcutChord = textInputShortcutChord
		skydiveRT.paintShortcutChord = paintShortcutChord
		st := skydiveBumpStatusLocked()
		skydiveRT.mu.Unlock()
		skydiveEmitStatusPayload(st, a)
		return st, nil
	}
	skydiveResetPartialsLocked()
	if sess := cuSessionForOwner(skydiveOwner); sess != nil {
		sess.ResetSteps()
		sess.ClearInputDenied()
		sess.ClearWindowHung()
	}
	ctx, cancel := context.WithCancel(context.Background())
	skydiveRT.epoch++
	epoch := skydiveRT.epoch
	skydiveRT.armed = true
	skydiveRT.sessionKey = resolvedSessionKey
	skydiveRT.utterance = ""
	skydiveRT.utteranceAt = time.Time{}
	skydiveRT.goal = ""
	skydiveRT.taskActive = false
	skydiveRT.actionCount = 0
	skydiveRT.lastModelImageAt = time.Time{}
	skydiveRT.lastModelImageHash = ""
	skydiveRT.lastLocalScrollDX = 0
	skydiveRT.lastLocalScrollDY = 0
	skydiveRT.lastLocalScrollAt = time.Time{}
	skydiveRT.lastAction = ""
	skydiveRT.lastFrameAt = time.Time{}
	skydiveRT.actionAt = time.Time{}
	skydiveRT.app = a
	skydiveRT.cancel = cancel
	skydiveRT.actorCancel = nil
	skydiveRT.actorCtx = nil
	skydiveRT.ctx = ctx
	skydiveRT.pendingRelease = false
	skydiveRT.pendingForget = false
	skydiveRT.pendingEpoch = 0
	skydiveRT.actorGen++
	skydiveRT.reason = ""
	skydiveRT.lastError = ""
	skydiveRT.lastErrorDetail = ""
	skydiveRT.pendingWake = false
	skydiveRT.wakeRunning = false
	skydiveRT.wakeEpoch = epoch
	skydiveRT.voiceRunning = false
	skydiveRT.voiceActiveKey = ""
	skydiveRT.voiceWorkerEpoch = epoch
	skydiveRT.voicePartialGen = 0
	skydiveRT.partialWorker = false
	skydiveRT.partialWorkerEpoch = epoch
	skydiveRT.modelFailures = 0
	skydiveRT.backoffUntil = time.Time{}
	skydiveRT.noVoiceActions = 0
	skydiveRT.roundRequestID = ""
	skydiveRT.imageDropReason = ""
	skydiveRT.noopStreak = 0
	skydiveRT.lastChangedRect = skydiveRect{}
	skydiveRT.lastDiffRatio = 0
	skydiveResetMemoryLocked()
	skydiveRT.pausedUntil = time.Time{}
	skydiveRT.painting = false
	skydiveRT.stopShortcutAvailable = stopShortcutOK
	skydiveRT.stopShortcutChord = stopShortcutChord
	skydiveRT.textInputShortcutChord = textInputShortcutChord
	skydiveRT.paintShortcutChord = paintShortcutChord
	skydiveClearPendingConfirmLocked()
	skydiveRT.confirmConsumedAt = time.Time{}
	skydiveRT.confirmConsumedKey = ""
	skydiveRT.takeoverStreak = 0
	skydiveRT.pointerBaseSet = false
	skydiveActingUntil.Store(0)
	skydivePartialReqSeq.Store(0)
	skydiveEarlyReqSeq.Store(0)
	done := make(chan struct{})
	skydivePruneLoopDonesLocked()
	skydiveRT.loopDones = append(skydiveRT.loopDones, done)
	st := skydiveBumpStatusLocked()
	skydiveRT.mu.Unlock()
	skydiveClearAllWakeObserved()
	skydiveClearLanding()
	skydiveEmitStatusPayload(st, a)
	llmCfg := skydiveLLMConfig(a)
	log.Printf("[skydive] armed epoch=%d session=%q model=%q url=%q vision=%t stop_shortcut=%q(%t) text_shortcut=%q paint_shortcut=%q",
		epoch, resolvedSessionKey, llmCfg.Model, llmCfg.URL, llmCfg.SupportsVision,
		stopShortcutChord, stopShortcutOK, textInputShortcutChord, paintShortcutChord)
	skydiveMaybeProbeVisionAsync(ctx, a, llmCfg)
	skydiveResetVADStream()
	go skydiveLoop(ctx, epoch, done)
	go a.skydivePTTLoop(ctx)
	if skydivePrewarmASR != nil {
		skydivePrewarmASR(a)
	}
	return st, nil
}

// skydiveDisarmCore updates the runtime and cancels in-flight work. It does
// not forget a paused or stopped session.
func skydiveDisarmCore(reason string, app *App) (map[string]any, int) {
	// M5: classify the terminal reason before touching the runtime; the
	// mapping is pure and the outcome is recorded after the unlock.
	outcome := skydiveOutcomeForReason(reason)
	skydiveRT.mu.Lock()
	skydiveRT.armed = false
	skydiveRT.epoch++
	skydiveRT.lastError = ""
	skydiveRT.lastErrorDetail = ""
	skydiveCancelForControlLocked()
	cancel := skydiveRT.cancel
	skydiveRT.cancel = nil
	skydiveRT.ctx = nil
	skydiveRT.frames = nil
	skydiveRT.lastAction = ""
	skydiveRT.utterance = ""
	skydiveRT.utteranceAt = time.Time{}
	skydiveRT.goal = ""
	skydiveRT.taskActive = false
	skydiveRT.actionCount = 0
	skydiveRT.lastModelImageAt = time.Time{}
	skydiveRT.lastModelImageHash = ""
	skydiveRT.lastLocalScrollDX = 0
	skydiveRT.lastLocalScrollDY = 0
	skydiveRT.lastLocalScrollAt = time.Time{}
	skydiveRT.lastFrameAt = time.Time{}
	skydiveRT.actionAt = time.Time{}
	skydiveRT.pendingWake = false
	skydiveRT.voicePartialGen = 0
	skydiveRT.reason = reason
	skydiveActingUntil.Store(0)
	skydiveResetPartialsLocked()
	skydiveRT.modelFailures = 0
	skydiveRT.backoffUntil = time.Time{}
	skydiveRT.noVoiceActions = 0
	skydiveRT.roundRequestID = ""
	skydiveRT.imageDropReason = ""
	skydiveRT.noopStreak = 0
	skydiveRT.lastChangedRect = skydiveRect{}
	skydiveRT.lastDiffRatio = 0
	skydiveResetMemoryLocked()
	skydiveRT.lastOutcome = outcome
	skydiveRT.pausedUntil = time.Time{}
	skydiveRT.painting = false
	skydiveRT.stopShortcutAvailable = false
	stopShortcutChord := skydiveRT.stopShortcutChord
	skydiveRT.stopShortcutChord = ""
	textInputShortcutChord := skydiveRT.textInputShortcutChord
	skydiveRT.textInputShortcutChord = ""
	paintShortcutChord := skydiveRT.paintShortcutChord
	skydiveRT.paintShortcutChord = ""
	skydiveClearPendingConfirmLocked()
	skydiveRT.confirmConsumedAt = time.Time{}
	skydiveRT.confirmConsumedKey = ""
	skydiveRT.takeoverStreak = 0
	skydiveRT.pointerBaseSet = false
	skydivePartialReqSeq.Store(0)
	skydiveEarlyReqSeq.Store(0)
	inFlight := skydiveRT.inFlightTools
	skydiveRT.pendingForget = false
	if inFlight > 0 {
		skydiveRT.pendingRelease = true
		skydiveRT.pendingEpoch = skydiveRT.epoch
	} else {
		skydiveRT.pendingRelease = false
	}
	if app == nil {
		app = skydiveRT.app
	}
	disarmEpoch := skydiveRT.epoch
	st := skydiveBumpStatusLocked()
	skydiveRT.mu.Unlock()
	log.Printf("[skydive] disarmed reason=%s outcome=%s in_flight=%d", reason, outcome, inFlight)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "session_end", Reason: reason, Outcome: outcome})
	skydiveClearLanding()
	skydiveClearAllWakeObserved()
	skydiveResetVADStream()
	skydiveClearObserveOCRCooldown()
	if cancel != nil {
		cancel()
	}
	cleanupUI := func() {
		// Guard against a rapid disarm->arm race: if a newer arm epoch is
		// already active, do not hide its overlays or unregister its chords.
		skydiveRT.mu.Lock()
		stale := skydiveRT.armed || skydiveRT.epoch != disarmEpoch
		skydiveRT.mu.Unlock()
		if stale {
			return
		}
		if skydiveHideCircle != nil {
			skydiveHideCircle()
		}
		// G6: disarm leaves no overlays behind.
		skydiveHidePointerLabel()
		skydiveHidePaintCanvas()
		// G4: likewise dismiss an open typed-command window (and consume
		// its saved foreground handle) so stopping never strands it.
		if app != nil {
			app.hideSkydiveTextInputWindow()
		}
		// G2: release the stop chord on every disarm path. Idempotent, so
		// a disarm that never held the chord is a no-op.
		skydiveUnregisterStopShortcut(stopShortcutChord)
		skydiveUnregisterTextInputShortcut(textInputShortcutChord)
		skydiveUnregisterPaintShortcut(paintShortcutChord)
	}
	if testing.Testing() {
		cleanupUI()
		skydiveEmitStatusPayload(st, app)
	} else {
		// Emit off-status first and run overlay/shortcut UI-thread cleanup
		// asynchronously so a busy Wails UI thread can never stall SkydiveDisarm
		// and leave the frontend stuck on "停止中…".
		skydiveEmitStatusPayload(st, app)
		go cleanupUI()
	}
	return st, inFlight
}

func skydiveDisarmControl(reason string) {
	st, inFlight := skydiveDisarmCore(reason, nil)
	_ = st
	if inFlight == 0 {
		releaseComputerUseSessionForOwner(skydiveOwner)
	}
}

func skydiveDisarmFromControl() {
	skydiveDisarmControl(skydiveReasonDisarmed)
}

func skydiveDisarmWithReason(a *App, reason string) (map[string]any, error) {
	st, inFlight := skydiveDisarmCore(reason, a)
	if inFlight > 0 {
		skydiveRT.mu.Lock()
		if !skydiveRT.armed && skydiveRT.pendingRelease {
			skydiveRT.pendingForget = true
		}
		skydiveRT.mu.Unlock()
		return st, nil
	}
	// Model-only and gate-waiting stages release immediately on disarm.
	releaseComputerUseSessionForOwner(skydiveOwner)
	skydiveForgetSessionIfClean()
	return st, nil
}

// SkydiveDisarm stops the loop. A paused or stopped Skydive session stays,
// so the operator latch is still there on the next arm. This does not cancel
// the assistant, does not release the process lease, and does not call
// acceptanceStopCancel.
func (a *App) SkydiveDisarm() (map[string]any, error) {
	return skydiveDisarmWithReason(a, skydiveReasonDisarmed)
}

// SkydiveMicFailed is called by the rail when the microphone was refused,
// timed out, or its track ended unexpectedly.
func (a *App) SkydiveMicFailed() (map[string]any, error) {
	return skydiveDisarmWithReason(a, skydiveReasonMicFailed)
}

// SkydiveStatus is the switch the rail reads. Pressed means the loop is running.
func (a *App) SkydiveStatus() map[string]any {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveStatusLocked()
}

// SkydivePause temporarily ignores partial/diff decisions while keeping the
// session armed and the microphone listening. Decisions during the pause are
// dropped, not queued: the in-flight actor is cancelled, pendingWake, the
// partial buffer, and the fresh-voice state are cleared.
func (a *App) SkydivePause(seconds int) (map[string]any, error) {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed {
		skydiveRT.mu.Unlock()
		return skydiveStatusSnapshot(), errors.New("skydive is off")
	}
	if seconds <= 0 {
		seconds = 30
	}
	if seconds > 3600 {
		seconds = 3600
	}
	skydiveRT.pausedUntil = skydiveNowFn().Add(time.Duration(seconds) * time.Second)
	skydiveCancelForControlLocked()
	skydiveRT.pendingWake = false
	skydiveRT.utterance = ""
	skydiveRT.utteranceAt = time.Time{}
	skydiveResetPartialsLocked()
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	log.Printf("[skydive] paused seconds=%d", seconds)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "pause", Reason: "paused"})
	skydiveEmitStatusPayload(st, app)
	return st, nil
}

// SkydiveResume ends a soft pause. Events dropped during the pause are not
// replayed: the next voice or screen change starts a fresh decision.
func (a *App) SkydiveResume() (map[string]any, error) {
	skydiveRT.mu.Lock()
	skydiveRT.pausedUntil = time.Time{}
	st := skydiveBumpStatusLocked()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	log.Printf("[skydive] resumed")
	skydiveDiagRecord(skydiveDiagEntry{Phase: "pause", Reason: "resumed"})
	skydiveEmitStatusPayload(st, app)
	return st, nil
}

func skydiveForgetSessionIfClean() {
	sess := cuSessionForOwner(skydiveOwner)
	if sess == nil {
		return
	}
	if paused, stopped := sess.ControlState(); paused || stopped {
		return
	}
	resetComputerUseSessionForOwner(skydiveOwner)
}

func skydiveForegroundBlocked() bool {
	return computeruse.TitleBlocked(strings.TrimSpace(cuForegroundTitle()))
}

func skydiveForegroundTitle() string {
	return strings.TrimSpace(cuForegroundTitle())
}

// skydiveObserveRefused recognises an observe that could not read the live
// foreground, including a blocked security window.
func skydiveObserveRefused(msg string) bool {
	if strings.Contains(msg, "not in the foreground") || strings.Contains(msg, "could not bring") {
		return true
	}
	if strings.Contains(msg, "skydive: security window") || strings.Contains(msg, "security window") {
		return true
	}
	if strings.Contains(msg, "skydive: observe timed out") || strings.Contains(msg, "skydive: observe busy") {
		return true
	}
	return false
}

// skydiveObserveRefusalReason maps a refused observe message to the structured
// Skydive status reason so timeout/busy refusals surface in status and
// diagnostics instead of failing silently.
func skydiveObserveRefusalReason(msg string) string {
	switch {
	case strings.Contains(msg, "security window"):
		return skydiveReasonSecurityWindow
	case strings.Contains(msg, "observe timed out"):
		return skydiveReasonObserveTimeout
	case strings.Contains(msg, "observe busy"):
		return skydiveReasonObserveBusy
	default:
		return ""
	}
}

// skydiveClearTransientObserveReason clears a prior observe_timeout or
// observe_busy status once a subsequent observe succeeds, without disturbing
// unrelated reasons such as backoff or partial_budget.
func skydiveClearTransientObserveReason() {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed || (skydiveRT.reason != skydiveReasonObserveTimeout && skydiveRT.reason != skydiveReasonObserveBusy) {
		skydiveRT.mu.Unlock()
		return
	}
	skydiveRT.reason = ""
	app := skydiveRT.app
	st := skydiveBumpStatusLocked()
	skydiveRT.mu.Unlock()
	skydiveEmitStatusPayload(st, app)
}

func skydiveLoop(ctx context.Context, epoch uint64, done chan struct{}) {
	if done != nil {
		defer close(done)
	}
	tick := skydiveDiffTick
	if tick <= 0 {
		tick = 120 * time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var prev skydiveFrame
	lastWake := skydiveNowFn()
	var lastCaptureAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !skydiveRuntimeEpochValid(epoch) {
				return
			}
			if skydiveWatchLease() {
				return
			}
			if skydiveYieldToAcceptance() {
				continue
			}
			if skydivePaused() {
				prev = skydiveFrame{}
				lastCaptureAt = time.Time{}
				continue
			}
			if ep, ok := skydiveClaimPendingWake(epoch); ok {
				go skydiveWakeLoop(skydiveCurrentApp(), ep)
			}
			if skydiveForegroundBlocked() {
				prev = skydiveFrame{}
				continue
			}
			// Backoff is a skip-tick decision on the Skydive clock, not a
			// rebuilt ticker or a sleep: tests drive skydiveNowFn.
			now := skydiveNowFn()
			voiceFresh := skydiveVoiceFresh()
			gap := skydiveLoopCaptureGap(tick, skydiveNoopStreak(), voiceFresh)
			if !lastCaptureAt.IsZero() && now.Sub(lastCaptureAt) < gap {
				continue
			}
			lastCaptureAt = now
			frame, err := skydiveReadForeground()
			if err != nil || len(frame.pixels) == 0 {
				continue
			}
			// The capture can take long enough for a disarm (or a re-arm with a
			// newer epoch) to land while it is in flight. A superseded loop must
			// not record a diff or spawn a wake into the session that followed.
			if !skydiveRuntimeEpochValid(epoch) {
				return
			}
			streak := skydiveNoopStreak()
			if wake, _, _ := skydiveRecordLoopFrameDiff(prev, frame, now.Sub(lastWake), skydiveActingNow(), streak >= skydiveNoopRaiseAt); wake {
				if skydiveVoiceFresh() && !skydiveBackoffBlocked() {
					lastWake = now
					if skydiveOnDiffWake != nil {
						skydiveOnDiffWake()
					} else {
						go skydiveRunWake(skydiveCurrentApp())
					}
				}
			}
			prev = frame
		}
	}
}

// skydiveRecordLoopFrameDiff compares the previous frame with the freshly
// captured frame, stores the comparison's changed rect/ratio on the frame
// (B1), remembers the frame in the bounded ring (which B3 reuses as its recent
// frame source) and, when the threshold is crossed, records the diff in the
// runtime and diagnostic ring (C3).
func skydiveRecordLoopFrameDiff(prev, frame skydiveFrame, since time.Duration, acting, raised bool) (bool, float64, skydiveRect) {
	wake, ratio, rect := skydiveDiffFrames(prev, frame, since, acting, raised)
	frame.changed = rect
	frame.changedRatio = ratio
	skydiveRememberFrame(frame)
	if wake {
		skydiveRememberDiff(ratio, rect)
		skydiveDiagRecord(skydiveDiagEntry{Phase: "diff", DiffRatio: ratio, ChangedRect: skydiveRectString(rect)})
	}
	return wake, ratio, rect
}

// skydiveLoopCaptureGap is the capture interval for this tick: the base tick,
// slower without fresh speech, slower again after no-op decisions.
func skydiveLoopCaptureGap(tick time.Duration, streak int, voiceFresh bool) time.Duration {
	gap := tick
	if !voiceFresh && skydiveNoVoiceCaptureGap > gap {
		gap = skydiveNoVoiceCaptureGap
	}
	if streak >= skydiveNoopRaiseAt && skydiveNoopBackoffGap > gap {
		gap = skydiveNoopBackoffGap
	}
	if streak >= skydiveNoopArchiveAt && skydiveArchiveCaptureGap > gap {
		gap = skydiveArchiveCaptureGap
	}
	return gap
}

func skydiveNoopStreak() int {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.noopStreak
}

func skydiveRecordNoop() {
	skydiveRT.mu.Lock()
	skydiveRT.noopStreak++
	skydiveRT.mu.Unlock()
}

func skydiveResetNoop() {
	skydiveRT.mu.Lock()
	skydiveRT.noopStreak = 0
	skydiveRT.mu.Unlock()
}

func skydiveRememberDiff(ratio float64, rect skydiveRect) {
	skydiveRT.mu.Lock()
	skydiveRT.lastDiffRatio = ratio
	skydiveRT.lastChangedRect = rect
	skydiveRT.handoffObserve = nil
	skydiveRT.cachedObserve = nil
	skydiveRT.mu.Unlock()
}

// skydiveClaimPendingWake consumes one pending wake atomically when it can
// run now: armed for epoch, no partial or wake worker active, voice still
// fresh, not backed off, and the screen free. It marks the wake worker as
// running under the same lock so two diff ticks cannot spawn workers for the
// same pending request.
func skydiveClaimPendingWake(epoch uint64) (uint64, bool) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if !skydiveRT.armed || skydiveRT.epoch != epoch {
		return 0, false
	}
	if !skydiveRT.pendingWake || skydiveRT.wakeRunning {
		return 0, false
	}
	if skydiveRT.partialHas || skydiveRT.partialWorker || skydiveRT.voiceRunning {
		return 0, false
	}
	now := skydiveNowFn()
	if skydivePausedLocked(now) {
		return 0, false
	}
	if skydiveBackoffBlockedLocked(now) || skydiveScreenBusy() {
		return 0, false
	}
	if !skydiveUtteranceFreshLocked(now) {
		skydiveRT.pendingWake = false
		return 0, false
	}
	skydiveRT.pendingWake = false
	skydiveRT.wakeRunning = true
	skydiveRT.wakeEpoch = epoch
	skydiveRT.wakeCancelSeq = skydiveRT.cancelSeq
	return epoch, true
}

// skydiveBeginWake marks the screen as a chat computer-use turn before the
// wake observes. The returned function is endChat. A bot that already holds
// the screen fails the begin, and the wake skips the beat.
func skydiveBeginWake() (func(), string) {
	return desktopScreenInputGate.beginChat()
}

// skydiveYieldToAcceptance reports that an acceptance drive started. The
// wake calls this after the model returns and, when it is true, ends the
// chat hold without clicking.
func skydiveYieldToAcceptance() bool {
	return acceptanceDriving.Load()
}

// skydiveLastFrameAt returns the completion time of the newest captured
// foreground frame.
func skydiveLastFrameAt() time.Time {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.lastFrameAt
}

// skydiveWaitFreshFrame waits until a frame finished after actionAt, or
// returns false after skydiveFreshFrameWait.
func skydiveWaitFreshFrame(actionAt time.Time) bool {
	if actionAt.IsZero() {
		actionAt = skydiveNowFn()
	}
	deadline := actionAt.Add(skydiveFreshFrameWait)
	for {
		if skydiveLastFrameAt().After(actionAt) {
			return true
		}
		now := skydiveNowFn()
		if !now.Before(deadline) {
			return false
		}
		wait := skydiveFreshFramePoll
		if rem := deadline.Sub(now); rem < wait {
			wait = rem
		}
		if wait > 0 {
			skydiveSleepFn(wait)
		}
	}
}

// skydiveRefreshTarget is the window a Skydive refresh crops. It is the live
// foreground, and the caller must not raise the previous app. Ordinary
// computer use keeps the operated window and may raise it. freshOK is false
// when no frame newer than the action arrived within the wait or the
// foreground is a security window.
func skydiveRefreshTarget(operated string) (string, bool, bool) {
	if !skydiveBound() {
		return operated, false, true
	}
	skydiveRT.mu.Lock()
	actionAt := skydiveRT.actionAt
	skydiveRT.mu.Unlock()
	live := skydiveForegroundTitle()
	if computeruse.TitleBlocked(live) {
		return live, true, false
	}
	if !skydiveWaitFreshFrame(actionAt) {
		return skydiveForegroundTitle(), true, false
	}
	live = skydiveForegroundTitle()
	if computeruse.TitleBlocked(live) {
		return live, true, false
	}
	return live, true, true
}

// skydiveMarkActionTime records when this Skydive action started so the
// post-action refresh waits for a frame captured after it.
func skydiveMarkActionTime() {
	skydiveRT.mu.Lock()
	skydiveRT.actionAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
}

type skydiveSnap struct {
	session        *computeruse.Session
	activated      bool
	activatedAt    time.Time
	activatedOwner string
	frameEpoch     uint64
	focusTitle     string
	raisedNote     string
	haloID         uint64
	settle         computerUseSettleShot
	trace          computerUseExperienceTrace
	pending        string
	lastImg        string
}

func skydiveTakeSnap() skydiveSnap {
	var s skydiveSnap
	globalComputerUse.mu.Lock()
	s.session = globalComputerUse.session
	s.activated = globalComputerUse.activated
	s.activatedAt = globalComputerUse.activatedAt
	s.activatedOwner = globalComputerUse.activatedOwner
	s.frameEpoch = globalComputerUse.frameEpoch
	s.pending = globalComputerUse.pendingModelImage
	s.lastImg = globalComputerUse.lastModelImage
	globalComputerUse.mu.Unlock()
	s.focusTitle = computerUseExplicitFocusTitle
	s.raisedNote = computerUseRaisedNote
	computerUseHaloMu.Lock()
	s.haloID = computerUseHaloID
	computerUseHaloMu.Unlock()
	computerUseSettleMu.Lock()
	s.settle = computerUseSettle
	computerUseSettleMu.Unlock()
	computerUseTraceMu.Lock()
	s.trace = computerUseTrace
	computerUseTraceMu.Unlock()
	return s
}

func skydiveRestoreSnap(s skydiveSnap) {
	tray := false
	globalComputerUse.mu.Lock()
	if globalComputerUse.activatedOwner == skydiveOwner {
		if globalComputerUse.activated && !s.activated {
			tray = true
		}
		globalComputerUse.activated = s.activated
		globalComputerUse.activatedAt = s.activatedAt
		globalComputerUse.activatedOwner = s.activatedOwner
		globalComputerUse.frameEpoch = s.frameEpoch
	}
	globalComputerUse.session = s.session
	wrote := skydiveWrote.ok &&
		globalComputerUse.pendingModelImage == skydiveWrote.pending &&
		globalComputerUse.lastModelImage == skydiveWrote.last
	untagged := !skydiveWrote.ok &&
		(globalComputerUse.pendingModelImage != s.pending || globalComputerUse.lastModelImage != s.lastImg)
	if wrote || untagged {
		globalComputerUse.pendingModelImage = s.pending
		globalComputerUse.lastModelImage = s.lastImg
	}
	skydiveWrote.ok = false
	globalComputerUse.mu.Unlock()
	computerUseExplicitFocusTitle = s.focusTitle
	computerUseRaisedNote = s.raisedNote
	computerUseHaloMu.Lock()
	haloChanged := computerUseHaloID != s.haloID
	computerUseHaloID = s.haloID
	computerUseHaloMu.Unlock()
	if haloChanged {
		hideComputerUseWindowHaloPlatform()
	}
	computerUseSettleMu.Lock()
	computerUseSettle = s.settle
	computerUseSettleMu.Unlock()
	computerUseTraceMu.Lock()
	computerUseTrace = s.trace
	computerUseTraceMu.Unlock()
	if tray {
		notifyComputerUseTrayIf(true)
	}
}

// skydiveRunTool runs one computer-use handler as the Skydive owner.
// It waits for an in-flight inject first, and it does not hold
// globalComputerUse.mu while it waits. The session pointer, sticky mark,
// focus title, raise note, halo, settle shot, trace, and model image are
// put back when the handler returns.
func skydiveRunTool(fn func()) {
	_ = skydiveRunToolEpoch(0, fn)
}

// skydiveBeginToolEpoch atomically verifies the arm epoch and marks one tool
// in flight, so a disarm either sees the tool or refuses the stale epoch.
func skydiveBeginToolEpoch(epoch uint64) bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if epoch != 0 && (!skydiveRT.armed || skydiveRT.epoch != epoch) {
		return false
	}
	skydiveRT.inFlightTools++
	return true
}

func skydiveRunToolEpoch(epoch uint64, fn func()) bool {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if !skydiveBeginToolEpoch(epoch) {
		return false
	}
	skydiveRunToolWithEntered(fn)
	return true
}

func skydiveRunToolWithEntered(fn func()) {
	defer skydiveLeaveTool()
	globalComputerUse.mu.Lock()
	skydiveWrote.ok = false
	globalComputerUse.mu.Unlock()
	snap := skydiveTakeSnap()
	skydiveQuiet.Store(true)
	defer func() {
		skydiveRestoreSnap(snap)
		skydiveQuiet.Store(false)
	}()
	callWithComputerUseOwner(skydiveOwner, fn)
}

func computerUseSessionKeepLocked(owner, keep string) bool {
	if owner == keep || computerUseOwnerClaimOnlyLocked(owner) {
		return true
	}
	sess := globalComputerUse.sessions[owner]
	if sess == nil {
		return false
	}
	paused, stopped := sess.ControlState()
	return paused || stopped
}

// skydiveIdleForTest reports whether no wake/partial/voice worker or tool is
// in flight. Tests wait for this before restoring hooks.
func skydiveIdleForTest() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return !skydiveRT.wakeRunning && !skydiveRT.partialWorker && !skydiveRT.voiceRunning && skydiveRT.inFlightTools == 0
}

// skydivePruneLoopDonesLocked drops finished loop channels so a long-lived
// process does not keep every historical arm's channel forever.
func skydivePruneLoopDonesLocked() {
	kept := skydiveRT.loopDones[:0]
	for _, done := range skydiveRT.loopDones {
		select {
		case <-done:
		default:
			kept = append(kept, done)
		}
	}
	skydiveRT.loopDones = kept
}

// skydiveLoopDones returns every loop that has been started and not yet
// observed finished. A re-arm supersedes the latest slot but the older loop
// still runs until its context is cancelled and its deferred close lands, so
// tests must wait for all of them before mutating package hooks.
func skydiveLoopDones() []<-chan struct{} {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	out := make([]<-chan struct{}, len(skydiveRT.loopDones))
	for i, done := range skydiveRT.loopDones {
		out[i] = done
	}
	return out
}
