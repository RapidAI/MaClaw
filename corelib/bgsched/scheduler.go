// Package bgsched provides one background scheduler for periodic maintenance
// loops: a single goroutine/timer drives every registered task, tasks are
// staggered from process start, optional low-frequency windows keep heavy
// work off peak hours, and a Skip probe lets a task short-circuit before
// touching the database when a COUNT/watermark says there is nothing to do.
package bgsched

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"runtime/debug"
	"sync"
	"time"
)

var (
	ErrEmptyName       = errors.New("bgsched: task name is required")
	ErrInvalidInterval = errors.New("bgsched: task interval must be positive")
	ErrNilRun          = errors.New("bgsched: task run function is required")
	ErrDuplicateTask   = errors.New("bgsched: duplicate task name")
)

// Window restricts a task to a local time-of-day range. Start and End are
// offsets from local midnight (for example 3h..5h for 03:00-05:00). Start > End
// describes an overnight window (22h..2h). A nil window or Start == End means
// no restriction.
type Window struct {
	Start time.Duration
	End   time.Duration
}

// NewWindow returns a local time-of-day window; start and end are clamped to
// [0, 24h].
func NewWindow(start, end time.Duration) *Window {
	if start < 0 {
		start = 0
	}
	if end < 0 {
		end = 0
	}
	const day = 24 * time.Hour
	if start > day {
		start = day
	}
	if end > day {
		end = day
	}
	return &Window{Start: start, End: end}
}

// Contains reports whether now falls inside the window in now's location.
func (w *Window) Contains(now time.Time) bool {
	if w == nil || w.Start == w.End {
		return true
	}
	offset := now.Sub(midnight(now))
	if w.Start < w.End {
		return offset >= w.Start && offset < w.End
	}
	return offset >= w.Start || offset < w.End
}

// NextOpen returns now when the window is open, otherwise the next moment it
// opens.
func (w *Window) NextOpen(now time.Time) time.Time {
	if w == nil || w.Contains(now) {
		return now
	}
	base := midnight(now)
	offset := now.Sub(base)
	if w.Start < w.End {
		// Before today's opening (the only closed range for this shape).
		if offset < w.Start {
			return base.Add(w.Start)
		}
		return base.AddDate(0, 0, 1).Add(w.Start)
	}
	// Overnight window: closed between End and Start.
	if offset < w.Start {
		return base.Add(w.Start)
	}
	return base.AddDate(0, 0, 1).Add(w.Start)
}

func midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// Task describes one periodic job.
type Task struct {
	Name string
	// Interval is the delay between the end of one run and the next.
	Interval time.Duration
	// InitialDelay shifts the first run off the process-start instant. It is
	// also how operators stagger tasks that share an interval.
	InitialDelay time.Duration
	// RunOnStart makes the first run happen at InitialDelay instead of after
	// one full interval.
	RunOnStart bool
	// Jitter adds a deterministic per-name delay derived from the task name
	// so multiple replicas do not hammer SQLite at the same instant.
	Jitter time.Duration
	// Window optionally restricts runs to a local time-of-day range.
	Window *Window
	// Skip is an optional cheap emptiness/watermark probe. Returning true
	// skips Run for this tick (for example a COUNT suggests no work).
	Skip func(context.Context) bool
	Run  func(context.Context)
}

// TaskStats is the observable outcome for one registered task.
type TaskStats struct {
	Runs         uint64
	Skipped      uint64
	Failures     uint64
	LastRun      time.Time
	LastDuration time.Duration
}

type entry struct {
	task Task
	next time.Time
}

// Scheduler owns a set of periodic tasks driven by one goroutine and one
// timer. It is safe to call Add before Run and Stats at any time.
type Scheduler struct {
	name string

	mu      sync.Mutex
	tasks   []*entry
	stats   map[string]*TaskStats
	running bool

	// now is overridable in tests.
	now func() time.Time
}

// New creates an empty scheduler with the given name used in log lines.
func New(name string) *Scheduler {
	if name == "" {
		name = "background"
	}
	return &Scheduler{name: name, stats: make(map[string]*TaskStats), now: time.Now}
}

