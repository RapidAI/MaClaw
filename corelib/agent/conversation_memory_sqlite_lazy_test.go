package agent

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestConversationSQLiteReleaseIdleEntriesReloadsFromDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "answer"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.Lock()
	session := sh.sessions["desktop-user"]
	if session == nil {
		sh.mu.Unlock()
		t.Fatal("session metadata is missing after flush")
	}
	if session.entriesLoaded {
		sh.mu.Unlock()
		t.Fatal("FlushNow kept the decoded transcript resident")
	}
	savedTip := session.activeBranchTipID
	sh.mu.Unlock()

	// Loading explicitly and idling releases the decoded cache while keeping
	// the session metadata and branch tip.
	cm.ensureSessionEntriesLoaded("desktop-user")
	sh.mu.Lock()
	session = sh.sessions["desktop-user"]
	if session == nil || !session.entriesLoaded {
		sh.mu.Unlock()
		t.Fatalf("session was not loaded: %#v", session)
	}
	session.entryCacheAt = time.Now().Add(-MemoryEntryIdleTTL - time.Minute)
	sh.mu.Unlock()

	if released := cm.ReleaseIdleEntries(time.Now(), MemoryEntryIdleTTL); released != 1 {
		t.Fatalf("released = %d, want 1", released)
	}
	sh.mu.RLock()
	session = sh.sessions["desktop-user"]
	if session == nil {
		sh.mu.RUnlock()
		t.Fatal("release dropped the session metadata")
	}
	if session.entriesLoaded || len(session.entries) != 0 || len(session.persistedEntries) != 0 || len(session.persistedRawEntries) != 0 {
		sh.mu.RUnlock()
		t.Fatalf("release kept entry cache resident: loaded=%v entries=%d persisted=%d raw=%d",
			session.entriesLoaded, len(session.entries), len(session.persistedEntries), len(session.persistedRawEntries))
	}
	if session.activeBranchTipID != savedTip {
		sh.mu.RUnlock()
		t.Fatalf("release changed branch tip %q -> %q", savedTip, session.activeBranchTipID)
	}
	sh.mu.RUnlock()

	// Read paths reload on demand from SQLite without hydrating the cache.
	active := cm.LoadActiveBranch("desktop-user")
	if len(active) != 2 || active[1].Content != "answer" {
		t.Fatalf("active branch = %#v", active)
	}
	all := cm.LoadAll("desktop-user")
	if len(all) != 2 || all[0].Content != "root" {
		t.Fatalf("all entries = %#v", all)
	}
	sh.mu.RLock()
	if session = sh.sessions["desktop-user"]; session.entriesLoaded {
		sh.mu.RUnlock()
		t.Fatal("read path hydrated the cache")
	}
	sh.mu.RUnlock()

	// A later mutation reloads, updates, and persists normally.
	cm.Append("desktop-user", ConversationEntry{Role: "user", Content: "next"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	active = cm.LoadActiveBranch("desktop-user")
	if len(active) != 3 || active[2].Content != "next" {
		t.Fatalf("active branch after append = %#v", active)
	}
}

func TestConversationSQLiteReleaseIdleEntriesSkipsDirtySession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{{Role: "user", Content: "keep"}})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.ensureSessionEntriesLoaded("desktop-user")
	cm.persistStateMu.Lock()
	cm.dirty = true
	if cm.dirtySessions == nil {
		cm.dirtySessions = map[string]struct{}{}
	}
	cm.dirtySessions["desktop-user"] = struct{}{}
	cm.persistStateMu.Unlock()
	sh := cm.metadataShard("desktop-user")
	sh.mu.Lock()
	if session := sh.sessions["desktop-user"]; session != nil {
		session.entryCacheAt = time.Now().Add(-MemoryEntryIdleTTL - time.Minute)
	}
	sh.mu.Unlock()

	if released := cm.ReleaseIdleEntries(time.Now(), MemoryEntryIdleTTL); released != 0 {
		t.Fatalf("dirty session released: %d", released)
	}
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if got := cm.LoadActiveBranch("desktop-user"); len(got) != 1 || got[0].Content != "keep" {
		t.Fatalf("entries = %#v", got)
	}
}

