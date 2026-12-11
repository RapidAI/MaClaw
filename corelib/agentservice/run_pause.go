package agentservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
)

// Pausing holds a running run at its next step boundary: the step under way
// (a model call or a tool) finishes, then the loop waits before starting the
// next one. Resume releases the same run with its conversation intact; it is
// not a new run. A bounded pause that is never resumed ends by policy instead
// of holding a desktop and a session forever: after the timeout the run is
// cancelled with a clear reason. Explicit commitment user_pause is the
// exception described below.
//
// The execution gate itself is in-process: a run lives only as long as this
// process holds it. An explicit commitment user_pause is nevertheless durable
// control-plane state. It uses an indefinite in-process hold while the process
// lives; after a restart the commitment projection keeps the run paused until
// the user explicitly resumes its recovery continuation.

// DefaultRunPauseTimeout is how long a pause may last before the run is
// cancelled. MACLAW_RUN_PAUSE_TIMEOUT_SEC overrides it.
const DefaultRunPauseTimeout = 30 * time.Minute

// MaxRunPauseTimeout caps any caller-chosen timeout.
const MaxRunPauseTimeout = 6 * time.Hour

// RunPauseState is what pause, resume and status calls report.
type RunPauseState struct {
	RunID string `json:"run_id"`
	// Paused is true from the pause request until resume, cancel or timeout.
	Paused bool `json:"paused"`
	// Held is true once the loop actually reached a step boundary and is
	// waiting; a paused run that is still finishing its current step is not
	// held yet.
	Held       bool       `json:"held"`
	PausedAt   *time.Time `json:"paused_at,omitempty"`
	HeldAt     *time.Time `json:"held_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	TimeoutSec int64      `json:"timeout_sec,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Outcome    string     `json:"outcome,omitempty"` // resumed, cancelled, timed_out
	OnTimeout  string     `json:"on_timeout,omitempty"`
}

type runPauseGate struct {
	principal  Principal
	instanceID string
	reason     string
	onTimeout  string
	pausedAt   time.Time
	heldAt     time.Time
	expires    time.Time
	timeout    time.Duration
	wake       chan struct{}
	woken      bool
	reminded   bool
}

type runPauses struct {
	mu    sync.Mutex
	gates map[string]*runPauseGate
	// last keeps the final outcome of recently ended pauses, bounded.
	last  map[string]string
	order []string
}

func runPauseTimeoutFromEnv() time.Duration {
	if v := strings.TrimSpace(os.Getenv("MACLAW_RUN_PAUSE_TIMEOUT_SEC")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			d := time.Duration(n) * time.Second
			if d > MaxRunPauseTimeout {
				d = MaxRunPauseTimeout
			}
			return d
		}
	}
	return DefaultRunPauseTimeout
}

// pausePolicy is the mechanism for a pause. A person pausing, or holding
// the screen, is never cancelled by the clock. A takeover waits for the
// person (awaiting_user) and a long idle is only a reminder.
func pausePolicy(reason string) (onTimeout string, awaitingUser bool) {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "", "pause":
		return "hold", false
	case "takeover":
		return "remind", true
	default:
		return "cancel", false
	}
}

func (g *runPauseGate) state(runID string) RunPauseState {
	st := RunPauseState{RunID: runID, Paused: true, Reason: g.reason, TimeoutSec: int64(g.timeout / time.Second), OnTimeout: "cancel"}
	if g.expires.IsZero() {
		st.TimeoutSec = 0
		st.OnTimeout = "hold"
	}
	p := g.pausedAt
	st.PausedAt = &p
	if !g.expires.IsZero() {
		e := g.expires
		st.ExpiresAt = &e
	}
	if !g.heldAt.IsZero() {
		h := g.heldAt
		st.Held, st.HeldAt = true, &h
	}
	return st
}

func (r *runPauses) finish(runID, outcome string) {
	if r.last == nil {
		r.last = map[string]string{}
	}
	if _, ok := r.last[runID]; !ok {
		r.order = append(r.order, runID)
	}
	r.last[runID] = outcome
	for len(r.order) > 256 {
		delete(r.last, r.order[0])
		r.order = r.order[1:]
	}
}

// release wakes a held run without resuming it; used by cancel. It reports
// whether a pause was open.
func (r *runPauses) release(runID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.gates[runID]
	if !ok {
		return false
	}
	delete(r.gates, runID)
	if !g.woken {
		g.woken = true
		close(g.wake)
	}
	r.finish(runID, "cancelled")
	return true
}

