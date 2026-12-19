package guiapp

import "github.com/RapidAI/CodeClaw/corelib/keyedlock"

// keyedMutexTable serializes work per key without keeping one mutex per key
// forever. It wraps the shared corelib keyed lock table under this package's
// method names.
type keyedMutexTable struct {
	keyedlock.Table
}

// lock blocks until the key is free and returns the matching unlock function.
func (t *keyedMutexTable) lock(key string) func() { return t.Lock(key) }

// tryLock acquires the key without blocking. A failed attempt keeps no entry.
func (t *keyedMutexTable) tryLock(key string) (func(), bool) { return t.TryLock(key) }

func (t *keyedMutexTable) count() int { return t.Count() }
