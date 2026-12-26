// Package guiapp implements the persistent desktop-bot outbox.
//
// A desktop-bot turn moves through three states: local (composed, not yet
// sent), synced (sent, waiting for Hub to admit), and admitted (Hub named a
// run, or finishDesktopBotTask settled a sync answer without a run id). Only
// an admitted turn is real: a send that was never acknowledged must not look
// like it executed. This file keeps every send that has not yet been admitted
// in a durable file so the page can show it as still-to-deliver across a
// restart, and so the user can retry it explicitly.
package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// desktopBotOutboxAdmittedKeep is how long an admitted row stays on disk for
// reconcile. Past that it is pruned: the bubble already shows admitted, and
// an unbounded file of every historical turn is not useful.
const desktopBotOutboxAdmittedKeep = 7 * 24 * time.Hour

// DesktopBotOutboxItem is one unsent/unadmitted turn. It persists until Hub
// admits it (state=admitted) or the user retries (status moves back to the
// send path). A non-empty Failed means the delivery hit a hard error and is
// surfaced as retryable rather than silently dropped.
type DesktopBotOutboxItem struct {
	Key        string `json:"key"`
	ID         string `json:"id"`            // messageId used by the chat bubble
	BotID      string `json:"bot_id"`
	UserID     string `json:"user_id"`
	Text       string `json:"text"`
	Phase      string `json:"phase"`         // original send phase; relaunch must keep it
	Status     string `json:"status"`        // queued | admitted | failed
	Failed     string `json:"failed"`        // last delivery error, empty while queued
	Retryable  bool   `json:"retryable"`     // failure is a transport/timeout, retry is safe
	CreatedAt  int64  `json:"created_at"`    // unix ms
	Dispatched int64  `json:"dispatched_at"` // unix ms, 0 until Hub admitted
	UpdatedAt  int64  `json:"updated_at"`    // unix ms
}

// desktopBotOutboxKey builds the per-message durable key from the turn's
// request id so a restart rebinds to the same message idempotent id.
func desktopBotOutboxKey(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ""
	}
	return "desktop-bot-outbox:" + requestID
}

// DesktopBotOutboxSnapshot is the front-end view of one outbox entry plus the
// live send it still binds to (message_id of the bubble it owns).
type DesktopBotOutboxSnapshot struct {
	Items []DesktopBotOutboxItem `json:"items"`
}

var (
	desktopBotOutboxMu     sync.Mutex
	desktopBotOutboxItems  = map[string]*DesktopBotOutboxItem{}
	desktopBotOutboxDir    = ""
	desktopBotOutboxFile   = "desktop_bot_outbox.json"
	desktopBotOutboxDB     *sql.DB
	desktopBotOutboxDBPath = ""
)

const desktopBotOutboxSchema = `
CREATE TABLE IF NOT EXISTS bot_outbox (
	key TEXT PRIMARY KEY,
	id TEXT NOT NULL DEFAULT '',
	bot_id TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL DEFAULT '',
	phase TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'queued',
	failed TEXT NOT NULL DEFAULT '',
	retryable INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	dispatched_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_bot_outbox_bot_status ON bot_outbox(bot_id, status, created_at);
`

func (a *App) desktopBotOutboxDBFilePath() string {
	p := a.desktopBotOutboxPath()
	if p == "" {
		return ""
	}
	return strings.TrimSuffix(p, filepath.Ext(p)) + ".db"
}

