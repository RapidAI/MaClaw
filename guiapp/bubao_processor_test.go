package guiapp

import (
	"sync"
	"testing"
	"time"
)

func TestBubaoSubmitTurnProcessesConcurrentlyWithoutBlocking(t *testing.T) {
	origEmit := bubaoProcessorEmitFn
	origChat := bubaoProcessorCasualChatFn
	t.Cleanup(func() {
		bubaoProcessorEmitFn = origEmit
		bubaoProcessorCasualChatFn = origChat
	})

	var mu sync.Mutex
	events := make([]BubaoTurnEvent, 0, 6)
	doneCh := make(chan BubaoTurnEvent, 6)
	bubaoProcessorEmitFn = func(a *App, event BubaoTurnEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		if event.Phase == "completed" || event.Phase == "failed" {
			doneCh <- event
		}
	}

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	bubaoProcessorCasualChatFn = func(a *App, req BubaoCasualChatRequest) BubaoCasualChatResult {
		if req.Text == "first" {
			close(firstEntered)
			<-releaseFirst
			return BubaoCasualChatResult{Handled: true, Reply: "reply-first", Source: "model"}
		}
		return BubaoCasualChatResult{Handled: true, Reply: "reply-second", Source: "model"}
	}

	app := &App{}
	ack1 := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "casual_chat", Text: "first", ForceChat: true})
	if !ack1.Accepted || ack1.TurnID == "" {
		t.Fatalf("expected ack1 accepted, got %+v", ack1)
	}
	<-firstEntered

	// While the first turn is still blocked, the second turn must be accepted
	// immediately and complete on another worker.
	ack2 := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "casual_chat", Text: "second", ForceChat: true})
	if !ack2.Accepted || ack2.TurnID == "" || ack2.TurnID == ack1.TurnID {
		t.Fatalf("expected distinct accepted ack2, got %+v", ack2)
	}

	select {
	case evt := <-doneCh:
		if evt.TurnID != ack2.TurnID || !evt.Handled || evt.Reply != "reply-second" {
			t.Fatalf("expected second turn to finish first, got %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second turn blocked behind first turn (half-duplex regression)")
	}

	close(releaseFirst)
	select {
	case evt := <-doneCh:
		if evt.TurnID != ack1.TurnID || !evt.Handled || evt.Reply != "reply-first" {
			t.Fatalf("unexpected first completion: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first turn never completed after release")
	}

	st := app.BubaoProcessorStatus()
	if st.Workers != bubaoProcessorWorkers {
		t.Fatalf("expected %d workers, got %+v", bubaoProcessorWorkers, st)
	}
}

func TestBubaoSubmitTurnRejectsInvalidRequests(t *testing.T) {
	app := &App{}
	if ack := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "", Text: "hi"}); ack.Accepted {
		t.Fatalf("empty kind should be rejected: %+v", ack)
	}
	if ack := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "casual_chat", Text: "   "}); ack.Accepted {
		t.Fatalf("empty text should be rejected: %+v", ack)
	}
	if ack := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "unknown", Text: "hi"}); ack.Accepted {
		t.Fatalf("unknown kind should be rejected: %+v", ack)
	}
}

