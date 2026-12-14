package agent

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type recordingArchiver struct {
	mu  sync.Mutex
	got map[string][]ConversationEntry
	err error
}

func (a *recordingArchiver) Archive(userID string, entries []ConversationEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	if a.got == nil {
		a.got = map[string][]ConversationEntry{}
	}
	a.got[userID] = append([]ConversationEntry(nil), entries...)
	return nil
}

func (a *recordingArchiver) archived(userID string) ([]ConversationEntry, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries, ok := a.got[userID]
	return entries, ok
}

// forceSessionLastAccess backdates a session's lastAccess so EvictExpired
// treats it as stale.
func forceSessionLastAccess(cm *ConversationMemory, userID string, at time.Time) {
	sh := cm.shard(userID)
	sh.mu.Lock()
	if s := sh.sessions[userID]; s != nil {
		s.lastAccess = at
	}
	sh.mu.Unlock()
}

func TestEvictExpiredRemovesStaleIMSession(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "weixin:user-1"
	cm.Save(userID, []ConversationEntry{{Role: "user", Content: "hello"}})
	forceSessionLastAccess(cm, userID, time.Now().Add(-MemoryTTL-time.Minute))

	cm.EvictExpired()

	if entries := cm.Load(userID); len(entries) != 0 {
		t.Fatalf("expected stale IM session to be evicted, got %d entries", len(entries))
	}
}

func TestEvictExpiredKeepsDesktopSessions(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	users := []string{
		"desktop-user",
		"desktop-user:D:/work/project",
		"desktop-user:expert:code-reviewer",
	}
	for _, userID := range users {
		cm.Save(userID, []ConversationEntry{{Role: "user", Content: "task for " + userID}})
		forceSessionLastAccess(cm, userID, time.Now().Add(-26*time.Hour))
	}

	cm.EvictExpired()

	for _, userID := range users {
		if entries := cm.Load(userID); len(entries) != 1 {
			t.Fatalf("desktop session %q was evicted (entries=%d); desktop sessions must survive restarts", userID, len(entries))
		}
	}
}

func TestEvictExpiredKeepsSessionWithUnfinishedSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "weixin:user-with-slot"
	cm.Save(userID, []ConversationEntry{{Role: "user", Content: "long task"}})
	cm.UpsertUnfinishedSlot(userID, &UnfinishedTaskSlot{
		SlotID:   "slot-1",
		UserID:   userID,
		Status:   UnfinishedTaskSlotStatusInterrupted,
		LastTask: "long task",
	})
	forceSessionLastAccess(cm, userID, time.Now().Add(-MemoryTTL-time.Minute))

	cm.EvictExpired()

	if slot := cm.GetUnfinishedSlot(userID); slot == nil {
		t.Fatal("session with pending unfinished slot was evicted; resume entry point lost")
	}
	if entries := cm.Load(userID); len(entries) != 1 {
		t.Fatalf("expected slotted session entries to survive, got %d", len(entries))
	}
}

func TestEvictExpiredKeepsFreshSession(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "weixin:fresh"
	cm.Save(userID, []ConversationEntry{{Role: "user", Content: "hi"}})

	cm.EvictExpired()

	if entries := cm.Load(userID); len(entries) != 1 {
		t.Fatalf("fresh session was evicted, got %d entries", len(entries))
	}
}

