package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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
	out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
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
			// A14 parks voice Enter keys for confirmation; use a plain key
			// so this case still exercises the dispatch-refusal path.
			args: map[string]interface{}{"key": "pagedown"},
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
			out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: tc.tool, Args: tc.args})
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
	out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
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
			out, ok, _ := skydiveCommitAction(beat, call)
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
	out, ok, _ := skydiveCommitAction(beat, call)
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
	for _, filler := range []string{"嗯", "啊？", "123", "Yeah.", "Yes.", "Ok.", "Okay.", "Yep.", "Yup.", "Right.", "那个"} {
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
	if !strings.Contains(p, "Skydive 桌面助手规则") || !strings.Contains(p, "操作者刚才说：在搜索框输入你好") {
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
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}}); !ok {
		t.Fatal("first voice action refused")
	}
	out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}})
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
	t.Run("partial_defers_while_voice_running", func(t *testing.T) {
		skydiveV6Arm(t)
		skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
		skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
		started := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int64
		skydiveAskModel = func(ctx context.Context, _ *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
					return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
				case <-ctx.Done():
					return skydiveToolCall{}, ctx.Err()
				}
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
		// Speculative partial must not kill an in-flight finalized voice call.
		if err := app.SkydiveHearPartial("打开设置"); err != nil {
			t.Fatal(err)
		}
		close(release)
		skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
		if dispatched.Load() != 1 {
			t.Fatalf("voice dispatched %d actions, want 1 (must survive speculative partial)", dispatched.Load())
		}
	})
	t.Run("disarm", func(t *testing.T) {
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
		if _, err := app.SkydiveDisarm(); err != nil {
			t.Fatal(err)
		}
		skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not stop")
		if dispatched.Load() != 0 {
			t.Fatalf("preempted voice dispatched %d actions", dispatched.Load())
		}
	})
}

func TestSkydiveVoiceStartsWhileOldPartialWorkerUnwinds(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var calls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		calls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRT.mu.Lock()
	epoch := skydiveRT.epoch
	// A partial worker from the just-finished sentence is still unwinding
	// (partialWorker=true) but has been superseded by the finish's partialGen
	// bump. It must not make the sentence-final voice decision exit early.
	skydiveRT.partialGen++
	skydiveRT.partialWorker = true
	skydiveRT.partialWorkerEpoch = epoch
	skydiveRT.partialHas = false
	skydiveRT.voiceRunning = true
	skydiveRT.voiceWorkerEpoch = epoch
	skydiveRT.voicePartialGen = skydiveRT.partialGen
	skydiveRT.mu.Unlock()
	defer func() {
		skydiveRT.mu.Lock()
		skydiveRT.partialWorker = false
		skydiveRT.voiceRunning = false
		skydiveRT.mu.Unlock()
	}()
	skydiveRunVoiceBeatImpl(app, epoch, "在搜索框输入你好")
	if calls.Load() != 1 {
		t.Fatalf("voice decision was dropped by the unwinding old partial worker: model calls=%d", calls.Load())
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
	// A real spoken command supersedes a stale pending diff-wake so it keeps
	// voice authority (type/key).
	skydiveMarkPendingWake(epoch, app)
	if err := app.SkydiveFinishUtterance("算3加2"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return voiceCalls.Load() == 1 && skydiveIdleForTest() }, "voice did not supersede stale pending wake")
	if asked.Load() != 0 {
		t.Fatalf("stale pending wake ran alongside voice: voice=%d asked=%d", voiceCalls.Load(), asked.Load())
	}
	// An empty finish still replays a pending wake.
	skydiveMarkPendingWake(epoch, app)
	if err := app.SkydiveFinishUtterance(""); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return asked.Load() == 1 && skydiveIdleForTest() }, "pending wake did not replay on empty finish")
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
	// Empty finish leaves pendingWake owned by the running wake.
	if err := app.SkydiveFinishUtterance(""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("empty finish while a wake runs still started voice: %d", voiceCalls.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("empty finish cleared the pending wake owned by the running wake")
	}
	// A real spoken command supersedes pendingWake so it keeps voice authority (type/key).
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return voiceCalls.Load() == 1 }, "real spoken command did not start voice over pending wake")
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
	// Empty/noise finish leaves pendingWake for the unwinding partial worker;
	// a real spoken command takes voice priority directly.
	if err := app.SkydiveFinishUtterance(""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if voiceCalls.Load() != 0 {
		t.Fatalf("empty finish with pending wake started voice: %d", voiceCalls.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("empty finish cleared the pending wake owned by the partial worker")
	}
	if err := app.SkydiveFinishUtterance("算3加2"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool { return voiceCalls.Load() == 1 }, "real spoken command did not start voice over stale pending wake")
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
	release := make(chan struct{})
	var calls atomic.Int64
	skydiveAskModel = func(ctx context.Context, _ *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
				return skydiveToolCall{Tool: "none"}, nil
			case <-ctx.Done():
				return skydiveToolCall{}, ctx.Err()
			}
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
	close(release)
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "workers did not park")
	if dispatched.Load() != 0 {
		t.Fatalf("voice dispatched %d", dispatched.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("deferred partial queued a wake for the same sentence")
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
	roundAt, tokenAt, responseAt := -1, -1, -1
	for i, ev := range log.names {
		if ev == "ai-assistant-foreground-round-started" && roundAt < 0 {
			roundAt = i
		}
		if ev == "ai-assistant-token" && tokenAt < 0 {
			tokenAt = i
		}
		if ev == "ai-assistant-response" && responseAt < 0 {
			responseAt = i
		}
	}
	if roundAt < 0 || tokenAt <= roundAt || responseAt <= tokenAt {
		t.Fatalf("events=%v", log.names)
	}
	var started, ended map[string]any
	if err := json.Unmarshal([]byte(log.all("ai-assistant-foreground-round-started")[0]), &started); err != nil {
		t.Fatal(err)
	}
	if started["display_text"] != "Skydive" {
		t.Fatalf("round=%v", started)
	}
	if err := json.Unmarshal([]byte(log.all("ai-assistant-response")[0]), &ended); err != nil {
		t.Fatal(err)
	}
	if ended["request_id"] != started["request_id"] || ended["session_key"] != started["session_key"] {
		t.Fatalf("started=%v ended=%v", started, ended)
	}
	skydiveRT.mu.Lock()
	leftover := skydiveRT.roundRequestID
	skydiveRT.mu.Unlock()
	if leftover != "" {
		t.Fatalf("roundRequestID leaked: %q", leftover)
	}
}

func TestSkydiveEarlyReturnClosesForegroundRound(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, app *App)
	}{
		{
			name: "voice_observe_refused",
			run: func(t *testing.T, app *App) {
				if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
					t.Fatal(err)
				}
				skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "voice worker did not finish")
			},
		},
		{
			name: "wake_observe_refused",
			run: func(t *testing.T, app *App) {
				skydiveRunWake(app)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			skydiveV6Arm(t)
			skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
			log := newSkydiveEventLog()
			app := &App{ctx: context.Background(), testEmit: log.emit}
			skydiveRT.mu.Lock()
			skydiveRT.app = app
			skydiveRT.mu.Unlock()
			skydiveObserveForWake = func(string) (string, string, int, int) { return "security window blocked", "", 0, 0 }
			tc.run(t, app)
			if log.count("ai-assistant-foreground-round-started") != 1 || log.count("ai-assistant-response") != 1 {
				t.Fatalf("events=%v", log.names)
			}
			var started, ended map[string]any
			if err := json.Unmarshal([]byte(log.all("ai-assistant-foreground-round-started")[0]), &started); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(log.all("ai-assistant-response")[0]), &ended); err != nil {
				t.Fatal(err)
			}
			if ended["request_id"] != started["request_id"] || ended["session_key"] != started["session_key"] {
				t.Fatalf("started=%v ended=%v", started, ended)
			}
			skydiveRT.mu.Lock()
			leftover := skydiveRT.roundRequestID
			skydiveRT.mu.Unlock()
			if leftover != "" {
				t.Fatalf("roundRequestID leaked: %q", leftover)
			}
		})
	}
}

