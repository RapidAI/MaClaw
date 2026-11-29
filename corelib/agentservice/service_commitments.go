package agentservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// shadowCreateCommitmentForRun is the Phase-0/1 control-plane write. It does
// not change execution semantics yet: every freshly admitted run gains a
// durable commitment row and an execution lease when the backing store is the
// authoritative SQLite store. Intake routing still owns whether a message
// should start a run; this preserves the admitted fact for recovery/routing.
func (s *Service) shadowCreateCommitmentForRun(ctx context.Context, p Principal, instanceID, sessionID, content string, meta map[string]string, userMsg Message, run Run) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(userMsg.ID) == "" || strings.TrimSpace(run.ID) == "" {
		return
	}
	botID := strings.TrimSpace(meta["bot_id"])
	if botID == "" {
		botID = strings.TrimSpace(run.Metadata["bot_id"])
	}
	if botID == "" {
		botID = strings.TrimSpace(instanceID)
	}
	title := strings.TrimSpace(run.Metadata[botTaskMetaKey])
	c, created, err := db.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: userMsg.ID,
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: sessionID,
		Title:     title,
		Request:   content,
	})
	if err != nil {
		log.Printf("[commitment] shadow create run=%s msg=%s failed: %v", run.ID, userMsg.ID, err)
		return
	}
	workerID := commitmentWorkerID()
	if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", workerID, 10*time.Minute); err != nil {
		log.Printf("[commitment] begin execution commitment=%s run=%s failed: %v", c.ID, run.ID, err)
		return
	}
	if created {
		log.Printf("[commitment] shadow created commitment=%s run=%s bot=%s", c.ID, run.ID, botID)
	}
}

func commitmentWorkerID() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	return fmt.Sprintf("%s:%d:%s", host, os.Getpid(), strings.TrimSpace(os.Getenv("MACLAW_INSTANCE_NAME")))
}

