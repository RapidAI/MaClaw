package guiapp

import (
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
	dir := t.TempDir()
	path := filepath.Join(dir, "lease.json")
	skydiveProbeForeground = func() error { return nil }
	skydiveLeasePathFn = func() string { return path }
	skydiveFreshFrameWaitFn = func() {}
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveForgetSessionIfClean()
		skydiveProbeForeground = prevProbe
		skydiveLeasePathFn = prevLease
		skydiveFreshFrameWaitFn = prevWait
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
