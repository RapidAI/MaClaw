package agent

import (
	"path/filepath"
	"testing"
)

func TestConversationSQLiteLoadedBaselineSharingStillPersistsCompactionRewrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	const userID = "desktop-user"
	cm.Save(userID, []ConversationEntry{
		{Role: "user", Content: "task", Timestamp: 1},
		{Role: "assistant", Content: "placeholder-1", CompactionID: "cmp-1", CompactionSource: "pending-1", Timestamp: 2},
		{Role: "assistant", Content: "placeholder-2", CompactionID: "cmp-2", CompactionSource: "pending-2", Timestamp: 3},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if !cm.ensureSessionEntriesLoaded(userID) {
		t.Fatal("load failed")
	}
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	shared := s != nil && len(s.entries) > 0 && len(s.persistedEntries) == len(s.entries) && &s.entries[0] == &s.persistedEntries[0]
	sh.mu.RUnlock()
	if !shared {
		t.Fatal("lazy load should share entries and the persisted baseline")
	}

	if !cm.ReplaceCompactionPlaceholder(userID, "cmp-1", "summary-1") {
		t.Fatal("ReplaceCompactionPlaceholder returned false")
	}
	if !cm.FinishHandoffCompaction(userID, "cmp-2") {
		t.Fatal("FinishHandoffCompaction returned false")
	}
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	entries := cm.LoadAll(userID)
	if len(entries) != 3 {
		t.Fatalf("entries = %#v", entries)
	}
	byCompaction := map[string]ConversationEntry{}
	for _, e := range entries {
		if e.CompactionID != "" {
			byCompaction[e.CompactionID] = e
		}
	}
	if got := byCompaction["cmp-1"]; got.Content != "summary-1" || got.CompactionSource != "" {
		t.Fatalf("cmp-1 entry = %#v", got)
	}
	if got := byCompaction["cmp-2"]; got.Content != "placeholder-2" || got.CompactionSource != "" {
		t.Fatalf("cmp-2 entry = %#v", got)
	}
}

func TestConversationSQLiteRewriteAllSessionsInPlaceCallbackPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	const userID = "desktop-user"
	cm.Save(userID, []ConversationEntry{
		{Role: "user", Content: "secret-token", Timestamp: 1},
		{Role: "assistant", Content: "answer", Timestamp: 2},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	// A redaction callback may edit the slice it receives in place; the flush
	// diff must still see the edit even though entries and baseline were
	// shared after the lazy load.
	cm.RewriteAllSessions(func(owner string, entries []ConversationEntry) []ConversationEntry {
		if owner != userID || len(entries) == 0 {
			return nil
		}
		entries[0].Content = "redacted-token"
		return entries
	})
	entries := cm.LoadActiveBranch(userID)
	if len(entries) != 2 || entries[0].Content != "redacted-token" {
		t.Fatalf("rewritten entries = %#v", entries)
	}
}
