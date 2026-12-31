package memory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// genEntry generates a random Entry with the given content and category.
func genEntry(t *rapid.T, suffix string) Entry {
	content := rapid.StringMatching(`[a-zA-Z0-9 ]{5,80}`).Draw(t, "content"+suffix)
	cat := genCategory().Draw(t, "cat"+suffix)
	nTags := rapid.IntRange(0, 3).Draw(t, "nTags"+suffix)
	tags := make([]string, nTags)
	for i := range tags {
		tags[i] = rapid.StringMatching(`[a-z]{2,8}`).Draw(t, "tag"+suffix+string(rune('0'+i)))
	}
	return Entry{
		ID:          generateID(),
		Content:     content,
		Category:    cat,
		Tags:        tags,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
		AccessCount: rapid.IntRange(1, 100).Draw(t, "access"+suffix),
		Strength:    1.0,
		Scope:       InferScope(cat),
	}
}

// Feature: memory-claude-style-upgrade, Property 5: LRU eviction archives instead of deleting
// **Validates: Requirements 3.1**
//
// At max capacity, saving a new entry causes evicted entry to appear
// in archive and no longer be in active memory.
func TestProperty_LRUArchives(t *testing.T) {
	dir := t.TempDir()

	rapid.Check(t, func(rt *rapid.T) {
		storePath := filepath.Join(dir, rapid.StringMatching(`[a-z]{8}`).Draw(rt, "fname")+".json")
		store, err := NewStore(storePath)
		if err != nil {
			rt.Fatal(err)
		}
		defer store.Stop()

		// Temporarily lower maxItems for test performance.
		store.mu.Lock()
		store.maxItems = 500
		store.mu.Unlock()

		// Fill store to max capacity.
		for i := 0; i < 500; i++ {
			e := Entry{
				Content:     fmt.Sprintf("fill-%03d-%s", i, rapid.StringMatching(`[a-zA-Z]{5,20}`).Draw(rt, "fill")),
				Category:    CategoryProjectKnowledge,
				AccessCount: rapid.IntRange(1, 50).Draw(rt, "fillAccess"),
			}
			if err := store.Save(e); err != nil {
				rt.Fatal(err)
			}
		}

		store.mu.RLock()
		countBefore := len(store.entries)
		store.mu.RUnlock()

		if countBefore != 500 {
			rt.Fatalf("expected 500 entries before new save, got %d", countBefore)
		}

		archiveCountBefore := store.archive.Count()

		// Save one more entry to trigger eviction.
		newEntry := Entry{
			Content:  "trigger-eviction-" + rapid.StringMatching(`[a-z]{5}`).Draw(rt, "trigger"),
			Category: CategoryProjectKnowledge,
		}
		if err := store.Save(newEntry); err != nil {
			rt.Fatal(err)
		}

		store.mu.RLock()
		countAfter := len(store.entries)
		store.mu.RUnlock()

		archiveCountAfter := store.archive.Count()

		// Active memory should be at or below max.
		if countAfter > 500 {
			rt.Fatalf("active memory exceeded max: %d", countAfter)
		}

		// Archive should have gained at least one entry.
		if archiveCountAfter <= archiveCountBefore {
			rt.Fatalf("archive count did not increase: before=%d, after=%d", archiveCountBefore, archiveCountAfter)
		}
	})
}

