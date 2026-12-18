package guiapp

import "testing"

// A startup auto-continuation emits its foreground-round-started before
// main.tsx subscribes; the panel only opens a round from that event, so the
// backend buffers it and replays at react-ready (same pattern as the hub
// version toast). A terminal response must drop the buffered announcement.
func TestPendingForegroundRoundDefersUntilReactReady(t *testing.T) {
	a := &App{}
	ev := AIAssistantStreamEvent{RequestID: "req-1", Text: "go", SessionKey: "desktop-user"}

	a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", ev)
	if len(a.pendingForegroundRounds) != 1 {
		t.Fatalf("expected round-started buffered before react ready, got %d", len(a.pendingForegroundRounds))
	}

	a.forgetPendingForegroundRound("req-1")
	if len(a.pendingForegroundRounds) != 0 {
		t.Fatalf("expected terminal response to drop the pending round")
	}

	a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", ev)
	a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", AIAssistantStreamEvent{RequestID: "req-2", Text: "go2"})
	// markFrontendReactReady flips the flag before replaying, so the
	// re-emitted events go out live instead of being buffered again.
	a.frontendReactReady.Store(true)
	a.replayPendingForegroundRounds()
	if len(a.pendingForegroundRounds) != 0 {
		t.Fatalf("expected replay to drain the pending map")
	}
}