// startCommitmentLeaseHeartbeat keeps the execution lease aligned with the
// real lifetime of a run. Without it a long run would look abandoned after one
// TTL and a recovery scan could incorrectly allow a second worker to take over.
func (s *Service) startCommitmentLeaseHeartbeat(ctx context.Context, runID string) func() {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(runID) == "" {
		return func() {}
	}
	lease, err := db.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := db.RenewExecutionLease(context.Background(), lease.LeaseID, lease.ExecutionEpoch, 10*time.Minute); err != nil {
					if err == ErrStaleCommitmentEpoch {
						log.Printf("[commitment] lease fencing stopped heartbeat run=%s lease=%s epoch=%d", runID, lease.LeaseID, lease.ExecutionEpoch)
						return
					}
					log.Printf("[commitment] lease heartbeat failed run=%s lease=%s: %v", runID, lease.LeaseID, err)
				}
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

// finishCommitmentForRun projects the terminal run state onto the owning
// commitment. It is deliberately keyed through the active lease rather than
// the commitment id alone: if a future reconciler has already taken the work
// over, this stale executor cannot overwrite the newer epoch.
func (s *Service) finishCommitmentForRun(run *Run) {
	if s == nil || run == nil || strings.TrimSpace(run.ID) == "" {
		return
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	lease, err := db.ActiveLeaseForRun(context.Background(), run.ID)
	if err != nil {
		return
	}
	verificationEvidence := ""
	if run.Status == RunStatusSucceeded {
		verificationEvidence = commitmentRunEvidence(run)
	}
	finishErr := db.FinishExecutionLeaseWithVerification(context.Background(), lease.LeaseID, lease.ExecutionEpoch, string(run.Status), strings.TrimSpace(run.Metadata[TaskOutcomeKey]), run.Error, verificationEvidence, "")
	if errors.Is(finishErr, ErrStaleCommitmentEpoch) {
		return
	}
	if finishErr != nil {
		log.Printf("[commitment] finish execution commitment=%s run=%s failed: %v", lease.CommitmentID, run.ID, finishErr)
		return
	}
	if run.Status == RunStatusInterrupted || run.Status == RunStatusPaused || run.Status == RunStatusFailed {
		s.saveCommitmentTerminalCheckpoint(db, lease, run)
	}
	s.queueCommitmentRunNotification(db, lease, run)
}

// saveCommitmentTerminalCheckpoint preserves the recovery boundary at which a
// run stopped. The narrative fields are deliberately conservative: they are a
// hint for reconciliation, not permission to replay an uncertain side effect.
func (s *Service) saveCommitmentTerminalCheckpoint(db *SQLiteStore, lease WorkerLease, run *Run) {
	c, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	if err != nil {
		return
	}
	where := "run ended without a durable completion"
	next := "reconcile external state before retrying any side effect"
	switch run.Status {
	case RunStatusPaused:
		where = "run paused while waiting for user input"
		next = "use the user's answer to continue; do not restart the task from scratch"
	case RunStatusFailed:
		where = "run failed after partial execution may have occurred"
	case RunStatusInterrupted:
		where = "process interrupted while execution state was uncertain"
	}
	hint := strings.TrimSpace(run.Metadata[metaRestartCheckpoint])
	if len(hint) > 4000 {
		hint = hint[:4000]
	}
	stepSummary, stepErr := db.DesktopStepRecoverySummary(run.ID)
	if stepErr != nil {
		log.Printf("[commitment] step recovery summary run=%s failed: %v", run.ID, stepErr)
	}
	unknownJSON := "[]"
	if len(stepSummary.UnknownEffects) > 0 {
		if raw, err := json.Marshal(stepSummary.UnknownEffects); err == nil {
			unknownJSON = string(raw)
		}
	}
	cp := CommitmentCheckpoint{
		CommitmentID:      c.ID,
		ExecutionEpoch:    lease.ExecutionEpoch,
		SpecVersion:       c.SpecVersion,
		GoalSummary:       firstNonEmpty(c.CurrentSpec, c.OriginalRequest),
		WhereWeAre:        where,
		NextSafeAction:    next,
		OpenQuestion:      c.OpenQuestion,
		LastCompletedStep: stepSummary.LastCompletedStep,
		CurrentStep:       stepSummary.CurrentStep,
		ExternalRefs:      `{"run_id":` + quoteJSON(run.ID) + `}`,
		UnknownEffects:    unknownJSON,
		RecoveryHint:      hint,
	}
	if err := db.SaveCheckpoint(context.Background(), cp); err != nil && err != ErrStaleCommitmentEpoch {
		log.Printf("[commitment] checkpoint commitment=%s run=%s failed: %v", c.ID, run.ID, err)
	}
}

// commitmentLeaseReconciler is the control-plane watchdog for ownership. It
// intentionally does not resume execution: expiring a lease only makes the
// commitment recoverable. The recovery path must first reconcile side effects.
func (s *Service) commitmentLeaseReconciler(db *SQLiteStore, stop <-chan struct{}) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if n, err := db.ReconcileCommitmentLeasesPeriodic(context.Background(), time.Now().UTC()); err != nil {
				log.Printf("[commitment] lease reconciliation failed: %v", err)
			} else if n > 0 {
				log.Printf("[commitment] marked %d in-progress commitment(s) unknown after lease expiry", n)
			}
			s.processDueCommitmentWakeups(db)
			s.processDueCommitmentNotifications(db)
		case <-stop:
			return
		}
	}
}