// Feature: memory-claude-style-upgrade, Property 6: Archive serialization round-trip
// **Validates: Requirements 3.2, 3.7**
//
// Add entries to archive, flush to disk, reload — entries preserved.
func TestProperty_ArchiveRoundTrip(t *testing.T) {
	dir := t.TempDir()

	rapid.Check(t, func(rt *rapid.T) {
		archivePath := filepath.Join(dir, rapid.StringMatching(`[a-z]{8}`).Draw(rt, "fname")+".json")
		// ArchiveStore persists to the SQLite sidecar, not the .json file:
		// removing only the .json leaves the previous iteration's rows, which
		// a fresh open then loads on top of the new batch.
		for _, stale := range []string{archivePath, archiveDBPath(archivePath), archiveDBPath(archivePath) + "-wal", archiveDBPath(archivePath) + "-shm"} {
			_ = os.Remove(stale)
		}

		archive, err := NewArchiveStore(archivePath)
		if err != nil {
			rt.Fatal(err)
		}

		n := rapid.IntRange(1, 20).Draw(rt, "n")
		original := make([]Entry, n)
		for i := 0; i < n; i++ {
			original[i] = genEntry(rt, string(rune('A'+i%26)))
		}

		if err := archive.Add(original...); err != nil {
			rt.Fatal(err)
		}

		// Flush to disk.
		if err := archive.Flush(); err != nil {
			rt.Fatal(err)
		}
		archive.Stop()

		// Reload from disk.
		archive2, err := NewArchiveStore(archivePath)
		if err != nil {
			rt.Fatal(err)
		}
		defer archive2.Stop()

		archive2.mu.RLock()
		loaded := archive2.entries
		archive2.mu.RUnlock()

		if len(loaded) != n {
			rt.Fatalf("expected %d entries after reload, got %d", n, len(loaded))
		}

		// Verify all original entries are present by ID.
		idSet := make(map[string]bool, n)
		for _, e := range loaded {
			idSet[e.ID] = true
		}
		for _, e := range original {
			if !idSet[e.ID] {
				rt.Fatalf("entry %q missing after reload", e.ID)
			}
		}

		// Verify field preservation via JSON round-trip comparison.
		// SQLite stores timestamps in UTC, so normalize both sides to UTC
		// before comparing — the instant is preserved, only the zone label
		// changes.
		for _, orig := range original {
			orig.CreatedAt = orig.CreatedAt.UTC()
			orig.UpdatedAt = orig.UpdatedAt.UTC()
			if len(orig.Tags) == 0 {
				orig.Tags = nil
			}
			for _, le := range loaded {
				if orig.ID == le.ID {
					loadedUTC := le
					loadedUTC.CreatedAt = loadedUTC.CreatedAt.UTC()
					loadedUTC.UpdatedAt = loadedUTC.UpdatedAt.UTC()
					if len(loadedUTC.Tags) == 0 {
						loadedUTC.Tags = nil
					}
					origJSON, _ := json.Marshal(orig)
					loadedJSON, _ := json.Marshal(loadedUTC)
					if string(origJSON) != string(loadedJSON) {
						rt.Fatalf("entry %q fields changed after round-trip", orig.ID)
					}
					break
				}
			}
		}
	})
}

// Feature: memory-claude-style-upgrade, Property 7: Archive capacity invariant
// **Validates: Requirements 3.3**
//
// Archive never exceeds 1000 entries, oldest evicted first.
func TestProperty_ArchiveCapacity(t *testing.T) {
	dir := t.TempDir()

	rapid.Check(t, func(rt *rapid.T) {
		archivePath := filepath.Join(dir, rapid.StringMatching(`[a-z]{8}`).Draw(rt, "fname")+".json")

		archive, err := NewArchiveStore(archivePath)
		if err != nil {
			rt.Fatal(err)
		}
		defer archive.Stop()

		// Add a batch that exceeds capacity.
		total := rapid.IntRange(1000, 1200).Draw(rt, "total")
		entries := make([]Entry, total)
		baseTime := time.Now().Add(-time.Duration(total) * time.Minute)
		for i := 0; i < total; i++ {
			entries[i] = Entry{
				ID:        generateID(),
				Content:   rapid.StringMatching(`[a-z]{5,20}`).Draw(rt, "cap") + string(rune(i%26+'a')),
				Category:  CategoryProjectKnowledge,
				UpdatedAt: baseTime.Add(time.Duration(i) * time.Minute),
				CreatedAt: baseTime.Add(time.Duration(i) * time.Minute),
			}
		}

		if err := archive.Add(entries...); err != nil {
			rt.Fatal(err)
		}

		count := archive.Count()
		if count > 1000 {
			rt.Fatalf("archive exceeded max capacity: %d > 1000", count)
		}

		// Verify the oldest entries were evicted.
		archive.mu.RLock()
		remaining := archive.entries
		archive.mu.RUnlock()

		if len(remaining) > 0 {
			oldestRemaining := remaining[0].UpdatedAt
			for _, e := range remaining[1:] {
				if e.UpdatedAt.Before(oldestRemaining) {
					oldestRemaining = e.UpdatedAt
				}
			}
			cutoffIdx := total - 1000
			if cutoffIdx > 0 {
				lastEvicted := entries[cutoffIdx-1].UpdatedAt
				if lastEvicted.After(oldestRemaining) {
					rt.Fatalf("eviction order wrong: evicted entry (%v) is newer than remaining (%v)",
						lastEvicted, oldestRemaining)
				}
			}
		}
	})
}