func TestConversationSQLiteLoadAllReadsDatabaseWithoutCaching(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "child"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	got := reopened.LoadAll("desktop-user")
	if len(got) != 2 || got[0].Content != "root" || got[1].Content != "child" {
		t.Fatalf("LoadAll = %#v", got)
	}
	sh := reopened.metadataShard("desktop-user")
	sh.mu.RLock()
	loaded := sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if loaded {
		t.Fatal("LoadAll retained the full transcript in memory")
	}
}

func TestConversationSQLiteRewriteAllSessionsPersistsWithoutKeepingThemResident(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	users := []string{"desktop-user", "desktop-user:D:/project", "weixin:user-1"}
	for _, userID := range users {
		cm.Save(userID, []ConversationEntry{
			{Role: "user", Content: "old " + userID},
			{Role: "assistant", Content: "reply " + userID},
		})
	}
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	rewritten := map[string]bool{}
	reopened.RewriteAllSessions(func(userID string, entries []ConversationEntry) []ConversationEntry {
		rewritten[userID] = true
		for i := range entries {
			if entries[i].Role == "user" {
				entries[i].Content = "new " + userID
			}
		}
		return entries
	})
	if len(rewritten) != len(users) {
		t.Fatalf("rewritten users = %v", rewritten)
	}
	for _, userID := range users {
		got := reopened.LoadAll(userID)
		if len(got) != 2 || got[0].Content != "new "+userID {
			t.Fatalf("session %q after rewrite = %#v", userID, got)
		}
		sh := reopened.metadataShard(userID)
		sh.mu.RLock()
		loaded := sh.sessions[userID] != nil && sh.sessions[userID].entriesLoaded
		sh.mu.RUnlock()
		if loaded {
			t.Fatalf("session %q stayed resident after streaming rewrite", userID)
		}
	}
	reopened.Stop()

	again := NewPersistentConversationMemory(path)
	defer again.Stop()
	for _, userID := range users {
		got := again.LoadAll(userID)
		if len(got) != 2 || got[0].Content != "new "+userID {
			t.Fatalf("session %q after reopen = %#v", userID, got)
		}
	}
}

func TestConversationSQLiteClearConversationWorksOnUnloadedSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "child"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	reopened.ClearConversationAndDismissSlot("desktop-user")
	if err := reopened.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 0 {
		t.Fatalf("clear loaded the full transcript: %v", loaded)
	}
	if got := reopened.LoadAll("desktop-user"); len(got) != 0 {
		t.Fatalf("cleared session still returned %#v", got)
	}
	db, err := sql.Open("sqlite", conversationSQLitePath(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM conversation_entries WHERE session_id='desktop-user'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("cleared session left %d rows in SQLite", count)
	}
}

func TestConversationSQLiteClearThenSaveBeforeFlushReplacesRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "old root"},
		{Role: "assistant", Content: "old child"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.ClearConversationAndDismissSlot("desktop-user")
	cm.Save("desktop-user", []ConversationEntry{{Role: "user", Content: "fresh root"}})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	got := cm.LoadAll("desktop-user")
	if len(got) != 1 || got[0].Content != "fresh root" {
		t.Fatalf("entries after clear+save = %#v", got)
	}
	cm.Stop()
	again := NewPersistentConversationMemory(path)
	defer again.Stop()
	got = again.LoadAll("desktop-user")
	if len(got) != 1 || got[0].Content != "fresh root" {
		t.Fatalf("reopened entries after clear+save = %#v", got)
	}
}

func TestConversationSQLiteReleaseIdleEntriesKeepsBranchDataForSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "active", ID: "active", ParentID: "root", Timestamp: 2},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.Lock()
	if s := sh.sessions["desktop-user"]; s != nil && s.entriesLoaded {
		sh.mu.Unlock()
		t.Fatal("FlushNow kept the transcript resident")
	}
	sh.mu.Unlock()
	cm.ensureSessionEntriesLoaded("desktop-user")
	sh.mu.Lock()
	if s := sh.sessions["desktop-user"]; s != nil {
		s.entryCacheAt = time.Now().Add(-MemoryEntryIdleTTL - time.Minute)
	}
	sh.mu.Unlock()
	if released := cm.ReleaseIdleEntries(time.Now(), MemoryEntryIdleTTL); released != 1 {
		t.Fatalf("released = %d", released)
	}
	want := cm.LoadAll("desktop-user")
	cm.Save("desktop-user", append(cm.LoadActiveBranch("desktop-user"), ConversationEntry{Role: "user", Content: "next"}))
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()
	again := NewPersistentConversationMemory(path)
	defer again.Stop()
	got := again.LoadAll("desktop-user")
	if len(got) != len(want)+1 {
		t.Fatalf("reopened entries = %#v", got)
	}
	if !reflect.DeepEqual(got[len(got)-1].Content, "next") {
		t.Fatalf("last content = %#v", got[len(got)-1].Content)
	}
}