// Add registers a task. Names are unique within a scheduler.
func (s *Scheduler) Add(task Task) error {
	if s == nil {
		return errors.New("bgsched: nil scheduler")
	}
	task.Name = normalizeTaskName(task.Name)
	if task.Name == "" {
		return ErrEmptyName
	}
	if task.Interval <= 0 {
		return fmt.Errorf("%w: %s", ErrInvalidInterval, task.Name)
	}
	if task.Run == nil {
		return fmt.Errorf("%w: %s", ErrNilRun, task.Name)
	}
	if task.InitialDelay < 0 {
		task.InitialDelay = 0
	}
	if task.Jitter < 0 {
		task.Jitter = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.tasks {
		if existing.task.Name == task.Name {
			return fmt.Errorf("%w: %s", ErrDuplicateTask, task.Name)
		}
	}
	s.tasks = append(s.tasks, &entry{task: task})
	s.stats[task.Name] = &TaskStats{}
	return nil
}

func normalizeTaskName(name string) string {
	for len(name) > 0 && (name[0] == ' ' || name[0] == '\t' || name[0] == '\n' || name[0] == '\r') {
		name = name[1:]
	}
	for len(name) > 0 {
		last := name[len(name)-1]
		if last != ' ' && last != '\t' && last != '\n' && last != '\r' {
			break
		}
		name = name[:len(name)-1]
	}
	return name
}

// Run drives the scheduler until ctx is cancelled. It is intended to be
// started in its own goroutine (for example via App.goBackground).
func (s *Scheduler) Run(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	for _, e := range s.tasks {
		base := now.Add(e.task.InitialDelay + taskJitter(e.task.Name, e.task.Jitter))
		if e.task.RunOnStart {
			e.next = base
		} else {
			e.next = base.Add(e.task.Interval)
		}
	}
	tasks := append([]*entry(nil), s.tasks...)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	if len(tasks) == 0 {
		<-ctx.Done()
		return
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		now = nowFn()
		var earliest time.Time
		for _, e := range tasks {
			if earliest.IsZero() || e.next.Before(earliest) {
				earliest = e.next
			}
		}
		wait := earliest.Sub(now)
		if wait < 0 {
			wait = 0
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		now = nowFn()
		for _, e := range tasks {
			if e.next.After(now) {
				continue
			}
			s.runDue(ctx, e, now, nowFn)
		}
	}
}

func (s *Scheduler) runDue(ctx context.Context, e *entry, now time.Time, nowFn func() time.Time) {
	if ctx.Err() != nil {
		return
	}
	if e.task.Window != nil && !e.task.Window.Contains(now) {
		s.recordSkipped(e.task.Name)
		e.next = e.task.Window.NextOpen(now).Add(taskJitter(e.task.Name, e.task.Jitter))
		if !e.next.After(now) {
			e.next = now.Add(e.task.Interval)
		}
		return
	}
	if e.task.Skip != nil {
		skipped, skipPanicked := s.invokeSkip(ctx, e.task)
		if skipPanicked {
			s.recordPanic(e.task.Name)
		}
		if skipped {
			s.recordSkipped(e.task.Name)
			e.next = now.Add(e.task.Interval)
			return
		}
	}
	started := nowFn()
	s.recordRunStart(e.task.Name, started)
	panicked := s.invoke(ctx, e.task)
	finished := nowFn()
	duration := finished.Sub(started)
	s.recordRunEnd(e.task.Name, duration, panicked)
	// Schedule from completion, not from the due instant: a run that takes
	// longer than its interval must not immediately fire again back-to-back.
	e.next = finished.Add(e.task.Interval)
}

func (s *Scheduler) invoke(ctx context.Context, task Task) (panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			log.Printf("[bgsched] task %s/%s panicked: %v\n%s", s.name, task.Name, recovered, debug.Stack())
		}
	}()
	task.Run(ctx)
	return false
}

// invokeSkip isolates a panicking Skip probe so a broken probe cannot kill
// the scheduler goroutine; the caller treats the panic as not-skipped and
// still runs the task.
func (s *Scheduler) invokeSkip(ctx context.Context, task Task) (skipped bool, panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			log.Printf("[bgsched] task %s/%s skip probe panicked: %v\n%s", s.name, task.Name, recovered, debug.Stack())
		}
	}()
	return task.Skip(ctx), false
}

func taskJitter(name string, jitter time.Duration) time.Duration {
	if jitter <= 0 {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return time.Duration(h.Sum64() % uint64(jitter))
}

func (s *Scheduler) recordRunStart(name string, started time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats[name]
	if st == nil {
		st = &TaskStats{}
		s.stats[name] = st
	}
	st.Runs++
	st.LastRun = started
}

func (s *Scheduler) recordPanic(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats[name]
	if st == nil {
		st = &TaskStats{}
		s.stats[name] = st
	}
	st.Failures++
}

func (s *Scheduler) recordRunEnd(name string, duration time.Duration, panicked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats[name]
	if st == nil {
		st = &TaskStats{}
		s.stats[name] = st
	}
	st.LastDuration = duration
	if panicked {
		st.Failures++
	}
}

func (s *Scheduler) recordSkipped(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats[name]
	if st == nil {
		st = &TaskStats{}
		s.stats[name] = st
	}
	st.Skipped++
}

// Stats returns a snapshot of every task's counters.
func (s *Scheduler) Stats() map[string]TaskStats {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]TaskStats, len(s.stats))
	for name, st := range s.stats {
		if st != nil {
			out[name] = *st
		}
	}
	return out
}