// PauseRun asks a running run to hold at its next step boundary. timeout <= 0
// uses the configured default, except that a negative timeout means an
// explicit indefinite user pause. Pausing an already
// paused run returns its current state unchanged.
func (s *Service) PauseRun(ctx context.Context, p Principal, instanceID, runID, reason string, timeout time.Duration) (*RunPauseState, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	run, err := s.pausableRun(p, instanceID, runID)
	if err != nil {
		return nil, err
	}
	indefiniteUserPause := timeout < 0
	if timeout <= 0 && !indefiniteUserPause {
		timeout = runPauseTimeoutFromEnv()
	}
	if timeout > MaxRunPauseTimeout {
		timeout = MaxRunPauseTimeout
	}
	now := s.now()
	onTimeout, awaiting := pausePolicy(reason)
	if onTimeout == "hold" {
		timeout = 0
	}
	s.pauses.mu.Lock()
	if s.pauses.gates == nil {
		s.pauses.gates = map[string]*runPauseGate{}
	}
	g, ok := s.pauses.gates[run.ID]
	if !ok {
		expires := now.Add(timeout)
		if indefiniteUserPause {
			expires = time.Time{}
			timeout = 0
		}
		g = &runPauseGate{principal: p, instanceID: instanceID, reason: strings.TrimSpace(reason), pausedAt: now, expires: expires, timeout: timeout, wake: make(chan struct{})}
		s.pauses.gates[run.ID] = g
	} else if indefiniteUserPause && !g.expires.IsZero() {
		// An explicit commitment pause upgrades a bounded convenience pause
		// (for example a login wait) into the user's durable hold. The same
		// gate and step boundary are preserved; only the timeout policy changes.
		g.expires = time.Time{}
		g.timeout = 0
		if strings.TrimSpace(reason) != "" {
			g.reason = strings.TrimSpace(reason)
		}
	}
	st := g.state(run.ID)
	s.pauses.mu.Unlock()
	if !ok && awaiting {
		s.markRunAwaitingUser(run, strings.TrimSpace(reason))
	}
	if !ok {
		s.persistPauses()
	}
	if !ok {
		s.setCommitmentPauseProjection(run.ID, true, reason)
		_ = s.recordAudit(auditRecord{TenantID: p.TenantID, UserID: p.UserID, Action: "run.pause_requested", ResourceType: "run", ResourceID: run.ID, ActorType: "user", ActorTenantID: p.TenantID, ActorUserID: p.UserID, Metadata: map[string]string{"instance_id": instanceID, "session_id": run.SessionID, "timeout_sec": strconv.FormatInt(st.TimeoutSec, 10)}})
		s.emitRunEvent(*run, "run.pause_requested", map[string]any{"timeout_sec": st.TimeoutSec})
		botlog.Write(run.ID, "srv.run_pause", nil, "run", run.ID, "timeout_sec", strconv.FormatInt(st.TimeoutSec, 10))
	}
	return &st, nil
}

// ResumeRun releases a paused run so the same run continues.
func (s *Service) ResumeRun(ctx context.Context, p Principal, instanceID, runID string) (*RunPauseState, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	if _, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID); err != nil {
		return nil, err
	}
	run, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, strings.TrimSpace(runID))
	if err != nil {
		return nil, ErrRunNotFound
	}
	// A restart restores the pause record and not the loop that was waiting
	// on it. Prepare the same run's executor before dropping the pause, so a
	// failure here leaves the run paused instead of reporting resumed.
	_, live := s.peekRunCancel(run.ID)
	var driven *drivenRun
	s.pauses.mu.Lock()
	_, paused := s.pauses.gates[run.ID]
	s.pauses.mu.Unlock()
	if paused && !live {
		driven, err = s.prepareDrivenRun(ctx, p, instanceID, run)
		if err != nil {
			return nil, err
		}
	}
	s.pauses.mu.Lock()
	g, ok := s.pauses.gates[run.ID]
	if ok {
		delete(s.pauses.gates, run.ID)
		if !g.woken {
			g.woken = true
			close(g.wake)
		}
		s.pauses.finish(run.ID, "resumed")
	}
	s.pauses.mu.Unlock()
	if ok {
		s.clearRunAwaitingUser(run)
		s.persistPauses()
	}
	if driven != nil {
		s.launchDrivenRun(ctx, driven)
	}
	st := RunPauseState{RunID: run.ID, Outcome: "resumed"}
	if !ok {
		if run.Status != RunStatusRunning {
			return nil, ErrRunNotRunning
		}
		// Resuming a run that is not paused is a no-op, not an error: the
		// caller's intent (the run keeps going) already holds.
		st.Outcome = "not_paused"
		return &st, nil
	}
	s.setCommitmentPauseProjection(run.ID, false, "")
	_ = s.recordAudit(auditRecord{TenantID: p.TenantID, UserID: p.UserID, Action: "run.resumed", ResourceType: "run", ResourceID: run.ID, ActorType: "user", ActorTenantID: p.TenantID, ActorUserID: p.UserID, Metadata: map[string]string{"instance_id": instanceID, "session_id": run.SessionID}})
	s.emitRunEvent(run, "run.resumed", map[string]any{})
	botlog.Write(run.ID, "srv.run_resume", nil, "run", run.ID)
	return &st, nil
}

