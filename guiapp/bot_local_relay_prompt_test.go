package guiapp

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

func addPendingLocalRelayPrompt(t *testing.T, id string, p localrelay.Prompt, ch chan localrelay.Answer) {
	t.Helper()
	localRelayState.mu.Lock()
	if localRelayState.pending == nil {
		localRelayState.pending = map[string]localRelayPending{}
	}
	localRelayState.pending[id] = localRelayPending{prompt: p, answer: ch}
	localRelayState.mu.Unlock()
	t.Cleanup(func() {
		localRelayState.mu.Lock()
		delete(localRelayState.pending, id)
		localRelayState.mu.Unlock()
	})
}

func TestSettleLocalRelayPromptsForReleasesTheCallersQuestion(t *testing.T) {
	ch := make(chan localrelay.Answer, 1)
	addPendingLocalRelayPrompt(t, "prompt-full", localrelay.Prompt{ID: "prompt-full", Caller: string(localrelay.CallerMBot), Kind: "read"}, ch)

	// The waiter locks the same mutex while finishing, as askLocalRelay does.
	got := make(chan localrelay.Answer, 1)
	go func() {
		ans := <-ch
		localRelayState.mu.Lock()
		delete(localRelayState.pending, "prompt-full")
		localRelayState.mu.Unlock()
		got <- ans
	}()
	s := localrelay.Settings{Callers: map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot): {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeAsk},
	}}.Normalize()
	settleLocalRelayPromptsFor(s, localrelay.CallerMBot)
	select {
	case ans := <-got:
		if ans != localrelay.AnswerOnce {
			t.Fatalf("answer %q", ans)
		}
	case <-time.After(time.Second):
		t.Fatal("the question stayed open")
	}
}

// Switching the MBot to full access must not answer a cloud agent's pending
// question, nor an MBot question for the kind of access that is still ask.
func TestSettleLocalRelayPromptsForLeavesOtherCallersAlone(t *testing.T) {
	mbot := make(chan localrelay.Answer, 1)
	cloud := make(chan localrelay.Answer, 1)
	network := make(chan localrelay.Answer, 1)
	addPendingLocalRelayPrompt(t, "p-mbot", localrelay.Prompt{ID: "p-mbot", Caller: string(localrelay.CallerMBot), Kind: "read"}, mbot)
	addPendingLocalRelayPrompt(t, "p-cloud", localrelay.Prompt{ID: "p-cloud", Caller: string(localrelay.CallerCloudAgent), Kind: "read"}, cloud)
	addPendingLocalRelayPrompt(t, "p-net", localrelay.Prompt{ID: "p-net", Caller: string(localrelay.CallerMBot), Kind: "network"}, network)

	s := localrelay.Settings{Callers: map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot):       {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeAsk},
		string(localrelay.CallerCloudAgent): {Files: localrelay.AccessModeAsk, Network: localrelay.AccessModeAsk},
	}}.Normalize()
	settleLocalRelayPromptsFor(s, localrelay.CallerMBot)

	select {
	case ans := <-mbot:
		if ans != localrelay.AnswerOnce {
			t.Fatalf("mbot answer %q", ans)
		}
	default:
		t.Fatal("the MBot file question was not released")
	}
	select {
	case ans := <-cloud:
		t.Fatalf("a cloud agent question was answered %q by an MBot setting", ans)
	default:
	}
	select {
	case ans := <-network:
		t.Fatalf("an MBot network question was answered %q while network is still ask", ans)
	default:
	}
}

func TestSettleLocalRelayPromptsForDeniesWhenTurnedOff(t *testing.T) {
	ch := make(chan localrelay.Answer, 1)
	addPendingLocalRelayPrompt(t, "p-denied", localrelay.Prompt{ID: "p-denied", Caller: string(localrelay.CallerCloudAgent), Kind: "network"}, ch)
	s := localrelay.Settings{Callers: map[string]localrelay.CallerAccess{
		string(localrelay.CallerCloudAgent): {Files: localrelay.AccessModeAsk, Network: localrelay.AccessModeDenied},
	}}.Normalize()
	settleLocalRelayPromptsFor(s, localrelay.CallerCloudAgent)
	select {
	case ans := <-ch:
		if ans != localrelay.AnswerDeny {
			t.Fatalf("answer %q", ans)
		}
	default:
		t.Fatal("the refused question was not released")
	}
}
