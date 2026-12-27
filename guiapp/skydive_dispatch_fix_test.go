package guiapp

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/taskengine"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestSkydiveFocusDragAndJSONKeyArgsReachHandlers(t *testing.T) {
	calls, bad := skydiveParseRowDSL("focus 记事本\ndrag 10 20 30 40")
	if bad != 0 || len(calls) != 2 {
		t.Fatalf("bad=%d calls=%+v", bad, calls)
	}
	if calls[0].Args["window"] != "记事本" || calls[0].Args["title"] != "记事本" {
		t.Fatalf("focus args = %+v, want window and title", calls[0].Args)
	}
	if calls[1].Args["from_x"] != 10 || calls[1].Args["from_y"] != 20 || calls[1].Args["to_x"] != 30 || calls[1].Args["to_y"] != 40 {
		t.Fatalf("drag args = %+v, want from_x/from_y/to_x/to_y", calls[1].Args)
	}

	keyCalls := skydiveParseActions(`{"tool":"computer_key","key":"Enter"}`)
	if len(keyCalls) != 1 || keyCalls[0].Args["key"] != "Enter" || keyCalls[0].Args["keys"] != "Enter" {
		t.Fatalf("json key call = %+v", keyCalls)
	}
	focusCalls := skydiveParseActions(`{"tool":"computer_focus","title":"Chrome"}`)
	if len(focusCalls) != 1 || focusCalls[0].Args["window"] != "Chrome" || focusCalls[0].Args["title"] != "Chrome" {
		t.Fatalf("json focus call = %+v", focusCalls)
	}
	scrollCalls := skydiveParseActions(`{"tool":"computer_scroll","delta_y":-5}`)
	if len(scrollCalls) != 1 || scrollCalls[0].Args["delta_y"] != -5 {
		t.Fatalf("json scroll call = %+v", scrollCalls)
	}
}

func TestSkydiveParseActionsToleratesRealLLMFormatting(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")

	fencedDSL := skydiveParseActions("```text\nsay: 点设置\nclick ref=e3\n```")
	if len(fencedDSL) != 1 || fencedDSL[0].Tool != "computer_click" || fencedDSL[0].Args["ref"] != "e3" || fencedDSL[0].Say != "点设置" {
		t.Fatalf("fenced DSL = %+v", fencedDSL)
	}

	fencedJSON := skydiveParseActions("```json\n{\"tool\":\"computer_click\",\"ref\":\"e2\"}\n```")
	if len(fencedJSON) != 1 || fencedJSON[0].Tool != "computer_click" || fencedJSON[0].Args["ref"] != "e2" {
		t.Fatalf("fenced JSON = %+v", fencedJSON)
	}

	proseJSON := skydiveParseActions("好的，我来点击这个按钮：\n{\"tool\":\"computer_click\",\"ref\":\"e7\"}")
	if len(proseJSON) != 1 || proseJSON[0].Tool != "computer_click" || proseJSON[0].Args["ref"] != "e7" {
		t.Fatalf("prose JSON = %+v", proseJSON)
	}

	variants := []struct {
		in   string
		tool string
		key  string
		want any
	}{
		{"click e5", "computer_click", "ref", "e5"},
		{"click ref=e6", "computer_click", "ref", "e6"},
		{"click 100, 200", "computer_click", "x", 100},
		{"click (120, 240)", "computer_click", "y", 240},
		{"click x=150 y=250", "computer_click", "x", 150},
		{"computer_click ref:e4", "computer_click", "ref", "e4"},
		{"computer_focus 微信", "computer_focus", "window", "微信"},
		{"scroll down 5", "computer_scroll", "delta_y", 5},
		{"scroll up 4", "computer_scroll", "delta_y", -4},
		{"type “你好世界”", "computer_type", "text", "你好世界"},
	}
	for _, tc := range variants {
		got := skydiveParseActions(tc.in)
		if len(got) != 1 || got[0].Tool != tc.tool || got[0].Args[tc.key] != tc.want {
			t.Errorf("%q => %+v, want tool=%s %s=%v", tc.in, got, tc.tool, tc.key, tc.want)
		}
	}
}

