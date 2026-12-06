package scheduler

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNextRunAfterFixedTimeMatchesManagerCalendar(t *testing.T) {
	task := &ScheduledTask{Hour: 8, Minute: 30, DayOfWeek: -1, DayOfMonth: -1}
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.Local)
	next := NextRunAfter(task, now)
	if next == nil {
		t.Fatal("no next slot")
	}
	if next.Hour() != 8 || next.Minute() != 30 || next.Day() != 30 {
		t.Fatalf("next = %v, want next day 08:30", next)
	}
	// Before the slot the same day is returned.
	before := time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)
	next = NextRunAfter(task, before)
	if next == nil || next.Day() != 29 {
		t.Fatalf("next = %v, want same day 08:30", next)
	}
}

func TestNextRunAfterRespectsWeekdayAndEndDate(t *testing.T) {
	// Monday-only task.
	task := &ScheduledTask{Hour: 8, Minute: 0, DayOfWeek: 1, DayOfMonth: -1}
	// 2026-11-29 is a Sunday.
	sunday := time.Date(2026, 11, 29, 9, 0, 0, 0, time.Local)
	next := NextRunAfter(task, sunday)
	if next == nil || int(next.Weekday()) != 1 {
		t.Fatalf("next = %v, want a Monday", next)
	}
	// End date in the past yields no slot.
	task.EndDate = "2026-11-01"
	if next := NextRunAfter(task, sunday); next != nil {
		t.Fatalf("next = %v, want nil past end date", next)
	}
}

func TestNextRunAfterIntervalAnchorsAtLastRun(t *testing.T) {
	last := time.Date(2026, 11, 29, 8, 0, 0, 0, time.Local)
	task := &ScheduledTask{Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1, IntervalMinutes: 30, LastRunAt: &last}
	now := time.Date(2026, 11, 29, 8, 20, 0, 0, time.Local)
	next := NextRunAfter(task, now)
	if next == nil {
		t.Fatal("no next slot")
	}
	if !next.Equal(last.Add(30 * time.Minute)) {
		t.Fatalf("next = %v, want 08:30 grid point", next)
	}
}

// A calendar slot is named by the local wall clock. A 04:18 slot in UTC+8
// is 20:18 UTC of the previous day: taking the calendar day from the UTC
// instant put the candidate a day early, so the next run collapsed onto the
// slot that had just fired and the row's next run never moved.
func TestCalendarSlotAdvancesPastTheFiredSlot(t *testing.T) {
	prev := time.Local
	time.Local = time.FixedZone("test-utc+8", 8*60*60)
	t.Cleanup(func() { time.Local = prev })

	task := &ScheduledTask{Hour: 4, Minute: 18, DayOfWeek: -1, DayOfMonth: -1}
	due := time.Date(2026, 12, 6, 4, 18, 0, 0, time.Local)
	// The wakeup path hands the due time over in UTC.
	next := NextRunAfter(task, due.UTC())
	if next == nil {
		t.Fatal("no next slot")
	}
	if !next.After(due) {
		t.Fatalf("next = %v, want a slot after the fired one (%s)", next, due)
	}
	if !next.Equal(due.AddDate(0, 0, 1)) {
		t.Fatalf("next = %v, want %s", next, due.AddDate(0, 0, 1))
	}
	if !TaskSpecMatchesDue(task, due.UTC()) {
		t.Fatalf("valid local slot rejected: due=%s", due)
	}
}

func TestTaskSpecMatchesDue(t *testing.T) {
	task := &ScheduledTask{Hour: 8, Minute: 30, DayOfWeek: -1, DayOfMonth: -1}
	due := time.Date(2026, 11, 30, 8, 30, 0, 0, time.Local)
	if !TaskSpecMatchesDue(task, due) {
		t.Fatal("valid slot rejected")
	}
	if TaskSpecMatchesDue(task, due.Add(time.Minute)) {
		t.Fatal("off-grid time accepted")
	}
	if TaskSpecMatchesDue(task, due.Add(24*time.Hour).Add(-time.Minute)) {
		t.Fatal("wrong minute accepted")
	}
	// Interval grid.
	last := time.Date(2026, 11, 29, 8, 0, 0, 0, time.Local)
	interval := &ScheduledTask{Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1, IntervalMinutes: 30, LastRunAt: &last}
	if !TaskSpecMatchesDue(interval, last.Add(90*time.Minute)) {
		t.Fatal("valid interval slot rejected")
	}
	if TaskSpecMatchesDue(interval, last.Add(95*time.Minute)) {
		t.Fatal("off-grid interval slot accepted")
	}
}

func TestRecordFiredAdvancesTheReadModelOnce(t *testing.T) {
	mgr, err := NewManager(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	id, err := mgr.Add(ScheduledTask{Name: "n", Action: "a", Hour: 8, Minute: 0, DayOfWeek: -1, DayOfMonth: -1})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Date(2026, 11, 30, 8, 0, 0, 0, time.Local)
	if err := mgr.RecordFired(id, due); err != nil {
		t.Fatal(err)
	}
	got := mgr.Get(id)
	if got == nil || got.RunCount != 1 || got.LastRunAt == nil || !got.LastRunAt.Equal(due) {
		t.Fatalf("after first fire: %+v", got)
	}
	if got.NextRunAt == nil || !got.NextRunAt.After(due) {
		t.Fatalf("next run not advanced: %+v", got)
	}
	// A reclaimed wakeup retrying the same occurrence must not double count.
	if err := mgr.RecordFired(id, due); err != nil {
		t.Fatal(err)
	}
	got = mgr.Get(id)
	if got.RunCount != 1 {
		t.Fatalf("retry double counted: %+v", got)
	}
	// A later occurrence does count.
	next := *got.NextRunAt
	if err := mgr.RecordFired(id, next); err != nil {
		t.Fatal(err)
	}
	if got = mgr.Get(id); got.RunCount != 2 {
		t.Fatalf("second occurrence not counted: %+v", got)
	}
	if err := mgr.RecordFired("missing", due); err == nil {
		t.Fatal("unknown id accepted")
	}
}
