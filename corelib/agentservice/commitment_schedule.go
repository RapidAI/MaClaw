package agentservice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const scheduleCommitmentIDPrefix = "commitment_schedule_"

// ScheduleCommitmentID is the stable control-plane identity of one recurring
// scheduler row. Occurrences come and go; the responsibility is the series.
func ScheduleCommitmentID(taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ""
	}
	return scheduleCommitmentIDPrefix + taskID
}

func ScheduleTaskIDFromCommitmentID(commitmentID string) string {
	commitmentID = strings.TrimSpace(commitmentID)
	if !strings.HasPrefix(commitmentID, scheduleCommitmentIDPrefix) {
		return ""
	}
	return strings.TrimPrefix(commitmentID, scheduleCommitmentIDPrefix)
}

func ScheduleCommitmentMessageID(taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ""
	}
	return "schedule-series:" + taskID
}

type ScheduleCommitmentProjectionInput struct {
	TaskID     string
	TenantID   string
	UserID     string
	BotID      string
	SessionID  string
	Title      string
	Request    string
	NextAction string
	NextWakeAt time.Time
	Paused     bool
}

// UpsertScheduleCommitment projects a recurring scheduler row onto the
// commitment control plane. Unlike a one-shot user request, the series is the
// durable responsibility: it waits for the next timer, becomes in_progress for
// one occurrence, and then returns to waiting+timer rather than completing.
func (s *SQLiteStore) UpsertScheduleCommitment(ctx context.Context, in ScheduleCommitmentProjectionInput) (Commitment, error) {
	var out Commitment
	err := withSQLiteBusyRetry(ctx, func() error {
		var err error
		out, err = s.upsertScheduleCommitmentOnce(ctx, in)
		return err
	})
	return out, err
}

