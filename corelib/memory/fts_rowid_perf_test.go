package memory

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSQLiteBackend_FTSRowidMapLegacyBackfillAndUpdates(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mem.db")
	b, err := NewSQLiteBackend(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteBackend: %v", err)
	}

	now := time.Now().UTC()
	e1 := &Entry{ID: "m1", Content: "alpha kubernetes pod scheduling", Category: CategoryUserFact, CreatedAt: now, UpdatedAt: now, Strength: 1}
	e2 := &Entry{ID: "m2", Content: "beta sqlite wal performance", Category: CategoryUserFact, CreatedAt: now, UpdatedAt: now, Strength: 1}
	if err := b.SaveEntry(e1); err != nil {
		t.Fatalf("save e1: %v", err)
	}
	if err := b.SaveEntry(e2); err != nil {
		t.Fatalf("save e2: %v", err)
	}

	// Simulate a legacy DB that has FTS rows but no rowid map or marker yet.
	if _, err := b.db.Exec(`DELETE FROM memories_fts_rowid; DELETE FROM memory_meta WHERE key = 'fts_rowid_map_v1'`); err != nil {
		t.Fatalf("simulate legacy: %v", err)
	}
	_ = b.Close()

	// Reopen: ensureMemoriesFTSRowidMap should backfill existing FTS rowids.
	b, err = NewSQLiteBackend(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = b.Close() }()

	var mapped int
	if err := b.db.QueryRow(`SELECT COUNT(*) FROM memories_fts_rowid`).Scan(&mapped); err != nil || mapped != 2 {
		t.Fatalf("expected 2 backfilled rowid mappings, got %d (err=%v)", mapped, err)
	}

	// Update e1 and verify old FTS row was deleted cleanly via rowid (no duplicate hits).
	e1.Content = "gamma rust compiler borrow checker"
	if err := b.UpdateEntry(e1); err != nil {
		t.Fatalf("update e1: %v", err)
	}
	hitsOld, err := b.SearchTextIDs("kubernetes", 10)
	if err != nil {
		t.Fatalf("search old: %v", err)
	}
	if len(hitsOld) != 0 {
		t.Fatalf("expected 0 hits for replaced term, got %v", hitsOld)
	}
	hitsNew, err := b.SearchTextIDs("compiler", 10)
	if err != nil {
		t.Fatalf("search new: %v", err)
	}
	if len(hitsNew) != 1 || hitsNew[0] != "m1" {
		t.Fatalf("expected [m1] for updated term, got %v", hitsNew)
	}

	// Delete e2 and verify FTS and rowid map are both cleaned.
	if err := b.DeleteEntry("m2"); err != nil {
		t.Fatalf("delete e2: %v", err)
	}
	if hits, _ := b.SearchTextIDs("sqlite", 10); len(hits) != 0 {
		t.Fatalf("expected e2 removed from FTS, got %v", hits)
	}
	if err := b.db.QueryRow(`SELECT COUNT(*) FROM memories_fts_rowid`).Scan(&mapped); err != nil || mapped != 1 {
		t.Fatalf("expected 1 remaining rowid mapping, got %d (err=%v)", mapped, err)
	}

	// Verify FTS delete by rowid uses SQLite FTS5's rowid equality plan
	// ("VIRTUAL TABLE INDEX 0:=") rather than an unconstrained full scan ("INDEX 0:").
	rows, err := b.db.Query(`EXPLAIN QUERY PLAN DELETE FROM memories_fts WHERE rowid = ?`, 1)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		_ = rows.Scan(&id, &parent, &notused, &detail)
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "INDEX 0:=") {
		t.Fatalf("expected FTS5 rowid equality plan (INDEX 0:=), got:\n%s", joined)
	}
}

func BenchmarkSQLiteBackend_SaveEntry_With1000Existing(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	be, err := NewSQLiteBackend(dbPath)
	if err != nil {
		b.Fatalf("NewSQLiteBackend: %v", err)
	}
	defer func() { _ = be.Close() }()

	now := time.Now().UTC()
	seed := make([]*Entry, 1000)
	for i := range seed {
		seed[i] = &Entry{
			ID:        fmt.Sprintf("seed-%04d", i),
			Content:   fmt.Sprintf("existing memory record %d about distributed systems and caching", i),
			Category:  CategoryUserFact,
			CreatedAt: now,
			UpdatedAt: now,
			Strength:  1,
		}
	}
	if err := be.UpdateEntries(seed); err != nil {
		b.Fatalf("seed 1000 entries: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e := &Entry{
			ID:        fmt.Sprintf("new-%d", i),
			Content:   fmt.Sprintf("fresh runtime telemetry event %d", i),
			Category:  CategoryUserFact,
			CreatedAt: now,
			UpdatedAt: now,
			Strength:  1,
		}
		if err := be.SaveEntry(e); err != nil {
			b.Fatalf("SaveEntry: %v", err)
		}
	}
}
