package agentservice

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A greeting is answered in words and never becomes a task. On 2026-12-11
// the bot on hub3 read "你好" as work: the decision timed out twice and the
// message came back as a new task with the person's own words as the
// order.
func TestIntakeAnswersAGreetingWithoutWork(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "你好：）",
		Lang:    "zh-Hans",
	}, func(_ context.Context, system, user string) (string, error) {
		calls.Add(1)
		if system != botSmallTalkSystem {
			t.Fatalf("the greeting was judged by the heavy prompt:\n%s", system)
		}
		if !strings.Contains(user, "你好：）") {
			t.Fatalf("the greeting prompt lost the words: %s", user)
		}
		return `{"reply":"你好呀，我在的。有什么要我做的？"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("the greeting used %d passes", calls.Load())
	}
	if got.Kind != "reply" {
		t.Fatalf("the greeting became a task: %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the greeting carried a work order: %q", got.Instruction)
	}
	if strings.TrimSpace(got.Ack) == "" || strings.TrimSpace(got.Told) == "" {
		t.Fatalf("the greeting was answered with nothing: %+v", got)
	}
	if strings.Contains(got.Ack, "收到") || strings.Contains(got.Ack, "这就开始做") {
		t.Fatalf("the greeting was answered like a task receipt: %q", got.Ack)
	}
}

// The model is down. The greeting is still a greeting: the shared line
// answers it and no work starts.
func TestIntakeAnswersAGreetingWhenTheModelIsDown(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "你不好",
		Lang:    "zh-Hans",
	}, func(context.Context, string, string) (string, error) {
		return "", errors.New("provider is down")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "reply" {
		t.Fatalf("the greeting became a task: %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the greeting carried a work order: %q", got.Instruction)
	}
	if got.Ack != desktopbot.SmallTalkReply(desktopbot.SmallTalkMood) {
		t.Fatalf("the fallback line = %q", got.Ack)
	}
}

// The decision never arrived. The message is settled locally: a
// greeting is still answered in words, a bare confirmation is still an
// answer to something the bot asked, and a request that names work is
// started rather than dropped. Only a message that names no work stays a
// discussion.
func TestIntakeFallbackDecisionSettlesTheMessageLocally(t *testing.T) {
	chat := intakeFallbackDecision("你不好", "timeout", "", "", nil)
	if chat.Kind != "reply" {
		t.Fatalf("the fallback turned a greeting into a task: %+v", chat)
	}
	if chat.Instruction != "" {
		t.Fatalf("the fallback carried a work order: %q", chat.Instruction)
	}
	if strings.TrimSpace(chat.Ack) == "" {
		t.Fatalf("the fallback answered with nothing: %+v", chat)
	}
	// A bare confirmation names no work: it never opens a task, not even
	// with the phase that starts one.
	for _, phase := range []string{"", "execute"} {
		bare := intakeFallbackDecision("确认", "timeout", "", phase, nil)
		if bare.Kind != "reply" || bare.Instruction != "" {
			t.Fatalf("the fallback turned a bare confirmation into a task: %+v", bare)
		}
	}
	// A request that names work is started, not dropped. On hub3 the
	// decision timed out twice for a person who asked for a Flutter game
	// with 3D, and the request was thrown away.
	for _, content := range []string{"打开报表", "需要flutter+3d的native 游戏"} {
		work := intakeFallbackDecision(content, "timeout", "", "", nil)
		if work.Kind != "new" || work.Instruction != content {
			t.Fatalf("the fallback dropped a work order: %+v", work)
		}
	}
	order := intakeFallbackDecision("打开报表", "timeout", "", "execute", nil)
	if order.Kind != "new" || order.Instruction != "打开报表" {
		t.Fatalf("the fallback dropped an explicit order: %+v", order)
	}
}

// The srv logs both passes under [bot-intake], so it has to be able to
// tell them apart: a slow greeting that looks like a slow decision sends
// the reader to the wrong place.
func TestIsBotSmallTalkPromptTellsTheTwoPassesApart(t *testing.T) {
	if !IsBotSmallTalkPrompt(botSmallTalkSystem) {
		t.Fatal("the greeting prompt is not recognised")
	}
	if IsBotSmallTalkPrompt(botIntakeSystem) {
		t.Fatal("the decision prompt is taken for a greeting")
	}
}

// Work keeps the decision prompt. The greeting path may not swallow it.
func TestIntakeKeepsWorkOnTheDecisionPath(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "打开报表",
	}, func(_ context.Context, system, _ string) (string, error) {
		calls.Add(1)
		if system != botIntakeSystem {
			t.Fatalf("work was judged by the greeting prompt:\n%s", system)
		}
		return `{"kind":"new","run":0,"instruction":"打开报表","ack":"我去打开报表。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("work used %d passes", calls.Load())
	}
	if got.Kind != "new" || got.Instruction != "打开报表" {
		t.Fatalf("work = %+v", got)
	}
}