func (s *SQLiteStore) upsertScheduleCommitmentOnce(ctx context.Context, in ScheduleCommitmentProjectionInput) (Commitment, error) {
	taskID := strings.TrimSpace(in.TaskID)
	commitmentID := ScheduleCommitmentID(taskID)
	messageID := ScheduleCommitmentMessageID(taskID)
	request := strings.TrimSpace(in.Request)
	if commitmentID == "" || messageID == "" {
		return Commitment{}, fmt.Errorf("schedule task id is required")
	}
	if strings.TrimSpace(in.TenantID) == "" || strings.TrimSpace(in.UserID) == "" || strings.TrimSpace(in.BotID) == "" {
		return Commitment{}, fmt.Errorf("schedule commitment tenant, user and bot are required")
	}
	if request == "" {
		return Commitment{}, fmt.Errorf("schedule commitment request is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = request
	}
	if r := []rune(title); len(r) > 60 {
		title = string(r[:60])
	}
	nextAction := strings.TrimSpace(in.NextAction)
	if nextAction == "" {
		nextAction = "waiting for the next scheduled timer"
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Commitment{}, err
	}
	defer tx.Rollback()
	route := `{"kind":"schedule","schedule_task_id":` + quoteJSON(taskID) + `}`
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO message_inbox(message_id,tenant_id,user_id,bot_id,content_hash,route_decision_json,received_at) VALUES(?,?,?,?,?,?,?)`, messageID, in.TenantID, in.UserID, in.BotID, fmt.Sprintf("%x", sha256Sum(request)), route, now.Unix()); err != nil {
		return Commitment{}, err
	}
	var existing Commitment
	err = scanCommitmentInto(tx.QueryRowContext(ctx, selectCommitmentSQL+` WHERE id=?`, commitmentID), &existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Commitment{}, err
	}
	status, wait := CommitmentStatusWaiting, CommitmentWaitTimer
	blocker := ""
	if in.Paused {
		wait = CommitmentWaitUserPause
		blocker = "schedule paused"
	}
	wakeAt := unixOrZero(in.NextWakeAt)
	if in.Paused {
		wakeAt = 0
	}
	if errors.Is(err, sql.ErrNoRows) {
		c := Commitment{ID: commitmentID, TenantID: in.TenantID, UserID: in.UserID, BotID: in.BotID, SessionID: strings.TrimSpace(in.SessionID), Title: title, OriginalRequest: request, CurrentSpec: request, SpecVersion: 1, AcceptanceCriteria: deriveCommitmentAcceptanceCriteria(request), Verification: "{}", Status: status, WaitReason: wait, ExecutionHealth: CommitmentHealthHealthy, NextAction: nextAction, Blocker: blocker, WakeReason: CommitmentWaitTimer, LastUserMessageID: messageID, CreatedAt: now, UpdatedAt: now}
		if !in.Paused {
			c.NextWakeAt = in.NextWakeAt
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO commitments(id,tenant_id,user_id,bot_id,session_id,title,original_request,current_spec,spec_version,acceptance_criteria_json,verification_json,unverified_reason,status,wait_reason,execution_health,close_reason,priority,progress_summary,next_action,open_question,blocker,active_run_id,execution_epoch,checkpoint_version,next_wake_at,wake_reason,last_user_message_id,last_progress_at,created_at,updated_at,completed_at,closed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, c.TenantID, c.UserID, c.BotID, c.SessionID, c.Title, c.OriginalRequest, c.CurrentSpec, c.SpecVersion, c.AcceptanceCriteria, c.Verification, c.UnverifiedReason, c.Status, c.WaitReason, c.ExecutionHealth, c.CloseReason, c.Priority, c.ProgressSummary, c.NextAction, c.OpenQuestion, c.Blocker, c.ActiveRunID, c.ExecutionEpoch, c.CheckpointVersion, wakeAt, c.WakeReason, c.LastUserMessageID, 0, now.Unix(), now.Unix(), 0, 0)
		if err != nil {
			return Commitment{}, err
		}
		if err := insertCommitmentEvent(ctx, tx, c.ID, 0, "created", "scheduler", `{"schedule_task_id":`+quoteJSON(taskID)+`}`, now); err != nil {
			return Commitment{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE message_inbox SET commitment_id=?, processed_at=? WHERE message_id=?`, c.ID, now.Unix(), messageID); err != nil {
			return Commitment{}, err
		}
		if err := tx.Commit(); err != nil {
			return Commitment{}, err
		}
		return c, nil
	}

	if existing.Status == CommitmentStatusClosed {
		// A user cancellation is terminal authority. A passive projection reconcile
		// must not resurrect the series merely because deleting the scheduler row
		// failed; the reconciler uses this closed state to remove that row instead.
		if _, err := tx.ExecContext(ctx, `UPDATE message_inbox SET commitment_id=?, processed_at=? WHERE message_id=?`, commitmentID, now.Unix(), messageID); err != nil {
			return Commitment{}, err
		}
		if err := tx.Commit(); err != nil {
			return Commitment{}, err
		}
		return existing, nil
	}
	specVersion := existing.SpecVersion
	currentSpec := strings.TrimSpace(existing.CurrentSpec)
	if currentSpec == "" {
		currentSpec = request
	}
	if strings.TrimSpace(existing.OriginalRequest) != request {
		// Editing the schedule replaces its base requirement. Durable supplements
		// belong to the old requirement text, so the edited series starts from the
		// new base rather than silently carrying stale constraints forward.
		currentSpec = request
		specVersion++
	}
	status, wait = existing.Status, existing.WaitReason
	health := CommitmentHealthHealthy
	blocker = existing.Blocker
	activeRun := existing.ActiveRunID
	nextWake := wakeAt
	wakeReason := CommitmentWaitTimer
	if !(existing.Status == CommitmentStatusInProgress || existing.Status == CommitmentStatusVerifying) {
		activeRun = ""
		if existing.WaitReason == CommitmentWaitUserPause && existing.Status == CommitmentStatusWaiting {
			// Editing the schedule does not silently revoke a user's explicit hold.
			status, wait = CommitmentStatusWaiting, CommitmentWaitUserPause
		} else if !in.Paused && existing.Status == CommitmentStatusWaiting && isScheduleOccurrenceActiveWait(existing.WaitReason) {
			// A passive projection sync (triggered whenever any other timer
			// fires or edits) must not wipe out an occurrence that is actively
			// waiting for condition recheck, external job, worker recovery,
			// manual review, or user input. The occurrence's own recovery or
			// the next successful run returns the series to waiting+timer.
			status, wait = existing.Status, existing.WaitReason
			if strings.TrimSpace(existing.ExecutionHealth) != "" {
				health = existing.ExecutionHealth
			}
			if strings.TrimSpace(existing.NextAction) != "" {
				nextAction = existing.NextAction
			}
			if !existing.NextWakeAt.IsZero() {
				nextWake = unixOrZero(existing.NextWakeAt)
			}
			if strings.TrimSpace(existing.WakeReason) != "" {
				wakeReason = existing.WakeReason
			}
		} else {
			status = CommitmentStatusWaiting
			if in.Paused {
				wait = CommitmentWaitUserPause
				blocker = "schedule paused"
			} else {
				wait = CommitmentWaitTimer
				blocker = ""
			}
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET title=?,original_request=?,current_spec=?,spec_version=?,status=?,wait_reason=?,execution_health=?,close_reason='',next_action=?,blocker=?,active_run_id=?,next_wake_at=?,wake_reason=?,completed_at=0,closed_at=0,updated_at=? WHERE id=?`, title, request, currentSpec, specVersion, status, wait, health, nextAction, blocker, activeRun, nextWake, wakeReason, now.Unix(), commitmentID)
	if err != nil {
		return Commitment{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Commitment{}, ErrCommitmentNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_inbox SET commitment_id=?, processed_at=? WHERE message_id=?`, commitmentID, now.Unix(), messageID); err != nil {
		return Commitment{}, err
	}
	if err := insertCommitmentEvent(ctx, tx, commitmentID, existing.ExecutionEpoch, "schedule_projection_updated", "scheduler", `{"schedule_task_id":`+quoteJSON(taskID)+`,"paused":`+strconvBool(in.Paused)+`}`, now); err != nil {
		return Commitment{}, err
	}
	if err := tx.Commit(); err != nil {
		return Commitment{}, err
	}
	return s.GetCommitment(ctx, commitmentID)
}

