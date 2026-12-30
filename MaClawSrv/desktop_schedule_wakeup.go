package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// desktop_schedule_wakeup.go moves the desktop-bot timer business clock from
// the in-memory scheduler Manager firing loop into durable commitment
// wakeups. The scheduler row stays the schedule definition and read model;
// the series commitment stays the lifecycle authority; one wakeup row per
// occurrence is the firing edge. A crash between slots no longer depends on
// the process surviving: the wakeup row is reclaimed and replayed, and the
// deterministic client message id replays the admission instead of starting
// a second run.

const desktopScheduleTimerWakeupReason = "schedule_timer"

// desktopScheduleWakeupLateness is how long after its slot a reminder
// occurrence may still be admitted. Scanner jitter, claim batching and one
// admission retry must fit inside it; anything later is a missed reminder slot
// and is skipped, matching the reminder semantics the manager clock applied to
// desktop-bot rows (never catch up missed reminder slots).
const desktopScheduleWakeupLateness = 5 * time.Minute

// desktopScheduleProcessCatchUpWindow is the maximum catch-up window for a
// process-type scheduled task whose slot was missed during downtime.
const desktopScheduleProcessCatchUpWindow = 4 * time.Hour

func desktopScheduleWakeupLatenessForTask(task *scheduler.ScheduledTask) time.Duration {
	if task == nil || !strings.EqualFold(strings.TrimSpace(task.TaskType), scheduler.TaskTypeProcess) {
		return desktopScheduleWakeupLateness
	}
	if task.IntervalMinutes > 0 {
		half := time.Duration(task.IntervalMinutes) * time.Minute / 2
		if half < desktopScheduleWakeupLateness {
			return desktopScheduleWakeupLateness
		}
		if half > desktopScheduleProcessCatchUpWindow {
			return desktopScheduleProcessCatchUpWindow
		}
		return half
	}
	return desktopScheduleProcessCatchUpWindow
}

// desktopScheduleWakeupClockEnabled gates the migration. Default on: the
// durable clock is the intended production behavior. Setting
// MACLAW_SCHED_WAKEUP_CLOCK=false returns firing to the manager loop; the
// rows, commitments and wakeups are compatible in both directions because
// the wakeup handler validates against the row spec before admitting.
func desktopScheduleWakeupClockEnabled() bool {
	enabled, err := getenvBoolStrict("MACLAW_SCHED_WAKEUP_CLOCK", true)
	if err != nil {
		log.Printf("[desktop-schedule] WARNING: MACLAW_SCHED_WAKEUP_CLOCK: %v", err)
		return true
	}
	return enabled
}

// desktopScheduleWakeupDrivenRow reports whether the row is a desktop-bot
// timer whose firing the wakeup clock owns. Long-job watch rows also carry a
// bot id but stay on the manager clock: their firing is a lightweight check,
// already mirrored by external_job wakeups on the commitment side.
func desktopScheduleWakeupDrivenRow(task *scheduler.ScheduledTask) bool {
	if task == nil || strings.TrimSpace(task.DesktopBotID) == "" {
		return false
	}
	return desktopLongJobIDFromTask(task) == ""
}

// desktopScheduleWakeupEligible combines the legacy clock filter with the
// wakeup migration: wakeup-driven rows never fire from the manager loop,
// everything else keeps its previous behavior. enabled is the general
// MACLAW_ENABLE_SCHEDULER flag.
func desktopScheduleWakeupEligible(enabled bool) func(*scheduler.ScheduledTask) bool {
	return func(task *scheduler.ScheduledTask) bool {
		if desktopScheduleWakeupDrivenRow(task) {
			return false
		}
		if enabled {
			return true
		}
		return desktopBotScheduleEligible(task)
	}
}