func TestConversationSQLiteMutationsAbortWhenEntriesLoadFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{{Role: "user", Content: "durable"}})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	prev := blockSessionEntriesLoad
	blockSessionEntriesLoad = func(userID string) bool { return userID == "desktop-user" }
	t.Cleanup(func() { blockSessionEntriesLoad = prev })

	cm.Save("desktop-user", []ConversationEntry{{Role: "user", Content: "clobbered"}})
	cm.Append("desktop-user", ConversationEntry{Role: "assistant", Content: "appended"})
	if changed := cm.UpdateEntries("desktop-user", func(entries []ConversationEntry) ([]ConversationEntry, bool) {
		return append(entries, ConversationEntry{Role: "user", Content: "updated"}), true
	}); changed {
		t.Fatal("UpdateEntries reported success after a failed transcript load")
	}
	if entries := cm.LoadAll("desktop-user"); len(entries) != 1 || entries[0].Content != "durable" {
		t.Fatalf("entries after failed mutations = %#v", entries)
	}

	blockSessionEntriesLoad = nil
	cm.Append("desktop-user", ConversationEntry{Role: "assistant", Content: "appended"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	entries := cm.LoadActiveBranch("desktop-user")
	if len(entries) != 2 || entries[0].Content != "durable" || entries[1].Content != "appended" {
		t.Fatalf("entries after retry = %#v", entries)
	}
}

func TestConversationSQLiteSaveEmptyDoesNotLoadTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "child"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	reopened.Save("desktop-user", nil)
	if err := reopened.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 0 {
		t.Fatalf("Save(nil) loaded the transcript: %v", loaded)
	}
	if got := reopened.LoadAll("desktop-user"); len(got) != 0 {
		t.Fatalf("entries after Save(nil) = %#v", got)
	}
	db, err := sql.Open("sqlite", conversationSQLitePath(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM conversation_entries WHERE session_id='desktop-user'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("Save(nil) left %d rows in SQLite", count)
	}
}

func TestConversationSQLiteCompactionUpdatesUnloadedSessionWithoutLoading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "assistant", Content: "placeholder-1", CompactionID: "cmp-1", CompactionSource: "pending source 1", Timestamp: 1},
		{Role: "assistant", Content: "placeholder-2", CompactionID: "cmp-2", CompactionSource: "pending source 2", Timestamp: 2},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	if !reopened.FinishHandoffCompaction("desktop-user", "cmp-1") {
		t.Fatal("FinishHandoffCompaction returned false")
	}
	if !reopened.ReplaceCompactionPlaceholder("desktop-user", "cmp-2", "summary text") {
		t.Fatal("ReplaceCompactionPlaceholder returned false")
	}
	if len(loaded) != 0 {
		t.Fatalf("compaction updates loaded the transcript: %v", loaded)
	}
	entries := reopened.LoadAll("desktop-user")
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	for _, entry := range entries {
		switch entry.CompactionID {
		case "cmp-1":
			if entry.Content != "placeholder-1" || entry.CompactionSource != "" {
				t.Fatalf("cmp-1 entry = %#v", entry)
			}
		case "cmp-2":
			if entry.Content != "summary text" || entry.CompactionSource != "" {
				t.Fatalf("cmp-2 entry = %#v", entry)
			}
		default:
			t.Fatalf("unexpected compaction id %q", entry.CompactionID)
		}
	}
	hits, err := reopened.SearchEntries("desktop-user", "summary", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].CompactionID != "cmp-2" {
		t.Fatalf("search hits = %#v", hits)
	}
}
