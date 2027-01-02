package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

func withSkydiveArmHooks(t *testing.T) string {
	t.Helper()
	prevProbe := skydiveProbeForeground
	prevAccessibility := skydiveAccessibilityTrusted
	prevLease := skydiveLeasePathFn
	prevCapture := skydiveCaptureFrame
	prevWake := skydiveOnDiffWake
	prevTick := skydiveDiffTick
	prevIdleGap := skydiveIdleGap
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	prevPlace := skydivePlaceCircle
	prevObserve := skydiveObserveForWake
	prevObserveRect := skydiveObserveForWakeRect
	prevAsk := skydiveAskModel
	prevAskWithRef := skydiveAskModelWithReference
	prevAskBatch := skydiveAskModelBatch
	prevAskZoom := skydiveAskModelZoom
	prevAskText := skydiveAskTextModel
	prevCheck := skydiveAskCheck
	prevDispatch := skydiveToolDispatch
	prevPreflight := skydivePreflightFn
	prevNow := skydiveNowFn
	prevSleep := skydiveSleepFn
	prevRetrySleep := skydiveRetrySleepFn
	prevWindowState := skydiveWindowStateFn
	prevVoice := skydiveRunVoiceBeat
	prevLLMConfig := skydiveLLMConfig
	prevPrewarm := skydivePrewarmASR
	prevTranscribeWAV := skydiveTranscribeWAVFn
	prevSendMessage := skydiveSendAssistantMessage
	dir := t.TempDir()
	path := filepath.Join(dir, "lease.json")
	now := time.Now()
	skydiveNowFn = func() time.Time { return now }
	skydiveSleepFn = func(d time.Duration) {
		if d > 0 {
			now = now.Add(d)
		}
	}
	skydivePreflightFn = func(*App) error { return nil }
	skydiveProbeForeground = func() error { return nil }
	// The live darwin probe spawns python3 and reads real TCC state; every
	// arm test assumes the arm succeeds, so the gate is stubbed open here.
	// TestSkydiveArmGatesOnAccessibilityTrust flips it explicitly.
	skydiveAccessibilityTrusted = func() bool { return true }
	skydiveLeasePathFn = func() string { return path }
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		return skydiveFrame{}, errors.New("test")
	}
	skydiveOnDiffWake = nil
	// Tests that exercise the sentence-final voice decision point this seam at
	// skydiveRunVoiceBeatImpl themselves; the rest keep the pre-A1 behaviour.
	skydiveRunVoiceBeat = nil
	skydivePrewarmASR = func(*App) {}
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return "", false, nil
	}
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveWaitIdleForTest(t)
		skydiveForgetSessionIfClean()
		skydiveProbeForeground = prevProbe
		skydiveAccessibilityTrusted = prevAccessibility
		skydiveLeasePathFn = prevLease
		skydiveCaptureFrame = prevCapture
		skydiveOnDiffWake = prevWake
		skydiveDiffTick = prevTick
		skydiveIdleGap = prevIdleGap
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydivePlaceCircle = prevPlace
		skydiveObserveForWake = prevObserve
		skydiveObserveForWakeRect = prevObserveRect
		skydiveAskModel = prevAsk
		skydiveAskModelWithReference = prevAskWithRef
		skydiveAskModelBatch = prevAskBatch
		skydiveAskModelZoom = prevAskZoom
		skydiveAskTextModel = prevAskText
		skydiveAskCheck = prevCheck
		skydiveToolDispatch = prevDispatch
		skydivePreflightFn = prevPreflight
		skydiveNowFn = prevNow
		skydiveSleepFn = prevSleep
		skydiveRetrySleepFn = prevRetrySleep
		skydiveWindowStateFn = prevWindowState
		skydiveRunVoiceBeat = prevVoice
		skydiveLLMConfig = prevLLMConfig
		skydivePrewarmASR = prevPrewarm
		skydiveTranscribeWAVFn = prevTranscribeWAV
		skydiveSendAssistantMessage = prevSendMessage
		skydiveResetActingForTest()
		skydiveRT.mu.Lock()
		skydiveRT.app = nil
		skydiveRT.lastAction = ""
		skydiveRT.goal = ""
		skydiveRT.taskActive = false
		skydiveRT.actionCount = 0
		skydiveRT.lastModelImageAt = time.Time{}
		skydiveRT.lastModelImageHash = ""
		skydiveRT.lastLocalScrollDX = 0
		skydiveRT.lastLocalScrollDY = 0
		skydiveRT.lastLocalScrollAt = time.Time{}
		skydiveRT.reason = ""
		skydiveRT.pendingWake = false
		skydiveRT.voiceRunning = false
		skydiveRT.voiceWorkerEpoch = 0
		skydiveRT.voicePartialGen = 0
		skydiveRT.modelFailures = 0
		skydiveRT.backoffUntil = time.Time{}
		skydiveRT.noVoiceActions = 0
		skydiveRT.roundRequestID = ""
		skydiveRT.imageDropReason = ""
		skydiveRT.noopStreak = 0
		skydiveRT.lastChangedRect = skydiveRect{}
		skydiveRT.lastDiffRatio = 0
		skydiveRT.lastFrameAt = time.Time{}
		skydiveRT.actionAt = time.Time{}
		skydiveRT.loopDones = nil
		skydiveRT.recentBeats = nil
		skydiveRT.recentSigs = nil
		skydiveRT.failedSigs = map[string]int{}
		skydiveRT.escalated = false
		skydiveRT.pausedUntil = time.Time{}
		skydiveRT.diagRing = nil
		skydiveRT.userSpeaking = false
		skydiveRT.speakingSince = time.Time{}
		skydiveRT.lastFinalSeq = 0
		skydiveRT.lastModelErrAt = time.Time{}
		skydiveClearWatchItemsLocked()
		skydiveResetDualSpeedLocked()
		skydiveRT.mu.Unlock()
		skydiveResetPartials()
		skydiveQuiet.Store(false)
		skydiveClearAllWakeObserved()
		skydiveClearLanding()
		resetSkydiveInjectForTest()
		resetScreenInputGateForTest()
	})
	return path
}

// skydiveWaitIdleForTest waits until the loop and any wake/partial worker
// have stopped before hooks are restored, so -race never sees a test mutating
// a hook while a worker still reads it.
func skydiveWaitIdleForTest(t *testing.T) {
	t.Helper()
	if dones := skydiveLoopDones(); len(dones) > 0 {
		deadline := time.After(2 * time.Second)
		for _, done := range dones {
			select {
			case <-done:
			case <-deadline:
				t.Errorf("skydive loop did not stop")
				return
			}
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if skydiveIdleForTest() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("skydive workers did not become idle")
}

// skydiveStopForCleanup disarms and quiesces every Skydive goroutine before a
// test cleanup restores a package hook those goroutines may read.
func skydiveStopForCleanup(t *testing.T) {
	t.Helper()
	skydiveDisarmFromControl()
	skydiveWaitIdleForTest(t)
}

func skydiveWaitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatal(msg)
	}
}

func resetSkydiveInjectForTest() {
	skydiveInject.mu.Lock()
	skydiveInject.depth = 0
	skydiveInject.holder = 0
	skydiveInject.wait.Broadcast()
	skydiveInject.mu.Unlock()
}

func resetScreenInputGateForTest() {
	desktopScreenInputGate.mu.Lock()
	desktopScreenInputGate.occupant = ""
	desktopScreenInputGate.chatDepth = 0
	desktopScreenInputGate.mu.Unlock()
}

func putComputerUseSessionForTest(owner string, sess *computeruse.Session) {
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	if globalComputerUse.sessions == nil {
		globalComputerUse.sessions = map[string]*computeruse.Session{}
	}
	globalComputerUse.sessions[owner] = sess
}

type skydiveCountingSim struct {
	clicks int
	types  int
	keys   int
}

func (s *skydiveCountingSim) Click(int, int) error {
	s.clicks++
	return nil
}
func (s *skydiveCountingSim) RightClick(int, int) error         { s.clicks++; return nil }
func (s *skydiveCountingSim) DoubleClick(int, int) error        { s.clicks++; return nil }
func (s *skydiveCountingSim) Type(string) error                 { s.types++; return nil }
func (s *skydiveCountingSim) KeyCombo(...string) error          { s.keys++; return nil }
func (s *skydiveCountingSim) Scroll(int, int, int, int) error   { return nil }
func (s *skydiveCountingSim) DragDrop(int, int, int, int) error { return nil }
func (s *skydiveCountingSim) Move(int, int) error               { return nil }
func (s *skydiveCountingSim) DragPath([][2]int) error           { return nil }

var _ guiautomation.InputSimulator = (*skydiveCountingSim)(nil)