// ensureCommitmentForResumedRun reattaches a restarted run to the commitment
// that originally accepted the user's request. A restart is another execution
// attempt of the same responsibility, never a new commitment. Pre-upgrade runs
// may not have a lease row yet; in that case the original user message becomes
// the idempotent ingress key and the missing commitment is backfilled.
func (s *Service) ensureCommitmentForResumedRun(ctx context.Context, p Principal, instanceID, sessionID, content string, meta map[string]string, run Run) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(run.ID) == "" {
		return
	}
	botID := strings.TrimSpace(meta["bot_id"])
	if botID == "" {
		botID = strings.TrimSpace(run.Metadata["bot_id"])
	}
	if botID == "" {
		botID = strings.TrimSpace(instanceID)
	}
	workerID := commitmentWorkerID()
	if c, err := db.CommitmentForRun(ctx, run.ID); err == nil {
		if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", workerID, 10*time.Minute); err != nil {
			log.Printf("[commitment] resume begin execution commitment=%s run=%s failed: %v", c.ID, run.ID, err)
		}
		return
	}
	request := strings.TrimSpace(run.Metadata[botTaskMetaKey])
	messageID := strings.TrimSpace(run.UserMessageID)
	if messageID != "" {
		if original, err := s.store.GetMessage(run.SessionID, messageID); err == nil && strings.TrimSpace(original.Content) != "" {
			request = strings.TrimSpace(original.Content)
		}
	}
	if request == "" || request == restartNoticeContinue {
		request = strings.TrimSpace(content)
	}
	if messageID == "" {
		messageID = run.ID + ":original"
	}
	c, _, err := db.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: messageID,
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: sessionID,
		Title:     strings.TrimSpace(run.Metadata[botTaskMetaKey]),
		Request:   request,
	})
	if err != nil {
		log.Printf("[commitment] backfill resume commitment run=%s failed: %v", run.ID, err)
		return
	}
	if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", workerID, 10*time.Minute); err != nil {
		log.Printf("[commitment] backfilled resume begin execution commitment=%s run=%s failed: %v", c.ID, run.ID, err)
	}
}

// intakeOpenCommitments is the read-only routing projection for one bot. It
// includes paused/waiting/interrupted commitments, not just live runs, so the
// router can attach follow-ups to the responsibility the user can see rather
// than treating every message as a new job. The run map is only a hint: the
// commitment id remains the durable identity.
func (s *Service) intakeOpenCommitments(ctx context.Context, p Principal, botID string) ([]Commitment, map[string]string) {
	out := []Commitment{}
	runs := map[string]string{}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(botID) == "" {
		return out, runs
	}
	items, err := db.ListOpenCommitments(ctx, p.TenantID, p.UserID, botID)
	if err != nil {
		return out, runs
	}
	for _, c := range items {
		if len(out) >= 8 {
			break
		}
		out = append(out, c)
		runID := strings.TrimSpace(c.ActiveRunID)
		if runID == "" {
			if latest, err := db.LatestRunForCommitment(ctx, c.ID); err == nil {
				runID = latest
			}
		}
		if runID != "" {
			runs[c.ID] = runID
		}
	}
	return out, runs
}

// shadowAttachCommitmentForContinuationRun attaches an internal follow-up run
// to the commitment that caused it. Long-job watches and recovery turns are
// execution attempts of the original responsibility; they must not become new
// user-facing commitments merely because they have their own run row.
func (s *Service) shadowAttachCommitmentForContinuationRun(ctx context.Context, meta map[string]string, run Run) bool {
	commitmentID := strings.TrimSpace(meta["commitment_id"])
	sourceRunID := strings.TrimSpace(meta["source_run_id"])
	if commitmentID == "" && sourceRunID == "" {
		return false
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return true
	}
	if _, err := db.ActiveLeaseForRun(ctx, run.ID); err == nil {
		// Replay of an already admitted recovery/continuation must not advance
		// the epoch or take over its own live execution.
		return true
	}
	if commitmentID != "" {
		c, err := db.GetCommitment(ctx, commitmentID)
		if err != nil {
			log.Printf("[commitment] explicit continuation commitment=%s run=%s lookup failed: %v", commitmentID, run.ID, err)
			return true
		}
		runBotID := firstNonEmpty(strings.TrimSpace(meta["bot_id"]), strings.TrimSpace(run.Metadata["bot_id"]))
		if c.TenantID != run.TenantID || c.UserID != run.UserID || (runBotID != "" && c.BotID != runBotID) {
			log.Printf("[commitment] explicit continuation commitment=%s run=%s rejected: scope mismatch", commitmentID, run.ID)
			return true
		}
		if _, err := db.BeginExecution(ctx, commitmentID, run.ID, "maclawsrv", commitmentWorkerID(), 10*time.Minute); err != nil {
			log.Printf("[commitment] explicit continuation begin execution commitment=%s run=%s failed: %v", commitmentID, run.ID, err)
		}
		return true
	}
	c, err := db.CommitmentForRun(ctx, sourceRunID)
	if err != nil {
		log.Printf("[commitment] continuation run=%s source_run=%s has no commitment: %v", run.ID, sourceRunID, err)
		return true
	}
	if c.TenantID != run.TenantID || c.UserID != run.UserID {
		log.Printf("[commitment] continuation commitment=%s run=%s rejected: scope mismatch", c.ID, run.ID)
		return true
	}
	if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", commitmentWorkerID(), 10*time.Minute); err != nil {
		log.Printf("[commitment] continuation begin execution commitment=%s run=%s failed: %v", c.ID, run.ID, err)
	}
	return true
}