// Feature: memory-claude-style-upgrade, Property 8: Archive list filtering consistency
// **Validates: Requirements 3.4**
//
// ListArchive returns correct subset matching category/keyword.
func TestProperty_ArchiveListFilter(t *testing.T) {
	dir := t.TempDir()

	rapid.Check(t, func(rt *rapid.T) {
		archivePath := filepath.Join(dir, rapid.StringMatching(`[a-z]{8}`).Draw(rt, "fname")+".json")

		archive, err := NewArchiveStore(archivePath)
		if err != nil {
			rt.Fatal(err)
		}
		defer archive.Stop()

		n := rapid.IntRange(5, 30).Draw(rt, "n")
		entries := make([]Entry, n)
		for i := 0; i < n; i++ {
			entries[i] = genEntry(rt, string(rune('A'+i%26)))
		}
		if err := archive.Add(entries...); err != nil {
			rt.Fatal(err)
		}

		// Pick a random category filter.
		filterCat := genCategory().Draw(rt, "filterCat")
		// Pick a random keyword from one of the entries' content.
		filterKeyword := ""
		if rapid.Bool().Draw(rt, "useKeyword") {
			idx := rapid.IntRange(0, n-1).Draw(rt, "kwIdx")
			content := entries[idx].Content
			if len(content) > 3 {
				filterKeyword = strings.ToLower(content[:3])
			}
		}

		result := archive.List(filterCat, filterKeyword)

		// Verify: every returned entry matches the filter.
		kw := strings.ToLower(filterKeyword)
		for _, e := range result {
			if filterCat != "" && e.Category != filterCat {
				rt.Fatalf("returned entry category %q doesn't match filter %q", e.Category, filterCat)
			}
			if kw != "" && !containsKeyword(e, kw) {
				rt.Fatalf("returned entry doesn't contain keyword %q", kw)
			}
		}

		// Verify: no matching entry was missed.
		archive.mu.RLock()
		allEntries := archive.entries
		archive.mu.RUnlock()

		expectedCount := 0
		for _, e := range allEntries {
			if filterCat != "" && e.Category != filterCat {
				continue
			}
			if kw != "" && !containsKeyword(e, kw) {
				continue
			}
			expectedCount++
		}
		if len(result) != expectedCount {
			rt.Fatalf("expected %d matching entries, got %d", expectedCount, len(result))
		}
	})
}

// Feature: memory-claude-style-upgrade, Property 9: Restore from archive round-trip
// **Validates: Requirements 3.5, 3.6, 5.6**
//
// Restore removes from archive, adds to active, UpdatedAt~now, AccessCount=1.
func TestProperty_RestoreRoundTrip(t *testing.T) {
	dir := t.TempDir()

	rapid.Check(t, func(rt *rapid.T) {
		storePath := filepath.Join(dir, rapid.StringMatching(`[a-z]{8}`).Draw(rt, "fname")+".json")
		store, err := NewStore(storePath)
		if err != nil {
			rt.Fatal(err)
		}
		defer store.Stop()

		// Create an entry and add it directly to the archive.
		entry := genEntry(rt, "R")
		entry.AccessCount = rapid.IntRange(5, 100).Draw(rt, "oldAccess")
		entry.UpdatedAt = time.Now().Add(-24 * time.Hour) // old timestamp

		if err := store.archive.Add(entry); err != nil {
			rt.Fatal(err)
		}

		archiveCountBefore := store.archive.Count()
		beforeRestore := time.Now()

		// Restore the entry.
		if err := store.RestoreFromArchive(entry.ID); err != nil {
			rt.Fatal(err)
		}

		afterRestore := time.Now()

		// Entry should be removed from archive.
		archiveCountAfter := store.archive.Count()
		if archiveCountAfter != archiveCountBefore-1 {
			rt.Fatalf("archive count: expected %d, got %d", archiveCountBefore-1, archiveCountAfter)
		}

		// Entry should be in active memory.
		store.mu.RLock()
		var found *Entry
		for i := range store.entries {
			if store.entries[i].ID == entry.ID {
				found = &store.entries[i]
				break
			}
		}
		store.mu.RUnlock()

		if found == nil {
			rt.Fatal("restored entry not found in active memory")
		}

		// AccessCount should be 1.
		if found.AccessCount != 1 {
			rt.Fatalf("expected AccessCount=1, got %d", found.AccessCount)
		}

		// UpdatedAt should be approximately now (within 1 second).
		if found.UpdatedAt.Before(beforeRestore) || found.UpdatedAt.After(afterRestore.Add(time.Second)) {
			rt.Fatalf("UpdatedAt %v not within expected range [%v, %v]",
				found.UpdatedAt, beforeRestore, afterRestore.Add(time.Second))
		}

		// Content should be preserved.
		if found.Content != entry.Content {
			rt.Fatalf("content mismatch: %q != %q", found.Content, entry.Content)
		}

		// Category should be preserved.
		if found.Category != entry.Category {
			rt.Fatalf("category mismatch: %q != %q", found.Category, entry.Category)
		}
	})
}

