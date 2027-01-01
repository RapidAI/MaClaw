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
	// CommitmentWaitRecheck is the wait of a duty that is parked on a
	// machine condition: the machine may come back on its own, so the duty
	// checks itself and continues, instead of waiting for the person's
	// words.
	CommitmentWaitRecheck = "recheck"

	// commitmentNextActionAwaitingExecution is the line a duty carries before
	// its first projection. It names no wait, so it must not survive on a row
	// that is parked on something.
	commitmentNextActionAwaitingExecution = "awaiting execution"

	// commitmentWakeupClaimTTL is how long a claimed wakeup keeps counting
	// as a live forward edge. A claim older than this belongs to a worker that
	// never finished, so the row must not wait on it forever.
	commitmentWakeupClaimTTL = 2 * time.Minute

	// commitmentExternalJobEdgeGrace is how long a refreshed job watch counts
	// as proof that an external job is still alive. It has to outlast the
	// watch interval (a job may be checked every six hours) and the window
	// a restart needs to re-create the job edge, or a duty whose job is
	// still running would be closed while nobody was looking at it.
	commitmentExternalJobEdgeGrace = 24 * time.Hour

	CommitmentHealthHealthy     = "healthy"
	CommitmentHealthDegraded    = "degraded"
	CommitmentHealthLost        = "lost"
	CommitmentHealthUnknown     = "unknown"
	CommitmentHealthReconciling = "reconciling"
)

var (
	ErrCommitmentNotFound     = errors.New("commitment not found")
	ErrCommitmentClosed       = errors.New("commitment is already finished or closed")
	ErrCommitmentLeaseHeld    = errors.New("commitment execution lease is held")
	ErrStaleCommitmentEpoch   = errors.New("stale commitment execution epoch")
	ErrCommitmentMessageRetry = errors.New("message already received but not processed")
)

type Commitment struct {
	ID                 string `json:"id"`
	TenantID           string `json:"tenant_id"`
	UserID             string `json:"user_id"`
	BotID              string `json:"bot_id"`
	SessionID          string `json:"session_id"`
	Title              string `json:"title"`
	OriginalRequest    string `json:"original_request"`
	CurrentSpec        string `json:"current_spec"`
	SpecVersion        int    `json:"spec_version"`
	AcceptanceCriteria string `json:"acceptance_criteria_json"`
	Verification       string `json:"verification_json"`
	UnverifiedReason   string `json:"unverified_reason"`
	Status             string `json:"status"`
	WaitReason         string `json:"wait_reason"`
	ExecutionHealth    string `json:"execution_health"`
	CloseReason        string `json:"close_reason"`
	Priority           int    `json:"priority"`
	ProgressSummary    string `json:"progress_summary"`
	NextAction         string `json:"next_action"`
	OpenQuestion       string `json:"open_question"`
	Blocker            string `json:"blocker"`
	// AnswerRequirement / DefaultAnswer / DefaultApplyAt are the waiting
	// contract of a person wait (see wait_answer_policy.go). Old rows keep
	// the column defaults: required, no default, no apply time.
	AnswerRequirement string    `json:"answer_requirement,omitempty"`
	DefaultAnswer     string    `json:"default_answer,omitempty"`
	DefaultApplyAt    time.Time `json:"default_apply_at,omitempty"`
	ActiveRunID       string    `json:"active_run_id"`
	ExecutionEpoch    int       `json:"execution_epoch"`
	CheckpointVersion int       `json:"checkpoint_version"`
	NextWakeAt        time.Time `json:"next_wake_at,omitempty"`
	WakeReason        string    `json:"wake_reason"`
	LastUserMessageID string    `json:"last_user_message_id"`
	LastProgressAt    time.Time `json:"last_progress_at,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	CompletedAt       time.Time `json:"completed_at,omitempty"`
	ClosedAt          time.Time `json:"closed_at,omitempty"`
}

type CreateCommitmentInput struct {
	// ID is optional. Hosts that project an external durable duty (for example a
	// recurring schedule) supply a deterministic id so later execution attempts
	// attach to the same commitment instead of creating one per occurrence.
	ID                 string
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

type CommitmentEvent struct {
	ID             string    `json:"id"`
	CommitmentID   string    `json:"commitment_id"`
	ExecutionEpoch int       `json:"execution_epoch"`
	Type           string    `json:"type"`
	Actor          string    `json:"actor"`
	Payload        string    `json:"payload_json"`
	CreatedAt      time.Time `json:"created_at"`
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
  answer_requirement TEXT NOT NULL DEFAULT 'required', default_answer TEXT NOT NULL DEFAULT '',
  default_apply_at INTEGER NOT NULL DEFAULT 0,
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
CREATE TABLE IF NOT EXISTS execution_steps (
  commitment_id TEXT NOT NULL, run_id TEXT NOT NULL, execution_epoch INTEGER NOT NULL,
  step_number INTEGER NOT NULL, tool_name TEXT NOT NULL, action_name TEXT NOT NULL,
  effect_class TEXT NOT NULL, idempotency_key TEXT NOT NULL, args_hash TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, result_summary TEXT NOT NULL DEFAULT '', artifacts_json TEXT NOT NULL DEFAULT '[]',
  started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (run_id, step_number)
);
CREATE INDEX IF NOT EXISTS execution_steps_commitment ON execution_steps(commitment_id,execution_epoch,step_number);
CREATE UNIQUE INDEX IF NOT EXISTS execution_steps_key ON execution_steps(idempotency_key);
CREATE TABLE IF NOT EXISTS worker_leases (
  lease_id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, run_id TEXT NOT NULL, execution_epoch INTEGER NOT NULL,
  worker_type TEXT NOT NULL, worker_id TEXT NOT NULL, heartbeat_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
  status TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS worker_leases_commitment ON worker_leases(commitment_id,status,expires_at);
CREATE INDEX IF NOT EXISTS worker_leases_run ON worker_leases(run_id,status);
CREATE TABLE IF NOT EXISTS wakeups (
  id TEXT PRIMARY KEY, commitment_id TEXT NOT NULL, fire_key TEXT NOT NULL UNIQUE, wake_at INTEGER NOT NULL,
  reason TEXT NOT NULL, payload_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL,
  claimed_by TEXT NOT NULL DEFAULT '', claimed_at INTEGER NOT NULL DEFAULT 0, fired_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS wakeups_due ON wakeups(status,wake_at);
CREATE INDEX IF NOT EXISTS wakeups_commitment ON wakeups(commitment_id,status);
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
CREATE TABLE IF NOT EXISTS commitment_metric_counters (
  metric_key TEXT PRIMARY KEY, metric_value INTEGER NOT NULL DEFAULT 0
);
`

func (s *SQLiteStore) ensureCommitmentSchema(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, commitmentSchema); err != nil {
		return err
	}
	// Columns added after the first release. Old databases are upgraded in
	// place; the defaults keep every existing waiting duty required.
	for _, ddl := range []string{
		`ALTER TABLE commitments ADD COLUMN answer_requirement TEXT NOT NULL DEFAULT 'required'`,
		`ALTER TABLE commitments ADD COLUMN default_answer TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE commitments ADD COLUMN default_apply_at INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := s.db.ExecContext(ctx, ddl); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return err
		}
	}
	return nil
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

const selectCommitmentSQL = `SELECT id,tenant_id,user_id,bot_id,session_id,title,original_request,current_spec,spec_version,acceptance_criteria_json,verification_json,unverified_reason,status,wait_reason,execution_health,close_reason,priority,progress_summary,next_action,open_question,blocker,active_run_id,execution_epoch,checkpoint_version,next_wake_at,wake_reason,last_user_message_id,last_progress_at,created_at,updated_at,completed_at,closed_at,answer_requirement,default_answer,default_apply_at FROM commitments`

func scanCommitment(row interface{ Scan(...any) error }) (Commitment, error) {
	var c Commitment
	var wake, progress, created, updated, completed, closed, applyAt int64
	err := row.Scan(&c.ID, &c.TenantID, &c.UserID, &c.BotID, &c.SessionID, &c.Title, &c.OriginalRequest, &c.CurrentSpec, &c.SpecVersion, &c.AcceptanceCriteria, &c.Verification, &c.UnverifiedReason, &c.Status, &c.WaitReason, &c.ExecutionHealth, &c.CloseReason, &c.Priority, &c.ProgressSummary, &c.NextAction, &c.OpenQuestion, &c.Blocker, &c.ActiveRunID, &c.ExecutionEpoch, &c.CheckpointVersion, &wake, &c.WakeReason, &c.LastUserMessageID, &progress, &created, &updated, &completed, &closed, &c.AnswerRequirement, &c.DefaultAnswer, &applyAt)
	if err != nil {
		return c, err
	}
	c.DefaultApplyAt = timeOrZero(applyAt)
	c.NextWakeAt, c.LastProgressAt = timeOrZero(wake), timeOrZero(progress)
	c.CreatedAt, c.UpdatedAt, c.CompletedAt, c.ClosedAt = timeOrZero(created), timeOrZero(updated), timeOrZero(completed), timeOrZero(closed)
	return c, nil
}

func insertCommitmentEvent(ctx context.Context, tx *sql.Tx, commitmentID string, epoch int, typ, actor, payload string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO commitment_events(id,commitment_id,execution_epoch,type,actor,payload_json,created_at) VALUES(?,?,?,?,?,?,?)`, NewID("evt"), commitmentID, epoch, typ, actor, jsonOr(payload, "{}"), now.Unix())
	return err
}

func incrementCommitmentMetric(ctx context.Context, tx *sql.Tx, key string, delta int64) {
	if strings.TrimSpace(key) == "" || delta == 0 {
		return
	}
	_, _ = tx.ExecContext(ctx, `INSERT INTO commitment_metric_counters(metric_key,metric_value) VALUES(?,?) ON CONFLICT(metric_key) DO UPDATE SET metric_value=metric_value+excluded.metric_value`, key, delta)
}