// RecordCommitmentExternalJob links a durable external job to the commitment
// whose run started it and leaves a durable wakeup. The long-job watcher still
// owns process inspection; the wakeup is the commitment-layer proof that this
// responsibility must be revisited even after a control-plane restart.
func (s *Service) RecordCommitmentExternalJob(ctx context.Context, runID, jobID string, wakeAt time.Time, payload string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(jobID) == "" {
		return
	}
	c, err := db.CommitmentForRun(ctx, runID)
	if err != nil {
		return
	}
	if err := db.AppendCommitmentEvent(ctx, c.ID, "external_job_started", "maclawsrv", payload); err != nil {
		log.Printf("[commitment] external job event commitment=%s job=%s failed: %v", c.ID, jobID, err)
	}
	if wakeAt.IsZero() {
		wakeAt = time.Now().UTC().Add(time.Minute)
	}
	fireKey := c.ID + ":longjob:" + jobID + ":" + strconv.FormatInt(wakeAt.Unix(), 10)
	if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "external_job", payload, wakeAt); err != nil {
		log.Printf("[commitment] external job wakeup commitment=%s job=%s failed: %v", c.ID, jobID, err)
	}
}

// processDueCommitmentWakeups is the durable scheduler edge. It claims rows
// first so a crash cannot fire the same wakeup in two workers. The host handler
// must make the actual external check idempotent; this layer only guarantees
// the wakeup is not lost.
func (s *Service) processDueCommitmentWakeups(db *SQLiteStore) {
	now := time.Now().UTC()
	_ = db.ReclaimExpiredWakeupClaims(context.Background(), now, 2*time.Minute)
	workerID := commitmentWorkerID()
	items, err := db.ClaimDueWakeups(context.Background(), workerID, now, 20)
	if err != nil {
		log.Printf("[commitment] claim wakeups failed: %v", err)
		return
	}
	for _, wakeup := range items {
		wakeup := wakeup
		go func() {
			c, err := db.GetCommitment(context.Background(), wakeup.CommitmentID)
			if err != nil {
				_ = db.MarkWakeupFired(context.Background(), wakeup.ID, workerID)
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			err = s.handleCommitmentWakeup(ctx, db, c, wakeup)
			cancel()
			if err != nil {
				log.Printf("[commitment] wakeup=%s commitment=%s failed: %v", wakeup.ID, wakeup.CommitmentID, err)
				_ = db.RetryWakeup(context.Background(), wakeup.ID, workerID, time.Now().UTC().Add(time.Minute))
				return
			}
			if err := db.MarkWakeupFired(context.Background(), wakeup.ID, workerID); err != nil {
				log.Printf("[commitment] mark wakeup fired id=%s failed: %v", wakeup.ID, err)
			}
		}()
	}
}

// ScheduleCommitmentExternalJobWakeup refreshes the next durable check without
// writing another external_job_started event. It is used after each successful
// external-job inspection while the job is still active.
func (s *Service) ScheduleCommitmentExternalJobWakeup(ctx context.Context, runID, jobID string, wakeAt time.Time, payload string, sourceWakeupID ...string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(jobID) == "" {
		return
	}
	var c Commitment
	var err error
	if strings.TrimSpace(runID) != "" {
		c, err = db.CommitmentForRun(ctx, runID)
	}
	if (err != nil || c.ID == "") && strings.TrimSpace(runID) == "" {
		return
	}
	if err != nil || c.ID == "" {
		return
	}
	if wakeAt.IsZero() {
		wakeAt = time.Now().UTC().Add(time.Minute)
	}
	fireKey := c.ID + ":longjob:" + jobID + ":" + strconv.FormatInt(wakeAt.Unix(), 10)
	if len(sourceWakeupID) > 0 && strings.TrimSpace(sourceWakeupID[0]) != "" {
		// A recurring external job needs a new row after the current wakeup is
		// marked fired. The source wakeup id makes the retry of the same handler
		// idempotent without re-opening the row that is currently being fired.
		fireKey += ":from:" + strings.TrimSpace(sourceWakeupID[0])
	}
	_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "external_job", payload, wakeAt)
}