func TestSkydiveArmDoesNotCreateTheLeaseOrBindTheOwner(t *testing.T) {
	path := withSkydiveArmHooks(t)
	beforeOwner := computerUseOwnerKey()
	app := &App{}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("lease file created: %v", err)
	}
	if computerUseOwnerKey() != beforeOwner {
		t.Fatalf("owner changed %q -> %q", beforeOwner, computerUseOwnerKey())
	}
	if !skydiveArmed() {
		t.Fatal("not armed")
	}
	stops := 0
	prevStop := acceptanceStopCancel
	acceptanceStopCancel = func(*App) { stops++ }
	t.Cleanup(func() { acceptanceStopCancel = prevStop })
	held, err := computeruse.AcquireLease(path, computerUseLeaseProvider)
	if err != nil {
		t.Fatal(err)
	}
	computerUseLeaseMu.Lock()
	prevLease := computerUseLease
	computerUseLease = held
	computerUseLeaseMu.Unlock()
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseLeaseMu.Lock()
		if computerUseLease == held {
			computerUseLease = prevLease
		}
		computerUseLeaseMu.Unlock()
		held.Release()
	})
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	computerUseLeaseMu.Lock()
	still := computerUseLease
	computerUseLeaseMu.Unlock()
	if still != held {
		t.Fatal("disarm released the process lease")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lease file: %v", err)
	}
	if stops != 0 {
		t.Fatalf("acceptanceStopCancel calls=%d", stops)
	}
	if skydiveArmed() {
		t.Fatal("still armed")
	}
}

func TestSkydiveArmRefusesVoiceLeasePauseAndAMissingCrop(t *testing.T) {
	path := withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("k", true); err == nil {
		t.Fatal("voice listening armed")
	}
	skydiveProbeForeground = func() error { return errors.New("no window") }
	if _, err := app.SkydiveArm("k", false); err == nil || skydiveArmed() {
		t.Fatal("missing crop armed")
	}
	skydiveProbeForeground = func() error { return nil }
	raw := []byte(`{"provider":"other-app","pid":1,"heartbeat_at":"2026-12-18T00:00:00Z"}`)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SkydiveArm("k", false); err == nil || skydiveArmed() {
		t.Fatal("foreign lease armed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.Pause()
	putComputerUseSessionForTest("other", sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner("other") })
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SkydiveArm("k", false); err == nil {
		t.Fatal("paused session armed")
	}
	if paused, _ := sess.ControlState(); !paused {
		t.Fatal("pause was cleared")
	}
}

// macOS gates the observe capture behind the Screen Recording TCC prompt and
// captureDesktopScreenshot names it in its error; the Linux
// EnsureScreenRecordingPermission path returns the same wording, so the
// system-settings guidance must stay darwin-only. Both branches are pinned
// here through the platform seam.
func TestSkydiveArmMapsScreenRecordingProbeFailureOnDarwinOnly(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	prevGOOS := skydiveGOOS
	t.Cleanup(func() { skydiveGOOS = prevGOOS })
	skydiveProbeForeground = func() error { return errors.New("screen recording permission not granted") }

	skydiveGOOS = func() string { return "darwin" }
	if _, err := app.SkydiveArm("k", false); err == nil {
		t.Fatal("probe failure armed")
	} else if !strings.Contains(err.Error(), "屏幕录制") {
		t.Fatalf("arm error did not name the Screen Recording permission: %v", err)
	}
	if skydiveArmed() {
		t.Fatal("still armed")
	}

	skydiveGOOS = func() string { return "linux" }
	if _, err := app.SkydiveArm("k", false); err == nil {
		t.Fatal("probe failure armed")
	} else if strings.Contains(err.Error(), "屏幕录制") {
		t.Fatalf("darwin-only guidance leaked to linux: %v", err)
	}
	if skydiveArmed() {
		t.Fatal("still armed")
	}
}

// macOS drops injected events while the Accessibility TCC permission is
// missing, so the arm gate must refuse a definitively untrusted probe and
// let an inconclusive one through (the dispatch path fails loudly there).
func TestSkydiveArmGatesOnAccessibilityTrust(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	prevTrusted := skydiveAccessibilityTrusted
	t.Cleanup(func() { skydiveAccessibilityTrusted = prevTrusted })

	skydiveAccessibilityTrusted = func() bool { return false }
	if _, err := app.SkydiveArm("k", false); err == nil {
		t.Fatal("untrusted accessibility armed")
	} else if !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("arm error did not name the Accessibility permission: %v", err)
	}
	if skydiveArmed() {
		t.Fatal("still armed")
	}

	skydiveAccessibilityTrusted = func() bool { return true }
	if _, err := app.SkydiveArm("k", false); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() {
		t.Fatal("trusted arm refused")
	}
}

func TestSkydiveArmRefusesAStoppedSessionUntilReset(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.Stop()
	putComputerUseSessionForTest("other", sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner("other") })
	if _, err := app.SkydiveArm("", false); err == nil {
		t.Fatal("stopped session armed")
	}
	if _, stopped := sess.ControlState(); !stopped {
		t.Fatal("stop was cleared")
	}
	if err := app.ComputerUseReset(); err != nil {
		t.Fatal(err)
	}
	if _, stopped := sess.ControlState(); stopped {
		t.Fatal("reset left the session stopped")
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
}

func TestSkydiveDisarmKeepsAPausedSessionAndEvictionDoesToo(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	sess.Pause()
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if cuSessionForOwner(skydiveOwner) != sess {
		t.Fatal("paused skydive session was deleted")
	}
	if _, err := app.SkydiveArm("", false); err == nil {
		t.Fatal("re-arm while paused")
	}
	globalComputerUse.mu.Lock()
	if globalComputerUse.sessionUsed == nil {
		globalComputerUse.sessionUsed = map[string]time.Time{}
	}
	globalComputerUse.sessionUsed[skydiveOwner] = time.Now().Add(-3 * time.Hour)
	evictComputerUseSessionsLocked("")
	_, kept := globalComputerUse.sessions[skydiveOwner]
	globalComputerUse.mu.Unlock()
	if !kept {
		t.Fatal("idle eviction dropped a paused session")
	}
}

func TestSkydiveRearmClearsStepsWithoutResetControl(t *testing.T) {
	withSkydiveArmHooks(t)
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.NoteInputDenied()
	sess.NoteWindowHung()
	p := sess.Policy()
	for {
		if _, exhausted := p.StepsExhausted(); exhausted {
			break
		}
		if err := p.BeginStep(); err != nil {
			if _, exhausted := p.StepsExhausted(); exhausted {
				break
			}
			t.Fatal(err)
		}
	}
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	if _, err := (&App{}).SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if _, exhausted := sess.StepsExhausted(); exhausted {
		t.Fatal("steps still exhausted")
	}
	if sess.InputDenied() || sess.WindowHung() {
		t.Fatal("latch survived a clean re-arm")
	}
	if paused, stopped := sess.ControlState(); paused || stopped {
		t.Fatal("re-arm changed control state")
	}
	for _, rec := range sess.Audit() {
		if rec.Action == "reset" {
			t.Fatal("re-arm called ResetControl")
		}
	}
}

func TestSkydiveGuardRefusesOtherOwnersBeforeASessionOrLease(t *testing.T) {
	path := withSkydiveArmHooks(t)
	if _, err := (&App{}).SkydiveArm("desktop-user", false); err != nil {
		t.Fatal(err)
	}
	before := globalComputerUse.session
	msg := cuGuardDisabled("computer_click")
	if !strings.Contains(msg, "Skydive") {
		t.Fatalf("click: %q", msg)
	}
	if globalComputerUse.session != before {
		t.Fatal("guard replaced .session")
	}
	for _, tool := range []string{"computer_observe", "computer_find", "computer_focus", "computer_scroll_into_view", "computer_script"} {
		got := cuGuardDisabled(tool)
		if !strings.Contains(got, "Skydive") {
			t.Fatalf("%s: %q", tool, got)
		}
	}
	if got := cuGuardDisabled("computer_windows"); strings.Contains(got, "Skydive") {
		t.Fatalf("windows refused: %q", got)
	}
	if got := cuGuardDisabled("computer_done"); strings.Contains(got, "Skydive") {
		t.Fatalf("done refused: %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("lease file: %v", err)
	}
	var own string
	callWithComputerUseOwner(skydiveOwner, func() {
		own = skydiveGuardOtherOwner("computer_click")
	})
	if own != "" {
		t.Fatalf("skydive owner refused: %q", own)
	}
	var script string
	callWithComputerUseOwner(skydiveOwner, func() {
		script = skydiveGuardOtherOwner("computer_script")
	})
	if !strings.Contains(script, "Skydive") {
		t.Fatalf("script while armed: %q", script)
	}
	if _, err := normalizeAIAssistantSessionUserID("skydive"); err == nil {
		t.Fatal("skydive accepted as an assistant user id")
	}
}

func TestSkydiveInjectReentryKeepsTheOuterHold(t *testing.T) {
	withSkydiveArmHooks(t)
	innerLeft := make(chan struct{})
	releaseOuter := make(chan struct{})
	go func() {
		skydiveInjectEnter()
		skydiveInjectEnter()
		skydiveInjectLeave()
		close(innerLeft)
		<-releaseOuter
		skydiveInjectLeave()
	}()
	<-innerLeft
	blocked := make(chan struct{})
	go func() {
		skydiveInjectEnter()
		close(blocked)
		skydiveInjectLeave()
	}()
	select {
	case <-blocked:
		t.Fatal("inner leave released the outer hold")
	case <-time.After(80 * time.Millisecond):
	}
	close(releaseOuter)
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("outer leave did not release")
	}
}