// installDesktopScheduleWakeupClock chains the schedule_timer reason into the
// service wakeup handler. bindDesktopLongJobService installs the external_job
// handler first; this wrapper preserves it for every other reason.
func installDesktopScheduleWakeupClock(svc *agentservice.Service, mgr *scheduler.Manager) {
	if svc == nil || mgr == nil {
		return
	}
	prev := svc.CommitmentWakeupHandler
	svc.CommitmentWakeupHandler = func(ctx context.Context, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
		if strings.TrimSpace(wakeup.Reason) == desktopScheduleTimerWakeupReason {
			return handleDesktopScheduleTimerWakeup(ctx, svc, mgr, c, wakeup)
		}
		if prev != nil {
			return prev(ctx, c, wakeup)
		}
		return nil
	}
}

// ensureDesktopScheduleWakeup inserts the next occurrence wakeup for an
// active desktop-bot row. It is idempotent in three ways: the fire key is the
// occurrence identity, EnsureWakeup never revives a fired row, and the
// calendar computation is deterministic. Safe to call on every reconcile.
func ensureDesktopScheduleWakeup(svc *agentservice.Service, task scheduler.ScheduledTask) {
	if svc == nil || !desktopScheduleWakeupDrivenRow(&task) {
		return
	}
	if task.Status != "active" {
		return
	}
	commitmentID := agentservice.ScheduleCommitmentID(task.ID)
	if commitmentID == "" {
		return
	}
	next := scheduler.NextRunAfter(&task, time.Now())
	if next == nil {
		return
	}
	ensureDesktopScheduleWakeupAt(svc, task, commitmentID, *next)
}

func ensureDesktopScheduleWakeupAt(svc *agentservice.Service, task scheduler.ScheduledTask, commitmentID string, due time.Time) {
	due = due.UTC().Truncate(time.Second)
	payload, err := json.Marshal(map[string]interface{}{
		"task_id":  task.ID,
		"due_unix": due.Unix(),
	})
	if err != nil {
		return
	}
	fireKey := commitmentID + ":schedule:" + strings.TrimSpace(task.ID) + ":" + strconv.FormatInt(due.Unix(), 10)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if svc.EnsureCommitmentWakeup(ctx, commitmentID, fireKey, desktopScheduleTimerWakeupReason, string(payload), due) {
		log.Printf("[desktop-schedule] wakeup planned task=%s due=%s", task.ID, due.Format(time.RFC3339))
	}
}

type desktopScheduleTimerWakeupPayload struct {
	TaskID  string `json:"task_id"`
	DueUnix int64  `json:"due_unix"`
}

// admitDesktopScheduleOccurrence is the test seam for the async admission.
var admitDesktopScheduleOccurrence = admitDesktopScheduleOccurrenceImpl

