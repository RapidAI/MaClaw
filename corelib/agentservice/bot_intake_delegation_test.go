package agentservice

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// The commonest delegation names the action and not the choice:
// 「你自己根据实际情况生成样本」. The fixed phrase table can only name
// the choices a person spells out, so this sentence read as no delegation
// at all and the bot asked the same open point again.
func TestSpecContentDelegatesReadsTheBareSelfForm(t *testing.T) {
	for _, yes := range []string{
		"你自己根据实际情况生成样本，调用llm生成",
		"你们自己看着办",
		"你看着办就行",
		"你自己决定长度",
	} {
		if !specContentDelegates(yes) {
			t.Fatalf("delegation missed: %q", yes)
		}
	}
	for _, no := range []string{
		// A negation forbids the assistant's own choice.
		"不要你自己决定",
		"别让你自己来",
		// A possessive names the person's own thing, not a choice handed
		// over.
		"你自己的账号",
		"你们自己的机器",
	} {
		if specContentDelegates(no) {
			t.Fatalf("not a delegation: %q", no)
		}
	}
}

// The model never read the sentence, but a delegation is read locally:
// the person handed the open point back to the assistant, so the work
// starts instead of asking the same question again. This is the field
// case: the classifier timed out, the card stayed open, and the bot
// asked 「标注数据从哪来」 over and over (hub3, 2026-12-12).
func TestDelegationStartsTheWorkWhenTheClassifierMisses(t *testing.T) {
	for _, miss := range []string{"timeout", "classifier unavailable"} {
		t.Run(miss, func(t *testing.T) {
			desktopbot.ResetSpecMemory()
			t.Cleanup(desktopbot.ResetSpecMemory)
			prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
			BotIntakeBudget = 60 * time.Millisecond
			BotIntakeFallbackBudget = 60 * time.Millisecond
			t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

			svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
			defer svc.Close()
			desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来")
			got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
				BotID:   "bot_p",
				Content: "你自己根据实际情况生成样本，调用llm生成",
			}, func(ctx context.Context, _, _ string) (string, error) {
				if miss == "timeout" {
					<-ctx.Done()
					return "", ctx.Err()
				}
				return "", errors.New("provider is down")
			})
			if err != nil {
				t.Fatalf("intake: %v", err)
			}
			if got.Kind != "new" || got.Phase != "execute" {
				t.Fatalf("the delegation did not start the work: %+v", got)
			}
			if strings.Contains(got.Instruction, "还缺：") {
				t.Fatalf("the open point stayed on the order: %q", got.Instruction)
			}
			if !strings.Contains(got.Instruction, "你自己根据实际情况生成样本") {
				t.Fatalf("the delegation did not reach the order: %q", got.Instruction)
			}
			if got.Ack != "我按这个做。" {
				t.Fatalf("the ack = %q", got.Ack)
			}
		})
	}
}

// The classifier did read the sentence, but it answered with a question
// while the open point was still there. The delegation settles the card
// anyway: the person handed the choice over.
func TestDelegationClosesTheGapWhenTheClassifierAsks(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "你自己根据实际情况生成样本，调用llm生成",
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来","ack":"标注数据从哪来？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delegation stayed a question: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺：") {
		t.Fatalf("the open point stayed on the order: %q", got.Instruction)
	}
}

// The delegation is already on the card: the person wrote it on 这次补充
// and the next message only says 「继续呀」. The card still holds the
// person's own words, so the delegation settles the open point.
func TestDelegationOnTheCardSettlesTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来\n这次补充：你自己根据实际情况生成样本")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "继续呀",
	}, func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delegation on the card did not start the work: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺：") {
		t.Fatalf("the open point stayed on the order: %q", got.Instruction)
	}
}

// A delegation settles an open point; nothing else does. A message that
// neither delegates nor answers the open point must still be a question,
// or the card would close itself and the work would start on a guess.
func TestUnsettledSpecWithoutADelegationStaysAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "还没想好",
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来","ack":"标注数据从哪来？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("the open point closed itself: %+v", got)
	}
	if !strings.Contains(got.Ack, "标注数据") {
		t.Fatalf("the question does not name the open point: %q", got.Ack)
	}
}

// The classifier named no spec, but the card was already open and the
// person delegated. The card runs instead of being asked about again.
func TestDelegationRunsTheCardWhenTheClassifierNamedNoSpec(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：生成一批标注样本\n完成标准：样本可用\n还缺：标注数据从哪来")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "你自己根据实际情况生成样本，调用llm生成",
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"instruction":"生成一批标注样本","ack":"我来生成样本。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delegation did not start the work: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺：") {
		t.Fatalf("the open point stayed on the order: %q", got.Instruction)
	}
	if !strings.Contains(got.Instruction, "完成标准：样本可用") {
		t.Fatalf("the card did not become the order: %q", got.Instruction)
	}
	if !strings.Contains(got.Instruction, "你自己根据实际情况生成样本") {
		t.Fatalf("the delegation did not reach the order: %q", got.Instruction)
	}
}