func splitCommitmentRequirementClauses(request string) []string {
	request = strings.TrimSpace(request)
	if request == "" {
		return nil
	}
	for _, sep := range []string{"\r\n", "\r", "；", ";", "。"} {
		request = strings.ReplaceAll(request, sep, "\n")
	}
	parts := strings.Split(request, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = strings.TrimLeft(part, "-*•0123456789、.)） ")
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func criterionLikeCommitmentClause(clause string) bool {
	lower := strings.ToLower(clause)
	for _, token := range []string{"生成", "写", "整理", "发布", "保存", "下载", "安装", "修复", "测试", "部署", "创建", "发送", "回复", "调查", "分析", "完成", "确保", "不要", "必须", "需要", "包含", "输出", "验收", "验证", "create", "write", "publish", "save", "download", "install", "fix", "test", "deploy", "send", "include", "must", "should", "verify"} {
		if strings.Contains(lower, strings.ToLower(token)) {
			return true
		}
	}
	return false
}

func clipCommitmentCriterion(v string, maxRunes int) string {
	v = strings.TrimSpace(v)
	if maxRunes <= 0 {
		maxRunes = 180
	}
	if r := []rune(v); len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return v
}

func deriveCommitmentAcceptanceCriteria(request string) string {
	clauses := splitCommitmentRequirementClauses(request)
	criteria := []string{}
	seen := map[string]bool{}
	for _, clause := range clauses {
		if !criterionLikeCommitmentClause(clause) {
			continue
		}
		criterion := "用户要求：" + clipCommitmentCriterion(clause, 180)
		if !seen[criterion] {
			seen[criterion] = true
			criteria = append(criteria, criterion)
		}
		if len(criteria) >= 8 {
			break
		}
	}
	if len(criteria) == 0 {
		criteria = append(criteria, "完成并交付用户请求；完成声明必须附带可核验证据，或明确记录未验证原因")
	}
	criteria = append(criteria, "不得把未经核实的不确定副作用当作已完成")
	raw, err := json.Marshal(criteria)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func appendCommitmentAcceptanceCriterion(existingJSON, content string) string {
	content = clipCommitmentCriterion(content, 180)
	if content == "" {
		return jsonOr(existingJSON, "[]")
	}
	criteria := []string{}
	if err := json.Unmarshal([]byte(jsonOr(existingJSON, "[]")), &criteria); err != nil {
		criteria = []string{}
	}
	criterion := "用户补充要求：" + content
	for _, item := range criteria {
		if item == criterion {
			raw, _ := json.Marshal(criteria)
			return string(raw)
		}
	}
	if len(criteria) < 24 {
		criteria = append(criteria, criterion)
	}
	raw, err := json.Marshal(criteria)
	if err != nil {
		return jsonOr(existingJSON, "[]")
	}
	return string(raw)
}

func withSQLiteBusyRetry(ctx context.Context, op func() error) error {
	for attempt := 0; ; attempt++ {
		err := op()
		if !isSQLiteBusy(err) || attempt >= 6 {
			return err
		}
		delay := time.Duration(10*(1<<attempt)) * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// CreateCommitmentIdempotent atomically records the ingress message and creates
// its commitment. A retried message returns the original commitment with created=false.
func (s *SQLiteStore) CreateCommitmentIdempotent(ctx context.Context, in CreateCommitmentInput) (Commitment, bool, error) {
	var commitment Commitment
	var created bool
	err := withSQLiteBusyRetry(ctx, func() error {
		var err error
		commitment, created, err = s.createCommitmentIdempotentOnce(ctx, in)
		return err
	})
	return commitment, created, err
}

func (s *SQLiteStore) createCommitmentIdempotentOnce(ctx context.Context, in CreateCommitmentInput) (Commitment, bool, error) {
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
		incrementCommitmentMetric(ctx, tx, "ingress_message_retries_total", 1)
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
	acceptanceCriteria := strings.TrimSpace(in.AcceptanceCriteria)
	if acceptanceCriteria == "" || acceptanceCriteria == "[]" {
		acceptanceCriteria = deriveCommitmentAcceptanceCriteria(in.Request)
	}
	commitmentID := strings.TrimSpace(in.ID)
	if commitmentID == "" {
		commitmentID = NewID("commitment")
	}
	c := Commitment{ID: commitmentID, TenantID: in.TenantID, UserID: in.UserID, BotID: in.BotID, SessionID: in.SessionID, Title: title, OriginalRequest: in.Request, CurrentSpec: in.Request, SpecVersion: 1, AcceptanceCriteria: acceptanceCriteria, Verification: "{}", Status: CommitmentStatusOpen, WaitReason: CommitmentWaitNone, ExecutionHealth: CommitmentHealthHealthy, Priority: in.Priority, NextAction: commitmentNextActionAwaitingExecution, LastUserMessageID: in.MessageID, CreatedAt: now, UpdatedAt: now}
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

// AttachCommitmentSessionIfEmpty backfills the execution session for a host
// projection that was created before its first occurrence existed, notably a
// recurring timer series. It never moves an already attached commitment.
func (s *SQLiteStore) AttachCommitmentSessionIfEmpty(ctx context.Context, commitmentID, sessionID string) error {
	commitmentID = strings.TrimSpace(commitmentID)
	sessionID = strings.TrimSpace(sessionID)
	if commitmentID == "" || sessionID == "" {
		return nil
	}
	return withSQLiteBusyRetry(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `UPDATE commitments SET session_id=? WHERE id=? AND session_id=''`, sessionID, commitmentID)
		return err
	})
}

// BeginExecution atomically increments the execution epoch and creates the only
// active lease. An unexpired lease owned by another worker refuses the takeover.
func (s *SQLiteStore) BeginExecution(ctx context.Context, commitmentID, runID, workerType, workerID string, ttl time.Duration) (int, error) {
	var epoch int
	err := withSQLiteBusyRetry(ctx, func() error {
		var err error
		epoch, err = s.beginExecutionOnce(ctx, commitmentID, runID, workerType, workerID, ttl)
		return err
	})
	return epoch, err
}

func (s *SQLiteStore) beginExecutionOnce(ctx context.Context, commitmentID, runID, workerType, workerID string, ttl time.Duration) (int, error) {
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
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET execution_epoch=?,active_run_id=?,status=?,wait_reason=?,execution_health=?,next_action=?,blocker='',open_question='',last_progress_at=?,updated_at=? WHERE id=? AND execution_epoch=?`, epoch, runID, CommitmentStatusInProgress, CommitmentWaitNone, CommitmentHealthHealthy, commitmentNextActionForProjection(CommitmentStatusInProgress, CommitmentWaitNone), now.Unix(), now.Unix(), commitmentID, epoch-1)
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

// EnsureWakeup inserts the row only when no row with the fire key exists.
// Unlike ScheduleWakeup it never revives a fired row and never moves an
// existing pending row: recurring calendar occurrences are one-shot edges,
// and re-planning after a crash must not reopen an occurrence that already
// fired. Rescheduling is expressed with a new fire key, not a mutation.
func (s *SQLiteStore) EnsureWakeup(ctx context.Context, commitmentID, fireKey, reason, payload string, wakeAt time.Time) (Wakeup, bool, error) {
	now := time.Now().UTC()
	w := Wakeup{ID: NewID("wake"), CommitmentID: commitmentID, FireKey: fireKey, WakeAt: wakeAt.UTC(), Reason: reason, Payload: jsonOr(payload, "{}"), Status: "pending", CreatedAt: now}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO wakeups(id,commitment_id,fire_key,wake_at,reason,payload_json,status,created_at) VALUES(?,?,?,?,?,?,?,?)`, w.ID, w.CommitmentID, w.FireKey, w.WakeAt.Unix(), w.Reason, w.Payload, w.Status, w.CreatedAt.Unix())
	if err != nil {
		return w, false, err
	}
	n, _ := res.RowsAffected()
	return w, n > 0, nil
}

// HasPendingWakeupForCommitment reports whether the commitment has any
// pending wakeup with the given reason. The schedule clock uses it at
// startup to heal a series whose next occurrence row was never written.
func (s *SQLiteStore) HasPendingWakeupForCommitment(ctx context.Context, commitmentID, reason string) bool {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(1) FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'`, commitmentID, reason).Scan(&n); err != nil {
		return false
	}
	return n > 0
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
	if _, err := tx.ExecContext(ctx, `UPDATE commitments SET checkpoint_version=?,last_progress_at=?,updated_at=? WHERE id=?`, version, now.Unix(), now.Unix(), cp.CommitmentID); err != nil {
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
	// A recurring schedule commitment whose run lease expired while a future
	// schedule_timer wakeup is already armed must settle back to waiting/timer
	// instead of lingering as in_progress/unknown until the next cron firing.
	if _, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=?, execution_health=?, active_run_id='', next_action=?, updated_at=? WHERE id LIKE 'commitment_schedule_%' AND status=? AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=commitments.id AND wl.status='active' AND wl.expires_at>?) AND EXISTS (SELECT 1 FROM wakeups w WHERE w.commitment_id=commitments.id AND w.reason='schedule_timer' AND w.status='pending' AND w.wake_at>?)`,
		CommitmentStatusWaiting, CommitmentWaitTimer, CommitmentHealthHealthy, commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitTimer), now.Unix(), CommitmentStatusInProgress, now.Unix(), now.Unix()); err != nil {
		return 0, err
	}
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
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE status IN ('open','in_progress','waiting','verifying') ORDER BY priority DESC,updated_at ASC LIMIT ?`, limit)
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
// window between "commitment completed" and "verification was recorded". The
// string form is kept for older callers; evidence passed through it is opaque
// and therefore marked unscoped rather than host-observed.
func (s *SQLiteStore) FinishExecutionLeaseWithVerification(ctx context.Context, leaseID string, epoch int, outcome, taskOutcome, detail, verificationEvidence, unverifiedReason string) error {
	return s.FinishExecutionLeaseWithVerificationInput(ctx, leaseID, epoch, outcome, taskOutcome, detail, CommitmentVerificationInput{
		Evidence:         verificationEvidence,
		EvidenceClass:    VerificationEvidenceUnscoped,
		UnverifiedReason: unverifiedReason,
	})
}

// FinishExecutionLeaseWithVerificationInput commits the terminal projection
// and a structured evidence assessment atomically.
func (s *SQLiteStore) FinishExecutionLeaseWithVerificationInput(ctx context.Context, leaseID string, epoch int, outcome, taskOutcome, detail string, verification CommitmentVerificationInput) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.finishExecutionLeaseWithVerificationOnce(ctx, leaseID, epoch, outcome, taskOutcome, detail, verification)
	})
}