func TestLRUCapacityEvictionSynchronizesSQLiteArchiveTombstone(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	backend := newTestSQLiteBackend(t)
	store.SetBackend(backend, SyncConfig{})
	store.mu.Lock()
	store.maxItems = 2
	store.mu.Unlock()

	entries := []Entry{
		{ID: "capacity-evict", Content: "capacity evict cold", Category: CategoryProjectKnowledge, AccessCount: 1, Strength: 1},
		{ID: "capacity-keep-a", Content: "capacity keep a", Category: CategoryProjectKnowledge, AccessCount: 10, Strength: 1},
		{ID: "capacity-keep-b", Content: "capacity keep b", Category: CategoryProjectKnowledge, AccessCount: 10, Strength: 1},
	}
	for _, entry := range entries {
		if err := store.Save(entry); err != nil {
			t.Fatalf("Save %s: %v", entry.ID, err)
		}
	}

	if got := store.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount=%d, want 2", got)
	}
	archived := store.archive.List(CategoryProjectKnowledge, "capacity evict cold")
	if len(archived) != 1 || archived[0].ID != "capacity-evict" {
		t.Fatalf("evicted entry should be archived, got %+v", archived)
	}

	loaded, err := backend.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	for _, entry := range loaded {
		if entry.ID == "capacity-evict" {
			t.Fatal("evicted entry should be tombstoned from active SQLite rows")
		}
	}
	_, deleted, err := backend.Since(0)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	for _, id := range deleted {
		if id == "capacity-evict" {
			return
		}
	}
	t.Fatalf("evicted entry should appear in SQLite sync tombstones: %v", deleted)
}

func TestLRUCapacityEvictionKeepsDurableTaskManagementEntries(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	store.mu.Lock()
	store.maxItems = 2
	store.mu.Unlock()

	task := Entry{
		ID:          "task-row",
		Content:     "# Keep me",
		Category:    CategoryTaskArtifact,
		SourceType:  "manual",
		Tags:        []string{"task_management", "task_user_created", "C:/tasks/keep"},
		AccessCount: 1,
	}
	noiseA := Entry{ID: "noise-a", Content: "noise a", Category: CategoryProjectKnowledge, AccessCount: 10}
	noiseB := Entry{ID: "noise-b", Content: "noise b", Category: CategoryProjectKnowledge, AccessCount: 10}
	for _, entry := range []Entry{task, noiseA, noiseB} {
		if err := store.Save(entry); err != nil {
			t.Fatalf("Save %s: %v", entry.ID, err)
		}
	}
	if store.ActiveCount() != 2 {
		t.Fatalf("ActiveCount=%d, want 2", store.ActiveCount())
	}
	found := false
	for _, entry := range store.List(CategoryTaskArtifact, "") {
		if entry.ID == "task-row" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("durable task-management entry was evicted")
	}
}

