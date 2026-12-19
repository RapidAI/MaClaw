package bgsched

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerRunsTasksAndIsolatesPanics(t *testing.T) {
	s := New("test")
	var healthy atomic.Int64
	if err := s.Add(Task{Name: "healthy", Interval: 15 * time.Millisecond, RunOnStart: true, Run: func(context.Context) { healthy.Add(1) }}); err != nil {
		t.Fatalf("add healthy: %v", err)
	}
	var panics atomic.Int64
	if err := s.Add(Task{Name: "panics", Interval: 15 * time.Millisecond, RunOnStart: true, Run: func(context.Context) { panics.Add(1); panic("boom") }}); err != nil {
		t.Fatalf("add panics: %v", err)
	}
	var skipped atomic.Int64
	if err := s.Add(Task{Name: "skipped", Interval: 15 * time.Millisecond, RunOnStart: true, Skip: func(context.Context) bool { return true }, Run: func(context.Context) { skipped.Add(1) }}); err != nil {
		t.Fatalf("add skipped: %v", err)
	}
	var skipPanicRuns atomic.Int64
	if err := s.Add(Task{Name: "skip-panics", Interval: 15 * time.Millisecond, RunOnStart: true, Skip: func(context.Context) bool { panic("skip boom") }, Run: func(context.Context) { skipPanicRuns.Add(1) }}); err != nil {
		t.Fatalf("add skip-panics: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for healthy.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop on context cancel")
	}
	if healthy.Load() < 3 {
		t.Fatalf("healthy runs=%d, want >=3", healthy.Load())
	}
	if panics.Load() == 0 {
		t.Fatal("panicking task never ran")
	}
	if skipped.Load() != 0 {
		t.Fatalf("skipped task ran %d times", skipped.Load())
	}
	stats := s.Stats()
	if stats["healthy"].Runs < 3 || stats["healthy"].Failures != 0 {
		t.Fatalf("healthy stats = %+v", stats["healthy"])
	}
	if stats["panics"].Failures == 0 {
		t.Fatalf("panics stats = %+v", stats["panics"])
	}
	if stats["skipped"].Skipped == 0 || stats["skipped"].Runs != 0 {
		t.Fatalf("skipped stats = %+v", stats["skipped"])
	}
	if skipPanicRuns.Load() == 0 || stats["skip-panics"].Failures == 0 {
		t.Fatalf("skip-panics runs=%d stats=%+v, want probe panic isolated and task still run", skipPanicRuns.Load(), stats["skip-panics"])
	}
}

func TestSchedulerAddValidation(t *testing.T) {
	s := New("validate")
	if err := s.Add(Task{Interval: time.Second, Run: func(context.Context) {}}); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("empty name err=%v", err)
	}
	if err := s.Add(Task{Name: "x", Interval: 0, Run: func(context.Context) {}}); !errors.Is(err, ErrInvalidInterval) {
		t.Fatalf("zero interval err=%v", err)
	}
	if err := s.Add(Task{Name: "x", Interval: time.Second}); !errors.Is(err, ErrNilRun) {
		t.Fatalf("nil run err=%v", err)
	}
	if err := s.Add(Task{Name: "x", Interval: time.Second, Run: func(context.Context) {}}); err != nil {
		t.Fatalf("add x: %v", err)
	}
	if err := s.Add(Task{Name: "x", Interval: time.Second, Run: func(context.Context) {}}); !errors.Is(err, ErrDuplicateTask) {
		t.Fatalf("duplicate err=%v", err)
	}
}

func TestWindowContainsAndNextOpen(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	w := NewWindow(3*time.Hour, 5*time.Hour)
	inside := time.Date(2026, 1, 2, 4, 0, 0, 0, loc)
	if !w.Contains(inside) {
		t.Fatal("04:00 should be inside 03:00-05:00")
	}
	before := time.Date(2026, 1, 2, 2, 0, 0, 0, loc)
	if w.Contains(before) {
		t.Fatal("02:00 should be outside 03:00-05:00")
	}
	open := w.NextOpen(before)
	want := time.Date(2026, 1, 2, 3, 0, 0, 0, loc)
	if !open.Equal(want) {
		t.Fatalf("NextOpen=%v want %v", open, want)
	}
	after := time.Date(2026, 1, 2, 6, 0, 0, 0, loc)
	openNext := w.NextOpen(after)
	wantNext := time.Date(2026, 1, 3, 3, 0, 0, 0, loc)
	if !openNext.Equal(wantNext) {
		t.Fatalf("NextOpen after close=%v want %v", openNext, wantNext)
	}
	overnight := NewWindow(22*time.Hour, 2*time.Hour)
	if !overnight.Contains(time.Date(2026, 1, 2, 23, 0, 0, 0, loc)) || !overnight.Contains(time.Date(2026, 1, 2, 1, 0, 0, 0, loc)) {
		t.Fatal("overnight window should include 23:00 and 01:00")
	}
	if overnight.Contains(time.Date(2026, 1, 2, 12, 0, 0, 0, loc)) {
		t.Fatal("overnight window should exclude noon")
	}
	if got := overnight.NextOpen(time.Date(2026, 1, 2, 12, 0, 0, 0, loc)); !got.Equal(time.Date(2026, 1, 2, 22, 0, 0, 0, loc)) {
		t.Fatalf("overnight NextOpen=%v", got)
	}
	if !(*Window)(nil).Contains(time.Now()) {
		t.Fatal("nil window should always be open")
	}
}

func TestTaskJitterDeterministicAndBounded(t *testing.T) {
	a := taskJitter("expired-cleanup", time.Minute)
	b := taskJitter("expired-cleanup", time.Minute)
	if a != b {
		t.Fatalf("jitter not deterministic: %d vs %d", a, b)
	}
	if a < 0 || a >= time.Minute {
		t.Fatalf("jitter out of range: %v", a)
	}
	if got := taskJitter("x", 0); got != 0 {
		t.Fatalf("zero jitter got %v", got)
	}
}