func TestBubaoSubmitTurnRecoversFromPanicAndKeepsWorkerAlive(t *testing.T) {
	origEmit := bubaoProcessorEmitFn
	origChat := bubaoProcessorCasualChatFn
	t.Cleanup(func() {
		bubaoProcessorEmitFn = origEmit
		bubaoProcessorCasualChatFn = origChat
	})

	doneCh := make(chan BubaoTurnEvent, 4)
	bubaoProcessorEmitFn = func(a *App, event BubaoTurnEvent) {
		if event.Phase == "completed" || event.Phase == "failed" {
			doneCh <- event
		}
	}
	bubaoProcessorCasualChatFn = func(a *App, req BubaoCasualChatRequest) BubaoCasualChatResult {
		if req.Text == "boom" {
			panic("kaboom")
		}
		return BubaoCasualChatResult{Handled: true, Reply: "still alive", Source: "model"}
	}

	app := &App{}
	ack1 := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "casual_chat", Text: "boom", ForceChat: true})
	if !ack1.Accepted {
		t.Fatalf("expected ack1 accepted, got %+v", ack1)
	}
	select {
	case evt := <-doneCh:
		if evt.TurnID != ack1.TurnID || evt.Phase != "failed" || evt.Error == "" {
			t.Fatalf("expected failed event after panic, got %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("panic did not emit failed event")
	}

	ack2 := app.BubaoSubmitTurn(BubaoTurnRequest{Kind: "casual_chat", Text: "ok", ForceChat: true})
	if !ack2.Accepted {
		t.Fatalf("expected ack2 accepted, got %+v", ack2)
	}
	select {
	case evt := <-doneCh:
		if evt.TurnID != ack2.TurnID || evt.Phase != "completed" || evt.Reply != "still alive" {
			t.Fatalf("worker did not survive panic: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subsequent turn never completed after panic")
	}
}

func TestBubaoSubmitTurnDeleteTargetsAndDispatchAndScopeBreakdown(t *testing.T) {
	origEmit := bubaoProcessorEmitFn
	origDel := bubaoProcessorDeleteSelectFn
	origTrig := bubaoProcessorDispatchTriggerFn
	origPlan := bubaoProcessorDispatchPlanFn
	origScope := bubaoProcessorScopeMatchFn
	origBreak := bubaoProcessorBreakdownFn
	t.Cleanup(func() {
		bubaoProcessorEmitFn = origEmit
		bubaoProcessorDeleteSelectFn = origDel
		bubaoProcessorDispatchTriggerFn = origTrig
		bubaoProcessorDispatchPlanFn = origPlan
		bubaoProcessorScopeMatchFn = origScope
		bubaoProcessorBreakdownFn = origBreak
	})

	doneCh := make(chan BubaoTurnEvent, 6)
	bubaoProcessorEmitFn = func(a *App, event BubaoTurnEvent) {
		doneCh <- event
	}
	bubaoProcessorDeleteSelectFn = func(a *App, req BubaoDeleteSelectRequest) BubaoDeleteSelectResult {
		return BubaoDeleteSelectResult{IDs: []string{"0"}, Summary: "空任务", Used: true}
	}
	bubaoProcessorDispatchTriggerFn = func(a *App, req BubaoDispatchTriggerRequest) BubaoDispatchTriggerResult {
		return BubaoDispatchTriggerResult{Arrange: true, Focus: []string{"Q4 规划"}}
	}
	bubaoProcessorDispatchPlanFn = func(a *App, req BubaoDispatchPlanRequest) BubaoDispatchPlanResult {
		return BubaoDispatchPlanResult{
			Source:   "model",
			Findings: []BubaoDispatchFinding{{Scope: "Q4 规划", Note: "进展正常"}},
		}
	}
	bubaoProcessorScopeMatchFn = func(a *App, req BubaoScopeMatchRequest) BubaoScopeMatchResult {
		return BubaoScopeMatchResult{Matched: false}
	}
	bubaoProcessorBreakdownFn = func(a *App, req BubaoBreakdownRequest) BubaoBreakdownResult {
		return BubaoBreakdownResult{
			Source: "model",
			Subtasks: []BubaoBreakdownSubtask{
				{Name: "写稿", Goal: "写讲稿"},
				{Name: "做PPT", Goal: "做PPT"},
			},
		}
	}

	app := &App{}
	ackDel := app.BubaoSubmitTurn(BubaoTurnRequest{
		Kind:             "delete_targets",
		Text:             "找空任务删除它",
		DeleteCandidates: []BubaoDeleteCandidate{{ID: "0", Name: "空任务"}},
	})
	if !ackDel.Accepted {
		t.Fatalf("delete_targets rejected: %+v", ackDel)
	}
	evt := <-doneCh
	if evt.TurnID != ackDel.TurnID || !evt.Handled || evt.Delete == nil || len(evt.Delete.IDs) != 1 {
		t.Fatalf("unexpected delete_targets event: %+v", evt)
	}

	ackDisp := app.BubaoSubmitTurn(BubaoTurnRequest{
		Kind:         "dispatch",
		Text:         "看看Q4规划进展",
		DispatchRows: []BubaoDispatchCandidate{{Name: "Q4 规划", ProjectPath: "D:/work/q4"}},
	})
	if !ackDisp.Accepted {
		t.Fatalf("dispatch rejected: %+v", ackDisp)
	}
	evt = <-doneCh
	if evt.TurnID != ackDisp.TurnID || !evt.Handled || !evt.DispatchArrange || evt.DispatchPlan == nil || len(evt.DispatchPlan.Findings) != 1 {
		t.Fatalf("unexpected dispatch event: %+v", evt)
	}

	ackBreak := app.BubaoSubmitTurn(BubaoTurnRequest{
		Kind:      "scope_and_breakdown",
		Text:      "写演讲稿并做PPT",
		ScopeRows: []BubaoScopeRow{{Name: "a", ProjectPath: "p1"}, {Name: "b", ProjectPath: "p2"}},
	})
	if !ackBreak.Accepted {
		t.Fatalf("scope_and_breakdown rejected: %+v", ackBreak)
	}
	evt = <-doneCh
	if evt.TurnID != ackBreak.TurnID || !evt.Handled || evt.Breakdown == nil || len(evt.Breakdown.Subtasks) != 2 {
		t.Fatalf("unexpected scope_and_breakdown event: %+v", evt)
	}
}
