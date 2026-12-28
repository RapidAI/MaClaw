package agentservice

import "testing"

func TestInternalTurnClientMessageIDDistinguishesRelayedFromCommitmentAnswers(t *testing.T) {
	relayed := []string{
		"m-gui-1",
		"bot-turn-1798030307925881688",
		"desktop-bot-my04ww7y-cf69c0834f80",
	}
	for _, id := range relayed {
		if internalTurnClientMessageID(id) {
			t.Fatalf("internalTurnClientMessageID(%q) = true, want false (relayed turn already delivers reply)", id)
		}
	}
	internal := []string{
		"",
		"sched-123",
		"commitment-wakeup:cid:wake_1",
		"commitment-answer:cid:wake_1",
		"commitment-answer:commitment_eed147f4:bot-turn-1798030307925881688",
		"commitment-answer:commitment_51fd47ad:desktop-bot-my04ww7y-cf69c0834f80",
	}
	for _, id := range internal {
		if !internalTurnClientMessageID(id) {
			t.Fatalf("internalTurnClientMessageID(%q) = false, want true (commitment wakeup runs are not polled by Hub)", id)
		}
	}
}
