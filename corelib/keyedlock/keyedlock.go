// Package keyedlock provides a per-key mutex table that releases its entries
// once no caller holds or waits for them, so keyed serialization cannot grow
// without bound as keys come and go.
package keyedlock

import "sync"

// Table serializes work per key without keeping one mutex per key forever.
// Every holder and waiter keeps a reference to the key's entry; the last
// release removes it. An entry is never removed while a goroutine holds or
// waits for it, so callers for the same key still meet on one mutex.
//
// The zero value is ready to use. A Table must not be copied after first use.
type Table struct {
	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	mu   sync.Mutex
	refs int
}

func (t *Table) acquireEntry(key string) *entry {
	t.mu.Lock()
	if t.entries == nil {
		t.entries = make(map[string]*entry)
	}
	ent := t.entries[key]
	if ent == nil {
		ent = &entry{}
		t.entries[key] = ent
	}
	ent.refs++
	t.mu.Unlock()
	return ent
}

func (t *Table) releaseEntry(key string, ent *entry) {
	t.mu.Lock()
	ent.refs--
	if ent.refs == 0 && t.entries[key] == ent {
		delete(t.entries, key)
	}
	t.mu.Unlock()
}

func (t *Table) unlockFunc(key string, ent *entry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			ent.mu.Unlock()
			t.releaseEntry(key, ent)
		})
	}
}

// Lock blocks until key is free and returns the matching unlock function.
// Calling the unlock function more than once is a no-op after the first call.
func (t *Table) Lock(key string) func() {
	ent := t.acquireEntry(key)
	ent.mu.Lock()
	return t.unlockFunc(key, ent)
}

// TryLock acquires key without blocking. A failed attempt keeps no entry.
// Calling the unlock function more than once is a no-op after the first call.
func (t *Table) TryLock(key string) (func(), bool) {
	ent := t.acquireEntry(key)
	if !ent.mu.TryLock() {
		t.releaseEntry(key, ent)
		return func() {}, false
	}
	return t.unlockFunc(key, ent), true
}

// Count reports the number of live entries (keys held or waited on).
func (t *Table) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}
