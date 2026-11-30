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

// Ack is one button press. ClickedAt is UTC RFC3339. The desktop turns that
// instant into a local calendar period when deciding whether the banner
// comes back.
type Ack struct {
	NotificationID string `json:"notification_id"`
	ClickedAt      string `json:"clicked_at"`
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

// Ack records the button press, replacing an earlier press of the same notice.
func (s *Store) Ack(path, id string, at time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 200 {
		return ErrEmptyID
	}
	if s == nil {
		return errors.New("pinned banner ack store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.openLocked(path)
	if err != nil {
		return err
	}
	clicked := at.UTC().Format(time.RFC3339)
	_, err = db.Exec(`INSERT INTO pinned_banner_ack (notification_id, clicked_at)
		VALUES (?, ?)
		ON CONFLICT(notification_id) DO UPDATE SET clicked_at = excluded.clicked_at`, id, clicked)
	if err != nil {
		return fmt.Errorf("ack pinned banner: %w", err)
	}
	return nil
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
	rows, err := db.Query(`SELECT notification_id, clicked_at FROM pinned_banner_ack ORDER BY notification_id`)
	if err != nil {
		return nil, fmt.Errorf("list pinned banner acks: %w", err)
	}
	defer rows.Close()
	out := make([]Ack, 0)
	for rows.Next() {
		var ack Ack
		if err := rows.Scan(&ack.NotificationID, &ack.ClickedAt); err != nil {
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
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pinned_banner_ack (
		notification_id TEXT PRIMARY KEY,
		clicked_at TEXT NOT NULL
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create pinned banner ack table: %w", err)
	}
	s.db = db
	s.path = path
	return db, nil
}
