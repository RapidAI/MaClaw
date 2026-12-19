package agent

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func checkpointBranchTestHistory(t *testing.T, cm *ConversationMemory) []ConversationEntry {
	t.Helper()
	history := cm.LoadActiveBranch("desktop-user")
	if len(history) != 2 || history[0].ID == "" || history[1].ID == "" {
		t.Fatalf("history = %#v, want two entries with persisted IDs", history)
	}
	return history
}

func TestConversationSQLiteCheckpointReusesPersistedTailWithoutBranching(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seed := NewPersistentConversationMemory(path)
	seed.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "earlier request", ID: "h1", Timestamp: 1},
		{Role: "assistant", Content: "earlier reply", ID: "h2", ParentID: "h1", Timestamp: 2},
	})
	if err := seed.FlushNow(); err != nil {
		t.Fatal(err)
	}
	seed.Stop()

	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	loaded := recordSessionEntriesLoads(t)
	history := checkpointBranchTestHistory(t, cm)

	// guiapp keeps the checkpoint history as history (with node IDs) plus the
	// current turn's entries (without IDs). Every tool batch re-persists it.
	turn := append(append([]ConversationEntry(nil), history...), ConversationEntry{Role: "user", Content: "do the task"})
	if err := cm.PersistInFlightCheckpoint("desktop-user", turn, "do the task", "D:/project", "run-1", InFlightCheckpoint{
		Sequence: 1, LastToolName: "read_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	delta1 := []ConversationEntry{
		{Role: "assistant", Content: "", ToolCalls: []llm.ToolCall{{ID: "call-1", Type: "function", Function: llm.ToolCallFunction{Name: "read_file", Arguments: "{}"}}}},
		{Role: "tool", Content: "file body one", ToolName: "read_file", ToolCallID: "call-1"},
	}
	entries2 := append(append([]ConversationEntry(nil), turn...), delta1...)
	if err := cm.PersistInFlightCheckpoint("desktop-user", entries2, "do the task", "D:/project", "run-1", InFlightCheckpoint{
		Sequence: 2, LastToolName: "read_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	delta2 := []ConversationEntry{
		{Role: "assistant", Content: "", ToolCalls: []map[string]string{{"id": "call-2", "name": "write_file"}}},
		{Role: "tool", Content: "written", ToolName: "write_file", ToolCallID: "call-2"},
	}
	entries3 := append(append([]ConversationEntry(nil), entries2...), delta2...)
	if err := cm.PersistInFlightCheckpoint("desktop-user", entries3, "do the task", "D:/project", "run-1", InFlightCheckpoint{
		Sequence: 3, LastToolName: "write_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if len(*loaded) != 0 {
		t.Fatalf("unloaded checkpoints loaded the transcript: %v", *loaded)
	}

	var total, childrenRows int
	if err := cm.sqlite.db.QueryRow(`SELECT COUNT(*) FROM conversation_entries WHERE session_id='desktop-user'`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 7 {
		t.Fatalf("stored rows = %d, want 7 (history 2 + turn entries 5, no duplicate checkpoint branches)", total)
	}
	if err := cm.sqlite.db.QueryRow(`SELECT COUNT(*) FROM conversation_entries WHERE session_id='desktop-user' AND parent_id='h2'`).Scan(&childrenRows); err != nil {
		t.Fatal(err)
	}
	if childrenRows != 1 {
		t.Fatalf("children of h2 = %d, want 1", childrenRows)
	}
	if points := cm.BranchPointsForUser("desktop-user"); len(points) != 0 {
		t.Fatalf("branch points = %#v, want none on a linear checkpoint chain", points)
	}
	active := cm.LoadActiveBranch("desktop-user")
	if len(active) != 7 || active[6].Content != "written" || active[6].ToolCallID != "call-2" {
		t.Fatalf("active branch = %#v", active)
	}

	// The completion checkpoint reuses the same nodes and stamps the terminal
	// class on the persisted row instead of appending another copy.
	completed := append([]ConversationEntry(nil), entries3...)
	completed[len(completed)-2].TerminalClass = "completed"
	if err := cm.SaveAndCompleteInFlightCheckpointForRun("desktop-user", "run-1", completed); err != nil {
		t.Fatal(err)
	}
	if err := cm.sqlite.db.QueryRow(`SELECT COUNT(*) FROM conversation_entries WHERE session_id='desktop-user'`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 7 {
		t.Fatalf("stored rows after completion = %d, want 7", total)
	}
	active = cm.LoadActiveBranch("desktop-user")
	if len(active) != 7 || active[5].TerminalClass != "completed" {
		t.Fatalf("completed active branch = %#v", active)
	}
	if len(*loaded) != 0 {
		t.Fatalf("unloaded completion loaded the transcript: %v", *loaded)
	}
}