func TestSkydiveArmDetachesFromCodingWorkbenchSession(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	h := &IMMessageHandler{app: app}
	app.imHandler = h

	codingDir := filepath.Join(t.TempDir(), "sdk-task")
	canonicalOwner := desktopUserID + ":" + codingDir
	panelKey := desktopUserID + ":" + filepath.ToSlash(codingDir)
	h.rearmStickyLocalCodingEnvironment(canonicalOwner, codingDir)

	st, err := app.SkydiveArm(panelKey, false)
	if err != nil {
		t.Fatal(err)
	}
	if st["session_key"] != desktopUserID {
		t.Fatalf("coding workbench session leaked into SkydiveArm: got %v want %q", st["session_key"], desktopUserID)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "点了按钮"}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	skydiveRunWake(app)

	for _, name := range []string{"ai-assistant-foreground-round-started", "ai-assistant-token", "ai-assistant-response"} {
		payloads := log.all(name)
		if len(payloads) == 0 {
			t.Fatalf("missing %s event: %v", name, log.names)
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(payloads[0]), &ev); err != nil {
			t.Fatal(err)
		}
		if ev["session_key"] != desktopUserID {
			t.Fatalf("%s targeted coding session %v instead of %q", name, ev["session_key"], desktopUserID)
		}
	}

	// ACP coding tabs must also stay isolated from Skydive bubbles.
	stACP, err := app.SkydiveArm(acpAssistantSessionOwnerPrefix+"codex-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if stACP["session_key"] != desktopUserID {
		t.Fatalf("ACP coding session leaked into SkydiveArm: got %v want %q", stACP["session_key"], desktopUserID)
	}

	// Re-arming onto a regular non-coding session still binds to it.
	st2, err := app.SkydiveArm("sess-regular", false)
	if err != nil {
		t.Fatal(err)
	}
	if st2["session_key"] != "sess-regular" {
		t.Fatalf("regular session_key=%v want sess-regular", st2["session_key"])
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
	if _, _, err := skydiveAskTextModelProd(context.Background(), &App{}, "p", "o", "", 0, 0); !errors.Is(err, errSkydiveModelNotConfigured) {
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
	for name, prompt := range map[string]string{
		"wake":    skydiveWakePrompt(),
		"voice":   skydiveVoicePrompt("打开设置"),
		"partial": skydivePartialPrompt(),
	} {
		// JSON prompts advertise the "say" field; DSL prompts use the
		// bare say verb (skydiveParseSay would keep literal quotes).
		if !strings.Contains(prompt, "\"say\"") && !strings.Contains(prompt, "say 后面跟") {
			t.Fatalf("%s prompt does not offer the optional say field", name)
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

func TestSkydiveLoopRecordsChangedRectInFrameMetadataAndDiag(t *testing.T) {
	skydiveV6Arm(t)
	base := skydiveV6UniformGrid(100)
	var cells [][2]int
	for gy := 10; gy < 16; gy++ {
		for gx := 20; gx < 36; gx++ {
			cells = append(cells, [2]int{gx, gy})
		}
	}
	prev := skydiveFrame{pixels: base}
	next := skydiveFrame{pixels: skydiveV6SetCells(base, cells...), source: "png"}
	wake, ratio, rect := skydiveRecordLoopFrameDiff(prev, next, time.Second, false, false)
	if !wake || ratio < skydiveIdleChange {
		t.Fatalf("diff did not wake: wake=%v ratio=%v", wake, ratio)
	}
	if rect.W < 16 || rect.H < 6 {
		t.Fatalf("changed rect=%+v (want at least 16x6 grid cells)", rect)
	}
	skydiveRT.mu.Lock()
	if len(skydiveRT.frames) == 0 {
		skydiveRT.mu.Unlock()
		t.Fatal("frame ring is empty")
	}
	last := skydiveRT.frames[len(skydiveRT.frames)-1]
	runtimeRect, runtimeRatio := skydiveRT.lastChangedRect, skydiveRT.lastDiffRatio
	diag := append([]skydiveDiagEntry(nil), skydiveRT.diagRing...)
	skydiveRT.mu.Unlock()
	if last.source != "png" || last.changed != rect || last.changedRatio != ratio {
		t.Fatalf("frame metadata lost diff: source=%q changed=%+v ratio=%v want rect=%+v ratio=%v",
			last.source, last.changed, last.changedRatio, rect, ratio)
	}
	if runtimeRect != rect || runtimeRatio != ratio {
		t.Fatalf("runtime diff memory=%+v/%v want %+v/%v", runtimeRect, runtimeRatio, rect, ratio)
	}
	if len(diag) == 0 || diag[len(diag)-1].Phase != "diff" {
		t.Fatalf("missing diff diagnostic entry: %+v", diag)
	}
	lastDiag := diag[len(diag)-1]
	if lastDiag.DiffRatio != ratio || lastDiag.ChangedRect != skydiveRectString(rect) || lastDiag.ChangedRect == "" {
		t.Fatalf("diff diagnostic entry=%+v want ratio=%v rect=%q", lastDiag, ratio, skydiveRectString(rect))
	}
	// Below the threshold the frame still records its comparison metadata and
	// no new diff diagnostic entry is written.
	small := skydiveFrame{pixels: skydiveV6SetCells(base, [2]int{20, 10}), source: "png"}
	wake2, ratio2, rect2 := skydiveRecordLoopFrameDiff(prev, small, time.Second, false, false)
	if wake2 {
		t.Fatalf("single-cell change woke: ratio=%v", ratio2)
	}
	skydiveRT.mu.Lock()
	last2 := skydiveRT.frames[len(skydiveRT.frames)-1]
	diagCount := len(skydiveRT.diagRing)
	skydiveRT.mu.Unlock()
	if last2.changed != rect2 || last2.changedRatio != ratio2 || last2.changedRatio == 0 {
		t.Fatalf("sub-threshold frame metadata=%+v/%v want rect=%+v ratio=%v",
			last2.changed, last2.changedRatio, rect2, ratio2)
	}
	if diagCount != len(diag) {
		t.Fatalf("sub-threshold diff wrote a diagnostic entry")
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

func TestSkydiveLoopDoesNotRecordDiffAfterDisarmDuringCapture(t *testing.T) {
	// A capture can take long enough for a disarm to land while it is in
	// flight (the field report showed a diff entry 0.43s after session_end).
	// The superseded loop must stop after the capture, not record a diff or
	// spawn a wake into the session that followed.
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	prevNoVoice := skydiveNoVoiceCaptureGap
	t.Cleanup(func() { skydiveNoVoiceCaptureGap = prevNoVoice })
	skydiveDiffTick = 5 * time.Millisecond
	skydiveIdleGap = time.Millisecond
	skydiveNoVoiceCaptureGap = time.Millisecond
	start := time.Now()
	skydiveNowFn = func() time.Time { return start.Add(time.Since(start)) }
	prevCapture := skydiveCaptureFrame
	t.Cleanup(func() { skydiveCaptureFrame = prevCapture })
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		n := calls.Add(1)
		if n == 2 {
			close(entered)
			<-release
			return skydiveFrame{pixels: skydiveV6UniformGrid(220)}, nil
		}
		return skydiveFrame{pixels: skydiveV6UniformGrid(100)}, nil
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("second capture never started")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	close(release)
	time.Sleep(60 * time.Millisecond)
	skydiveRT.mu.Lock()
	ratio := skydiveRT.lastDiffRatio
	diffEntries := 0
	for _, e := range skydiveRT.diagRing {
		if e.Phase == "diff" && e.DiffRatio > 0 {
			diffEntries++
		}
	}
	skydiveRT.mu.Unlock()
	if ratio != 0 || diffEntries != 0 {
		t.Fatalf("superseded loop recorded a diff after disarm: ratio=%v entries=%d", ratio, diffEntries)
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
	binary.LittleEndian.PutUint16(pcm[2:4], 0xc000)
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
	// A newer partial arriving while inference runs supersedes the in-flight
	// result: the older request returns "" instead of a stale transcript.
	var inFlight atomic.Int64
	skydivePartialReqSeq.Store(0)
	skydiveTranscribeWAVFn = func(*App, []byte) (string, error) {
		if inFlight.Add(1) == 1 {
			skydivePartialReqSeq.Add(1)
		}
		return "已经过期的结果", nil
	}
	if text, err := (&App{}).SkydiveTranscribePCM(b64, 16000, 1); err != nil || text != "" {
		t.Fatalf("superseded in-flight result was returned: text=%q err=%v", text, err)
	}
	skydiveTranscribeWAVFn = func(_ *App, wav []byte) (string, error) {
		got = append(got, append([]byte(nil), wav...))
		return "你好", nil
	}
	skydivePartialReqSeq.Store(0)
	if _, err := (&App{}).SkydiveTranscribePCM("!!!", 16000, 3); err == nil {
		t.Fatal("bad base64 did not error")
	}
	if cfg := (&App{}).SkydivePartialConfig(); cfg["use_pcm"] != true || cfg["window_seconds"] != 2 {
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

// ---- PR-7 B3: bounded decision memory ----

func TestSkydivePromptIncludesRecentBeatsWithinBudget(t *testing.T) {
	skydiveV6Arm(t)
	for i := 0; i < skydiveRecentBeatsMax+2; i++ {
		call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e" + strconv.Itoa(i)}}
		skydiveRecordBeatOutcome(skydiveSourceWake, "请把这份文档另存为到桌面然后关闭窗口", call, strings.Repeat("窗口标题很长的结果", 8), true)
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.recentBeats)
	skydiveRT.mu.Unlock()
	if n != skydiveRecentBeatsMax {
		t.Fatalf("recentBeats=%d want %d", n, skydiveRecentBeatsMax)
	}
	block := skydiveRecentBeatsPrompt()
	if block == "" {
		t.Fatal("empty recent beats block")
	}
	if got := utf8.RuneCountInString(block); got > skydiveRecentBeatsPromptRunes {
		t.Fatalf("block=%d runes over budget %d", got, skydiveRecentBeatsPromptRunes)
	}
	if lines := strings.Count(block, "\n"); lines > skydiveRecentBeatsMax+1 {
		t.Fatalf("block has too many lines: %d", lines)
	}
	for name, prompt := range map[string]string{
		"wake":    skydiveWakePrompt(),
		"voice":   skydiveVoicePrompt("打开设置"),
		"partial": skydivePartialPrompt(),
	} {
		if !strings.Contains(prompt, "最近几步") || !strings.Contains(prompt, block) {
			t.Fatalf("%s prompt missing recent beats block", name)
		}
	}
}

func TestSkydiveRepeatedFailedActionRefused(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "computer_click: refused, target missing"
	}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e9"}}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); ok {
		t.Fatal("first failed attempt counted as success")
	}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); ok {
		t.Fatal("second failed attempt counted as success")
	}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); ok {
		t.Fatal("third attempt was not refused")
	}
	if dispatched.Load() != 2 {
		t.Fatalf("dispatched=%d want 2", dispatched.Load())
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonRepeatFailed {
		t.Fatalf("reason=%v want %s", got, skydiveReasonRepeatFailed)
	}
}

func TestSkydiveFailedAttemptThenSuccessClearsFailureCount(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		if dispatched.Add(1) == 1 {
			return "computer_click: refused, target missing"
		}
		return "clicked e9 via ref"
	}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e9"}}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); ok {
		t.Fatal("first failed attempt counted as success")
	}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); !ok {
		t.Fatal("a single failed attempt blocked the retry")
	}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); ok {
		t.Fatal("a succeeded action was dispatched twice")
	}
	if dispatched.Load() != 2 {
		t.Fatalf("dispatched=%d want 2", dispatched.Load())
	}
	skydiveRT.mu.Lock()
	failed := skydiveRT.failedSigs[skydiveActionSig(call)]
	sigs := len(skydiveRT.recentSigs)
	skydiveRT.mu.Unlock()
	if failed != 0 || sigs != 1 {
		t.Fatalf("success did not reset failure bookkeeping: failed=%d recentSigs=%d", failed, sigs)
	}
}

func TestSkydiveDisarmClearsRecentBeats(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked e1 via ref" }
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceWake), call); !ok {
		t.Fatal("commit failed")
	}
	skydiveRT.mu.Lock()
	beats, sigs := len(skydiveRT.recentBeats), len(skydiveRT.recentSigs)
	skydiveRT.mu.Unlock()
	if beats == 0 || sigs == 0 {
		t.Fatalf("memory not recorded: beats=%d sigs=%d", beats, sigs)
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if len(skydiveRT.recentBeats) != 0 || len(skydiveRT.recentSigs) != 0 || len(skydiveRT.failedSigs) != 0 {
		t.Fatalf("disarm left memory: beats=%d sigs=%d failed=%d",
			len(skydiveRT.recentBeats), len(skydiveRT.recentSigs), len(skydiveRT.failedSigs))
	}
}

func TestSkydiveRecentBeatsExcludeRawScreenText(t *testing.T) {
	app := skydiveV6Arm(t)
	const screenSecret = "屏幕机密文本-7721"
	skydiveObserveForWake = func(string) (string, string, int, int) { return screenSecret, "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	// Handler output can carry a window title or element label; even then it
	// must not be copied into the bounded memory, prompts or escalation text.
	skydiveToolDispatch = func(skydiveToolCall) string {
		return "clicked e1 via ref\n窗口标题：" + screenSecret
	}
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not finish")
	skydiveRT.mu.Lock()
	beats := append([]skydiveBeatRecord(nil), skydiveRT.recentBeats...)
	skydiveRT.mu.Unlock()
	rawBeats, _ := json.Marshal(beats)
	rawDiag, _ := json.Marshal(app.SkydiveDiagnostics())
	prompt := skydiveWakePrompt()
	all := string(rawBeats) + prompt + string(rawDiag) + skydiveEscalationText("请接手")
	if strings.Contains(all, screenSecret) {
		t.Fatalf("screen text leaked into memory/prompt/diagnostics: %s", all)
	}
	if len(beats) != 1 || !strings.Contains(prompt, "最近几步") {
		t.Fatalf("memory missing after wake: beats=%d", len(beats))
	}
}

func TestSkydiveRecentBeatsExcludeTypedText(t *testing.T) {
	app := skydiveV6Arm(t)
	const typed = "hunter2-password"
	skydiveToolDispatch = func(skydiveToolCall) string {
		return "typed e1 via ref\n" + typed
	}
	call := skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": typed}}
	if _, ok, _ := skydiveCommitAction(skydiveTestBeat(t, skydiveSourceVoice), call); !ok {
		t.Fatal("type commit failed")
	}
	skydiveRT.mu.Lock()
	beats := append([]skydiveBeatRecord(nil), skydiveRT.recentBeats...)
	skydiveRT.mu.Unlock()
	if len(beats) != 1 || beats[0].TextLen != utf8.RuneCountInString(typed) || beats[0].ArgKeys != "text" {
		t.Fatalf("beat=%+v", beats)
	}
	rawBeats, _ := json.Marshal(beats)
	rawDiag, _ := json.Marshal(app.SkydiveDiagnostics())
	all := string(rawBeats) + skydiveRecentBeatsPrompt() + skydiveVoicePrompt("") + skydiveWakePrompt() + string(rawDiag)
	if strings.Contains(all, typed) {
		t.Fatalf("typed text leaked: %s", all)
	}
	entries, _ := app.SkydiveDiagnostics()["entries"].([]map[string]any)
	found := false
	for _, e := range entries {
		if e["phase"] == "commit" {
			found = true
			if e["arg_hash"] != "" {
				t.Fatalf("text argument was hashed: %v", e["arg_hash"])
			}
			if e["arg_keys"] == nil {
				t.Fatalf("commit entry missing arg keys: %v", e)
			}
		}
	}
	if !found {
		t.Fatal("no commit diagnostic entry")
	}
}

// ---- PR-8 C1: structured check ----

func TestSkydiveCheckParsesStructuredVerdicts(t *testing.T) {
	cases := []struct {
		name                string
		raw                 string
		ok                  bool
		done, cont, contSet bool
		escalate            bool
		say, reason         string
	}{
		{"done", `{"done":true,"continue":false,"next":"无","escalate":false,"say":"完成了"}`, true, true, false, true, false, "完成了", ""},
		{"continue", `{"done":false,"continue":true,"next":"点保存","escalate":false}`, true, false, true, true, false, "", ""},
		{"fenced", "```json\n{\"done\": true, \"continue\": false, \"say\": \"好了\"}\n```", true, true, false, true, false, "好了", ""},
		{"loose", `{"done":"是","continue":"否","say":"可以了"}`, true, true, false, true, false, "可以了", ""},
		{"numbers", `{"done":0,"continue":1,"escalate":"true","reason":"需要确认"}`, true, false, true, true, true, "", "需要确认"},
		{"missing", `{}`, true, false, false, false, false, "", ""},
		{"nonjson", "我觉得还没好", false, false, false, false, false, "", ""},
		{"english", `{"done": false, "continue": true, "say": "click save"}`, true, false, true, true, false, "click save", ""},
		{"alias_should_continue", `{"should_continue":true}`, true, false, true, true, false, "", ""},
		{"alias_need_continue", `{"need_continue":false}`, true, false, false, true, false, "", ""},
		{"alias_continue_precedence", `{"continue":false,"should_continue":true}`, true, false, false, true, false, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, ok := parseSkydiveCheck(tc.raw)
			if ok != tc.ok || v.Done != tc.done || v.Continue != tc.cont || v.ContinueSet != tc.contSet ||
				v.Escalate != tc.escalate || v.Say != tc.say || v.Reason != tc.reason {
				t.Fatalf("verdict=%+v ok=%v", v, ok)
			}
		})
	}
}

func TestSkydiveCheckNextAliases(t *testing.T) {
	if v, ok := parseSkydiveCheck(`{"next_action_plan":"点保存"}`); !ok || v.Next != "点保存" {
		t.Fatalf("next_action_plan alias: %+v ok=%v", v, ok)
	}
	if v, ok := parseSkydiveCheck(`{"next_step":"按回车","next":"canonical"}`); !ok || v.Next != "canonical" {
		t.Fatalf("next precedence: %+v ok=%v", v, ok)
	}
}

func TestSkydiveReasoningOnlyCheckContinuesWithoutDisarming(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return "", true, nil
	}
	skydiveAskCheck(app, skydiveTestBeat(t, skydiveSourceWake), "seen", "", 0, 0)
	if !skydiveArmed() {
		t.Fatal("reasoning-only check answer disarmed the session")
	}
	entries, _ := app.SkydiveDiagnostics()["entries"].([]map[string]any)
	found := false
	for _, e := range entries {
		if e["phase"] == "check" && e["check_verdict"] == "continue_reasoning_only" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reasoning-only check answer left no diagnostic: %v", entries)
	}
}

func TestSkydiveCheckFailureCountsTowardBackoff(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return "", false, errors.New("check boom")
	}
	beat := skydiveTestBeat(t, skydiveSourceWake)
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveRT.mu.Lock()
	failures := skydiveRT.modelFailures
	backoff := skydiveRT.backoffUntil
	skydiveRT.mu.Unlock()
	if failures != 1 || !backoff.IsZero() {
		t.Fatalf("after one check failure: failures=%d backoff=%v", failures, backoff)
	}
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	if !skydiveBackoffBlocked() {
		t.Fatal("third check failure did not enter backoff")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonBackoff {
		t.Fatalf("reason=%v want backoff", got)
	}
}

func TestSkydiveCheckSuccessResetsConsecutiveFailures(t *testing.T) {
	app := skydiveV6Arm(t)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	fail := true
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		if fail {
			return "", false, errors.New("check boom")
		}
		return `{"done":false,"continue":true,"next":"继续","escalate":false,"say":"还没完"}`, false, nil
	}
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveRT.mu.Lock()
	failures := skydiveRT.modelFailures
	skydiveRT.mu.Unlock()
	if failures != 1 {
		t.Fatalf("after first check failure: failures=%d want 1", failures)
	}
	fail = false
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveRT.mu.Lock()
	failures = skydiveRT.modelFailures
	backoff := skydiveRT.backoffUntil
	skydiveRT.mu.Unlock()
	if failures != 0 || !backoff.IsZero() {
		t.Fatalf("after a successful check: failures=%d backoff=%v, want reset", failures, backoff)
	}
	fail = true
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveAskCheck(app, beat, "seen", "", 0, 0)
	skydiveRT.mu.Lock()
	failures = skydiveRT.modelFailures
	skydiveRT.mu.Unlock()
	if failures != 2 {
		t.Fatalf("after reset and two more failures: failures=%d want 2", failures)
	}
	if skydiveBackoffBlocked() {
		t.Fatal("two failures after reset must not reach the three-failure backoff")
	}
}

