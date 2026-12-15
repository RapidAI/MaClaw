package guiapp

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestLoopContextCancelWithSourceRecordsFirstReason(t *testing.T) {
	loop := NewLoopContext("chat", 1, nil)
	if got := loop.CancelSource(); got != "" {
		t.Fatalf("fresh CancelSource() = %q, want empty", got)
	}
	loop.CancelWithSource("wails.cancel_session")
	if got := loop.CancelSource(); got != "wails.cancel_session" {
		t.Fatalf("CancelSource() = %q, want wails.cancel_session", got)
	}
	// A later stop must not overwrite the reason that actually closed the loop.
	loop.CancelWithSource("remote_control.stop_task")
	loop.Cancel()
	if got := loop.CancelSource(); got != "wails.cancel_session" {
		t.Fatalf("CancelSource() after second cancel = %q, want first source", got)
	}
	if !loop.IsCancelled() {
		t.Fatal("CancelWithSource must close the cancellation signal")
	}
}

func TestLoopContextCancelDefaultAndParentContextSources(t *testing.T) {
	plain := NewLoopContext("chat", 1, nil)
	plain.Cancel()
	if got := plain.CancelSource(); got != "unspecified" {
		t.Fatalf("CancelSource() = %q, want unspecified", got)
	}

	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	child := NewLoopContext("chat", 1, nil)
	child.BindParentContext(parent)
	cancelParent()
	select {
	case <-child.CancelC:
	case <-time.After(2 * time.Second):
		t.Fatal("parent context cancellation did not cancel the loop")
	}
	if got := child.CancelSource(); got != "parent-context" {
		t.Fatalf("CancelSource() = %q, want parent-context", got)
	}

	labeledParent, cancelLabeled := context.WithCancel(context.Background())
	defer cancelLabeled()
	labeledChild := NewLoopContext("chat", 1, nil)
	labeledChild.BindParentContext(withLoopCancelSource(labeledParent, "mcp_host.request_context_done"))
	cancelLabeled()
	select {
	case <-labeledChild.CancelC:
	case <-time.After(2 * time.Second):
		t.Fatal("labeled parent context cancellation did not cancel the loop")
	}
	if got := labeledChild.CancelSource(); got != "mcp_host.request_context_done" {
		t.Fatalf("CancelSource() = %q, want mcp_host.request_context_done", got)
	}
}

func TestCancelSessionForUserWithSourceRecordsLoopSource(t *testing.T) {
	const userID = "desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\demo"
	loop := NewLoopContext("chat", 3, nil)
	h := &IMMessageHandler{interruptHandler: newIMInterruptHandler(nil)}
	h.interruptHandler.handler = h
	h.beginInFlightTurn(userID, "加载的以重也会切分吗？", loop)

	if _, err := h.CancelSessionForUserWithSource(userID, "wails.CancelAIAssistantSessionForSession"); err != nil {
		t.Fatalf("CancelSessionForUserWithSource() error = %v", err)
	}
	if got := loop.CancelSource(); got != "wails.CancelAIAssistantSessionForSession" {
		t.Fatalf("CancelSource() = %q, want the wails source", got)
	}
	if !loop.UserCancelled() {
		t.Fatal("explicit session cancel must mark the loop as user-cancelled")
	}
	if !h.hasCancelledTaskBoundary(userID) {
		t.Fatal("explicit session cancel must fence the next message")
	}
}

// A host transport request (MCP host / ACP Mode B) shares the project session
// key with the desktop chat. When its request context ends, only the turn that
// request itself started may be cancelled; a different live turn in the same
// session must keep running.
func TestCancelSessionForRequestIDOnlyCancelsOwnTurn(t *testing.T) {
	const userID = "desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\demo"
	loop := NewLoopContext("chat", 3, nil)
	loop.Runtime.RequestID = "desktop-ai-own"
	h := &IMMessageHandler{}
	h.setSessionLoopCtx(userID, loop)

	if _, ok := h.cancelSessionForRequestID(userID, "mcp-other", "mcp_host.request_context_done"); ok {
		t.Fatal("another request's end must not report cancelling this turn")
	}
	if loop.IsCancelled() {
		t.Fatal("another request's end must not cancel the live desktop turn")
	}
	if h.hasCancelledTaskBoundary(userID) {
		t.Fatal("another request's end must not fence the session")
	}

	if _, ok := h.cancelSessionForRequestID(userID, "desktop-ai-own", "mcp_host.request_context_done"); !ok {
		t.Fatal("matching request ended but the turn was not cancelled")
	}
	if !loop.IsCancelled() {
		t.Fatal("matching request end must cancel its own turn")
	}
	if got := loop.CancelSource(); got != "mcp_host.request_context_done" {
		t.Fatalf("CancelSource() = %q, want mcp_host.request_context_done", got)
	}
}

func TestCancelledExitResponseRecordsCancelSource(t *testing.T) {
	loop := NewLoopContext("chat", 1, nil)
	loop.CancelWithSource("mcp_host.request_context_done")
	h := &IMMessageHandler{memory: agent.NewConversationMemory()}
	history := []agent.ConversationEntry{
		{Role: "user", Content: "画一个图"},
		{Role: "assistant", Content: "开始处理"},
	}
	agent.StampTurnTerminalClass(history, 1, "cancelled")
	agent.StampTurnCancelSource(history, 1, loop.CancelSource())

	resp := h.cancelledExitResponseForLoop(loop, "u1", history, "画一个图")
	if resp == nil {
		t.Fatal("cancelledExitResponseForLoop returned nil")
	}
	if resp.CancelSource != "mcp_host.request_context_done" {
		t.Fatalf("CancelSource = %q, want mcp_host.request_context_done", resp.CancelSource)
	}
	loaded := h.memory.Load("u1")
	if len(loaded) != 2 {
		t.Fatalf("saved history entries = %d, want 2", len(loaded))
	}
	if loaded[1].TerminalClass != "cancelled" || loaded[1].CancelSource != "mcp_host.request_context_done" {
		t.Fatalf("saved outcome = class %q source %q", loaded[1].TerminalClass, loaded[1].CancelSource)
	}
}

func TestProjectConversationHistoryCarriesCancelSource(t *testing.T) {
	// The project history projection is driven by handler.memory in the App;
	// exercise the visible-history shaping directly to pin the field survives.
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "画一个图"},
		{Role: "assistant", Content: "思考", CancelSource: "remote_control.stop_task", planningEcho: true},
		{Role: "assistant", Content: "Task cancelled: 画一个图", TerminalClass: "cancelled", ResultStatus: "incomplete"},
	}
	visible := visibleProjectConversationHistory(items)
	if len(visible) != 2 {
		t.Fatalf("visible items = %d, want 2", len(visible))
	}
	if visible[1].CancelSource != "remote_control.stop_task" {
		t.Fatalf("visible CancelSource = %q, want remote_control.stop_task", visible[1].CancelSource)
	}
}
