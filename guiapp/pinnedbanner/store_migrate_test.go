package pinnedbanner

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A database written before the click count stored only the notice and the
// time. Opening it must keep that press as one click with an empty period,
// so a once-banner clicked earlier today stays hidden.
func TestAckReadsAClickRecordedBeforeTheCountExisted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pinned_banner_acks.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE pinned_banner_ack (
		notification_id TEXT PRIMARY KEY,
		clicked_at TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO pinned_banner_ack (notification_id, clicked_at) VALUES (?, ?)`,
		"notice-1", "2026-11-30T07:04:05Z",
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store := New()
	t.Cleanup(store.Close)
	rows, err := store.List(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].NotificationID != "notice-1" || rows[0].ClickCount != 1 || rows[0].PeriodKey != "" || rows[0].ClickedAt != "2026-11-30T07:04:05Z" {
		t.Fatalf("migrated rows = %#v", rows)
	}

	at := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	got, err := store.Ack(path, "notice-1", "", at)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClickCount != 2 || got.PeriodKey != "" {
		t.Fatalf("same empty period = %#v", got)
	}
	got, err = store.Ack(path, "notice-1", "2026-12-01", at)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClickCount != 1 || got.PeriodKey != "2026-12-01" {
		t.Fatalf("new period = %#v", got)
	}
}
