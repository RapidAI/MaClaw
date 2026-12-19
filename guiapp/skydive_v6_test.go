package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/vad"
)

// skydiveV6Arm starts from the shared Skydive test hooks and arms the app.
func skydiveV6Arm(t *testing.T) *App {
	t.Helper()
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("sess-v6", false); err != nil {
		t.Fatalf("arm: %v", err)
	}
	return app
}

func skydiveV6SeedGateState() {
	skydiveRT.mu.Lock()
	skydiveRT.lastAction = `computer_click {"ref":"e0"}`
	skydiveRT.partialCount = 1
	skydiveRT.noVoiceActions = 2
	skydiveRT.reason = skydiveReasonPartialBudget
	skydiveRT.mu.Unlock()
}

func skydiveV6AssertRefusalKeptState(t *testing.T, out string, committed bool, raw string, observeGen uint64) {
	t.Helper()
	if committed || out != raw {
		t.Fatalf("refusal committed: ok=%v out=%q", committed, out)
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.lastAction != `computer_click {"ref":"e0"}` {
		t.Fatalf("refusal wrote lastAction=%q", skydiveRT.lastAction)
	}
	if skydiveRT.partialCount != 1 {
		t.Fatalf("refusal changed partialCount=%d", skydiveRT.partialCount)
	}
	if skydiveRT.noVoiceActions != 2 {
		t.Fatalf("refusal changed noVoiceActions=%d", skydiveRT.noVoiceActions)
	}
	if skydiveRT.reason != skydiveReasonPartialBudget {
		t.Fatalf("refusal changed reason=%q", skydiveRT.reason)
	}
	if skydiveRT.observeGen != observeGen {
		t.Fatalf("refusal changed observeGen=%d (want %d)", skydiveRT.observeGen, observeGen)
	}
	if skydiveActingNow() {
		t.Fatal("refusal marked acting")
	}
}

func TestSkydiveForegroundChangedRefusalCountsAsFailure(t *testing.T) {
	skydiveV6Arm(t)
	raw := `computer_click: foreground window changed (observed "Editor"); call computer_observe again`
	skydiveToolDispatch = func(skydiveToolCall) string { return raw }
	skydiveV6SeedGateState()
	beat := skydiveTestBeat(t, skydiveSourcePartial)
	observeGen := skydiveCurrentObserveGen()
	out, ok := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	skydiveV6AssertRefusalKeptState(t, out, ok, raw, observeGen)
}

func TestSkydiveForegroundDocumentChangedRefusalCountsAsFailure(t *testing.T) {
	for _, tc := range []struct {
		tool string
		args map[string]interface{}
		raw  string
	}{
		{
			tool: "computer_type",
			args: map[string]interface{}{"text": "hello"},
			raw:  `computer_type: foreground document changed (observed "old.md"); call computer_observe again`,
		},
		{
			tool: "computer_key",
			args: map[string]interface{}{"key": "enter"},
			raw:  `computer_key: foreground document changed (observed "old.md"); call computer_observe again`,
		},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			skydiveV6Arm(t)
			raw := tc.raw
			skydiveToolDispatch = func(skydiveToolCall) string { return raw }
			skydiveV6SeedGateState()
			beat := skydiveTestBeat(t, skydiveSourceVoice)
			observeGen := skydiveCurrentObserveGen()
			out, ok := skydiveCommitAction(beat, skydiveToolCall{Tool: tc.tool, Args: tc.args})
			skydiveV6AssertRefusalKeptState(t, out, ok, raw, observeGen)
		})
	}
}

func TestSkydiveHungWindowRefusalCountsAsFailure(t *testing.T) {
	skydiveV6Arm(t)
	raw := "computer_click: the target window is not responding. Call computer_done."
	skydiveToolDispatch = func(skydiveToolCall) string { return raw }
	skydiveV6SeedGateState()
	beat := skydiveTestBeat(t, skydiveSourcePartial)
	observeGen := skydiveCurrentObserveGen()
	out, ok := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	skydiveV6AssertRefusalKeptState(t, out, ok, raw, observeGen)
}

func TestSkydiveSuccessTitleWithFailedWordCountsAsSuccess(t *testing.T) {
	for _, tc := range []struct {
		tool string
		args map[string]interface{}
		raw  string
	}{
		{
			tool: "computer_click",
			args: map[string]interface{}{"ref": "e3"},
			raw:  `computer_click: clicked e3 via ref on "failed dialog"`,
		},
		{
			tool: "computer_focus",
			args: map[string]interface{}{"title": "missing file - Notepad"},
			raw:  `computer_focus: focused window matching "missing file - Notepad"`,
		},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			skydiveV6Arm(t)
			var dispatched atomic.Int64
			raw := tc.raw
			skydiveToolDispatch = func(skydiveToolCall) string {
				dispatched.Add(1)
				return raw
			}
			beat := skydiveTestBeat(t, skydiveSourceWake)
			before := skydiveCurrentObserveGen()
			call := skydiveToolCall{Tool: tc.tool, Args: tc.args}
			out, ok := skydiveCommitAction(beat, call)
			if !ok || out != raw {
				t.Fatalf("success misread as failure: ok=%v out=%q", ok, out)
			}
			if dispatched.Load() != 1 {
				t.Fatalf("dispatched=%d", dispatched.Load())
			}
			if got := skydiveStatusSnapshot()["reason"]; got != "" {
				t.Fatalf("success left reason=%v", got)
			}
			if skydiveCurrentObserveGen() <= before {
				t.Fatal("success did not bump observeGen")
			}
			skydiveRT.mu.Lock()
			last := skydiveRT.lastAction
			skydiveRT.mu.Unlock()
			if !strings.HasPrefix(last, tc.tool+" ") {
				t.Fatalf("success did not record lastAction=%q", last)
			}
		})
	}
}

