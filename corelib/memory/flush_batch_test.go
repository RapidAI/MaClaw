package memory

import (
	"sync"
	"testing"
)

// countingBackend records how the Store reaches the backend during a flush.
// It implements BatchStorageBackend, which is the branch Store.flush takes
// for a backend that supports it.
type countingBackend struct {
	mu           sync.Mutex
	batchCalls   int
	batchEntries int
	perEntry     int
}

func (b *countingBackend) LoadAll() ([]Entry, error) { return nil, nil }

func (b *countingBackend) SaveEntry(entry *Entry) error { return nil }

func (b *countingBackend) UpdateEntry(entry *Entry) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.perEntry++
	return nil
}

func (b *countingBackend) UpdateEntries(entries []*Entry) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batchCalls++
	b.batchEntries += len(entries)
	return nil
}

func (b *countingBackend) DeleteEntry(id string) error { return nil }

func (b *countingBackend) Since(version int64) ([]Entry, []string, error) { return nil, nil, nil }

func (b *countingBackend) MaxVersion() (int64, error) { return 0, nil }

func (b *countingBackend) SupportsSync() bool { return false }

func (b *countingBackend) Close() error { return nil }

// TestStoreFlushUsesBatchBackend pins the branch Store.flush takes: a
// backend that supports BatchStorageBackend is written once per flush, not
// once per entry. The per-entry loop is the fallback for a backend without
// the batch interface and is covered by the other backend's own tests.
func TestStoreFlushUsesBatchBackend(t *testing.T) {
	s := &Store{backend: &countingBackend{}}
	s.entries = []Entry{
		{ID: "a", Content: "one"},
		{ID: "b", Content: "two"},
		{ID: "c", Content: "three"},
	}
	s.dirty = true

	if err := s.flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	b := s.backend.(*countingBackend)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.batchCalls != 1 {
		t.Fatalf("batch calls = %d, want 1", b.batchCalls)
	}
	if b.batchEntries != 3 {
		t.Fatalf("batch entries = %d, want 3", b.batchEntries)
	}
	if b.perEntry != 0 {
		t.Fatalf("per-entry calls = %d, want 0", b.perEntry)
	}
}

// versionedBatchBackend records which rows a flush wrote and stamps a version
// on them, the way the SQLite backend does.
type versionedBatchBackend struct {
	countingBackend
	ids     []string
	version int64
}

func (b *versionedBatchBackend) UpdateEntries(entries []*Entry) error {
	if err := b.countingBackend.UpdateEntries(entries); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		b.version++
		entry.Version = b.version
		b.ids = append(b.ids, entry.ID)
	}
	return nil
}

// TestStoreFlushWritesOnlyDirtyIDs pins the incremental backend flush: a
// dirty id set writes those rows, writes the new version back onto the
// in-memory entry, and leaves every other row untouched.
func TestStoreFlushWritesOnlyDirtyIDs(t *testing.T) {
	backend := &versionedBatchBackend{}
	s := &Store{backend: backend}
	s.entries = []Entry{
		{ID: "a", Content: "one"},
		{ID: "b", Content: "two"},
		{ID: "c", Content: "three"},
	}
	s.dirty = true
	s.dirtyIDs = map[string]struct{}{"b": {}}

	if err := s.flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	backend.mu.Lock()
	got := append([]string(nil), backend.ids...)
	backend.mu.Unlock()
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("flushed ids = %v, want [b]", got)
	}
	if s.entries[0].Version != 0 || s.entries[2].Version != 0 {
		t.Fatalf("untouched versions = %d %d, want 0 0", s.entries[0].Version, s.entries[2].Version)
	}
	if s.entries[1].Version != 1 {
		t.Fatalf("dirty row version = %d, want 1", s.entries[1].Version)
	}
	if s.dirty {
		t.Fatal("flush left the store dirty")
	}
}