func TestSkydiveNormalizeNamedRefResolvesUniqueLabel(t *testing.T) {
	globalComputerUse.mu.Lock()
	prevSession := globalComputerUse.session
	globalComputerUse.mu.Unlock()
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.CommitObserve(computeruse.ScreenMeta{Width: 400, Height: 300, ScaleFactor: 1}, nil, []taskengine.UIElement{
		{Type: "button", Name: "取消", BBox: [4]int{10, 10, 50, 20}, Interactable: true},
		{Type: "button", Name: "发送消息", BBox: [4]int{80, 10, 60, 20}, Interactable: true},
	}, nil, "")
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() {
		resetComputerUseSessionForOwner(skydiveOwner)
		globalComputerUse.mu.Lock()
		globalComputerUse.session = prevSession
		globalComputerUse.mu.Unlock()
	})

	callWithComputerUseOwner(skydiveOwner, func() {
		got := skydiveNormalizeNamedRef(map[string]interface{}{"ref": "发送消息"})
		if got["ref"] != "e1" {
			t.Fatalf("exact named ref = %v, want e1", got["ref"])
		}
		gotSub := skydiveNormalizeNamedRef(map[string]interface{}{"ref": "发送"})
		if gotSub["ref"] != "e1" {
			t.Fatalf("substring named ref = %v, want e1", gotSub["ref"])
		}
		gotID := skydiveNormalizeNamedRef(map[string]interface{}{"ref": "e0"})
		if gotID["ref"] != "e0" {
			t.Fatalf("standard ref = %v, want e0", gotID["ref"])
		}
	})
}

func TestSkydiveVisionOverrideUsesSkydiveModelCapability(t *testing.T) {
	prevCfg := skydiveLLMConfig
	t.Cleanup(func() { skydiveLLMConfig = prevCfg })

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

	// Skydive pinned to text-only model while main assistant is vision-capable.
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:8080/v1", Model: "text-model", SupportsVision: false}
	}
	var inside bool
	skydiveWithVision(&App{}, func() {
		inside = computerUseLLMSupportsVision()
	})
	if inside {
		t.Fatal("skydiveWithVision reported true for text-only skydive model")
	}
	if !computerUseLLMSupportsVision() {
		t.Fatal("global turnVision was clobbered after skydiveWithVision returned")
	}

	// Reverse: global assistant is text-only, Skydive pinned to vision model.
	globalComputerUse.mu.Lock()
	globalComputerUse.turnVision = false
	globalComputerUse.mu.Unlock()
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:8080/v1", Model: "vision-model", SupportsVision: true}
	}
	skydiveWithVision(&App{}, func() {
		inside = computerUseLLMSupportsVision()
	})
	if !inside {
		t.Fatal("skydiveWithVision reported false for vision-capable skydive model")
	}
	if computerUseLLMSupportsVision() {
		t.Fatal("global turnVision leaked true after skydiveWithVision returned")
	}
}

func TestSkydiveScopeMapsVisionCoordsUsingSkydiveOwnerSession(t *testing.T) {
	skydiveV6Arm(t)
	globalComputerUse.mu.Lock()
	prevSession := globalComputerUse.session
	globalComputerUse.mu.Unlock()
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.ApplyPerceptionMode(true)
	sess.CommitObserve(computeruse.ScreenMeta{
		OriginX:      500,
		OriginY:      300,
		Width:        800,
		Height:       600,
		VisionWidth:  400,
		VisionHeight: 300,
		ScaleFactor:  1,
	}, nil, []taskengine.UIElement{
		{Type: "button", Name: "OK", BBox: [4]int{100, 100, 40, 20}, Interactable: true},
	}, nil, "")
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() {
		resetComputerUseSessionForOwner(skydiveOwner)
		globalComputerUse.mu.Lock()
		globalComputerUse.session = prevSession
		globalComputerUse.mu.Unlock()
	})

	// Called outside callWithComputerUseOwner(skydiveOwner), matching skydiveCommitLocked.
	sx, sy, ok := skydiveCallPoint(skydiveToolCall{
		Tool: "computer_click",
		Args: map[string]interface{}{"x": 100, "y": 50},
	})
	if !ok || sx != 700 || sy != 400 {
		t.Fatalf("mapped point = (%d,%d,%v), want (700,400,true)", sx, sy, ok)
	}

	rx, ry, rok := skydiveResolveRefPoint("e0")
	if !rok || rx != 620 || ry != 410 {
		t.Fatalf("ref point = (%d,%d,%v), want (620,410,true)", rx, ry, rok)
	}
}

