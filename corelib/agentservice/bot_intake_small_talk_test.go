package agentservice

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Casual chat and greetings in ANY language go through the multilingual
// structured LLM classifier (zero keyword bypasses) and return kind="reply"
// with a natural conversational response in Told without starting a task.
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
		if !IsBotIntakeDecisionPrompt(system) {
			t.Fatalf("expected unified LLM decision prompt, got:\n%s", system)
		}
		if !strings.Contains(user, "你好：）") {
			t.Fatalf("the prompt lost the words: %s", user)
		}
		return `{"kind":"reply","run":0,"instruction":"","ack":"你好呀，我在的。","told":"你好呀，我在的。\n有什么想聊的或要我办的事直接说就行。","pace":"reply"}`, nil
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
	if !strings.Contains(got.Told, "\n") || strings.TrimSpace(got.Ack) == "" {
		t.Fatalf("expected multi-line conversational reply preserved in Told, got: %+v", got)
	}
	if strings.Contains(got.Ack, "收到") || strings.Contains(got.Ack, "这就开始做") {
		t.Fatalf("the greeting was answered like a task receipt: %q", got.Ack)
	}
}

// When the classifier returns kind="reply" without a body (e.g. from a compact
// pass), IntakeBotMessage runs the dedicated tool-free chat reply pass in the
// user's language and never opens a task.
func TestIntakeEmptyReplyRunsMultilingualChatPass(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	var sawDecision, sawChat bool
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "こんにちは！元気？",
		Lang:    "ja",
	}, func(_ context.Context, system, user string) (string, error) {
		if IsBotIntakeDecisionPrompt(system) {
			sawDecision = true
			return `{"kind":"reply","run":0,"instruction":"","ack":"","told":"","pace":"reply"}`, nil
		}
		if IsBotSmallTalkPrompt(system) {
			sawChat = true
			if !strings.Contains(user, "こんにちは！元気？") {
				t.Fatalf("chat prompt lost user message: %s", user)
			}
			return `{"reply":"こんにちは！元気ですよ。今日はどんなお手伝いをしましょうか？"}`, nil
		}
		t.Fatalf("unexpected prompt: %s", system)
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawDecision || !sawChat {
		t.Fatalf("expected decision + chat reply pass, sawDecision=%v sawChat=%v", sawDecision, sawChat)
	}
	if got.Kind != "reply" || got.Instruction != "" || !strings.Contains(got.Told, "こんにちは") {
		t.Fatalf("unexpected chat reply result: %+v", got)
	}
}

// When the model is down, greetings fail safe and never start a task.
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
	if got.Kind == "new" {
		t.Fatalf("the greeting became a task: %+v", got)
	}
	if got.Kind != "ask" || !got.Spec {
		t.Fatalf("expected fail-safe undecided spec hold, got: %+v", got)
	}
}

// Structural-only fallback: pure punctuation/emoji settles as a reaction reply;
// every worded message marks Undecided (no keyword guessing across languages,
// and never blindly launching kind="new").
func TestIntakeFallbackDecisionIsStructuralAndFailSafe(t *testing.T) {
	react := intakeFallbackDecision("👍", "timeout", "", "", nil)
	if react.Kind != "reply" || react.Reason != "reaction" || react.Undecided {
		t.Fatalf("expected structural reaction reply, got: %+v", react)
	}
	for _, tc := range []struct {
		content string
		phase   string
	}{
		{"你不好", ""},
		{"确认", "execute"},
		{"打开报表", "execute"},
		{"hello there", ""},
		{"check my tasks", "execute"},
	} {
		got := intakeFallbackDecision(tc.content, "timeout", "", tc.phase, nil)
		if got.Kind != "reply" || !got.Undecided || got.Instruction != "" {
			t.Fatalf("intakeFallbackDecision(%q, %q) = %+v, want Undecided non-task reply", tc.content, tc.phase, got)
		}
	}
}

// The srv logs both passes under [bot-intake], so it has to be able to
// tell them apart: a slow chat pass vs a decision pass.
func TestIsBotSmallTalkPromptTellsTheTwoPassesApart(t *testing.T) {
	if !IsBotSmallTalkPrompt(botSmallTalkSystem) {
		t.Fatal("the greeting prompt is not recognised")
	}
	if !IsBotSmallTalkPrompt(botChatReplySystem) {
		t.Fatal("the chat reply prompt is not recognised")
	}
	if IsBotSmallTalkPrompt(botIntakeSystem) {
		t.Fatal("the decision prompt is taken for a chat prompt")
	}
	if !IsBotIntakeDecisionPrompt(botIntakeSystem) || !IsBotIntakeDecisionPrompt(botIntakeFallbackSystem) {
		t.Fatal("the decision prompts are not recognised")
	}
	if rf := BotIntakeResponseFormat(); rf["type"] != "json_schema" {
		t.Fatalf("unexpected intake response format: %#v", rf)
	}
	if rf := BotChatReplyResponseFormat(); rf["type"] != "json_schema" {
		t.Fatalf("unexpected chat response format: %#v", rf)
	}
}

// Work keeps the decision prompt.
func TestIntakeKeepsWorkOnTheDecisionPath(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	var usedDecision bool
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "你好，帮我查一下上海天气",
		Lang:    "zh-Hans",
	}, func(_ context.Context, system, _ string) (string, error) {
		usedDecision = IsBotIntakeDecisionPrompt(system)
		return `{"kind":"new","run":0,"instruction":"查询上海天气","ack":"我来查上海天气。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !usedDecision {
		t.Fatal("work message did not use the decision prompt")
	}
	if got.Kind != "new" || got.Instruction != "查询上海天气" {
		t.Fatalf("work message = %+v", got)
	}
}

func TestParseChatReplyAcceptsAlternateJSONKeys(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"reply":"你好，有什么可以帮你的？"}`, "你好，有什么可以帮你的？"},
		{`{"told":"こんにちは、お手伝いしましょうか？"}`, "こんにちは、お手伝いしましょうか？"},
		{`{"ack":"Hi there!"}`, "Hi there!"},
		{`{"text":"Bonjour !"}`, "Bonjour !"},
		{`{"content":"Hola!"}`, "Hola!"},
		{`{"reply":""}`, ""},
		{`{"broken":`, ""},
	}
	for _, tc := range cases {
		if got := parseChatReply(tc.raw); got != tc.want {
			t.Fatalf("parseChatReply(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseBotIntakeToleratesNonObjectScheduleAndSurroundingBraces(t *testing.T) {
	for _, raw := range []string{
		`{"kind":"reply","run":0,"ack":"好的，下次我会过一段时间再复查状态。","told":"好的，下次我会过一段时间再复查状态。","pace":"reply","schedule":""}`,
		`{"kind":"reply","run":0,"ack":"好的","told":"好的","pace":"reply","schedule":"none"}`,
		`{"kind":"reply","run":0,"ack":"好的","told":"好的","pace":"reply","schedule":false}`,
		`Notes: {not json} -> {"kind":"reply","run":0,"ack":"好的","told":"好的","pace":"reply"} trailing {ignored}`,
		`Prose with "unbalanced quote before JSON {"kind":"reply","run":0,"ack":"好的","told":"好的","pace":"reply"}`,
	} {
		got, ok := parseBotIntake(raw)
		if !ok {
			t.Fatalf("parseBotIntake(%q) failed, want ok", raw)
		}
		if got.Kind != "reply" || got.Schedule != nil {
			t.Fatalf("parseBotIntake(%q) = %+v, want kind=reply schedule=nil", raw, got)
		}
	}
}