func TestEvictExpiredLoadsOnlyTheSessionItArchives(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai_assistant_conversation.json")
	cm := NewPersistentConversationMemory(path)
	desktop := "desktop-user:D:/work/project"
	fresh := "weixin:fresh"
	stale := "weixin:stale"
	cm.Append(desktop, ConversationEntry{Role: "user", Content: "desktop body"})
	cm.Append(fresh, ConversationEntry{Role: "user", Content: "fresh body"})
	cm.Append(stale, ConversationEntry{Role: "user", Content: "stale body"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	archiver := &recordingArchiver{}
	reloaded.Archiver = archiver
	backdate := time.Now().Add(-MemoryTTL - time.Minute)
	for _, id := range []string{desktop, stale} {
		sh := reloaded.metadataShard(id)
		sh.mu.Lock()
		session := sh.sessions[id]
		if session == nil {
			sh.mu.Unlock()
			t.Fatalf("missing session %s", id)
		}
		if session.entriesLoaded {
			sh.mu.Unlock()
			t.Fatalf("%s entries were loaded before eviction", id)
		}
		session.lastAccess = backdate
		sh.mu.Unlock()
	}

	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	reloaded.EvictExpired()

	if len(loaded) != 1 || loaded[0] != stale {
		t.Fatalf("entry loads = %v, want [%s]", loaded, stale)
	}
	if entries, ok := archiver.archived(stale); !ok || len(entries) != 1 || entries[0].Content != "stale body" {
		t.Fatalf("stale archive = %#v, ok=%v", entries, ok)
	}
	if _, ok := archiver.archived(desktop); ok {
		t.Fatal("desktop session was archived")
	}
	if _, ok := archiver.archived(fresh); ok {
		t.Fatal("fresh session was archived")
	}
	if got := reloaded.Load(desktop); len(got) != 1 || got[0].Content != "desktop body" {
		t.Fatalf("desktop = %#v", got)
	}
	if got := reloaded.Load(fresh); len(got) != 1 || got[0].Content != "fresh body" {
		t.Fatalf("fresh = %#v", got)
	}
	if got := reloaded.Load(stale); len(got) != 0 {
		t.Fatalf("stale survived: %#v", got)
	}
}

func TestEvictExpiredLoadsTheNextTranscriptAfterTheArchive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai_assistant_conversation.json")
	cm := NewPersistentConversationMemory(path)
	first := "weixin:stale-a"
	second := "weixin:stale-b"
	cm.Append(first, ConversationEntry{Role: "user", Content: "body a"})
	cm.Append(second, ConversationEntry{Role: "user", Content: "body b"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	backdate := time.Now().Add(-MemoryTTL - time.Minute)
	for _, id := range []string{first, second} {
		sh := reloaded.metadataShard(id)
		sh.mu.Lock()
		session := sh.sessions[id]
		if session == nil || session.entriesLoaded {
			sh.mu.Unlock()
			t.Fatalf("session %s = %#v", id, session)
		}
		session.lastAccess = backdate
		sh.mu.Unlock()
	}

	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	archiver := &recordingArchiver{}
	reloaded.Archiver = archiveHook{recordingArchiver: archiver, fn: func(userID string) {
		if len(loaded) == 0 || loaded[len(loaded)-1] != userID || len(loaded) != len(archiver.got)+1 {
			t.Fatalf("loads before archive of %s = %v, archived %d", userID, loaded, len(archiver.got))
		}
	}}

	reloaded.EvictExpired()

	if len(loaded) != 2 {
		t.Fatalf("entry loads = %v, want both stale sessions", loaded)
	}
	for _, id := range []string{first, second} {
		entries, ok := archiver.archived(id)
		if !ok || len(entries) != 1 {
			t.Fatalf("archive %s = %#v, ok=%v", id, entries, ok)
		}
		if got := reloaded.Load(id); len(got) != 0 {
			t.Fatalf("%s survived: %#v", id, got)
		}
	}
}

type archiveHook struct {
	*recordingArchiver
	fn func(userID string)
}

func (a archiveHook) Archive(userID string, entries []ConversationEntry) error {
	if a.fn != nil {
		a.fn(userID)
	}
	return a.recordingArchiver.Archive(userID, entries)
}

func TestEvictExpiredKeepsTheSessionWhenTheTranscriptReadFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai_assistant_conversation.json")
	cm := NewPersistentConversationMemory(path)
	stale := "weixin:stale"
	cm.Append(stale, ConversationEntry{Role: "user", Content: "stale body"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	archiver := &recordingArchiver{}
	reloaded.Archiver = archiver
	sh := reloaded.metadataShard(stale)
	sh.mu.Lock()
	session := sh.sessions[stale]
	if session == nil || session.entriesLoaded {
		sh.mu.Unlock()
		t.Fatalf("session = %#v", session)
	}
	session.lastAccess = time.Now().Add(-MemoryTTL - time.Minute)
	sh.mu.Unlock()

	prev := blockSessionEntriesLoad
	blockSessionEntriesLoad = func(string) bool { return true }
	t.Cleanup(func() { blockSessionEntriesLoad = prev })

	reloaded.EvictExpired()
	if _, ok := archiver.archived(stale); ok {
		t.Fatal("a failed transcript read was archived")
	}
	sh.mu.Lock()
	session = sh.sessions[stale]
	kept := session != nil && !session.entriesLoaded
	sh.mu.Unlock()
	if !kept {
		t.Fatal("a failed transcript read dropped the session")
	}

	blockSessionEntriesLoad = nil
	reloaded.EvictExpired()
	if entries, ok := archiver.archived(stale); !ok || len(entries) != 1 || entries[0].Content != "stale body" {
		t.Fatalf("retry archive = %#v, ok=%v", entries, ok)
	}
	if got := reloaded.Load(stale); len(got) != 0 {
		t.Fatalf("stale survived the retry: %#v", got)
	}
}

func TestEntryReadFailureDoesNotFreezeLaterEviction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai_assistant_conversation.json")
	cm := NewPersistentConversationMemory(path)
	stale := "weixin:stale"
	other := "weixin:other"
	cm.Append(stale, ConversationEntry{Role: "user", Content: "stale body"})
	cm.Append(other, ConversationEntry{Role: "user", Content: "other body"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	archiver := &recordingArchiver{}
	reloaded.Archiver = archiver
	sh := reloaded.metadataShard(stale)
	sh.mu.Lock()
	session := sh.sessions[stale]
	if session == nil || session.entriesLoaded {
		sh.mu.Unlock()
		t.Fatalf("session = %#v", session)
	}
	session.lastAccess = time.Now().Add(-MemoryTTL - time.Minute)
	sh.mu.Unlock()

	closed, err := sql.Open("sqlite", filepath.Join(dir, "closed.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	real := reloaded.sqlite.db
	reloaded.sqlite.db = closed
	reloaded.EvictExpired()
	reloaded.sqlite.db = real

	if reloaded.loadBroken.Load() {
		t.Fatal("one unread transcript froze the store")
	}
	if _, ok := archiver.archived(stale); ok {
		t.Fatal("a failed transcript read was archived")
	}
	reloaded.Append(other, ConversationEntry{Role: "user", Content: "other more"})
	if err := reloaded.FlushNow(); err != nil {
		t.Fatalf("flush after a failed transcript read: %v", err)
	}

	reloaded.EvictExpired()
	if entries, ok := archiver.archived(stale); !ok || len(entries) != 1 || entries[0].Content != "stale body" {
		t.Fatalf("retry archive = %#v, ok=%v", entries, ok)
	}
	if err := reloaded.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reloaded.Stop()

	again := NewPersistentConversationMemory(path)
	defer again.Stop()
	if got := again.Load(stale); len(got) != 0 {
		t.Fatalf("stale came back: %#v", got)
	}
	got := again.Load(other)
	if len(got) != 2 || got[0].Content != "other body" || got[1].Content != "other more" {
		t.Fatalf("other = %#v", got)
	}
}

func TestEvictExpiredKeepsTheSessionWhenArchiveFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai_assistant_conversation.json")
	cm := NewPersistentConversationMemory(path)
	stale := "weixin:stale"
	cm.Append(stale, ConversationEntry{Role: "user", Content: "stale body"})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	archiver := &recordingArchiver{err: errors.New("archive store full")}
	reloaded.Archiver = archiver
	sh := reloaded.metadataShard(stale)
	sh.mu.Lock()
	session := sh.sessions[stale]
	if session == nil {
		sh.mu.Unlock()
		t.Fatal("missing session")
	}
	session.lastAccess = time.Now().Add(-MemoryTTL - time.Minute)
	sh.mu.Unlock()

	reloaded.EvictExpired()
	if _, ok := archiver.archived(stale); ok {
		t.Fatal("a failed archive was recorded")
	}
	if err := reloaded.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reloaded.Stop()

	kept := NewPersistentConversationMemory(path)
	defer kept.Stop()
	if got := kept.Load(stale); len(got) != 1 || got[0].Content != "stale body" {
		t.Fatalf("failed archive dropped the session: %#v", got)
	}
	kept.Archiver = &recordingArchiver{}
	sh = kept.metadataShard(stale)
	sh.mu.Lock()
	if session = sh.sessions[stale]; session != nil {
		session.lastAccess = time.Now().Add(-MemoryTTL - time.Minute)
	}
	sh.mu.Unlock()
	kept.EvictExpired()
	if err := kept.FlushNow(); err != nil {
		t.Fatal(err)
	}
	kept.Stop()

	gone := NewPersistentConversationMemory(path)
	defer gone.Stop()
	if got := gone.Load(stale); len(got) != 0 {
		t.Fatalf("retry left the session: %#v", got)
	}
}
