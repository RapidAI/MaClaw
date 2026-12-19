package agent

import (
	"fmt"
	"path/filepath"
	"testing"
)

func seedMultiChildBranchConversation(t *testing.T, path string) {
	t.Helper()
	cm := NewPersistentConversationMemory(path)
	saves := [][]ConversationEntry{
		{
			{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
			{Role: "assistant", Content: "first reply", ID: "n2", ParentID: "n1", Timestamp: 2},
		},
		{
			{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
			{Role: "assistant", Content: "second reply", ID: "n3", ParentID: "n1", Timestamp: 3},
		},
		{
			{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
			{Role: "assistant", Content: "second reply", ID: "n3", ParentID: "n1", Timestamp: 3},
			{Role: "user", Content: "follow-up", ID: "n4", ParentID: "n3", Timestamp: 4},
		},
		{
			{Role: "user", Content: "root", ID: "n1", Timestamp: 1},
			{Role: "assistant", Content: "third reply", ID: "n5", ParentID: "n1", Timestamp: 5},
		},
	}
	for _, entries := range saves {
		cm.Save("desktop-user", entries)
	}
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()
}

// BranchCountsForEntries must report the same branch counts as
// BranchPointsForUser (and agree between the unloaded SQLite and loaded tree
// paths) without decoding branch child payloads or hydrating the session. Only
// the requested entry IDs are counted; a single-child parent is not a branch.
func TestConversationSQLiteBranchCountsMatchBranchPointsWithoutLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	seedMultiChildBranchConversation(t, path)

	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	loaded := recordSessionEntriesLoads(t)

	// Ask for the active-branch IDs plus an empty legacy ID and extra missing
	// IDs spanning the query chunk size.
	ids := []string{"n1", "n3", "n4", "n5", ""}
	for i := 0; i < 405; i++ {
		ids = append(ids, fmt.Sprintf("missing-%d", i))
	}
	ids = append(ids, "n1")
	counts := cm.BranchCountsForEntries("desktop-user", ids)
	if len(counts) != 1 || counts["n1"] != 3 {
		t.Fatalf("branch counts = %#v, want n1=3 (n3 has a single child)", counts)
	}
	if got := cm.BranchCountsForEntries("desktop-user", []string{"n3", "n4"}); len(got) != 0 {
		t.Fatalf("single-child/leaf counts = %#v, want empty", got)
	}
	if got := cm.BranchCountsForEntries("desktop-user", []string{"n2"}); len(got) != 0 {
		t.Fatalf("non-parent counts = %#v, want empty", got)
	}
	if len(*loaded) != 0 {
		t.Fatalf("branch counts loaded the transcript: %v", *loaded)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	resident := sh.sessions["desktop-user"] != nil && sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if resident {
		t.Fatal("branch counts hydrated the session cache")
	}

	points := cm.BranchPointsForUser("desktop-user")
	if len(points) != len(counts) {
		t.Fatalf("branch points = %#v, counts = %#v", points, counts)
	}
	for id, info := range points {
		if counts[id] != len(info.BranchIDs) {
			t.Fatalf("branch %s: counts=%d branchIDs=%v", id, counts[id], info.BranchIDs)
		}
	}

	// The loaded tree path must agree with the SQLite index path.
	cm.ensureSessionEntriesLoaded("desktop-user")
	loadedCounts := cm.BranchCountsForEntries("desktop-user", []string{"n1", "n3", "n4", "n5"})
	if len(loadedCounts) != len(counts) || loadedCounts["n1"] != counts["n1"] {
		t.Fatalf("loaded branch counts = %#v, want %#v", loadedCounts, counts)
	}
	if got := cm.BranchCountsForEntries("desktop-user", []string{"n3", "n4"}); len(got) != 0 {
		t.Fatalf("loaded single-child/leaf counts = %#v, want empty", got)
	}
}

// WalkEntriesByRole must visit the same role entries in the same order as
// LoadEntriesByRole, support early stop, and never hydrate an unloaded
// SQLite session.
func TestConversationWalkEntriesByRoleStreamsWithoutLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	defer cm.Stop()
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root request", ID: "u0", Timestamp: 1},
		{Role: "assistant", Content: "first reply", ID: "a1", ParentID: "u0", Timestamp: 2},
		{Role: "user", Content: "first branch request", ID: "u1", ParentID: "a1", Timestamp: 3},
		{Role: "assistant", Content: "second reply", ID: "a2", ParentID: "u1", Timestamp: 4},
	})
	cm.Save("desktop-user", []ConversationEntry{
		{Role: "user", Content: "root request", ID: "u0", Timestamp: 1},
		{Role: "assistant", Content: "first reply", ID: "a1", ParentID: "u0", Timestamp: 2},
		{Role: "user", Content: "second branch request", ID: "u2", ParentID: "a1", Timestamp: 5},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	loaded := recordSessionEntriesLoads(t)

	want := cm.LoadEntriesByRole("desktop-user", "user")
	if len(want) != 3 {
		t.Fatalf("want 3 user entries, got %#v", want)
	}
	var got []ConversationEntry
	cm.WalkEntriesByRole("desktop-user", "user", func(entry ConversationEntry) bool {
		got = append(got, entry)
		return false
	})
	if len(got) != len(want) {
		t.Fatalf("walked %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Content != want[i].Content || got[i].Timestamp != want[i].Timestamp {
			t.Fatalf("entry %d: walked %#v, want %#v", i, got[i], want[i])
		}
	}

	stopped := 0
	cm.WalkEntriesByRole("desktop-user", "user", func(entry ConversationEntry) bool {
		stopped++
		return true
	})
	if stopped != 1 {
		t.Fatalf("early stop visited %d entries, want 1", stopped)
	}

	assistants := 0
	cm.WalkEntriesByRole("desktop-user", "assistant", func(entry ConversationEntry) bool {
		if entry.Role != "assistant" {
			t.Fatalf("assistant walk visited role %q", entry.Role)
		}
		assistants++
		return false
	})
	if assistants != 2 {
		t.Fatalf("assistant walk visited %d entries, want 2", assistants)
	}
	if len(*loaded) != 0 {
		t.Fatalf("role walk loaded the transcript: %v", *loaded)
	}
	sh := cm.metadataShard("desktop-user")
	sh.mu.RLock()
	resident := sh.sessions["desktop-user"] != nil && sh.sessions["desktop-user"].entriesLoaded
	sh.mu.RUnlock()
	if resident {
		t.Fatal("role walk hydrated the session cache")
	}

	// Loaded path order and filtering must match the SQLite walk.
	cm.ensureSessionEntriesLoaded("desktop-user")
	var loadedWalk []ConversationEntry
	cm.WalkEntriesByRole("desktop-user", "user", func(entry ConversationEntry) bool {
		loadedWalk = append(loadedWalk, entry)
		return false
	})
	if len(loadedWalk) != len(got) {
		t.Fatalf("loaded walk = %d entries, want %d", len(loadedWalk), len(got))
	}
	loadedIDs := map[string]bool{}
	for _, entry := range loadedWalk {
		loadedIDs[entry.ID] = true
	}
	for _, entry := range got {
		if !loadedIDs[entry.ID] {
			t.Fatalf("loaded walk missing entry %q", entry.ID)
		}
	}
}
