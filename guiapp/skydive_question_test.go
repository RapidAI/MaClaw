package guiapp

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSkydiveQuestionIntentClassification(t *testing.T) {
	cases := []struct {
		text string
		want skydiveQuestionKind
	}{
		{"进度怎么样", skydiveQuestionProgress},
		{"进度怎么样？", skydiveQuestionProgress},
		{"现在到哪了", skydiveQuestionProgress},
		{"你在做什么", skydiveQuestionProgress},
		{"STATUS", skydiveQuestionProgress},
		{"What are you doing?", skydiveQuestionProgress},
		{"为什么点了这个", skydiveQuestionAsk},
		{"你看到了什么", skydiveQuestionAsk},
		{"屏幕上有什么", skydiveQuestionAsk},
		{"进展如何", skydiveQuestionAsk},
		{"还要多久", skydiveQuestionAsk},
		{"你刚才点了哪里", skydiveQuestionAsk},
		{"What did you click", skydiveQuestionAsk},
		{"Why did you do that", skydiveQuestionAsk},
		{"How far along are we", skydiveQuestionAsk},
		{"帮我把文件保存到桌面", skydiveQuestionNone},
		{"向下滚动", skydiveQuestionNone},
		{"打开记事本", skydiveQuestionNone},
		{"", skydiveQuestionNone},
	}
	for _, tc := range cases {
		if got := skydiveQuestionIntent(tc.text); got != tc.want {
			t.Errorf("skydiveQuestionIntent(%q) = %d, want %d", tc.text, got, tc.want)
		}
	}
}

func skydiveQuestionArm(t *testing.T) (*App, *skydiveEventLog) {
	t.Helper()
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	if _, err := app.SkydiveArm("sess-question", false); err != nil {
		t.Fatalf("arm: %v", err)
	}
	return app, log
}

func skydiveQuestionSeedRunning(goal string, count int) {
	skydiveRT.mu.Lock()
	skydiveRT.goal = goal
	skydiveRT.taskActive = true
	skydiveRT.actionCount = count
	skydiveRT.mu.Unlock()
}

func skydiveQuestionRTState() (goal string, active bool, count int, armed bool) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.goal, skydiveRT.taskActive, skydiveRT.actionCount, skydiveRT.armed
}

func TestSkydiveFinishUtteranceWritesGoalForInstructionsOnly(t *testing.T) {
	app, _ := skydiveQuestionArm(t)
	if err := app.SkydiveFinishUtterance("帮我把这个文件保存到桌面"); err != nil {
		t.Fatal(err)
	}
	if goal, _, _, _ := skydiveQuestionRTState(); goal != "帮我把这个文件保存到桌面" {
		t.Fatalf("goal=%q", goal)
	}
	// A question is about the running task, not a new goal.
	if err := app.SkydiveFinishUtterance("进度怎么样？"); err != nil {
		t.Fatal(err)
	}
	if goal, _, _, _ := skydiveQuestionRTState(); goal != "帮我把这个文件保存到桌面" {
		t.Fatalf("question overwrote goal: %q", goal)
	}
	// Goal is capped at 200 runes.
	long := strings.Repeat("开", 260)
	if err := app.SkydiveFinishUtterance(long); err != nil {
		t.Fatal(err)
	}
	if goal, _, _, _ := skydiveQuestionRTState(); utf8.RuneCountInString(goal) != 200 {
		t.Fatalf("goal not truncated to 200 runes: %d", utf8.RuneCountInString(goal))
	}
}

func TestSkydiveCommitSetsTaskActiveAndDisarmClearsIt(t *testing.T) {
	skydiveQuestionArm(t)
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	if goal, active, count, _ := skydiveQuestionRTState(); active || count != 0 || goal != "" {
		t.Fatalf("fresh arm: goal=%q active=%v count=%d", goal, active, count)
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); !ok {
		t.Fatal("commit not accepted")
	}
	if _, active, count, _ := skydiveQuestionRTState(); !active || count != 1 {
		t.Fatalf("after commit: active=%v count=%d", active, count)
	}
	skydiveDisarmFromControl()
	if goal, active, count, armed := skydiveQuestionRTState(); armed || active || count != 0 || goal != "" {
		t.Fatalf("after disarm: armed=%v active=%v count=%d goal=%q", armed, active, count, goal)
	}
}

func skydiveQuestionVoiceStubs(t *testing.T, askModelCalls, askTextCalls *atomic.Int64, askTextReply string) {
	t.Helper()
	skydiveRunVoiceBeat = skydiveRunVoiceBeatImpl
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		askModelCalls.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		askTextCalls.Add(1)
		return askTextReply, false, nil
	}
}

// skydiveQuestionFinish drives one finalized utterance through the voice
// beat and waits for the worker to settle.
func skydiveQuestionFinish(t *testing.T, app *App, text string, settled func() bool, what string) {
	t.Helper()
	if err := app.SkydiveFinishUtterance(text); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 3*time.Second, settled, what)
}

func skydiveQuestionDiagSeen(reason string) bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	for _, e := range skydiveRT.diagRing {
		if e.Phase == "question" && e.Reason == reason {
			return true
		}
	}
	return false
}

