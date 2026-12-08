package memory

import (
	"path/filepath"
	"testing"
	"time"
)

// The startup index rebuild runs in the background, but a store that was just
// opened must still answer a search with the complete entry set: the reader
// waits for the rebuild instead of seeing an empty index.
func TestStoreStartupAsyncBM25SearchesEveryEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memories.json")

	seed, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now().UTC()
	for _, id := range []string{"alpha", "beta", "gamma"} {
		entry := Entry{
			ID: id, Content: "分布式追踪 可观测性 " + id,
			Category: CategoryProjectKnowledge, Strength: 1, AccessCount: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := seed.Save(entry); err != nil {
			t.Fatalf("Save %s: %v", id, err)
		}
	}
	seed.Stop()

	reopened, err := NewStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Stop()

	scores := reopened.bm25.score("分布式追踪")
	for _, id := range []string{"alpha", "beta", "gamma"} {
		if scores[id] <= 0 {
			t.Errorf("entry %q missing from the BM25 index right after the store was opened: %v", id, scores)
		}
	}
}

// A write that lands while the background startup rebuild is still running
// must survive it: the rebuild cannot overwrite an entry it never saw.
func TestStoreStartupAsyncBM25KeepsWriteIssuedDuringRebuild(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memories.json")

	seed, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now().UTC()
	// Enough entries to keep the background rebuild busy while the write
	// below is issued.
	for i := 0; i < 120; i++ {
		entry := Entry{
			ID: "seed-" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Content: "分布式追踪 可观测性 种子条目 编号" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Category: CategoryProjectKnowledge, Strength: 1, AccessCount: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := seed.Save(entry); err != nil {
			t.Fatalf("Save seed %d: %v", i, err)
		}
	}
	seed.Stop()

	reopened, err := NewStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Stop()

	// This write races the background rebuild of the entries loaded above.
	fresh := Entry{
		ID: "fresh", Content: "链路追踪 指标采集 新写入条目",
		Category: CategoryProjectKnowledge, Strength: 1, AccessCount: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := reopened.Save(fresh); err != nil {
		t.Fatalf("Save fresh: %v", err)
	}

	scores := reopened.bm25.score("链路追踪")
	if scores["fresh"] <= 0 {
		t.Errorf("the write issued during the startup rebuild was lost: %v", scores)
	}
	scores = reopened.bm25.score("分布式追踪")
	if len(scores) == 0 {
		t.Error("the preloaded entries are missing after the startup rebuild")
	}
}