func TestSkydiveConsumeCheckIgnoresStaleAnswerAfterCancel(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	actorGen := skydiveRT.actorGen
	observeGen := skydiveRT.observeGen
	skydiveRT.mu.Unlock()
	var sent atomic.Int64
	skydiveSendAssistantMessage = func(*App, string, string) error {
		sent.Add(1)
		return nil
	}
	// A cancel-mark phrase cancels the in-flight actor before its check
	// answer is consumed.
	_ = app.SkydiveHearPartial("取消")
	if !skydiveArmed() {
		t.Fatal("cancel phrase disarmed skydive")
	}
	skydiveConsumeCheck(app, `{"done":true,"continue":false,"say":"已经保存"}`, false, actorGen, observeGen)
	if !skydiveArmed() {
		t.Fatal("stale done check answer disarmed the live session")
	}
	if got := skydiveStatusSnapshot()["reason"]; got == skydiveReasonDone {
		t.Fatalf("stale done answer set reason=%v", got)
	}
	skydiveConsumeCheck(app, `{"escalate":true,"say":"交给你","reason":"需要确认"}`, false, actorGen, observeGen)
	if sent.Load() != 0 {
		t.Fatalf("stale escalate answer handed back %d turns", sent.Load())
	}
	if !skydiveArmed() {
		t.Fatal("stale escalate answer disarmed the live session")
	}
}

