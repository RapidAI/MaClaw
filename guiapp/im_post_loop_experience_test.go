package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/experience/lifecycle"
	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestAgentLoopTerminalExperienceEventSuccessWithTrace(t *testing.T) {
	ctx := NewLoopContext("loop-1", 3, nil)
	ctx.RunID = "trace-1"
	ctx.SetLoopState(LoopStateCompleted)

	event, ok := agentLoopTerminalExperienceEvent(ctx, &IMAgentResponse{Text: "done"})
	if !ok {
		t.Fatal("expected terminal experience event")
	}
	if event.EventType != lifecycle.EventTaskSucceeded || event.Outcome != "success" {
		t.Fatalf("unexpected event outcome: %+v", event)
	}
	if event.TraceID != "trace-1" || event.TaskID != "loop-1" {
		t.Fatalf("unexpected event context: %+v", event)
	}
}

func TestAgentLoopTerminalExperienceEventFailureWithTrace(t *testing.T) {
	ctx := NewLoopContext("loop-2", 3, nil)
	ctx.RunID = "trace-2"

	event, ok := agentLoopTerminalExperienceEvent(ctx, &IMAgentResponse{Error: "boom"})
	if !ok {
		t.Fatal("expected terminal experience event")
	}
	if event.EventType != lifecycle.EventTaskFailed || event.Outcome != "failure" || event.ErrorClass != "agent_loop_error" {
		t.Fatalf("unexpected event outcome: %+v", event)
	}
	if event.Reason != "boom" || event.TraceID != "trace-2" || event.TaskID != "loop-2" {
		t.Fatalf("unexpected event metadata: %+v", event)
	}
}

func TestAgentLoopTerminalExperienceEventSkipsCancelledLoop(t *testing.T) {
	ctx := NewLoopContext("loop-cancel", 3, nil)
	ctx.RunID = "trace-cancel"
	ctx.SetLoopState(LoopStateRunning)
	ctx.Cancel()

	_, ok := agentLoopTerminalExperienceEvent(ctx, &IMAgentResponse{Text: "Task cancelled: deploy"})
	if ok {
		t.Fatal("cancelled loop must not record a finished task")
	}
}

func TestRunTraceStatusTreatsCancelledLoopAsCancelled(t *testing.T) {
	var h IMMessageHandler
	running := NewLoopContext("loop-running", 3, nil)
	running.SetLoopState(LoopStateRunning)
	running.Cancel()
	if got := h.runTraceStatus(running, &IMAgentResponse{Text: "Task cancelled: deploy"}); got != TraceRunStatusCancelled {
		t.Fatalf("cancelled running = %s", got)
	}

	failed := NewLoopContext("loop-failed", 3, nil)
	failed.SetLoopState(LoopStateFailed)
	failed.Cancel()
	if got := h.runTraceStatus(failed, &IMAgentResponse{}); got != TraceRunStatusFailed {
		t.Fatalf("cancelled failed = %s", got)
	}

	timedOut := NewLoopContext("loop-timeout", 3, nil)
	timedOut.SetLoopState(LoopStateTimeout)
	timedOut.Cancel()
	if got := h.runTraceStatus(timedOut, &IMAgentResponse{}); got != TraceRunStatusTimeout {
		t.Fatalf("cancelled timeout = %s", got)
	}

	done := NewLoopContext("loop-done", 3, nil)
	done.SetLoopState(LoopStateCompleted)
	if got := h.runTraceStatus(done, &IMAgentResponse{Text: "done"}); got != TraceRunStatusCompleted {
		t.Fatalf("completed = %s", got)
	}
}

func TestRecordWorkflowPhaseCompletedExperienceUsesLoopTrace(t *testing.T) {
	app := &App{}
	h := &IMMessageHandler{app: app}
	ctx := NewLoopContext("loop-3", 3, nil)
	ctx.RunID = "trace-3"

	h.recordWorkflowPhaseCompletedExperience(IMUserMessage{Text: "draft requirements"}, ctx, "requirements")

	events := app.experienceEvents.List()
	if len(events) != 1 {
		t.Fatalf("expected one event, got %d", len(events))
	}
	event := events[0]
	if event.EventType != lifecycle.EventWorkflowPhaseCompleted || event.Outcome != "success" || event.Reason != "requirements" {
		t.Fatalf("unexpected workflow event: %+v", event)
	}
	if event.TraceID != "trace-3" || event.TaskID != "loop-3" || event.Query != "draft requirements" {
		t.Fatalf("unexpected workflow event context: %+v", event)
	}
}

func TestRecordWorkflowReviewFeedbackExperienceUsesStoredPhaseTrace(t *testing.T) {
	app := &App{}
	h := &IMMessageHandler{app: app}
	h.workflowReviewExperienceContext.Store("u1", workflowReviewExperienceContext{
		EventContext: lifecycle.EventContext{TraceID: "trace-review", TaskID: "loop-review"},
		PhaseID:      "requirements",
	})

	h.recordWorkflowReviewFeedbackExperience("u1", workflow.ReviewIntentSupplement, "add auth details")

	events := app.experienceEvents.List()
	if len(events) != 1 {
		t.Fatalf("expected one event, got %d", len(events))
	}
	event := events[0]
	if event.EventType != lifecycle.EventUserFeedbackReceived || event.Outcome != "supplement" || event.Reason != "requirements" {
		t.Fatalf("unexpected feedback event: %+v", event)
	}
	if event.TraceID != "trace-review" || event.TaskID != "loop-review" || event.Query != "add auth details" {
		t.Fatalf("unexpected feedback event context: %+v", event)
	}
	if _, ok := h.workflowReviewExperienceContext.Load("u1"); !ok {
		t.Fatal("supplement should keep review context until regenerated phase output replaces it")
	}

	h.recordWorkflowReviewFeedbackExperience("u1", workflow.ReviewIntentConfirm, "ok")
	if _, ok := h.workflowReviewExperienceContext.Load("u1"); ok {
		t.Fatal("confirm should clear stored review context")
	}
}
