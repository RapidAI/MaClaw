package codingruntime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// A coding runtime ledger can be opened by more than one process at the same
// time (GUI, service, TUI, a dev build sharing the same data directory).
// Process-local memory cannot tell another process whether an attempt still
// has a live executor. The startup reconciliation therefore used to mark a
// still-running attempt in another process as abandoned because it was not
// registered in the sweeping process's localLiveWriters map.
//
// Two OS-level marker kinds close that gap:
//
//   - an attempt marker is held exclusively by the process executing the
//     attempt for its whole lifetime. The OS releases it the instant the
//     owner exits, so a crashed process's running attempt is still reconciled
//     immediately at the next open (even while its lease clock is open), while
//     a live attempt in another process is never mistaken for a corpse.
//   - a session marker is held by every open store instance. Queued children
//     and waiting parents have no lease clock and cannot be attributed to a
//     single attempt, so restart reconciliation must not close them while
//     another live session owns the ledger.
//
// Markers live in a dot directory next to the database. Bookkeeping is
// best-effort: when the marker cannot be created the ledger degrades to its
// lease-clock protection instead of blocking task execution.

const liveLockDirName = ".coding-runtime-live"

var errLiveLockHeld = errors.New("coding runtime live lock held")

type liveWriterState struct {
	mu           sync.Mutex
	sessionID    string
	sessionLock  *os.File
	attemptLocks map[string]*os.File
}

func liveLockDirForDBPath(dbPath string) string {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(dbPath), liveLockDirName)
}

func attemptLiveLockPathIn(dir, attemptID string) string {
	return filepath.Join(dir, "attempt-"+attemptID+".lock")
}

func sessionLiveLockPathIn(dir, sessionID string) string {
	return filepath.Join(dir, "session-"+sessionID+".lock")
}

func newLiveWriterState(dbPath string) *liveWriterState {
	state := &liveWriterState{sessionID: uuid.NewString(), attemptLocks: map[string]*os.File{}}
	dir := liveLockDirForDBPath(dbPath)
	if dir == "" {
		return state
	}
	if lock, err := acquireLiveLock(sessionLiveLockPathIn(dir, state.sessionID)); err == nil {
		state.sessionLock = lock
	}
	return state
}

func (s *SQLiteStore) liveLockDir() string {
	if s == nil {
		return ""
	}
	return liveLockDirForDBPath(s.path)
}

func (s *SQLiteStore) attemptLiveLockPath(attemptID string) string {
	return attemptLiveLockPathIn(s.liveLockDir(), attemptID)
}

func (s *SQLiteStore) sessionLiveLockPath(sessionID string) string {
	return sessionLiveLockPathIn(s.liveLockDir(), sessionID)
}