func TestSkydiveEmptyCheckAnswerRecordsDiagnosticWithoutDisarming(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return "   ", false, nil
	}
	skydiveAskCheck(app, skydiveTestBeat(t, skydiveSourceWake), "seen", "", 0, 0)
	if !skydiveArmed() {
		t.Fatal("empty check answer disarmed the session")
	}
	entries, _ := app.SkydiveDiagnostics()["entries"].([]map[string]any)
	found := false
	for _, e := range entries {
		if e["phase"] == "check" && e["check_verdict"] == "empty" {
			found = true
		}
	}
	if !found {
		t.Fatalf("empty check answer left no diagnostic: %v", entries)
	}
}

func TestSkydiveCheckPromptCarriesRecentBeats(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveRecordBeatOutcome(
		skydiveSourceWake,
		"保存文档",
		skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}},
		"clicked e1 via ref",
		true,
	)
	var gotPrompt string
	skydiveAskTextModel = func(_ context.Context, _ *App, prompt, _ string, _ string, _, _ int) (string, bool, error) {
		gotPrompt = prompt
		return `{"done":false,"continue":true,"next":"继续","escalate":false,"say":"还没完"}`, false, nil
	}
	skydiveAskCheck(app, skydiveTestBeat(t, skydiveSourceWake), "seen", "", 0, 0)
	if !strings.Contains(gotPrompt, `"done"`) || !strings.Contains(gotPrompt, `"continue"`) {
		t.Fatalf("check prompt lost JSON contract: %q", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "最近几步") || !strings.Contains(gotPrompt, "computer_click") || !strings.Contains(gotPrompt, "成功") {
		t.Fatalf("check prompt missing recent beats summary: %q", gotPrompt)
	}
}

func TestSkydiveCheckShowsSayBubbleAndDisarmsOnDone(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	var clicks atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks.Add(1)
		return "clicked"
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true}, nil
	}
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return `{"done":true,"continue":false,"next":"无","escalate":false,"say":"已经保存"}`, false, nil
	}
	if _, err := app.SkydiveArm("sess-c1", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	if clicks.Load() != 0 {
		t.Fatalf("check clicked: %d", clicks.Load())
	}
	if !skydiveArmed() {
		t.Fatal("done check disarmed skydive instead of staying ready for next voice command")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonDone {
		t.Fatalf("reason=%v want done", got)
	}
	token := log.last("ai-assistant-token")
	if !strings.Contains(token, "Skydive 核对：已经保存") {
		t.Fatalf("check bubble=%q", token)
	}
}

// ---- PR-9 C2: escalate hand-back ----

func TestSkydiveEscalatePostsOneUserTurnAndDisarms(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	skydiveRT.sessionKey = "desktop-user:D:/proj"
	skydiveRT.mu.Unlock()
	type sentMsg struct{ key, text string }
	sent := make(chan sentMsg, 4)
	skydiveSendAssistantMessage = func(_ *App, key, text string) error {
		sent <- sentMsg{key, text}
		return nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	var modelCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "escalate", Reason: "需要确认付款", Say: "交给你确认"}, nil
	}
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, func() bool { return len(sent) == 1 }, "escalation not sent")
	msg := <-sent
	if !strings.Contains(msg.text, "Skydive 需要你接手：需要确认付款") {
		t.Fatalf("escalation text=%q", msg.text)
	}
	if msg.key != "desktop-user:D:/proj" {
		t.Fatalf("session key=%q", msg.key)
	}
	if skydiveArmed() {
		t.Fatal("escalate did not disarm")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonEscalated {
		t.Fatalf("reason=%v want escalated", got)
	}
	if dispatched.Load() != 0 {
		t.Fatal("escalate clicked")
	}
	if modelCalls.Load() != 1 {
		t.Fatalf("modelCalls=%d", modelCalls.Load())
	}
	skydiveRunWake(app)
	time.Sleep(10 * time.Millisecond)
	if modelCalls.Load() != 1 || len(sent) != 0 {
		t.Fatalf("second wake after escalate ran: model=%d sent=%d", modelCalls.Load(), len(sent))
	}
}

func TestSkydiveEscalateKeepsRecentActionsInHandoff(t *testing.T) {
	app := skydiveV6Arm(t)
	sent := make(chan string, 2)
	skydiveSendAssistantMessage = func(_ *App, _, text string) error {
		sent <- text
		return nil
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "escalate", Reason: "需要人工确认"}, nil
	}
	skydiveRecordBeatOutcome(
		skydiveSourceWake,
		"打开设置",
		skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}},
		"clicked e1",
		true,
	)
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, func() bool { return len(sent) == 1 }, "escalation not sent")
	text := <-sent
	if !strings.Contains(text, "最近动作") || !strings.Contains(text, "computer_click") || !strings.Contains(text, "成功") {
		t.Fatalf("handoff lost recent actions: %q", text)
	}
	if !strings.Contains(text, "当前前台窗口：Notepad") {
		t.Fatalf("handoff lost foreground title: %q", text)
	}
	if skydiveArmed() {
		t.Fatal("escalate did not disarm")
	}
}

