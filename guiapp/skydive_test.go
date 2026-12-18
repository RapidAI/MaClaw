package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

func withSkydiveArmHooks(t *testing.T) string {
	t.Helper()
	prevProbe := skydiveProbeForeground
	prevLease := skydiveLeasePathFn
	prevWait := skydiveFreshFrameWaitFn
	prevCapture := skydiveCaptureFrame
	prevWake := skydiveOnDiffWake
	prevTick := skydiveDiffTick
	prevIdleGap := skydiveIdleGap
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	prevObserve := skydiveObserveForWake
	prevAsk := skydiveAskModel
	prevCheck := skydiveAskCheck
	prevDispatch := skydiveToolDispatch
	dir := t.TempDir()
	path := filepath.Join(dir, "lease.json")
	skydiveProbeForeground = func() error { return nil }
	skydiveLeasePathFn = func() string { return path }
	skydiveFreshFrameWaitFn = func() {}
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		return skydiveFrame{}, errors.New("test")
	}
	skydiveOnDiffWake = nil
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveForgetSessionIfClean()
		skydiveProbeForeground = prevProbe
		skydiveLeasePathFn = prevLease
		skydiveFreshFrameWaitFn = prevWait
		skydiveCaptureFrame = prevCapture
		skydiveOnDiffWake = prevWake
		skydiveDiffTick = prevTick
		skydiveIdleGap = prevIdleGap
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydiveObserveForWake = prevObserve
		skydiveAskModel = prevAsk
		skydiveAskCheck = prevCheck
		skydiveToolDispatch = prevDispatch
		skydiveActingUntil = time.Time{}
		skydiveRT.mu.Lock()
		skydiveRT.app = nil
		skydiveRT.lastAction = ""
		skydiveRT.mu.Unlock()
		skydiveResetPartials()
		skydiveQuiet.Store(false)
		resetSkydiveInjectForTest()
		resetScreenInputGateForTest()
	})
	return path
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
	if err := app.SkydiveArm("desktop-user:proj", false); err != nil {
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
	if err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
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
	if err := app.SkydiveArm("k", true); err == nil {
		t.Fatal("voice listening armed")
	}
	skydiveProbeForeground = func() error { return errors.New("no window") }
	if err := app.SkydiveArm("k", false); err == nil || skydiveArmed() {
		t.Fatal("missing crop armed")
	}
	skydiveProbeForeground = func() error { return nil }
	raw := []byte(`{"provider":"other-app","pid":1,"heartbeat_at":"2026-12-18T00:00:00Z"}`)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveArm("k", false); err == nil || skydiveArmed() {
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
	if err := app.SkydiveArm("k", false); err == nil {
		t.Fatal("paused session armed")
	}
	if paused, _ := sess.ControlState(); !paused {
		t.Fatal("pause was cleared")
	}
}

func TestSkydiveDisarmKeepsAPausedSessionAndEvictionDoesToo(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() { resetComputerUseSessionForOwner(skydiveOwner) })
	if err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	sess.Pause()
	if err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if cuSessionForOwner(skydiveOwner) != sess {
		t.Fatal("paused skydive session was deleted")
	}
	if err := app.SkydiveArm("", false); err == nil {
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
	if err := (&App{}).SkydiveArm("", false); err != nil {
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
}

func TestSkydiveGuardRefusesOtherOwnersBeforeASessionOrLease(t *testing.T) {
	path := withSkydiveArmHooks(t)
	if err := (&App{}).SkydiveArm("desktop-user", false); err != nil {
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
	skydiveRunTool(func() {
		markComputerUseSessionActive()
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
	waited := 0
	skydiveFreshFrameWaitFn = func() { waited++ }
	var window string
	var live bool
	callWithComputerUseOwner(skydiveOwner, func() {
		window, live = skydiveRefreshTarget("Notes")
	})
	if !live || window != "Cover" || waited != 1 {
		t.Fatalf("window=%q live=%v waited=%d", window, live, waited)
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
	if skydiveDiffWakes(bytesRepeat(0, 100), bytesRepeat(1, 100), 100*time.Millisecond, false) {
		t.Fatal("a fresh change woke before the idle gap")
	}
	if !skydiveDiffWakes(bytesRepeat(0, 100), bytesRepeat(1, 100), time.Second, false) {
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
	if err := (&App{}).SkydiveArm("", false); err != nil {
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

func TestSkydiveWakeObservesThenClicksOnce(t *testing.T) {
	withSkydiveArmHooks(t)
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() { computerUseForegroundTitleFn = prevTitle })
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
	var events []string
	var payloads []string
	app := &App{ctx: context.Background(), testEmit: func(name string, data ...interface{}) {
		events = append(events, name)
		if len(data) > 0 {
			if raw, ok := data[0].(string); ok {
				payloads = append(payloads, raw)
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
	t.Cleanup(func() { skydiveToolDispatch = nil })

	skydiveRunWake(app)
	if len(events) == 0 || events[0] != "ai-assistant-foreground-round-started" {
		t.Fatalf("events=%v", events)
	}
	var started map[string]any
	if err := json.Unmarshal([]byte(payloads[0]), &started); err != nil {
		t.Fatal(err)
	}
	if started["session_key"] != desktopUserID || started["display_text"] != "Skydive" {
		t.Fatalf("round=%v", started)
	}
	tokenAt := -1
	for i, name := range events {
		if name == "ai-assistant-token" {
			tokenAt = i
			break
		}
	}
	if tokenAt < 1 {
		t.Fatalf("token missing after the round: %v", events)
	}
	if sawWindow != "Notepad" {
		t.Fatalf("window=%q", sawWindow)
	}
	if !strings.Contains(prompt, "Call computer_observe first") || !strings.Contains(prompt, "最多一个") {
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
		acceptanceDriving.Store(false)
		skydiveToolDispatch = nil
	})
	skydiveRunWake(&App{})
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
	skydiveResetPartials()
	if ok, reason := skydiveStagePartial("打开记事本", skydiveToolCall{Tool: "computer_type"}); ok || !strings.Contains(reason, "computer_type") {
		t.Fatalf("type ok=%v reason=%s", ok, reason)
	}
	if ok, reason := skydiveStagePartial("打开记事本", skydiveToolCall{Tool: "computer_key"}); ok || !strings.Contains(reason, "computer_key") {
		t.Fatalf("key ok=%v reason=%s", ok, reason)
	}
	for i := 0; i < skydivePartialMax; i++ {
		text := strings.Repeat("打开", i+1)
		ok, reason := skydiveStagePartial(text, skydiveToolCall{Tool: "computer_focus"})
		if !ok {
			t.Fatalf("prep %d: %s", i, reason)
		}
	}
	if ok, _ := skydiveStagePartial(strings.Repeat("打开", skydivePartialMax+1), skydiveToolCall{Tool: "computer_click"}); ok {
		t.Fatal("sixth prep ran")
	}
	skydiveResetPartials()
	if ok, _ := skydiveStagePartial("打开", skydiveToolCall{Tool: "computer_scroll"}); !ok {
		t.Fatal("first prep refused")
	}
	if ok, reason := skydiveStagePartial("打开", skydiveToolCall{Tool: "computer_scroll"}); ok || reason != "not longer" {
		t.Fatalf("repeat ok=%v reason=%s", ok, reason)
	}
	ok, _ := skydiveStagePartial("打开记事本", skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e3"}})
	if !ok {
		t.Fatal("longer prep refused")
	}
	if _, sent := skydiveTakePartial("改去浏览器"); sent {
		t.Fatal("contradicted prep was sent")
	}
	skydiveStagePartial("再长一点的准备", skydiveToolCall{Tool: "computer_click"})
	call, sent := skydiveTakePartial("请再长一点的准备")
	if !sent || call.Tool != "computer_click" {
		t.Fatalf("sent=%v tool=%s", sent, call.Tool)
	}
}

func TestSkydiveCircleIsHiddenAroundTheCrop(t *testing.T) {
	var order []string
	prevHide := skydiveHideCircle
	prevShow := skydiveShowCircle
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() {
		skydiveHideCircle = prevHide
		skydiveShowCircle = prevShow
		skydiveCaptureFrame = prevCapture
	})
	shown := true
	skydiveHideCircle = func() { shown = false; order = append(order, "hide") }
	skydiveShowCircle = func() { shown = true; order = append(order, "show") }
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if shown {
			t.Fatal("circle was visible during capture")
		}
		order = append(order, "capture")
		return skydiveFrame{pixels: []byte{1, 2, 3}}, nil
	}
	frame, err := skydiveReadForeground()
	if err != nil || len(frame.pixels) != 3 {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "hide,capture,show" {
		t.Fatalf("order=%v", order)
	}
}

func TestSkydiveDisarmDropsFrames(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveRememberFrame(skydiveFrame{pixels: []byte{9}})
	if err := (&App{}).SkydiveDisarm(); err != nil {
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
	skydiveAskCheck = func(a *App, observed, image string, visionW, visionH int) {
		asked = skydiveCheckPrompt()
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true}, nil
	}
	skydiveRunWake(app)
	if clicks != 0 {
		t.Fatalf("done question clicked: %d", clicks)
	}
	if !strings.Contains(asked, "做完了没有") || !strings.Contains(asked, "要不要继续") || !strings.Contains(asked, "下一步") {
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

func skydiveMessagesHaveImage(messages []interface{}) bool {
	raw, err := json.Marshal(messages)
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), "image_url")
}

func TestSkydivePartialObserveDoesNotCount(t *testing.T) {
	withSkydiveArmHooks(t)
	prevTitle := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string { return "Notepad" }
	t.Cleanup(func() { computerUseForegroundTitleFn = prevTitle })
	ok, reason := skydiveStagePartial("打开记事本", skydiveToolCall{Tool: "computer_click"})
	if !ok {
		t.Fatal(reason)
	}
	before := skydivePartialState.count
	var window string
	skydiveObserveForWake = func(w string) (string, string, int, int) {
		window = w
		return "seen", "", 0, 0
	}
	clicks := 0
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks++
		return "ran"
	}
	out := skydiveRunStaged(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	if out != "ran" || clicks != 1 {
		t.Fatalf("out=%q clicks=%d", out, clicks)
	}
	if window != "Notepad" {
		t.Fatalf("window=%q", window)
	}
	if skydivePartialState.count != before {
		t.Fatalf("observe changed the partial count %d -> %d", before, skydivePartialState.count)
	}
}

func TestSkydivePartialTranscribeDoesNotQueue(t *testing.T) {
	skydiveResetPartials()
	if !skydivePartialBeginTranscribe() {
		t.Fatal("first transcription was refused")
	}
	if skydivePartialBeginTranscribe() {
		t.Fatal("a second transcription was queued")
	}
	skydivePartialEndTranscribe()
	if !skydivePartialBeginTranscribe() {
		t.Fatal("transcription stayed busy after it returned")
	}
	skydivePartialEndTranscribe()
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
	if err := app.SkydiveArm("", false); err != nil {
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
	if err := app.SkydiveArm("", false); err != nil {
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