func TestSkydiveWakeRestoresChatDepthAndYieldsToAcceptance(t *testing.T) {
	withSkydiveArmHooks(t)
	release, msg := skydiveBeginWake()
	if msg != "" || release == nil {
		t.Fatalf("begin: %q", msg)
	}
	if !desktopScreenInputGate.chatActive() {
		t.Fatal("wake did not take the screen")
	}
	nested, nestedMsg := skydiveBeginWake()
	if nestedMsg != "" {
		t.Fatal(nestedMsg)
	}
	nested()
	if !desktopScreenInputGate.chatActive() {
		t.Fatal("inner endChat cleared the outer wake")
	}
	acceptanceDriving.Store(true)
	t.Cleanup(func() { acceptanceDriving.Store(false) })
	if !skydiveYieldToAcceptance() {
		t.Fatal("acceptance drive was not visible")
	}
	release()
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat depth was not restored")
	}
}

func TestDesktopInjectRechecksChatBeforeSendInput(t *testing.T) {
	withSkydiveArmHooks(t)
	release, msg := desktopScreenInputGate.beginChat()
	if msg != "" {
		t.Fatal(msg)
	}
	defer release()
	sim := &skydiveCountingSim{}
	err := runComputerStep(sim, map[string]any{"kind": "click", "x": 3, "y": 4}, "click")
	if err == nil || !strings.Contains(err.Error(), screenOccupantChatBusy) {
		t.Fatalf("runComputerStep: %v", err)
	}
	if err := applyDesktopInput(sim, []string{"type", "hello"}); err == nil || !strings.Contains(err.Error(), screenOccupantChatBusy) {
		t.Fatalf("applyDesktopInput: %v", err)
	}
	got := skydiveBeforeGUIInject(func() string {
		_ = sim.Click(1, 1)
		return "clicked"
	})
	if got != screenOccupantChatBusy {
		t.Fatalf("gui: %q", got)
	}
	if sim.clicks != 0 || sim.types != 0 {
		t.Fatalf("injected clicks=%d types=%d", sim.clicks, sim.types)
	}
}

func TestSkydiveRunToolRestoresTheSessionPointerAndStickyMark(t *testing.T) {
	withSkydiveArmHooks(t)
	resetComputerUseSessionForTest(t)
	resetComputerUseExperienceTrace()
	other := computeruse.NewSession(computeruse.DefaultConfig())
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.session == other {
			globalComputerUse.session = nil
		}
		globalComputerUse.pendingModelImage = ""
		globalComputerUse.mu.Unlock()
		computerUseExplicitFocusTitle = ""
		computerUseRaisedNote = ""
		resetComputerUseExperienceTrace()
	})
	globalComputerUse.mu.Lock()
	globalComputerUse.session = other
	globalComputerUse.activated = false
	globalComputerUse.activatedOwner = "desktop"
	globalComputerUse.pendingModelImage = "chat-image"
	globalComputerUse.mu.Unlock()
	computerUseExplicitFocusTitle = "ChatApp"
	computerUseRaisedNote = "chat-note"
	computerUseHaloMu.Lock()
	computerUseHaloID = 4
	computerUseHaloMu.Unlock()
	t.Cleanup(func() {
		computerUseHaloMu.Lock()
		computerUseHaloID = 0
		computerUseHaloMu.Unlock()
	})
	skydiveRunTool(func() {
		markComputerUseSessionActive()
		computerUseHaloMu.Lock()
		computerUseHaloID = 9
		computerUseHaloMu.Unlock()
		globalComputerUse.mu.Lock()
		globalComputerUse.session = computeruse.NewSession(computeruse.DefaultConfig())
		globalComputerUse.pendingModelImage = "skydive-image"
		globalComputerUse.mu.Unlock()
		computerUseExplicitFocusTitle = "SkydiveApp"
		computerUseRaisedNote = "skydive-note"
		computerUseTraceObserve()
	})
	globalComputerUse.mu.Lock()
	sess := globalComputerUse.session
	active := globalComputerUse.activated
	owner := globalComputerUse.activatedOwner
	img := globalComputerUse.pendingModelImage
	globalComputerUse.mu.Unlock()
	if sess != other {
		t.Fatal("session pointer was left on the skydive session")
	}
	if active || owner == skydiveOwner {
		t.Fatalf("sticky stayed active=%v owner=%q", active, owner)
	}
	if img != "chat-image" {
		t.Fatalf("image=%q", img)
	}
	if computerUseExplicitFocusTitle != "ChatApp" || computerUseRaisedNote != "chat-note" {
		t.Fatalf("focus=%q note=%q", computerUseExplicitFocusTitle, computerUseRaisedNote)
	}
	computerUseHaloMu.Lock()
	halo := computerUseHaloID
	computerUseHaloMu.Unlock()
	if halo != 4 {
		t.Fatalf("halo=%d", halo)
	}
	_, _, observes := computerUseTraceSnapshot()
	if observes != 0 {
		t.Fatalf("observes=%d", observes)
	}
}

func TestSkydiveSameWindowDoesNotRaise(t *testing.T) {
	withSkydiveArmHooks(t)
	prevTitle := computerUseForegroundTitleFn
	prevFocus := computerUseFocusWindowFn
	raised := 0
	computerUseForegroundTitleFn = func() string { return "Cover" }
	computerUseFocusWindowFn = func(string) error {
		raised++
		return nil
	}
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prevTitle
		computerUseFocusWindowFn = prevFocus
	})
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.CommitObserve(computeruse.ScreenMeta{Width: 10, Height: 10, CropTitle: "Notes"}, nil, nil, nil, "")
	var msg string
	callWithComputerUseOwner(skydiveOwner, func() {
		msg = cuSameWindow(sess, true)
	})
	if raised != 0 {
		t.Fatalf("raised %d", raised)
	}
	if !strings.Contains(msg, "foreground window changed") {
		t.Fatalf("msg=%q", msg)
	}
	sleeps := 0
	skydiveSleepFn = func(d time.Duration) { sleeps++ }
	skydiveMarkActionTime()
	skydiveRememberFrame(skydiveFrame{pixels: []byte{1}, at: skydiveNowFn().Add(time.Millisecond)})
	var window string
	var live, fresh bool
	callWithComputerUseOwner(skydiveOwner, func() {
		window, live, fresh = skydiveRefreshTarget("Notes")
	})
	if !live || !fresh || window != "Cover" || sleeps != 0 {
		t.Fatalf("window=%q live=%v fresh=%v sleeps=%d", window, live, fresh, sleeps)
	}
}

func TestSkydiveDiffBelowThresholdCallsNoModel(t *testing.T) {
	if skydiveDiffWakes(bytesRepeat(0, 100), bytesRepeat(0, 100), time.Second, false) {
		t.Fatal("identical frames woke")
	}
	slight := bytesRepeat(0, 100)
	slight[0] = 1
	if skydiveDiffWakes(bytesRepeat(0, 100), slight, time.Second, false) {
		t.Fatal("one changed byte woke an idle watch")
	}
	if skydiveDiffWakes(bytesRepeat(0, 100), bytesRepeat(20, 100), 100*time.Millisecond, false) {
		t.Fatal("a fresh change woke before the idle gap")
	}
	if !skydiveDiffWakes(bytesRepeat(0, 100), bytesRepeat(20, 100), time.Second, false) {
		t.Fatal("a large idle change did not wake")
	}
	withSkydiveArmHooks(t)
	skydiveDiffTick = time.Millisecond
	skydiveIdleGap = time.Millisecond
	wakes := 0
	skydiveOnDiffWake = func() { wakes++ }
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		return skydiveFrame{pixels: bytesRepeat(0, 32)}, nil
	}
	if _, err := (&App{}).SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if wakes != 0 {
		t.Fatalf("model calls=%d", wakes)
	}
	if globalComputerUse.sessions != nil && globalComputerUse.sessions[skydiveOwner] != nil {
		t.Fatal("diff created a skydive session")
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestSkydiveRunToolWaitsForAnInFlightInject(t *testing.T) {
	withSkydiveArmHooks(t)
	hold := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	go func() {
		skydiveInjectEnter()
		close(started)
		<-hold
		skydiveInjectLeave()
	}()
	<-started
	finished := make(chan struct{})
	go func() {
		skydiveRunTool(func() {})
		close(finished)
	}()
	select {
	case <-finished:
		t.Fatal("skydive tool ran during an in-flight inject")
	case <-time.After(80 * time.Millisecond):
	}
	once.Do(func() { close(hold) })
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("skydive tool did not run after the inject returned")
	}
}

