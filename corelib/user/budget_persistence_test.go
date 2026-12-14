package user

import (
	"path/filepath"
	"testing"
	"time"
)

func TestModelCallBudgetPersistsAcrossRestartsAndUsesCallerTimezone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ModelCallBudgetFilename)

	// CST (+08:00) 2026-12-13 00:30 is still 2026-12-12 in UTC.
	// ProfileCallDay must use the caller's timezone (local natural day).
	cst := time.FixedZone("CST", 8*3600)
	localMorning := time.Date(2026, 12, 13, 0, 30, 0, 0, cst)
	if got := ProfileCallDay(localMorning); got != "2026-12-13" {
		t.Fatalf("ProfileCallDay(CST 00:30) = %q, want 2026-12-13", got)
	}

	b1 := NewModelCallBudget()
	b1.SetBackingFile(path)
	for i := 0; i < 4; i++ {
		if !b1.AllowAccount("email:alice@example.com", localMorning) {
			t.Fatalf("call %d unexpectedly denied", i+1)
		}
	}

	// Simulate process restart: a fresh budget instance loads the persisted 4 calls.
	b2 := NewModelCallBudget()
	b2.SetBackingFile(path)
	if got := b2.UsedAccount("email:alice@example.com", localMorning); got != 4 {
		t.Fatalf("restarted UsedAccount = %d, want 4", got)
	}
	if got := ReadPersistedModelCallBudget(path, localMorning); got != 4 {
		t.Fatalf("ReadPersistedModelCallBudget = %d, want 4", got)
	}
	for i := 0; i < ModelCallDailyLimit-4; i++ {
		if !b2.AllowAccount("email:alice@example.com", localMorning) {
			t.Fatalf("post-restart call %d unexpectedly denied", i+1)
		}
	}
	if b2.AllowAccount("email:alice@example.com", localMorning) {
		t.Fatalf("10th call across restart should be denied")
	}

	// Next local natural day resets the allowance.
	nextDay := localMorning.Add(24 * time.Hour)
	if !b2.AllowAccount("email:alice@example.com", nextDay) {
		t.Fatalf("next natural day call should be allowed")
	}
	if got := ReadPersistedModelCallBudget(path, nextDay); got != 1 {
		t.Fatalf("ReadPersistedModelCallBudget(nextDay) = %d, want 1", got)
	}
	if got := ReadPersistedModelCallBudget(path, localMorning); got != 0 {
		t.Fatalf("stale previous day should be pruned on persist, got %d", got)
	}

	// Switching data directory isolates counts from the previous backing file.
	otherPath := filepath.Join(t.TempDir(), ModelCallBudgetFilename)
	b2.SetBackingFile(otherPath)
	if got := b2.UsedAccount("email:alice@example.com", nextDay); got != 0 {
		t.Fatalf("switched data dir leaked old count: %d", got)
	}
}
