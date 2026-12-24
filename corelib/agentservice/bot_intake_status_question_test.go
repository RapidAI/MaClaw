package agentservice

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Status questions in ANY language go through the multilingual structured LLM
// classifier (zero keyword bypasses) and return kind="status" with the model-
// extracted target topic ("" for general, "__schedules__" for timers, or a
// concise task topic) and empty Ack.
func TestIntakeStatusQuestionRoutesViaMultilingualLLM(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	cases := []struct {
		content string
		lang    string
		llmJSON string
		want    string
	}{
		{"已经改完了？", "zh-Hans", `{"kind":"status","run":0,"instruction":"","ack":"","pace":"status"}`, ""},
		{"What tasks are running right now?", "en", `{"kind":"status","run":0,"instruction":"","ack":"","pace":"status"}`, ""},
		{"定期スケジュールの一覧を見せて", "ja", `{"kind":"status","run":0,"instruction":"__schedules__","ack":"","pace":"status"}`, "__schedules__"},
		{"How is the Linux build going?", "en", `{"kind":"status","run":0,"instruction":"Linux build","ack":"","pace":"status"}`, "Linux build"},
	}
	for _, tc := range cases {
		var calls atomic.Int32
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
			BotID:   "bot_p",
			Content: tc.content,
			Lang:    tc.lang,
			Running: []BotIntakeRun{{RunID: "run_a", Task: "Linux build"}},
		}, func(_ context.Context, system, _ string) (string, error) {
			calls.Add(1)
			if !IsBotIntakeDecisionPrompt(system) {
				t.Fatalf("expected decision prompt for %q", tc.content)
			}
			return tc.llmJSON, nil
		})
		if err != nil {
			t.Fatalf("%q: %v", tc.content, err)
		}
		if calls.Load() != 1 {
			t.Fatalf("%q: expected 1 LLM call, got %d", tc.content, calls.Load())
		}
		if got.Kind != "status" || got.Pace != "status" || got.Ack != "" || got.Instruction != tc.want {
			t.Fatalf("%q -> %+v, want status instruction=%q", tc.content, got, tc.want)
		}
	}
}

// When the classifier is down, a status question in any language fails safe
// and NEVER launches a new desktop task.
func TestIntakeStatusQuestionNeverBecomesATaskWhenModelDown(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"已经改完了？", "is it done yet?", "進捗どう？"} {
		desktopbot.ResetSpecMemory()
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
			BotID:   "bot_p",
			Content: content,
			Lang:    "zh-Hans",
			Running: []BotIntakeRun{{RunID: "run_a", Task: "把 Linux 桌面这轮修改做完"}},
		}, func(context.Context, string, string) (string, error) {
			return "", errors.New("provider is down")
		})
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if got.Kind == "new" {
			t.Fatalf("the status question %q started a task when model was down: %+v", content, got)
		}
	}
}

// A question that carries work is work: it reaches the decision model and
// routes as kind="new".
func TestIntakeKeepsAWorkOrderThatLooksLikeAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "能帮我把这份报告改成 PDF 吗？",
		Lang:    "zh-Hans",
	}, func(context.Context, string, string) (string, error) {
		calls.Add(1)
		return `{"kind":"new","run":0,"instruction":"把这份报告改成 PDF","ack":"我把报告转成 PDF。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("the work question asked the decision model %d times", calls.Load())
	}
	if got.Kind != "new" || got.Instruction != "把这份报告改成 PDF" {
		t.Fatalf("the work question became %+v", got)
	}
}

// Both the primary and fallback intake prompts must keep "status" scoped to
// the live task table (no history/deliverables), so follow-up questions about
// delivered work route to the worker instead of returning "nothing running".
func TestIntakeStatusPromptsExcludeDeliverableFollowUps(t *testing.T) {
	for name, prompt := range map[string]string{
		"primary":  botIntakeSystem,
		"fallback": botIntakeFallbackSystem,
	} {
		for _, sub := range []string{"live task table", "verification", "quality"} {
			if !strings.Contains(prompt, sub) {
				t.Fatalf("%s prompt missing %q", name, sub)
			}
		}
	}
}