// acquireLiveLock creates path (and its directory) and takes an exclusive
// non-blocking OS lock on it. A probe holds the file for a few microseconds;
// retry briefly instead of failing the attempt start.
func acquireLiveLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		locked, lockErr := tryLockFileExclusive(f)
		if lockErr != nil {
			_ = f.Close()
			return nil, lockErr
		}
		if locked {
			return f, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errLiveLockHeld
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// releaseLiveLock unlocks, closes and removes a lock file. Attempt and
// session ids are never reused, so removing the file after release cannot
// orphan a live holder.
func releaseLiveLock(f *os.File, path string) {
	if f == nil {
		return
	}
	_ = unlockFileExclusive(f)
	_ = f.Close()
	if path != "" {
		_ = os.Remove(path)
	}
}

// probeLiveLock reports whether path is currently exclusively locked by a
// live holder. A missing file means no holder. Callers treat a probe error as
// "live" (conservative): a transient filesystem error must not kill in-flight
// work.
func probeLiveLock(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	locked, lockErr := tryLockFileShared(f)
	if lockErr != nil {
		return false, lockErr
	}
	if !locked {
		return true, nil
	}
	_ = unlockFileExclusive(f)
	return false, nil
}

// acquireAttemptLiveLock holds the cross-process marker for one attempt. It
// returns false when the marker could not be created; the caller still has
// the in-process marker and the lease clock.
func (s *SQLiteStore) acquireAttemptLiveLock(attemptID string) bool {
	if s == nil || s.live == nil || attemptID == "" || s.liveLockDir() == "" {
		return false
	}
	state := s.live
	// A marker this store already holds is not re-acquired: opening the same
	// path again would wait out the acquire retry against our own lock and a
	// later failure would release the marker an active attempt still owns.
	state.mu.Lock()
	held := state.attemptLocks[attemptID] != nil
	state.mu.Unlock()
	if held {
		return false
	}
	path := s.attemptLiveLockPath(attemptID)
	f, err := acquireLiveLock(path)
	if err != nil {
		return false
	}
	state.mu.Lock()
	if state.attemptLocks == nil {
		// The store released its writer state (Close) while this marker was
		// being acquired. Do not resurrect a retired store's map: drop the
		// fresh marker instead of leaking it past Close.
		state.mu.Unlock()
		releaseLiveLock(f, path)
		return false
	}
	if old := state.attemptLocks[attemptID]; old != nil {
		state.mu.Unlock()
		// A concurrent acquire won the map slot; close only the duplicate
		// handle, never the path the held marker owns.
		_ = unlockFileExclusive(f)
		_ = f.Close()
		return false
	}
	state.attemptLocks[attemptID] = f
	state.mu.Unlock()
	return true
}

func (s *SQLiteStore) releaseAttemptLiveLock(attemptID string) {
	if s == nil || s.live == nil || attemptID == "" {
		return
	}
	state := s.live
	state.mu.Lock()
	f := state.attemptLocks[attemptID]
	delete(state.attemptLocks, attemptID)
	state.mu.Unlock()
	if f != nil {
		releaseLiveLock(f, s.attemptLiveLockPath(attemptID))
	}
}

func (s *SQLiteStore) holdsAttemptLiveLock(attemptID string) bool {
	if s == nil || s.live == nil {
		return false
	}
	state := s.live
	state.mu.Lock()
	defer state.mu.Unlock()
	_, ok := state.attemptLocks[attemptID]
	return ok
}

// attemptWriterLive reports whether the attempt still has a live executor:
// on this process's stack, held by this store, or marked by another live
// process sharing the ledger.
func (s *SQLiteStore) attemptWriterLive(attemptID string) bool {
	if localWriterLive(attemptID) || s.holdsAttemptLiveLock(attemptID) {
		return true
	}
	if s == nil || s.liveLockDir() == "" {
		return false
	}
	live, err := probeLiveLock(s.attemptLiveLockPath(attemptID))
	if err != nil {
		return true
	}
	return live
}

// runningAttemptDead is the cross-process counterpart of the package-level
// rule: an open lease is a holder; an expired lease is a holder while a live
// executor (this process or another) still holds its marker.
func (s *SQLiteStore) runningAttemptDead(leaseUntil, now time.Time, attemptID string) bool {
	return !leaseUntil.After(now) && !s.attemptWriterLive(attemptID)
}

// otherLiveSessionExists reports whether another live store session has this
// ledger open. Queued rows and waiting parents cannot be attributed to an
// attempt marker, so reconciliation must skip them while another process can
// still drive them.
func (s *SQLiteStore) otherLiveSessionExists() bool {
	if s == nil || s.live == nil || s.liveLockDir() == "" {
		return false
	}
	dir := s.liveLockDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	state := s.live
	state.mu.Lock()
	ownSessionID := state.sessionID
	state.mu.Unlock()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".lock") {
			continue
		}
		sessionID := strings.TrimSuffix(strings.TrimPrefix(name, "session-"), ".lock")
		if sessionID == ownSessionID {
			continue
		}
		live, probeErr := probeLiveLock(filepath.Join(dir, name))
		if probeErr != nil || live {
			return true
		}
	}
	return false
}

func (s *SQLiteStore) releaseLiveWriterState() {
	if s == nil || s.live == nil {
		return
	}
	state := s.live
	state.mu.Lock()
	attempts := state.attemptLocks
	state.attemptLocks = nil
	sessionLock := state.sessionLock
	state.sessionLock = nil
	sessionID := state.sessionID
	state.mu.Unlock()
	dir := s.liveLockDir()
	for id, f := range attempts {
		releaseLiveLock(f, attemptLiveLockPathIn(dir, id))
	}
	if sessionLock != nil {
		releaseLiveLock(sessionLock, sessionLiveLockPathIn(dir, sessionID))
	}
}