func (s *SQLiteStore) finishExecutionLeaseWithVerificationOnce(ctx context.Context, leaseID string, epoch int, outcome, taskOutcome, detail string, verification CommitmentVerificationInput) error {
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
	if ScheduleTaskIDFromCommitmentID(l.CommitmentID) != "" &&
		status == CommitmentStatusWaiting && wait == CommitmentWaitUserInput &&
		strings.ToLower(strings.TrimSpace(taskOutcome)) != TaskOutcomeAwaitingUser {
		// Recurring schedule commitments only pause for user_input when the
		// round explicitly asked the user (awaiting_user). Partial, unverified,
		// or transient blocked rounds return to waiting/timer so the next
		// scheduled occurrence re-runs cleanly instead of nagging with generic
		// verification prompts.
		wait = CommitmentWaitTimer
	}
	nextAction := commitmentNextActionForProjection(status, wait)
	preserveUserPause := false
	if strings.TrimSpace(outcome) == string(RunStatusInterrupted) || wait == CommitmentWaitExternalJob {
		var currentStatus, currentWait string
		if err := tx.QueryRowContext(ctx, `SELECT status,wait_reason FROM commitments WHERE id=?`, l.CommitmentID).Scan(&currentStatus, &currentWait); err != nil {
			return err
		}
		// A graceful shutdown interrupts the executor, but it does not revoke
		// the user's explicit pause. The same is true when the held turn manages
		// to finish into an external-job wait: the job may keep running, but its
		// continuation remains paused until the user resumes it. Keep the pause
		// wait, its explanatory blocker, and the run id as the recovery target.
		if currentStatus == CommitmentStatusWaiting && currentWait == CommitmentWaitUserPause {
			preserveUserPause = true
			status, wait = CommitmentStatusWaiting, CommitmentWaitUserPause
		}
	}
	preservePausedInt := 0
	if preserveUserPause {
		preservePausedInt = 1
	}
	// A supplement that reached the durable spec but missed the run's last safe
	// point must not be silently completed away. Reopen the commitment in the
	// same epoch-fenced transaction and leave a durable recovery wakeup behind;
	// the continuation then executes the current spec rather than the old run's
	// frozen instructions.
	missedRequirementCount := 0
	if status == CommitmentStatusCompleted {
		needle := `"run_id":` + quoteJSON(l.RunID)
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND execution_epoch=? AND type='requirement_missed' AND payload_json LIKE ?`, l.CommitmentID, epoch, "%"+needle+"%").Scan(&missedRequirementCount); err != nil {
			return err
		}
		if missedRequirementCount > 0 {
			status, wait, health, closeReason = CommitmentStatusOpen, CommitmentWaitNone, CommitmentHealthHealthy, ""
		}
		nextAction = commitmentNextActionForProjection(status, wait)
	}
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
		verification.Evidence = strings.TrimSpace(verification.Evidence)
		verification.UnverifiedReason = strings.TrimSpace(verification.UnverifiedReason)
		evidenceAccepted := verification.Evidence != "" && verificationEvidenceAccepted(verification.EvidenceClass)
		if !evidenceAccepted {
			if verification.UnverifiedReason == "" {
				if verification.Evidence != "" {
					verification.UnverifiedReason = "completion evidence is unscoped or below host-evidence grade"
				} else {
					verification.UnverifiedReason = "run completed without host verification evidence"
				}
			}
		} else {
			verification.UnverifiedReason = ""
		}
		verificationJSON := commitmentVerificationJSON("run_receipt", verification, now.Unix())
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,next_action=?,blocker=CASE WHEN ?=1 THEN blocker ELSE ? END,active_run_id=CASE WHEN ?=1 THEN active_run_id ELSE '' END,verification_json=?,unverified_reason=?,completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, health, closeReason, nextAction, preservePausedInt, strings.TrimSpace(detail), preservePausedInt, verificationJSON, strings.TrimSpace(verification.UnverifiedReason), completedAt, completedAt, closedAt, closedAt, now.Unix(), l.CommitmentID, epoch)
	} else {
		unverifiedReason := strings.TrimSpace(verification.UnverifiedReason)
		if unverifiedReason == "" && strings.TrimSpace(taskOutcome) == TaskOutcomeUnverified {
			if d := strings.TrimSpace(detail); d != "" {
				unverifiedReason = d
			} else {
				unverifiedReason = "task outcome unverified"
			}
		}
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,next_action=?,open_question=CASE WHEN ?='timer' THEN '' ELSE open_question END,blocker=CASE WHEN ?=1 THEN blocker ELSE ? END,active_run_id=CASE WHEN ?=1 THEN active_run_id ELSE '' END,unverified_reason=?,completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=?`, status, wait, health, closeReason, nextAction, wait, preservePausedInt, strings.TrimSpace(detail), preservePausedInt, unverifiedReason, completedAt, completedAt, closedAt, closedAt, now.Unix(), l.CommitmentID, epoch)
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
		if strings.TrimSpace(verification.Evidence) == "" || !verificationEvidenceAccepted(verification.EvidenceClass) {
			verificationType = "verification_missing"
		}
		verificationPayload := commitmentVerificationJSON("run_receipt", verification, now.Unix())
		if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, verificationType, "verifier", verificationPayload, now); err != nil {
			return err
		}
	}
	if missedRequirementCount > 0 {
		payload := `{"run_id":` + quoteJSON(l.RunID) + `,"missed_count":` + fmt.Sprintf("%d", missedRequirementCount) + `}`
		if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, "requirement_followup_scheduled", "maclawsrv", payload, now); err != nil {
			return err
		}
		fireKey := l.CommitmentID + ":missed-requirement:" + l.RunID
		wakePayload := `{"kind":"missed_requirement","run_id":` + quoteJSON(l.RunID) + `,"missed_count":` + fmt.Sprintf("%d", missedRequirementCount) + `}`
		if _, err := tx.ExecContext(ctx, `INSERT INTO wakeups(id,commitment_id,fire_key,wake_at,reason,payload_json,status,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(fire_key) DO UPDATE SET wake_at=excluded.wake_at,reason=excluded.reason,payload_json=excluded.payload_json,status='pending',claimed_by='',claimed_at=0,fired_at=0`, NewID("wake"), l.CommitmentID, fireKey, now.Unix(), "open_recovery", wakePayload, "pending", now.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetCommitmentWait moves a parked duty to another wait.
//
// The wait reason names who the duty is waiting for. A duty parked on a
// machine waits for the machine, and a machine can be checked without the
// person; a duty parked on a person waits for their words. The two must not
// be confused: a duty that waits for a machine but is filed as a person
// wait can only be woken by a human message (2026-12-13: the Mac mini
// training sat on 「waiting for your answer」 while the machine it needed
// came back on its own and nobody looked).
func (s *SQLiteStore) SetCommitmentWait(ctx context.Context, commitmentID string, epoch int, wait, nextAction, question string) error {
	wait = strings.TrimSpace(wait)
	return withSQLiteBusyRetry(ctx, func() error {
		// Moving to another wait always clears the previous question's
		// answer policy in the same statement: a lingering default must
		// never fire on a machine wait, a fallback person wait, or a later
		// question, and a failure between two statements would leave it
		// half-applied.
		res, err := s.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,next_action=?,open_question=?,answer_requirement=?,default_answer='',default_apply_at=0,updated_at=? WHERE id=? AND execution_epoch=?`,
			CommitmentStatusWaiting, wait, nextAction, strings.TrimSpace(question), AnswerRequirementRequired, time.Now().UTC().Unix(), commitmentID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrStaleCommitmentEpoch
		}
		return nil
	})
}

// SetCommitmentOpenQuestion records the question a commitment is waiting on.
//
// The question is the one thing the decision model cannot invent. Without it
// the classifier reads only "waiting for your answer" and has to guess what
// the answer is for, so a reply to that question looks like a new job
// (2026-12-13: the person answered 「已经在电脑 前面了」 and got a task
// named after their own answer while the duty they answered waited).
//
// The write is epoch-fenced like every other projection write: a stale
// executor must not put its question on a duty another attempt took over.
func (s *SQLiteStore) SetCommitmentOpenQuestion(ctx context.Context, commitmentID string, epoch int, question string) error {
	question = strings.TrimSpace(question)
	return withSQLiteBusyRetry(ctx, func() error {
		res, err := s.db.ExecContext(ctx, `UPDATE commitments SET open_question=? WHERE id=? AND execution_epoch=?`, question, commitmentID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrStaleCommitmentEpoch
		}
		return nil
	})
}

// SetCommitmentAnswerPolicy records the waiting contract of a person wait.
// A wait that is not defaultable clears its default and apply time, so a
// stale default can never fire on a later wait for a different question.
func (s *SQLiteStore) SetCommitmentAnswerPolicy(ctx context.Context, commitmentID string, epoch int, requirement, defaultAnswer string, applyAt time.Time) error {
	requirement = AnswerRequirementOrDefault(requirement)
	defaultAnswer = strings.TrimSpace(defaultAnswer)
	if requirement != AnswerRequirementDefaultable {
		defaultAnswer = ""
		applyAt = time.Time{}
	}
	return withSQLiteBusyRetry(ctx, func() error {
		res, err := s.db.ExecContext(ctx, `UPDATE commitments SET answer_requirement=?,default_answer=?,default_apply_at=? WHERE id=? AND execution_epoch=?`,
			requirement, defaultAnswer, unixOrZero(applyAt), commitmentID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrStaleCommitmentEpoch
		}
		return nil
	})
}

// SetCommitmentDefaultApplyAt records when an unanswered defaultable
// question will be answered by the host. It is epoch-fenced like every other
// projection write so a stale executor cannot move the deadline.
func (s *SQLiteStore) SetCommitmentDefaultApplyAt(ctx context.Context, commitmentID string, epoch int, applyAt time.Time) error {
	return withSQLiteBusyRetry(ctx, func() error {
		res, err := s.db.ExecContext(ctx, `UPDATE commitments SET default_apply_at=? WHERE id=? AND execution_epoch=?`, unixOrZero(applyAt), commitmentID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrStaleCommitmentEpoch
		}
		return nil
	})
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
		// RunStatusPaused is the execution status for a turn that stopped to
		// wait for the person (a question, missing input, or a blocked decision).
		// It is not the same control-plane fact as an explicit user_pause command;
		// that command is projected separately through SetCommitmentUserPause.
		if strings.TrimSpace(taskOutcome) == TaskOutcomeRunning {
			return CommitmentStatusWaiting, CommitmentWaitExternalJob, CommitmentHealthHealthy, ""
		}
		return CommitmentStatusWaiting, CommitmentWaitUserInput, CommitmentHealthHealthy, ""
	case string(RunStatusCancelled):
		return CommitmentStatusClosed, CommitmentWaitNone, CommitmentHealthHealthy, "cancelled"
	case string(RunStatusInterrupted):
		return CommitmentStatusWaiting, CommitmentWaitWorkerOffline, CommitmentHealthUnknown, ""
	default:
		return CommitmentStatusWaiting, CommitmentWaitManualReview, CommitmentHealthDegraded, ""
	}
}

// commitmentNextActionForProjection names what the duty is waiting for.
//
// The creation-time placeholder ("awaiting execution") must not survive into
// a row that is parked on a person: the task list then showed 等待回复 next to
// "awaiting execution", two lines that contradict each other. A wait reason
// names exactly one thing it waits for, and the line says that.
func commitmentNextActionForProjection(status, wait string) string {
	switch strings.TrimSpace(status) {
	case CommitmentStatusCompleted, CommitmentStatusClosed:
		return ""
	case CommitmentStatusInProgress:
		return "running"
	case CommitmentStatusVerifying:
		return "verifying the result"
	case CommitmentStatusWaiting:
		switch strings.TrimSpace(wait) {
		case CommitmentWaitUserInput:
			return "waiting for your answer"
		case CommitmentWaitRecheck:
			return "waiting for the machine to come back"
		case CommitmentWaitManualReview:
			return "waiting for manual review"
		case CommitmentWaitUserPause:
			return "paused by you"
		case CommitmentWaitExternalJob:
			return "waiting for the external job"
		case CommitmentWaitTimer:
			return "waiting for the next scheduled timer"
		case CommitmentWaitResource:
			return "waiting for execution resource"
		case CommitmentWaitWorkerOffline:
			return "waiting for the worker to come back"
		}
	}
	return commitmentNextActionAwaitingExecution
}

// RepairStaleNextAction rewrites the line of a duty that is parked on
// something but still carries the creation-time placeholder. A row written
// by an older build kept "awaiting execution" until its next projection,
// so the task list showed the wait and that placeholder at the same time.
//
// Only rows whose line contradicts the projection of their own status and
// wait reason are touched, and updated_at is left alone: the repair changes
// what the row says, not when it was last worked on. It is idempotent, so
// running it again repairs nothing and changes nothing.
func (s *SQLiteStore) RepairStaleNextAction(ctx context.Context) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,wait_reason FROM commitments WHERE status=? AND next_action=?`, CommitmentStatusWaiting, commitmentNextActionAwaitingExecution)
	if err != nil {
		return 0, err
	}
	type parked struct {
		id   string
		wait string
	}
	targets := []parked{}
	for rows.Next() {
		var p parked
		if err := rows.Scan(&p.id, &p.wait); err != nil {
			rows.Close()
			return 0, err
		}
		targets = append(targets, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	repaired := 0
	for _, p := range targets {
		next := commitmentNextActionForProjection(CommitmentStatusWaiting, p.wait)
		if next == commitmentNextActionAwaitingExecution {
			continue
		}
		res, err := tx.ExecContext(ctx, `UPDATE commitments SET next_action=? WHERE id=? AND status=? AND next_action=?`, next, p.id, CommitmentStatusWaiting, commitmentNextActionAwaitingExecution)
		if err != nil {
			return repaired, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			repaired += int(n)
		}
	}
	if err := tx.Commit(); err != nil {
		return repaired, err
	}
	return repaired, nil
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

// commitmentRequirementIDForContent is the stable idempotency identity shared
// by intake and live-run supplement delivery. The live supplement id remains
// per-run evidence of delivery; this id is the requirement itself.
func commitmentRequirementIDForContent(content string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(content)))
	return "req-" + fmt.Sprintf("%x", sum[:8])
}

func commitmentRequirementExistsInTx(ctx context.Context, tx *sql.Tx, commitmentID, requirementID string) (bool, error) {
	if strings.TrimSpace(requirementID) == "" {
		return false, fmt.Errorf("requirement id is required")
	}
	var n int
	needle := `"requirement_id":` + quoteJSON(requirementID)
	err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='requirement_added' AND payload_json LIKE ?`, commitmentID, "%"+needle+"%").Scan(&n)
	return n > 0, err
}

// AppendCommitmentRequirement durably attaches a user supplement to the
// commitment's current requirement version. The in-memory run queue is only a
// delivery mechanism for the live executor; this row is the control-plane fact
// recovery uses after a crash. applyMode is immediate, safe_point, next_phase,
// or manual_review.
func (s *SQLiteStore) AppendCommitmentRequirement(ctx context.Context, commitmentID, requirementID, content, applyMode string) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.appendCommitmentRequirementOnce(ctx, commitmentID, requirementID, content, applyMode)
	})
}

func (s *SQLiteStore) appendCommitmentRequirementOnce(ctx context.Context, commitmentID, requirementID, content, applyMode string) error {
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
	var acceptance string
	err = tx.QueryRowContext(ctx, `SELECT current_spec,spec_version,execution_epoch,acceptance_criteria_json FROM commitments WHERE id=?`, commitmentID).Scan(&spec, &version, &epoch, &acceptance)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	exists, err := commitmentRequirementExistsInTx(ctx, tx, commitmentID, requirementID)
	if err != nil {
		return err
	}
	if exists {
		// Requirement identity is idempotent even when the same words arrive once
		// through intake and once through live-run delivery.
		return nil
	}
	version++
	addition := fmt.Sprintf("\n\n补充要求 v%d（%s）：%s", version, applyMode, content)
	spec = strings.TrimSpace(spec + addition)
	if r := []rune(spec); len(r) > 8000 {
		spec = string(r[len(r)-8000:])
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET current_spec=?,spec_version=?,acceptance_criteria_json=?,last_progress_at=?,updated_at=? WHERE id=?`, spec, version, appendCommitmentAcceptanceCriterion(acceptance, content), now.Unix(), now.Unix(), commitmentID)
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
	out := make([]Wakeup, 0, len(ids))
	if len(ids) > 0 {
		claimStmt, err := tx.PrepareContext(ctx, `UPDATE wakeups SET status='claimed',claimed_by=?,claimed_at=? WHERE id=? AND status='pending'`)
		if err != nil {
			return nil, err
		}
		defer claimStmt.Close()
		selectStmt, err := tx.PrepareContext(ctx, selectWakeupSQL+` WHERE id=?`)
		if err != nil {
			return nil, err
		}
		defer selectStmt.Close()
		nowUnix := now.Unix()
		for _, id := range ids {
			res, err := claimStmt.ExecContext(ctx, workerID, nowUnix, id)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				continue
			}
			w, err := scanWakeup(selectStmt.QueryRowContext(ctx, id))
			if err != nil {
				return nil, err
			}
			out = append(out, w)
		}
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
	return withSQLiteBusyRetry(ctx, func() error {
		return s.recordCommitmentVerificationOnce(ctx, commitmentID, epoch, evidence, source, unverifiedReason)
	})
}

func (s *SQLiteStore) recordCommitmentVerificationOnce(ctx context.Context, commitmentID string, epoch int, evidence, source, unverifiedReason string) error {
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
	return s.ProjectRecoveredRunOutcomeWithVerification(ctx, commitmentID, epoch, outcome, taskOutcome, detail, CommitmentVerificationInput{})
}

// ProjectRecoveredRunOutcomeWithVerification is the evidence-aware recovery
// projection. A process interruption can happen after the required effect was
// already delivered but before the worker could write its final receipt; when
// the caller supplies accepted host evidence for task_outcome=done, the
// commitment is completed even though the run process itself is marked failed.
// Without evidence the ordinary outcome mapping remains authoritative.
func (s *SQLiteStore) ProjectRecoveredRunOutcomeWithVerification(ctx context.Context, commitmentID string, epoch int, outcome, taskOutcome, detail string, verification CommitmentVerificationInput) error {
	now := time.Now().UTC()
	status, wait, health, closeReason := commitmentProjectionForRunOutcome(outcome, taskOutcome)
	if ScheduleTaskIDFromCommitmentID(commitmentID) != "" &&
		status == CommitmentStatusWaiting && wait == CommitmentWaitUserInput &&
		strings.ToLower(strings.TrimSpace(taskOutcome)) != TaskOutcomeAwaitingUser {
		wait = CommitmentWaitTimer
	}
	nextAction := commitmentNextActionForProjection(status, wait)
	verifiedCompletion := strings.TrimSpace(taskOutcome) == TaskOutcomeDone &&
		verificationEvidenceAccepted(verification.EvidenceClass) && strings.TrimSpace(verification.Evidence) != "" &&
		strings.TrimSpace(verification.AcceptanceScope) != "criterion_uncovered"
	if verifiedCompletion {
		status, wait, health, closeReason = CommitmentStatusCompleted, CommitmentWaitNone, CommitmentHealthHealthy, ""
	}
	nextAction = commitmentNextActionForProjection(status, wait)
	completedAt, closedAt := int64(0), int64(0)
	if status == CommitmentStatusCompleted {
		completedAt = now.Unix()
	}
	if status == CommitmentStatusClosed {
		closedAt = now.Unix()
	}
	writeVerification := verifiedCompletion
	verificationJSON := ""
	unverifiedReason := ""
	if writeVerification {
		verificationJSON = commitmentVerificationJSON("recovery_receipt", verification, now.Unix())
		unverifiedReason = strings.TrimSpace(verification.UnverifiedReason)
	}
	writeVerificationInt := 0
	if writeVerification {
		writeVerificationInt = 1
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,next_action=?,open_question=CASE WHEN ?='timer' THEN '' ELSE open_question END,blocker=?,active_run_id='',verification_json=CASE WHEN ?=1 THEN ? ELSE verification_json END,unverified_reason=CASE WHEN ?=1 THEN ? ELSE unverified_reason END,completed_at=CASE WHEN ?=0 THEN completed_at ELSE ? END,closed_at=CASE WHEN ?=0 THEN closed_at ELSE ? END,updated_at=? WHERE id=? AND execution_epoch=? AND status NOT IN ('completed','closed')`, status, wait, health, closeReason, nextAction, wait, strings.TrimSpace(detail), writeVerificationInt, verificationJSON, writeVerificationInt, unverifiedReason, completedAt, completedAt, closedAt, closedAt, now.Unix(), commitmentID, epoch)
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
	if writeVerification {
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "verification_passed", "verifier", verificationJSON, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReopenExpiredExecutionLease reactivates the newest expired lease of a run
// whose executor is still finishing. A finished duty must reach a terminal
// state: without a projection the commitment stays open forever, its row never
// leaves the bot's task list, and the forward-path scan re-runs work that
// already completed. The join on the commitment's current epoch keeps a
// takeover safe: a duty another attempt owns already moved to a newer epoch,
// and a stale receipt must not close it.
func (s *SQLiteStore) ReopenExpiredExecutionLease(ctx context.Context, runID string, ttl time.Duration) (bool, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	now := time.Now().UTC()
	reopened := false
	err := withSQLiteBusyRetry(ctx, func() error {
		reopened = false
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var leaseID string
		var epoch int
		err = tx.QueryRowContext(ctx, `SELECT wl.lease_id, wl.execution_epoch FROM worker_leases wl JOIN commitments c ON c.id=wl.commitment_id WHERE wl.run_id=? AND wl.status='expired' AND wl.execution_epoch=c.execution_epoch AND c.status NOT IN ('completed','closed') ORDER BY wl.created_at DESC LIMIT 1`, runID).Scan(&leaseID, &epoch)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='active',heartbeat_at=?,expires_at=? WHERE lease_id=? AND execution_epoch=? AND status='expired'`, now.Unix(), now.Add(ttl).Unix(), leaseID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		reopened = true
		return tx.Commit()
	})
	if err != nil {
		return false, err
	}
	return reopened, nil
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

// HasOpenWakeupWithFireKey reports whether this exact wakeup edge is already
// pending or claimed. Re-planning compares the edge identity instead of only
// the reason: a new question gets a new deadline and therefore a new edge,
// while re-planning the same edge must not duplicate it.
func (s *SQLiteStore) HasOpenWakeupWithFireKey(ctx context.Context, commitmentID, reason, fireKey string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=? AND fire_key=? AND status IN ('pending','claimed')`, commitmentID, reason, fireKey).Scan(&n)
	return n > 0, err
}

// SupersedeOpenWakeups retires every open wakeup of the reason whose fire key
// differs from keepFireKey. A timer that belonged to an earlier question or
// deadline must not stay claimable after the wait moved on. The handlers still
// re-check their payload against the live row, so this is only the first line
// of defense.
func (s *SQLiteStore) SupersedeOpenWakeups(ctx context.Context, commitmentID, reason, keepFireKey string) error {
	return withSQLiteBusyRetry(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `UPDATE wakeups SET status='superseded',fired_at=? WHERE commitment_id=? AND reason=? AND status IN ('pending','claimed') AND fire_key<>?`, time.Now().UTC().Unix(), commitmentID, reason, keepFireKey)
		return err
	})
}

// ListCommitmentsMissingForwardPath finds non-terminal duties that have no
// live execution owner and no live durable wakeup. Those rows are the exact
// shape of a forgotten task: nothing in the system will ever look at them again.
// User-paused work is deliberate operator state. Calendar timers are
// excluded here because the host scheduler owns their occurrence payload.
//
// A wakeup that is due but was never claimed, or a claim whose lease expired,
// is not a forward edge: the duty would wait on a delivery that can no longer
// happen. Those rows are reported here so the periodic scan re-arms the edge
// the commitment actually needs instead of leaving the row behind forever.
func (s *SQLiteStore) ListCommitmentsMissingForwardPath(ctx context.Context, now time.Time, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE status IN ('open','in_progress','waiting') AND wait_reason NOT IN (?,?) AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=commitments.id AND wl.status='active' AND wl.expires_at>?) AND NOT EXISTS (SELECT 1 FROM wakeups w WHERE w.commitment_id=commitments.id AND w.status IN ('pending','claimed') AND ((w.status='claimed' AND w.claimed_at>?) OR (w.status='pending' AND w.wake_at>?))) ORDER BY updated_at ASC LIMIT ?`, CommitmentWaitUserPause, CommitmentWaitTimer, now.UTC().Unix(), now.UTC().Add(-commitmentWakeupClaimTTL).Unix(), now.UTC().Add(-commitmentWakeupClaimTTL).Unix(), limit)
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

// ListExpiredWaitingCommitments finds duties whose person-facing wait has
// already exceeded the bounded window, even when a legacy reminder wakeup is
// not due yet. The periodic scan must enforce the bound itself; otherwise an
// already-expired duty can sit for one more whole reminder interval after an
// upgrade.
func (s *SQLiteStore) ListExpiredWaitingCommitments(ctx context.Context, cutoff, now time.Time, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE status='waiting' AND wait_reason IN (?,?) AND (CASE WHEN updated_at>0 THEN updated_at ELSE created_at END)<=? AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=commitments.id AND wl.status='active' AND wl.expires_at>?) ORDER BY (CASE WHEN updated_at>0 THEN updated_at ELSE created_at END) ASC LIMIT ?`, CommitmentWaitUserInput, CommitmentWaitManualReview, cutoff.UTC().Unix(), now.UTC().Unix(), limit)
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

// ListExpiredExternalJobCommitments finds duties that wait on an external
// job that nothing will ever report on again. The person-facing waits are
// bounded by commitmentWaitingCloseAfter; an external job must be bounded too,
// or its row stays in the bot's task list forever.
//
// The recovery scan edges do not count as evidence that someone will report:
// the scan re-arms them for every duty it sees, so counting them would make
// the bound unreachable. A job that is still watched keeps a live job-attached
// edge (a ":longjob:" wakeup), and a job watch refreshed within
// commitmentExternalJobEdgeGrace counts as alive as well — that keeps a
// restart from closing a duty whose job is still running.
func (s *SQLiteStore) ListExpiredExternalJobCommitments(ctx context.Context, cutoff, now time.Time, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE status='waiting' AND wait_reason=? AND (CASE WHEN updated_at>0 THEN updated_at ELSE created_at END)<=? AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=commitments.id AND wl.status='active' AND wl.expires_at>?) AND NOT EXISTS (SELECT 1 FROM wakeups w WHERE w.commitment_id=commitments.id AND w.status IN ('pending','claimed') AND w.fire_key NOT LIKE commitments.id||':external-job-scan%' AND ((w.status='claimed' AND w.claimed_at>?) OR (w.status='pending' AND w.wake_at>?))) AND NOT EXISTS (SELECT 1 FROM wakeups w WHERE w.commitment_id=commitments.id AND w.fire_key LIKE commitments.id||':longjob:%' AND w.created_at>?) ORDER BY (CASE WHEN updated_at>0 THEN updated_at ELSE created_at END) ASC LIMIT ?`, CommitmentWaitExternalJob, cutoff.UTC().Unix(), now.UTC().Unix(), now.UTC().Add(-commitmentWakeupClaimTTL).Unix(), now.UTC().Add(-commitmentWakeupClaimTTL).Unix(), now.UTC().Add(-commitmentExternalJobEdgeGrace).Unix(), limit)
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

// CloseCommitmentUnrecoverable closes a duty when its external execution
// boundary is gone and there is no safe automatic continuation. Unlike user
// cancellation this records failed_unrecoverable so the task list explains
// that the system lost the ability to finish it.
func (s *SQLiteStore) CloseCommitmentUnrecoverable(ctx context.Context, commitmentID, actor, detail string, notices ...NotificationOutbox) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.closeCommitmentTerminalOnce(ctx, commitmentID, actor, "failed_unrecoverable", "closed_unrecoverable", detail, firstCommitmentCloseNotice(notices))
	})
}

