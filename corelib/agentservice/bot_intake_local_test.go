package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// fakeLocalDecider answers with a fixed answer, or abstains.
type fakeLocalDecider struct {
	answer string
	ok     bool
	seen   string
}

func (f *fakeLocalDecider) DecideIntake(ctx context.Context, p Principal, in BotIntakeInput, content string, running []BotIntakeRun) (string, bool) {
	f.seen = content
	return f.answer, f.ok
}

// The local decision model gets the first word, and a sure answer saves
// the remote call entirely.
func TestLocalDeciderAnswersBeforeTheRemoteModel(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	dec := &fakeLocalDecider{ok: true, answer: `{"kind":"new","instruction":"把报表整理好","pace":"direct","phase":"execute"}`}
	svc.SetLocalIntakeDecider(dec)
	remoteCalled := false
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "把报表整理好"}, func(context.Context, string, string) (string, error) {
		remoteCalled = true
		return `{"kind":"reply","ack":"在的"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if remoteCalled {
		t.Fatal("the remote model decided although the local model was sure")
	}
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new: %+v", got.Kind, got)
	}
	if got.Instruction != "把报表整理好" {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if dec.seen != "把报表整理好" {
		t.Fatalf("the decider saw %q", dec.seen)
	}
}

// An abstention is not a failure: the remote decision model decides,
// exactly as it does today.
func TestLocalDeciderAbstentionHandsTheDecisionBack(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	svc.SetLocalIntakeDecider(&fakeLocalDecider{ok: false})
	remoteCalled := false
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "在吗"}, func(context.Context, string, string) (string, error) {
		remoteCalled = true
		return `{"kind":"reply","ack":"在的"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if !remoteCalled {
		t.Fatal("an abstention did not reach the remote model")
	}
	if got.Kind != "reply" {
		t.Fatalf("kind = %q, want reply: %+v", got.Kind, got)
	}
}

// A local answer the parser cannot read is a miss, not a decision, and must
// reach the full first-pass remote prompt rather than degrading to the late pass.
func TestALocalAnswerTheParserCannotReadFallsBackToTheRemoteModel(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	svc.SetLocalIntakeDecider(&fakeLocalDecider{ok: true, answer: "not json at all"})
	remoteCalled := false
	gotFullPrompt := false
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "把报表整理好"}, func(_ context.Context, system, _ string) (string, error) {
		remoteCalled = true
		if strings.Contains(system, "Decision priority") {
			gotFullPrompt = true
		}
		return `{"kind":"new","instruction":"把报表整理好","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if !remoteCalled {
		t.Fatal("an unreadable local answer was taken as a decision")
	}
	if !gotFullPrompt {
		t.Fatal("unreadable local answer skipped the full first-pass prompt and fell back to the compact late prompt")
	}
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new: %+v", got.Kind, got)
	}
}

func TestLocalDeciderIsSkippedWhileOpenSpecCardIsActive(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	t.Cleanup(func() { desktopbot.ClearSpec(p.TenantID, p.UserID, "bot_spec_local") })
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_spec_local", "目标：发送周报\n还缺：收件人邮箱")

	dec := &fakeLocalDecider{ok: true, answer: `{"kind":"new","instruction":"alice@example.com","pace":"direct","phase":"execute"}`}
	svc.SetLocalIntakeDecider(dec)
	remoteCalled := false
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_spec_local", Content: "alice@example.com"}, func(context.Context, string, string) (string, error) {
		remoteCalled = true
		return `{"kind":"new","instruction":"目标：发送周报给 alice@example.com","ack":"好，我把周报发给 alice@example.com。","pace":"direct","phase":"execute","spec":true}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if !remoteCalled {
		t.Fatal("local decider hijacked an active open spec card")
	}
	if dec.seen != "" {
		t.Fatalf("local decider should not have been invoked while spec card is open, saw %q", dec.seen)
	}
	if got.Kind != "new" || !strings.Contains(got.Instruction, "alice@example.com") {
		t.Fatalf("unexpected settled spec result: %+v", got)
	}
}

// Without a local decider the path is the one it always was.
func TestNoLocalDeciderLeavesTheRemoteModelInCharge(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	remoteCalled := false
	if _, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "在吗"}, func(context.Context, string, string) (string, error) {
		remoteCalled = true
		return `{"kind":"reply","ack":"在的"}`, nil
	}); err != nil {
		t.Fatalf("intake: %v", err)
	}
	if !remoteCalled {
		t.Fatal("the remote model was skipped without a local decider")
	}
}
