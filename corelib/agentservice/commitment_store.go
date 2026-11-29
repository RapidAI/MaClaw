package agentservice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	CommitmentStatusOpen       = "open"
	CommitmentStatusInProgress = "in_progress"
	CommitmentStatusWaiting    = "waiting"
	CommitmentStatusVerifying  = "verifying"
	CommitmentStatusCompleted  = "completed"
	CommitmentStatusClosed     = "closed"

	CommitmentWaitNone          = "none"
	CommitmentWaitUserInput     = "user_input"
	CommitmentWaitUserPause     = "user_pause"
	CommitmentWaitExternalJob   = "external_job"
	CommitmentWaitTimer         = "timer"
	CommitmentWaitWorkerOffline = "worker_offline"
	CommitmentWaitResource      = "resource"
	CommitmentWaitManualReview  = "manual_review"

	CommitmentHealthHealthy     = "healthy"
	CommitmentHealthDegraded    = "degraded"
	CommitmentHealthLost        = "lost"
	CommitmentHealthUnknown     = "unknown"
	CommitmentHealthReconciling = "reconciling"
)

var (
	ErrCommitmentNotFound     = errors.New("commitment not found")
	ErrCommitmentLeaseHeld    = errors.New("commitment execution lease is held")
	ErrStaleCommitmentEpoch   = errors.New("stale commitment execution epoch")
	ErrCommitmentMessageRetry = errors.New("message already received but not processed")
)