func isScheduleOccurrenceActiveWait(waitReason string) bool {
	switch strings.TrimSpace(waitReason) {
	case CommitmentWaitRecheck,
		CommitmentWaitExternalJob,
		CommitmentWaitManualReview,
		CommitmentWaitWorkerOffline,
		CommitmentWaitUserInput:
		return true
	default:
		return false
	}
}

func scanCommitmentInto(row *sql.Row, out *Commitment) error {
	c, err := scanCommitment(row)
	if err != nil {
		return err
	}
	*out = c
	return nil
}

func sha256Sum(s string) [32]byte {
	return sha256.Sum256([]byte(s))
}

func strconvBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// ReopenScheduleCommitmentAfterRun turns a successful recurring occurrence
// back into the series' timer wait. A one-shot commitment completes; a
// recurring schedule does not complete merely because one occurrence did.
func (s *SQLiteStore) ReopenScheduleCommitmentAfterRun(ctx context.Context, commitmentID string, epoch int) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.reopenScheduleCommitmentAfterRunOnce(ctx, commitmentID, epoch)
	})
}

func (s *SQLiteStore) reopenScheduleCommitmentAfterRunOnce(ctx context.Context, commitmentID string, epoch int) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,active_run_id='',blocker='',open_question='',wake_reason=?,next_action='waiting for the next scheduled timer',completed_at=0,updated_at=? WHERE id=? AND execution_epoch=? AND status=?`, CommitmentStatusWaiting, CommitmentWaitTimer, CommitmentHealthHealthy, CommitmentWaitTimer, now.Unix(), commitmentID, epoch, CommitmentStatusCompleted)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "timer_waiting", "scheduler", `{"reason":"occurrence_finished"}`, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReopenScheduleCommitmentAfterRestart returns a recurring schedule commitment
// that fell into manual_review due to a service restart back to timer waiting,
// so future scheduled ticks keep firing without blocking on manual confirmation.
func (s *SQLiteStore) ReopenScheduleCommitmentAfterRestart(ctx context.Context, commitmentID string, epoch int) error {
	return withSQLiteBusyRetry(ctx, func() error {
		return s.reopenScheduleCommitmentAfterRestartOnce(ctx, commitmentID, epoch)
	})
}

func (s *SQLiteStore) reopenScheduleCommitmentAfterRestartOnce(ctx context.Context, commitmentID string, epoch int) error {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,execution_health=?,active_run_id='',blocker='',open_question='',wake_reason=?,next_action='waiting for the next scheduled timer',updated_at=? WHERE id=? AND execution_epoch=? AND status=? AND wait_reason=?`, CommitmentStatusWaiting, CommitmentWaitTimer, CommitmentHealthHealthy, CommitmentWaitTimer, now.Unix(), commitmentID, epoch, CommitmentStatusWaiting, CommitmentWaitManualReview)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertCommitmentEvent(ctx, tx, commitmentID, epoch, "timer_waiting", "scheduler", `{"reason":"restart_interrupted_occurrence"}`, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