func TestSkydiveDisarmWhileWaitingForInjectGateDoesNotDispatch(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	go func() {
		skydiveInjectEnter()
		close(held)
		<-release
		skydiveInjectLeave()
	}()
	select {
	case <-held:
	case <-time.After(time.Second):
		t.Fatal("inject gate was not held")
	}
	armed, epoch := skydiveRuntimeSnapshot()
	if !armed || epoch == 0 {
		t.Fatalf("armed=%v epoch=%d", armed, epoch)
	}
	beat := &skydiveBeat{epoch: epoch, observeGen: skydiveMarkWakeObserved()}
	dispatched := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched++
		return "ran"
	}
	done := make(chan string, 1)
	go func() {
		done <- skydiveBeatPerform(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	}()
	time.Sleep(50 * time.Millisecond)
	if dispatched != 0 {
		t.Fatal("the beat dispatched before the inject gate opened")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case out := <-done:
		if out != "" || dispatched != 0 {
			t.Fatalf("dispatched after disarm: out=%q n=%d", out, dispatched)
		}
	case <-time.After(time.Second):
		t.Fatal("the waiting beat did not return after the inject gate opened")
	}
}

func TestSkydiveDisarmWhileModelIsThinkingDoesNotClick(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	asked := 0
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked++
		close(started)
		<-release
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 1, "y": 2}}, nil
	}
	dispatched := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched++
		return "ran"
	}
	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("wake did not ask the model")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake did not return after the model answered")
	}
	if asked != 1 || dispatched != 0 {
		t.Fatalf("asked=%d dispatched=%d", asked, dispatched)
	}
}

func TestSkydiveDisarmWhilePartialIsThinkingDoesNotClick(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		close(started)
		<-release
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}, nil
	}
	dispatched := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched++
		return "ran"
	}
	done := make(chan error, 1)
	go func() {
		done <- app.SkydiveHearPartial("点一下")
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("partial did not ask the model")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("partial did not return after the model answered")
	}
	if dispatched != 0 {
		t.Fatalf("dispatched=%d", dispatched)
	}
}

func TestSkydiveFinishUtteranceWhenDisarmedIsNoOp(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	dispatched := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched++
		return "ran"
	}
	if err := app.SkydiveFinishUtterance("请打开记事本"); err != nil {
		t.Fatal(err)
	}
	if dispatched != 0 {
		t.Fatalf("dispatched=%d", dispatched)
	}
	if skydiveArmed() {
		t.Fatal("a disarmed finish re-armed")
	}
	skydiveRT.mu.Lock()
	partialCount := skydiveRT.partialCount
	skydiveRT.mu.Unlock()
	if partialCount != 0 {
		t.Fatalf("a disarmed finish kept the sentence budget: %d", partialCount)
	}
}

func TestSkydiveCircleHiddenUntilClickPreview(t *testing.T) {
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	prevPlace := skydivePlaceCircle
	t.Cleanup(func() {
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydivePlaceCircle = prevPlace
		skydiveClearLanding()
	})
	skydiveClearLanding()
	if skydiveCircleIsPlaced() {
		t.Fatal("the circle was placed before a click preview")
	}
	placed, shown, hidden := 0, 0, 0
	skydivePlaceCircle = func(int, int) { placed++ }
	skydiveShowCircle = func() { shown++ }
	skydiveHideCircle = func() { hidden++ }
	skydivePreviewClick(10, 20)
	if !skydiveCircleIsPlaced() || placed != 1 || shown != 1 {
		t.Fatalf("placed=%v moves=%d shows=%d", skydiveCircleIsPlaced(), placed, shown)
	}
	skydiveClearLanding()
	if skydiveCircleIsPlaced() {
		t.Fatal("clear landing kept the circle placed")
	}
	if hidden != 0 {
		t.Fatalf("clear landing hid the circle %d times", hidden)
	}
}

func TestSkydiveWakeObservesThenClicksOnce(t *testing.T) {
	withSkydiveArmHooks(t)
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prevTitle
	})
	visionKnown := false
	globalComputerUse.mu.Lock()
	visionKnown = globalComputerUse.turnVisionKnown
	other := computeruse.NewSession(computeruse.DefaultConfig())
	globalComputerUse.session = other
	globalComputerUse.pendingModelImage = "chat-image"
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.session == other {
			globalComputerUse.session = nil
		}
		globalComputerUse.pendingModelImage = ""
		globalComputerUse.mu.Unlock()
	})

	t.Setenv("MACLAW_VIEWER_REDUCER", "0")
	// This test pins the JSON one-action contract; the DSL-on prompt is
	// covered by TestSkydivePromptsFollowDSLSwitch.
	t.Setenv("MACLAW_SKYDIVE_DSL", "off")
	var events []string
	var tokenPayloads []string
	app := &App{ctx: context.Background(), testEmit: func(name string, data ...interface{}) {
		events = append(events, name)
		if name == "ai-assistant-token" && len(data) > 0 {
			if raw, ok := data[0].(string); ok {
				tokenPayloads = append(tokenPayloads, raw)
			}
		}
	}}
	var sawWindow string
	clicks := 0
	skydiveObserveForWake = func(window string) (string, string, int, int) {
		sawWindow = window
		if !desktopScreenInputGate.chatActive() {
			t.Fatal("observe ran before beginChat")
		}
		skydiveRunTool(func() {
			globalComputerUse.mu.Lock()
			globalComputerUse.session = computeruse.NewSession(computeruse.DefaultConfig())
			globalComputerUse.pendingModelImage = "skydive-image"
			globalComputerUse.mu.Unlock()
		})
		return "observed Notepad", "", 0, 0
	}
	var prompt string
	skydiveAskModel = func(ctx context.Context, a *App, p, observeText, image string, visionW, visionH int) (skydiveToolCall, error) {
		prompt = p
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	skydiveToolDispatch = func(call skydiveToolCall) string {
		if call.Tool == "computer_click" {
			clicks++
		}
		return "clicked"
	}
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		skydiveToolDispatch = nil
	})

	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	for _, name := range events {
		if name == "ai-assistant-foreground-round-started" || name == "ai-assistant-response" {
			t.Fatalf("skydive must not open or close a chat round: events=%v", events)
		}
	}
	tokenAt := -1
	for i, name := range events {
		if name == "ai-assistant-token" {
			tokenAt = i
			break
		}
	}
	if tokenAt < 0 {
		t.Fatalf("token missing: %v", events)
	}
	if len(tokenPayloads) == 0 {
		t.Fatalf("token payload missing: events=%v", events)
	}
	var tok map[string]any
	if err := json.Unmarshal([]byte(tokenPayloads[0]), &tok); err != nil {
		t.Fatal(err)
	}
	if tok["session_key"] != desktopUserID {
		t.Fatalf("token=%v", tok)
	}
	reqID, _ := tok["request_id"].(string)
	if !strings.HasPrefix(reqID, "skydive-") {
		t.Fatalf("token request_id=%q want skydive- prefix", reqID)
	}
	if sawWindow != "Notepad" {
		t.Fatalf("window=%q", sawWindow)
	}
	if !strings.Contains(prompt, "Skydive 桌面助手规则") || !strings.Contains(prompt, "最多一个") {
		t.Fatalf("prompt=%s", prompt)
	}
	if clicks != 1 {
		t.Fatalf("clicks=%d", clicks)
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat depth leaked")
	}
	globalComputerUse.mu.Lock()
	sess := globalComputerUse.session
	img := globalComputerUse.pendingModelImage
	known := globalComputerUse.turnVisionKnown
	globalComputerUse.mu.Unlock()
	if sess != other {
		t.Fatal("session pointer changed")
	}
	if img != "chat-image" {
		t.Fatalf("image=%q", img)
	}
	if known != visionKnown {
		t.Fatal("turn vision was rewritten")
	}
}