func TestSkydiveRefreshFailureAfterClickCountsAsSuccess(t *testing.T) {
	skydiveV6Arm(t)
	raw := "computer_click: clicked e3 via ref\nrefresh failed; call computer_observe again"
	skydiveToolDispatch = func(skydiveToolCall) string { return raw }
	beat := skydiveTestBeat(t, skydiveSourceWake)
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e3"}}
	out, ok := skydiveCommitAction(beat, call)
	if !ok || out != raw {
		t.Fatalf("refresh note turned a landed click into a failure: ok=%v out=%q", ok, out)
	}
	skydiveRT.mu.Lock()
	last := skydiveRT.lastAction
	skydiveRT.mu.Unlock()
	if last != skydiveActionSig(call) {
		t.Fatalf("lastAction=%q want %q", last, skydiveActionSig(call))
	}
}

func TestSkydiveHearPartialSameTextDoesNotCancelOrCallModel(t *testing.T) {
	skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := testApp(t).SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("partial model call did not start")
	}
	skydiveRT.mu.Lock()
	gen := skydiveRT.partialGen
	actor := skydiveRT.actorGen
	skydiveRT.mu.Unlock()
	app := testApp(t)
	if err := app.SkydiveHearPartial("打开记事本。"); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	genAfter := skydiveRT.partialGen
	actorAfter := skydiveRT.actorGen
	text := skydiveRT.utterance
	skydiveRT.mu.Unlock()
	if genAfter != gen || actorAfter != actor {
		t.Fatalf("same text preempted the in-flight decision: gen %d->%d actor %d->%d", gen, genAfter, actor, actorAfter)
	}
	if text != "打开记事本。" {
		t.Fatalf("same text did not refresh utterance: %q", text)
	}
	close(release)
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "worker did not park")
	if got := calls.Load(); got != 1 {
		t.Fatalf("same text called the model %d times", got)
	}
}

// testApp returns the armed test app installed by skydiveV6Arm.
func testApp(t *testing.T) *App {
	t.Helper()
	skydiveRT.mu.Lock()
	app := skydiveRT.app
	skydiveRT.mu.Unlock()
	if app == nil {
		t.Fatal("no armed app")
	}
	return app
}

func TestSkydiveHearPartialCorrectionPreempts(t *testing.T) {
	skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return skydiveToolCall{Tool: "none"}, nil
	}
	app := testApp(t)
	if err := app.SkydiveHearPartial("打开设计"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("partial model call did not start")
	}
	skydiveRT.mu.Lock()
	gen := skydiveRT.partialGen
	actor := skydiveRT.actorGen
	skydiveRT.mu.Unlock()
	// Same length, corrected word: must preempt the in-flight call.
	if err := app.SkydiveHearPartial("打开设置"); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	genAfter := skydiveRT.partialGen
	actorAfter := skydiveRT.actorGen
	skydiveRT.mu.Unlock()
	if genAfter <= gen || actorAfter == actor {
		t.Fatalf("correction did not preempt: gen %d->%d actor %d->%d", gen, genAfter, actor, actorAfter)
	}
	close(release)
	app = testApp(t)
	_ = app
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return calls.Load() >= 2 && skydiveIdleForTest()
	}, "corrected partial was not sent to the model")
	skydiveRT.mu.Lock()
	sent := skydiveRT.partialLastSent
	skydiveRT.mu.Unlock()
	if sent != "打开设置" {
		t.Fatalf("partialLastSent=%q want 打开设置", sent)
	}
}

func TestSkydiveHearPartialBudgetNotSpentOnFillers(t *testing.T) {
	skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var calls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		calls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	app := testApp(t)
	skydiveRT.mu.Lock()
	gen := skydiveRT.partialGen
	skydiveRT.mu.Unlock()
	for _, filler := range []string{"嗯", "啊？", "123", "那个"} {
		if err := app.SkydiveHearPartial(filler); err != nil {
			t.Fatal(err)
		}
	}
	skydiveRT.mu.Lock()
	genAfter := skydiveRT.partialGen
	sent := skydiveRT.partialLastSent
	utterance := skydiveRT.utterance
	at := skydiveRT.utteranceAt
	skydiveRT.mu.Unlock()
	if genAfter != gen || sent != "" {
		t.Fatalf("filler bumped partial state: gen %d->%d sent=%q", gen, genAfter, sent)
	}
	if utterance != "那个" || at.IsZero() {
		t.Fatalf("filler did not refresh utterance clock: %q %v", utterance, at)
	}
	time.Sleep(20 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("fillers called the model %d times", got)
	}
	if err := app.SkydiveHearPartial("打开记事本。"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return calls.Load() == 1 && skydiveIdleForTest() }, "real partial did not call the model")
	if got := skydivePartialTextKey(" 打开记事本。 "); got != "打开记事本" {
		t.Fatalf("key=%q", got)
	}
}

// skydiveV6VoiceStub counts sentence-final voice decisions without running
// a model call and clears the single-flight flag like the real worker.
func skydiveV6VoiceStub(counter *atomic.Int64) func(*App, uint64, string) {
	return func(*App, uint64, string) {
		counter.Add(1)
		skydiveRT.mu.Lock()
		skydiveRT.voiceRunning = false
		skydiveRT.mu.Unlock()
	}
}

