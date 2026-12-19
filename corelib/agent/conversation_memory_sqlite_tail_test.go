package agent

import (
	"path/filepath"
	"testing"
)

func TestConversationSQLiteLoadActiveBranchTailReadsOnlyTheTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	want := []ConversationEntry{
		{Role: "user", Content: "one"},
		{Role: "assistant", Content: "two"},
		{Role: "user", Content: "three"},
		{Role: "assistant", Content: "four"},
		{Role: "user", Content: "five"},
	}
	cm.Save("desktop-user", want)
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	loaded := sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if loaded {
		t.Fatal("flush kept the decoded transcript resident")
	}

	tail := cm.LoadActiveBranchTail("desktop-user", 2)
	if len(tail) != 2 || tail[0].Content != "four" || tail[1].Content != "five" {
		t.Fatalf("tail = %#v, want four,five", tail)
	}
	all := cm.LoadActiveBranchTail("desktop-user", 50)
	if len(all) != len(want) {
		t.Fatalf("tail len = %d, want %d", len(all), len(want))
	}
	for i := range want {
		if all[i].Content != want[i].Content {
			t.Fatalf("entry %d = %#v, want %q", i, all[i].Content, want[i].Content)
		}
	}
	if got := cm.LoadActiveBranchTail("desktop-user", 0); got != nil {
		t.Fatalf("limit 0 = %#v, want nil", got)
	}
	sh.mu.RLock()
	loaded = sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if loaded {
		t.Fatal("tail read hydrated the transcript")
	}
}

func TestConversationSQLiteLoadActiveBranchTailFollowsActiveTip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	userID := "branch-user"
	cm.Save(userID, []ConversationEntry{
		{Role: "user", Content: "A"},
		{Role: "assistant", Content: "B"},
	})
	active := cm.LoadActiveBranch(userID)
	if len(active) != 2 {
		t.Fatalf("initial branch = %#v", active)
	}
	if !cm.SetActiveBranchTip(userID, active[0].ID) {
		t.Fatal("SetActiveBranchTip should succeed")
	}
	cm.Append(userID, ConversationEntry{Role: "user", Content: "C"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}

	tail := cm.LoadActiveBranchTail(userID, 5)
	if len(tail) != 2 || tail[0].Content != "A" || tail[1].Content != "C" {
		t.Fatalf("tail = %#v, want A -> C", tail)
	}
	one := cm.LoadActiveBranchTail(userID, 1)
	if len(one) != 1 || one[0].Content != "C" {
		t.Fatalf("tail(1) = %#v, want C", one)
	}

	// The loaded cache path returns the same window as the SQLite path.
	cm.ensureSessionEntriesLoaded(userID)
	loadedTail := cm.LoadActiveBranchTail(userID, 5)
	if len(loadedTail) != 2 || loadedTail[0].Content != "A" || loadedTail[1].Content != "C" {
		t.Fatalf("loaded tail = %#v, want A -> C", loadedTail)
	}
}