// CloseCommitmentExpiredWaiting ends a duty that waited for a person beyond
// the bounded wait window. It is not an execution crash and must not be
// labelled as one in the task list.
func (s *SQLiteStore) CloseCommitmentExpiredWaiting(ctx context.Context, commitmentID, actor, detail string, notices ...NotificationOutbox) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.closeCommitmentTerminalOnce(ctx, commitmentID, actor, "expired_waiting", "closed_expired_waiting", detail, firstCommitmentCloseNotice(notices))
	})
}

func firstCommitmentCloseNotice(notices []NotificationOutbox) *NotificationOutbox {
	if len(notices) == 0 {
		return nil
	}
	n := notices[0]
	return &n
}

func (s *SQLiteStore) closeCommitmentTerminalOnce(ctx context.Context, commitmentID, actor, closeReason, eventType, detail string, notice *NotificationOutbox) error {
	now := time.Now().UTC()
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = "external execution state is no longer recoverable"
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "maclawsrv"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, existingCloseReason string
	var epoch int
	err = tx.QueryRowContext(ctx, `SELECT status,close_reason,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &existingCloseReason, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return nil
	}
	var activeLeases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM worker_leases WHERE commitment_id=? AND status='active' AND expires_at>?`, commitmentID, now.Unix()).Scan(&activeLeases); err != nil {
		return err
	}
	if activeLeases > 0 {
		// A live owner is stronger evidence than the dead-end signal that asked
		// for this close. Let the owner finish (or the lease expire) instead of
		// cancelling real work underneath a stale wakeup/reconciliation row.
		return ErrCommitmentLeaseHeld
	}
	if notice != nil {
		// The user-facing close notice and the terminal projection are one
		// transaction. Queueing first can falsely announce a close that a live
		// lease vetoes; queueing after commit can lose the notice in a crash.
		if strings.TrimSpace(notice.ID) == "" {
			notice.ID = NewID("notice")
		}
		status := notice.Status
		if status == "" {
			status = "pending"
		}
		createdAt := notice.CreatedAt
		if createdAt.IsZero() {
			createdAt = now
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO notification_outbox(id,commitment_id,tenant_id,user_id,bot_id,kind,body,payload_json,status,attempts,next_retry_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, notice.ID, notice.CommitmentID, notice.TenantID, notice.UserID, notice.BotID, notice.Kind, notice.Body, jsonOr(notice.Payload, "{}"), status, notice.Attempts, unixOrZero(notice.NextRetryAt), createdAt.Unix())
		if err != nil && !sqliteUniqueViolation(err) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='cancelled',expires_at=? WHERE commitment_id=? AND status='active'`, now.Unix(), commitmentID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason=?,blocker=?,active_run_id='',closed_at=?,updated_at=? WHERE id=?`, CommitmentStatusClosed, CommitmentWaitNone, CommitmentHealthLost, closeReason, detail, now.Unix(), now.Unix(), commitmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrCommitmentNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wakeups SET status='cancelled',fired_at=? WHERE commitment_id=? AND status IN ('pending','claimed')`, now.Unix(), commitmentID); err != nil {
		return err
	}
	payload := `{"detail":` + quoteJSON(detail) + `}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, eventType, actor, payload, now); err != nil {
		return err
	}
	return tx.Commit()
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
	return withSQLiteBusyRetry(ctx, func() error { return s.setCommitmentUserPauseOnce(ctx, leaseID, epoch, paused, reason) })
}

func (s *SQLiteStore) setCommitmentUserPauseOnce(ctx context.Context, leaseID string, epoch int, paused bool, reason string) error {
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
	var currentStatus, currentWait, currentBlocker string
	if err := tx.QueryRowContext(ctx, `SELECT status,wait_reason,blocker FROM commitments WHERE id=?`, l.CommitmentID).Scan(&currentStatus, &currentWait, &currentBlocker); err != nil {
		return err
	}
	// Pause/resume commands are idempotent control operations. In particular
	// PauseCommitment writes the durable projection before entering the
	// in-process gate, and PauseRun then repeats the same projection as a
	// best-effort fallback; the second write must not create a duplicate event.
	if currentStatus == status && currentWait == wait && strings.TrimSpace(currentBlocker) == strings.TrimSpace(reason) {
		return nil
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

type commitmentPauseRestore struct {
	PreviousStatus  string `json:"previous_status"`
	PreviousWait    string `json:"previous_wait_reason"`
	PreviousBlocker string `json:"previous_blocker"`
	RestoredStatus  string `json:"restored_status,omitempty"`
	RestoredWait    string `json:"restored_wait_reason,omitempty"`
	RestoredBlocker string `json:"restored_blocker,omitempty"`
}

// SetCommitmentUserPauseControl projects an explicit pause for a commitment
// that has no live execution gate: it may be waiting only on a durable timer or
// an external job. The previous wait is stored in the user_paused event so a
// later resume can restore the same responsibility instead of turning it into
// a generic in-progress task. The commitment epoch is still fenced: a racing
// execution takeover invalidates the control write.
func (s *SQLiteStore) SetCommitmentUserPauseControl(ctx context.Context, commitmentID string, epoch int, paused bool, reason string) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.setCommitmentUserPauseControlOnce(ctx, commitmentID, epoch, paused, reason)
	})
}