func TestRunGCKeepsDurableTaskManagementEntries(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	task := Entry{
		ID:          "task-gc",
		Content:     "# Keep sidebar row",
		Category:    CategoryTaskArtifact,
		SourceType:  "manual",
		Tags:        []string{"task_management", "C:/tasks/keep"},
		AccessCount: 1,
		UpdatedAt:   time.Now().Add(-48 * time.Hour),
	}
	if err := store.Save(task); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := store.Save(Entry{
			ID:          "noise-" + string(rune('a'+i)),
			Content:     "gc noise " + string(rune('a'+i)),
			Category:    CategoryProjectKnowledge,
			AccessCount: 1,
			UpdatedAt:   time.Now().Add(-time.Duration(i) * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}

	comp := NewCompressor(store, nil, nil)
	comp.SetGCThreshold(2)
	if _, err := comp.RunGC(t.Context()); err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	found := false
	for _, entry := range store.List(CategoryTaskArtifact, "") {
		if entry.ID == "task-gc" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("durable task-management entry was archived by GC")
	}
}

func TestDormantDecaySkipsDurableTaskManagementEntries(t *testing.T) {
	now := time.Now()
	task := Entry{
		Content:   "# Keep me active",
		Category:  CategoryTaskArtifact,
		Tags:      []string{"task_management", "C:/tasks/keep"},
		Strength:  1,
		UpdatedAt: now.Add(-60 * 24 * time.Hour),
	}
	noise := Entry{
		Content:   "old knowledge",
		Category:  CategoryProjectKnowledge,
		Strength:  1,
		UpdatedAt: now.Add(-60 * 24 * time.Hour),
	}
	if n := batchDecayAndMark([]Entry{task, noise}, now); n != 1 {
		t.Fatalf("batchDecayAndMark count=%d, want 1", n)
	}
	updates := dormantDecayUpdates([]Entry{task, noise}, now)
	if len(updates) != 1 || updates[0].Category != CategoryProjectKnowledge {
		t.Fatalf("dormant updates = %#v, want only project knowledge", updates)
	}
}

func TestArchiveStoreAddIsIDIdempotentAndRemoveIDsIsOrdered(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "archive.json")
	archive, err := NewArchiveStore(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Stop()

	first := Entry{ID: "archive-idempotent", Content: "old content", Category: CategoryProjectKnowledge, UpdatedAt: time.Now().Add(-time.Hour)}
	replacement := Entry{ID: "archive-idempotent", Content: "new content", Category: CategoryProjectKnowledge, UpdatedAt: time.Now()}
	second := Entry{ID: "archive-second", Content: "second content", Category: CategoryProjectKnowledge, UpdatedAt: time.Now()}
	if err := archive.AddDurable(first, second); err != nil {
		t.Fatalf("Add first: %v", err)
	}
	if err := archive.AddDurable(replacement); err != nil {
		t.Fatalf("Add replacement: %v", err)
	}
	archiveReloaded, err := NewArchiveStore(archivePath)
	if err != nil {
		t.Fatalf("reload archive: %v", err)
	}
	defer archiveReloaded.Stop()
	if got := archiveReloaded.List(CategoryProjectKnowledge, "new content"); len(got) != 1 || got[0].ID != "archive-idempotent" {
		t.Fatalf("AddDurable should persist replacement before async flush, got %+v", got)
	}
	if got := archive.Count(); got != 2 {
		t.Fatalf("duplicate ID add should replace, got count %d", got)
	}
	peeked := archive.EntriesByIDs([]string{"archive-idempotent", "archive-second"})
	if len(peeked) != 2 || peeked[0].Content != "new content" {
		t.Fatalf("EntriesByIDs should return current entries without removal, got %+v", peeked)
	}

	removed, err := archive.RemoveIDsDurable([]string{"archive-second", "missing", "archive-idempotent", "archive-second"})
	if err != nil {
		t.Fatalf("RemoveIDs: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed len=%d, want 2: %+v", len(removed), removed)
	}
	if removed[0].ID != "archive-second" || removed[1].ID != "archive-idempotent" {
		t.Fatalf("RemoveIDs should follow requested order, got %+v", removed)
	}
	if removed[1].Content != "new content" {
		t.Fatalf("replacement content not preserved: %+v", removed[1])
	}
	if got := archive.Count(); got != 0 {
		t.Fatalf("archive should be empty after removal, got %d", got)
	}
	archiveReloadedAfterRemove, err := NewArchiveStore(archivePath)
	if err != nil {
		t.Fatalf("reload removed archive: %v", err)
	}
	defer archiveReloadedAfterRemove.Stop()
	if got := archiveReloadedAfterRemove.Count(); got != 0 {
		t.Fatalf("RemoveIDsDurable should persist removal before async flush, got %d", got)
	}
	rows, err := archiveReloadedAfterRemove.db.Query(`SELECT action FROM archive_transitions`)
	if err != nil {
		t.Fatalf("query transition audit: %v", err)
	}
	defer rows.Close()
	actions := map[string]bool{}
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatalf("scan transition audit: %v", err)
		}
		actions[action] = true
	}
	if !actions["archive_add_durable"] || !actions["archive_remove_durable"] {
		t.Fatalf("transition audit should record durable add/remove, got %+v", actions)
	}
}

