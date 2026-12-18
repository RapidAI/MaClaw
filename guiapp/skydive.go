package guiapp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

const skydiveOwner = "skydive"

// skydiveFreshFrameWait is how long a Skydive refresh waits for a frame
// newer than the click before it captures. It is not added to the shared
// post-action settle used by ordinary computer use.
var skydiveFreshFrameWait = 400 * time.Millisecond

// skydiveFreshFrameWaitFn is the wait itself. Tests replace it so a refresh
// decision does not sleep.
var skydiveFreshFrameWaitFn = func() {
	if skydiveFreshFrameWait > 0 {
		time.Sleep(skydiveFreshFrameWait)
	}
}

// skydiveProbeForeground tries one foreground crop before arming. A failure
// leaves the switch off. Tests replace it; production captures the crop.
var skydiveProbeForeground = func() error {
	_, err := captureComputerUseScreen(0, "", true)
	return err
}

// skydiveLeasePathFn is the lease file ReadLease checks. Arm does not create
// that file and does not take the process lease.
var skydiveLeasePathFn = computerUseLeasePath

// skydiveObservedByG records which goroutine has observed in this wake.
// A screen wake and a partial can run together. One must not borrow the
// other's observe, and a pixel click on a goroutine that has not observed
// must not run MapVisionClick.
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

type skydiveRuntime struct {
	mu             sync.Mutex
	armed          bool
	epoch          uint64
	observeGen     uint64
	sessionKey     string
	utterance      string
	app            *App
	cancel         context.CancelFunc
	ctx            context.Context
	frames         []skydiveFrame
	lastAction     string
	inFlightTools  int
	pendingRelease bool
	pendingForget  bool
	pendingEpoch   uint64
}

var skydiveRT skydiveRuntime

func skydiveRuntimeSnapshot() (armed bool, epoch uint64) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed, skydiveRT.epoch
}

func skydiveRuntimeEpochValid(epoch uint64) bool {
	armed, current := skydiveRuntimeSnapshot()
	return armed && epoch != 0 && current == epoch
}

func skydiveModelContext() context.Context {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if !skydiveRT.armed || skydiveRT.ctx == nil {
		return nil
	}
	return skydiveRT.ctx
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
	skydiveDisarmFromControl()
	return true
}

// SkydiveArm turns the live loop on. It does not take the process lease,
// does not bind the global computer-use owner, and does not create a session
// in order to skip a pause or a stop.
func (a *App) SkydiveArm(sessionKey string, voiceListening bool) error {
	if voiceListening {
		return errors.New("麦克风正被助手占用")
	}
	if !computerUseToolsEnabled() {
		return errors.New("Computer Use 已关闭，先在设置里打开")
	}
	if paused, stopped := skydiveControlLatch(); paused {
		return errors.New("Computer Use 已暂停，先恢复后再开 Skydive")
	} else if stopped {
		return errors.New("Computer Use 已停止，先重置后再开 Skydive")
	}
	if skydiveForeignLease() || skydiveLeaseLost() {
		return errors.New("另一台程序正在操作这台电脑")
	}
	if skydiveProbeForeground != nil {
		if err := skydiveProbeForeground(); err != nil {
			return errors.New("读不到前台窗口")
		}
	}
	skydiveRT.mu.Lock()
	if skydiveRT.armed {
		skydiveRT.sessionKey = strings.TrimSpace(sessionKey)
		skydiveRT.mu.Unlock()
		return nil
	}
	skydiveRT.mu.Unlock()
	skydiveResetPartials()
	skydiveClearAllWakeObserved()
	skydiveRT.mu.Lock()
	if skydiveRT.armed {
		skydiveRT.sessionKey = strings.TrimSpace(sessionKey)
		skydiveRT.mu.Unlock()
		return nil
	}
	if sess := cuSessionForOwner(skydiveOwner); sess != nil {
		sess.ResetSteps()
		sess.ClearInputDenied()
		sess.ClearWindowHung()
	}
	ctx, cancel := context.WithCancel(context.Background())
	skydiveRT.epoch++
	skydiveRT.armed = true
	skydiveRT.sessionKey = strings.TrimSpace(sessionKey)
	skydiveRT.utterance = ""
	skydiveRT.lastAction = ""
	skydiveRT.app = a
	skydiveRT.cancel = cancel
	skydiveRT.ctx = ctx
	skydiveRT.pendingRelease = false
	skydiveRT.pendingForget = false
	skydiveRT.pendingEpoch = 0
	skydiveRT.mu.Unlock()
	go skydiveLoop(ctx)
	return nil
}