func TestSkydiveEscalateRedactsSecretsAndNeverClicks(t *testing.T) {
	app := skydiveV6Arm(t)
	sent := make(chan string, 2)
	skydiveSendAssistantMessage = func(_ *App, _, text string) error {
		sent <- text
		return nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "escalate", Reason: "需要登录 api_key=sk-live-SECRET-1234567890"}, nil
	}
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, func() bool { return len(sent) == 1 }, "escalation not sent")
	text := <-sent
	if strings.Contains(text, "SECRET-1234567890") {
		t.Fatalf("secret leaked: %q", text)
	}
	if !strings.Contains(text, "api_key=***") {
		t.Fatalf("credential not masked in place: %q", text)
	}
	if dispatched.Load() != 0 {
		t.Fatal("escalate clicked")
	}
	if skydiveArmed() {
		t.Fatal("escalate left skydive armed")
	}
}

func TestSkydivePartialCannotEscalate(t *testing.T) {
	app := skydiveV6Arm(t)
	var sent, dispatched atomic.Int64
	skydiveSendAssistantMessage = func(*App, string, string) error {
		sent.Add(1)
		return nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "escalate", Reason: "需要接手"}, nil
	}
	if err := app.SkydiveHearPartial("帮我处理这个"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial worker did not finish")
	if sent.Load() != 0 || dispatched.Load() != 0 {
		t.Fatalf("partial escalated: sent=%d dispatched=%d", sent.Load(), dispatched.Load())
	}
	if !skydiveArmed() {
		t.Fatal("partial escalate disarmed")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonWhitelist {
		t.Fatalf("reason=%v want whitelist_denied", got)
	}
}

func TestSkydiveEscalateDisarmsBeforeSendingAndRunsAsync(t *testing.T) {
	app := skydiveV6Arm(t)
	entered := make(chan bool, 1)
	release := make(chan struct{})
	finished := make(chan struct{})
	skydiveSendAssistantMessage = func(*App, string, string) error {
		entered <- skydiveArmed()
		<-release
		close(finished)
		return nil
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "escalate", Reason: "接手"}, nil
	}
	skydiveRunWake(app)
	select {
	case armed := <-entered:
		if armed {
			t.Fatal("escalation sent before disarming")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("escalation was not sent")
	}
	select {
	case <-finished:
		t.Fatal("escalation send completed synchronously")
	default:
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("escalation send did not finish after release")
	}
}

func TestSkydiveEscalateSendFailureToastsWithoutRetry(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	var sends atomic.Int64
	skydiveSendAssistantMessage = func(*App, string, string) error {
		sends.Add(1)
		return errors.New("assistant busy")
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "escalate", Reason: "需要确认"}, nil
	}
	if _, err := app.SkydiveArm("sess-esc-fail", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, func() bool {
		return log.hasContaining("show-toast", "没能把问题交给助手")
	}, "escalation failure toast missing")
	time.Sleep(20 * time.Millisecond)
	if sends.Load() != 1 {
		t.Fatalf("failed escalation retried: sends=%d want 1", sends.Load())
	}
	if skydiveArmed() {
		t.Fatal("failed escalation left skydive armed")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonEscalated {
		t.Fatalf("reason=%v want %s", got, skydiveReasonEscalated)
	}
}

func TestSkydivePartialActionEmitsCaptionToken(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e7"}, Say: "点保存"}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked e7 via ref" }
	if _, err := app.SkydiveArm("sess-partial-cap", false); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveHearPartial("打开保存按钮"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial worker did not finish")
	tokens := log.all("ai-assistant-token")
	if len(tokens) == 0 {
		t.Fatal("partial action emitted no caption token")
	}
	last := log.last("ai-assistant-token")
	if !strings.Contains(last, "点保存") {
		t.Fatalf("partial caption token=%q want say caption", last)
	}
	if !strings.Contains(last, "\"request_id\":\"skydive-") {
		t.Fatalf("partial caption token lacks skydive request id: %q", last)
	}
}

// ---- PR-10 C3: diagnostic ring ----

func TestSkydiveDiagnosticsRingBoundsAndDefaultNoDirectory(t *testing.T) {
	withSkydiveArmHooks(t)
	dir := filepath.Join(t.TempDir(), "skydive-diag")
	t.Setenv("MACLAW_SKYDIVE_DIAG_DIR", "")
	for i := 0; i < 100; i++ {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "test", Tool: "t" + strconv.Itoa(i)})
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("default diag created a directory: %v", err)
	}
	diag := (&App{}).SkydiveDiagnostics()
	if diag["capacity"] != skydiveDiagRingMax || diag["count"] != skydiveDiagRingMax {
		t.Fatalf("diag shape=%v", diag)
	}
	entries, _ := diag["entries"].([]map[string]any)
	if len(entries) != skydiveDiagRingMax {
		t.Fatalf("entries=%d", len(entries))
	}
	if entries[0]["tool"] != "t36" || entries[len(entries)-1]["tool"] != "t99" {
		t.Fatalf("eviction order: first=%v last=%v", entries[0]["tool"], entries[len(entries)-1]["tool"])
	}
	t.Setenv("MACLAW_SKYDIVE_DIAG_DIR", dir)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "test", Tool: "file"})
	raw, err := os.ReadFile(filepath.Join(dir, "skydive-diag.jsonl"))
	if err != nil {
		t.Fatalf("opt-in jsonl missing: %v", err)
	}
	if !strings.Contains(string(raw), `"tool":"file"`) {
		t.Fatalf("jsonl=%q", raw)
	}
}

func TestSkydiveDiagnosticsRingConcurrentSafe(t *testing.T) {
	withSkydiveArmHooks(t)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				skydiveDiagRecord(skydiveDiagEntry{Phase: "concurrent", ModelMs: int64(w*100 + i)})
				_ = (&App{}).SkydiveDiagnostics()
			}
		}(w)
	}
	wg.Wait()
	if got := (&App{}).SkydiveDiagnostics()["count"]; got != skydiveDiagRingMax {
		t.Fatalf("count=%v want %d", got, skydiveDiagRingMax)
	}
}

func TestSkydiveDiagnosticsExposesLatestFrameMetadataWithoutPixels(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	skydiveRT.frames = nil
	skydiveRT.mu.Unlock()
	skydiveRememberFrame(skydiveFrame{
		pixels:       []byte{7, 8, 9},
		source:       "thumb",
		changed:      skydiveRect{X: 1, Y: 2, W: 3, H: 4},
		changedRatio: 0.25,
	})
	diag := (&App{}).SkydiveDiagnostics()
	latest, ok := diag["latest_frame"].(map[string]any)
	if !ok {
		t.Fatalf("latest_frame missing from diagnostics: %v", diag)
	}
	if latest["source"] != "thumb" || latest["changed_rect"] != "1,2,3,4" ||
		latest["changed_ratio"] != 0.25 || latest["frame_count"] != 1 {
		t.Fatalf("latest_frame=%v", latest)
	}
	raw, _ := json.Marshal(diag)
	if strings.Contains(string(raw), "pixels") || strings.Contains(string(raw), "BwgJ") {
		t.Fatalf("latest_frame leaked pixels: %s", raw)
	}
}

func TestSkydiveDiagnosticsSurviveArmAndDisarm(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveDiagRecord(skydiveDiagEntry{Phase: "test", Reason: "keep"})
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	// Disarm appends its own session_end entry (M5); the point of this
	// test is that the ring is not cleared, so the pre-disarm entry
	// must survive alongside it.
	entries, _ := app.SkydiveDiagnostics()["entries"].([]map[string]any)
	if len(entries) < 2 {
		t.Fatalf("disarm cleared diagnostics: entries=%d", len(entries))
	}
	found := false
	for _, e := range entries {
		if e["phase"] == "test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("pre-disarm entry lost after disarm: %v", entries)
	}
	if _, err := app.SkydiveArm("sess-again", false); err != nil {
		t.Fatal(err)
	}
	entries, _ = app.SkydiveDiagnostics()["entries"].([]map[string]any)
	if len(entries) < 2 {
		t.Fatalf("arm cleared diagnostics: entries=%d", len(entries))
	}
}

// ---- PR-11 C4a: stop phrases and soft pause ----