func TestArchiveStoreDoesNotResurrectClearedJSON(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "archive.json")
	raw := []byte(`[{"id":"cold-1","content":"kept on disk","category":"project_knowledge","updated_at":"2026-08-10T12:00:00Z"}]`)
	if err := os.WriteFile(archivePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	archive, err := NewArchiveStore(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if archive.Count() != 1 {
		archive.Stop()
		t.Fatalf("imported archive count = %d, want 1", archive.Count())
	}
	if _, err := archive.RemoveIDsDurable([]string{"cold-1"}); err != nil {
		archive.Stop()
		t.Fatal(err)
	}
	archive.Stop()

	reloaded, err := NewArchiveStore(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Stop()
	if reloaded.Count() != 0 {
		t.Fatalf("deleted archive entry came back from archive.json, count = %d", reloaded.Count())
	}
	kept, err := os.ReadFile(archivePath)
	if err != nil || string(kept) != string(raw) {
		t.Fatal("archive.json was rewritten or removed")
	}
}

func TestNewStoreReconcilesActiveArchiveDuplicateIDs(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "memories.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	entry := Entry{ID: "reconcile-json", Content: "active duplicate json", Category: CategoryProjectKnowledge, AccessCount: 1, Strength: 1}
	if err := store.Save(entry); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := store.Archive().AddDurable(entry); err != nil {
		t.Fatalf("AddDurable: %v", err)
	}
	store.Stop()

	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("reload NewStore: %v", err)
	}
	defer reloaded.Stop()
	if got := reloaded.Archive().EntriesByIDs([]string{"reconcile-json"}); len(got) != 0 {
		t.Fatalf("startup reconciliation should remove active/archive duplicate, got %+v", got)
	}
}

func TestSQLiteStoreReconcilesActiveArchiveDuplicateIDs(t *testing.T) {
	dir := t.TempDir()
	backend, err := NewSQLiteBackend(filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	entry := Entry{ID: "reconcile-sqlite", Content: "active duplicate sqlite", Category: CategoryProjectKnowledge, AccessCount: 1, Strength: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := backend.SaveEntry(&entry); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("Close backend: %v", err)
	}
	archive, err := NewArchiveStore(filepath.Join(dir, "archive.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := archive.AddDurable(entry); err != nil {
		t.Fatalf("AddDurable: %v", err)
	}
	archive.Stop()

	store, err := NewStoreWithMode(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithMode sqlite: %v", err)
	}
	defer store.Stop()
	if got := store.Archive().EntriesByIDs([]string{"reconcile-sqlite"}); len(got) != 0 {
		t.Fatalf("sqlite startup reconciliation should remove active/archive duplicate, got %+v", got)
	}
}

func TestArchiveStoreIncrementalEvictionReloadsExactSet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "archive.json")
	archive, err := NewArchiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	archive.mu.Lock()
	archive.maxItems = 3
	archive.mu.Unlock()
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		entry := Entry{
			ID:          fmt.Sprintf("evict-%d", i),
			Content:     fmt.Sprintf("incremental eviction %d", i),
			Category:    CategoryProjectKnowledge,
			UpdatedAt:   base.Add(time.Duration(i) * time.Minute),
			CreatedAt:   base.Add(time.Duration(i) * time.Minute),
			AccessCount: 1,
			Strength:    1,
		}
		if err := archive.AddDurable(entry); err != nil {
			archive.Stop()
			t.Fatalf("AddDurable %d: %v", i, err)
		}
	}
	archive.Stop()

	reloaded, err := NewArchiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Stop()
	kept := reloaded.List(CategoryProjectKnowledge, "")
	if len(kept) != 3 {
		t.Fatalf("reloaded archive = %+v, want 3 surviving entries", kept)
	}
	for i, entry := range kept {
		want := fmt.Sprintf("evict-%d", i+3)
		if entry.ID != want {
			t.Fatalf("entry %d = %q, want %q (all=%+v)", i, entry.ID, want, kept)
		}
	}
}