// RunPause reports a run's pause state.
func (s *Service) RunPause(ctx context.Context, p Principal, instanceID, runID string) (*RunPauseState, error) {
	if _, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID); err != nil {
		return nil, err
	}
	run, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, strings.TrimSpace(runID))
	if err != nil {
		return nil, ErrRunNotFound
	}
	s.pauses.mu.Lock()
	defer s.pauses.mu.Unlock()
	if g, ok := s.pauses.gates[run.ID]; ok {
		st := g.state(run.ID)
		return &st, nil
	}
	return &RunPauseState{RunID: run.ID, Outcome: s.pauses.last[run.ID]}, nil
}

func (s *Service) pausableRun(p Principal, instanceID, runID string) (*Run, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, ErrRunNotFound
	}
	if _, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID); err != nil {
		return nil, err
	}
	run, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID)
	if err != nil {
		return nil, ErrRunNotFound
	}
	if run.Status != RunStatusRunning {
		return nil, ErrRunNotRunning
	}
	// Only a run this process executes can be held at a boundary.
	if _, ok := s.peekRunCancel(run.ID); !ok {
		return nil, ErrRunNotRunning
	}
	return &run, nil
}

// holdAtStepBoundary is called by the loop before each step. It returns at
// once unless the run is paused; then it waits for resume, cancel, or the
// pause timeout, which cancels the run.
func (s *Service) holdAtStepBoundary(runID string) {
	if s == nil {
		return
	}
	s.pauses.mu.Lock()
	g, ok := s.pauses.gates[runID]
	if !ok {
		s.pauses.mu.Unlock()
		return
	}
	if g.heldAt.IsZero() {
		g.heldAt = s.now()
	}
	wake, wait := g.wake, time.Until(g.expires)
	indefinite := g.expires.IsZero()
	s.pauses.mu.Unlock()
	botlog.Write(runID, "srv.run_held", nil, "run", runID)
	var timeout <-chan time.Time
	var t *time.Timer
	if !indefinite {
		if wait < 0 {
			wait = 0
		}
		t = time.NewTimer(wait)
		timeout = t.C
		defer t.Stop()
	}
	select {
	case <-wake:
		return
	case <-timeout:
	}
	for {
		s.pauses.mu.Lock()
		cur, still := s.pauses.gates[runID]
		if !still || cur != g {
			s.pauses.mu.Unlock()
			return
		}
		wait := time.Until(g.expires)
		s.pauses.mu.Unlock()
		if wait < 0 {
			wait = 0
		}
		t := time.NewTimer(wait)
		select {
		case <-wake:
			t.Stop()
			return
		case <-t.C:
		}
		// Takeover: the person holds the screen. A quiet interval is a
		// reminder, never a cancel, and the same run stays waiting.
		if policy == "remind" {
			s.pauses.mu.Lock()
			if cur, ok := s.pauses.gates[runID]; ok && cur == g {
				g.expires = s.now().Add(g.timeout)
				if !g.reminded {
					g.reminded = true
					s.pauses.mu.Unlock()
					s.emitRunEvent(Run{ID: runID, TenantID: g.principal.TenantID, UserID: g.principal.UserID, InstanceID: g.instanceID}, "run.pause_attention", map[string]any{"reason": g.reason})
					continue
				}
			}
			s.pauses.mu.Unlock()
			continue
		}
		// Timed out: end the pause and cancel the run under the pauser's own
		// principal, so it is recorded exactly like a person pressing stop.
		s.pauses.mu.Lock()
		cur, still = s.pauses.gates[runID]
		if still && cur == g {
			delete(s.pauses.gates, runID)
			g.woken = true
			close(g.wake)
			s.pauses.finish(runID, "timed_out")
		}
		s.pauses.mu.Unlock()
		if !still || cur != g {
			return
		}
		botlog.Write(runID, "srv.run_pause_timeout", nil, "run", runID)
		s.persistPauses()
		_, _ = s.CancelRun(context.Background(), g.principal, g.instanceID, runID)
		s.pauses.mu.Lock()
		s.pauses.finish(runID, "timed_out")
		s.pauses.mu.Unlock()
		return
	}
	botlog.Write(runID, "srv.run_pause_timeout", nil, "run", runID)
	_, _ = s.CancelRunWithReason(context.Background(), g.principal, g.instanceID, runID, "暂停超时：这轮任务暂停后没有恢复，已结束")
	s.pauses.mu.Lock()
	g, ok := s.pauses.gates[run.ID]
	if ok && g.onTimeout == "remind" {
		g.expires = s.now().Add(g.timeout)
		g.reminded = false
	}
	var st RunPauseState
	if ok {
		st = g.state(run.ID)
	}
	s.pauses.mu.Unlock()
	if !ok {
		return nil, ErrRunNotRunning
	}
	s.persistPauses()
	return &st, nil
}