func commitmentRunEvidence(run *Run) string {
	if run == nil || run.Metadata == nil {
		return ""
	}
	for _, key := range []string{"task_outcome_evidence", "outcome_results", "outcome_record"} {
		if v := strings.TrimSpace(run.Metadata[key]); v != "" {
			if r := []rune(v); len(r) > 500 {
				return string(r[:500])
			}
			return v
		}
	}
	return ""
}

// recordCommitmentVerificationForRun is the minimal verification loop: host
// evidence already produced by the desktop receipt becomes the commitment's
// completion evidence. If none exists, completion is not silently treated as
// verified; an explicit unverified_reason is stored instead.
func (s *Service) recordCommitmentVerificationForRun(db *SQLiteStore, lease WorkerLease, run *Run) {
	if db == nil || run == nil || run.Status != RunStatusSucceeded {
		return
	}
	c, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	if err != nil || c.Status != CommitmentStatusCompleted {
		return
	}
	evidence := commitmentRunEvidence(run)
	unverified := ""
	if evidence == "" {
		unverified = "run completed without host verification evidence"
	}
	if err := db.RecordCommitmentVerification(context.Background(), c.ID, lease.ExecutionEpoch, evidence, "run_receipt", unverified); err != nil && !errors.Is(err, ErrStaleCommitmentEpoch) {
		log.Printf("[commitment] verification commitment=%s run=%s failed: %v", c.ID, run.ID, err)
	}
}

func commitmentNotificationText(store Store, c Commitment, run *Run) string {
	if run != nil && run.Metadata != nil {
		if text := strings.TrimSpace(run.Metadata["send_to_user"]); text != "" {
			return text
		}
	}
	if store != nil && run != nil && strings.TrimSpace(run.AssistantMessageID) != "" {
		if msg, err := store.GetMessage(run.SessionID, run.AssistantMessageID); err == nil {
			if msg.Metadata != nil {
				if text := strings.TrimSpace(msg.Metadata["send_to_user"]); text != "" {
					return text
				}
			}
			if text := strings.TrimSpace(msg.Content); text != "" {
				return text
			}
		}
	}
	switch c.Status {
	case CommitmentStatusCompleted:
		return "任务已完成。"
	case CommitmentStatusClosed:
		return "任务已停止。"
	case CommitmentStatusWaiting:
		switch c.WaitReason {
		case CommitmentWaitUserInput:
			if strings.TrimSpace(c.OpenQuestion) != "" {
				return strings.TrimSpace(c.OpenQuestion)
			}
			return "任务还需要你的输入才能继续。"
		case CommitmentWaitManualReview:
			return "任务需要你确认后再继续。"
		case CommitmentWaitWorkerOffline:
			return "任务执行中断，服务会尝试恢复；如果仍无法继续，会明确告诉你。"
		}
	}
	return "任务状态有更新。"
}