func (a *App) desktopBotOutboxEnsureDBLocked() (*sql.DB, error) {
	dbPath := a.desktopBotOutboxDBFilePath()
	if dbPath == "" {
		return nil, fmt.Errorf("desktop bot outbox path is empty")
	}
	if desktopBotOutboxDB != nil && desktopBotOutboxDBPath == dbPath {
		return desktopBotOutboxDB, nil
	}
	if desktopBotOutboxDB != nil {
		_ = desktopBotOutboxDB.Close()
		desktopBotOutboxDB = nil
		desktopBotOutboxDBPath = ""
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(desktopBotOutboxSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	desktopBotOutboxDB = db
	desktopBotOutboxDBPath = dbPath
	return db, nil
}

// desktopBotOutboxPath returns the durable file under the app data dir.
func (a *App) desktopBotOutboxPath() string {
	dir := strings.TrimSpace(desktopBotOutboxDir)
	if dir == "" {
		dir = a.GetDataDir()
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "bots", desktopBotOutboxFile)
}

// desktopBotOutboxInit loads the persisted outbox once the data dir is known.
// It marks any in-flight sends that never reached Hub as still-queued so the
// page can offer an explicit retry rather than replaying them.
func (a *App) desktopBotOutboxInit() {
	path := a.desktopBotOutboxPath()
	if path == "" {
		return
	}
	desktopBotOutboxMu.Lock()
	defer desktopBotOutboxMu.Unlock()

	var items []DesktopBotOutboxItem
	// One-time import from legacy desktop_bot_outbox.json if present.
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if decErr := json.Unmarshal(raw, &items); decErr == nil {
			if db, dbErr := a.desktopBotOutboxEnsureDBLocked(); dbErr == nil {
				if syncErr := desktopBotOutboxSyncDBLocked(db, items); syncErr == nil {
					_ = os.Rename(path, path+".migrated")
				}
			}
		} else {
			log_desktop_bot_outbox("decode failed", decErr)
		}
	} else {
		dbPath := a.desktopBotOutboxDBFilePath()
		if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
			return
		}
		db, err := a.desktopBotOutboxEnsureDBLocked()
		if err != nil {
			log_desktop_bot_outbox("open db failed", err)
			return
		}
		rows, err := db.Query(`SELECT key, id, bot_id, user_id, text, phase, status, failed, retryable, created_at, dispatched_at, updated_at FROM bot_outbox ORDER BY created_at ASC`)
		if err != nil {
			log_desktop_bot_outbox("read db failed", err)
			return
		}
		for rows.Next() {
			var it DesktopBotOutboxItem
			var retryable int
			if err := rows.Scan(&it.Key, &it.ID, &it.BotID, &it.UserID, &it.Text, &it.Phase, &it.Status, &it.Failed, &retryable, &it.CreatedAt, &it.Dispatched, &it.UpdatedAt); err == nil {
				it.Retryable = retryable != 0
				items = append(items, it)
			}
		}
		_ = rows.Close()
	}

	now := time.Now().UnixMilli()
	keepAfter := now - desktopBotOutboxAdmittedKeep.Milliseconds()
	kept := 0
	for i := range items {
		it := items[i]
		if strings.TrimSpace(it.Key) == "" || strings.TrimSpace(it.BotID) == "" {
			continue
		}
		if it.Status != "admitted" && it.Status != "failed" {
			it.Status = "queued"
		}
		if it.Status == "admitted" {
			stamp := it.Dispatched
			if stamp == 0 {
				stamp = it.UpdatedAt
			}
			if stamp > 0 && stamp < keepAfter {
				continue
			}
		}
		copied := it
		desktopBotOutboxItems[it.Key] = &copied
		kept++
	}
	if kept < len(items) {
		a.desktopBotOutboxSave()
	}
}