type Commitment struct {
	ID                 string    `json:"id"`
	TenantID           string    `json:"tenant_id"`
	UserID             string    `json:"user_id"`
	BotID              string    `json:"bot_id"`
	SessionID          string    `json:"session_id"`
	Title              string    `json:"title"`
	OriginalRequest    string    `json:"original_request"`
	CurrentSpec        string    `json:"current_spec"`
	SpecVersion        int       `json:"spec_version"`
	AcceptanceCriteria string    `json:"acceptance_criteria_json"`
	Verification       string    `json:"verification_json"`
	UnverifiedReason   string    `json:"unverified_reason"`
	Status             string    `json:"status"`
	WaitReason         string    `json:"wait_reason"`
	ExecutionHealth    string    `json:"execution_health"`
	CloseReason        string    `json:"close_reason"`
	Priority           int       `json:"priority"`
	ProgressSummary    string    `json:"progress_summary"`
	NextAction         string    `json:"next_action"`
	OpenQuestion       string    `json:"open_question"`
	Blocker            string    `json:"blocker"`
	ActiveRunID        string    `json:"active_run_id"`
	ExecutionEpoch     int       `json:"execution_epoch"`
	CheckpointVersion  int       `json:"checkpoint_version"`
	NextWakeAt         time.Time `json:"next_wake_at,omitempty"`
	WakeReason         string    `json:"wake_reason"`
	LastUserMessageID  string    `json:"last_user_message_id"`
	LastProgressAt     time.Time `json:"last_progress_at,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
	CompletedAt        time.Time `json:"completed_at,omitempty"`
	ClosedAt           time.Time `json:"closed_at,omitempty"`
}

type CreateCommitmentInput struct {
	MessageID          string
	TenantID           string
	UserID             string
	BotID              string
	SessionID          string
	Title              string
	Request            string
	Priority           int
	RouteDecision      string
	AcceptanceCriteria string
}

type CommitmentCheckpoint struct {
	CommitmentID      string    `json:"commitment_id"`
	CheckpointVersion int       `json:"checkpoint_version"`
	ExecutionEpoch    int       `json:"execution_epoch"`
	SpecVersion       int       `json:"spec_version"`
	GoalSummary       string    `json:"goal_summary"`
	WhereWeAre        string    `json:"where_we_are"`
	NextSafeAction    string    `json:"next_safe_action"`
	OpenQuestion      string    `json:"open_question"`
	LastCompletedStep int       `json:"last_completed_step"`
	CurrentStep       int       `json:"current_step"`
	ArtifactRefs      string    `json:"artifact_refs_json"`
	ExternalRefs      string    `json:"external_refs_json"`
	MustNotRepeat     string    `json:"must_not_repeat_json"`
	UnknownEffects    string    `json:"unknown_effects_json"`
	RecoveryHint      string    `json:"recovery_hint"`
	CreatedAt         time.Time `json:"created_at"`
}

type Wakeup struct {
	ID           string    `json:"id"`
	CommitmentID string    `json:"commitment_id"`
	FireKey      string    `json:"fire_key"`
	WakeAt       time.Time `json:"wake_at"`
	Reason       string    `json:"reason"`
	Payload      string    `json:"payload_json"`
	Status       string    `json:"status"`
	ClaimedBy    string    `json:"claimed_by"`
	ClaimedAt    time.Time `json:"claimed_at,omitempty"`
	FiredAt      time.Time `json:"fired_at,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type NotificationOutbox struct {
	ID           string    `json:"id"`
	CommitmentID string    `json:"commitment_id"`
	TenantID     string    `json:"tenant_id"`
	UserID       string    `json:"user_id"`
	BotID        string    `json:"bot_id"`
	Kind         string    `json:"kind"`
	Body         string    `json:"body"`
	Payload      string    `json:"payload_json"`
	Status       string    `json:"status"`
	Attempts     int       `json:"attempts"`
	NextRetryAt  time.Time `json:"next_retry_at,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	SentAt       time.Time `json:"sent_at,omitempty"`
}

const commitmentSchema = `
CREATE TABLE IF NOT EXISTS commitments (
  id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, bot_id TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL, original_request TEXT NOT NULL,
  current_spec TEXT NOT NULL, spec_version INTEGER NOT NULL DEFAULT 1,
  acceptance_criteria_json TEXT NOT NULL DEFAULT '[]', verification_json TEXT NOT NULL DEFAULT '{}',
  unverified_reason TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, wait_reason TEXT NOT NULL DEFAULT 'none',
  execution_health TEXT NOT NULL DEFAULT 'healthy', close_reason TEXT NOT NULL DEFAULT '',
  priority INTEGER NOT NULL DEFAULT 0, progress_summary TEXT NOT NULL DEFAULT '',
  next_action TEXT NOT NULL DEFAULT '', open_question TEXT NOT NULL DEFAULT '', blocker TEXT NOT NULL DEFAULT '',
  active_run_id TEXT NOT NULL DEFAULT '', execution_epoch INTEGER NOT NULL DEFAULT 0,
  checkpoint_version INTEGER NOT NULL DEFAULT 0, next_wake_at INTEGER NOT NULL DEFAULT 0,
  wake_reason TEXT NOT NULL DEFAULT '', last_user_message_id TEXT NOT NULL DEFAULT '',
  last_progress_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  completed_at INTEGER NOT NULL DEFAULT 0, closed_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS commitments_open_scope ON commitments(tenant_id,user_id,bot_id,status,updated_at);
CREATE TABLE IF NOT EXISTS message_inbox (
  message_id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, bot_id TEXT NOT NULL,
  content_hash TEXT NOT NULL, route_decision_json TEXT NOT NULL DEFAULT '', commitment_id TEXT NOT NULL DEFAULT '',
  received_at INTEGER NOT NULL, processed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS commitment_events (
  id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, execution_epoch INTEGER NOT NULL DEFAULT 0,
  type TEXT NOT NULL, actor TEXT NOT NULL, payload_json TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS commitment_events_commitment ON commitment_events(commitment_id,created_at);
CREATE TABLE IF NOT EXISTS worker_leases (
  lease_id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, run_id TEXT NOT NULL, execution_epoch INTEGER NOT NULL,
  worker_type TEXT NOT NULL, worker_id TEXT NOT NULL, heartbeat_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
  status TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS worker_leases_commitment ON worker_leases(commitment_id,status,expires_at);
CREATE TABLE IF NOT EXISTS wakeups (
  id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, fire_key TEXT NOT NULL UNIQUE, wake_at INTEGER NOT NULL,
  reason TEXT NOT NULL, payload_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL,
  claimed_by TEXT NOT NULL DEFAULT '', claimed_at INTEGER NOT NULL DEFAULT 0, fired_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS wakeups_due ON wakeups(status,wake_at);
CREATE TABLE IF NOT EXISTS checkpoints (
  commitment_id TEXT NOT NULL, checkpoint_version INTEGER NOT NULL, execution_epoch INTEGER NOT NULL,
  spec_version INTEGER NOT NULL, goal_summary TEXT NOT NULL DEFAULT '', where_we_are TEXT NOT NULL DEFAULT '',
  next_safe_action TEXT NOT NULL DEFAULT '', open_question TEXT NOT NULL DEFAULT '',
  last_completed_step INTEGER NOT NULL DEFAULT 0, current_step INTEGER NOT NULL DEFAULT 0,
  artifact_refs_json TEXT NOT NULL DEFAULT '[]', external_refs_json TEXT NOT NULL DEFAULT '{}',
  must_not_repeat_json TEXT NOT NULL DEFAULT '[]', unknown_effects_json TEXT NOT NULL DEFAULT '[]',
  recovery_hint TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
  PRIMARY KEY(commitment_id,checkpoint_version)
);
CREATE TABLE IF NOT EXISTS notification_outbox (
  id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, bot_id TEXT NOT NULL,
  kind TEXT NOT NULL, body TEXT NOT NULL, payload_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0, next_retry_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, sent_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS notification_outbox_due ON notification_outbox(status,next_retry_at);
`

func (s *SQLiteStore) ensureCommitmentSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, commitmentSchema)
	return err
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}
func timeOrZero(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}
func jsonOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
func quoteJSON(v string) string { b, _ := json.Marshal(v); return string(b) }

const selectCommitmentSQL = `SELECT id,tenant_id,user_id,bot_id,session_id,title,original_request,current_spec,spec_version,acceptance_criteria_json,verification_json,unverified_reason,status,wait_reason,execution_health,close_reason,priority,progress_summary,next_action,open_question,blocker,active_run_id,execution_epoch,checkpoint_version,next_wake_at,wake_reason,last_user_message_id,last_progress_at,created_at,updated_at,completed_at,closed_at FROM commitments`

func scanCommitment(row interface{ Scan(...any) error }) (Commitment, error) {
	var c Commitment
	var wake, progress, created, updated, completed, closed int64
	err := row.Scan(&c.ID, &c.TenantID, &c.UserID, &c.BotID, &c.SessionID, &c.Title, &c.OriginalRequest, &c.CurrentSpec, &c.SpecVersion, &c.AcceptanceCriteria, &c.Verification, &c.UnverifiedReason, &c.Status, &c.WaitReason, &c.ExecutionHealth, &c.CloseReason, &c.Priority, &c.ProgressSummary, &c.NextAction, &c.OpenQuestion, &c.Blocker, &c.ActiveRunID, &c.ExecutionEpoch, &c.CheckpointVersion, &wake, &c.WakeReason, &c.LastUserMessageID, &progress, &created, &updated, &completed, &closed)
	if err != nil {
		return c, err
	}
	c.NextWakeAt, c.LastProgressAt = timeOrZero(wake), timeOrZero(progress)
	c.CreatedAt, c.UpdatedAt, c.CompletedAt, c.ClosedAt = timeOrZero(created), timeOrZero(updated), timeOrZero(completed), timeOrZero(closed)
	return c, nil
}

func insertCommitmentEvent(ctx context.Context, tx *sql.Tx, commitmentID string, epoch int, typ, actor, payload string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO commitment_events(id,commitment_id,execution_epoch,type,actor,payload_json,created_at) VALUES(?,?,?,?,?,?,?)`, NewID("evt"), commitmentID, epoch, typ, actor, jsonOr(payload, "{}"), now.Unix())
	return err
}

// CreateCommitmentIdempotent atomically records the ingress message and creates
// its commitment. A retried message returns the original commitment with created=false.
func (s *SQLiteStore) CreateCommitmentIdempotent(ctx context.Context, in CreateCommitmentInput) (Commitment, bool, error) {
	if strings.TrimSpace(in.MessageID) == "" {
		return Commitment{}, false, fmt.Errorf("message id is required")
	}
	if strings.TrimSpace(in.Request) == "" {
		return Commitment{}, false, fmt.Errorf("request is required")
	}
	now := time.Now().UTC()
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.Request)
		if r := []rune(title); len(r) > 60 {
			title = string(r[:60])
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Commitment{}, false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO message_inbox(message_id,tenant_id,user_id,bot_id,content_hash,route_decision_json,received_at) VALUES(?,?,?,?,?,?,?)`, in.MessageID, in.TenantID, in.UserID, in.BotID, fmt.Sprintf("%x", sha256.Sum256([]byte(in.Request))), in.RouteDecision, now.Unix())
	if err != nil {
		return Commitment{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT commitment_id FROM message_inbox WHERE message_id=?`, in.MessageID).Scan(&id); err != nil {
			return Commitment{}, false, err
		}
		if id == "" {
			return Commitment{}, false, ErrCommitmentMessageRetry
		}
		c, err := scanCommitment(tx.QueryRowContext(ctx, selectCommitmentSQL+` WHERE id=?`, id))
		if err != nil {
			return Commitment{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return Commitment{}, false, err
		}
		return c, false, nil
	}
	c := Commitment{ID: NewID("commitment"), TenantID: in.TenantID, UserID: in.UserID, BotID: in.BotID, SessionID: in.SessionID, Title: title, OriginalRequest: in.Request, CurrentSpec: in.Request, SpecVersion: 1, AcceptanceCriteria: jsonOr(in.AcceptanceCriteria, "[]"), Verification: "{}", Status: CommitmentStatusOpen, WaitReason: CommitmentWaitNone, ExecutionHealth: CommitmentHealthHealthy, Priority: in.Priority, NextAction: "awaiting execution", LastUserMessageID: in.MessageID, CreatedAt: now, UpdatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO commitments(id,tenant_id,user_id,bot_id,session_id,title,original_request,current_spec,spec_version,acceptance_criteria_json,verification_json,unverified_reason,status,wait_reason,execution_health,close_reason,priority,progress_summary,next_action,open_question,blocker,active_run_id,execution_epoch,checkpoint_version,next_wake_at,wake_reason,last_user_message_id,last_progress_at,created_at,updated_at,completed_at,closed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, c.TenantID, c.UserID, c.BotID, c.SessionID, c.Title, c.OriginalRequest, c.CurrentSpec, c.SpecVersion, c.AcceptanceCriteria, c.Verification, c.UnverifiedReason, c.Status, c.WaitReason, c.ExecutionHealth, c.CloseReason, c.Priority, c.ProgressSummary, c.NextAction, c.OpenQuestion, c.Blocker, c.ActiveRunID, c.ExecutionEpoch, c.CheckpointVersion, 0, c.WakeReason, c.LastUserMessageID, 0, now.Unix(), now.Unix(), 0, 0)
	if err != nil {
		return Commitment{}, false, err
	}
	if err := insertCommitmentEvent(ctx, tx, c.ID, 0, "created", "router", `{"message_id":`+quoteJSON(in.MessageID)+`}`, now); err != nil {
		return Commitment{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_inbox SET commitment_id=?, processed_at=? WHERE message_id=?`, c.ID, now.Unix(), in.MessageID); err != nil {
		return Commitment{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Commitment{}, false, err
	}
	return c, true, nil
}

func (s *SQLiteStore) GetCommitment(ctx context.Context, id string) (Commitment, error) {
	return scanCommitment(s.db.QueryRowContext(ctx, selectCommitmentSQL+` WHERE id=?`, id))
}

func (s *SQLiteStore) ListOpenCommitments(ctx context.Context, tenantID, userID, botID string) ([]Commitment, error) {
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE tenant_id=? AND user_id=? AND bot_id=? AND status IN ('open','in_progress','waiting','verifying') ORDER BY priority DESC,updated_at ASC`, tenantID, userID, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Commitment{}
	for rows.Next() {
		c, err := scanCommitment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// BeginExecution atomically increments the execution epoch and creates the only
// active lease. An unexpired lease owned by another worker refuses the takeover.
func (s *SQLiteStore) BeginExecution(ctx context.Context, commitmentID, runID, workerType, workerID string, ttl time.Duration) (int, error) {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var epoch int
	if err := tx.QueryRowContext(ctx, `SELECT execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&epoch); errors.Is(err, sql.ErrNoRows) {
		return 0, ErrCommitmentNotFound
	} else if err != nil {
		return 0, err
	}
	var other string
	err = tx.QueryRowContext(ctx, `SELECT worker_id FROM worker_leases WHERE commitment_id=? AND status='active' AND expires_at>? AND worker_id<>? LIMIT 1`, commitmentID, now.Unix(), workerID).Scan(&other)
	if err == nil {
		return 0, ErrCommitmentLeaseHeld
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='taken_over' WHERE commitment_id=? AND status='active'`, commitmentID); err != nil {
		return 0, err
	}
	epoch++
	if _, err := tx.ExecContext(ctx, `INSERT INTO worker_leases(lease_id,commitment_id,run_id,execution_epoch,worker_type,worker_id,heartbeat_at,expires_at,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, NewID("lease"), commitmentID, runID, epoch, workerType, workerID, now.Unix(), now.Add(ttl).Unix(), "active", now.Unix()); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET execution_epoch=?,active_run_id=?,status=?,wait_reason=?,execution_health=?,updated_at=? WHERE id=? AND execution_epoch=?`, epoch, runID, CommitmentStatusInProgress, CommitmentWaitNone, CommitmentHealthHealthy, now.Unix(), commitmentID, epoch-1)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, ErrStaleCommitmentEpoch
	}
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "run_started", workerType, `{"run_id":`+quoteJSON(runID)+`,"worker_id":`+quoteJSON(workerID)+`}`, now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return epoch, nil
}

func (s *SQLiteStore) ScheduleWakeup(ctx context.Context, commitmentID, fireKey, reason, payload string, wakeAt time.Time) (Wakeup, error) {
	now := time.Now().UTC()
	w := Wakeup{ID: NewID("wake"), CommitmentID: commitmentID, FireKey: fireKey, WakeAt: wakeAt.UTC(), Reason: reason, Payload: jsonOr(payload, "{}"), Status: "pending", CreatedAt: now}
	_, err := s.db.ExecContext(ctx, `INSERT INTO wakeups(id,commitment_id,fire_key,wake_at,reason,payload_json,status,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(fire_key) DO UPDATE SET wake_at=excluded.wake_at,reason=excluded.reason,payload_json=excluded.payload_json,status='pending',claimed_by='',claimed_at=0,fired_at=0`, w.ID, w.CommitmentID, w.FireKey, w.WakeAt.Unix(), w.Reason, w.Payload, w.Status, w.CreatedAt.Unix())
	return w, err
}

func (s *SQLiteStore) SaveCheckpoint(ctx context.Context, cp CommitmentCheckpoint) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version, epoch int
	if err := tx.QueryRowContext(ctx, `SELECT checkpoint_version,execution_epoch FROM commitments WHERE id=?`, cp.CommitmentID).Scan(&version, &epoch); errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	} else if err != nil {
		return err
	}
	if cp.ExecutionEpoch != 0 && cp.ExecutionEpoch != epoch {
		return ErrStaleCommitmentEpoch
	}
	cp.ExecutionEpoch = epoch
	version++
	cp.CheckpointVersion, cp.CreatedAt = version, now
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(commitment_id,checkpoint_version,execution_epoch,spec_version,goal_summary,where_we_are,next_safe_action,open_question,last_completed_step,current_step,artifact_refs_json,external_refs_json,must_not_repeat_json,unknown_effects_json,recovery_hint,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, cp.CommitmentID, cp.CheckpointVersion, cp.ExecutionEpoch, cp.SpecVersion, cp.GoalSummary, cp.WhereWeAre, cp.NextSafeAction, cp.OpenQuestion, cp.LastCompletedStep, cp.CurrentStep, jsonOr(cp.ArtifactRefs, "[]"), jsonOr(cp.ExternalRefs, "{}"), jsonOr(cp.MustNotRepeat, "[]"), jsonOr(cp.UnknownEffects, "[]"), cp.RecoveryHint, now.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE commitments SET checkpoint_version=?,updated_at=? WHERE id=?`, version, now.Unix(), cp.CommitmentID); err != nil {
		return err
	}
	return tx.Commit()
}

// LatestCommitmentCheckpoint returns the newest recovery projection for a
// commitment. It is a hint assembled from durable facts, not authority to skip
// reconciliation.
func (s *SQLiteStore) LatestCommitmentCheckpoint(ctx context.Context, commitmentID string) (CommitmentCheckpoint, error) {
	var cp CommitmentCheckpoint
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT commitment_id,checkpoint_version,execution_epoch,spec_version,goal_summary,where_we_are,next_safe_action,open_question,last_completed_step,current_step,artifact_refs_json,external_refs_json,must_not_repeat_json,unknown_effects_json,recovery_hint,created_at FROM checkpoints WHERE commitment_id=? ORDER BY checkpoint_version DESC LIMIT 1`, strings.TrimSpace(commitmentID)).Scan(&cp.CommitmentID, &cp.CheckpointVersion, &cp.ExecutionEpoch, &cp.SpecVersion, &cp.GoalSummary, &cp.WhereWeAre, &cp.NextSafeAction, &cp.OpenQuestion, &cp.LastCompletedStep, &cp.CurrentStep, &cp.ArtifactRefs, &cp.ExternalRefs, &cp.MustNotRepeat, &cp.UnknownEffects, &cp.RecoveryHint, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return cp, ErrCommitmentNotFound
	}
	cp.CreatedAt = timeOrZero(created)
	return cp, err
}

func (s *SQLiteStore) QueueNotification(ctx context.Context, n NotificationOutbox) (NotificationOutbox, error) {
	now := time.Now().UTC()
	if n.ID == "" {
		n.ID = NewID("notice")
	}
	if n.Status == "" {
		n.Status = "pending"
	}
	n.CreatedAt = now
	_, err := s.db.ExecContext(ctx, `INSERT INTO notification_outbox(id,commitment_id,tenant_id,user_id,bot_id,kind,body,payload_json,status,attempts,next_retry_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, n.ID, n.CommitmentID, n.TenantID, n.UserID, n.BotID, n.Kind, n.Body, jsonOr(n.Payload, "{}"), n.Status, n.Attempts, unixOrZero(n.NextRetryAt), now.Unix())
	return n, err
}

func (s *SQLiteStore) MarkNotificationSent(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_outbox SET status='sent',sent_at=? WHERE id=?`, time.Now().UTC().Unix(), id)
	return err
}

// ReconcileCommitmentLeasesAtStartup ends ownership records left by the
// previous service process. The SQLite control plane has a single authoritative
// service instance; a heartbeat row cannot survive the process that wrote it.
// It does not resume work by itself: resume must first reconcile side effects.
func (s *SQLiteStore) ReconcileCommitmentLeasesAtStartup(ctx context.Context, now time.Time) (int, error) {
	return s.reconcileCommitmentLeases(ctx, now, true)
}

// ReconcileCommitmentLeasesPeriodic expires only leases whose TTL has elapsed.
// Unlike startup recovery it must not end leases actively heartbeated by this
// running service.
func (s *SQLiteStore) ReconcileCommitmentLeasesPeriodic(ctx context.Context, now time.Time) (int, error) {
	return s.reconcileCommitmentLeases(ctx, now, false)
}

func (s *SQLiteStore) reconcileCommitmentLeases(ctx context.Context, now time.Time, startup bool) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	leaseSQL := `UPDATE worker_leases SET status='expired' WHERE status='active' AND expires_at<=?`
	if startup {
		leaseSQL = `UPDATE worker_leases SET status='expired' WHERE status='active'`
	}
	if startup {
		if _, err := tx.ExecContext(ctx, leaseSQL); err != nil {
			return 0, err
		}
	} else if _, err := tx.ExecContext(ctx, leaseSQL, now.Unix()); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET execution_health=?, updated_at=? WHERE status=? AND execution_health IN (?,?) AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=commitments.id AND wl.status='active' AND wl.expires_at>?)`, CommitmentHealthUnknown, now.Unix(), CommitmentStatusInProgress, CommitmentHealthHealthy, CommitmentHealthDegraded, now.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// ListRecoverableCommitments is the startup scan projection. It intentionally
// includes waiting/open work as well as in-progress work with unknown health so
// the orchestrator can decide whether to resume, wait, or ask for review.
func (s *SQLiteStore) ListRecoverableCommitments(ctx context.Context, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE status IN ('open','in_progress','waiting','verifying') ORDER BY updated_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Commitment{}
	for rows.Next() {
		c, err := scanCommitment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type WorkerLease struct {
	LeaseID        string    `json:"lease_id"`
	CommitmentID   string    `json:"commitment_id"`
	RunID          string    `json:"run_id"`
	ExecutionEpoch int       `json:"execution_epoch"`
	WorkerType     string    `json:"worker_type"`
	WorkerID       string    `json:"worker_id"`
	HeartbeatAt    time.Time `json:"heartbeat_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
}

func scanWorkerLease(row interface{ Scan(...any) error }) (WorkerLease, error) {
	var l WorkerLease
	var heartbeat, expires, created int64
	err := row.Scan(&l.LeaseID, &l.CommitmentID, &l.RunID, &l.ExecutionEpoch, &l.WorkerType, &l.WorkerID, &heartbeat, &expires, &l.Status, &created)
	if err != nil {
		return l, err
	}
	l.HeartbeatAt, l.ExpiresAt, l.CreatedAt = timeOrZero(heartbeat), timeOrZero(expires), timeOrZero(created)
	return l, nil
}

const selectWorkerLeaseSQL = `SELECT lease_id,commitment_id,run_id,execution_epoch,worker_type,worker_id,heartbeat_at,expires_at,status,created_at FROM worker_leases`

// ActiveLeaseForRun returns the live ownership record for one admitted run.
// It is the execution-side handle used for heartbeats and terminal fencing.
func (s *SQLiteStore) ActiveLeaseForRun(ctx context.Context, runID string) (WorkerLease, error) {
	return scanWorkerLease(s.db.QueryRowContext(ctx, selectWorkerLeaseSQL+` WHERE run_id=? AND status='active' ORDER BY created_at DESC LIMIT 1`, runID))
}

// RenewExecutionLease extends ownership only while the same epoch still owns
// the lease. A taken-over worker cannot keep itself alive through this write.
func (s *SQLiteStore) RenewExecutionLease(ctx context.Context, leaseID string, epoch int, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE worker_leases SET heartbeat_at=?,expires_at=? WHERE lease_id=? AND execution_epoch=? AND status='active'`, now.Unix(), now.Add(ttl).Unix(), leaseID, epoch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	return nil
}

// FinishExecutionLease ends the lease and applies the commitment projection in
// one transaction. outcome is the durable run status: succeeded, paused,
// failed, cancelled, or interrupted. The epoch compare-and-swap makes a stale
// executor a no-op after another worker has taken over.
func (s *SQLiteStore) FinishExecutionLease(ctx context.Context, leaseID string, epoch int, outcome, taskOutcome, detail string) error {
	return s.FinishExecutionLeaseWithVerification(ctx, leaseID, epoch, outcome, taskOutcome, detail, "", "")
}

// FinishExecutionLeaseWithVerification is FinishExecutionLease plus the
// completion evidence decision in the same transaction. This closes the crash
// window between "commitment completed" and "verification was recorded".
func (s *SQLiteStore) FinishExecutionLeaseWithVerification(ctx context.Context, leaseID string, epoch int, outcome, taskOutcome, detail, verificationEvidence, unverifiedReason string) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var l WorkerLease
	l, err = scanWorkerLease(tx.QueryRowContext(ctx, selectWorkerLeaseSQL+` WHERE lease_id=?`, leaseID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if l.ExecutionEpoch != epoch || l.Status != "active" {
		return ErrStaleCommitmentEpoch
	}
	status, wait, health, closeReason := commitmentProjectionForRunOutcome(outcome, taskOutcome)
	completedAt, closedAt := int64(0), int64(0)
	if status == CommitmentStatusCompleted {
		completedAt = now.Unix()
	}
	if status == CommitmentStatusClosed {
		closedAt = now.Unix()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='finished',heartbeat_at=?,expires_at=? WHERE lease_id=? AND execution_epoch=? AND status='active'`, now.Unix(), now.Unix(), leaseID, epoch); err != nil {
		return err
	}
	var res sql.Result
	if status == CommitmentStatusCompleted {
		verificationEvidence = strings.TrimSpace(verificationEvidence)
		if verificationEvidence == "" {
			if strings.TrimSpace(unverifiedReason) == "" {
				unverifiedReason = "run completed without host verification evidence"
			}
		} else {
			unverifiedReason = ""
		}
		verification := `{"source":"run_receipt","evidence":` + quoteJSON(verificationEvidence) + `,"checked_at":` + fmt.Sprintf("%d", now.Unix()) + `}`
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,blocker=?,active_run_id='',verification_json=?,unverified_reason=?,completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, health, closeReason, strings.TrimSpace(detail), verification, strings.TrimSpace(unverifiedReason), completedAt, completedAt, closedAt, closedAt, now.Unix(), l.CommitmentID, epoch)
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,blocker=?,active_run_id='',completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, health, closeReason, strings.TrimSpace(detail), completedAt, completedAt, closedAt, closedAt, now.Unix(), l.CommitmentID, epoch)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	payload := `{"run_id":` + quoteJSON(l.RunID) + `,"outcome":` + quoteJSON(outcome) + `,"task_outcome":` + quoteJSON(taskOutcome) + `,"detail":` + quoteJSON(detail) + `}`
	if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, "run_finished", l.WorkerType, payload, now); err != nil {
		return err
	}
	if status == CommitmentStatusCompleted {
		verificationType := "verification_passed"
		if strings.TrimSpace(verificationEvidence) == "" {
			verificationType = "verification_missing"
		}
		verificationPayload := `{"source":"run_receipt","evidence":` + quoteJSON(strings.TrimSpace(verificationEvidence)) + `,"unverified_reason":` + quoteJSON(strings.TrimSpace(unverifiedReason)) + `}`
		if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, verificationType, "verifier", verificationPayload, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func commitmentProjectionForRunOutcome(outcome, taskOutcome string) (status, wait, health, closeReason string) {
	switch strings.TrimSpace(outcome) {
	case string(RunStatusSucceeded):
		switch strings.TrimSpace(taskOutcome) {
		case TaskOutcomeRunning:
			return CommitmentStatusWaiting, CommitmentWaitExternalJob, CommitmentHealthHealthy, ""
		case TaskOutcomePartial, TaskOutcomeBlocked, TaskOutcomeNotSubmitted, TaskOutcomeUnconfirmed, TaskOutcomeUnverified, TaskOutcomeAwaitingUser:
			return CommitmentStatusWaiting, CommitmentWaitUserInput, CommitmentHealthHealthy, ""
		}
		return CommitmentStatusCompleted, CommitmentWaitNone, CommitmentHealthHealthy, ""
	case string(RunStatusPaused):
		return CommitmentStatusWaiting, CommitmentWaitUserInput, CommitmentHealthHealthy, ""
	case string(RunStatusCancelled):
		return CommitmentStatusClosed, CommitmentWaitNone, CommitmentHealthHealthy, "cancelled"
	case string(RunStatusInterrupted):
		return CommitmentStatusWaiting, CommitmentWaitWorkerOffline, CommitmentHealthUnknown, ""
	default:
		return CommitmentStatusWaiting, CommitmentWaitManualReview, CommitmentHealthDegraded, ""
	}
}

// CommitmentForRun follows the durable lease history backwards from a run to
// its owning commitment. Finished and expired leases are intentionally included:
// restart recovery must be able to adopt the same responsibility instead of
// manufacturing a second one.
func (s *SQLiteStore) CommitmentForRun(ctx context.Context, runID string) (Commitment, error) {
	var commitmentID string
	err := s.db.QueryRowContext(ctx, `SELECT commitment_id FROM worker_leases WHERE run_id=? ORDER BY created_at DESC LIMIT 1`, runID).Scan(&commitmentID)
	if errors.Is(err, sql.ErrNoRows) {
		return Commitment{}, ErrCommitmentNotFound
	}
	if err != nil {
		return Commitment{}, err
	}
	return s.GetCommitment(ctx, commitmentID)
}

// AppendCommitmentRequirement durably attaches a user supplement to the
// commitment's current requirement version. The in-memory run queue is only a
// delivery mechanism for the live executor; this row is the control-plane fact
// recovery uses after a crash. applyMode is immediate, safe_point, next_phase,
// or manual_review.
func (s *SQLiteStore) AppendCommitmentRequirement(ctx context.Context, commitmentID, requirementID, content, applyMode string) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return fmt.Errorf("requirement content is required")
	}
	if strings.TrimSpace(applyMode) == "" {
		applyMode = "safe_point"
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var spec string
	var version, epoch int
	err = tx.QueryRowContext(ctx, `SELECT current_spec,spec_version,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&spec, &version, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	version++
	addition := fmt.Sprintf("\n\n补充要求 v%d（%s）：%s", version, applyMode, content)
	spec = strings.TrimSpace(spec + addition)
	if r := []rune(spec); len(r) > 8000 {
		spec = string(r[len(r)-8000:])
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET current_spec=?,spec_version=?,last_progress_at=?,updated_at=? WHERE id=?`, spec, version, now.Unix(), now.Unix(), commitmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrCommitmentNotFound
	}
	payload := `{"requirement_id":` + quoteJSON(requirementID) + `,"apply_mode":` + quoteJSON(applyMode) + `,"spec_version":` + fmt.Sprintf("%d", version) + `,"content":` + quoteJSON(content) + `}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "requirement_added", "user", payload, now); err != nil {
		return err
	}
	return tx.Commit()
}

// LatestRunForCommitment returns the most recent execution attempt, including
// finished/interrupted runs. Routing uses it as a stable hint while the
// commitment remains the durable identity.
func (s *SQLiteStore) LatestRunForCommitment(ctx context.Context, commitmentID string) (string, error) {
	var runID string
	err := s.db.QueryRowContext(ctx, `SELECT run_id FROM worker_leases WHERE commitment_id=? ORDER BY created_at DESC LIMIT 1`, commitmentID).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCommitmentNotFound
	}
	return runID, err
}

// AppendCommitmentEvent is the small audit primitive used by execution
// subsystems that do not own a state transition themselves.
func (s *SQLiteStore) AppendCommitmentEvent(ctx context.Context, commitmentID, typ, actor, payload string) error {
	now := time.Now().UTC()
	var epoch int
	err := s.db.QueryRowContext(ctx, `SELECT execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO commitment_events(id,commitment_id,execution_epoch,type,actor,payload_json,created_at) VALUES(?,?,?,?,?,?,?)`, NewID("evt"), commitmentID, epoch, typ, actor, jsonOr(payload, "{}"), now.Unix())
	return err
}

func scanWakeup(row interface{ Scan(...any) error }) (Wakeup, error) {
	var w Wakeup
	var wake, claimed, fired, created int64
	err := row.Scan(&w.ID, &w.CommitmentID, &w.FireKey, &wake, &w.Reason, &w.Payload, &w.Status, &w.ClaimedBy, &claimed, &fired, &created)
	if err != nil {
		return w, err
	}
	w.WakeAt, w.ClaimedAt, w.FiredAt, w.CreatedAt = timeOrZero(wake), timeOrZero(claimed), timeOrZero(fired), timeOrZero(created)
	return w, nil
}

const selectWakeupSQL = `SELECT id,commitment_id,fire_key,wake_at,reason,payload_json,status,claimed_by,claimed_at,fired_at,created_at FROM wakeups`

// ClaimDueWakeups atomically leases due rows to one worker. Claimed rows are
// not visible to another scanner; completion or retry decides their terminal
// state. A crashed worker leaves them claimed, so recovery uses claimed_at as a
// lease deadline rather than silently re-firing immediately.
func (s *SQLiteStore) ClaimDueWakeups(ctx context.Context, workerID string, now time.Time, limit int) ([]Wakeup, error) {
	if limit <= 0 {
		limit = 20
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM wakeups WHERE status='pending' AND wake_at<=? ORDER BY wake_at ASC LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := []Wakeup{}
	for _, id := range ids {
		res, err := tx.ExecContext(ctx, `UPDATE wakeups SET status='claimed',claimed_by=?,claimed_at=? WHERE id=? AND status='pending'`, workerID, now.Unix(), id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue
		}
		w, err := scanWakeup(tx.QueryRowContext(ctx, selectWakeupSQL+` WHERE id=?`, id))
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SQLiteStore) MarkWakeupFired(ctx context.Context, id, workerID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE wakeups SET status='fired',fired_at=? WHERE id=? AND claimed_by=?`, time.Now().UTC().Unix(), id, workerID)
	return err
}

func (s *SQLiteStore) RetryWakeup(ctx context.Context, id, workerID string, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE wakeups SET status='pending',wake_at=?,claimed_by='',claimed_at=0 WHERE id=? AND claimed_by=?`, next.Unix(), id, workerID)
	return err
}

// ReclaimExpiredWakeupClaims returns claimed rows whose worker never completed
// them. The claim lease is deliberately separate from execution leases because
// wakeup delivery is itself a side-effecting recovery step.
func (s *SQLiteStore) ReclaimExpiredWakeupClaims(ctx context.Context, now time.Time, claimTTL time.Duration) error {
	if claimTTL <= 0 {
		claimTTL = 2 * time.Minute
	}
	_, err := s.db.ExecContext(ctx, `UPDATE wakeups SET status='pending',claimed_by='',claimed_at=0 WHERE status='claimed' AND claimed_at<=?`, now.Add(-claimTTL).Unix())
	return err
}

func scanNotification(row interface{ Scan(...any) error }) (NotificationOutbox, error) {
	var n NotificationOutbox
	var retry, created, sent int64
	err := row.Scan(&n.ID, &n.CommitmentID, &n.TenantID, &n.UserID, &n.BotID, &n.Kind, &n.Body, &n.Payload, &n.Status, &n.Attempts, &retry, &created, &sent)
	if err != nil {
		return n, err
	}
	n.NextRetryAt, n.CreatedAt, n.SentAt = timeOrZero(retry), timeOrZero(created), timeOrZero(sent)
	return n, nil
}

const selectNotificationSQL = `SELECT id,commitment_id,tenant_id,user_id,bot_id,kind,body,payload_json,status,attempts,next_retry_at,created_at,sent_at FROM notification_outbox`

// ListDueNotifications returns notifications whose first send or retry is due.
// The authoritative service is single-writer; idempotent delivery keys protect
// the crash-after-save-before-mark-sent window.
func (s *SQLiteStore) ListDueNotifications(ctx context.Context, now time.Time, limit int) ([]NotificationOutbox, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, selectNotificationSQL+` WHERE status IN ('pending','failed') AND (next_retry_at=0 OR next_retry_at<=?) ORDER BY created_at ASC LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotificationOutbox{}
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// RetryNotification backs off a notification whose delivery failed. It stays
// failed rather than disappearing: notification loss is worse than a retry.
func (s *SQLiteStore) RetryNotification(ctx context.Context, id string, next time.Time) error {
	if next.IsZero() {
		next = time.Now().UTC().Add(time.Minute)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE notification_outbox SET status='failed',attempts=attempts+1,next_retry_at=? WHERE id=? AND status IN ('pending','failed')`, next.Unix(), id)
	return err
}

// RecordCommitmentVerification stores the completion evidence decision in the
// same epoch-fenced control plane as the run projection. A completion without
// host evidence is still explicit: unverified_reason says why it is unverified.
func (s *SQLiteStore) RecordCommitmentVerification(ctx context.Context, commitmentID string, epoch int, evidence, source, unverifiedReason string) error {
	now := time.Now().UTC()
	evidence = strings.TrimSpace(evidence)
	source = strings.TrimSpace(source)
	if source == "" {
		source = "run_receipt"
	}
	verification := `{"source":` + quoteJSON(source) + `,"evidence":` + quoteJSON(evidence) + `,"checked_at":` + fmt.Sprintf("%d", now.Unix()) + `}`
	typ := "verification_passed"
	if evidence == "" {
		typ = "verification_missing"
		if strings.TrimSpace(unverifiedReason) == "" {
			unverifiedReason = "run completed without host verification evidence"
		}
	} else {
		unverifiedReason = ""
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET verification_json=?,unverified_reason=?,updated_at=? WHERE id=? AND execution_epoch=?`, verification, strings.TrimSpace(unverifiedReason), now.Unix(), commitmentID, epoch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	payload := `{"source":` + quoteJSON(source) + `,"evidence":` + quoteJSON(evidence) + `,"unverified_reason":` + quoteJSON(unverifiedReason) + `}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, typ, "verifier", payload, now); err != nil {
		return err
	}
	return tx.Commit()
}

// ProjectRecoveredRunOutcome applies a terminal projection when the original
// lease is already expired. Recovery uses this only for a run that cannot be
// resumed; the epoch compare-and-swap still prevents an old recovery path from
// overwriting a newer takeover.
func (s *SQLiteStore) ProjectRecoveredRunOutcome(ctx context.Context, commitmentID string, epoch int, outcome, taskOutcome, detail string) error {
	now := time.Now().UTC()
	status, wait, health, closeReason := commitmentProjectionForRunOutcome(outcome, taskOutcome)
	completedAt, closedAt := int64(0), int64(0)
	if status == CommitmentStatusCompleted {
		completedAt = now.Unix()
	}
	if status == CommitmentStatusClosed {
		closedAt = now.Unix()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,blocker=?,active_run_id='',completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, health, closeReason, strings.TrimSpace(detail), completedAt, completedAt, closedAt, closedAt, now.Unix(), commitmentID, epoch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	payload := `{"outcome":` + quoteJSON(outcome) + `,"task_outcome":` + quoteJSON(taskOutcome) + `,"detail":` + quoteJSON(detail) + `,"recovered":true}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "run_finished", "recovery", payload, now); err != nil {
		return err
	}
	return tx.Commit()
}

// LatestLeaseForRun returns the newest lease regardless of status. Recovery
// uses it after startup reconciliation has expired the active row.
func (s *SQLiteStore) LatestLeaseForRun(ctx context.Context, runID string) (WorkerLease, error) {
	return scanWorkerLease(s.db.QueryRowContext(ctx, selectWorkerLeaseSQL+` WHERE run_id=? ORDER BY created_at DESC LIMIT 1`, runID))
}

// HasOpenWakeup reports whether a pending or claimed wakeup already covers
// this reason. Startup recovery uses it to rebuild missing durable timers
// without duplicating the ones that survived the restart.
func (s *SQLiteStore) HasOpenWakeup(ctx context.Context, commitmentID, reason string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=? AND status IN ('pending','claimed')`, commitmentID, reason).Scan(&n)
	return n > 0, err
}

// InstanceIDForSession resolves the machine instance that owns a commitment
// session. Commitment bot_id is the logical bot identity, while execution APIs
// still require the instance that hosts that bot.
func (s *SQLiteStore) InstanceIDForSession(ctx context.Context, tenantID, userID, sessionID string) (string, error) {
	var instanceID string
	err := s.db.QueryRowContext(ctx, `SELECT instance_id FROM as_sessions WHERE k=? AND tenant_id=? AND user_id=?`, sessionID, tenantID, userID).Scan(&instanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSessionNotFound
	}
	return instanceID, err
}

// CommitmentRequirementExists reports whether this deterministic supplement
// key has already been durably attached. Reapplying the same constraint is not
// a new fact, so the key also protects intake retries without rejecting a user
// who intentionally repeats different words.
func (s *SQLiteStore) CommitmentRequirementExists(ctx context.Context, commitmentID, requirementID string) (bool, error) {
	if strings.TrimSpace(requirementID) == "" {
		return false, nil
	}
	var n int
	needle := `"requirement_id":` + quoteJSON(requirementID)
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='requirement_added' AND payload_json LIKE ?`, commitmentID, "%"+needle+"%").Scan(&n)
	return n > 0, err
}

// SetCommitmentUserPause projects an explicit user pause/resume onto the
// owning commitment without changing the execution epoch: the same fenced run
// is merely held at a boundary and then continues. Terminal projection still
// owns the final state.
func (s *SQLiteStore) SetCommitmentUserPause(ctx context.Context, leaseID string, epoch int, paused bool, reason string) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	l, err := scanWorkerLease(tx.QueryRowContext(ctx, selectWorkerLeaseSQL+` WHERE lease_id=?`, leaseID))
	if err != nil {
		return err
	}
	if l.ExecutionEpoch != epoch || l.Status != "active" {
		return ErrStaleCommitmentEpoch
	}
	status, wait, eventType := CommitmentStatusInProgress, CommitmentWaitNone, "user_resumed"
	if paused {
		status, wait, eventType = CommitmentStatusWaiting, CommitmentWaitUserPause, "user_paused"
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,blocker=?,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, strings.TrimSpace(reason), now.Unix(), l.CommitmentID, epoch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	payload := `{"run_id":` + quoteJSON(l.RunID) + `,"reason":` + quoteJSON(reason) + `}`
	if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, eventType, "user", payload, now); err != nil {
		return err
	}
	return tx.Commit()
}