// queueCommitmentRunNotification writes the user-visible delivery fact before
// trying to deliver it. If the run already committed an assistant report, the
// outbox row is still useful as the durable receipt pointer; delivery then
// marks that existing report rather than creating a duplicate bubble.
func (s *Service) queueCommitmentRunNotification(db *SQLiteStore, lease WorkerLease, run *Run) {
	if db == nil || run == nil {
		return
	}
	c, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	if err != nil {
		return
	}
	notify := false
	kind := "progress"
	switch c.Status {
	case CommitmentStatusCompleted:
		notify, kind = true, "final"
	case CommitmentStatusClosed:
		notify = c.CloseReason != "cancelled"
		kind = "final"
	case CommitmentStatusWaiting:
		notify = c.WaitReason == CommitmentWaitUserInput || c.WaitReason == CommitmentWaitManualReview || c.WaitReason == CommitmentWaitWorkerOffline
		kind = "waiting"
	}
	if !notify {
		return
	}
	body := commitmentNotificationText(s.store, c, run)
	if strings.TrimSpace(body) == "" {
		return
	}
	payload := `{"run_id":` + quoteJSON(run.ID) + `,"assistant_message_id":` + quoteJSON(run.AssistantMessageID) + `,"instance_id":` + quoteJSON(run.InstanceID) + `,"task_outcome":` + quoteJSON(run.Metadata[TaskOutcomeKey]) + `}`
	n := NotificationOutbox{
		ID:           "notice:" + c.ID + ":" + run.ID,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         kind,
		Body:         body,
		Payload:      payload,
	}
	if _, err := db.QueueNotification(context.Background(), n); err != nil {
		// A duplicate stable id means this terminal run was already queued;
		// that row remains the canonical delivery record.
		if !strings.Contains(strings.ToLower(err.Error()), "unique") {
			log.Printf("[commitment] queue notification commitment=%s run=%s failed: %v", c.ID, run.ID, err)
			return
		}
	} else {
		_ = db.AppendCommitmentEvent(context.Background(), c.ID, "notification_queued", "maclawsrv", payload)
	}
	s.processDueCommitmentNotifications(db)
}

// processDueCommitmentNotifications drains durable user notifications. The
// default transport is the canonical assistant message stream: Hub/mobile/GUI
// already recover unread messages from it after reconnecting, so persisting the
// notification there is the minimal no-loss delivery path.
func (s *Service) processDueCommitmentNotifications(db *SQLiteStore) {
	if s == nil || db == nil {
		return
	}
	items, err := db.ListDueNotifications(context.Background(), time.Now().UTC(), 20)
	if err != nil {
		log.Printf("[commitment] list notifications failed: %v", err)
		return
	}
	for _, n := range items {
		if err := s.deliverCommitmentNotification(db, n); err != nil {
			backoff := time.Minute
			if n.Attempts > 0 {
				shift := n.Attempts
				if shift > 5 {
					shift = 5
				}
				backoff = time.Minute << shift
			}
			if err := db.RetryNotification(context.Background(), n.ID, time.Now().UTC().Add(backoff)); err != nil {
				log.Printf("[commitment] retry notification id=%s failed: %v", n.ID, err)
			}
			continue
		}
		if err := db.MarkNotificationSent(context.Background(), n.ID); err != nil {
			log.Printf("[commitment] mark notification sent id=%s failed: %v", n.ID, err)
		}
	}
}