func TestSkydiveFinishUtteranceRunsVoiceDecision(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	var mu sync.Mutex
	var prompt string
	skydiveAskModel = func(_ context.Context, _ *App, p, _, _ string, _, _ int) (skydiveToolCall, error) {
		mu.Lock()
		prompt = p
		mu.Unlock()
		return skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}, Say: "输入你好"}, nil
	}
	var got skydiveToolCall
	var dispatched atomic.Int64
	skydiveToolDispatch = func(call skydiveToolCall) string {
		mu.Lock()
		got = call
		mu.Unlock()
		dispatched.Add(1)
		return "typed 你好 via ref"
	}
	app := testApp(t)
	if err := app.SkydiveFinishUtterance("在搜索框输入你好"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return dispatched.Load() == 1 && skydiveIdleForTest() }, "voice decision did not commit")
	mu.Lock()
	call := got
	p := prompt
	mu.Unlock()
	if call.Tool != "computer_type" || call.Args["text"] != "你好" {
		t.Fatalf("voice dispatch=%+v", call)
	}
	if !strings.Contains(p, "computer_type") || !strings.Contains(p, "操作者刚才说：在搜索框输入你好") {
		t.Fatalf("voice prompt=%q", p)
	}
	if skydiveStatusSnapshot()["reason"] != "" {
		t.Fatalf("voice commit left reason=%v", skydiveStatusSnapshot()["reason"])
	}
}

func TestSkydiveVoiceAllowsTypeAndKeyOncePerUtterance(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}}); !ok {
		t.Fatal("first voice action refused")
	}
	out, ok := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}})
	if ok || !strings.Contains(out, "refused") {
		t.Fatalf("second voice action: out=%q ok=%v", out, ok)
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched=%d", dispatched.Load())
	}
}

func TestSkydiveVoiceSkippedWhenPartialAlreadyActedSameSentence(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	skydiveRT.mu.Lock()
	skydiveRT.partialLastActed = "打开记事本"
	skydiveRT.partialCount = 1
	skydiveRT.mu.Unlock()
	if err := app.SkydiveFinishUtterance("打开记事本。"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("already acted sentence started voice: %d", voiceCalls.Load())
	}
	if err := app.SkydiveFinishUtterance("打开设置"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, func() bool { return voiceCalls.Load() == 1 }, "different sentence did not start voice")
}

func TestSkydiveFinishEmptyTextDoesNotRunVoiceDecision(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	skydiveRT.mu.Lock()
	before := skydiveRT.utteranceAt
	skydiveRT.mu.Unlock()
	if err := app.SkydiveFinishUtterance(""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("empty finish started voice: %d", voiceCalls.Load())
	}
	skydiveRT.mu.Lock()
	after := skydiveRT.utteranceAt
	skydiveRT.mu.Unlock()
	if !after.After(before) {
		t.Fatal("empty finish did not refresh the utterance clock")
	}
}

func TestSkydiveFinishFillerTextDoesNotRunVoiceDecision(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	skydiveRT.mu.Lock()
	skydiveRT.partialCount = 3
	skydiveRT.partialLastActed = "旧动作"
	skydiveRT.partialLastSent = "旧发送"
	skydiveRT.partialText = "嗯"
	skydiveRT.partialHas = true
	skydiveRT.partialGen = 7
	skydiveRT.mu.Unlock()
	if err := app.SkydiveFinishUtterance("嗯"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("filler finish started voice: %d", voiceCalls.Load())
	}
	skydiveRT.mu.Lock()
	utterance := skydiveRT.utterance
	count := skydiveRT.partialCount
	acted := skydiveRT.partialLastActed
	sent := skydiveRT.partialLastSent
	has := skydiveRT.partialHas
	gen := skydiveRT.partialGen
	skydiveRT.mu.Unlock()
	if utterance != "嗯" || !skydiveVoiceFresh() {
		t.Fatalf("filler finish did not refresh voice: %q", utterance)
	}
	if count != 0 || acted != "" || sent != "" || has || gen <= 7 {
		t.Fatalf("filler finish did not reset the sentence: count=%d acted=%q sent=%q has=%v gen=%d", count, acted, sent, has, gen)
	}
}

func TestSkydiveVoiceDisabledByEnvSwitch(t *testing.T) {
	skydiveV6Arm(t)
	t.Setenv("MACLAW_SKYDIVE_VOICE", "off")
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("MACLAW_SKYDIVE_VOICE=off still started voice: %d", voiceCalls.Load())
	}
}

func TestSkydiveVoicePreemptedByNewPartialOrDisarm(t *testing.T) {
	for _, mode := range []string{"partial", "disarm"} {
		t.Run(mode, func(t *testing.T) {
			skydiveV6Arm(t)
			skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
			skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
			started := make(chan struct{})
			var calls atomic.Int64
			skydiveAskModel = func(ctx context.Context, _ *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
				if calls.Add(1) == 1 {
					close(started)
					<-ctx.Done()
					return skydiveToolCall{}, ctx.Err()
				}
				return skydiveToolCall{Tool: "none"}, nil
			}
			var dispatched atomic.Int64
			skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
			app := testApp(t)
			if err := app.SkydiveFinishUtterance("在搜索框输入你好"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("voice model call did not start")
			}
			if mode == "partial" {
				if err := app.SkydiveHearPartial("打开设置"); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := app.SkydiveDisarm(); err != nil {
					t.Fatal(err)
				}
			}
			skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not stop")
			if dispatched.Load() != 0 {
				t.Fatalf("preempted voice dispatched %d actions", dispatched.Load())
			}
		})
	}
}

