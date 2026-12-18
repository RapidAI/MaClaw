package agent

import (
	"database/sql"
	"path/filepath"
	"sort"
	"testing"
)

func recordSessionEntriesLoads(t *testing.T) *[]string {
	t.Helper()
	var loaded []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) {
		loaded = append(loaded, userID)
	}
	t.Cleanup(func() { noteSessionEntriesLoad = prev })
	return &loaded
}

func seedBranchedConversation(t *testing.T, path string) {
	t.Helper()
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
		{Role: "assistant", Content: "old branch", ID: "n2", ParentID: "n1", Timestamp: 2},
	})
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
		{Role: "assistant", Content: "new branch", ID: "n3", ParentID: "n1", Timestamp: 3},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()
}

func TestConversationSQLiteUnloadedSavePreservesInactiveBranchesWithoutLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seedBranchedConversation(t, path)

	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	loaded := recordSessionEntriesLoads(t)
	var n1UpdatedBefore, n2UpdatedBefore int64
	if err := cm.sqlite.db.QueryRow(`SELECT updated_at_ns FROM conversation_entries WHERE session_id='desktop-user' AND node_id='n1'`).Scan(&n1UpdatedBefore); err != nil {
		t.Fatal(err)
	}
	if err := cm.sqlite.db.QueryRow(`SELECT updated_at_ns FROM conversation_entries WHERE session_id='desktop-user' AND node_id='n2'`).Scan(&n2UpdatedBefore); err != nil {
		t.Fatal(err)
	}

	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
		{Role: "assistant", Content: "new branch edited", ID: "n3", ParentID: "n1", Timestamp: 3},
		{Role: "user", Content: "next", Timestamp: 4},
	})
	if len(*loaded) != 0 {
		t.Fatalf("unloaded save loaded the transcript: %v", *loaded)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	session := sh.sessions["desktop-user"]
	if session == nil || session.entriesLoaded || len(session.entries) != 0 {
		sh.mu.RUnlock()
		t.Fatalf("unloaded save hydrated the session cache: %#v", session)
	}
	newTip := session.activeBranchTipID
	sh.mu.RUnlock()
	if newTip == "" || newTip == "n3" || newTip == "n2" {
		t.Fatalf("active branch tip = %q, want generated child id", newTip)
	}

	db, err := sql.Open("sqlite", conversationSQLitePath(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT node_id, entry_order, entry_json FROM conversation_entries WHERE session_id='desktop-user' ORDER BY entry_order`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	var orders []int
	for rows.Next() {
		var id, payload string
		var order int
		if err := rows.Scan(&id, &order, &payload); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		orders = append(orders, order)
	}
	_ = rows.Close()
	if len(ids) != 4 {
		t.Fatalf("stored rows = %v, want 4 (inactive branch kept)", ids)
	}
	if ids[0] != "n1" || ids[1] != "n2" || ids[2] != "n3" || ids[3] != newTip {
		t.Fatalf("stored row order = %v, want n1,n2,n3,%s", ids, newTip)
	}
	for i := 1; i < len(orders); i++ {
		if orders[i] <= orders[i-1] {
			t.Fatalf("entry orders = %v, want increasing", orders)
		}
	}
	var n1UpdatedAfter, n2UpdatedAfter int64
	if err := db.QueryRow(`SELECT updated_at_ns FROM conversation_entries WHERE session_id='desktop-user' AND node_id='n1'`).Scan(&n1UpdatedAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT updated_at_ns FROM conversation_entries WHERE session_id='desktop-user' AND node_id='n2'`).Scan(&n2UpdatedAfter); err != nil {
		t.Fatal(err)
	}
	if n1UpdatedAfter != n1UpdatedBefore || n2UpdatedAfter != n2UpdatedBefore {
		t.Fatalf("unchanged rows were rewritten: n1 %d->%d, n2 %d->%d", n1UpdatedBefore, n1UpdatedAfter, n2UpdatedBefore, n2UpdatedAfter)
	}

	cm.Stop()
	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	all := reopened.LoadAll("desktop-user")
	if len(all) != 4 {
		t.Fatalf("reopened all entries = %#v", all)
	}
	if all[1].ID != "n2" || all[1].Content != "old branch" {
		t.Fatalf("inactive branch changed: %#v", all[1])
	}
	active := reopened.LoadActiveBranch("desktop-user")
	if len(active) != 3 || active[1].Content != "new branch edited" || active[2].Content != "next" {
		t.Fatalf("active branch = %#v", active)
	}
	if got := reopened.ActiveBranchTipID("desktop-user"); got != newTip {
		t.Fatalf("persisted tip = %q, want %q", got, newTip)
	}
	hits, err := reopened.SearchEntries("desktop-user", "edited", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != "n3" {
		t.Fatalf("updated search hits = %#v", hits)
	}
}

func TestConversationSQLiteUnloadedUpdateAndAppendDoNotLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seedBranchedConversation(t, path)

	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	loaded := recordSessionEntriesLoads(t)

	changed := cm.UpdateEntries("desktop-user", func(entries []ConversationEntry) ([]ConversationEntry, bool) {
		for i := range entries {
			if entries[i].ID == "n3" {
				entries[i].Content = "updated via callback"
			}
		}
		return entries, true
	})
	if !changed {
		t.Fatal("UpdateEntries reported no change")
	}
	cm.Append("desktop-user", ConversationEntry{Role: "assistant", Content: "appended"})
	if len(*loaded) != 0 {
		t.Fatalf("unloaded update/append loaded the transcript: %v", *loaded)
	}
	active := cm.LoadActiveBranch("desktop-user")
	if len(active) != 3 || active[1].Content != "updated via callback" || active[2].Content != "appended" {
		t.Fatalf("active branch = %#v", active)
	}
	all := cm.LoadAll("desktop-user")
	if len(all) != 4 {
		t.Fatalf("all entries = %#v", all)
	}
	if all[1].ID != "n2" || all[1].Content != "old branch" {
		t.Fatalf("inactive branch changed: %#v", all[1])
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	resident := sh.sessions["desktop-user"] != nil && sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if resident {
		t.Fatal("mutations hydrated the session cache")
	}
}

func TestConversationSQLiteUnloadedCheckpointDoesNotLoadAndPreservesBranches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seedBranchedConversation(t, path)

	cm := NewPersistentConversationMemory(path)
	loaded := recordSessionEntriesLoads(t)

	entries := append(cm.LoadActiveBranch("desktop-user"), ConversationEntry{Role: "assistant", Content: "checkpoint tool output"})
	if err := cm.PersistInFlightCheckpoint("desktop-user", entries, "in flight task", "D:/project", "run-1", InFlightCheckpoint{
		Sequence:        1,
		LastToolName:    "read_file",
		SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if len(*loaded) != 0 {
		t.Fatalf("unloaded checkpoint loaded the transcript: %v", *loaded)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	session := sh.sessions["desktop-user"]
	if session == nil || session.entriesLoaded {
		sh.mu.RUnlock()
		t.Fatalf("checkpoint hydrated the session cache: %#v", session)
	}
	if session.inFlightTask != "in flight task" || session.inFlightRunID != "run-1" {
		sh.mu.RUnlock()
		t.Fatalf("in-flight marker = %q/%q", session.inFlightTask, session.inFlightRunID)
	}
	sh.mu.RUnlock()

	active := cm.LoadActiveBranch("desktop-user")
	if len(active) != 3 || active[2].Content != "checkpoint tool output" {
		t.Fatalf("active branch after checkpoint = %#v", active)
	}
	all := cm.LoadAll("desktop-user")
	if len(all) != 4 || all[1].ID != "n2" || all[1].Content != "old branch" {
		t.Fatalf("entries after checkpoint = %#v", all)
	}

	// A different run must still be refused without loading the transcript.
	if err := cm.PersistInFlightCheckpoint("desktop-user", active, "other", "D:/project", "run-2", InFlightCheckpoint{Sequence: 2}); err == nil {
		t.Fatal("checkpoint for another run unexpectedly succeeded")
	}
	if len(*loaded) != 0 {
		t.Fatalf("conflicting checkpoint loaded the transcript: %v", *loaded)
	}

	// Save-and-complete clears the marker and keeps both branches intact.
	if err := cm.SaveAndCompleteInFlightCheckpointForRun("desktop-user", "run-1", active); err != nil {
		t.Fatal(err)
	}
	if len(*loaded) != 0 {
		t.Fatalf("unloaded save-and-complete loaded the transcript: %v", *loaded)
	}
	cm.Stop()
	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	active = reopened.LoadActiveBranch("desktop-user")
	if len(active) != 3 || active[2].Content != "checkpoint tool output" {
		t.Fatalf("reopened active branch = %#v", active)
	}
	all = reopened.LoadAll("desktop-user")
	if len(all) != 4 || all[1].ID != "n2" {
		t.Fatalf("reopened all entries = %#v", all)
	}
	sh = reopened.metadataShard("desktop-user")
	sh.mu.RLock()
	session = sh.sessions["desktop-user"]
	if session == nil || session.entriesLoaded || session.inFlightTask != "" || session.inFlightRunID != "" {
		sh.mu.RUnlock()
		t.Fatalf("reopened marker = %#v", session)
	}
	sh.mu.RUnlock()
}

func TestConversationSQLiteBranchMetadataReadsWithoutLoading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seedBranchedConversation(t, path)

	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	loaded := recordSessionEntriesLoads(t)

	points := cm.BranchPointsForUser("desktop-user")
	info, ok := points["n1"]
	if !ok {
		t.Fatalf("branch points = %#v, want n1", points)
	}
	if len(points) != 1 || len(info.BranchIDs) != 2 || info.BranchIDs[0] != "n2" || info.BranchIDs[1] != "n3" {
		t.Fatalf("branch info = %#v", info)
	}
	if len(info.Labels) != 2 || info.Labels[0] != "old branch" || info.Labels[1] != "new branch" {
		t.Fatalf("branch labels = %#v", info.Labels)
	}
	if got := cm.EntryCount("desktop-user"); got != 3 {
		t.Fatalf("EntryCount = %d, want 3", got)
	}
	users := cm.LoadEntriesByRole("desktop-user", "user")
	if len(users) != 1 || users[0].ID != "n1" || users[0].Content != "root" {
		t.Fatalf("user entries = %#v", users)
	}
	if len(*loaded) != 0 {
		t.Fatalf("branch metadata reads loaded the transcript: %v", *loaded)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	resident := sh.sessions["desktop-user"] != nil && sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if resident {
		t.Fatal("branch metadata reads hydrated the session cache")
	}

	// The loaded in-memory tree must agree with the SQL branch metadata.
	cm.ensureSessionEntriesLoaded("desktop-user")
	loadedPoints := cm.BranchPointsForUser("desktop-user")
	loadedInfo, ok := loadedPoints["n1"]
	if !ok || len(loadedInfo.BranchIDs) != len(info.BranchIDs) {
		t.Fatalf("loaded branch info = %#v", loadedPoints)
	}
	sort.Strings(loadedInfo.BranchIDs)
	wantIDs := append([]string(nil), info.BranchIDs...)
	sort.Strings(wantIDs)
	if loadedInfo.BranchIDs[0] != wantIDs[0] || loadedInfo.BranchIDs[1] != wantIDs[1] {
		t.Fatalf("loaded branch ids = %v, want %v", loadedInfo.BranchIDs, wantIDs)
	}
	if got := cm.EntryCount("desktop-user"); got != 3 {
		t.Fatalf("loaded EntryCount = %d, want 3", got)
	}
}

func TestConversationSQLiteUnloadedSaveAdoptsCompletedCompactionSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
		{Role: "assistant", Content: "summary text", ID: "n2", ParentID: "n1", Timestamp: 2, CompactionID: "cmp-1"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(path)
	defer reopened.Stop()
	loaded := recordSessionEntriesLoads(t)
	reopened.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
		{Role: "assistant", Content: "placeholder", ID: "n2", ParentID: "n1", Timestamp: 2, CompactionID: "cmp-1", CompactionSource: "pending source"},
		{Role: "user", Content: "next", Timestamp: 3},
	})
	if len(*loaded) != 0 {
		t.Fatalf("unloaded compaction save loaded the transcript: %v", *loaded)
	}
	active := reopened.LoadActiveBranch("desktop-user")
	if len(active) != 3 {
		t.Fatalf("active branch = %#v", active)
	}
	if active[1].Content != "summary text" || active[1].CompactionSource != "" {
		t.Fatalf("adopted compaction entry = %#v", active[1])
	}
}
