package main

import (
	"crypto/sha1"
	"encoding/hex"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The multibot message state that must outlive a MaClawSrv restart: how
// many notify_main messages each run already sent (the per-run cap), and
// which Hub mailbox ids this server already put in a prompt (consumer-side
// dedupe, so an ack lost on the way to Hub does not show a message twice).
// It is stored in multibot-state.db. multibot-state.json is only the
// pre-migration file. Entries older than two days are dropped.

const multibotStateKeep = 48 * time.Hour

type multibotRunCount struct {
	N  int    `json:"n"`
	At string `json:"at"`
}

type multibotState struct {
	Runs map[string]multibotRunCount `json:"runs"`
	Seen map[string]string           `json:"seen"`
}

var (
	multibotStateMu   sync.Mutex
	multibotStatePath = func() string { return filepath.Join(corelib.MaclawDataDir(), "multibot-state.json") }
)

func loadMultibotState() multibotState {
	st := readMultibotState()
	if st.Runs == nil {
		st.Runs = map[string]multibotRunCount{}
	}
	if st.Seen == nil {
		st.Seen = map[string]string{}
	}
	now := time.Now()
	for k, v := range st.Runs {
		if at, err := time.Parse(time.RFC3339, v.At); err != nil || now.Sub(at) > multibotStateKeep {
			delete(st.Runs, k)
		}
	}
	for k, v := range st.Seen {
		if at, err := time.Parse(time.RFC3339, v); err != nil || now.Sub(at) > multibotStateKeep {
			delete(st.Seen, k)
		}
	}
	return st
}

func saveMultibotState(st multibotState) {
	_ = writeMultibotState(st)
}

// desktopNotifyTake counts one message for runKey; false when the run
// already sent limit.
func desktopNotifyTake(runKey string, limit int) bool {
	multibotStateMu.Lock()
	defer multibotStateMu.Unlock()
	jsonPath := multibotStatePath()
	db, release, err := acquireMultibotDBLocked(jsonPath)
	if err != nil {
		return false
	}
	defer release()
	now := time.Now().UTC()
	var n int
	var at string
	if err := db.QueryRow(`SELECT n, at FROM multibot_runs WHERE run_key = ?`, runKey).Scan(&n, &at); err == nil {
		if !multibotTimestampFresh(at, now) {
			n = 0
		}
	}
	if n >= limit {
		return false
	}
	n++
	stamp := now.Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO multibot_runs(run_key, n, at) VALUES(?,?,?)
		 ON CONFLICT(run_key) DO UPDATE SET n = excluded.n, at = excluded.at`,
		runKey, n, stamp,
	); err != nil {
		closeCachedMultibotDBLocked()
		return false
	}
	pruneExpiredMultibotRowsLocked(db, multibotDBPath(jsonPath), now)
	return true
}

func desktopNotifyGiveBack(runKey string) {
	multibotStateMu.Lock()
	defer multibotStateMu.Unlock()
	jsonPath := multibotStatePath()
	db, release, err := acquireMultibotDBLocked(jsonPath)
	if err != nil {
		return
	}
	defer release()
	now := time.Now().UTC()
	var n int
	var at string
	if err := db.QueryRow(`SELECT n, at FROM multibot_runs WHERE run_key = ?`, runKey).Scan(&n, &at); err != nil {
		return
	}
	if !multibotTimestampFresh(at, now) || n <= 0 {
		return
	}
	if _, err := db.Exec(`UPDATE multibot_runs SET n = ? WHERE run_key = ?`, n-1, runKey); err != nil {
		closeCachedMultibotDBLocked()
	}
}

// desktopInboxFirstSeen marks ids as shown and returns, per id, whether it
// was new.
func desktopInboxFirstSeen(scope string, ids []string) []bool {
	out := make([]bool, len(ids))
	if len(ids) == 0 {
		return out
	}
	multibotStateMu.Lock()
	defer multibotStateMu.Unlock()
	jsonPath := multibotStatePath()
	db, release, err := acquireMultibotDBLocked(jsonPath)
	if err != nil {
		return out
	}
	defer release()
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339)
	tx, err := db.Begin()
	if err != nil {
		closeCachedMultibotDBLocked()
		return out
	}
	selectStmt, err := tx.Prepare(`SELECT at FROM multibot_seen WHERE seen_key = ?`)
	if err != nil {
		_ = tx.Rollback()
		closeCachedMultibotDBLocked()
		return out
	}
	defer selectStmt.Close()
	upsertStmt, err := tx.Prepare(`INSERT INTO multibot_seen(seen_key, at) VALUES(?,?) ON CONFLICT(seen_key) DO UPDATE SET at = excluded.at`)
	if err != nil {
		_ = tx.Rollback()
		closeCachedMultibotDBLocked()
		return out
	}
	defer upsertStmt.Close()
	dirty := false
	for i, id := range ids {
		k := scope + "|" + id
		var existingAt string
		if err := selectStmt.QueryRow(k).Scan(&existingAt); err == nil && multibotTimestampFresh(existingAt, now) {
			continue
		}
		out[i] = true
		if _, err := upsertStmt.Exec(k, stamp); err != nil {
			_ = tx.Rollback()
			closeCachedMultibotDBLocked()
			return make([]bool, len(ids))
		}
		dirty = true
	}
	if dirty {
		if err := tx.Commit(); err != nil {
			closeCachedMultibotDBLocked()
			return make([]bool, len(ids))
		}
		pruneExpiredMultibotRowsLocked(db, multibotDBPath(jsonPath), now)
	} else {
		_ = tx.Rollback()
	}
	return out
}

// desktopMessageKey is the idempotency key Hub dedupes on: the same run
// sending the same message (a retried tool call) files it once.
func desktopMessageKey(runKey string, parts ...string) string {
	sum := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return runKey + ":" + hex.EncodeToString(sum[:8])
}
