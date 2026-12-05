package agentservice

import (
	"context"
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