func TestSkydiveVoiceStillRejectsUnknownToolAndHonorsGate(t *testing.T) {
	t.Run("unknown tool", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
		skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
		skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
			return skydiveToolCall{Tool: "computer_teleport"}, nil
		}
		var dispatched atomic.Int64
		skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
		app := testApp(t)
		if err := app.SkydiveFinishUtterance("传送"); err != nil {
			t.Fatal(err)
		}
		skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
		if dispatched.Load() != 0 {
			t.Fatalf("unknown tool dispatched %d", dispatched.Load())
		}
		if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonWhitelist {
			t.Fatalf("reason=%v want %s", reason, skydiveReasonWhitelist)
		}
	})
	t.Run("chat busy", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
		skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
		var asked atomic.Int64
		skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
			asked.Add(1)
			return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
		}
		app := testApp(t)
		release, msg := desktopScreenInputGate.beginChat()
		if msg != "" || release == nil {
			t.Fatalf("beginChat: %q", msg)
		}
		defer release()
		if err := app.SkydiveFinishUtterance("点击按钮"); err != nil {
			t.Fatal(err)
		}
		skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
		if asked.Load() != 0 {
			t.Fatalf("busy screen still called the model: %d", asked.Load())
		}
		st := skydiveStatusSnapshot()
		if st["reason"] != skydiveReasonChatBusy {
			t.Fatalf("reason=%v", st["reason"])
		}
		if pending, _ := st["pending_wake"].(bool); !pending {
			t.Fatalf("busy voice did not record pending_wake: %v", st)
		}
		skydiveRT.mu.Lock()
		skydiveRT.pendingWake = false
		skydiveRT.mu.Unlock()
	})
}

func TestSkydiveFinishUtterancePrefersPendingWakeOverVoice(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	app := testApp(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveMarkPendingWake(epoch, app)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return asked.Load() == 1 && skydiveIdleForTest() }, "pending wake did not replay")
	if voiceCalls.Load() != 0 {
		t.Fatalf("pending wake and voice both started: voice=%d asked=%d", voiceCalls.Load(), asked.Load())
	}
}

func TestSkydiveFinishPendingWakeWhileWakeRunningDoesNotStartVoice(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveRT.mu.Lock()
	skydiveRT.wakeRunning = true
	skydiveRT.wakeEpoch = epoch
	skydiveRT.mu.Unlock()
	skydiveMarkPendingWake(epoch, app)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("pending wake while a wake runs still started voice: %d", voiceCalls.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("finish cleared the pending wake owned by the running wake")
	}
	skydiveRT.mu.Lock()
	skydiveRT.wakeRunning = false
	skydiveRT.pendingWake = false
	skydiveRT.mu.Unlock()
}