func TestSkydiveWakeYieldsWhenAcceptanceStarts(t *testing.T) {
	withSkydiveArmHooks(t)
	clicks := 0
	skydiveObserveForWake = func(string) (string, string, int, int) {
		return "seen", "", 0, 0
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		acceptanceDriving.Store(true)
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 1, "y": 2}}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks++
		return "clicked"
	}
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		acceptanceDriving.Store(false)
		skydiveToolDispatch = nil
	})
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	if clicks != 0 {
		t.Fatalf("clicks=%d", clicks)
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat depth leaked")
	}
}

func TestSkydiveWakeSecondActionAndDoneDoNotClick(t *testing.T) {
	beat := &skydiveBeat{}
	skydiveToolDispatch = func(skydiveToolCall) string { return "ran" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	if skydiveBeatPerform(beat, skydiveToolCall{Tool: "computer_click"}) != "ran" {
		t.Fatal("first action did not run")
	}
	if !strings.Contains(skydiveBeatPerform(beat, skydiveToolCall{Tool: "computer_scroll"}), "refused") {
		t.Fatal("second action ran")
	}
	if skydiveBeatPerform(&skydiveBeat{}, skydiveToolCall{Tool: "computer_click", Done: true}) != "" {
		t.Fatal("done reply clicked")
	}
}

func TestSkydivePartialWhitelist(t *testing.T) {
	if skydiveToolAllowedForSource(skydiveSourceWake, "computer_type") || skydiveToolAllowedForSource(skydiveSourceWake, "computer_key") {
		t.Fatal("wake may type or press keys")
	}
	if !skydiveToolAllowedForSource(skydiveSourceWake, "computer_click") || !skydiveToolAllowedForSource(skydiveSourceWake, "computer_scroll_into_view") {
		t.Fatal("wake lost an allowed click/scroll tool")
	}
	if skydiveToolAllowedForSource(skydiveSourcePartial, "computer_type") || skydiveToolAllowedForSource(skydiveSourcePartial, "computer_key") || skydiveToolAllowedForSource(skydiveSourcePartial, "computer_drag") {
		t.Fatal("partial allowed a non-whitelist tool")
	}
	for _, tool := range []string{"computer_focus", "computer_scroll", "computer_click"} {
		if !skydiveToolAllowedForSource(skydiveSourcePartial, tool) {
			t.Fatalf("partial refused %s", tool)
		}
	}
	if !skydiveToolAllowedForSource(skydiveSourceVoice, "computer_type") || !skydiveToolAllowedForSource(skydiveSourceVoice, "computer_key") {
		t.Fatal("voice lost type/key")
	}
	if skydiveToolAllowedForSource(skydiveSourceVoice, "computer_launch_missiles") || skydiveToolAllowedForSource("", "bogus_tool") {
		t.Fatal("unknown tool was allowed")
	}
	if skydivePartialMax != 5 {
		t.Fatalf("partial budget=%d", skydivePartialMax)
	}
}

func TestSkydiveThumbnailCropLeavesLayeredCircleAlone(t *testing.T) {
	// A non-CAPTUREBLT BitBlt excludes the WS_EX_LAYERED circle, so the
	// thumbnail read keeps it visible (hiding/re-showing it could flash a
	// placed circle mid-click). Its screen rect still masks the diff grid.
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() {
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydiveCaptureFrame = prevCapture
	})
	var hides, shows int
	skydiveHideCircle = func() { hides++ }
	skydiveShowCircle = func() { shows++ }
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if hides != 0 || shows != 0 {
			t.Error("thumbnail crop touched the circle")
		}
		return skydiveFrame{pixels: []byte{1, 2, 3}}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil || len(frame.pixels) != 3 {
		t.Fatal(err)
	}
	if hides != 0 || shows != 0 {
		t.Fatalf("thumbnail crop hides=%d shows=%d, want 0/0", hides, shows)
	}
}

func TestSkydiveFullCaptureHidesCircleAroundTheCrop(t *testing.T) {
	// PNG/PrintWindow captures (CAPTUREBLT) do include layered windows, so
	// the full scope hides the circle before the capture and restores it after.
	var order []string
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	t.Cleanup(func() {
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
	})
	shown := true
	skydiveHideCircle = func() { shown = false; order = append(order, "hide") }
	skydiveShowCircle = func() { shown = true; order = append(order, "show") }
	_, _ = skydiveCaptureExclusionEnter()
	if shown {
		t.Fatal("circle was visible inside the full capture scope")
	}
	order = append(order, "capture")
	skydiveCaptureExclusionLeave()
	if strings.Join(order, ",") != "hide,capture,show" {
		t.Fatalf("order=%v", order)
	}
}

func TestSkydiveFrameHistoryStaysBounded(t *testing.T) {
	withSkydiveArmHooks(t)
	for i := 0; i < skydiveFrameKeep+10; i++ {
		skydiveRememberFrame(skydiveFrame{pixels: []byte{byte(i)}})
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.frames)
	var last byte
	if n > 0 && len(skydiveRT.frames[n-1].pixels) > 0 {
		last = skydiveRT.frames[n-1].pixels[0]
	}
	skydiveRT.mu.Unlock()
	if n != skydiveFrameKeep {
		t.Fatalf("frames=%d", n)
	}
	if last != byte(skydiveFrameKeep+9) {
		t.Fatalf("last=%d", last)
	}
}

func TestSkydiveDisarmDropsFrames(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveRememberFrame(skydiveFrame{pixels: []byte{9}})
	if _, err := (&App{}).SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.frames)
	skydiveRT.mu.Unlock()
	if n != 0 {
		t.Fatalf("frames=%d", n)
	}
}

func TestSkydiveThreeFieldQuestionDoesNotClick(t *testing.T) {
	withSkydiveArmHooks(t)
	t.Setenv("MACLAW_VIEWER_REDUCER", "0")
	app := &App{ctx: context.Background()}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	clicks := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks++
		return "clicked"
	}
	var asked string
	skydiveAskCheck = func(a *App, _ *skydiveBeat, observed, image string, visionW, visionH int) {
		asked = skydiveCheckPrompt()
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true}, nil
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	if clicks != 0 {
		t.Fatalf("done question clicked: %d", clicks)
	}
	if !strings.Contains(asked, "\"done\"") || !strings.Contains(asked, "\"continue\"") || !strings.Contains(asked, "\"next\"") {
		t.Fatalf("prompt=%q", asked)
	}

	asked = ""
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	skydiveRunWake(app)
	skydiveRunWake(app)
	if clicks != 1 {
		t.Fatalf("repeat clicked again: %d", clicks)
	}
	if asked == "" {
		t.Fatal("oscillation did not ask the three fields")
	}
}

func TestSkydiveModelImageMatchesVisionWidth(t *testing.T) {
	const onePixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	w, h, ok := decodeImageSizeB64(onePixel)
	if !ok || w != 1 || h != 1 {
		t.Fatalf("size=%d,%d ok=%v", w, h, ok)
	}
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
	if !skydiveMessagesHaveImage(skydiveModelMessages("p", "look", onePixel, 1, 1)) {
		t.Fatal("matching image was dropped")
	}
	if skydiveMessagesHaveImage(skydiveModelMessages("p", "look", onePixel, 32, 32)) {
		t.Fatal("a different size was attached")
	}
	globalComputerUse.mu.Lock()
	globalComputerUse.turnVision = false
	globalComputerUse.mu.Unlock()
	if skydiveMessagesHaveImage(skydiveModelMessages("p", "look", onePixel, 1, 1)) {
		t.Fatal("text mode attached an image")
	}
}

func skydiveMessagesHaveImage(messages []interface{}, _ string) bool {
	raw, err := json.Marshal(messages)
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), "image_url")
}

func TestSkydivePartialObserveDoesNotCount(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prevTitle
	})
	var window string
	skydiveObserveForWake = func(w string) (string, string, int, int) {
		window = w
		return "seen", "", 0, 0
	}
	var clicks atomic.Int32
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks.Add(1)
		return "ran"
	}
	var asked atomic.Int32
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, time.Second, func() bool { return clicks.Load() == 1 && skydiveIdleForTest() }, "partial action did not run")
	if window != "Notepad" {
		t.Fatalf("window=%q", window)
	}
	if asked.Load() != 1 {
		t.Fatalf("asks=%d", asked.Load())
	}
	skydiveRT.mu.Lock()
	used := skydiveRT.partialCount
	skydiveRT.mu.Unlock()
	if used != 1 {
		t.Fatalf("observe changed the partial count: %d", used)
	}
}