func (s *Service) deliverCommitmentNotification(db *SQLiteStore, n NotificationOutbox) error {
	if s == nil || s.store == nil || db == nil {
		return fmt.Errorf("notification store unavailable")
	}
	c, err := db.GetCommitment(context.Background(), n.CommitmentID)
	if err != nil {
		return err
	}
	var payload struct {
		RunID              string `json:"run_id"`
		AssistantMessageID string `json:"assistant_message_id"`
		InstanceID         string `json:"instance_id"`
		TaskOutcome        string `json:"task_outcome"`
	}
	_ = json.Unmarshal([]byte(n.Payload), &payload)
	sessionID := strings.TrimSpace(c.SessionID)
	if strings.TrimSpace(payload.AssistantMessageID) != "" && sessionID != "" {
		if msg, err := s.store.GetMessage(sessionID, payload.AssistantMessageID); err == nil {
			visible := strings.TrimSpace(msg.Content)
			if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["send_to_user"]) != "" {
				visible = strings.TrimSpace(msg.Metadata["send_to_user"])
			}
			if visible != "" {
				return nil
			}
		}
	}
	if sessionID != "" {
		if msgs, err := s.store.ListMessages(sessionID); err == nil {
			for _, msg := range msgs {
				if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["commitment_notification_id"]) == n.ID {
					return nil
				}
			}
		}
	}
	instanceID := firstNonEmpty(payload.InstanceID, c.BotID)
	if sessionID == "" || strings.TrimSpace(instanceID) == "" {
		return fmt.Errorf("notification destination incomplete")
	}
	metadata := map[string]string{
		"send_to_user":               strings.TrimSpace(n.Body),
		"send_to_user_kind":          "report",
		"commitment_id":              c.ID,
		"commitment_notification_id": n.ID,
	}
	if strings.TrimSpace(payload.TaskOutcome) != "" {
		metadata[TaskOutcomeKey] = payload.TaskOutcome
	}
	msg := Message{
		ID:         NewID("msg"),
		SessionID:  sessionID,
		TenantID:   c.TenantID,
		UserID:     c.UserID,
		InstanceID: instanceID,
		Role:       MessageRoleAssistant,
		OutputType: "text/plain",
		Content:    strings.TrimSpace(n.Body),
		Metadata:   metadata,
		CreatedAt:  s.now(),
	}
	if err := s.store.SaveMessage(msg); err != nil {
		return err
	}
	_ = db.AppendCommitmentEvent(context.Background(), c.ID, "notification_delivered", "maclawsrv", `{"notification_id":`+quoteJSON(n.ID)+`,"message_id":`+quoteJSON(msg.ID)+`}`)
	return nil
}

// handleCommitmentWakeup owns commitment-internal wakeup kinds and delegates
// external facts (notably long jobs) to the host handler. Unknown host kinds
// keep the previous retry behavior because consuming them would lose wakeups
// for a host that was not fully initialized yet.
func (s *Service) handleCommitmentWakeup(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	switch strings.TrimSpace(wakeup.Reason) {
	case "open_recovery":
		return s.executeOpenCommitmentRecovery(ctx, db, c)
	case "user_input_reminder":
		return s.executeUserInputReminder(context.Background(), db, c, wakeup)
	}
	if s.CommitmentWakeupHandler == nil {
		return fmt.Errorf("no commitment wakeup handler for %q", wakeup.Reason)
	}
	return s.CommitmentWakeupHandler(ctx, c, wakeup)
}

// executeOpenCommitmentRecovery starts the first execution attempt for a
// commitment that was created but crashed before BeginExecution. The original
// user message is already in the session; the recovery turn is a host
// continuation, not a duplicate user request.
func (s *Service) executeOpenCommitmentRecovery(ctx context.Context, db *SQLiteStore, c Commitment) error {
	if c.Status != CommitmentStatusOpen {
		return nil
	}
	instanceID, err := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		return fmt.Errorf("recover commitment %s: instance for session %s unavailable: %w", c.ID, c.SessionID, err)
	}
	recoveryMessageID := "commitment-open-recovery:" + c.ID
	meta := map[string]string{
		"commitment_id":       c.ID,
		"commitment_recovery": "1",
		"client_message_id":   recoveryMessageID,
		"bot_id":              c.BotID,
		"bot_origin":          "recovery",
		"task_request":        clipTaskRequest(c.OriginalRequest),
	}
	if strings.TrimSpace(meta["task_request"]) == "" {
		meta["task_request"] = clipTaskRequest(c.CurrentSpec)
	}
	in := PostMessageInput{Content: restartNoticeContinue, ClientMessageID: recoveryMessageID, Metadata: meta}
	_, err = s.PostMessageAsync(context.WithoutCancel(ctx), Principal{TenantID: c.TenantID, UserID: c.UserID}, instanceID, c.SessionID, in)
	if err != nil {
		return err
	}
	_ = db.AppendCommitmentEvent(context.Background(), c.ID, "recovery_started", "maclawsrv", `{"kind":"open_recovery"}`)
	return nil
}

