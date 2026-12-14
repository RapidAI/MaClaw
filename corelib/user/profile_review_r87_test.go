package user

import (
	"testing"
	"time"
)

func TestModelCallBudgetPrunesStaleDayKeys(t *testing.T) {
	b := NewModelCallBudget()
	day1 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day2 := day1.Add(24 * time.Hour)

	if !b.AllowAccountWithLimit("acct-a", day1, 5) {
		t.Fatal("day1 acct-a should be allowed")
	}
	if !b.AllowAccountWithLimit("acct-b", day1, 5) {
		t.Fatal("day1 acct-b should be allowed")
	}
	if len(b.days) != 2 {
		t.Fatalf("day1 key count = %d, want 2", len(b.days))
	}

	if !b.AllowAccountWithLimit("acct-c", day2, 5) {
		t.Fatal("day2 acct-c should be allowed")
	}
	if len(b.days) != 1 {
		t.Fatalf("day2 should prune stale day1 keys, got %+v", b.days)
	}
	if got := b.UsedAccount("acct-c", day2); got != 1 {
		t.Fatalf("UsedAccount(day2) = %d, want 1", got)
	}
}