func TestSkydiveInputDeniedStopsOnlySkydive(t *testing.T) {
	withSkydiveArmHooks(t)
	var toasts []string
	app := &App{testEmit: func(name string, data ...interface{}) {
		if name != "show-toast" || len(data) == 0 {
			return
		}
		raw, ok := data[0].(map[string]interface{})
		if !ok {
			return
		}
		if msg, _ := raw["message"].(string); msg != "" {
			toasts = append(toasts, msg)
		}
	}}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.NoteInputDenied()
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	other := computeruse.NewSession(computeruse.DefaultConfig())
	globalComputerUse.mu.Lock()
	prev := globalComputerUse.session
	globalComputerUse.session = other
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.session == other {
			globalComputerUse.session = prev
		}
		globalComputerUse.mu.Unlock()
	})
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRunWake(app)
	if skydiveArmed() {
		t.Fatal("skydive stayed armed after input was denied")
	}
	if !sess.InputDenied() {
		t.Fatal("the input latch was cleared")
	}
	if paused, stopped := sess.ControlState(); paused || stopped {
		t.Fatal("stopping skydive paused or stopped the session")
	}
	if msg := skydiveGuardOtherOwner("computer_click"); msg != "" {
		t.Fatal(msg)
	}
	globalComputerUse.mu.Lock()
	got := globalComputerUse.session
	globalComputerUse.mu.Unlock()
	if got != other {
		t.Fatal("another owner's session was replaced")
	}
	if len(toasts) == 0 || !strings.Contains(toasts[0], "拒绝了输入") {
		t.Fatalf("toasts=%v", toasts)
	}
}

func TestSkydiveStatusReportsActing(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if app.SkydiveStatus()["phase"] != "on" {
		t.Fatalf("status=%v", app.SkydiveStatus())
	}
	skydiveMarkActing()
	if app.SkydiveStatus()["phase"] != "acting" {
		t.Fatalf("status=%v", app.SkydiveStatus())
	}
}

func TestSkydiveCircleIsLayeredAndDoesNotWake(t *testing.T) {
	if skydiveCircleExStyle()&skydiveExLayered == 0 {
		t.Fatal("circle window is not layered")
	}
	base := make([]byte, skydiveDiffGridW*skydiveDiffGridH)
	painted := append([]byte(nil), base...)
	for i := 0; i < 400; i++ {
		painted[i] = 255
	}
	if !skydiveDiffWakes(base, painted, time.Second, false) {
		t.Fatal("a visible circle would wake")
	}
	// The thumbnail capture never hides the WS_EX_LAYERED circle (BitBlt
	// without CAPTUREBLT excludes it); the diff mask snaps the circle's screen
	// rect, so a frame whose only change is inside the circle never wakes.
	prevCapture := skydiveCaptureFrame
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	t.Cleanup(func() {
		skydiveCaptureFrame = prevCapture
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydiveClearLanding()
	})
	var hides, shows int
	skydiveShowCircle = func() { shows++ }
	skydiveHideCircle = func() { hides++ }
	// Plant the click-preview placement without going through
	// skydivePreviewClick (which also marks the action time).
	skydiveLandingMu.Lock()
	skydiveLandingSet = false
	skydiveLandingX, skydiveLandingY = 400, 300
	skydiveCirclePlaced = true
	skydiveLandingMu.Unlock()
	meta := computeruse.ScreenMeta{Width: 800, Height: 600, OriginX: 0, OriginY: 0, CropTitle: "Notepad"}
	// The circle is centered at (400,300) on an 800x600 crop; flip the grid
	// cell that holds the circle centre.
	inCircle := append([]byte(nil), base...)
	cx := 400 * skydiveDiffGridW / 800
	cy := 300 * skydiveDiffGridH / 600
	inCircle[cy*skydiveDiffGridW+cx] = 255
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		return skydiveFrame{pixels: inCircle, meta: meta}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil {
		t.Fatal(err)
	}
	if hides != 0 || shows != 0 {
		t.Fatalf("thumbnail read hid/re-showed the circle: hides=%d shows=%d, want 0/0", hides, shows)
	}
	if wake, ratio, _ := skydiveDiffFrames(skydiveFrame{pixels: base, meta: meta}, frame, time.Second, false, false); wake || ratio != 0 {
		t.Fatalf("masked circle cell woke the diff: wake=%v ratio=%v", wake, ratio)
	}
}

func TestSkydiveRefreshStoresTheStampedCrop(t *testing.T) {
	withSkydiveArmHooks(t)
	img := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngB64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	prevCapture := computerUseRefreshCapture
	t.Cleanup(func() { computerUseRefreshCapture = prevCapture })
	sleeps := 0
	skydiveSleepFn = func(d time.Duration) { sleeps++ }
	computerUseRefreshCapture = func(window string) (computerUseCapture, error) {
		if window != "Notepad" {
			t.Fatalf("refresh window=%q", window)
		}
		return computerUseCapture{PNG: pngB64, Width: 24, Height: 24, Meta: computeruse.ScreenMeta{Width: 24, Height: 24, CropTitle: "Notepad"}}, nil
	}
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prevTitle
	})
	skydivePreviewClick(12, 12)
	clickedAt := time.Now()
	skydiveRememberFrame(skydiveFrame{pixels: []byte{1}, at: skydiveNowFn().Add(time.Millisecond)})
	var stored string
	var when time.Time
	skydiveRunTool(func() {
		out := cuRefreshForeground("clicked", "Notes")
		if strings.Contains(out, "refresh failed") {
			t.Fatal(out)
		}
		sess := cuSessionForOwner(skydiveOwner)
		if sess == nil || sess.LastObserve() == nil {
			t.Fatal("refresh was not stored")
		}
		stored = sess.LastObserve().ScreenshotB64
		when = sess.LastObserve().ObservedAt
	})
	if sleeps != 0 {
		t.Fatalf("a fresh frame slept %d times", sleeps)
	}
	if !when.After(clickedAt) {
		t.Fatal("refresh is not after the click")
	}
	if stored == "" || stored == pngB64 {
		t.Fatal("refresh image is not the stamped crop")
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := decoded.At(12, 19).RGBA()
	if r>>8 < 200 {
		t.Fatal("landing mark missing")
	}
	cuPostActionSettle()
	if sleeps != 0 {
		t.Fatal("shared settle waited for a skydive frame")
	}
	if skydiveCircleIsPlaced() {
		t.Fatal("the circle stayed placed after the refresh")
	}
}

func TestSkydiveRefreshFailureDropsTheOldPicture(t *testing.T) {
	withSkydiveArmHooks(t)
	prevCapture := computerUseRefreshCapture
	t.Cleanup(func() { computerUseRefreshCapture = prevCapture })
	computerUseRefreshCapture = func(string) (computerUseCapture, error) {
		return computerUseCapture{}, errors.New("no fresh frame")
	}
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prevTitle
	})
	var out string
	skydiveRunTool(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.pendingModelImage = "old-image"
		globalComputerUse.mu.Unlock()
		out = cuRefreshForeground("clicked", "Notes")
		globalComputerUse.mu.Lock()
		pending := globalComputerUse.pendingModelImage
		globalComputerUse.mu.Unlock()
		if pending != "" {
			t.Fatalf("old image kept: %q", pending)
		}
	})
	if !strings.Contains(out, "refresh failed") {
		t.Fatalf("out=%s", out)
	}
}

func TestSkydiveHearPartialReplacesTheInFlightCall(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	asks := 0
	var askErr string
	skydiveAskModel = func(_ context.Context, _ *App, prompt, user string, _ string, _, _ int) (skydiveToolCall, error) {
		mu.Lock()
		asks++
		n := asks
		mu.Unlock()
		if n == 1 {
			close(started)
			<-release
			return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
		}
		// The partial prompt forbids typing in both dialects: "不要 computer_type" (JSON) or "不要 type" (DSL).
		if (!strings.Contains(prompt, "computer_type") && !strings.Contains(prompt, "不要 type")) || !strings.Contains(user, "打开记事本") {
			mu.Lock()
			askErr = prompt + " | " + user
			mu.Unlock()
		}
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}, nil
	}
	var clicked []string
	skydiveToolDispatch = func(call skydiveToolCall) string {
		mu.Lock()
		clicked = append(clicked, call.Args["ref"].(string))
		mu.Unlock()
		return "ran"
	}
	if err := app.SkydiveHearPartial("打开设"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("partial did not ask")
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	close(release)
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial did not finish")
	mu.Lock()
	defer mu.Unlock()
	if askErr != "" {
		t.Fatal(askErr)
	}
	if asks != 2 {
		t.Fatalf("asks=%d", asks)
	}
	if len(clicked) != 1 || clicked[0] != "e2" {
		t.Fatalf("clicked=%v", clicked)
	}
}

func TestSkydiveFinishDropsAContradictedPartial(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var startedOnce sync.Once
	var mu sync.Mutex
	ran := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		mu.Lock()
		ran++
		mu.Unlock()
		return "ran"
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		startedOnce.Do(func() { close(started) })
		<-release
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e3"}}, nil
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("partial did not ask")
	}
	if err := app.SkydiveFinishUtterance("改去浏览器"); err != nil {
		t.Fatal(err)
	}
	unblock()
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial did not finish")
	mu.Lock()
	defer mu.Unlock()
	if ran != 0 {
		t.Fatalf("contradicted partial was sent: %d", ran)
	}
}

