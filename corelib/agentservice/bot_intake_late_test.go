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

// The first pass over a message did not come back. The late pass decides
// the same message, so the route and the first line stay the model's own
// instead of a task named after the person's own words.
func TestIntakeLatePassDecidesAfterTheFirstMisses(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "继续",
		Lang:    "zh-Hans",
		Earlier: []string{"用户: 把黄仁勋的演讲稿整理成带照片的简历"},
		Running: []BotIntakeRun{{RunID: "run_a", Task: "整理黄仁勋的演讲稿，做成带照片的简历"}},
	}
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(ctx context.Context, system, user string) (string, error) {
		if calls.Add(1) == 1 {
			// The first pass never comes back.
			<-ctx.Done()
			return "", ctx.Err()
		}
		if system != botIntakeFallbackSystem {
			t.Fatalf("the late pass answered another prompt:\n%s", system)
		}
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("the late pass has no deadline")
		}
		left := time.Until(deadline)
		if left > BotIntakeFallbackBudget || left < BotIntakeFallbackBudget/2 {
			t.Fatalf("the late pass budget is %s, not %s", left, BotIntakeFallbackBudget)
		}
		return `{"kind":"continue","run":1,"ack":"简历还在整理，我把剩下的照片补上。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("the message was decided in %d passes", calls.Load())
	}
	if got.Kind != "continue" || got.RunID != "run_a" {
		t.Fatalf("the late decision = %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the late continue carried a work order: %q", got.Instruction)
	}
	if !strings.Contains(got.Ack, "简历") {
		t.Fatalf("the late ack did not name the work: %q", got.Ack)
	}
}

// When the late pass misses too, the words start no task. The fallback is
// a second chance, not a different rule: when both chances are gone, the
// decision was never made, and a message that was never understood must
// not become a job with the person's own words as the order.
func TestIntakeLatePassMissKeepsTheWordsOutOfTheTaskPath(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{BotID: "bot_p", Content: "继续", Lang: "zh-Hans"}
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		calls.Add(1)
		return "", errors.New("provider is down")
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("the message was decided in %d passes", calls.Load())
	}
	if got.Kind == "new" {
		t.Fatalf("the words started their own task: %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the words kept an order: %q", got.Instruction)
	}
	if got.Reason != "classifier unavailable" {
		t.Fatalf("the miss is not named: %q", got.Reason)
	}
}

// Several jobs run and the words do not say which. The late answer asks
// instead of picking, and the question survives the late pass.
func TestIntakeLatePassKeepsTheQuestionWhenSeveralJobsRun(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "继续",
		Lang:    "zh-Hans",
		Earlier: []string{"用户: 帮我把上周的订单报表整理一下"},
		Running: []BotIntakeRun{
			{RunID: "run_a", Task: "整理上周订单报表"},
			{RunID: "run_b", Task: "给供应商写催货邮件"},
		},
	}
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, _ string) (string, error) {
		if calls.Add(1) == 1 {
			return "", errors.New("provider is down")
		}
		if system != botIntakeFallbackSystem {
			t.Fatalf("the late pass answered another prompt:\n%s", system)
		}
		return `{"kind":"ask","run":0,"commitment":"","instruction":"","ack":"订单报表和催货邮件都在跑，续哪件？","pace":"ask","phase":"execute"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("the message was decided in %d passes", calls.Load())
	}
	if got.Kind != "ask" || got.RunID != "" || got.CommitmentID != "" {
		t.Fatalf("ask = %+v", got)
	}
	if !strings.Contains(got.Ack, "续哪件") {
		t.Fatalf("the question was lost: %q", got.Ack)
	}
}

// A late answer may not open a spec. The rules that decide what may be
// defaulted are the most intricate part of the contract and they are not
// in the late prompt, so a degraded decision would open cards the full
// pass would have started. A spec card outlives the turn that made it.
func TestIntakeLatePassNeverOpensASpec(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{BotID: "bot_p", Content: "做一份周报", Lang: "zh-Hans"}
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, _ string) (string, error) {
		if calls.Add(1) == 1 {
			return "", errors.New("provider is down")
		}
		return `{"kind":"new","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"发给谁？","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec {
		t.Fatalf("the late answer opened a spec: %+v", got)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the late answer left a spec card behind")
	}
	if got.Kind == "ask" && got.Phase == "plan" {
		t.Fatalf("the late answer stopped for a spec question: %+v", got)
	}
}

// A timer request that misses the first pass can still arm its timer on
// the late answer. The schedule rules are complete in the late prompt, so
// the timer does not fall back to a plain task that runs once.
func TestIntakeLatePassArmsATimer(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{BotID: "bot_p", Content: "每天早上八点给我做简报", Lang: "zh-Hans"}
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, _ string) (string, error) {
		if calls.Add(1) == 1 {
			return "", errors.New("provider is down")
		}
		return `{"kind":"schedule","run":0,"instruction":"每天早上八点做一份简报","ack":"每天早上八点的简报记下了。","pace":"schedule","schedule":{"mode":"create","name":"brief","hour":8,"minute":0}}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "schedule" || got.Schedule == nil {
		t.Fatalf("the late answer lost the timer: %+v", got)
	}
	if got.Schedule.Hour == nil || *got.Schedule.Hour != 8 || got.Schedule.Minute == nil || *got.Schedule.Minute != 0 {
		t.Fatalf("the late answer lost the clock: %+v", got.Schedule)
	}
	if !strings.Contains(got.Ack, "八点") {
		t.Fatalf("the late ack did not name the time: %q", got.Ack)
	}
}

// The late pass answers the same contract. A shorter prompt is not a
// smaller one: the route and the first line are still the model's own.
func TestIntakeFallbackPromptKeepsTheContract(t *testing.T) {
	system := botIntakeFallbackSystemFor(false)
	for _, want := range []string{
		"- kind: one of new, supplement, change, stop, pause, continue, reply, ask, schedule, status.",
		"- run: the number of the running task",
		"never invent one",
		"- spec: false.",
		"- schedule: an object only when kind is schedule.",
		"For supplement or change it is the whole updated order",
		"ack must name that work",
		"the ack asks which one they mean",
		"A bare 继续 with nothing running is kind reply",
		"Neither one is kind new",
		"Do not point at a position in a list",
		"do not summarize the request back",
		"Do not promise a later report",
		"say it in that persona's voice",
	} {
		if !strings.Contains(system, want) {
			t.Fatalf("the late decision prompt lacks %q:\n%s", want, system)
		}
	}
}
