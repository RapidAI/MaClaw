package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// The frontend watchdog probes this binding before declaring its no-response
// error. A silent window must read as live while the loop still runs — and
// the panel's normalized session key (forward slashes) must reach the loop
// that was registered under the Windows-path owner id.
func TestIsAIAssistantSessionTurnActiveSeesLiveLoopsAcrossKeyStyles(t *testing.T) {
	app, _, _ := newGoalBarApp(t)
	binding := func(key string) bool { return app.IsAIAssistantSessionTurnActive(key) }

	const owner = `desktop-user:C:\Users\ma139\.maclaw\data\tasks\sdk-task`
	const normalized = `desktop-user:C:/Users/ma139/.maclaw/data/tasks/sdk-task`

	if binding(normalized) {
		t.Fatal("an unknown session must report not active")
	}

	h := app.imHandler
	h.memory = agent.NewConversationMemory()
	h.interruptHandler = &imInterruptHandler{handler: h}
	ctx := NewLoopContext("live-turn", 4, nil)
	h.setSessionLoopCtx(owner, ctx)

	if !binding(normalized) {
		t.Fatal("a live loop must be found through the normalized panel key")
	}
	if !binding(owner) {
		t.Fatal("a live loop must be found through the raw owner key")
	}

	ctx.Cancel()
	if binding(normalized) {
		t.Fatal("a cancelled loop must not keep the watchdog re-arming")
	}
}