func TestSkydiveFinishPendingWakeWhilePartialWorkerRunsDoesNotStartVoice(t *testing.T) {
	skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	app := testApp(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveRT.mu.Lock()
	skydiveRT.partialWorker = true
	skydiveRT.partialWorkerEpoch = epoch
	skydiveRT.mu.Unlock()
	skydiveMarkPendingWake(epoch, app)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("pending wake while a partial worker runs still started voice: %d", voiceCalls.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("finish cleared the pending wake owned by the partial worker")
	}
	skydiveRT.mu.Lock()
	skydiveRT.partialWorker = false
	skydiveRT.pendingWake = false
	skydiveRT.mu.Unlock()
}

func TestSkydiveDiffWakeSkipsWhileVoiceRunning(t *testing.T) {
	skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	app := testApp(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = true
	skydiveRT.voiceWorkerEpoch = epoch
	skydiveRT.mu.Unlock()
	skydiveRunWake(app)
	if asked.Load() != 0 {
		t.Fatalf("diff wake ran while voice was in flight: %d", asked.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("diff wake skipped without recording pending_wake")
	}
	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = false
	skydiveRT.pendingWake = false
	skydiveRT.mu.Unlock()
}

func TestSkydivePendingWakeClaimWaitsForVoice(t *testing.T) {
	skydiveV6Arm(t)
	app := testApp(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = true
	skydiveRT.voiceWorkerEpoch = epoch
	skydiveRT.utterance = "打开记事本"
	skydiveRT.utteranceAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
	skydiveMarkPendingWake(epoch, app)
	if _, ok := skydiveClaimPendingWake(epoch); ok {
		t.Fatal("claim ran while voice was in flight")
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("failed claim consumed the pending wake")
	}
	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = false
	skydiveRT.mu.Unlock()
	if _, ok := skydiveClaimPendingWake(epoch); !ok {
		t.Fatal("claim did not run after voice finished")
	}
	skydiveRT.mu.Lock()
	skydiveRT.wakeRunning = false
	skydiveRT.mu.Unlock()
}

func TestSkydiveVoiceModelFailureDoesNotRequeueWake(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{}, errors.New("model down")
	}
	app := testApp(t)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
	skydiveRT.mu.Lock()
	failures := skydiveRT.modelFailures
	pending := skydiveRT.pendingWake
	skydiveRT.mu.Unlock()
	if failures != 1 {
		t.Fatalf("voice failure was not counted: %d", failures)
	}
	if pending {
		t.Fatal("voice failure queued a wake for the same sentence")
	}
}

func TestSkydiveVoiceInterruptedByPartialDoesNotQueueWake(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	var calls atomic.Int64
	skydiveAskModel = func(ctx context.Context, _ *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return skydiveToolCall{}, ctx.Err()
		}
		return skydiveToolCall{Tool: "none"}, nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	app := testApp(t)
	if err := app.SkydiveFinishUtterance("在搜索框输入你好"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("voice model call did not start")
	}
	if err := app.SkydiveHearPartial("打开设置"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "workers did not park")
	if dispatched.Load() != 0 {
		t.Fatalf("interrupted voice dispatched %d", dispatched.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("partial takeover queued a wake for the same sentence")
	}
}

func TestSkydiveVoiceEmitsRoundStartedBeforeToken(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveRT.mu.Lock()
	skydiveRT.app = app
	skydiveRT.mu.Unlock()
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "点了按钮"}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked e1 via ref" }
	if err := app.SkydiveFinishUtterance("点击按钮"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return log.count("ai-assistant-token") == 1 && skydiveIdleForTest() }, "voice did not emit the token")
	roundAt, tokenAt := -1, -1
	for i, ev := range log.names {
		if ev == "ai-assistant-foreground-round-started" && roundAt < 0 {
			roundAt = i
		}
		if ev == "ai-assistant-token" && tokenAt < 0 {
			tokenAt = i
		}
	}
	if roundAt < 0 || tokenAt <= roundAt {
		t.Fatalf("events=%v", log.names)
	}
	var started map[string]any
	if err := json.Unmarshal([]byte(log.all("ai-assistant-foreground-round-started")[0]), &started); err != nil {
		t.Fatal(err)
	}
	if started["display_text"] != "Skydive" {
		t.Fatalf("round=%v", started)
	}
}

func TestSkydiveEmptyModelConfigCountsAsFailure(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig { return corelib.MaclawLLMConfig{} }
	app := testApp(t)
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
	skydiveRT.mu.Lock()
	failures := skydiveRT.modelFailures
	skydiveRT.mu.Unlock()
	if failures != 1 {
		t.Fatalf("unconfigured model was not counted as a failure: %d", failures)
	}
	if _, err := skydiveAskModelProd(context.Background(), &App{}, "p", "o", "", 0, 0); !errors.Is(err, errSkydiveModelNotConfigured) {
		t.Fatalf("askModel error=%v want %v", err, errSkydiveModelNotConfigured)
	}
	if _, err := skydiveAskTextModelProd(context.Background(), &App{}, "p", "o", "", 0, 0); !errors.Is(err, errSkydiveModelNotConfigured) {
		t.Fatalf("askTextModel error=%v want %v", err, errSkydiveModelNotConfigured)
	}
}

func TestSkydiveImageSizeMismatchRecordsReasonAndStillAnswersText(t *testing.T) {
	msgs, drop := skydiveModelMessages("system prompt", "屏幕观察", "not-a-real-image", 0, 0)
	if drop != "size_mismatch" {
		t.Fatalf("drop=%q want size_mismatch", drop)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages=%d want 2", len(msgs))
	}
	user, ok := msgs[1].(map[string]string)
	if !ok || !strings.Contains(user["content"], "屏幕观察") {
		t.Fatalf("text answer missing: %v", msgs[1])
	}
	msgs2, drop2 := skydiveModelMessages("system prompt", "屏幕观察", "not-a-real-image", 100, 100)
	if drop2 != "vision_disabled" {
		t.Fatalf("drop=%q want vision_disabled", drop2)
	}
	if len(msgs2) != 2 {
		t.Fatalf("messages=%d want 2", len(msgs2))
	}
}

func TestSkydiveCaptionIsReadableAndClampsSay(t *testing.T) {
	long := strings.Repeat("很长的说明", 20)
	say := skydiveParseSay(" 第一行\n第二行 " + long)
	if strings.ContainsAny(say, "\r\n") {
		t.Fatalf("say kept a newline: %q", say)
	}
	if len([]rune(say)) > 40 {
		t.Fatalf("say not clamped: %d runes", len([]rune(say)))
	}
	if !strings.HasPrefix(say, "第一行 第二行") {
		t.Fatalf("say=%q", say)
	}
	call := skydiveParseAction(`{"tool":"computer_click","ref":"e3","say":"点开保存按钮"}`)
	if call.Say != "点开保存按钮" {
		t.Fatalf("parsed say=%q", call.Say)
	}
	if got := skydiveCaption(call); got != "点开保存按钮" {
		t.Fatalf("caption=%q want model say", got)
	}
	cases := []struct {
		call skydiveToolCall
		want string
	}{
		{skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e3"}}, "点击 e3"},
		{skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(10), "y": float64(20)}}, "点击 (10, 20)"},
		{skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}}, "输入文本"},
		{skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "按键 enter"},
		{skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"y": 3.0}}, "滚动"},
		{skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"title": "记事本"}}, "切换窗口：记事本"},
		{skydiveToolCall{Tool: "computer_drag", Args: map[string]interface{}{}}, "拖动"},
	}
	for _, tc := range cases {
		if got := skydiveCaption(tc.call); got != tc.want {
			t.Fatalf("caption(%s)=%q want %q", tc.call.Tool, got, tc.want)
		}
	}
}