func (s *SQLiteStore) setCommitmentUserPauseControlOnce(ctx context.Context, commitmentID string, epoch int, paused bool, reason string) error {
	now := time.Now().UTC()
	reason = strings.TrimSpace(reason)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, wait, blocker string
	var currentEpoch int
	err = tx.QueryRowContext(ctx, `SELECT status,wait_reason,blocker,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &wait, &blocker, &currentEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if currentEpoch != epoch {
		return ErrStaleCommitmentEpoch
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return ErrCommitmentNotFound
	}
	if paused {
		if status == CommitmentStatusWaiting && wait == CommitmentWaitUserPause {
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,blocker=?,updated_at=? WHERE id=? AND execution_epoch=?`, CommitmentStatusWaiting, CommitmentWaitUserPause, reason, now.Unix(), commitmentID, epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrStaleCommitmentEpoch
		}
		payload := `{"previous_status":` + quoteJSON(status) + `,"previous_wait_reason":` + quoteJSON(wait) + `,"previous_blocker":` + quoteJSON(blocker) + `,"control_plane":true}`
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "user_paused", "user", payload, now); err != nil {
			return err
		}
		return tx.Commit()
	}

	if status != CommitmentStatusWaiting || wait != CommitmentWaitUserPause {
		return nil
	}
	restoreStatus, restoreWait, restoreBlocker := CommitmentStatusInProgress, CommitmentWaitNone, ""
	var payloadText string
	err = tx.QueryRowContext(ctx, `SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='user_paused' ORDER BY created_at DESC,rowid DESC LIMIT 1`, commitmentID).Scan(&payloadText)
	if err == nil {
		var restore commitmentPauseRestore
		if json.Unmarshal([]byte(payloadText), &restore) == nil {
			if restore.PreviousStatus != "" {
				restoreStatus = restore.PreviousStatus
			}
			if restore.PreviousWait != "" {
				restoreWait = restore.PreviousWait
			}
			restoreBlocker = strings.TrimSpace(restore.PreviousBlocker)
		}
	}
	if restoreWait == CommitmentWaitUserPause {
		restoreStatus, restoreWait = CommitmentStatusInProgress, CommitmentWaitNone
	}
	// The durable wakeup set is stronger evidence than the pause event when the
	// pause raced a terminal run projection. If an external-job check survived,
	// resume returns to waiting on that job rather than pretending a local run
	// is active. Open-recovery wakeups similarly mean the first attempt never
	// started and the commitment remains open.
	var externalWakes, openWakes int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason='external_job' AND status IN ('pending','claimed')`, commitmentID).Scan(&externalWakes)
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason='open_recovery' AND status IN ('pending','claimed')`, commitmentID).Scan(&openWakes)
	switch {
	case externalWakes > 0:
		restoreStatus, restoreWait = CommitmentStatusWaiting, CommitmentWaitExternalJob
	case openWakes > 0 && restoreStatus != CommitmentStatusWaiting:
		restoreStatus, restoreWait = CommitmentStatusOpen, CommitmentWaitNone
	}
	if restoreStatus == CommitmentStatusCompleted || restoreStatus == CommitmentStatusClosed {
		restoreStatus, restoreWait = CommitmentStatusInProgress, CommitmentWaitNone
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,blocker=?,updated_at=? WHERE id=? AND execution_epoch=? AND status=? AND wait_reason=?`, restoreStatus, restoreWait, restoreBlocker, now.Unix(), commitmentID, epoch, CommitmentStatusWaiting, CommitmentWaitUserPause)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleCommitmentEpoch
	}
	payload := `{"control_plane":true,"restored_status":` + quoteJSON(restoreStatus) + `,"restored_wait_reason":` + quoteJSON(restoreWait) + `}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "user_resumed", "user", payload, now); err != nil {
		return err
	}
	return tx.Commit()
}