func TestSkydiveProgressQuestionAnsweredLocally(t *testing.T) {
	app, log := skydiveQuestionArm(t)
	skydiveQuestionSeedRunning("整理桌面文件", 2)
	var askModelCalls, askTextCalls atomic.Int64
	skydiveQuestionVoiceStubs(t, &askModelCalls, &askTextCalls, "")
	skydiveQuestionFinish(t, app, "进度怎么样？", func() bool {
		return log.count("ai-assistant-token") >= 1 && skydiveIdleForTest()
	}, "progress question not answered")
	if askModelCalls.Load() != 0 || askTextCalls.Load() != 0 {
		t.Fatalf("progress question called a model: ask=%d text=%d", askModelCalls.Load(), askTextCalls.Load())
	}
	token := log.last("ai-assistant-token")
	if !strings.Contains(token, "整理桌面文件") || !strings.Contains(token, "2 个动作") {
		t.Fatalf("progress caption=%q", token)
	}
	if goal, active, count, armed := skydiveQuestionRTState(); !armed || !active || count != 2 || goal != "整理桌面文件" {
		t.Fatalf("progress question changed state: goal=%q active=%v count=%d armed=%v", goal, active, count, armed)
	}
}

func TestSkydiveContentQuestionUsesTextOnlyModel(t *testing.T) {
	app, log := skydiveQuestionArm(t)
	skydiveQuestionSeedRunning("整理桌面文件", 3)
	var askModelCalls, askTextCalls atomic.Int64
	skydiveQuestionVoiceStubs(t, &askModelCalls, &askTextCalls, "屏幕上是一个记事本窗口，标题栏写着未命名")
	var clicks atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { clicks.Add(1); return "clicked" }
	skydiveQuestionFinish(t, app, "你看到了什么", func() bool {
		return log.count("ai-assistant-token") >= 1 && skydiveIdleForTest()
	}, "content question not answered")
	if askModelCalls.Load() != 0 || askTextCalls.Load() != 1 || clicks.Load() != 0 {
		t.Fatalf("content question: ask=%d text=%d clicks=%d", askModelCalls.Load(), askTextCalls.Load(), clicks.Load())
	}
	if token := log.last("ai-assistant-token"); !strings.Contains(token, "未命名") {
		t.Fatalf("answer caption=%q", token)
	}
	if goal, active, count, armed := skydiveQuestionRTState(); !armed || !active || count != 3 || goal != "整理桌面文件" {
		t.Fatalf("content question changed state: goal=%q active=%v count=%d armed=%v", goal, active, count, armed)
	}
}

func TestSkydiveContentQuestionIgnoresActionJSON(t *testing.T) {
	app, log := skydiveQuestionArm(t)
	skydiveQuestionSeedRunning("整理桌面文件", 1)
	var askModelCalls, askTextCalls atomic.Int64
	skydiveQuestionVoiceStubs(t, &askModelCalls, &askTextCalls, `{"tool":"computer_click","ref":"e1"}`)
	var clicks atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { clicks.Add(1); return "clicked" }
	skydiveQuestionFinish(t, app, "你看到了什么", func() bool {
		return skydiveQuestionDiagSeen("question_ignored_action") && skydiveIdleForTest()
	}, "action JSON not ignored")
	if askTextCalls.Load() != 1 || clicks.Load() != 0 || askModelCalls.Load() != 0 {
		t.Fatalf("action JSON: text=%d clicks=%d ask=%d", askTextCalls.Load(), clicks.Load(), askModelCalls.Load())
	}
	if log.count("ai-assistant-token") != 0 {
		t.Fatalf("ignored action JSON was captioned: %q", log.last("ai-assistant-token"))
	}
	if !skydiveQuestionDiagSeen("question_ignored_action") {
		t.Fatal("no question_ignored_action diagnostic recorded")
	}
}

func TestSkydiveQuestionWithoutRunningTaskIsOrdinaryCommand(t *testing.T) {
	app, _ := skydiveQuestionArm(t)
	// No commit yet: taskActive stays false even though a goal was spoken.
	if err := app.SkydiveFinishUtterance("整理桌面文件"); err != nil {
		t.Fatal(err)
	}
	var askModelCalls, askTextCalls atomic.Int64
	skydiveQuestionVoiceStubs(t, &askModelCalls, &askTextCalls, "不应该被调用")
	// The question itself becomes a normal voice decision (action model).
	skydiveQuestionFinish(t, app, "进度怎么样？", func() bool {
		return askModelCalls.Load() >= 1 && skydiveIdleForTest()
	}, "idle question did not reach action model")
	if askTextCalls.Load() != 0 || askModelCalls.Load() != 1 {
		t.Fatalf("idle question: ask=%d text=%d (want action decision)", askModelCalls.Load(), askTextCalls.Load())
	}
}

func TestSkydiveQuestionDisabledByEnvSwitch(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_QUESTION", "off")
	app, _ := skydiveQuestionArm(t)
	skydiveQuestionSeedRunning("整理桌面文件", 2)
	var askModelCalls, askTextCalls atomic.Int64
	skydiveQuestionVoiceStubs(t, &askModelCalls, &askTextCalls, "")
	skydiveQuestionFinish(t, app, "进度怎么样？", func() bool {
		return askModelCalls.Load() >= 1 && skydiveIdleForTest()
	}, "disabled question did not reach action model")
	if askModelCalls.Load() != 1 || askTextCalls.Load() != 0 {
		t.Fatalf("disabled: ask=%d text=%d", askModelCalls.Load(), askTextCalls.Load())
	}
}
