package guiapp

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// TestAgentIntakeShadowPrevTextReadsUnloadedSQLiteTail pins the tail path:
// after a flush the session transcript is not resident, and the previous user
// line still comes back without hydrating the whole branch.
func TestAgentIntakeShadowPrevTextReadsUnloadedSQLiteTail(t *testing.T) {
	cm := agent.NewPersistentConversationMemory(filepath.Join(t.TempDir(), "conversation.json"))
	defer cm.Stop()
	const userID = "desktop-user"
	cm.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "first request"},
		{Role: "assistant", Content: "first answer"},
		{Role: "user", Content: "second request"},
		{Role: "assistant", Content: "second answer"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	h := &IMMessageHandler{memory: cm}
	if got := agentIntakeShadowPrevText(h, userID); got != "second request" {
		t.Fatalf("prev text = %q, want %q", got, "second request")
	}
}
