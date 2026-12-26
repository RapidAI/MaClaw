package guiapp

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

// The order of the MBot list after the person dragged the rows.
//
// Hub owns the bots; this file owns where the rows sit on this computer.
// The order is a display preference, not work: no task reads it, so it does
// not have to travel to the server. An empty order means "no custom order",
// and the list then falls back to the name order the frontend computes.
//
// The file lives next to desktop_bot_appearance.db and uses the same shape:
// one row per (account, bot) with the position the row sits at.

const maxDesktopBotOrderEntries = 500

var (
	desktopBotOrderMu           sync.Mutex
	desktopBotOrderDB           *sql.DB
	desktopBotOrderDBPathCached string
)

func closeDesktopBotOrderDBLocked() {
	if desktopBotOrderDB != nil {
		_ = desktopBotOrderDB.Close()
		desktopBotOrderDB = nil
		desktopBotOrderDBPathCached = ""
	}
}

func closeDesktopBotOrderDB() {
	desktopBotOrderMu.Lock()
	closeDesktopBotOrderDBLocked()
	desktopBotOrderMu.Unlock()
}

func acquireDesktopBotOrderDBLocked(dbPath string) (*sql.DB, func(), error) {
	if testing.Testing() {
		db, err := openDesktopBotOrderDB(dbPath)
		if err != nil {
			return nil, nil, err
		}
		db.SetMaxIdleConns(0)
		return db, func() { _ = db.Close() }, nil
	}
	if desktopBotOrderDB != nil && desktopBotOrderDBPathCached == dbPath {
		return desktopBotOrderDB, func() {}, nil
	}
	closeDesktopBotOrderDBLocked()
	db, err := openDesktopBotOrderDB(dbPath)
	if err != nil {
		return nil, nil, err
	}
	desktopBotOrderDB = db
	desktopBotOrderDBPathCached = dbPath
	return db, func() {}, nil
}

func (a *App) desktopBotOrderDBPath() string {
	return filepath.Join(a.GetDataDir(), "desktop_bot_order.db")
}

func desktopBotOrderUserKey(userID string) string {
	key := strings.TrimSpace(userID)
	if key == "" {
		return "local"
	}
	return key
}

func openDesktopBotOrderDB(dbPath string) (*sql.DB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("desktop bot order database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create desktop bot order database directory: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open desktop bot order database: %w", err)
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA busy_timeout=5000"} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure desktop bot order database: %w", err)
		}
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS bot_order (
		user_key TEXT NOT NULL,
		bot_id TEXT NOT NULL,
		position INTEGER NOT NULL,
		PRIMARY KEY (user_key, bot_id)
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create desktop bot order table: %w", err)
	}
	return db, nil
}

// LoadDesktopBotOrder returns the stored order for this account, front to
// back. An account without a stored order returns an empty list, which the
// frontend reads as "sort by name".
func (a *App) LoadDesktopBotOrder(userID string) ([]string, error) {
	desktopBotOrderMu.Lock()
	defer desktopBotOrderMu.Unlock()
	path := a.desktopBotOrderDBPath()
	// A read must not leave a file behind: an account that never arranged
	// anything gets no database at all.
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("stat desktop bot order database: %w", err)
	}
	db, releaseDB, err := acquireDesktopBotOrderDBLocked(path)
	if err != nil {
		return nil, err
	}
	defer releaseDB()
	rows, err := db.Query(`SELECT bot_id FROM bot_order WHERE user_key = ? ORDER BY position ASC`, desktopBotOrderUserKey(userID))
	if err != nil {
		return nil, fmt.Errorf("read desktop bot order: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0, 16)
	for rows.Next() {
		var botID string
		if err := rows.Scan(&botID); err != nil {
			return nil, fmt.Errorf("read desktop bot order: %w", err)
		}
		botID, ok := validDesktopBotID(botID)
		if !ok {
			continue
		}
		out = append(out, botID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read desktop bot order: %w", err)
	}
	return out, nil
}

// SaveDesktopBotOrder replaces the stored order for this account. The ids
// are the rows as they sit now, front to back. A blank id, a duplicate and
// an unknown length are skipped rather than refused, so a half-written
// order still leaves a usable list. An empty list clears the order, which
// puts the list back to the name order.
func (a *App) SaveDesktopBotOrder(userID string, botIDs []string) error {
	desktopBotOrderMu.Lock()
	defer desktopBotOrderMu.Unlock()
	db, releaseDB, err := acquireDesktopBotOrderDBLocked(a.desktopBotOrderDBPath())
	if err != nil {
		return err
	}
	defer releaseDB()

	cleaned := make([]string, 0, len(botIDs))
	seen := make(map[string]bool, len(botIDs))
	for _, raw := range botIDs {
		botID, ok := validDesktopBotID(raw)
		if !ok || seen[botID] {
			continue
		}
		seen[botID] = true
		cleaned = append(cleaned, botID)
		if len(cleaned) >= maxDesktopBotOrderEntries {
			break
		}
	}

	userKey := desktopBotOrderUserKey(userID)
	existingRows, err := db.Query(`SELECT bot_id FROM bot_order WHERE user_key = ? ORDER BY position ASC`, userKey)
	if err != nil {
		return fmt.Errorf("read desktop bot order before save: %w", err)
	}
	existing := make([]string, 0, len(cleaned))
	for existingRows.Next() {
		var botID string
		if scanErr := existingRows.Scan(&botID); scanErr != nil {
			_ = existingRows.Close()
			return fmt.Errorf("scan desktop bot order before save: %w", scanErr)
		}
		existing = append(existing, botID)
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return fmt.Errorf("iterate desktop bot order before save: %w", err)
	}
	_ = existingRows.Close()
	if len(existing) == len(cleaned) {
		same := true
		for i := range cleaned {
			if existing[i] != cleaned[i] {
				same = false
				break
			}
		}
		if same {
			return nil
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin desktop bot order save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM bot_order WHERE user_key = ?`, userKey); err != nil {
		return fmt.Errorf("clear desktop bot order: %w", err)
	}
	if len(cleaned) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO bot_order (user_key, bot_id, position) VALUES (?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("prepare desktop bot order insert: %w", err)
		}
		defer stmt.Close()
		for position, botID := range cleaned {
			if _, err := stmt.Exec(userKey, botID, position); err != nil {
				return fmt.Errorf("save desktop bot order: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit desktop bot order save: %w", err)
	}
	return nil
}

// ClearDesktopBotOrder forgets the custom order for this account. The list
// goes back to the name order the frontend computes.
func (a *App) ClearDesktopBotOrder(userID string) error {
	return a.SaveDesktopBotOrder(userID, nil)
}