func (s *Service) markRunAwaitingUser(run *Run, reason string) {
	if s == nil || run == nil {
		return
	}
	run.WaitingForUser = true
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	run.Metadata["pause_reason"] = reason
	run.Metadata[TaskOutcomeKey] = TaskOutcomeAwaitingUser
	_ = s.store.SaveRun(*run)
}

func (s *Service) clearRunAwaitingUser(run Run) {
	if s == nil || s.store == nil {
		return
	}
	if run.Metadata != nil {
		delete(run.Metadata, "pause_reason")
		if run.Metadata[TaskOutcomeKey] == TaskOutcomeAwaitingUser {
			delete(run.Metadata, TaskOutcomeKey)
		}
	}
	run.WaitingForUser = false
	_ = s.store.SaveRun(run)
}

type storedRunPause struct {
	TenantID   string    `json:"tenant_id"`
	UserID     string    `json:"user_id"`
	InstanceID string    `json:"instance_id"`
	RunID      string    `json:"run_id"`
	Reason     string    `json:"reason"`
	OnTimeout  string    `json:"on_timeout"`
	PausedAt   time.Time `json:"paused_at"`
	TimeoutSec int64     `json:"timeout_sec"`
}

func (s *Service) pauseFile() string {
	if s == nil || strings.TrimSpace(s.dataRoot) == "" {
		return ""
	}
	return filepath.Join(s.dataRoot, "run-pauses.json")
}

func (s *Service) persistPauses() {
	path := s.pauseFile()
	if path == "" {
		return
	}
	s.pauses.mu.Lock()
	rows := make([]storedRunPause, 0, len(s.pauses.gates))
	for id, g := range s.pauses.gates {
		rows = append(rows, storedRunPause{
			TenantID: g.principal.TenantID, UserID: g.principal.UserID, InstanceID: g.instanceID,
			RunID: id, Reason: g.reason, OnTimeout: g.onTimeout, PausedAt: g.pausedAt,
			TimeoutSec: int64(g.timeout / time.Second),
		})
	}
	s.pauses.mu.Unlock()
	raw, err := json.Marshal(rows)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, raw, 0o600)
}

func (s *Service) storedPauses() []storedRunPause {
	path := s.pauseFile()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var rows []storedRunPause
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	return rows
}

func (s *Service) restoreStoredPauses() {
	for _, row := range s.storedPauses() {
		if row.RunID == "" {
			continue
		}
		timeout := time.Duration(row.TimeoutSec) * time.Second
		on := row.OnTimeout
		if on == "" {
			on, _ = pausePolicy(row.Reason)
		}
		g := &runPauseGate{
			principal: Principal{TenantID: row.TenantID, UserID: row.UserID}, instanceID: row.InstanceID,
			reason: row.Reason, onTimeout: on, pausedAt: row.PausedAt, timeout: timeout,
			expires: time.Now().Add(timeout), wake: make(chan struct{}),
		}
		s.pauses.mu.Lock()
		if s.pauses.gates == nil {
			s.pauses.gates = map[string]*runPauseGate{}
		}
		s.pauses.gates[row.RunID] = g
		s.pauses.mu.Unlock()
	}
}

// setCommitmentPauseProjection is best-effort because pause/resume already has
// a durable run control path in memory. When the commitment store exists, the
// user-visible responsibility must still show the same pause across restart.
func (s *Service) setCommitmentPauseProjection(runID string, paused bool, reason string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	lease, err := db.ActiveLeaseForRun(context.Background(), runID)
	if err != nil {
		return
	}
	if err := db.SetCommitmentUserPause(context.Background(), lease.LeaseID, lease.ExecutionEpoch, paused, reason); err != nil && err != ErrStaleCommitmentEpoch {
		botlog.Write(runID, "commitment.pause_projection_failed", nil, "error", err.Error())
	}
}
