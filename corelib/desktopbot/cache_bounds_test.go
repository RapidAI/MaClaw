package desktopbot

import (
	"fmt"
	"testing"
	"time"
)

func TestRememberProgressStaysBounded(t *testing.T) {
	ResetProgressCopies()
	t.Cleanup(ResetProgressCopies)

	for i := 0; i < progressCopiesMaxEntries+20; i++ {
		RememberProgress(fmt.Sprintf("task-%d", i), Sections{
			WhereWeAre:   "working",
			NextStep:     "next",
			OpenProblems: ProgressOpenNone,
		}, fmt.Sprintf("/home/desktop/task/task-%d/progress.md", i))
	}
	live := 0
	progressCopies.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > progressCopiesMaxEntries {
		t.Fatalf("progressCopies size = %d, want <= %d", live, progressCopiesMaxEntries)
	}
	newest := fmt.Sprintf("task-%d", progressCopiesMaxEntries+19)
	if _, ok := RecallProgress(newest); !ok {
		t.Fatalf("newest progress copy %q was evicted", newest)
	}
}

func TestConversationGateStaysBounded(t *testing.T) {
	ResetToolSessionState()
	t.Cleanup(ResetToolSessionState)

	for i := 0; i < conversationGatesMaxEntries+20; i++ {
		g := ConversationGate("bot-1", fmt.Sprintf("conv-%d", i))
		if g == nil {
			t.Fatal("ConversationGate returned nil")
		}
	}
	live := 0
	conversationGates.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > conversationGatesMaxEntries {
		t.Fatalf("conversationGates size = %d, want <= %d", live, conversationGatesMaxEntries)
	}
}

func TestNextSpillSeqStaysBounded(t *testing.T) {
	ResetToolSessionState()
	t.Cleanup(ResetToolSessionState)

	for i := 0; i < spillSeqsMaxEntries+20; i++ {
		if seq := NextSpillSeq("bot-1", fmt.Sprintf("conv-%d", i)); seq != 1 {
			t.Fatalf("first spill seq = %d, want 1", seq)
		}
	}
	live := 0
	spillSeqs.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > spillSeqsMaxEntries {
		t.Fatalf("spillSeqs size = %d, want <= %d", live, spillSeqsMaxEntries)
	}
}

func TestDangerHoldsAndAsksStayBounded(t *testing.T) {
	ResetDangerState()
	t.Cleanup(ResetDangerState)

	base := DangerNow()
	for i := 0; i < dangerHoldsMaxEntries+20; i++ {
		GateDanger(DangerInput{
			Key:  fmt.Sprintf("hold-%d", i),
			Call: DangerCall{Action: "bash", Command: "git push origin main"},
			Now:  base.Add(time.Duration(i) * time.Second),
		})
	}
	holds := 0
	dangerHolds.Range(func(_, _ any) bool {
		holds++
		return true
	})
	if holds > dangerHoldsMaxEntries {
		t.Fatalf("dangerHolds size = %d, want <= %d", holds, dangerHoldsMaxEntries)
	}
	if _, ok := dangerHolds.Load(fmt.Sprintf("hold-%d", dangerHoldsMaxEntries+19)); !ok {
		t.Fatal("newest dangerHold entry was evicted")
	}

	for i := 0; i < dangerAsksMaxEntries+20; i++ {
		NoteDangerAsk([]string{fmt.Sprintf("ask-%d", i)}, ConnectorAsk{Text: "confirm?"})
	}
	asks := 0
	dangerAsks.Range(func(_, _ any) bool {
		asks++
		return true
	})
	if asks > dangerAsksMaxEntries {
		t.Fatalf("dangerAsks size = %d, want <= %d", asks, dangerAsksMaxEntries)
	}
	if _, ok := PeekDangerAsk(fmt.Sprintf("ask-%d", dangerAsksMaxEntries+19)); !ok {
		t.Fatal("newest dangerAsk entry was evicted")
	}
}

func TestPlanAsksStaysBounded(t *testing.T) {
	ResetPhaseMemory()
	t.Cleanup(ResetPhaseMemory)

	for i := 0; i < planAsksMaxEntries+20; i++ {
		NotePlanAsk("t1", "u1", fmt.Sprintf("bot-%d", i), fmt.Sprintf("ask-%d", i), fmt.Sprintf("run-%d", i))
	}
	live := 0
	planAsks.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > planAsksMaxEntries {
		t.Fatalf("planAsks size = %d, want <= %d", live, planAsksMaxEntries)
	}
	newest := planAsksMaxEntries + 19
	if !ConsumePlanAsk("t1", "u1", fmt.Sprintf("bot-%d", newest), fmt.Sprintf("ask-%d", newest), "") {
		t.Fatal("newest planAsk entry was evicted")
	}
}