func TestSkydiveFrameRingKeepsMetadataAndBounds(t *testing.T) {
	skydiveV6Arm(t)
	for i := 0; i < skydiveFrameKeep+8; i++ {
		skydiveRememberFrame(skydiveFrame{pixels: []byte{byte(i)}, source: "png"})
	}
	skydiveRT.mu.Lock()
	frames := append([]skydiveFrame(nil), skydiveRT.frames...)
	skydiveRT.mu.Unlock()
	if len(frames) != skydiveFrameKeep {
		t.Fatalf("frame ring kept %d want %d", len(frames), skydiveFrameKeep)
	}
	for i, fr := range frames {
		if fr.source != "png" || fr.at.IsZero() {
			t.Fatalf("frame %d lost metadata: source=%q at=%v", i, fr.source, fr.at)
		}
	}
	if _, err := testApp(t).SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.frames)
	skydiveRT.mu.Unlock()
	if n != 0 {
		t.Fatalf("disarm kept %d frames", n)
	}
}

func skydiveV6UniformGrid(v byte) []byte {
	return bytesRepeat(v, skydiveDiffGridW*skydiveDiffGridH)
}

func skydiveV6SetCells(grid []byte, cells ...[2]int) []byte {
	out := append([]byte(nil), grid...)
	for _, c := range cells {
		out[c[1]*skydiveDiffGridW+c[0]] = 255
	}
	return out
}

func TestSkydiveDiffIgnoresClockAndOverlayMasks(t *testing.T) {
	grid := skydiveV6UniformGrid(100)
	// Full-screen fallback: top clock strip and bottom taskbar are masked.
	full := computeruse.ScreenMeta{Width: 1920, Height: 1080, OriginX: 0, OriginY: 0}
	fullMask := skydiveBuildDiffMask(full, skydiveRect{}, false)
	if fullMask == nil || fullMask[0] != 0 {
		t.Fatalf("full-screen top strip was not masked: %v", fullMask[:4])
	}
	if fullMask[(skydiveDiffGridH-1)*skydiveDiffGridW] != 0 {
		t.Fatal("full-screen taskbar strip was not masked")
	}
	clockChanged := skydiveV6SetCells(grid, [2]int{1, 0}, [2]int{5, 0}, [2]int{20, 1})
	prev := skydiveFrame{pixels: grid, meta: full, mask: fullMask}
	next := skydiveFrame{pixels: clockChanged, meta: full, mask: fullMask}
	if wake, ratio, _ := skydiveDiffFrames(prev, next, time.Second, false, false); wake || ratio != 0 {
		t.Fatalf("clock change woke: wake=%v ratio=%v", wake, ratio)
	}
	taskbarChanged := skydiveV6SetCells(grid, [2]int{3, skydiveDiffGridH - 1}, [2]int{10, skydiveDiffGridH - 2})
	nextTaskbar := skydiveFrame{pixels: taskbarChanged, meta: full, mask: fullMask}
	if wake, _, _ := skydiveDiffFrames(prev, nextTaskbar, time.Second, false, false); wake {
		t.Fatal("taskbar change woke")
	}

	// Window crop: circle screen rect intersection is masked; the top content row
	// is not.
	crop := computeruse.ScreenMeta{Width: 800, Height: 600, OriginX: 100, OriginY: 100, CropTitle: "Notepad"}
	circle := skydiveRect{X: 100 + 400 - 24, Y: 100 + 300 - 24, W: 48, H: 48}
	cropMask := skydiveBuildDiffMask(crop, circle, true)
	cx := (400 * skydiveDiffGridW) / 800
	cy := (300 * skydiveDiffGridH) / 600
	if cropMask[cy*skydiveDiffGridW+cx] != 0 {
		t.Fatalf("circle cell (%d,%d) was not masked", cx, cy)
	}
	if cropMask[skydiveDiffGridW+1] != 1 {
		t.Fatalf("window top content cell was masked: mask=%d", cropMask[skydiveDiffGridW+1])
	}
	circleChanged := skydiveV6SetCells(grid, [2]int{cx, cy}, [2]int{cx + 1, cy})
	cropPrev := skydiveFrame{pixels: grid, meta: crop, mask: cropMask}
	cropNext := skydiveFrame{pixels: circleChanged, meta: crop, mask: cropMask}
	if wake, _, _ := skydiveDiffFrames(cropPrev, cropNext, time.Second, false, false); wake {
		t.Fatal("circle overlay change woke")
	}
}

func TestSkydiveDiffStillSeesWindowTopContentChange(t *testing.T) {
	grid := skydiveV6UniformGrid(100)
	crop := computeruse.ScreenMeta{Width: 800, Height: 600, OriginX: 100, OriginY: 100, CropTitle: "Browser"}
	mask := skydiveBuildDiffMask(crop, skydiveRect{}, false)
	// A browser address bar / first document line sits in the top rows below
	// the 8px margin. Changing a few of those cells must still wake.
	var cells [][2]int
	for gy := 1; gy <= 2; gy++ {
		for gx := 2; gx < 46; gx++ {
			cells = append(cells, [2]int{gx, gy})
		}
	}
	changed := skydiveV6SetCells(grid, cells...)
	prev := skydiveFrame{pixels: grid, meta: crop, mask: mask}
	next := skydiveFrame{pixels: changed, meta: crop, mask: mask}
	wake, ratio, rect := skydiveDiffFrames(prev, next, time.Second, false, false)
	if !wake {
		t.Fatalf("window top content change did not wake: ratio=%v", ratio)
	}
	if rect.H <= 0 || rect.W <= 0 {
		t.Fatalf("changed rect=%+v", rect)
	}
	if rect.Y < crop.OriginY {
		t.Fatalf("changed rect not in screen space: %+v", rect)
	}
}