// WakePendingCommitmentWakeups pulls a paused commitment's dormant durable
// wakeups forward after resume. Claimed rows are deliberately untouched: the
// worker currently holding one owns the decision to fire or retry it, and
// duplicating that claim could repeat an external inspection side effect.
func (s *SQLiteStore) WakePendingCommitmentWakeups(ctx context.Context, commitmentID string, wakeAt time.Time) (int64, error) {
	if wakeAt.IsZero() {
		wakeAt = time.Now().UTC()
	}
	// schedule_timer rows are excluded: pulling a calendar occurrence to now
	// would fire it ahead of its wall-clock slot. A resumed timer keeps its
	// original due time, and the resume path re-plans the next future slot
	// when the missed ones were already consumed while paused.
	res, err := s.db.ExecContext(ctx, `UPDATE wakeups SET wake_at=? WHERE commitment_id=? AND status='pending' AND reason<>'schedule_timer'`, wakeAt.Unix(), strings.TrimSpace(commitmentID))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// MarkCommitmentUserResumeRequested atomically moves a durable user pause into
// the resume-in-progress projection. The conditional update is the singleflight
// boundary for concurrent resume clicks: only the caller that transitions the
// waiting/user_pause row may start the restart continuation.
func (s *SQLiteStore) MarkCommitmentUserResumeRequested(ctx context.Context, commitmentID string, epoch int) (bool, error) {
	var transitioned bool
	err := withSQLiteBusyRetry(ctx, func() error {
		now := time.Now().UTC()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,blocker='',updated_at=? WHERE id=? AND execution_epoch=? AND status=? AND wait_reason=?`, CommitmentStatusInProgress, CommitmentWaitNone, now.Unix(), commitmentID, epoch, CommitmentStatusWaiting, CommitmentWaitUserPause)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			transitioned = false
			return nil
		}
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "user_resume_requested", "user", `{"source":"commitment_resume"}`, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		transitioned = true
		return nil
	})
	return transitioned, err
}

// SetCommitmentResourceWait projects a run's resource queue state without
// changing its lifecycle status. The worker lease is still active; the run is
// executing but temporarily behind a screen, memory, or comparable local
// resource. The projection is epoch-fenced so a stale waiter cannot overwrite
// a newer recovery attempt.
func (s *SQLiteStore) SetCommitmentResourceWait(ctx context.Context, leaseID string, epoch int, waiting bool, detail string) error {
	return withSQLiteBusyRetry(ctx, func() error { return s.setCommitmentResourceWaitOnce(ctx, leaseID, epoch, waiting, detail) })
}

func (s *SQLiteStore) setCommitmentResourceWaitOnce(ctx context.Context, leaseID string, epoch int, waiting bool, detail string) error {
	now := time.Now().UTC()
	detail = strings.TrimSpace(detail)
	if len(detail) > 240 {
		detail = detail[:240]
	}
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
	var res sql.Result
	eventType := ""
	if waiting {
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET wait_reason=?,blocker=?,next_action=?,updated_at=? WHERE id=? AND execution_epoch=? AND status IN ('open','in_progress','waiting') AND wait_reason IN ('none','resource')`, CommitmentWaitResource, detail, "waiting for execution resource", now.Unix(), l.CommitmentID, epoch)
		eventType = "resource_wait_started"
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE commitments SET wait_reason=?,blocker='',next_action=?,updated_at=? WHERE id=? AND execution_epoch=? AND wait_reason=?`, CommitmentWaitNone, "continue execution", now.Unix(), l.CommitmentID, epoch, CommitmentWaitResource)
		eventType = "resource_wait_cleared"
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		payload := `{"run_id":` + quoteJSON(l.RunID) + `,"detail":` + quoteJSON(detail) + `}`
		if err := insertCommitmentEvent(ctx, tx, l.CommitmentID, epoch, eventType, "maclawsrv", payload, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type CommitmentMetricsSnapshot struct {
	CommitmentsCreatedTotal    int64 `json:"commitments_created_total"`
	IngressMessageRetriesTotal int64 `json:"ingress_message_retries_total"`
	OpenCommitments            int64 `json:"open_commitments"`
	InProgressCommitments      int64 `json:"in_progress_commitments"`
	WaitingCommitments         int64 `json:"waiting_commitments"`
	VerifyingCommitments       int64 `json:"verifying_commitments"`
	CompletedCommitments       int64 `json:"completed_commitments"`
	ClosedCommitments          int64 `json:"closed_commitments"`
	EvidencedCompletions       int64 `json:"evidenced_completions"`
	UnverifiedCompletions      int64 `json:"unverified_completions"`
	ForgottenOpenCommitments   int64 `json:"forgotten_open_commitments"`
	PendingWakeups             int64 `json:"pending_wakeups"`
	PendingNotifications       int64 `json:"pending_notifications"`
	FailedNotifications        int64 `json:"failed_notifications"`
	SentNotifications          int64 `json:"sent_notifications"`
	UnknownExecutionSteps      int64 `json:"unknown_execution_steps"`
	RequirementsAddedTotal     int64 `json:"requirements_added_total"`
	RecoveryStartedTotal       int64 `json:"recovery_started_total"`
	// Default-answer statistics: how many defaultable questions were
	// offered, how many defaults the host applied, how many it refused to
	// apply after the safety recheck, and the applied share of offered.
	DefaultableQuestionsOfferedTotal int64     `json:"defaultable_questions_offered_total"`
	DefaultAnswersAppliedTotal       int64     `json:"default_answers_applied_total"`
	DefaultAnswersSkippedTotal       int64     `json:"default_answers_skipped_total"`
	DefaultAnswerAppliedRate         float64   `json:"default_answer_applied_rate"`
	GeneratedAt                      time.Time `json:"generated_at"`
}

func scanCommitmentCount(ctx context.Context, db *sql.DB, query string, args ...any) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

func (s *SQLiteStore) ListCommitmentEvents(ctx context.Context, commitmentID string, limit int) ([]CommitmentEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,commitment_id,execution_epoch,type,actor,payload_json,created_at FROM commitment_events WHERE commitment_id=? ORDER BY created_at ASC,rowid ASC LIMIT ?`, strings.TrimSpace(commitmentID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommitmentEvent{}
	for rows.Next() {
		var ev CommitmentEvent
		var created int64
		if err := rows.Scan(&ev.ID, &ev.CommitmentID, &ev.ExecutionEpoch, &ev.Type, &ev.Actor, &ev.Payload, &created); err != nil {
			return nil, err
		}
		ev.CreatedAt = timeOrZero(created)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// CountCommitmentEvents counts the events of one type on a duty.
//
// The count is durable state: a duty that parked on a machine condition has
// to remember how many times it already checked, or every cycle starts the
// countdown again and the duty checks itself forever.
func (s *SQLiteStore) CountCommitmentEvents(ctx context.Context, commitmentID, typ string) (int, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?`, strings.TrimSpace(commitmentID), strings.TrimSpace(typ)).Scan(&n)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// CountCommitmentEventsSince counts events of typ for commitmentID recorded at
// or after since. Recurring schedule commitments live across days, so bounding
// per-occurrence retry checks to a rolling window prevents yesterday's outage
// from permanently exhausting today's recovery budget.
func (s *SQLiteStore) CountCommitmentEventsSince(ctx context.Context, commitmentID, typ string, since time.Time) (int, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=? AND created_at>=?`, strings.TrimSpace(commitmentID), strings.TrimSpace(typ), since.UTC().Unix()).Scan(&n)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// ListWaitingRecheckCommitmentsForUser returns commitments for (tenantID, userID)
// currently parked in waiting+recheck.
func (s *SQLiteStore) ListWaitingRecheckCommitmentsForUser(ctx context.Context, tenantID, userID string, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE tenant_id=? AND user_id=? AND status=? AND wait_reason=? ORDER BY updated_at DESC LIMIT ?`, strings.TrimSpace(tenantID), strings.TrimSpace(userID), CommitmentStatusWaiting, CommitmentWaitRecheck, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Commitment
	for rows.Next() {
		c, err := scanCommitment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// HasPendingConditionRecheckWakeup reports whether commitmentID has a pending
// blocker_recheck wakeup whose payload names conditionKind.
func (s *SQLiteStore) HasPendingConditionRecheckWakeup(ctx context.Context, commitmentID, conditionKind string) (bool, error) {
	conditionKind = strings.TrimSpace(conditionKind)
	if conditionKind == "" {
		return false, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'`, strings.TrimSpace(commitmentID), CommitmentBlockerRecheckReason)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		var p struct {
			ConditionKind string `json:"condition_kind"`
		}
		if err := json.Unmarshal([]byte(raw), &p); err == nil && strings.TrimSpace(p.ConditionKind) == conditionKind {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *SQLiteStore) ListCommitmentsForUser(ctx context.Context, tenantID, userID string, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` WHERE tenant_id=? AND user_id=? ORDER BY priority DESC,updated_at DESC LIMIT ?`, tenantID, userID, limit)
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

func (s *SQLiteStore) CommitmentMetricsSnapshot(ctx context.Context) (CommitmentMetricsSnapshot, error) {
	now := time.Now().UTC()
	out := CommitmentMetricsSnapshot{GeneratedAt: now}
	var err error
	if out.CommitmentsCreatedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments`); err != nil {
		return out, err
	}
	_ = s.db.QueryRowContext(ctx, `SELECT metric_value FROM commitment_metric_counters WHERE metric_key='ingress_message_retries_total'`).Scan(&out.IngressMessageRetriesTotal)
	if out.OpenCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusOpen); err != nil {
		return out, err
	}
	if out.InProgressCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusInProgress); err != nil {
		return out, err
	}
	if out.WaitingCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusWaiting); err != nil {
		return out, err
	}
	if out.VerifyingCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusVerifying); err != nil {
		return out, err
	}
	if out.CompletedCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusCompleted); err != nil {
		return out, err
	}
	if out.ClosedCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments WHERE status=?`, CommitmentStatusClosed); err != nil {
		return out, err
	}
	if out.ForgottenOpenCommitments, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitments c WHERE c.status IN ('open','in_progress','waiting','verifying') AND c.wait_reason NOT IN ('user_input','user_pause','manual_review') AND NOT EXISTS (SELECT 1 FROM worker_leases wl WHERE wl.commitment_id=c.id AND wl.status='active' AND wl.expires_at>?) AND NOT EXISTS (SELECT 1 FROM wakeups w WHERE w.commitment_id=c.id AND w.status IN ('pending','claimed'))`, now.Unix()); err != nil {
		return out, err
	}
	if out.PendingWakeups, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM wakeups WHERE status IN ('pending','claimed')`); err != nil {
		return out, err
	}
	if out.PendingNotifications, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM notification_outbox WHERE status='pending'`); err != nil {
		return out, err
	}
	if out.FailedNotifications, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM notification_outbox WHERE status='failed'`); err != nil {
		return out, err
	}
	if out.SentNotifications, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM notification_outbox WHERE status='sent'`); err != nil {
		return out, err
	}
	if out.UnknownExecutionSteps, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM execution_steps WHERE status='unknown'`); err != nil {
		return out, err
	}
	if out.RequirementsAddedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitment_events WHERE type='requirement_added'`); err != nil {
		return out, err
	}
	if out.RecoveryStartedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitment_events WHERE type='recovery_started'`); err != nil {
		return out, err
	}
	if out.DefaultableQuestionsOfferedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitment_events WHERE type=?`, commitmentEventAnswerDefaultOffered); err != nil {
		return out, err
	}
	if out.DefaultAnswersAppliedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitment_events WHERE type=?`, commitmentEventAnswerDefaultApplied); err != nil {
		return out, err
	}
	if out.DefaultAnswersSkippedTotal, err = scanCommitmentCount(ctx, s.db, `SELECT COUNT(1) FROM commitment_events WHERE type=?`, commitmentEventAnswerDefaultSkipped); err != nil {
		return out, err
	}
	if out.DefaultableQuestionsOfferedTotal > 0 {
		rate := float64(out.DefaultAnswersAppliedTotal) / float64(out.DefaultableQuestionsOfferedTotal)
		if rate > 1 {
			rate = 1
		}
		out.DefaultAnswerAppliedRate = rate
	}
	rows, err := s.db.QueryContext(ctx, `SELECT verification_json,unverified_reason FROM commitments WHERE status='completed'`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var verification, unverified string
		if err := rows.Scan(&verification, &unverified); err != nil {
			return out, err
		}
		var decoded struct {
			Evidence string `json:"evidence"`
		}
		_ = json.Unmarshal([]byte(verification), &decoded)
		if strings.TrimSpace(decoded.Evidence) != "" {
			out.EvidencedCompletions++
		} else if strings.TrimSpace(unverified) != "" {
			out.UnverifiedCompletions++
		}
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListCommitments(ctx context.Context, limit int) ([]Commitment, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, selectCommitmentSQL+` ORDER BY priority DESC,updated_at DESC LIMIT ?`, limit)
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

// CancelCommitment is the idempotent control-plane cancel command. Runtime
// cancellation is performed by the service layer first; this transaction then
// prevents any fenced executor that finishes later from reopening the duty.
func (s *SQLiteStore) CancelCommitment(ctx context.Context, commitmentID, actor, reason string) error {
	return withSQLiteBusyRetry(ctx, func() error { return s.cancelCommitmentOnce(ctx, commitmentID, actor, reason) })
}

func (s *SQLiteStore) cancelCommitmentOnce(ctx context.Context, commitmentID, actor, reason string) error {
	now := time.Now().UTC()
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "cancelled by user"
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "user"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, closeReason string
	var epoch int
	err = tx.QueryRowContext(ctx, `SELECT status,close_reason,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &closeReason, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if status == CommitmentStatusClosed && closeReason == "cancelled" {
		return nil
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='cancelled',expires_at=? WHERE commitment_id=? AND status='active'`, now.Unix(), commitmentID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,close_reason=?,blocker=?,active_run_id='',closed_at=?,updated_at=? WHERE id=?`, CommitmentStatusClosed, CommitmentWaitNone, "cancelled", reason, now.Unix(), now.Unix(), commitmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrCommitmentNotFound
	}
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "cancelled", actor, `{"reason":`+quoteJSON(reason)+`}`, now); err != nil {
		return err
	}
	return tx.Commit()
}

// CompleteCommitment is the idempotent control-plane command for a person
// confirming that a waiting or unverified commitment is done. Once confirmed,
// the commitment leaves the active task list and late execution cannot reopen it.
func (s *SQLiteStore) CompleteCommitment(ctx context.Context, commitmentID, actor, reason string) error {
	return withSQLiteBusyRetry(ctx, func() error { return s.completeCommitmentOnce(ctx, commitmentID, actor, reason) })
}

func (s *SQLiteStore) completeCommitmentOnce(ctx context.Context, commitmentID, actor, reason string) error {
	now := time.Now().UTC()
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "confirmed completed by user"
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "user"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	var epoch int
	err = tx.QueryRowContext(ctx, `SELECT status,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_leases SET status='finished',expires_at=? WHERE commitment_id=? AND status='active'`, now.Unix(), commitmentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wakeups SET status='cancelled',fired_at=? WHERE commitment_id=? AND status IN ('pending','claimed')`, now.Unix(), commitmentID); err != nil {
		return err
	}
	verificationJSON := commitmentVerificationJSON("user_confirm", CommitmentVerificationInput{
		Evidence:      reason,
		EvidenceClass: VerificationEvidenceHostObserved,
	}, now.Unix())
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,close_reason='',next_action='',open_question='',blocker='',active_run_id='',next_wake_at=0,wake_reason='',default_answer='',default_apply_at=0,verification_json=?,unverified_reason='',completed_at=?,updated_at=? WHERE id=?`, CommitmentStatusCompleted, CommitmentWaitNone, CommitmentHealthHealthy, verificationJSON, now.Unix(), now.Unix(), commitmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrCommitmentNotFound
	}
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "completed_by_user", actor, `{"reason":`+quoteJSON(reason)+`}`, now); err != nil {
		return err
	}
	return tx.Commit()
}

// ReprioritizeCommitment changes scheduling preference without changing the
// responsibility identity. Terminal commitments are left untouched so a stale
// queue action cannot rewrite completed history.
func (s *SQLiteStore) ReprioritizeCommitment(ctx context.Context, commitmentID string, priority int, actor string) error {
	return withSQLiteBusyRetry(ctx, func() error { return s.reprioritizeCommitmentOnce(ctx, commitmentID, priority, actor) })
}

func (s *SQLiteStore) reprioritizeCommitmentOnce(ctx context.Context, commitmentID string, priority int, actor string) error {
	now := time.Now().UTC()
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "user"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	var epoch, oldPriority int
	err = tx.QueryRowContext(ctx, `SELECT status,priority,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &oldPriority, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommitmentNotFound
	}
	if err != nil {
		return err
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return nil
	}
	if oldPriority == priority {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE commitments SET priority=?,updated_at=? WHERE id=?`, priority, now.Unix(), commitmentID); err != nil {
		return err
	}
	payload := `{"old_priority":` + fmt.Sprintf("%d", oldPriority) + `,"priority":` + fmt.Sprintf("%d", priority) + `}`
	if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "reprioritized", actor, payload, now); err != nil {
		return err
	}
	return tx.Commit()
}

// AnswerCommitmentQuestion records that the user supplied the missing input.
// It clears only question-driven waits; an explicit user pause stays paused
// until the separate resume command/projects it back to execution.
func (s *SQLiteStore) AnswerCommitmentQuestion(ctx context.Context, commitmentID, messageID, answer string) error {
	_, err := s.AnswerCommitmentQuestionWithTransition(ctx, commitmentID, messageID, answer)
	return err
}

// AnswerCommitmentQuestionWithTransition records the user's answer atomically
// and reports whether this call actually transitioned the commitment out of a
// user-input / manual-review wait. Callers use the boolean to schedule the
// question_answered wakeup exactly once even when two surfaces race to answer.
func (s *SQLiteStore) AnswerCommitmentQuestionWithTransition(ctx context.Context, commitmentID, messageID, answer string) (bool, error) {
	return s.AnswerCommitmentQuestionWithSourceTransition(ctx, commitmentID, messageID, answer, "user")
}

// AnswerCommitmentQuestionWithSourceTransition is AnswerCommitmentQuestionWithTransition
// with provenance carried into the question_answered wakeup payload. source is
// "user" for a real reply and "default" when the host applied a declared
// default after the person did not answer in time.
func (s *SQLiteStore) AnswerCommitmentQuestionWithSourceTransition(ctx context.Context, commitmentID, messageID, answer, source string) (bool, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "user"
	}
	var transitioned bool
	err := withSQLiteBusyRetry(ctx, func() error {
		var onceErr error
		transitioned, onceErr = s.answerCommitmentQuestionOnce(ctx, commitmentID, messageID, answer, source)
		return onceErr
	})
	return transitioned, err
}

func (s *SQLiteStore) answerCommitmentQuestionOnce(ctx context.Context, commitmentID, messageID, answer, source string) (bool, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return false, fmt.Errorf("answer is required")
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var status, wait, question string
	var epoch int
	err = tx.QueryRowContext(ctx, `SELECT status,wait_reason,open_question,execution_epoch FROM commitments WHERE id=?`, commitmentID).Scan(&status, &wait, &question, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrCommitmentNotFound
	}
	if err != nil {
		return false, err
	}
	if status == CommitmentStatusCompleted || status == CommitmentStatusClosed {
		return false, ErrCommitmentClosed
	}
	transitioned := false
	if status == CommitmentStatusWaiting && (wait == CommitmentWaitUserInput || wait == CommitmentWaitManualReview) {
		nextAction := commitmentNextActionForProjection(CommitmentStatusInProgress, CommitmentWaitNone)
		res, execErr := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,next_action=?,open_question='',blocker='',answer_requirement=?,default_answer='',default_apply_at=0,updated_at=? WHERE id=? AND status=? AND wait_reason IN (?,?)`, CommitmentStatusInProgress, CommitmentWaitNone, nextAction, AnswerRequirementRequired, now.Unix(), commitmentID, CommitmentStatusWaiting, CommitmentWaitUserInput, CommitmentWaitManualReview)
		if execErr != nil {
			return false, execErr
		}
		if rows, _ := res.RowsAffected(); rows > 0 {
			transitioned = true
		}
	}
	// Record the event when this answer moved the commitment out of a wait or
	// while the commitment is explicitly paused by the user. A duplicate/raced
	// submit that lands after the commitment is already in_progress returns
	// idempotently without writing a stray duplicate event.
	if transitioned || status == CommitmentStatusWaiting {
		payload := `{"message_id":` + quoteJSON(messageID) + `,"question":` + quoteJSON(question) + `,"answer":` + quoteJSON(clipCommitmentCriterion(answer, 500)) + `}`
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "question_answered", "user", payload, now); err != nil {
			return false, err
		}
	}
	if transitioned {
		fireKey := commitmentID + ":answer:" + strings.TrimSpace(messageID)
		if strings.TrimSpace(messageID) == "" {
			fireKey = commitmentID + ":answer:" + fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))
		}
		wakePayload := `{"message_id":` + quoteJSON(messageID) + `,"answer":` + quoteJSON(answer) + `,"answer_source":` + quoteJSON(source) + `}`
		if _, err := tx.ExecContext(ctx, `INSERT INTO wakeups(id,commitment_id,fire_key,wake_at,reason,payload_json,status,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(fire_key) DO UPDATE SET wake_at=excluded.wake_at,reason=excluded.reason,payload_json=excluded.payload_json,status='pending',claimed_by='',claimed_at=0,fired_at=0`, NewID("wake"), commitmentID, fireKey, now.Unix(), "question_answered", wakePayload, "pending", now.Unix()); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return transitioned, nil
}
