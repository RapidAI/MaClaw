package guiapp

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type skydiveLocalDispatchLog struct {
	mu    sync.Mutex
	calls []skydiveToolCall
}

func (l *skydiveLocalDispatchLog) add(call skydiveToolCall) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
	return "scrolled via local"
}

func (l *skydiveLocalDispatchLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.calls)
}

func (l *skydiveLocalDispatchLog) last() skydiveToolCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.calls) == 0 {
		return skydiveToolCall{}
	}
	return l.calls[len(l.calls)-1]
}

// skydiveLocalArm mirrors skydiveQuestionArm but leaves the voice beat
// pointed at the real implementation so local voice decisions run.
func skydiveLocalArm(t *testing.T) *App {
	t.Helper()
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	app := &App{ctx: context.Background()}
	if _, err := app.SkydiveArm("sess-local", false); err != nil {
		t.Fatalf("arm: %v", err)
	}
	return app
}

func skydiveLocalVoiceStubs(t *testing.T, askModelCalls *atomic.Int64, dispatch *skydiveLocalDispatchLog) {
	t.Helper()
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		askModelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveToolDispatch = dispatch.add
}

func TestSkydiveLocalCommandTableMatching(t *testing.T) {
	cases := []struct {
		text, source, tool string
		dy                 int
		wantHit            bool
	}{
		{"向下滚动", skydiveSourceVoice, "computer_scroll", 3, true},
		{"向下滚动。", skydiveSourceVoice, "computer_scroll", 3, true},
		{"向上滚动", skydiveSourceVoice, "computer_scroll", -3, true},
		{"向下滚动", skydiveSourcePartial, "computer_scroll", 3, true},
		{"回车", skydiveSourceVoice, "computer_key", 0, true},
		{"回车", skydiveSourcePartial, "", 0, false},
		{"复制", skydiveSourceVoice, "computer_key", 0, true},
		{"复制", skydiveSourcePartial, "", 0, false},
		{"scroll down", skydiveSourceVoice, "computer_scroll", 3, true},
		{"帮我向下滚动一点页面", skydiveSourceVoice, "", 0, false},
		{"打开记事本", skydiveSourceVoice, "", 0, false},
		{"", skydiveSourceVoice, "", 0, false},
	}
	for _, tc := range cases {
		call, hit := skydiveMatchLocalCommand(tc.text, tc.source)
		if hit != tc.wantHit {
			t.Fatalf("match(%q, %s) hit=%v, want %v", tc.text, tc.source, hit, tc.wantHit)
		}
		if !tc.wantHit {
			continue
		}
		if !call.Local || call.Tool != tc.tool {
			t.Errorf("match(%q) = %+v, want Local %s", tc.text, call, tc.tool)
		}
		if tc.tool == "computer_scroll" && skydiveLocalArgInt(call.Args, "delta_y") != tc.dy {
			t.Errorf("match(%q) delta_y=%d, want %d", tc.text, skydiveLocalArgInt(call.Args, "delta_y"), tc.dy)
		}
	}
	// A6 invariant: Local must not pollute the signature.
	local, _ := skydiveMatchLocalCommand("向下滚动", skydiveSourceVoice)
	plain := skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_x": 0, "delta_y": 3}}
	if skydiveActionSig(local) != skydiveActionSig(plain) {
		t.Fatalf("local signature %q != model signature %q", skydiveActionSig(local), skydiveActionSig(plain))
	}
	// Contextual repeats reuse the last local scroll, then expire.
	skydiveRT.mu.Lock()
	skydiveRT.lastLocalScrollDX = 0
	skydiveRT.lastLocalScrollDY = 3
	skydiveRT.lastLocalScrollAt = time.Now()
	skydiveRT.mu.Unlock()
	if call, hit := skydiveMatchLocalCommand("再滚一次", skydiveSourceVoice); !hit || skydiveLocalArgInt(call.Args, "delta_y") != 3 {
		t.Fatalf("repeat hit=%v call=%+v", hit, call)
	}
	if call, hit := skydiveMatchLocalCommand("再滚一点", skydiveSourceVoice); !hit || skydiveLocalArgInt(call.Args, "delta_y") != 4 {
		t.Fatalf("repeat-more hit=%v call=%+v", hit, call)
	}
	skydiveRT.mu.Lock()
	skydiveRT.lastLocalScrollAt = time.Now().Add(-skydiveLocalScrollMemory - time.Second)
	skydiveRT.mu.Unlock()
	if _, hit := skydiveMatchLocalCommand("再滚一次", skydiveSourceVoice); hit {
		t.Fatal("expired scroll memory still reused")
	}
	skydiveRT.mu.Lock()
	skydiveRT.lastLocalScrollAt = time.Time{}
	skydiveRT.mu.Unlock()
}