func TestSkydiveLeaseLostStopsTheNextWake(t *testing.T) {
	withSkydiveArmHooks(t)
	prevBeat := computeruse.LeaseHeartbeat
	computeruse.LeaseHeartbeat = 15 * time.Millisecond
	t.Cleanup(func() { computeruse.LeaseHeartbeat = prevBeat })
	path := filepath.Join(t.TempDir(), "lease.json")
	lease, err := computeruse.AcquireLease(path, computerUseLeaseProvider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Release() })
	computerUseLeaseMu.Lock()
	prevLease := computerUseLease
	computerUseLease = lease
	computerUseLeaseMu.Unlock()
	t.Cleanup(func() {
		computerUseLeaseMu.Lock()
		if computerUseLease == lease {
			computerUseLease = prevLease
		}
		computerUseLeaseMu.Unlock()
	})
	raw, err := json.Marshal(computeruse.LeaseState{
		Provider:    "other-desktop",
		PID:         os.Getpid(),
		HeartbeatAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !lease.Lost() {
		time.Sleep(10 * time.Millisecond)
	}
	if !lease.Lost() {
		t.Fatal("the held lease did not notice it was lost")
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err == nil {
		t.Fatal("arm succeeded after the lease was lost")
	}
	// A loop that was already running stops and does not open another wake.
	skydiveRT.mu.Lock()
	skydiveRT.armed = true
	skydiveRT.mu.Unlock()
	woke := 0
	skydiveOnDiffWake = func() { woke++ }
	if !skydiveWatchLease() {
		t.Fatal("a lost lease did not stop skydive")
	}
	if skydiveArmed() || woke != 0 {
		t.Fatalf("armed=%v woke=%d", skydiveArmed(), woke)
	}
}

func TestSkydiveStatusStepsStayOnTheOtherSession(t *testing.T) {
	withSkydiveArmHooks(t)
	other := computeruse.NewSession(computeruse.DefaultConfig())
	if err := other.BeginAction("click", "chat"); err != nil {
		t.Fatal(err)
	}
	globalComputerUse.mu.Lock()
	prev := globalComputerUse.session
	globalComputerUse.session = other
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.session == other {
			globalComputerUse.session = prev
		}
		globalComputerUse.mu.Unlock()
	})
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	skydiveRunTool(func() {
		sess := cuSession()
		if err := sess.BeginAction("click", "skydive"); err != nil {
			t.Fatal(err)
		}
		if sess.Policy().StepCount() < 1 {
			t.Fatal("skydive step was not counted")
		}
	})
	steps, _ := (&App{}).GetComputerUseStatus()["step_count"].(int)
	if steps != 1 {
		t.Fatalf("status steps=%d", steps)
	}
	if other.Policy().StepCount() != 1 {
		t.Fatal("the other session's step was cleared")
	}
}

func TestSkydiveToolLeavesObserveSideEffectsAlone(t *testing.T) {
	withSkydiveArmHooks(t)
	dir := t.TempDir()
	prevDir := computerUseExperienceDirForTest
	computerUseExperienceDirForTest = dir
	t.Cleanup(func() { computerUseExperienceDirForTest = prevDir })
	_, _, observes := computerUseTraceSnapshot()
	cropLabels.mu.Lock()
	gen := cropLabels.gen
	cropLabels.mu.Unlock()
	cuLastObserveMu.Lock()
	prevMetrics := cuLastObserveMetrics
	prevHistory := len(cuObserveHistory)
	cuLastObserveMu.Unlock()
	computerUseSettleMu.Lock()
	prevSettle := computerUseSettle
	computerUseSettleMu.Unlock()
	events := 0
	prevEmit := computerUseEventEmitter
	computerUseEventEmitter = func(string, interface{}) { events++ }
	t.Cleanup(func() { computerUseEventEmitter = prevEmit })
	skydiveRunTool(func() {
		computerUseTraceObserve()
		storeComputerUseLastObserveMetrics(map[string]interface{}{"ok": true, "action": "observe"})
		cuPrefetchCropLabels("png")
		cuCancelLabelPrefetch()
		emitComputerUseEvent(EventComputerUseObserve, map[string]interface{}{"x": 1})
		emitComputerUseEvent(EventComputerUseAction, map[string]interface{}{"x": 1})
		if got := computerUseRememberExperience("Notepad", computeruse.NoteWindowChanged, false); got != "" {
			t.Fatal(got)
		}
		computerUseSettleMu.Lock()
		computerUseSettle = computerUseSettleShot{}
		computerUseSettleMu.Unlock()
	})
	_, _, after := computerUseTraceSnapshot()
	if after != observes {
		t.Fatalf("trace observes %d -> %d", observes, after)
	}
	cropLabels.mu.Lock()
	afterGen := cropLabels.gen
	cropLabels.mu.Unlock()
	if afterGen != gen {
		t.Fatalf("crop label gen %d -> %d", gen, afterGen)
	}
	cuLastObserveMu.Lock()
	metricsSame := cuLastObserveMetrics == nil && prevMetrics == nil || len(cuObserveHistory) == prevHistory
	cuLastObserveMu.Unlock()
	if !metricsSame {
		t.Fatal("observe metrics changed")
	}
	computerUseSettleMu.Lock()
	settleBack := computerUseSettle == prevSettle
	computerUseSettleMu.Unlock()
	if !settleBack {
		t.Fatal("settle shot was not restored")
	}
	if events != 0 {
		t.Fatalf("events=%d", events)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*")); len(matches) != 0 {
		t.Fatalf("lessons written: %v", matches)
	}
}

func TestSkydiveHungOrExhaustedStopsOnlySkydive(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	hung := computeruse.NewSession(computeruse.DefaultConfig())
	hung.NoteWindowHung()
	putComputerUseSessionForTest(skydiveOwner, hung)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	skydiveFinishWakeSteps()
	if skydiveArmed() {
		t.Fatal("a hung window left skydive armed")
	}
	if !hung.WindowHung() {
		t.Fatal("the hung latch was cleared")
	}
	if msg := skydiveGuardOtherOwner("computer_click"); msg != "" {
		t.Fatal(msg)
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if hung.WindowHung() {
		t.Fatal("a clean re-arm left the window hung")
	}
	spent := cuSessionForOwner(skydiveOwner)
	if spent == nil {
		t.Fatal("re-arm dropped the skydive session")
	}
	p := spent.Policy()
	for {
		if _, exhausted := p.StepsExhausted(); exhausted {
			break
		}
		if err := p.BeginStep(); err != nil {
			if _, exhausted := p.StepsExhausted(); exhausted {
				break
			}
			t.Fatal(err)
		}
	}
	skydiveFinishWakeSteps()
	if skydiveArmed() {
		t.Fatal("exhausted steps left skydive armed")
	}
	if _, exhausted := spent.StepsExhausted(); !exhausted {
		t.Fatal("the step latch was cleared before the next arm")
	}
	if msg := skydiveGuardOtherOwner("computer_click"); msg != "" {
		t.Fatal(msg)
	}
}

func TestSkydivePauseStopsTheNextWake(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	putComputerUseSessionForTest("desktop", sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner("desktop") })
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	asked := 0
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked++
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 1, "y": 2}}, nil
	}
	clicks := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks++
		return "ran"
	}
	if err := app.ComputerUsePause(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		var pausedOwners []string
		for owner, sess := range globalComputerUse.sessions {
			if sess == nil {
				continue
			}
			if paused, _ := sess.ControlState(); paused {
				pausedOwners = append(pausedOwners, owner)
			}
		}
		if globalComputerUse.session != nil {
			if paused, _ := globalComputerUse.session.ControlState(); paused {
				globalComputerUse.session = nil
			}
		}
		globalComputerUse.mu.Unlock()
		for _, owner := range pausedOwners {
			resetComputerUseSessionForOwner(owner)
		}
	})
	if skydiveArmed() {
		t.Fatal("pause left skydive armed")
	}
	skydiveRunWake(app)
	if asked != 0 || clicks != 0 {
		t.Fatalf("asked=%d clicks=%d", asked, clicks)
	}
	if _, err := app.SkydiveArm("", false); err == nil {
		t.Fatal("re-arm succeeded while paused")
	}
	if paused, _ := sess.ControlState(); !paused {
		t.Fatal("pause was cleared")
	}
}

