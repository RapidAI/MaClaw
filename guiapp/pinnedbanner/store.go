// Package pinnedbanner records, on this computer, that the person pressed
// the action button of a pinned floating banner. The Hub still decides the
// schedule. This store only remembers the click.
package pinnedbanner

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Ack is the button-press count for one notice on this computer.
// ClickedAt is the latest press, UTC RFC3339. PeriodKey is the local
// calendar period those presses belong to. An empty key means the count
// never resets. A different key on the next press starts again at one.
type Ack struct {
	NotificationID string `json:"notification_id"`
	ClickCount     int    `json:"click_count"`
	ClickedAt      string `json:"clicked_at"`
	PeriodKey      string `json:"period_key"`
}

// ErrEmptyID rejects a click that names no notice.
var ErrEmptyID = errors.New("notification id is required")

// Store is one SQLite file. A data-directory change closes it; the next
// call opens the file under the new directory.
type Store struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
}

// New returns a store that opens its database on the first call.
func New() *Store {
	return &Store{}
}

// Close drops the open database. The next Ack or List opens it again.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

func (s *Store) closeLocked() {
	if s.db == nil {
		return
	}
	_ = s.db.Close()
	s.db = nil
	s.path = ""
}

// Ack records one button press. The same period key increments the count.
// A different key, including the first press of a new period, stores 1.
func (s *Store) Ack(path, id, periodKey string, at time.Time) (Ack, error) {
	id = strings.TrimSpace(id)
	periodKey = strings.TrimSpace(periodKey)
	if id == "" || len(id) > 200 {
		return Ack{}, ErrEmptyID
	}
	if len(periodKey) > 32 {
		periodKey = periodKey[:32]
	}
	if s == nil {
		return Ack{}, errors.New("pinned banner ack store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.openLocked(path)
	if err != nil {
		return Ack{}, err
	}
	clicked := at.UTC().Format(time.RFC3339)
	var ack Ack
	err = db.QueryRow(`INSERT INTO pinned_banner_ack (notification_id, click_count, clicked_at, period_key)
		VALUES (?, 1, ?, ?)
		ON CONFLICT(notification_id) DO UPDATE SET
			click_count = CASE
				WHEN pinned_banner_ack.period_key = excluded.period_key THEN pinned_banner_ack.click_count + 1
				ELSE 1
			END,
			clicked_at = excluded.clicked_at,
			period_key = excluded.period_key
		RETURNING notification_id, click_count, clicked_at, period_key`, id, clicked, periodKey).Scan(
		&ack.NotificationID, &ack.ClickCount, &ack.ClickedAt, &ack.PeriodKey,
	)
	if err != nil {
		return Ack{}, fmt.Errorf("ack pinned banner: %w", err)
	}
	return ack, nil
}

// List returns every recorded press. The slice is empty, never nil, when
// nothing has been pressed.
func (s *Store) List(path string) ([]Ack, error) {
	if s == nil {
		return nil, errors.New("pinned banner ack store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.openLocked(path)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT notification_id, click_count, clicked_at, period_key FROM pinned_banner_ack ORDER BY notification_id`)
	if err != nil {
		return nil, fmt.Errorf("list pinned banner acks: %w", err)
	}
	defer rows.Close()
	out := make([]Ack, 0)
	for rows.Next() {
		var ack Ack
		if err := rows.Scan(&ack.NotificationID, &ack.ClickCount, &ack.ClickedAt, &ack.PeriodKey); err != nil {
			return nil, fmt.Errorf("scan pinned banner ack: %w", err)
		}
		out = append(out, ack)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pinned banner acks: %w", err)
	}
	return out, nil
}

func (s *Store) openLocked(path string) (*sql.DB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("pinned banner ack path is required")
	}
	path = filepath.Clean(path)
	if s.db != nil && s.path == path {
		return s.db, nil
	}
	s.closeLocked()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create pinned banner ack directory: %w", err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open pinned banner ack database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pinned_banner_ack (
		notification_id TEXT PRIMARY KEY,
		click_count INTEGER NOT NULL DEFAULT 1,
		clicked_at TEXT NOT NULL,
		period_key TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create pinned banner ack table: %w", err)
	}
	// Databases created before the click count stored only the latest time.
	// One old press counts as one. An empty period key is the legacy row;
	// the desktop still reads it from clicked_at until the next press.
	for _, stmt := range []string{
		`ALTER TABLE pinned_banner_ack ADD COLUMN click_count INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE pinned_banner_ack ADD COLUMN period_key TEXT NOT NULL DEFAULT ''`,
	} {
		_, _ = db.Exec(stmt)
	}
	s.db = db
	s.path = path
	return db, nil
}