func TestSkydiveLocalVoiceCommandSkipsModel(t *testing.T) {
	app := skydiveLocalArm(t)
	skydiveQuestionSeedRunning("整理桌面文件", 0)
	var askModelCalls atomic.Int64
	dispatch := &skydiveLocalDispatchLog{}
	skydiveLocalVoiceStubs(t, &askModelCalls, dispatch)
	if err := app.SkydiveFinishUtterance("向下滚动"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return dispatch.count() >= 1 && skydiveIdleForTest()
	}, "local voice command not dispatched")
	if askModelCalls.Load() != 0 {
		t.Fatalf("local command called the model %d times", askModelCalls.Load())
	}
	if got := dispatch.last(); !got.Local || got.Tool != "computer_scroll" || skydiveLocalArgInt(got.Args, "delta_y") != 3 {
		t.Fatalf("dispatch=%+v", got)
	}
	if goal, active, count, armed := skydiveQuestionRTState(); !armed || !active || count != 1 || goal != "整理桌面文件" {
		t.Fatalf("local command state: goal=%q active=%v count=%d armed=%v", goal, active, count, armed)
	}
}

func TestSkydiveLocalRepeatScrollNotBlockedByRepeatGuard(t *testing.T) {
	app := skydiveLocalArm(t)
	var askModelCalls atomic.Int64
	dispatch := &skydiveLocalDispatchLog{}
	skydiveLocalVoiceStubs(t, &askModelCalls, dispatch)
	for i, text := range []string{"向下滚动", "向下滚动", "再滚一次"} {
		if err := app.SkydiveFinishUtterance(text); err != nil {
			t.Fatal(err)
		}
		want := i + 1
		skydiveWaitFor(t, 3*time.Second, func() bool {
			return dispatch.count() >= want && skydiveIdleForTest()
		}, "local repeat not dispatched")
	}
	if askModelCalls.Load() != 0 {
		t.Fatalf("local repeats called the model %d times", askModelCalls.Load())
	}
}

func TestSkydivePartialLocalScrollSkipsModel(t *testing.T) {
	app := skydiveLocalArm(t)
	var askModelCalls atomic.Int64
	dispatch := &skydiveLocalDispatchLog{}
	skydiveLocalVoiceStubs(t, &askModelCalls, dispatch)
	if err := app.SkydiveHearPartial("向下滚动"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return dispatch.count() >= 1 && skydiveIdleForTest()
	}, "partial local scroll not dispatched")
	if askModelCalls.Load() != 0 {
		t.Fatalf("partial local scroll called the model %d times", askModelCalls.Load())
	}
	if got := dispatch.last(); !got.Local || got.Tool != "computer_scroll" {
		t.Fatalf("partial dispatch=%+v", got)
	}
}

func TestSkydiveLocalBoundBeatWhitelistBySource(t *testing.T) {
	skydiveLocalArm(t)
	dispatch := &skydiveLocalDispatchLog{}
	skydiveToolDispatch = dispatch.add
	keyCall, hit := skydiveMatchLocalCommand("回车", skydiveSourceVoice)
	if !hit {
		t.Fatal("enter not matched")
	}
	partialBeat := skydiveTestBeat(t, skydiveSourcePartial)
	if !partialBeat.bound() {
		t.Fatal("partial beat not bound")
	}
	if _, ok, _ := skydiveCommitAction(partialBeat, keyCall); ok || dispatch.count() != 0 {
		t.Fatalf("partial key call committed: ok=%v dispatch=%d", ok, dispatch.count())
	}
	voiceBeat := skydiveTestBeat(t, skydiveSourceVoice)
	if !voiceBeat.bound() {
		t.Fatal("voice beat not bound")
	}
	if _, ok, _ := skydiveCommitAction(voiceBeat, keyCall); !ok || dispatch.count() != 1 {
		t.Fatalf("voice key call refused: ok=%v dispatch=%d", ok, dispatch.count())
	}
}

func TestSkydiveLocalCommandDisabledByEnv(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_LOCALCMD", "off")
	app := skydiveLocalArm(t)
	var askModelCalls atomic.Int64
	dispatch := &skydiveLocalDispatchLog{}
	skydiveLocalVoiceStubs(t, &askModelCalls, dispatch)
	if err := app.SkydiveFinishUtterance("向下滚动"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, func() bool {
		return askModelCalls.Load() >= 1 && skydiveIdleForTest()
	}, "disabled local command did not reach the model")
	if dispatch.count() != 0 {
		t.Fatalf("disabled local command dispatched %d times", dispatch.count())
	}
}