// handleDesktopScheduleTimerWakeup fires one calendar occurrence. Every
// validation failure is a consumed no-op (return nil): the row is a durable
// edge, and retrying a stale edge would fire the wrong occurrence after an
// edit or a pause. The only retryable failure is the admission itself, whose
// replay is idempotent through the deterministic client message id.
func handleDesktopScheduleTimerWakeup(ctx context.Context, svc *agentservice.Service, mgr *scheduler.Manager, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
	if !desktopScheduleWakeupClockEnabled() {
		// Rollback must not double-fire: with the manager clock back in charge
		// the durable rows are consumed as no-ops.
		return nil
	}
	var payload desktopScheduleTimerWakeupPayload
	if err := json.Unmarshal([]byte(wakeup.Payload), &payload); err != nil || strings.TrimSpace(payload.TaskID) == "" || payload.DueUnix == 0 {
		return nil
	}
	// A closed or user-paused series never fires. Resume re-plans the next
	// future slot, so consuming this row loses nothing.
	if c.Status == agentservice.CommitmentStatusClosed {
		return nil
	}
	if c.Status == agentservice.CommitmentStatusWaiting && c.WaitReason == agentservice.CommitmentWaitUserPause {
		return nil
	}
	task := mgr.Get(payload.TaskID)
	if task == nil || !desktopScheduleWakeupDrivenRow(task) || task.Status != "active" {
		return nil
	}
	due := time.Unix(payload.DueUnix, 0).UTC()
	// An older occurrence still running means this slot is skipped: reminder
	// series never overlap their own turns. The edge is still chained forward:
	// this consumed row was the only planned occurrence, so skipping without
	// planning the next future slot would silently stop the series until a
	// process restart or an edit happened to re-arm it.
	if strings.TrimSpace(c.ActiveRunID) != "" {
		log.Printf("[desktop-schedule] skip occurrence task=%s due=%s: series still running %s", task.ID, due.Format(time.RFC3339), c.ActiveRunID)
		ensureDesktopScheduleWakeup(svc, *task)
		return nil
	}
	// While a previous occurrence is explicitly waiting on the human's answer
	// or manual review (e.g. an A/B confirmation card), do not fire another
	// timer occurrence on top of it: re-firing spams duplicate confirmation
	// prompts every interval and can overwrite waiting/user_input with
	// timer_waiting, breaking the human's later reply routing. Chain the next
	// slot so the schedule resumes naturally once the wait is answered.
	// Exception: a recurring schedule left in manual_review solely because a
	// prior server restart interrupted an occurrence self-heals back to timer
	// waiting and fires normally instead of skipping forever.
	if c.Status == agentservice.CommitmentStatusWaiting &&
		c.WaitReason == agentservice.CommitmentWaitManualReview &&
		agentservice.IsRestartManualReviewBlocker(c.Blocker) {
		if err := svc.ReopenScheduleCommitmentAfterRestart(ctx, c.ID, c.ExecutionEpoch); err != nil {
			log.Printf("[desktop-schedule] self-heal restart manual_review task=%s failed: %v", task.ID, err)
		} else {
			log.Printf("[desktop-schedule] self-healed restart manual_review task=%s due=%s", task.ID, due.Format(time.RFC3339))
			c.WaitReason = agentservice.CommitmentWaitTimer
			c.Blocker = ""
		}
	}
	if c.Status == agentservice.CommitmentStatusWaiting &&
		(c.WaitReason == agentservice.CommitmentWaitUserInput || c.WaitReason == agentservice.CommitmentWaitManualReview) {
		log.Printf("[desktop-schedule] skip occurrence task=%s due=%s: waiting on %s", task.ID, due.Format(time.RFC3339), c.WaitReason)
		ensureDesktopScheduleWakeup(svc, *task)
		return nil
	}
	// The wakeup must still be a slot of the current spec. An edit that moved
	// the schedule leaves rows whose due no longer matches; firing them would
	// run the old timetable.
	if !scheduler.TaskSpecMatchesDue(task, due) {
		log.Printf("[desktop-schedule] discard stale wakeup task=%s due=%s: no longer a slot of the current spec", task.ID, due.Format(time.RFC3339))
		return nil
	}
	// Never fire behind the row's own clock: a wakeup older than the last
	// recorded fire is a leftover from before a replan.
	if task.LastRunAt != nil && due.Before((*task.LastRunAt).UTC()) {
		return nil
	}
	// Missed reminder slots are skipped, not caught up. Process-type rows get
	// a bounded catch-up window so a brief restart does not drop a daily job.
	// Like the overlap skip above, the series' next future slot is still
	// planned here: skipping is a per-occurrence decision, never the end of
	// the timetable.
	if time.Since(due) > desktopScheduleWakeupLatenessForTask(task) {
		log.Printf("[desktop-schedule] skip missed occurrence task=%s due=%s", task.ID, due.Format(time.RFC3339))
		ensureDesktopScheduleWakeup(svc, *task)
		return nil
	}
	if err := admitDesktopScheduleOccurrence(ctx, svc, task, c, due); err != nil {
		// If the owning bot instance or session has been permanently deleted,
		// retrying the wakeup every minute will spin forever. Retire the
		// orphaned schedule row and close its commitment silently.
		if errors.Is(err, agentservice.ErrInstanceNotFound) || errors.Is(err, agentservice.ErrSessionNotFound) {
			log.Printf("[desktop-schedule] retire orphaned task=%s commitment=%s: %v", task.ID, c.ID, err)
			if svc != nil {
				if closeErr := svc.CloseScheduleCommitment(ctx, c.ID, "orphaned schedule: bot instance or session deleted"); closeErr != nil {
					log.Printf("[desktop-schedule] close orphaned commitment=%s failed: %v", c.ID, closeErr)
				}
			}
			if delErr := mgr.ForceDelete(task.ID); delErr != nil && !strings.Contains(delErr.Error(), "not found") {
				log.Printf("[desktop-schedule] delete orphaned task=%s failed: %v", task.ID, delErr)
			}
			return nil
		}
		return err
	}
	if err := mgr.RecordFired(task.ID, due); err != nil {
		// The occurrence is admitted; the bookkeeping miss only skews the read
		// model and heals at the next reconcile. Not worth a refire retry.
		log.Printf("[desktop-schedule] record fired task=%s failed: %v", task.ID, err)
	}
	// Chain the next occurrence now, so a crash before the manager onChange
	// projection still leaves the series planned. RecordFired already updated
	// the anchor used for interval rows.
	if updated := mgr.Get(task.ID); updated != nil {
		ensureDesktopScheduleWakeup(svc, *updated)
	}
	return nil
}

