package memory

import (
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkFlushBatchVsPerEntry measures what the batch flush path in
// Store.flush buys over the per-entry loop it replaced. It is a benchmark
// rather than a test so it never runs (and never flakes) as part of the
// normal suite. The correctness of the branch is pinned by
// TestStoreFlushUsesBatchBackend.
func BenchmarkFlushBatchVsPerEntry(b *testing.B) {
	const entries = 200

	newEntries := func() []*Entry {
		out := make([]*Entry, 0, entries)
		for i := 0; i < entries; i++ {
			out = append(out, &Entry{
				ID:       fmt.Sprintf("bench-%04d", i),
				Content:  fmt.Sprintf("content for entry %d", i),
				Category: Category("note"),
			})
		}
		return out
	}

	b.Run("per-entry", func(b *testing.B) {
		dbPath := filepath.Join(b.TempDir(), "per-entry.db")
		backend, err := NewSQLiteBackend(dbPath)
		if err != nil {
			b.Fatalf("NewSQLiteBackend: %v", err)
		}
		defer backend.Close()
		rows := newEntries()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for _, row := range rows {
				if err := backend.UpdateEntry(row); err != nil {
					b.Fatalf("UpdateEntry: %v", err)
				}
			}
		}
	})

	b.Run("batch", func(b *testing.B) {
		dbPath := filepath.Join(b.TempDir(), "batch.db")
		backend, err := NewSQLiteBackend(dbPath)
		if err != nil {
			b.Fatalf("NewSQLiteBackend: %v", err)
		}
		defer backend.Close()
		rows := newEntries()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := backend.UpdateEntries(rows); err != nil {
				b.Fatalf("UpdateEntries: %v", err)
			}
		}
	})
}