func TestSkydiveStopPhraseInterceptedInHearAndCancelsPendingWake(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	epoch := skydiveRT.epoch
	skydiveRT.pendingWake = true
	skydiveRT.mu.Unlock()
	_, actx, cancel := skydiveBeginActor(epoch)
	defer cancel()
	var modelCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := app.SkydiveHearPartial("停止。"); err != nil {
		t.Fatal(err)
	}
	if skydiveArmed() {
		t.Fatal("stop phrase did not disarm")
	}
	skydiveRT.mu.Lock()
	pending := skydiveRT.pendingWake
	skydiveRT.mu.Unlock()
	if pending {
		t.Fatal("stop phrase left pendingWake")
	}
	if actx.Err() == nil {
		t.Fatal("stop phrase did not cancel the actor")
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("stop phrase called model %d times", modelCalls.Load())
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonDisarmed {
		t.Fatalf("reason=%v want disarmed", got)
	}

	app2 := skydiveV6Arm(t)
	var voiceCalls atomic.Int64
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	if err := app2.SkydiveFinishUtterance("stop"); err != nil {
		t.Fatal(err)
	}
	if skydiveArmed() || voiceCalls.Load() != 0 {
		t.Fatalf("finish stop: armed=%v voice=%d", skydiveArmed(), voiceCalls.Load())
	}

	// A longer sentence containing a stop word must not disarm.
	app3 := skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := app3.SkydiveHearPartial("停止滚动"); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() {
		t.Fatal("sentence containing a stop word disarmed skydive")
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial worker did not finish")
}

func TestSkydiveCancelMarkPhraseClearsMarkStaysArmed(t *testing.T) {
	app := skydiveV6Arm(t)
	var modelCalls, hides atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveHideCircle = func() { hides.Add(1) }
	skydivePreviewClick(120, 240)
	if !skydiveCircleIsPlaced() {
		t.Fatal("preview did not place the circle")
	}
	if err := app.SkydiveHearPartial("取消"); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() {
		t.Fatal("cancel-mark phrase disarmed skydive")
	}
	if skydiveCircleIsPlaced() || hides.Load() == 0 {
		t.Fatalf("cancel-mark did not clear the mark: placed=%v hides=%d", skydiveCircleIsPlaced(), hides.Load())
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("cancel-mark called model %d times", modelCalls.Load())
	}
	skydivePreviewClick(10, 20)
	if err := app.SkydiveFinishUtterance("清除标注。"); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() || skydiveCircleIsPlaced() || modelCalls.Load() != 0 {
		t.Fatalf("finish cancel-mark: armed=%v placed=%v model=%d", skydiveArmed(), skydiveCircleIsPlaced(), modelCalls.Load())
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "cancel-mark left a worker running")
}

func TestSkydivePausePreservesMicAndStatusShape(t *testing.T) {
	app := skydiveV6Arm(t)
	st, err := app.SkydivePause(30)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"seq", "armed", "phase", "reason", "pending_wake", "session_key"} {
		if _, ok := st[key]; !ok {
			t.Fatalf("pause status missing %q: %v", key, st)
		}
	}
	if st["armed"] != true || st["phase"] != "on" {
		t.Fatalf("pause changed arm/phase: %v", st)
	}
	until, ok := st["paused_until"].(int64)
	if !ok || until <= 0 {
		t.Fatalf("paused_until=%v", st["paused_until"])
	}
	if st["session_key"] != "sess-v6" {
		t.Fatalf("session_key=%v", st["session_key"])
	}
	resumed, err := app.SkydiveResume()
	if err != nil {
		t.Fatal(err)
	}
	if resumed["paused_until"] != int64(0) {
		t.Fatalf("resume paused_until=%v", resumed["paused_until"])
	}
	if resumed["armed"] != true || resumed["phase"] != "on" {
		t.Fatalf("resume changed arm/phase: %v", resumed)
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).SkydivePause(30); err == nil {
		t.Fatal("pause while off did not error")
	}
}

func TestSkydivePauseBlocksHearFinishCommitAndPendingWake(t *testing.T) {
	app := skydiveV6Arm(t)
	var modelCalls, voiceCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked e1 via ref"
	}
	skydiveRT.mu.Lock()
	epoch := skydiveRT.epoch
	beforeAt := skydiveRT.utteranceAt
	skydiveRT.mu.Unlock()
	if _, err := app.SkydivePause(30); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveMarkPendingWake(epoch, app)
	skydiveRT.mu.Lock()
	afterAt := skydiveRT.utteranceAt
	partialHas := skydiveRT.partialHas
	partialWorker := skydiveRT.partialWorker
	pending := skydiveRT.pendingWake
	skydiveRT.mu.Unlock()
	if !afterAt.Equal(beforeAt) {
		t.Fatalf("pause refreshed utteranceAt: %v -> %v", beforeAt, afterAt)
	}
	if partialHas || partialWorker || pending {
		t.Fatalf("pause queued work: has=%v worker=%v pending=%v", partialHas, partialWorker, pending)
	}
	skydiveRT.mu.Lock()
	skydiveRT.pendingWake = true
	skydiveRT.mu.Unlock()
	if _, ok := skydiveClaimPendingWake(epoch); ok {
		t.Fatal("paused claim succeeded")
	}
	skydiveRT.mu.Lock()
	skydiveRT.pendingWake = false
	skydiveRT.mu.Unlock()
	beat := skydiveTestBeat(t, skydiveSourceWake)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); ok || dispatched.Load() != 0 {
		t.Fatalf("commit ran during pause: dispatched=%d", dispatched.Load())
	}
	skydiveRunWake(app)
	if modelCalls.Load() != 0 || voiceCalls.Load() != 0 {
		t.Fatalf("paused decisions ran: model=%d voice=%d", modelCalls.Load(), voiceCalls.Load())
	}
}

func TestSkydivePauseStillHonorsStopAndCancelPhrases(t *testing.T) {
	app := skydiveV6Arm(t)
	var modelCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	if _, err := app.SkydivePause(30); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveHearPartial("停止"); err != nil {
		t.Fatal(err)
	}
	if skydiveArmed() {
		t.Fatal("stop phrase during pause did not disarm")
	}
	if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonDisarmed {
		t.Fatalf("stop phrase during pause reason=%v want disarmed", got)
	}

	app2 := skydiveV6Arm(t)
	skydivePlaceCircle = func(int, int) {}
	skydiveShowCircle = func() {}
	var hides atomic.Int64
	skydiveHideCircle = func() { hides.Add(1) }
	skydivePreviewClick(80, 90)
	if _, err := app2.SkydivePause(30); err != nil {
		t.Fatal(err)
	}
	if err := app2.SkydiveFinishUtterance("取消"); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() {
		t.Fatal("cancel phrase during pause disarmed")
	}
	if skydiveCircleIsPlaced() || hides.Load() == 0 {
		t.Fatalf("cancel phrase during pause did not clear the mark: placed=%v hides=%d", skydiveCircleIsPlaced(), hides.Load())
	}
	until, _ := skydiveStatusSnapshot()["paused_until"].(int64)
	if until <= 0 {
		t.Fatalf("cancel phrase lifted the pause: paused_until=%v", until)
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("phrase during pause called model %d times", modelCalls.Load())
	}
}

func TestSkydivePauseDropsDecisionsWithoutDisarming(t *testing.T) {
	app := skydiveV6Arm(t)
	var modelCalls, voiceCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	if _, err := app.SkydivePause(30); err != nil {
		t.Fatal(err)
	}
	_ = app.SkydiveHearPartial("打开记事本")
	_ = app.SkydiveFinishUtterance("打开记事本")
	if !skydiveArmed() {
		t.Fatal("pause disarmed")
	}
	if got := skydiveStatusSnapshot()["phase"]; got != "on" {
		t.Fatalf("phase=%v want on", got)
	}
	if modelCalls.Load() != 0 || voiceCalls.Load() != 0 {
		t.Fatalf("dropped decisions ran: model=%d voice=%d", modelCalls.Load(), voiceCalls.Load())
	}
}

func TestSkydiveResumeDoesNotReplayPausedEvents(t *testing.T) {
	app := skydiveV6Arm(t)
	var modelCalls, voiceCalls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRunVoiceBeat = skydiveV6VoiceStub(&voiceCalls)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	if _, err := app.SkydivePause(30); err != nil {
		t.Fatal(err)
	}
	_ = app.SkydiveHearPartial("打开记事本")
	_ = app.SkydiveFinishUtterance("打开记事本")
	if _, err := app.SkydiveResume(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if !skydiveArmed() {
		t.Fatal("resume disarmed")
	}
	if modelCalls.Load() != 0 || voiceCalls.Load() != 0 {
		t.Fatalf("resume replayed paused events: model=%d voice=%d", modelCalls.Load(), voiceCalls.Load())
	}
	skydiveRT.mu.Lock()
	pending := skydiveRT.pendingWake
	partialHas := skydiveRT.partialHas
	skydiveRT.mu.Unlock()
	if pending || partialHas {
		t.Fatalf("pending=%v partialHas=%v after resume", pending, partialHas)
	}
	// Fresh speech after resume still runs normally.
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, func() bool {
		return modelCalls.Load() == 1 && skydiveIdleForTest()
	}, "fresh speech after resume did not run")
}