func TestSkydiveDiffUsesLuminanceTolerance(t *testing.T) {
	prev := skydiveFrame{pixels: skydiveV6UniformGrid(100)}
	jitter := skydiveFrame{pixels: skydiveV6UniformGrid(101)}
	if wake, ratio, _ := skydiveDiffFrames(prev, jitter, time.Second, false, false); wake || ratio != 0 {
		t.Fatalf("±1 luminance jitter woke: wake=%v ratio=%v", wake, ratio)
	}
	prev16 := skydiveFrame{pixels: skydiveV6UniformGrid(100)}
	next16 := skydiveFrame{pixels: skydiveV6UniformGrid(116)}
	if wake, ratio, _ := skydiveDiffFrames(prev16, next16, time.Second, false, false); !wake || ratio < 0.99 {
		t.Fatalf("±16 luminance change did not wake: wake=%v ratio=%v", wake, ratio)
	}
}

func TestSkydiveLoopBacksOffWithoutFreshVoiceAndNoops(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	start := time.Now()
	skydiveNowFn = func() time.Time { return start.Add(time.Since(start)) }
	skydiveDiffTick = 10 * time.Millisecond
	var captures atomic.Int64
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		captures.Add(1)
		return skydiveFrame{pixels: skydiveV6UniformGrid(100)}, nil
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	// Without fresh speech the loop captures at the slowed cadence.
	time.Sleep(250 * time.Millisecond)
	if got := captures.Load(); got != 1 {
		t.Fatalf("no-voice captures=%d want 1 in 250ms (gap 400ms)", got)
	}
	// New speech restores full rate immediately.
	if err := app.SkydiveHearPartial("嗯"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := captures.Load(); got < 4 {
		t.Fatalf("fresh-voice captures=%d want >=4", got)
	}
	if got := skydiveLoopCaptureGap(120*time.Millisecond, 0, false); got != 400*time.Millisecond {
		t.Fatalf("no-voice gap=%v", got)
	}
	if got := skydiveLoopCaptureGap(120*time.Millisecond, 3, true); got != 800*time.Millisecond {
		t.Fatalf("backoff gap=%v", got)
	}
	if got := skydiveLoopCaptureGap(120*time.Millisecond, 6, true); got != time.Second {
		t.Fatalf("archive gap=%v", got)
	}
	// Raised threshold: 5% change clears the normal 3% line but not the 15% one.
	grid := skydiveV6UniformGrid(100)
	var cells [][2]int
	for gx := 0; gx < 4; gx++ {
		cells = append(cells, [2]int{gx, 5})
	}
	for gy := 0; gy < 37 && len(cells) < 115; gy++ {
		for gx := 0; gx < skydiveDiffGridW && len(cells) < 115; gx++ {
			if gy == 5 && gx < 4 {
				continue
			}
			cells = append(cells, [2]int{gx, gy})
		}
	}
	changed := skydiveV6SetCells(grid, cells[:100]...)
	prev := skydiveFrame{pixels: grid}
	next := skydiveFrame{pixels: changed}
	if wake, ratio, _ := skydiveDiffFrames(prev, next, time.Second, false, false); !wake || ratio < 0.03 {
		t.Fatalf("normal threshold: wake=%v ratio=%v", wake, ratio)
	}
	if wake, ratio, _ := skydiveDiffFrames(prev, next, time.Second, false, true); wake {
		t.Fatalf("raised threshold still woke: ratio=%v", ratio)
	}
}

func TestSkydiveTranscribePCMMatchesWAVAndDropsStaleReq(t *testing.T) {
	withSkydiveArmHooks(t)
	var got [][]byte
	skydiveTranscribeWAVFn = func(_ *App, wav []byte) (string, error) {
		got = append(got, append([]byte(nil), wav...))
		return "你好", nil
	}
	skydivePartialReqSeq.Store(0)
	pcm := make([]byte, 4)
	binary.LittleEndian.PutUint16(pcm[0:2], uint16(int16(0x4000)))
	binary.LittleEndian.PutUint16(pcm[2:4], uint16(int16(-0x4000)))
	b64 := base64.StdEncoding.EncodeToString(pcm)
	text, err := (&App{}).SkydiveTranscribePCM(b64, 16000, 1)
	if err != nil || text != "你好" {
		t.Fatalf("PCM transcribe text=%q err=%v", text, err)
	}
	if len(got) != 1 || len(got[0]) != 44+len(pcm) {
		t.Fatalf("wav calls=%d len=%d", len(got), len(got[0]))
	}
	if string(got[0][0:4]) != "RIFF" || string(got[0][8:12]) != "WAVE" {
		t.Fatalf("wav header=%q", got[0][:12])
	}
	if rate := binary.LittleEndian.Uint32(got[0][24:28]); rate != 16000 {
		t.Fatalf("wav sample rate=%d", rate)
	}
	if dataBytes := binary.LittleEndian.Uint32(got[0][40:44]); int(dataBytes) != len(pcm) {
		t.Fatalf("wav data bytes=%d", dataBytes)
	}
	if !bytes.Equal(got[0][44:], pcm) {
		t.Fatalf("wav pcm payload=%v want %v", got[0][44:], pcm)
	}
	// Header built here is the same layout the frontend WAV path uses: the
	// ASR pipeline sees identical PCM bytes for both paths.
	frontendWAV := append([]byte(nil), got[0]...)
	binary.LittleEndian.PutUint32(frontendWAV[24:28], 16000)
	if !bytes.Equal(frontendWAV[44:], got[0][44:]) {
		t.Fatal("frontend WAV payload diverged from PCM payload")
	}
	before := len(got)
	if text, err := (&App{}).SkydiveTranscribePCM(b64, 16000, 1); err != nil || text != "" || len(got) != before {
		t.Fatalf("stale reqId was not dropped: text=%q err=%v calls=%d", text, err, len(got))
	}
	if text, err := (&App{}).SkydiveTranscribePCM(b64, 16000, 2); err != nil || text != "你好" || len(got) != before+1 {
		t.Fatalf("new reqId was not accepted: text=%q err=%v calls=%d", text, err, len(got))
	}
	if _, err := (&App{}).SkydiveTranscribePCM("!!!", 16000, 3); err == nil {
		t.Fatal("bad base64 did not error")
	}
	if cfg := (&App{}).SkydivePartialConfig(); cfg["use_pcm"] != true || cfg["window_seconds"] != 6 {
		t.Fatalf("default config=%v", cfg)
	}
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_FULL", "1")
	if cfg := (&App{}).SkydivePartialConfig(); cfg["use_pcm"] != false || cfg["window_seconds"] != 0 {
		t.Fatalf("full-buffer rollback config=%v", cfg)
	}
}

type skydiveV6VADModel struct{}

func (skydiveV6VADModel) NewState() *vad.State { return &vad.State{} }

func (skydiveV6VADModel) Detect(pcm []float32, _ *vad.State) (float32, error) {
	if len(pcm) > 0 && pcm[0] > 0.5 {
		return 0.9, nil
	}
	return 0.1, nil
}

func TestSkydiveVADFrameSequenceFindsEndpoint(t *testing.T) {
	prev := skydiveVADLoad
	skydiveVADLoad = func() (skydiveVADModel, error) { return skydiveV6VADModel{}, nil }
	t.Cleanup(func() {
		skydiveVADLoad = prev
		skydiveResetVADStream()
	})
	stream, err := skydiveNewVADStream()
	if err != nil {
		t.Fatal(err)
	}
	speechFrame := func() []float32 {
		f := make([]float32, skydiveVADFrameSamples)
		f[0] = 1
		return f
	}
	silenceFrame := func() []float32 { return make([]float32, skydiveVADFrameSamples) }
	for i := 0; i < 2; i++ {
		if active, ended, err := stream.Feed(speechFrame(), 16000); err != nil || active || ended {
			t.Fatalf("frame %d active=%v ended=%v err=%v", i, active, ended, err)
		}
	}
	if active, ended, err := stream.Feed(speechFrame(), 16000); err != nil || !active || ended {
		t.Fatalf("speech did not start after 90ms: active=%v ended=%v err=%v", active, ended, err)
	}
	for i := 0; i < 12; i++ {
		if active, ended, err := stream.Feed(silenceFrame(), 16000); err != nil || !active || ended {
			t.Fatalf("silence frame %d active=%v ended=%v err=%v", i, active, ended, err)
		}
	}
	if active, ended, err := stream.Feed(silenceFrame(), 16000); err != nil || active || !ended {
		t.Fatalf("endpoint not reported after hangover: active=%v ended=%v err=%v", active, ended, err)
	}
	// A 48kHz chunk is resampled before framing: 3x 512 samples at 48k become
	// one 512-sample 16k frame.
	stream48, err := skydiveNewVADStream()
	if err != nil {
		t.Fatal(err)
	}
	chunk48 := make([]float32, skydiveVADFrameSamples*3)
	for i := range chunk48 {
		chunk48[i] = 1
	}
	for i := 0; i < 3; i++ {
		active, ended, err := stream48.Feed(chunk48, 48000)
		if err != nil || ended {
			t.Fatalf("48k frame %d active=%v ended=%v err=%v", i, active, ended, err)
		}
		if i == 2 && !active {
			t.Fatal("48k speech did not start after three frames")
		}
	}
	// Public binding streams base64 PCM16 chunks and reports an endpoint.
	pcm := make([]byte, skydiveVADFrameSamples*2)
	binary.LittleEndian.PutUint16(pcm[0:2], 0x7fff)
	b64 := base64.StdEncoding.EncodeToString(pcm)
	if _, err := (&App{}).SkydiveVADFeed("", 16000, true); err != nil {
		t.Fatalf("vad reset: %v", err)
	}
	active := false
	ended := false
	for i := 0; i < 3; i++ {
		res, err := (&App{}).SkydiveVADFeed(b64, 16000, false)
		if err != nil {
			t.Fatal(err)
		}
		active, _ = res["speech"].(bool)
	}
	if !active {
		t.Fatal("vad binding did not report speech")
	}
	silent := base64.StdEncoding.EncodeToString(make([]byte, skydiveVADFrameSamples*2))
	for i := 0; i < 13 && !ended; i++ {
		res, err := (&App{}).SkydiveVADFeed(silent, 16000, false)
		if err != nil {
			t.Fatal(err)
		}
		ended, _ = res["ended"].(bool)
	}
	if !ended {
		t.Fatal("vad binding did not report endpoint")
	}
}

func TestSkydiveArmPrewarmsASR(t *testing.T) {
	withSkydiveArmHooks(t)
	var called atomic.Int64
	skydivePrewarmASR = func(*App) { called.Add(1) }
	if _, err := (&App{}).SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if called.Load() != 1 {
		t.Fatalf("prewarm calls=%d want 1", called.Load())
	}
}