func TestSkydiveSubmitTextInputHidesBeforeVoiceBeatStarts(t *testing.T) {
	withSkydiveArmHooks(t)
	prevWin := skydiveTextInputWin
	prevPrev := skydiveTextInputPrevHWND
	prevHide := skydiveTextInputHideFn
	prevRestore := skydiveRestoreForegroundFn
	prevVoice := skydiveRunVoiceBeat
	var restored atomic.Bool
	voiceSawRestored := make(chan bool, 1)

	skydiveTextInputWin = &application.WebviewWindow{}
	skydiveTextInputPrevHWND = 0xCAFE
	skydiveTextInputHideFn = func(*application.WebviewWindow) {}
	skydiveRestoreForegroundFn = func(hwnd uintptr) {
		if hwnd == 0xCAFE {
			restored.Store(true)
		}
	}
	skydiveRunVoiceBeat = func(a *App, epoch uint64, text string) {
		defer skydiveReleaseVoiceSlot(a, epoch)
		voiceSawRestored <- restored.Load()
	}
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveTextInputWin = prevWin
		skydiveTextInputPrevHWND = prevPrev
		skydiveTextInputHideFn = prevHide
		skydiveRestoreForegroundFn = prevRestore
		skydiveRunVoiceBeat = prevVoice
	})

	app := &App{}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if err := app.SkydiveSubmitTextInput("点击设置"); err != nil {
		t.Fatalf("SkydiveSubmitTextInput: %v", err)
	}
	if got := <-voiceSawRestored; !got {
		t.Fatal("voice beat started before text input window restored previous foreground focus")
	}
}

func TestSkydiveFastReasoningEffortAndWindowChangedNotice(t *testing.T) {
	// Default / high / medium effort must be capped to "low" for real-time Skydive beats.
	for _, in := range []string{"", "medium", "high", "max", "xhigh"} {
		got := skydiveApplyFastReasoningEffort(corelib.MaclawLLMConfig{
			URL:             "https://www.workbuddy.ai/v2",
			Model:           "deepseek-v4.1-flash",
			ReasoningEffort: in,
		})
		if got.ReasoningEffort != "low" {
			t.Fatalf("effort %q => %q, want low", in, got.ReasoningEffort)
		}
	}
	// Already-light settings and disabled thinking must be preserved.
	for _, in := range []string{"none", "minimal", "low"} {
		got := skydiveApplyFastReasoningEffort(corelib.MaclawLLMConfig{ReasoningEffort: in})
		if got.ReasoningEffort != in {
			t.Fatalf("light effort %q => %q, want unchanged", in, got.ReasoningEffort)
		}
	}
	disabled := skydiveApplyFastReasoningEffort(corelib.MaclawLLMConfig{ThinkingMode: "disabled", ReasoningEffort: "high"})
	if disabled.ThinkingMode != "disabled" || disabled.ReasoningEffort != "high" {
		t.Fatalf("disabled thinking mutated: %+v", disabled)
	}

	// window_changed / window_geometry_changed must surface a visible operator notice.
	if msg := skydiveBlockedVoiceNotice(skydiveReasonWindowChanged); msg == "" {
		t.Fatal("expected non-empty notice for window_changed")
	}
	if msg := skydiveBlockedVoiceNotice(skydiveReasonWindowGeometryChanged); msg == "" {
		t.Fatal("expected non-empty notice for window_geometry_changed")
	}
}

func TestSkydiveFocusChainsImmediateFollowUpWake(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "无标题 - 画图")
	skydiveObserveForWake = func(string) (string, string, int, int) {
		return "window: 无标题 - 画图\ne0: 画布", "", 0, 0
	}
	var calls atomic.Int32
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		if calls.Add(1) == 1 {
			return skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"window": "无标题 - 画图", "title": "无标题 - 画图"}}, nil
		}
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e0"}}, nil
	}
	prevDispatch := skydiveToolDispatch
	t.Cleanup(func() { skydiveToolDispatch = prevDispatch })
	var dispatched []string
	skydiveToolDispatch = func(call skydiveToolCall) string {
		dispatched = append(dispatched, call.Tool)
		return call.Tool + ": ok"
	}

	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if err := app.SkydiveFinishUtterance("画一只猫"); err != nil {
		t.Fatalf("SkydiveFinishUtterance: %v", err)
	}
	skydiveRunWake(app)
	if len(dispatched) != 2 || dispatched[0] != "computer_focus" || dispatched[1] != "computer_click" {
		t.Fatalf("expected focus to immediately chain into click, dispatched=%v", dispatched)
	}
}