// admitDesktopScheduleOccurrenceImpl posts the occurrence turn through the
// same message path the manager clock used, but with asynchronous admission:
// the wakeup handler context is bounded at 45 seconds while the bot turn may
// run for half an hour. The deterministic client message id makes a crash
// retry replay the admission instead of opening a second run.
func admitDesktopScheduleOccurrenceImpl(ctx context.Context, svc *agentservice.Service, task *scheduler.ScheduledTask, c agentservice.Commitment, due time.Time) error {
	if svc == nil {
		return fmt.Errorf("scheduler service is unavailable")
	}
	instanceID := strings.TrimSpace(task.InstanceID)
	if instanceID == "" {
		return fmt.Errorf("desktop bot schedule has no instance")
	}
	effectiveTask := *task
	effectiveTask.Action = desktopScheduleCommitmentEffectiveAction(effectiveTask.Action, c)
	// The deterministic occurrence id is keyed on the due time. Stamping it
	// into the copy keeps desktopBotScheduleMessageMode the single place that
	// knows the id format.
	stamp := due
	effectiveTask.NextRunAt = &stamp
	principal := agentservice.Principal{
		TenantID: strings.TrimSpace(task.OwnerTenantID),
		UserID:   strings.TrimSpace(task.OwnerUserID),
	}
	if principal.TenantID == "" {
		principal.TenantID = "system"
	}
	noDesktop := scheduleTurnHasNoDesktop(ctx, svc, principal, instanceID)
	in := desktopBotScheduleMessageMode(&effectiveTask, noDesktop, desktopSchedulePreviousRound(ctx, svc, principal, instanceID, &effectiveTask))
	// The wakeup turn ends like an HTTP turn: one receipt, one ledger entry
	// and one trace (desktop_turn_settle.go).
	in.FinishExecution = desktopTurnSettleFinishHook(svc, desktopTurnSettleScope(principal.TenantID, principal.UserID, instanceID), desktopTurnSettleBotID(instanceID, effectiveTask.DesktopBotID), desktopTurnSettleKindWakeup, noDesktop)
	_, run, err := svc.SendMessageAsync(ctx, principal, instanceID, in)
	if err != nil {
		return fmt.Errorf("admit scheduled bot message: %w", err)
	}
	if run != nil {
		log.Printf("[desktop-schedule] admitted occurrence task=%s due=%s run=%s", task.ID, due.Format(time.RFC3339), run.ID)
	}
	return nil
}