func TestSkydiveDiffLegacySwitchRollsBack(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DIFF", "")
	prev := skydiveV6UniformGrid(100)
	next := skydiveV6UniformGrid(101)
	if wake, ratio, _ := skydiveDiffFrames(skydiveFrame{pixels: prev}, skydiveFrame{pixels: next}, time.Second, false, false); wake {
		t.Fatalf("default tolerance ignored a ±1 change? ratio=%v", ratio)
	}
	t.Setenv("MACLAW_SKYDIVE_DIFF", "legacy")
	if wake, ratio, _ := skydiveDiffFrames(skydiveFrame{pixels: prev}, skydiveFrame{pixels: next}, time.Second, false, false); !wake || ratio < 0.99 {
		t.Fatalf("legacy switch did not compare exact inequality: wake=%v ratio=%v", wake, ratio)
	}
}

// ---- Review round 6: control-cancel snapshot (cancel-mark / pause race) ----

func TestSkydiveCancelMarkDuringWakeObserveAbortsWithoutModelCall(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel func(*App)
	}{
		{
			name: "cancel phrase",
			cancel: func(app *App) {
				skydiveHandleCancelMarkPhraseGo("取消")
			},
		},
		{
			name: "pause",
			cancel: func(app *App) {
				_, _ = app.SkydivePause(30)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := skydiveV6Arm(t)
			skydiveForegroundForTest(t, "Notepad")
			var modelCalls, dispatched atomic.Int64
			skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
				modelCalls.Add(1)
				return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
			}
			skydiveToolDispatch = func(skydiveToolCall) string {
				dispatched.Add(1)
				return "clicked"
			}
			skydiveObserveForWake = func(string) (string, string, int, int) {
				// The cancellation lands while the wake is observing the screen,
				// after it already claimed the wake and before it starts an actor.
				tc.cancel(app)
				return "screen", "", 0, 0
			}
			skydiveRT.mu.Lock()
			skydiveRT.utterance = "打开记事本"
			skydiveRT.utteranceAt = skydiveNowFn()
			skydiveRT.mu.Unlock()
			skydiveRunWake(app)
			if modelCalls.Load() != 0 || dispatched.Load() != 0 {
				t.Fatalf("cancelled wake still ran: model=%d dispatched=%d", modelCalls.Load(), dispatched.Load())
			}
			if !skydiveArmed() {
				t.Fatal("cancellation disarmed skydive")
			}
			if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
				t.Fatal("cancelled wake re-queued pending_wake")
			}
			skydiveRT.mu.Lock()
			wakeRunning := skydiveRT.wakeRunning
			utterance := skydiveRT.utterance
			utteranceAt := skydiveRT.utteranceAt
			skydiveRT.mu.Unlock()
			if wakeRunning {
				t.Fatal("cancelled wake left wakeRunning set")
			}
			if tc.name == "cancel phrase" && (utterance != "" || !utteranceAt.IsZero()) {
				t.Fatalf("cancel phrase kept stale sentence freshness: utterance=%q at=%v", utterance, utteranceAt)
			}
		})
	}
}

func TestSkydiveCancelMarkAfterClaimAbortsWakeBeforeObserve(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
	var modelCalls, dispatched atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	_, epoch := skydiveRuntimeSnapshot()
	skydiveRT.mu.Lock()
	skydiveRT.utterance = "打开记事本"
	skydiveRT.utteranceAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
	skydiveMarkPendingWake(epoch, app)
	ep, ok := skydiveClaimPendingWake(epoch)
	if !ok {
		t.Fatal("pending wake was not claimed")
	}
	// The cancel-mark phrase lands after the claim and before the worker starts.
	if err := app.SkydiveHearPartial("取消"); err != nil {
		t.Fatal(err)
	}
	skydiveRunWakeBeat(app, ep)
	skydiveRT.mu.Lock()
	if skydiveRT.wakeEpoch == epoch {
		skydiveRT.wakeRunning = false
	}
	skydiveRT.mu.Unlock()
	if modelCalls.Load() != 0 || dispatched.Load() != 0 {
		t.Fatalf("stale claimed wake still ran: model=%d dispatched=%d", modelCalls.Load(), dispatched.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("stale claimed wake queued pending_wake")
	}
	if !skydiveArmed() {
		t.Fatal("cancel phrase disarmed skydive")
	}
}

func TestSkydiveCancelMarkDuringVoiceObserveAbortsWithoutModelCall(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	var modelCalls, dispatched atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "你好"}}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "typed"
	}
	skydiveObserveForWake = func(string) (string, string, int, int) {
		skydiveHandleCancelMarkPhraseGo("取消")
		return "screen", "", 0, 0
	}
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "voice worker did not stop after cancel")
	if modelCalls.Load() != 0 || dispatched.Load() != 0 {
		t.Fatalf("cancelled voice still ran: model=%d dispatched=%d", modelCalls.Load(), dispatched.Load())
	}
	if !skydiveArmed() {
		t.Fatal("cancel phrase disarmed skydive")
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("cancelled voice queued pending_wake")
	}
}

