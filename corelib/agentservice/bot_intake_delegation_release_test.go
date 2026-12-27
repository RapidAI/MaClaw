package agentservice

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A delegation already on the card waits for the word that releases it. A
// remark that says nothing about the order is not that word: the card stays
// open, or any chat line would start the work.
func TestADelegationOnTheCardWaitsForTheWordThatReleasesIt(t *testing.T) {
	for _, content := range []string{"今天真累啊", "对了明天几点开会"} {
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
			Content: content,
		}, func(ctx context.Context, _, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		if err != nil {
			t.Fatalf("intake: %v", err)
		}
		if got.Kind == "new" {
			t.Fatalf("a remark started the work: %+v", got)
		}
	}
}

// A person who holds the work back wins over a delegation the card already
// carries. The newest word is the one that counts.
func TestAHoldBackBeatsTheDelegationOnTheCard(t *testing.T) {
	for _, content := range []string{"等等先别开始", "先等等，我想想"} {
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
			Content: content,
		}, func(ctx context.Context, _, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		if err != nil {
			t.Fatalf("intake: %v", err)
		}
		if got.Kind == "new" {
			t.Fatalf("a hold-back started the work: %+v", got)
		}
	}
}