func TestSkydivePixelClickWithoutObserveDoesNotMap(t *testing.T) {
	withSkydiveArmHooks(t)
	in := &countingInput{}
	globalComputerUse.mu.Lock()
	prev := globalComputerUse.input
	globalComputerUse.input = in
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.input == in {
			globalComputerUse.input = prev
		}
		globalComputerUse.mu.Unlock()
	})
	var out string
	skydiveRunTool(func() {
		sess := cuSession()
		sess.ApplyPerceptionMode(true)
		sess.ApplyRefreshCapture(computeruse.ScreenMeta{
			Width: 200, Height: 100, VisionWidth: 100, VisionHeight: 50, ScaleFactor: 1,
		}, "old")
		out = cuHandleClick(map[string]interface{}{"x": 50, "y": 20})
	})
	if in.clicks != 0 || !strings.Contains(out, "not aligned") {
		t.Fatalf("clicks=%d out=%s", in.clicks, out)
	}
	mappedX, mappedY := computeruse.MapVisionClick(computeruse.ScreenMeta{
		Width: 200, Height: 100, VisionWidth: 100, VisionHeight: 50,
	}, 50, 20)
	if mappedX == 50 && mappedY == 20 {
		t.Fatal("the fixture would not have mapped")
	}
	skydiveMarkWakeObserved()
	skydiveRunTool(func() {
		sess := cuSession()
		sess.ApplyPerceptionMode(false)
		out = cuHandleClick(map[string]interface{}{"x": 50, "y": 20})
	})
	if in.clicks != 0 || !strings.Contains(out, "pixel x,y disabled") {
		t.Fatalf("clicks=%d out=%s", in.clicks, out)
	}
}

func TestSkydiveDisarmWritesNoScreenshotDirectory(t *testing.T) {
	path := withSkydiveArmHooks(t)
	dir := filepath.Dir(path)
	skydiveRememberFrame(skydiveFrame{pixels: []byte{1, 2, 3, 4}})
	if _, err := (&App{}).SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("screenshot directory %s", entry.Name())
		}
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.frames)
	skydiveRT.mu.Unlock()
	if n != 0 {
		t.Fatalf("frames=%d", n)
	}
}

func TestSkydiveReleaseLeavesAnotherOwnersSticky(t *testing.T) {
	globalComputerUse.mu.Lock()
	prevActive := globalComputerUse.activated
	prevOwner := globalComputerUse.activatedOwner
	prevEpoch := globalComputerUse.frameEpoch
	globalComputerUse.activated = true
	globalComputerUse.activatedOwner = "desktop"
	globalComputerUse.frameEpoch = prevEpoch + 3
	epoch := globalComputerUse.frameEpoch
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.activated = prevActive
		globalComputerUse.activatedOwner = prevOwner
		globalComputerUse.frameEpoch = prevEpoch
		globalComputerUse.mu.Unlock()
	})
	got, released := releaseComputerUseSessionForOwner(skydiveOwner)
	if released || got != 0 {
		t.Fatalf("released=%v epoch=%d", released, got)
	}
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	if !globalComputerUse.activated || globalComputerUse.activatedOwner != "desktop" || globalComputerUse.frameEpoch != epoch {
		t.Fatalf("active=%v owner=%q epoch=%d", globalComputerUse.activated, globalComputerUse.activatedOwner, globalComputerUse.frameEpoch)
	}
}

func TestSkydiveImageWritebackLeavesALaterPicture(t *testing.T) {
	withSkydiveArmHooks(t)
	globalComputerUse.mu.Lock()
	prevPending := globalComputerUse.pendingModelImage
	prevLast := globalComputerUse.lastModelImage
	globalComputerUse.pendingModelImage = "chat-image"
	globalComputerUse.lastModelImage = "chat-last"
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.pendingModelImage = prevPending
		globalComputerUse.lastModelImage = prevLast
		globalComputerUse.mu.Unlock()
	})
	skydiveRunTool(func() {
		setPendingComputerUseModelImage("skydive-image")
		globalComputerUse.mu.Lock()
		globalComputerUse.pendingModelImage = "third"
		globalComputerUse.lastModelImage = "third"
		globalComputerUse.mu.Unlock()
	})
	globalComputerUse.mu.Lock()
	pending := globalComputerUse.pendingModelImage
	last := globalComputerUse.lastModelImage
	globalComputerUse.mu.Unlock()
	if pending != "third" || last != "third" {
		t.Fatalf("pending=%q last=%q", pending, last)
	}
	globalComputerUse.mu.Lock()
	globalComputerUse.pendingModelImage = "chat-image"
	globalComputerUse.lastModelImage = "chat-last"
	globalComputerUse.mu.Unlock()
	skydiveRunTool(func() {
		setPendingComputerUseModelImage("skydive-image")
	})
	globalComputerUse.mu.Lock()
	pending = globalComputerUse.pendingModelImage
	last = globalComputerUse.lastModelImage
	globalComputerUse.mu.Unlock()
	if pending != "chat-image" || last != "chat-last" {
		t.Fatalf("pending=%q last=%q", pending, last)
	}
}

func TestSkydiveDisarmLeavesThePressedCodingTask(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	dir := t.TempDir()
	app.codingAuthorizationDataDir.Store(dir)
	owner := desktopUserID + ":proj"
	service, err := app.codingCaps.relationService(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.codingCaps.relationsMu.Lock()
		if app.codingCaps.relations != nil {
			_ = app.codingCaps.relations.Close()
			app.codingCaps.relations = nil
		}
		app.codingCaps.relationsMu.Unlock()
	})
	subject, err := newVerifiedCodingSubject("tenant", "principal", "session")
	if err != nil {
		t.Fatal(err)
	}
	handle, err := service.CreateCodingTask(subject, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app.codingCaps.sessionsMu.Lock()
	if app.codingCaps.sessions == nil {
		app.codingCaps.sessions = map[string]desktopCodingTaskSession{}
	}
	app.codingCaps.sessions[owner] = desktopCodingTaskSession{subject: subject, handle: handle}
	app.codingCaps.sessionsMu.Unlock()
	app.codingCaps.mu.Lock()
	if app.codingCaps.ingress == nil {
		app.codingCaps.ingress = map[string]desktopCodingIngress{}
	}
	app.codingCaps.ingress["skydive-task"] = desktopCodingIngress{ownerID: owner, generation: 1, expiresAt: time.Now().Add(time.Hour)}
	app.codingCaps.mu.Unlock()
	t.Cleanup(func() {
		app.codingCaps.sessionsMu.Lock()
		delete(app.codingCaps.sessions, owner)
		app.codingCaps.sessionsMu.Unlock()
		app.codingCaps.mu.Lock()
		delete(app.codingCaps.ingress, "skydive-task")
		app.codingCaps.mu.Unlock()
	})
	if _, err := app.SkydiveArm(owner, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	app.codingCaps.sessionsMu.Lock()
	_, still := app.codingCaps.sessions[owner]
	app.codingCaps.sessionsMu.Unlock()
	if !still {
		t.Fatal("disarm dropped the coding task")
	}
	app.codingCaps.mu.Lock()
	_, token := app.codingCaps.ingress["skydive-task"]
	app.codingCaps.mu.Unlock()
	if !token {
		t.Fatal("disarm dropped the coding ingress")
	}
	_, status, err := loadCodingTaskHandle(service.db, handle.handleID)
	if err != nil {
		t.Fatal(err)
	}
	if status != codingTaskRelationActive {
		t.Fatalf("status=%s", status)
	}
}

func TestSkydiveWakeKeepsTheStepCount(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	if err := sess.BeginAction("click", "one"); err != nil {
		t.Fatal(err)
	}
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	before := sess.Policy().StepCount()
	skydiveFinishWakeSteps()
	if !skydiveArmed() {
		t.Fatal("a wake inside the step budget stopped skydive")
	}
	if got := sess.Policy().StepCount(); got != before || got < 1 {
		t.Fatalf("steps=%d before=%d", got, before)
	}
}

func TestSkydiveObserveFlagStaysOnTheGoroutineThatObserved(t *testing.T) {
	withSkydiveArmHooks(t)
	in := &countingInput{}
	globalComputerUse.mu.Lock()
	prev := globalComputerUse.input
	globalComputerUse.input = in
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		if globalComputerUse.input == in {
			globalComputerUse.input = prev
		}
		globalComputerUse.mu.Unlock()
	})
	skydiveMarkWakeObserved()
	out := make(chan string, 1)
	go func() {
		var msg string
		skydiveRunTool(func() {
			sess := cuSession()
			sess.ApplyPerceptionMode(true)
			msg = cuHandleClick(map[string]interface{}{"x": 3, "y": 4})
		})
		out <- msg
	}()
	msg := <-out
	if in.clicks != 0 || !strings.Contains(msg, "not aligned") {
		t.Fatalf("clicks=%d out=%s", in.clicks, msg)
	}
}