func TestSkydiveCancelMarkDuringPartialObserveAbortsWithoutModelCall(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	var modelCalls, dispatched atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	skydiveObserveForWake = func(string) (string, string, int, int) {
		skydiveHandleCancelMarkPhraseGo("取消")
		return "screen", "", 0, 0
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial worker did not stop after cancel")
	if modelCalls.Load() != 0 || dispatched.Load() != 0 {
		t.Fatalf("cancelled partial still ran: model=%d dispatched=%d", modelCalls.Load(), dispatched.Load())
	}
	if !skydiveArmed() {
		t.Fatal("cancel phrase disarmed skydive")
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("cancelled partial queued pending_wake")
	}
}

func TestSkydiveCancelMarkDuringWakeModelCallDoesNotRequeuePendingWake(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error)
	}{
		{
			name: "model error",
			call: func(_ context.Context, app *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
				skydiveHandleCancelMarkPhraseGo("取消")
				return skydiveToolCall{}, errors.New("model down")
			},
		},
		{
			name: "action after cancel",
			call: func(_ context.Context, app *App, _, _, _ string, _, _ int) (skydiveToolCall, error) {
				skydiveHandleCancelMarkPhraseGo("取消")
				return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := skydiveV6Arm(t)
			skydiveForegroundForTest(t, "Notepad")
			skydiveObserveForWake = func(string) (string, string, int, int) { return "screen", "", 0, 0 }
			var modelCalls, dispatched atomic.Int64
			skydiveAskModel = func(ctx context.Context, a *App, sys, user, observe string, w, h int) (skydiveToolCall, error) {
				modelCalls.Add(1)
				return tc.call(ctx, a, sys, user, observe, w, h)
			}
			skydiveToolDispatch = func(skydiveToolCall) string {
				dispatched.Add(1)
				return "clicked"
			}
			skydiveRunWake(app)
			if modelCalls.Load() != 1 || dispatched.Load() != 0 {
				t.Fatalf("cancelled model call ran unexpectedly: model=%d dispatched=%d", modelCalls.Load(), dispatched.Load())
			}
			if !skydiveArmed() {
				t.Fatal("cancel phrase disarmed skydive")
			}
			if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
				t.Fatal("cancelled wake re-queued pending_wake after the model returned")
			}
			skydiveRT.mu.Lock()
			failures := skydiveRT.modelFailures
			skydiveRT.mu.Unlock()
			if failures != 0 {
				t.Fatalf("cancelled model call counted as a model failure: %d", failures)
			}
		})
	}
}
func TestSkydiveCancelPhraseResetsVADStream(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel func(t *testing.T, app *App)
	}{
		{
			name: "partial",
			cancel: func(t *testing.T, app *App) {
				t.Helper()
				if err := app.SkydiveHearPartial("取消"); err != nil {
					t.Fatalf("hear cancel: %v", err)
				}
			},
		},
		{
			name: "sentence endpoint",
			cancel: func(t *testing.T, app *App) {
				t.Helper()
				if err := app.SkydiveFinishUtterance("取消"); err != nil {
					t.Fatalf("finish cancel: %v", err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := skydiveV6Arm(t)
			prev := skydiveVADLoad
			skydiveVADLoad = func() (skydiveVADModel, error) { return skydiveV6VADModel{}, nil }
			t.Cleanup(func() {
				skydiveVADLoad = prev
				skydiveResetVADStream()
			})
			pcm := make([]byte, skydiveVADFrameSamples*2)
			binary.LittleEndian.PutUint16(pcm[0:2], 0x7fff)
			b64 := base64.StdEncoding.EncodeToString(pcm)
			if _, err := (&App{}).SkydiveVADFeed("", 16000, true); err != nil {
				t.Fatalf("vad reset: %v", err)
			}
			for i := 0; i < 3; i++ {
				res, err := (&App{}).SkydiveVADFeed(b64, 16000, false)
				if err != nil {
					t.Fatalf("vad feed frame %d: %v", i, err)
				}
				if speech, _ := res["speech"].(bool); speech && i < 2 {
					t.Fatalf("vad speech started early at frame %d", i)
				}
			}
			skydiveVADGuard.Lock()
			active := skydiveVADCurrent != nil && skydiveVADCurrent.active
			skydiveVADGuard.Unlock()
			if !active {
				t.Fatal("vad stream was not active before cancel")
			}
			tc.cancel(t, app)
			skydiveVADGuard.Lock()
			remaining := skydiveVADCurrent
			skydiveVADGuard.Unlock()
			if remaining != nil {
				t.Fatal("cancel phrase left the backend VAD stream state behind")
			}
			if !skydiveArmed() {
				t.Fatal("cancel phrase disarmed skydive")
			}
		})
	}
}

func TestSkydiveVADResetFailureClearsStaleStream(t *testing.T) {
	prev := skydiveVADLoad
	calls := 0
	skydiveVADLoad = func() (skydiveVADModel, error) {
		calls++
		if calls == 1 {
			return skydiveV6VADModel{}, nil
		}
		return nil, errors.New("vad model missing")
	}
	t.Cleanup(func() {
		skydiveVADLoad = prev
		skydiveResetVADStream()
	})
	if _, err := (&App{}).SkydiveVADFeed("", 16000, true); err != nil {
		t.Fatalf("first reset: %v", err)
	}
	skydiveVADGuard.Lock()
	created := skydiveVADCurrent != nil
	skydiveVADGuard.Unlock()
	if !created {
		t.Fatal("first reset did not create a stream")
	}
	if _, err := (&App{}).SkydiveVADFeed("", 16000, true); err == nil {
		t.Fatal("second reset should report the model load failure")
	}
	skydiveVADGuard.Lock()
	stale := skydiveVADCurrent
	skydiveVADGuard.Unlock()
	if stale != nil {
		t.Fatal("failed reset kept the previous VAD stream")
	}
}

func TestSkydivePartialCoalescesDuringObserve(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	obsStarted := make(chan struct{})
	obsRelease := make(chan struct{})
	var obsCalls atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		if obsCalls.Add(1) == 1 {
			close(obsStarted)
			<-obsRelease
		}
		return "seen-screen", "", 0, 0
	}
	var modelCalls atomic.Int64
	var gotPromptText string
	var promptMu sync.Mutex
	skydiveAskModel = func(_ context.Context, _ *App, _ string, observeText string, _ string, _ int, _ int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		promptMu.Lock()
		gotPromptText = observeText
		promptMu.Unlock()
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := app.SkydiveHearPartial("打开记"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-obsStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("observe did not start")
	}
	// Partials arriving faster than observe must coalesce onto the finished
	// observation instead of discarding it and re-observing.
	for _, next := range []string{"打开记事", "打开记事本", "打开记事本并新建"} {
		if err := app.SkydiveHearPartial(next); err != nil {
			t.Fatal(err)
		}
	}
	close(obsRelease)
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return modelCalls.Load() >= 1 && skydiveIdleForTest()
	}, "coalesced partial never reached the model")
	if got := obsCalls.Load(); got != 1 {
		t.Fatalf("observe called %d times, want 1 (reused fresh observation)", got)
	}
	if got := modelCalls.Load(); got != 1 {
		t.Fatalf("model called %d times, want 1", got)
	}
	promptMu.Lock()
	text := gotPromptText
	promptMu.Unlock()
	if !strings.Contains(text, "打开记事本并新建") {
		t.Fatalf("model did not receive newest coalesced partial; got=%q", text)
	}
}

func TestSkydivePartialObserveHandoffToVoice(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	obsStarted := make(chan struct{})
	obsRelease := make(chan struct{})
	var obsCalls atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		if obsCalls.Add(1) == 1 {
			close(obsStarted)
			<-obsRelease
		}
		return "seen-screen", "", 0, 0
	}
	var modelCalls atomic.Int64
	var gotPrompt string
	var promptMu sync.Mutex
	skydiveAskModel = func(_ context.Context, _ *App, prompt, _ string, _ string, _ int, _ int) (skydiveToolCall, error) {
		modelCalls.Add(1)
		promptMu.Lock()
		gotPrompt = prompt
		promptMu.Unlock()
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := app.SkydiveHearPartial("帮我打开"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-obsStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("observe did not start")
	}
	if err := app.SkydiveFinishUtterance("帮我打开设置"); err != nil {
		t.Fatal(err)
	}
	close(obsRelease)
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return modelCalls.Load() >= 1 && skydiveIdleForTest()
	}, "voice beat did not run after partial observe handoff")
	if got := obsCalls.Load(); got != 1 {
		t.Fatalf("observe called %d times, want 1 (voice must reuse handed-off partial observe)", got)
	}
	if got := modelCalls.Load(); got != 1 {
		t.Fatalf("model called %d times, want 1", got)
	}
	promptMu.Lock()
	prompt := gotPrompt
	promptMu.Unlock()
	if !strings.Contains(prompt, "帮我打开设置") {
		t.Fatalf("voice model prompt missing finalized utterance; got=%q", prompt)
	}
}

func TestSkydiveCanceledPartialModelHandsOffObserveToVoice(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	var obsCalls atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		obsCalls.Add(1)
		return "seen-screen", "", 0, 0
	}
	partialModelStarted := make(chan struct{})
	var modelCalls atomic.Int64
	var voicePrompt string
	var mu sync.Mutex
	skydiveAskModel = func(ctx context.Context, _ *App, prompt, _ string, _ string, _ int, _ int) (skydiveToolCall, error) {
		if modelCalls.Add(1) == 1 {
			close(partialModelStarted)
			<-ctx.Done()
			return skydiveToolCall{}, ctx.Err()
		}
		mu.Lock()
		voicePrompt = prompt
		mu.Unlock()
		return skydiveToolCall{Tool: "none"}, nil
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-partialModelStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("partial model call did not start")
	}
	if err := app.SkydiveFinishUtterance("打开记事本并输入你好"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return modelCalls.Load() >= 2 && skydiveIdleForTest()
	}, "voice beat did not run after partial model cancel")
	if got := obsCalls.Load(); got != 1 {
		t.Fatalf("observe called %d times, want 1 (voice must reuse canceled partial observe)", got)
	}
	mu.Lock()
	got := voicePrompt
	mu.Unlock()
	if !strings.Contains(got, "打开记事本并输入你好") {
		t.Fatalf("voice model prompt missing finalized utterance; got=%q", got)
	}
}

func TestSkydiveVoiceQueuedWhilePreviousVoiceUnwindsStaysVoice(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	obsStarted := make(chan struct{})
	obsRelease := make(chan struct{})
	var obsCalls atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		if obsCalls.Add(1) == 1 {
			close(obsStarted)
			<-obsRelease
		}
		return "seen-screen", "", 0, 0
	}
	var gotPrompt string
	var mu sync.Mutex
	skydiveAskModel = func(_ context.Context, _ *App, prompt, _ string, _ string, _ int, _ int) (skydiveToolCall, error) {
		mu.Lock()
		gotPrompt = prompt
		mu.Unlock()
		return skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "hello"}}, nil
	}
	var dispatched []string
	skydiveToolDispatch = func(call skydiveToolCall) string {
		mu.Lock()
		dispatched = append(dispatched, call.Tool)
		mu.Unlock()
		return "typed hello"
	}
	if err := app.SkydiveFinishUtterance("先打开搜索"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-obsStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first voice observe did not start")
	}
	// Second finalized utterance arrives while the first voice worker is still
	// observing: it must stay a voice beat (allowed to type) instead of
	// downgrading to pendingWake (which forbids computer_type).
	if err := app.SkydiveFinishUtterance("输入 hello"); err != nil {
		t.Fatal(err)
	}
	close(obsRelease)
	skydiveWaitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		n := len(dispatched)
		mu.Unlock()
		return n >= 1 && skydiveIdleForTest()
	}, "second voice utterance did not dispatch")
	if got := obsCalls.Load(); got != 1 {
		t.Fatalf("observe called %d times, want 1 (coalesced in place)", got)
	}
	mu.Lock()
	prompt := gotPrompt
	tools := append([]string(nil), dispatched...)
	mu.Unlock()
	if !strings.Contains(prompt, "输入 hello") {
		t.Fatalf("model did not receive second finalized utterance; got=%q", prompt)
	}
	if len(tools) != 1 || tools[0] != "computer_type" {
		t.Fatalf("dispatched=%v, want [computer_type]", tools)
	}
}
