package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
	"github.com/RapidAI/CodeClaw/corelib/taskengine"
)

// A bot holding the screen must also block chat actions that change it
// without going through click/type/key/scroll/drag: select,
// scroll_into_view and focus (by title or by id).
func TestMbotScreenOccupantBlocksChatSelectScrollIntoViewAndFocus(t *testing.T) {
	resetScreenInputGateForTest()
	t.Cleanup(resetScreenInputGateForTest)
	fg := computerUseTestForeground(t)
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.CommitObserve(computeruse.ScreenMeta{Width: 200, Height: 100, ScaleFactor: 1, CropTitle: fg}, nil, []taskengine.UIElement{
		{Name: "龙军", BBox: [4]int{10, 10, 40, 20}, Source: "yolo"},
	}, nil, "")
	in := installCountingComputerUse(t, sess)
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim failed")
	}
	sel := cuHandleSelect(map[string]interface{}{"ref": "e0"})
	scroll := cuHandleScrollIntoView(map[string]interface{}{"ref": "e0"})
	focus := cuHandleFocus(map[string]interface{}{"window": "记事本"})
	focusID := cuHandleFocus(map[string]interface{}{"id": 4242424242})
	for _, msg := range []string{sel, scroll, focus, focusID} {
		if !strings.Contains(msg, "bot-1") {
			t.Fatalf("not blocked by the bot: %q", msg)
		}
	}
	if in.clicks != 0 {
		t.Fatalf("clicks = %d", in.clicks)
	}
	desktopScreenInputGate.clearMbot("bot-1")
	ok := cuHandleSelect(map[string]interface{}{"ref": "e0"})
	if in.clicks != 1 || strings.Contains(ok, "blocked") || strings.Contains(ok, "bot-1") {
		t.Fatalf("clicks=%d msg=%q", in.clicks, ok)
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat lease leaked after select")
	}
}

// A script is a single chat action: it must hold the screen for the whole
// run, not just while each line executes.
func TestMbotScreenOccupantBlocksComputerScript(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	resetScreenInputGateForTest()
	t.Cleanup(resetScreenInputGateForTest)
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim failed")
	}
	ran := 0
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"click": func(args map[string]interface{}) string {
			ran++
			return "clicked e3 via a11y"
		},
	})
	blocked := cuHandleScript(map[string]interface{}{"steps": "click ref=e3"})
	if !strings.Contains(blocked, "bot-1") || ran != 0 {
		t.Fatalf("script was not blocked: %q ran=%d", blocked, ran)
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat lease leaked after a refused script")
	}
	desktopScreenInputGate.clearMbot("bot-1")

	inside := false
	claimedInside := false
	installScriptHandlers(t, map[string]func(map[string]interface{}) string{
		"click": func(args map[string]interface{}) string {
			inside = true
			_, ok := desktopScreenInputGate.claimMbot("bot-2")
			claimedInside = ok
			return "clicked e3 via a11y"
		},
	})
	out := cuHandleScript(map[string]interface{}{"steps": "click ref=e3"})
	if !inside || claimedInside {
		t.Fatalf("the script did not hold the screen across its action: %q", out)
	}
	if !strings.Contains(out, "1 action(s), 1 ok, 0 refused") {
		t.Fatalf("out = %q", out)
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat lease leaked after the script")
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-2"); !ok {
		t.Fatal("the script left the screen occupied")
	}
	desktopScreenInputGate.clearMbot("bot-2")
}

func TestMbotScreenOccupantBlocksGuiClickAndType(t *testing.T) {
	resetScreenInputGateForTest()
	resetSkydiveInjectForTest()
	t.Cleanup(resetScreenInputGateForTest)
	t.Cleanup(resetSkydiveInjectForTest)
	reg := NewToolRegistry()
	statusC := make(chan StatusEvent, 1)
	registerGUIAutomationTools(reg, nil, nil, statusC, &App{})
	click, ok := reg.Get("gui_click")
	if !ok {
		t.Fatal("gui_click missing")
	}
	typeTool, ok := reg.Get("gui_type")
	if !ok {
		t.Fatal("gui_type missing")
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim failed")
	}
	clickMsg := click.Handler(map[string]interface{}{"x": 10.0, "y": 20.0})
	typeMsg := typeTool.Handler(map[string]interface{}{"x": 10.0, "y": 20.0, "text": "hello"})
	for _, msg := range []string{clickMsg, typeMsg} {
		if !strings.Contains(msg, "bot-1") {
			t.Fatalf("not blocked by the bot: %q", msg)
		}
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat lease leaked after a blocked GUI inject")
	}
	skydiveInject.mu.Lock()
	depth := skydiveInject.depth
	skydiveInject.mu.Unlock()
	if depth != 0 {
		t.Fatalf("inject gate leaked: depth=%d", depth)
	}
}

func TestMbotScreenOccupantBlocksGuiReplayBackground(t *testing.T) {
	resetScreenInputGateForTest()
	t.Cleanup(resetScreenInputGateForTest)
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim failed")
	}
	statusC := make(chan StatusEvent, 4)
	blm := NewBackgroundLoopManager(statusC)
	flow := &guiautomation.GUIRecordedFlow{
		Name:  "demo",
		Steps: []guiautomation.GUIRecordedStep{{Action: "click"}},
	}
	loopCtx := &LoopContext{ID: "gui-refused", CancelC: make(chan struct{})}
	runGUIReplayBackground(loopCtx, flow, nil, &guiautomation.GUIReplayer{}, nil, statusC, blm)
	select {
	case ev := <-statusC:
		if ev.Type != StatusEventSessionFailed || !strings.Contains(ev.Message, "bot-1") {
			t.Fatalf("event = %#v", ev)
		}
	default:
		t.Fatal("no failed status event")
	}
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat lease leaked after a refused replay")
	}
}

// An observe or refresh may restore the previously operated app to the
// foreground. That must not happen while an MBot holds the screen.
func TestMbotScreenOccupantStopsChatWindowRaise(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	resetScreenInputGateForTest()
	t.Cleanup(resetScreenInputGateForTest)
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	computerUseForegroundTitleFn = func() string { return "其他窗口" }
	focusCalls := 0
	computerUseFocusWindowFn = func(title string) error {
		focusCalls++
		return nil
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim failed")
	}
	if cuRestoreOperatedApp(sess, "记事本", false) {
		t.Fatal("raised a window while a bot held the screen")
	}
	if focusCalls != 0 {
		t.Fatalf("focus called %d times while a bot held the screen", focusCalls)
	}
	desktopScreenInputGate.clearMbot("bot-1")
	cuRestoreOperatedApp(sess, "记事本", false)
	if focusCalls != 1 {
		t.Fatalf("focus calls = %d, want 1 after the bot released", focusCalls)
	}
}
