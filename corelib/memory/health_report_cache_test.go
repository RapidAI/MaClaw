package memory

import (
	"testing"
	"time"
)

func TestHealthReportReusesTheWalkUntilTheStoreChanges(t *testing.T) {
	store, err := NewStoreWithMode(t.TempDir(), StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	defer store.Stop()
	if err := store.Save(Entry{Content: "one fact", Category: CategoryUserFact}); err != nil {
		t.Fatal(err)
	}

	first := store.HealthReport()
	if first.ActiveEntries != 1 || first.MaxCapacity != 2000 {
		t.Fatalf("first = %+v", first)
	}

	// A field edit that does not bump the generation must stay invisible:
	// that is the cached walk. The next real generation publishes it.
	store.mu.Lock()
	store.entries[0].AccessCount = 4
	store.mu.Unlock()
	cached := store.HealthReport()
	if cached.AvgAccessCount != first.AvgAccessCount {
		t.Fatalf("cached access = %v, want the previous walk %v", cached.AvgAccessCount, first.AvgAccessCount)
	}
	if cached.CategoryCounts["user_fact"] != 1 {
		t.Fatalf("cached categories = %+v", cached.CategoryCounts)
	}
	cached.CategoryCounts["user_fact"] = 99
	if again := store.HealthReport(); again.CategoryCounts["user_fact"] != 1 {
		t.Fatalf("caller edit leaked into the cache: %+v", again.CategoryCounts)
	}

	store.mu.Lock()
	store.bumpEntriesGen()
	store.mu.Unlock()
	fresh := store.HealthReport()
	if fresh.AvgAccessCount != 4 {
		t.Fatalf("fresh access = %v, want 4", fresh.AvgAccessCount)
	}

	store.mu.Lock()
	store.maxItems = 10
	store.mu.Unlock()
	resized := store.HealthReport()
	if resized.MaxCapacity != 10 || resized.CapacityPercent != 10 {
		t.Fatalf("resized = %+v, want capacity 10", resized)
	}

	store.mu.Lock()
	store.embedder = &fakeEmbedder{dim: 2}
	store.embedderGen++
	store.mu.Unlock()
	withEmbedder := store.HealthReport()
	if !withEmbedder.EmbedderActive {
		t.Fatal("a new embedder must show up without another entry write")
	}
}

func TestHealthReportRefreshesWhenACountedFactExpires(t *testing.T) {
	store, err := NewStoreWithMode(t.TempDir(), StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	defer store.Stop()

	when := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	store.healthNow = func() time.Time { return when }
	expires := when.Add(time.Hour)
	if err := store.Save(Entry{
		Content:   "true until noon",
		Category:  CategoryUserFact,
		InvalidAt: &expires,
	}); err != nil {
		t.Fatal(err)
	}

	open := store.HealthReport()
	if open.InvalidEntries != 0 || open.RecallableEntries != 1 {
		t.Fatalf("before expiry = %+v", open)
	}
	when = when.Add(30 * time.Minute)
	still := store.HealthReport()
	if still.InvalidEntries != 0 {
		t.Fatalf("mid window = %+v, want the cached walk", still)
	}
	when = expires
	closed := store.HealthReport()
	if closed.InvalidEntries != 1 || closed.RecallableEntries != 1 {
		t.Fatalf("at expiry = %+v, want the fact counted invalid and still recallable", closed)
	}
}

func TestHealthReportSeesAnEmbeddingThatDoesNotBumpDirtyGen(t *testing.T) {
	store, err := NewStoreWithMode(t.TempDir(), StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	defer store.Stop()
	if err := store.Save(Entry{Content: "needs a vector", Category: CategoryUserFact}); err != nil {
		t.Fatal(err)
	}
	before := store.HealthReport()
	if before.NoEmbedding != 1 {
		t.Fatalf("before = %+v, want one missing vector", before)
	}
	gen := store.DirtyGen()

	store.mu.Lock()
	entry := store.entries[0]
	hash := entry.ContentHash
	if hash == "" {
		hash = computeContentHash(entry.Content)
	}
	if err := store.applyEntryEmbeddingLocked(entry.ID, hash, []float32{0.25, 0.5}); err != nil {
		store.mu.Unlock()
		t.Fatal(err)
	}
	store.mu.Unlock()
	if store.DirtyGen() != gen {
		t.Fatal("sqlite embedding write must leave dirtyGen alone; healthRev is the refresh")
	}

	after := store.HealthReport()
	if after.NoEmbedding != 0 {
		t.Fatalf("after = %+v, want the vector counted", after)
	}
}
