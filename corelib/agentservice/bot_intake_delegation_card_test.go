package agentservice

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A card that settles into a run is gone. The timeout path leaves
// IntakeBotMessage before syncOpenSpec runs, so it has to clear the card
// itself: a card left open settles again on the next message and starts a
// second run of the same work.
func TestTheTimeoutPathClearsTheCardItSettled(t *testing.T) {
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
		Content: "你自己按实际情况生成样本",
	}, func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delegation did not start the work: %+v", got)
	}
	if card := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"); card != "" {
		t.Fatalf("the settled card stayed open: %q", card)
	}
}
