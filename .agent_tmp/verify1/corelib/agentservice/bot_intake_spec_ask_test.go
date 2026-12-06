package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// An unsettled spec must not start the run, whatever sentence the model
// wrote. The person is the one who settles it, so the turn stays a
// question until they answer.
func TestUnsettledSpecStaysAQuestionWhenTheModelWroteAStatement(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "做一份周报"
	statement := "我这就整理周报。"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"` + statement + `","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" || !got.Spec {
		t.Fatalf("an unsettled spec started the run: %+v", got)
	}
	if !intakeAskActionable(got.Ack) {
		t.Fatalf("the person got a statement instead of a question: %q", got.Ack)
	}
	if got.Instruction != "周报，收件人未定" {
		t.Fatalf("the spec draft was lost: %q", got.Instruction)
	}
}

// A model that opens a spec on a draft that already looks complete is
// contradicting itself. The work still waits: the person settles it, and
// asking costs one turn while starting incomplete work cannot be undone.
func TestUnsettledSpecWaitsEvenWhenTheDraftLooksComplete(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	statement := "我做成周报发给老王。"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"把表格做成周报发给老王","ack":"` + statement + `","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" || !got.Spec {
		t.Fatalf("the spec ran without the person: %+v", got)
	}
	if !intakeAskActionable(got.Ack) {
		t.Fatalf("the person got a statement instead of a question: %q", got.Ack)
	}
}

// The question names the open point when the draft carries one, and the
// person's answer settles the work instead of leaving it waiting.
func TestUnsettledSpecAsksTheOpenPointAndSettlesOnTheAnswer(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	statement := "我这就整理周报。"
	first, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：周报\n还缺：收件人","ack":"` + statement + `","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if first.Kind != "ask" || first.Phase != "plan" || !first.Spec {
		t.Fatalf("the spec ran without the person: %+v", first)
	}
	if !strings.Contains(first.Ack, "收件人") {
		t.Fatalf("the question does not name the open point: %q", first.Ack)
	}
	second, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(_ context.Context, _, user string) (string, error) {
		if !strings.Contains(user, "还缺：收件人") {
			t.Fatalf("the follow-up lost the spec:\n%s", user)
		}
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"把表格做成周报发给老王","ack":"我做成周报发给老王。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if second.Kind != "new" || second.Phase != "execute" {
		t.Fatalf("the answer did not settle the work: %+v", second)
	}
}

// A question that is only about the account, the login or publish-versus-
// draft is not a user question: the run observes those. It must not hold
// the work, not even when a spec is open.
func TestRuntimeDefaultQuestionDoesNotHoldAnOpenSpec(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "从 Hugging Face 找一篇热门论文，做成图文综述后，发到 CSDN、小红书和知乎"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"发一篇图文综述到 CSDN、小红书和知乎","ack":"使用哪个账号发布？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("a runtime-default question held the work: %+v", got)
	}
	if strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("the person was asked a runtime question: %q", got.Ack)
	}
}