func (s *Service) executeUserInputReminder(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
		return nil
	}
	body := strings.TrimSpace(c.OpenQuestion)
	if body == "" && strings.TrimSpace(c.SessionID) != "" {
		if msgs, err := s.store.ListMessages(c.SessionID); err == nil {
			for i := len(msgs) - 1; i >= 0; i-- {
				msg := msgs[i]
				if msg.Role != MessageRoleAssistant || msg.Metadata == nil {
					continue
				}
				if text := strings.TrimSpace(msg.Metadata["send_to_user"]); text != "" {
					body = text
					break
				}
			}
		}
	}
	if body == "" {
		body = "这项任务还在等你的输入。回复后我会继续。"
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	payload := `{"instance_id":` + quoteJSON(instanceID) + `,"reminder":true,"wakeup_id":` + quoteJSON(wakeup.ID) + `}`
	n := NotificationOutbox{
		ID:           "notice:remind:" + c.ID + ":" + wakeup.ID,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         "waiting",
		Body:         body,
		Payload:      payload,
	}
	if _, err := db.QueueNotification(ctx, n); err != nil && !strings.Contains(strings.ToLower(err.Error()), "unique") {
		return err
	}
	s.processDueCommitmentNotifications(db)
	// Waiting remains durable responsibility. Schedule the next gentle reminder;
	// if the user answers, the commitment leaves user_input and this wakeup
	// becomes a no-op when it fires.
	next := time.Now().UTC().Add(24 * time.Hour)
	fireKey := c.ID + ":user-input-reminder:" + strconv.FormatInt(next.Unix(), 10)
	_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, next)
	return nil
}

// RecoverCommitmentsAtStartup rebuilds durable wakeups and re-dispatches only
// work that provably never started. Interrupted in-progress runs are handled by
// ResumeInterruptedRuns because their trajectory checkpoint is the safer
// continuation boundary.
func (s *Service) RecoverCommitmentsAtStartup(ctx context.Context) int {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0
	}
	items, err := db.ListRecoverableCommitments(ctx, 500)
	if err != nil {
		log.Printf("[commitment] startup recovery scan failed: %v", err)
		return 0
	}
	now := time.Now().UTC()
	actions := 0
	for _, c := range items {
		switch {
		case c.Status == CommitmentStatusOpen:
			fireKey := c.ID + ":open-recovery"
			if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "open_recovery", `{"kind":"never_started"}`, now); err == nil {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput:
			open, err := db.HasOpenWakeup(ctx, c.ID, "user_input_reminder")
			if err == nil && !open {
				fireKey := c.ID + ":user-input-reminder"
				if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, now.Add(30*time.Minute)); err == nil {
					actions++
				}
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitExternalJob:
			open, err := db.HasOpenWakeup(ctx, c.ID, "external_job")
			if err == nil && !open {
				fireKey := c.ID + ":external-job-scan"
				if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "external_job", `{"recovery_scan":true}`, now); err == nil {
					actions++
				}
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause:
			_ = db.AppendCommitmentEvent(ctx, c.ID, "recovery_observed", "maclawsrv", `{"reason":"user_pause"}`)
		case c.Status == CommitmentStatusInProgress && c.ExecutionHealth == CommitmentHealthUnknown:
			_ = db.AppendCommitmentEvent(ctx, c.ID, "recovery_scan", "maclawsrv", `{"reason":"interrupted_run_resume"}`)
		}
	}
	if actions > 0 {
		log.Printf("[commitment] startup recovery scheduled %d wakeup(s)", actions)
		go s.processDueCommitmentWakeups(db)
	}
	return actions
}