// SkydiveDisarm stops the loop. A paused or stopped Skydive session stays,
// so the operator latch is still there on the next arm. This does not cancel
// the assistant, does not release the process lease, and does not call
// acceptanceStopCancel.
func (a *App) SkydiveDisarm() error {
	skydiveDisarmFromControl()
	skydiveRT.mu.Lock()
	if skydiveRT.inFlightTools > 0 && !skydiveRT.armed && skydiveRT.pendingRelease {
		skydiveRT.pendingForget = true
		skydiveRT.mu.Unlock()
		return nil
	}
	skydiveRT.mu.Unlock()
	skydiveForgetSessionIfClean()
	return nil
}

// SkydiveStatus is the switch the rail reads. Pressed means the loop is running.
func (a *App) SkydiveStatus() map[string]any {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	phase := "off"
	if skydiveRT.armed {
		phase = "on"
		if skydiveActingNow() {
			phase = "acting"
		}
	}
	return map[string]any{
		"armed":       skydiveRT.armed,
		"phase":       phase,
		"session_key": skydiveRT.sessionKey,
	}
}

func skydiveDisarmFromControl() {
	skydiveRT.mu.Lock()
	skydiveRT.armed = false
	skydiveRT.epoch++
	cancel := skydiveRT.cancel
	skydiveRT.cancel = nil
	skydiveRT.ctx = nil
	skydiveRT.frames = nil
	skydiveRT.lastAction = ""
	skydiveRT.utterance = ""
	inFlight := skydiveRT.inFlightTools
	skydiveRT.pendingForget = false
	if inFlight > 0 {
		skydiveRT.pendingRelease = true
		skydiveRT.pendingEpoch = skydiveRT.epoch
	} else {
		skydiveRT.pendingRelease = false
	}
	skydiveRT.mu.Unlock()
	skydiveResetPartials()
	skydiveClearLanding()
	skydiveClearAllWakeObserved()
	if skydiveHideCircle != nil {
		skydiveHideCircle()
	}
	if cancel != nil {
		cancel()
	}
	if inFlight == 0 {
		releaseComputerUseSessionForOwner(skydiveOwner)
	}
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

func skydiveLoop(ctx context.Context) {
	tick := skydiveDiffTick
	if tick <= 0 {
		tick = 120 * time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var prev []byte
	lastWake := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if !skydiveArmed() {
				return
			}
			if skydiveWatchLease() {
				return
			}
			if skydiveYieldToAcceptance() {
				continue
			}
			frame, err := skydiveReadForeground()
			if err != nil || len(frame.pixels) == 0 {
				continue
			}
			skydiveRememberFrame(frame)
			if skydiveDiffWakes(prev, frame.pixels, now.Sub(lastWake), skydiveActingNow()) {
				lastWake = now
				if skydiveOnDiffWake != nil {
					skydiveOnDiffWake()
				} else {
					skydiveRunWake(skydiveCurrentApp())
				}
			}
			prev = append(prev[:0], frame.pixels...)
		}
	}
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

func skydiveWaitFreshFrame() {
	if skydiveFreshFrameWaitFn != nil {
		skydiveFreshFrameWaitFn()
	}
}

// skydiveRefreshTarget is the window a Skydive refresh crops. It is the live
// foreground, and the caller must not raise the previous app. Ordinary
// computer use keeps the operated window and may raise it.
func skydiveRefreshTarget(operated string) (string, bool) {
	if !skydiveBound() {
		return operated, false
	}
	skydiveWaitFreshFrame()
	return strings.TrimSpace(cuForegroundTitle()), true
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

// skydiveBeginBeatTool atomically verifies the beat's arm epoch and observe
// generation, then marks one tool in flight. A stop or a newer observation
// that lands while the caller waits for the inject lock refuses the tool.
func skydiveBeginBeatTool(beat *skydiveBeat) bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if beat != nil && beat.bound() {
		if !skydiveRT.armed || skydiveRT.epoch != beat.epoch {
			return false
		}
		if beat.observeGen != 0 && beat.observeGen != skydiveRT.observeGen {
			return false
		}
	}
	skydiveRT.inFlightTools++
	return true
}

// skydiveRunToolEpoch waits for the inject lock and then verifies that the
// arm epoch captured before the wait is still current.
func skydiveRunToolEpoch(epoch uint64, fn func()) bool {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if !skydiveBeginToolEpoch(epoch) {
		return false
	}
	skydiveRunToolWithEntered(fn)
	return true
}

// skydiveRunToolBeat revalidates a beat after the inject lock is held. The
// check before lock acquisition is only an early out; a stop that lands while
// this goroutine waits must still block the tool call.
func skydiveRunToolBeat(beat *skydiveBeat, fn func()) bool {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if !skydiveBeginBeatTool(beat) {
		return false
	}
	skydiveRunToolWithEntered(fn)
	return true
}

func skydiveRunToolBody(fn func()) {
	skydiveEnterTool()
	skydiveRunToolWithEntered(fn)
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
