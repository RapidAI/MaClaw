package guiapp

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// recoverOriginalTaskRequest falls back to every branch when the active branch
// holds no substantive request. The fallback must find the request stored on an
// older branch without materializing every user entry.
func TestRecoverOriginalTaskRequestReadsSubstantiveRequestFromOtherBranch(t *testing.T) {
	cm := agent.NewPersistentConversationMemory(filepath.Join(t.TempDir(), "conversation.json"))
	defer cm.Stop()
	const userID = "desktop-user"
	original := "码卡龙平台仓库： github.com/rapidia/maclaw 编写一个介绍AI Native组织的驱动系统的介绍PPT"
	cm.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "你好", ID: "u1", Timestamp: 1},
		{Role: "assistant", Content: "有什么可以帮你", ID: "a1", ParentID: "u1", Timestamp: 2},
		{Role: "user", Content: original, ID: "u2", ParentID: "a1", Timestamp: 3},
		{Role: "assistant", Content: "好的", ID: "a2", ParentID: "u2", Timestamp: 4},
	})
	// Branch back to a1: the active branch no longer contains u2.
	cm.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "你好", ID: "u1", Timestamp: 1},
		{Role: "assistant", Content: "有什么可以帮你", ID: "a1", ParentID: "u1", Timestamp: 2},
		{Role: "assistant", Content: "换个说法", ID: "a3", ParentID: "a1", Timestamp: 5},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	h := &IMMessageHandler{memory: cm}
	got := h.recoverOriginalTaskRequest(userID)
	if got != original {
		t.Fatalf("recovered = %q, want %q", got, original)
	}
}
