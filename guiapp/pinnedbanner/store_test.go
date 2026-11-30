package pinnedbanner

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAckReplacesAndFollowsTheDataDir(t *testing.T) {
	dir := t.TempDir()
	store := New()
	t.Cleanup(store.Close)

	first := filepath.Join(dir, "a", "pinned_banner_acks.db")
	at := time.Date(2026, 11, 30, 15, 4, 5, 0, time.FixedZone("CST", 8*3600))
	got, err := store.Ack(first, " notice-1 ", "2026-11-30", at)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClickCount != 1 || got.PeriodKey != "2026-11-30" {
		t.Fatalf("first ack = %#v", got)
	}
	if _, err := store.Ack(first, "  ", "2026-11-30", at); err != ErrEmptyID {
		t.Fatalf("empty id error = %v", err)
	}
	rows, err := store.List(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].NotificationID != "notice-1" || rows[0].ClickedAt != "2026-11-30T07:04:05Z" || rows[0].ClickCount != 1 {
		t.Fatalf("rows = %#v", rows)
	}

	later := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err = store.Ack(first, "notice-1", "2026-11-30", later)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClickCount != 2 || got.ClickedAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("same period = %#v", got)
	}
	got, err = store.Ack(first, "notice-1", "2026-12-01", later)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClickCount != 1 || got.PeriodKey != "2026-12-01" {
		t.Fatalf("new period = %#v", got)
	}
	rows, err = store.List(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ClickCount != 1 || rows[0].PeriodKey != "2026-12-01" {
		t.Fatalf("replaced rows = %#v", rows)
	}

	second := filepath.Join(dir, "b", "pinned_banner_acks.db")
	rows, err = store.List(second)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("new directory rows = %#v", rows)
	}
	rows, err = store.List(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ClickedAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("original directory rows = %#v", rows)
	}
}