func desktopBotOutboxSyncDBLocked(db *sql.DB, items []DesktopBotOutboxItem) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_outbox`); err != nil {
		return err
	}
	if len(items) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO bot_outbox(key, id, bot_id, user_id, text, phase, status, failed, retryable, created_at, dispatched_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for _, it := range items {
			retryable := 0
			if it.Retryable {
				retryable = 1
			}
			if _, err := stmt.Exec(it.Key, it.ID, it.BotID, it.UserID, it.Text, it.Phase, it.Status, it.Failed, retryable, it.CreatedAt, it.Dispatched, it.UpdatedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

func log_desktop_bot_outbox(msg string, err error) {
	// Keep the log quiet in tests; the store is best-effort but never panics.
	_ = msg
	_ = err
}

// desktopBotOutboxSave persists the current map into SQLite (bot_outbox table).
// Callers hold desktopBotOutboxMu.
func (a *App) desktopBotOutboxSave() {
	db, err := a.desktopBotOutboxEnsureDBLocked()
	if err != nil {
		return
	}
	items := make([]DesktopBotOutboxItem, 0, len(desktopBotOutboxItems))
	for _, it := range desktopBotOutboxItems {
		if it == nil {
			continue
		}
		items = append(items, *it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt < items[j].CreatedAt })
	_ = desktopBotOutboxSyncDBLocked(db, items)
}

// desktopBotOutboxPersist saves under a short write lock.
func (a *App) desktopBotOutboxPersist() {
	desktopBotOutboxMu.Lock()
	defer desktopBotOutboxMu.Unlock()
	a.desktopBotOutboxSave()
}

// desktopBotOutboxSeed records a send that is about to go out. It is keyed by
// the request id so a later admit finds the same row. phase is stored so a
// later RelaunchDesktopBotOutbox sends the same phase the person originally
// chose (plan/execute/chat), not a hard-coded "chat".
func (a *App) desktopBotOutboxSeed(botID, userID, requestID, text, phase string) {
	botID = strings.TrimSpace(botID)
	key := desktopBotOutboxKey(requestID)
	if botID == "" || key == "" {
		return
	}
	now := time.Now().UnixMilli()
	phase = strings.TrimSpace(phase)
	desktopBotOutboxMu.Lock()
	it := desktopBotOutboxItems[key]
	if it != nil && it.Status == "admitted" {
		// Admitted is terminal. A stray re-seed with the same request id
		// must not reopen the row as queued or the page would again offer
		// 「重试传送」 for work that already ran.
		desktopBotOutboxMu.Unlock()
		return
	}
	if it == nil {
		it = &DesktopBotOutboxItem{Key: key, ID: requestID, BotID: botID, UserID: strings.TrimSpace(userID), Text: text, Phase: phase, CreatedAt: now}
		desktopBotOutboxItems[key] = it
	}
	it.Status = "queued"
	it.Failed = ""
	it.Retryable = false
	it.Text = text
	if phase != "" {
		it.Phase = phase
	}
	it.UpdatedAt = now
	a.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()
	a.emitDesktopBotOutbox()
}

// desktopBotOutboxMarkAdmitted flips a queued item to admitted once the turn
// is real: either Hub named a run (async) or finishDesktopBotTask settled a
// sync answer without a run id (status / reply / discuss / stop). This is
// the only path that makes a delivery real.
func (a *App) desktopBotOutboxMarkAdmitted(botID, requestID string) {
	key := desktopBotOutboxKey(requestID)
	if key == "" {
		return
	}
	now := time.Now().UnixMilli()
	desktopBotOutboxMu.Lock()
	if it := desktopBotOutboxItems[key]; it != nil {
		it.Status = "admitted"
		it.Failed = ""
		it.Dispatched = now
		it.UpdatedAt = now
	}
	a.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()
	a.emitDesktopBotOutbox()
}

// desktopBotOutboxMarkFailed records a delivery error. retryable marks a
// transport/timeout that is safe to send again; a permanent error stays
// visible but not offered for retry.
func (a *App) desktopBotOutboxMarkFailed(requestID, failure string, retryable bool) {
	key := desktopBotOutboxKey(requestID)
	if key == "" {
		return
	}
	failure = strings.TrimSpace(failure)
	now := time.Now().UnixMilli()
	desktopBotOutboxMu.Lock()
	it := desktopBotOutboxItems[key]
	if it != nil && it.Status == "admitted" {
		// admitted is terminal: Hub already named the run. A late or stray
		// failure report must not downgrade a confirmed delivery back to
		// failed, or the page would show executed work as undelivered.
		desktopBotOutboxMu.Unlock()
		return
	}
	if it != nil {
		it.Status = "failed"
		it.Failed = failure
		it.Retryable = retryable
		it.UpdatedAt = now
	}
	a.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()
	a.emitDesktopBotOutbox()
}

// desktopBotOutboxRemove drops a row once the message is settled or the user
// discards it, so a stale entry never reappears.
func (a *App) desktopBotOutboxRemove(requestID string) {
	key := desktopBotOutboxKey(requestID)
	if key == "" {
		return
	}
	desktopBotOutboxMu.Lock()
	delete(desktopBotOutboxItems, key)
	a.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()
	a.emitDesktopBotOutbox()
}

// emitDesktopBotOutbox pushes the current outbox to the page.
func (a *App) emitDesktopBotOutbox() {
	a.emitEvent("desktop-bot-outbox", a.DesktopBotOutboxSnapshot())
}

// DesktopBotOutboxSnapshot returns the durable outbox ordered oldest-first.
func (a *App) DesktopBotOutboxSnapshot() DesktopBotOutboxSnapshot {
	desktopBotOutboxMu.Lock()
	defer desktopBotOutboxMu.Unlock()
	out := make([]DesktopBotOutboxItem, 0, len(desktopBotOutboxItems))
	for _, it := range desktopBotOutboxItems {
		if it == nil {
			continue
		}
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return DesktopBotOutboxSnapshot{Items: out}
}

// ListDesktopBotOutbox is the Wails binding the page polls.
func (a *App) ListDesktopBotOutbox() []DesktopBotOutboxItem {
	return a.DesktopBotOutboxSnapshot().Items
}

// MarkDesktopBotOutboxFailed lets the page record a delivery failure it
// observed itself (for example a send that returned a transport error before
// the Hub round-trip began), so the bubble and the outbox agree.
func (a *App) MarkDesktopBotOutboxFailed(requestID, failure string) error {
	requestID = strings.TrimSpace(requestID)
	failure = strings.TrimSpace(failure)
	if requestID == "" {
		return fmt.Errorf("request id is required")
	}
	a.desktopBotOutboxMarkFailed(requestID, failure, false)
	return nil
}

// desktopBotOutboxTurnInFlight reports whether finishDesktopBotTask is
// already running for this request id. A concurrent Relaunch must refuse —
// two relays on the same client_message_id race local outbox state even
// when Hub is idempotent.
//
// After Hub names the run, setActiveDesktopRunID re-keys the entry under
// runID and deletes the requestID placeholder. Match RequestID on every
// live entry so a Relaunch cannot treat a named-but-still-waiting turn as
// idle (defense in depth next to MarkAdmitted-before-rekey).
func desktopBotOutboxTurnInFlight(botID, requestID string) bool {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	if botID == "" || requestID == "" {
		return false
	}
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	if _, ok := activeDesktopRuns[desktopRunKey(botID, requestID)]; ok {
		return true
	}
	for _, run := range activeDesktopRuns {
		if run != nil && run.BotID == botID && strings.TrimSpace(run.RequestID) == requestID {
			return true
		}
	}
	return false
}

// RelaunchDesktopBotOutbox retries one queued or retryable-failed entry. The
// send is user-initiated only: nothing replays an unadmitted turn on its own,
// because the original may still be in flight or partially applied.
func (a *App) RelaunchDesktopBotOutbox(requestID string) error {
	requestID = strings.TrimSpace(requestID)
	key := desktopBotOutboxKey(requestID)
	if key == "" {
		return fmt.Errorf("request id is required")
	}
	// Read under the outbox lock, then release before touching activeRuns
	// (finish's nameAdmitted takes activeRuns → outbox; reverse order deadlocks).
	desktopBotOutboxMu.Lock()
	it := desktopBotOutboxItems[key]
	var text, botID, phase, status string
	var retryable bool
	if it != nil {
		text, botID, phase = it.Text, it.BotID, strings.TrimSpace(it.Phase)
		status, retryable = it.Status, it.Retryable
	}
	desktopBotOutboxMu.Unlock()
	if botID == "" || text == "" {
		return fmt.Errorf("nothing to retry")
	}
	if status == "admitted" {
		return fmt.Errorf("turn already admitted")
	}
	if status == "failed" && !retryable {
		return fmt.Errorf("turn is not retryable")
	}
	if phase == "" {
		phase = "chat"
	}
	if desktopBotOutboxTurnInFlight(botID, requestID) {
		return fmt.Errorf("turn is still in flight")
	}
	desktopBotOutboxMu.Lock()
	it = desktopBotOutboxItems[key]
	if it == nil || it.BotID != botID {
		desktopBotOutboxMu.Unlock()
		return fmt.Errorf("nothing to retry")
	}
	if it.Status == "admitted" {
		desktopBotOutboxMu.Unlock()
		return fmt.Errorf("turn already admitted")
	}
	if it.Status == "failed" && !it.Retryable {
		desktopBotOutboxMu.Unlock()
		return fmt.Errorf("turn is not retryable: %s", it.Failed)
	}
	it.Status = "queued"
	it.Failed = ""
	it.UpdatedAt = time.Now().UnixMilli()
	a.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()
	a.emitDesktopBotOutbox()
	// Re-run the same send path; the request id stays stable so a duplicate
	// admit binds to the same bubble instead of creating a second line. The
	// item was already re-queued above; finishDesktopBotTask only reports.
	sessionKey := ""
	if userID, _, idErr := desktopBotIdentity(a.desktopBotAccountUserID(), botID); idErr == nil {
		sessionKey = desktopBotLocalSessionKey(userID, botID)
	}
	go func() {
		a.finishDesktopBotTask(requestID, sessionKey, botID, text, phase)
	}()
	return nil
}

// isDesktopBotRetryableErr reports whether a send failure is a transport or
// timeout that a retry can succeed on, as opposed to a permanent rejection
// (validation, auth) that would only fail again.
func isDesktopBotRetryableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"timeout", "timed out", "deadline", "connection", "reset", "refused",
		"eof", "network", "unavailable", "no such host", "temporary", "broken pipe",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// DesktopBotSetOutboxStatus lets the page flag a bubble's delivery state when
// it knows more than the durable store does (for example a deferred response
// it just received, or a heal of a pre-fix sync settle that left the row
// queued under an already-answered bubble). Admitted is allowed only as that
// heal: the normal admit path is still desktopBotOutboxMarkAdmitted.
func (a *App) DesktopBotSetOutboxStatus(requestID, status, failure string) error {
	requestID = strings.TrimSpace(requestID)
	status = strings.TrimSpace(status)
	failure = strings.TrimSpace(failure)
	if requestID == "" {
		return fmt.Errorf("request id is required")
	}
	switch status {
	case "queued":
		desktopBotOutboxMu.Lock()
		if it := desktopBotOutboxItems[desktopBotOutboxKey(requestID)]; it != nil {
			if it.Status == "admitted" {
				// Same terminal rule as MarkFailed: the page must not
				// reopen an admitted turn as still-in-transit.
				desktopBotOutboxMu.Unlock()
				return nil
			}
			it.Status = "queued"
			it.UpdatedAt = time.Now().UnixMilli()
			a.desktopBotOutboxSave()
		}
		desktopBotOutboxMu.Unlock()
		a.emitDesktopBotOutbox()
		return nil
	case "admitted":
		// Heal path: only upgrade a queued row. A real transport failure must
		// not be cleared by a stray page heal.
		botID := ""
		desktopBotOutboxMu.Lock()
		it := desktopBotOutboxItems[desktopBotOutboxKey(requestID)]
		if it == nil {
			desktopBotOutboxMu.Unlock()
			return nil
		}
		if it.Status == "failed" {
			desktopBotOutboxMu.Unlock()
			return nil
		}
		if it.Status == "admitted" {
			desktopBotOutboxMu.Unlock()
			return nil
		}
		botID = it.BotID
		desktopBotOutboxMu.Unlock()
		a.desktopBotOutboxMarkAdmitted(botID, requestID)
		return nil
	case "failed":
		a.desktopBotOutboxMarkFailed(requestID, failure, isDesktopBotRetryableErr(fmt.Errorf("%s", failure)))
		return nil
	default:
		return fmt.Errorf("unsupported outbox status %q", status)
	}
}

// desktopBotOutboxProbe returns the durable state of one request id, used by
// GetActiveDesktopRuns to keep a queued-but-unadmitted turn visible.
func desktopBotOutboxProbe(requestID string) (status, failed string, ok bool) {
	key := desktopBotOutboxKey(requestID)
	if key == "" {
		return "", "", false
	}
	desktopBotOutboxMu.Lock()
	defer desktopBotOutboxMu.Unlock()
	if it := desktopBotOutboxItems[key]; it != nil {
		return it.Status, it.Failed, true
	}
	return "", "", false
}

// desktopBotOutboxForget is the test hook that resets the store.
func desktopBotOutboxForget() {
	desktopBotOutboxMu.Lock()
	defer desktopBotOutboxMu.Unlock()
	desktopBotOutboxItems = map[string]*DesktopBotOutboxItem{}
}
