package agentservice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// commitmentWaitingCloseAfter bounds how long the system may keep a duty
// open solely while waiting for a person. Reminders continue inside that
// window; after it the duty must end explicitly instead of occupying the
// task list forever. It is a var so tests can shorten it.
var commitmentWaitingCloseAfter = 72 * time.Hour

// shadowCreateCommitmentForRun is the Phase-0/1 control-plane write. It does
// not change execution semantics yet: every freshly admitted run gains a
// durable commitment row and an execution lease when the backing store is the
// authoritative SQLite store. Intake routing still owns whether a message
// should start a run; this preserves the admitted fact for recovery/routing.
// resolveCommitmentTitleForRun picks the durable business title for a new or
// shadow commitment. Machine-injected control turns (control_input=true) carry
// a short UI label in bot_task (e.g. "自动继续上一步") and must inherit the
// real business title from commitment_title, the parent commitment, or the
// session's most recent non-control commitment instead of overwriting Title.
func resolveCommitmentTitleForRun(ctx context.Context, db *SQLiteStore, p Principal, sessionID string, meta map[string]string, run Run) string {
	if t := strings.TrimSpace(meta["commitment_title"]); t != "" {
		return t
	}
	if t := strings.TrimSpace(run.Metadata["commitment_title"]); t != "" {
		return t
	}
	isControl := false
	switch strings.ToLower(strings.TrimSpace(meta["control_input"])) {
	case "1", "true", "yes":
		isControl = true
	}
	if !isControl {
		switch strings.ToLower(strings.TrimSpace(run.Metadata["control_input"])) {
		case "1", "true", "yes":
			isControl = true
		}
	}
	if isControl && db != nil {
		parentID := strings.TrimSpace(meta["commitment_id"])
		if parentID == "" {
			parentID = strings.TrimSpace(run.Metadata["commitment_id"])
		}
		if parentID != "" {
			if parent, err := db.GetCommitment(ctx, parentID); err == nil {
				if pt := strings.TrimSpace(parent.Title); pt != "" && !isGenericControlTaskTitle(pt) {
					return pt
				}
			}
		}
		if strings.TrimSpace(sessionID) != "" {
			if items, err := db.ListCommitmentsForUser(ctx, p.TenantID, p.UserID, 25); err == nil {
				for _, item := range items {
					if strings.TrimSpace(item.SessionID) != strings.TrimSpace(sessionID) {
						continue
					}
					if pt := strings.TrimSpace(item.Title); pt != "" && !isGenericControlTaskTitle(pt) {
						return pt
					}
				}
			}
		}
	}
	return strings.TrimSpace(run.Metadata[botTaskMetaKey])
}

func isGenericControlTaskTitle(title string) bool {
	switch strings.TrimSpace(title) {
	case "自动继续上一步", "后台任务完成汇报", "后台长任务巡查",
		"Resuming the previous step", "Background task report", "Background job check":
		return true
	default:
		return false
	}
}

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
	title := resolveCommitmentTitleForRun(ctx, db, p, sessionID, meta, run)
	messageID := strings.TrimSpace(userMsg.ID)
	commitmentID := ""
	if scheduleTaskID := strings.TrimSpace(meta["schedule_task"]); scheduleTaskID != "" {
		// A recurring timer is one continuing responsibility. Every occurrence
		// attaches to the schedule-series commitment instead of becoming a new task.
		messageID = ScheduleCommitmentMessageID(scheduleTaskID)
		commitmentID = ScheduleCommitmentID(scheduleTaskID)
	}
	c, created, err := db.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		ID:        commitmentID,
		MessageID: messageID,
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
	_ = db.AttachCommitmentSessionIfEmpty(ctx, c.ID, sessionID)
	workerID := commitmentWorkerID()
	if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", workerID, 10*time.Minute); err != nil {
		log.Printf("[commitment] begin execution commitment=%s run=%s failed: %v", c.ID, run.ID, err)
		return
	}
	if created {
		log.Printf("[commitment] shadow created commitment=%s run=%s bot=%s", c.ID, run.ID, botID)
	}
	clientMsgID := strings.TrimSpace(meta["client_message_id"])
	if strings.TrimSpace(meta["schedule_task"]) == "" && strings.TrimSpace(sessionID) != "" && (clientMsgID == "" || !internalTurnClientMessageID(clientMsgID)) {
		retireSupersededWaitingCommitmentsForSession(ctx, db, p.TenantID, p.UserID, sessionID, c.ID)
	}
}

// retireSupersededWaitingCommitmentsForSession cleanly closes any stale
// waiting (user_input / manual_review) commitments on the same chat session
// once the user has sent a newer chat message in that session, preventing
// ghost "等待回复" cards from lingering in the bot's task list. Background
// waits (timer, external_job, recheck, user_pause) are never touched.
func retireSupersededWaitingCommitmentsForSession(ctx context.Context, db *SQLiteStore, tenantID, userID, sessionID, keepID string) {
	if db == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	items, err := db.ListCommitmentsForUser(ctx, tenantID, userID, 50)
	if err != nil {
		return
	}
	for _, item := range items {
		if item.ID == keepID || strings.TrimSpace(item.SessionID) != strings.TrimSpace(sessionID) {
			continue
		}
		if item.Status != CommitmentStatusWaiting || strings.TrimSpace(item.ActiveRunID) != "" {
			continue
		}
		if item.WaitReason != CommitmentWaitUserInput && item.WaitReason != CommitmentWaitManualReview {
			continue
		}
		if err := db.CancelCommitment(ctx, item.ID, "chat_reply", "superseded by newer chat message"); err == nil {
			log.Printf("[commitment] retired superseded waiting commitment=%s session=%s keep=%s", item.ID, sessionID, keepID)
		}
	}
}

// retireWaitingCommitmentIfAnsweredInChat self-heals a residual waiting
// (user_input / manual_review) commitment when the chat session already has a
// newer real user message posted after the commitment parked.
func retireWaitingCommitmentIfAnsweredInChat(ctx context.Context, db *SQLiteStore, c Commitment) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || strings.TrimSpace(c.ActiveRunID) != "" || strings.TrimSpace(c.SessionID) == "" {
		return false
	}
	if c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview {
		return false
	}
	if c.UpdatedAt.IsZero() {
		return false
	}
	msgs, err := db.ListMessages(strings.TrimSpace(c.SessionID))
	if err != nil {
		return false
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != MessageRoleUser || !m.CreatedAt.After(c.UpdatedAt) {
			continue
		}
		cid := strings.TrimSpace(m.Metadata["client_message_id"])
		if cid != "" && internalTurnClientMessageID(cid) {
			continue
		}
		if err := db.CancelCommitment(ctx, c.ID, "chat_reply", "answered in chat"); err == nil {
			log.Printf("[commitment] self-healed residual waiting commitment=%s answered by msg=%s in session=%s", c.ID, m.ID, c.SessionID)
			return true
		}
		return false
	}
	return false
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
	defer s.runToolSuccess.Delete(run.ID)
	defer s.runDownloadedFacts.Delete(run.ID)
	defer s.runArtifactFacts.Delete(run.ID)
	defer s.runProbeFacts.Delete(run.ID)
	defer clearDesktopRunRequiredEffects(run.ID)
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	runMetaDirty := false
	if raw := lookupDesktopRunRequiredEffects(run.ID); raw != "" {
		if run.Metadata == nil {
			run.Metadata = map[string]string{}
		}
		if strings.TrimSpace(run.Metadata[RequiredEffectsKey]) == "" {
			run.Metadata[RequiredEffectsKey] = raw
			runMetaDirty = true
		}
	}
	// Persist host-measured download facts into the run metadata before the
	// terminal projection: cross-run fact aggregation reads prior runs from the
	// store, so an in-memory-only fact would vanish for the reporting run of a
	// multi-run task.
	for _, measured := range []struct {
		kind string
		pool *sync.Map
	}{{"download_verified", &s.runDownloadedFacts}, {"artifact_verified", &s.runArtifactFacts}} {
		if lines, ok := measured.pool.Load(run.ID); ok {
			if entries, ok := lines.(*[]string); ok {
				s.runDownloadedFactsMu.Lock()
				snapshot := append([]string(nil), (*entries)...)
				s.runDownloadedFactsMu.Unlock()
				if len(snapshot) > 0 {
					facts := metadataVerificationFacts(run)
					changed := false
					for _, line := range snapshot {
						duplicate := false
						for _, existing := range facts {
							if existing.Kind == measured.kind && existing.Summary == line {
								duplicate = true
								break
							}
						}
						if !duplicate {
							facts = append(facts, VerificationFact{Kind: measured.kind, Source: "agent_runtime", Summary: line})
							changed = true
						}
					}
					if changed {
						if run.Metadata == nil {
							run.Metadata = map[string]string{}
						}
						run.Metadata[VerificationFactsKey] = MarshalVerificationFacts(facts)
						runMetaDirty = true
					}
				}
			}
		}
	}
	if value, ok := s.runProbeFacts.Load(run.ID); ok {
		if entries, ok := value.(*[]VerificationFact); ok {
			s.runDownloadedFactsMu.Lock()
			snapshot := append([]VerificationFact(nil), (*entries)...)
			s.runDownloadedFactsMu.Unlock()
			if len(snapshot) > 0 {
				facts := metadataVerificationFacts(run)
				changed := false
				for _, fact := range snapshot {
					duplicate := false
					for _, existing := range facts {
						if existing.Kind == fact.Kind && existing.Summary == fact.Summary {
							duplicate = true
							break
						}
					}
					if !duplicate {
						facts = append(facts, fact)
						changed = true
					}
				}
				if changed {
					if run.Metadata == nil {
						run.Metadata = map[string]string{}
					}
					run.Metadata[VerificationFactsKey] = MarshalVerificationFacts(facts)
					runMetaDirty = true
				}
			}
		}
	}
	if runMetaDirty {
		if err := db.SaveRun(*run); err != nil {
			log.Printf("[commitment] persist terminal metadata run=%s failed: %v", run.ID, err)
		}
	}
	lease, err := db.ActiveLeaseForRun(context.Background(), run.ID)
	if err != nil {
		// The executor outlived its lease (TTL lapse, restart) or the lease was
		// taken over. A finished duty must still reach a terminal state: without
		// a projection the commitment stays open forever, its row never leaves
		// the bot's task list, and the forward-path scan re-runs work that
		// already completed. Reopening the expired lease keeps the ordinary
		// projection path; a duty another attempt took over keeps a newer epoch
		// and is left alone.
		reopened, reopenErr := db.ReopenExpiredExecutionLease(context.Background(), run.ID, 2*time.Minute)
		if reopenErr != nil {
			log.Printf("[commitment] reopen expired lease run=%s failed: %v", run.ID, reopenErr)
			return
		}
		if !reopened {
			return
		}
		lease, err = db.ActiveLeaseForRun(context.Background(), run.ID)
		if err != nil {
			return
		}
	}
	verification := CommitmentVerificationInput{}
	if run.Status == RunStatusSucceeded {
		c, commitmentErr := db.GetCommitment(context.Background(), lease.CommitmentID)
		externalRequired := true
		if commitmentErr == nil {
			externalRequired = commitmentRequiresExternalEvidenceForRun(c, run)
		}
		verification = s.assessRunVerificationEvidence(run, c, externalRequired)
	}
	finishErr := db.FinishExecutionLeaseWithVerificationInput(context.Background(), lease.LeaseID, lease.ExecutionEpoch, string(run.Status), strings.TrimSpace(run.Metadata[TaskOutcomeKey]), run.Error, verification)
	if errors.Is(finishErr, ErrStaleCommitmentEpoch) {
		return
	}
	if finishErr != nil {
		log.Printf("[commitment] finish execution commitment=%s run=%s failed: %v", lease.CommitmentID, run.ID, finishErr)
		return
	}
	// The question the person has to answer belongs on the duty that is
	// waiting for it. Without it the decision model sees only "waiting
	// for your answer" and cannot tell a reply from a new job.
	s.syncCommitmentOpenQuestion(db, lease, run)
	s.parkMachineConditionCommitment(db, lease, run)
	s.retireUnaskedInternalWakeWait(db, lease)
	scheduleTaskID := strings.TrimSpace(run.Metadata["schedule_task"])
	if scheduleTaskID == "" {
		scheduleTaskID = ScheduleTaskIDFromCommitmentID(lease.CommitmentID)
	}
	if scheduleTaskID != "" && run.Status == RunStatusSucceeded {
		if err := db.ReopenScheduleCommitmentAfterRun(context.Background(), lease.CommitmentID, lease.ExecutionEpoch); err != nil && err != ErrStaleCommitmentEpoch {
			log.Printf("[commitment] reopen schedule commitment=%s task=%s failed: %v", lease.CommitmentID, scheduleTaskID, err)
		}
	} else if scheduleTaskID != "" && run.Status == RunStatusFailed && strings.TrimSpace(run.Error) == runRestartStoppedError {
		if err := db.ReopenScheduleCommitmentAfterRestart(context.Background(), lease.CommitmentID, lease.ExecutionEpoch); err != nil && err != ErrStaleCommitmentEpoch {
			log.Printf("[commitment] reopen schedule commitment=%s task=%s after restart failed: %v", lease.CommitmentID, scheduleTaskID, err)
		}
	}
	if run.Status == RunStatusSucceeded && strings.TrimSpace(run.TenantID) != "" && strings.TrimSpace(run.UserID) != "" {
		// Any succeeded run for this user proves their LLM credentials are
		// currently working (e.g. Hub-side OAuth refresh or upstream recovery),
		// so wake any sibling commitments still parked on llm_credential.
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.ResumeLLMCredentialCommitmentsForUser(rctx, run.TenantID, run.UserID)
		cancel()
	}
	if run.Status == RunStatusInterrupted || run.Status == RunStatusPaused || run.Status == RunStatusFailed {
		s.saveCommitmentTerminalCheckpoint(db, lease, run)
	}
	if RunReceiptInFlight(run.ID) {
		// FinishExecution is about to write the canonical receipt via
		// PersistRunReceipt. Defer the notification until that write lands so
		// it sees the receipt's AssistantMessageID instead of emitting a
		// premature fallback bubble (e.g. "任务需要你确认后再继续。" on HTTP 402).
		s.deferredCommitmentNotice.Store(run.ID, lease)
	} else {
		s.queueCommitmentRunNotification(db, lease, run)
	}
	if c, err := db.GetCommitment(context.Background(), lease.CommitmentID); err == nil {
		s.ensureManualReviewRecovery(context.Background(), db, c, time.Minute)
		s.ensureWaitingCommitmentReminder(context.Background(), db, c, commitmentReminderInterval(c))
	}
	// A missed supplement may have reopened the commitment and installed a due
	// recovery wakeup inside the finish transaction. Scan promptly instead of
	// making the user wait for the once-a-minute reconciler. Keep this keyed to
	// an actual open-recovery row so ordinary run completion does not create a
	// scheduler scan for every turn.
	if open, err := db.HasOpenWakeup(context.Background(), lease.CommitmentID, "open_recovery"); err == nil && open {
		go s.processDueCommitmentWakeups(db)
	}
}

// CommitmentBlockerRecheckReason is the wakeup that re-checks a machine
// condition and continues the duty when the machine is back.
const CommitmentBlockerRecheckReason = "blocker_recheck"

// commitmentMachineBlockers are the blocker KINDS that name a machine
// condition: the thing that has to come back may come back on its own.
//
// A person cannot wake a machine that is asleep by typing, and a duty parked
// on such a blocker used to wait for their words (2026-12-13: the Mac mini
// training sat on 「waiting for your answer」 for hours while the machine it
// needed came back on its own). These kinds park the duty on a wait the duty
// can check itself.
//
// The keys are KINDS, not failure classes. What a finished run carries in
// outcome_blocker is the kind the person reads: desktopBlockerKind maps the
// class person_machine_unreachable to the kind person_machine. A map keyed
// by class therefore matched nothing in production, so the machine wait
// never actually happened (2026-12-13).
//
// person_machine is the only kind here. It is the one whose condition can be
// checked on the route the work would take — the person's own computer. The
// bot's own desktop being unavailable (kind computer) needs an admin action
// (move the bot to a node with a desktop service) that no self-check can
// deliver, so it stays a person wait.
var commitmentMachineBlockers = map[string]bool{
	"person_machine": true,
}

// CommitmentMachineTargetKey is the run metadata key that names the machine
// a duty could not reach.
//
// The check asks the person's own computer about exactly that address, so a
// duty is only woken when the machine is really back instead of when the
// route happens to be up.
const CommitmentMachineTargetKey = "outcome_machine_target"

// CommitmentMachineWaitMaxAttempts is how many times a duty checks a machine
// condition before it asks the person.
//
// The count is durable and never restarts: a duty that woke up, found the
// machine still away and went back to sleep must not begin the countdown
// again, or it checks itself every couple of minutes for as long as the
// machine is off (2026-12-13: the same report pasted into the chat over and
// over).
const CommitmentMachineWaitMaxAttempts = 4

// commitmentEventMachineCheck is the event that records one scheduled
// self-check of a machine condition. Its count is the countdown.
const commitmentEventMachineCheck = "machine_check_scheduled"

// parkMachineConditionCommitment moves a duty that is waiting on a machine
// onto the wait it can check itself, and plans the first check.
//
// The check is the whole point: the machine may come back without the person
// doing anything, and a duty that waits for words never notices that.
func (s *Service) parkMachineConditionCommitment(db *SQLiteStore, lease WorkerLease, run *Run) {
	if db == nil || run == nil {
		return
	}
	blocker := strings.TrimSpace(run.Metadata["outcome_blocker"])
	ctx := context.Background()
	// A duty that stopped because the person was using the bot's desktop
	// waits on a condition that clears by itself. Park it on the same
	// self-check wait the machine condition uses, instead of a person wait
	// that only a typed answer could wake.
	askedQuestion := s.askQuestionOfRun(run)
	notifyConditionWait := !s.runHasVisibleAssistantReply(run)
	if isCommitmentDesktopBusyQuestion(askedQuestion) || runDesktopBusy(run, askedQuestion) {
		c, err := db.GetCommitment(ctx, lease.CommitmentID)
		if err != nil {
			return
		}
		if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
			return
		}
		s.parkDesktopBusyCommitment(ctx, db, lease, c, blocker, notifyConditionWait)
		return
	}
	// A run that failed because the LLM API key or OAuth access token was
	// invalid/expired waits for credential recovery (either pushed from the
	// GUI via UpdateUserConfig or refreshed by Hub) and auto-resumes.
	if isLLMCredentialFailureRun(run, askedQuestion) {
		c, err := db.GetCommitment(ctx, lease.CommitmentID)
		if err != nil {
			return
		}
		if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitManualReview && c.WaitReason != CommitmentWaitUserInput) {
			return
		}
		s.parkLLMCredentialCommitment(ctx, db, lease, c, blocker, notifyConditionWait)
		return
	}
	// A run that stopped because the bot's remote desktop machine was
	// temporarily unreachable ("这台内网电脑暂时连不上" / node_offline) waits
	// for the desktop to come back online and auto-resumes.
	if blocker == "desktop_offline" || isDesktopNodeOfflineRun(run, askedQuestion) {
		c, err := db.GetCommitment(ctx, lease.CommitmentID)
		if err != nil {
			return
		}
		if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
			return
		}
		s.parkDesktopOfflineCommitment(ctx, db, lease, c, blocker, notifyConditionWait)
		return
	}
	if blocker == "" || !commitmentMachineBlockers[blocker] {
		return
	}
	c, err := db.GetCommitment(ctx, lease.CommitmentID)
	if err != nil {
		return
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
		return
	}
	// The card names what the duty waits for NOW: the machine. The run's
	// own ask stays in the chat the person read, and a card that still says
	// 「tell me when it is awake」 next to 「waiting for the machine」 asks
	// the person for something the duty does by itself.
	question := "这一步在等那台机器（你那边的机器现在够不到）。我会自己复查，机器回来就接着做。"
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	target := strings.TrimSpace(run.Metadata[CommitmentMachineTargetKey])
	s.parkConditionCommitment(ctx, db, lease, c, CommitmentConditionMachine, question, "", "machine_wait_started", notifyConditionWait,
		func() (int, bool, error) {
			return s.ScheduleMachineCheck(ctx, c.ID, blocker, instanceID, target)
		})
}

func (s *Service) runHasVisibleAssistantReply(run *Run) bool {
	if run == nil || s.store == nil {
		return false
	}
	if strings.TrimSpace(run.SessionID) == "" || strings.TrimSpace(run.AssistantMessageID) == "" {
		return false
	}
	msg, err := s.store.GetMessage(run.SessionID, run.AssistantMessageID)
	if err != nil {
		return false
	}
	if commitmentSilentMessage(&msg) {
		return false
	}
	if msg.Metadata != nil && stripLeadingCompletionStamp(msg.Metadata["send_to_user"]) != "" {
		return true
	}
	return strings.TrimSpace(msg.Content) != ""
}

// parkConditionCommitment is the one path a self-checking condition wait
// takes: move the duty onto CommitmentWaitRecheck, plan the first check,
// and fall back to asking the person when the check cannot be planned or
// the checks ran out. Machine and desktop-busy waits differ only in the
// check they schedule and the wording they show.
func (s *Service) parkConditionCommitment(ctx context.Context, db *SQLiteStore, lease WorkerLease, c Commitment, kind, question, fallbackQuestion, eventType string, notify bool, schedule func() (int, bool, error)) {
	nextAction := commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitRecheck)
	if err := db.SetCommitmentWait(ctx, c.ID, lease.ExecutionEpoch, CommitmentWaitRecheck, nextAction, question); err != nil {
		log.Printf("[commitment] %s wait commitment=%s failed: %v", kind, c.ID, err)
		return
	}
	if schedule == nil {
		return
	}
	attempt, planned, err := schedule()
	if err != nil || !planned {
		if err != nil {
			log.Printf("[commitment] %s wait schedule commitment=%s failed: %v", kind, c.ID, err)
		}
		if ferr := s.FallbackCommitmentToPerson(ctx, c.ID, fallbackQuestion); ferr != nil {
			log.Printf("[commitment] %s wait fallback commitment=%s failed: %v", kind, c.ID, ferr)
		}
		return
	}
	log.Printf("[commitment] %s wait planned commitment=%s attempt=%d", kind, c.ID, attempt)
	_ = db.AppendCommitmentEvent(ctx, c.ID, eventType, "maclawsrv", `{"kind":`+quoteJSON(kind)+`,"attempt":`+strconv.Itoa(attempt)+`}`)
	if notify {
		if updated, gerr := db.GetCommitment(ctx, c.ID); gerr == nil {
			s.queueConditionWaitNotice(ctx, db, updated, kind)
		}
	}
}

// queueConditionWaitNotice tells the person once that a duty entered a
// self-checking wait. The outbox id is stable, so a re-park cannot repeat
// the notice.
func (s *Service) queueConditionWaitNotice(ctx context.Context, db *SQLiteStore, c Commitment, kind string) {
	if db == nil {
		return
	}
	body := "这项任务在等一个会自己恢复的条件，我会自己复查，条件解除就接着做。"
	switch kind {
	case CommitmentConditionDesktopBusy:
		body = "桌面正被你使用，我先等它空出来，会自动继续；你用完了直接告诉我也可以。"
	case CommitmentConditionMachine:
		body = "这一步在等那台机器回来，我会自己复查，机器回来就接着做。"
	case CommitmentConditionDesktopOffline:
		body = "远程桌面暂时连不上，我会定期复查，桌面恢复在线后自动接着做。"
	case CommitmentConditionLLMCredential:
		body = "模型服务凭证暂时失效，凭证恢复或你在客户端重新登录后会自动接着做。"
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	payload := `{"instance_id":` + quoteJSON(instanceID) + `,"commitment_id":` + quoteJSON(c.ID) + `,"session_id":` + quoteJSON(c.SessionID) + `,"bot_id":` + quoteJSON(c.BotID) + `,"condition_kind":` + quoteJSON(kind) + `}`
	n := NotificationOutbox{
		ID:           "notice:condition-wait:" + c.ID + ":" + kind,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         "waiting",
		Body:         body,
		Payload:      payload,
	}
	if _, err := db.QueueNotification(ctx, n); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "unique") {
			log.Printf("[commitment] condition notice commitment=%s failed: %v", c.ID, err)
		}
		return
	}
	s.processDueCommitmentNotifications(db)
}

// ScheduleMachineCheck plans the next self-check of a machine condition.
//
// The duty checks itself: the machine it needs may come back on its own, and
// nobody has to say anything. The check travels the person's own computer,
// because a cloud machine can never see a private address — a check from
// the cloud would say the opposite of the truth.
//
// The count of checks already made is durable and never restarts, so the
// countdown toward asking the person survives the duty waking up, failing
// again and parking once more.
func (s *Service) ScheduleMachineCheck(ctx context.Context, commitmentID, blocker, instanceID, target string) (int, bool, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0, false, fmt.Errorf("commitment store is unavailable")
	}
	commitmentID = strings.TrimSpace(commitmentID)
	prior, err := db.CountCommitmentEvents(ctx, commitmentID, commitmentEventMachineCheck)
	if err != nil {
		return 0, false, err
	}
	attempt := prior + 1
	if attempt > CommitmentMachineWaitMaxAttempts {
		// The duty used up its checks: the caller asks the person.
		return attempt, false, nil
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return attempt, false, err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		// The check belongs to the machine wait and to nothing else: a
		// wakeup on any other duty would wake a duty that is not waiting
		// for a machine, and the handler would find nothing to do.
		return attempt, false, nil
	}
	payload, _ := json.Marshal(map[string]string{
		"condition_kind": CommitmentConditionMachine,
		"blocker":        strings.TrimSpace(blocker),
		"attempt":        strconv.Itoa(attempt),
		"instance_id":    strings.TrimSpace(instanceID),
		"tenant_id":      c.TenantID,
		"user_id":        c.UserID,
		"session_id":     c.SessionID,
		"target":         strings.TrimSpace(target),
	})
	fireKey := commitmentID + ":blocker-recheck:" + strconv.Itoa(attempt)
	delay := commitmentMachineFirstCheckDelay
	if prior > 0 {
		delay = commitmentMachineRecheckDelay(attempt)
	}
	if _, created, err := db.EnsureWakeup(ctx, commitmentID, fireKey, CommitmentBlockerRecheckReason, string(payload), time.Now().UTC().Add(delay)); err != nil {
		return attempt, false, err
	} else if !created {
		// The check is already planned under this fire key: it is
		// planned, but it is not a new check to count.
		return attempt, true, nil
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, commitmentEventMachineCheck, "maclawsrv", `{"attempt":`+strconv.Itoa(attempt)+`,"blocker":`+quoteJSON(blocker)+`}`)
	return attempt, true, nil
}

// commitmentMachineFirstCheckDelay is how long the first check waits. The
// machine may well have come back while the duty was failing, so the first
// check is soon.
const commitmentMachineFirstCheckDelay = 2 * time.Minute

// commitmentMachineRecheckDelay spaces the later checks out: the machine may
// come back in a minute or in an hour, and checking every minute for an
// hour spends the duty's budget on waiting.
func commitmentMachineRecheckDelay(attempt int) time.Duration {
	switch {
	case attempt <= 2:
		return 3 * time.Minute
	case attempt == 3:
		return 8 * time.Minute
	default:
		return 20 * time.Minute
	}
}

// CommitmentConditionDesktopBusy names a wait parked on the person still
// using the bot's desktop. The condition clears when they finish; the duty
// checks itself and continues without a typed reply.
const (
	CommitmentConditionMachine         = "machine"
	CommitmentConditionDesktopBusy     = "desktop_busy"
	CommitmentConditionDesktopOffline  = "desktop_offline"
	CommitmentConditionLLMCredential   = "llm_credential"
	CommitmentDesktopBusyMaxAttempts   = 6
	CommitmentDesktopOfflineMaxAttempts = 12
	CommitmentLLMCredentialMaxAttempts = 12

	commitmentEventDesktopBusyCheck     = "desktop_busy_check_scheduled"
	commitmentEventDesktopOfflineCheck  = "desktop_offline_check_scheduled"
	commitmentEventLLMCredentialCheck   = "llm_credential_check_scheduled"
	commitmentDesktopBusyFirstDelay     = time.Minute
	commitmentDesktopOfflineFirstDelay  = 2 * time.Minute
	commitmentLLMCredentialFirstDelay   = 3 * time.Minute
	CommitmentDesktopBusyFallbackAsk    = "桌面上你的事做完了吗？用完了桌面就跟我说一声，或者点下面的选项，我就接着做。"
	CommitmentDesktopOfflineFallbackAsk = "远程桌面一直没连上。等桌面恢复在线后跟我说一声，我就接着做。"
	CommitmentLLMCredentialFallbackAsk  = "模型服务凭证一直未恢复，请在客户端重新登录或更新 API Key 后告诉我，我就接着做。"
)

// commitmentDesktopBusyWords are the host's own sentences for a desktop the
// person is using, or a desktop already handed to the person. The duty stops
// before its next step and waits for the desktop to come back.
var commitmentDesktopBusyWords = []string{
	"你正在用这个桌面", "你在用这个桌面", "你正在操作这个桌面", "你在操作这个桌面",
	"桌面一直被占着", "用户正在操作这台桌面", "用户正在接管这个桌面",
	"桌面已经交给你了", "等你交还", "交还桌面", "交还给我", "用完桌面",
}

func isCommitmentDesktopBusyQuestion(question string) bool {
	text := strings.TrimSpace(question)
	if text == "" {
		return false
	}
	for _, word := range commitmentDesktopBusyWords {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// runDesktopBusy reports whether the host recorded this run as stopped by a
// person using the desktop.
func runDesktopBusy(run *Run, question string) bool {
	if run != nil && DesktopStopCause != nil {
		if code, ok := DesktopStopCause(run.ID); ok && strings.TrimSpace(code) == "person_busy" {
			return true
		}
	}
	return isCommitmentDesktopBusyQuestion(question)
}

// parkDesktopBusyCommitment moves a person-busy wait onto the self-checking
// condition wait and plans the first check. When the checks run out (or
// cannot be planned) the person is asked in their own words with the
// suggested resume answer, instead of leaving the duty waiting for a button.
func (s *Service) parkDesktopBusyCommitment(ctx context.Context, db *SQLiteStore, lease WorkerLease, c Commitment, blocker string, notify bool) {
	question := "这一步在等你先用完桌面（你正在用这个桌面）。我会自己复查，桌面空出来就接着做。"
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	s.parkConditionCommitment(ctx, db, lease, c, CommitmentConditionDesktopBusy, question, CommitmentDesktopBusyFallbackAsk, "desktop_busy_wait_started", notify,
		func() (int, bool, error) {
			return s.ScheduleDesktopBusyCheck(ctx, c.ID, blocker, instanceID)
		})
}

// ScheduleDesktopBusyCheck plans the next self-check of a desktop-busy wait.
// Its attempt count is separate from the machine wait, durable per
// commitment, and never restarts on a re-park.
func (s *Service) ScheduleDesktopBusyCheck(ctx context.Context, commitmentID, blocker, instanceID string) (int, bool, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0, false, fmt.Errorf("commitment store is unavailable")
	}
	commitmentID = strings.TrimSpace(commitmentID)
	prior, err := db.CountCommitmentEvents(ctx, commitmentID, commitmentEventDesktopBusyCheck)
	if err != nil {
		return 0, false, err
	}
	attempt := prior + 1
	if attempt > CommitmentDesktopBusyMaxAttempts {
		return attempt, false, nil
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return attempt, false, err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		return attempt, false, nil
	}
	payload, _ := json.Marshal(map[string]string{
		"condition_kind": CommitmentConditionDesktopBusy,
		"blocker":        strings.TrimSpace(blocker),
		"attempt":        strconv.Itoa(attempt),
		"instance_id":    strings.TrimSpace(instanceID),
		"tenant_id":      c.TenantID,
		"user_id":        c.UserID,
		"session_id":     c.SessionID,
	})
	fireKey := commitmentID + ":desktop-busy-recheck:" + strconv.Itoa(attempt)
	delay := commitmentDesktopBusyFirstDelay
	if prior > 0 {
		delay = commitmentDesktopBusyRecheckDelay(attempt)
	}
	if _, created, err := db.EnsureWakeup(ctx, commitmentID, fireKey, CommitmentBlockerRecheckReason, string(payload), time.Now().UTC().Add(delay)); err != nil {
		return attempt, false, err
	} else if !created {
		return attempt, true, nil
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, commitmentEventDesktopBusyCheck, "maclawsrv", `{"attempt":`+strconv.Itoa(attempt)+`}`)
	return attempt, true, nil
}

func commitmentDesktopBusyRecheckDelay(attempt int) time.Duration {
	switch {
	case attempt <= 2:
		return 3 * time.Minute
	case attempt <= 4:
		return 10 * time.Minute
	default:
		return 20 * time.Minute
	}
}

func isDesktopNodeOfflineText(text string) bool {
	if strings.Contains(text, "这台内网电脑暂时连不上") {
		return true
	}
	low := strings.ToLower(text)
	return strings.Contains(low, "node_offline") || strings.Contains(low, "desktop_node_offline")
}

func isDesktopNodeOfflineRun(run *Run, askedQuestion string) bool {
	if run == nil {
		return false
	}
	if isDesktopNodeOfflineText(askedQuestion) || isDesktopNodeOfflineText(run.Error) {
		return true
	}
	if DesktopStopCause != nil {
		if code, ok := DesktopStopCause(run.ID); ok && strings.TrimSpace(code) == "desktop_offline" {
			return true
		}
	}
	return false
}

func isLLMCredentialFailureText(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return false
	}
	if strings.Contains(s, "模型服务 认证失败") || strings.Contains(s, "API Key 无效或已过期") {
		return true
	}
	low := strings.ToLower(s)
	for _, needle := range []string{
		"invalid access token",
		"invalid_api_key",
		"invalid api key",
		"incorrect api key",
		"token has expired",
		"access token expired",
		"expired access token",
		"oauth2 access token could not be validated",
		"http 401",
		"status 401",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func isLLMCredentialFailureRun(run *Run, askedQuestion string) bool {
	if run == nil {
		return false
	}
	if run.Status != RunStatusFailed && run.Status != RunStatusPaused {
		return false
	}
	return isLLMCredentialFailureText(run.Error) || isLLMCredentialFailureText(askedQuestion)
}

func (s *Service) parkDesktopOfflineCommitment(ctx context.Context, db *SQLiteStore, lease WorkerLease, c Commitment, blocker string, notify bool) {
	question := "远程桌面暂时连不上，我会自己复查，桌面恢复在线后自动接着做。"
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	s.parkConditionCommitment(ctx, db, lease, c, CommitmentConditionDesktopOffline, question, CommitmentDesktopOfflineFallbackAsk, "desktop_offline_wait_started", notify,
		func() (int, bool, error) {
			return s.ScheduleDesktopOfflineCheck(ctx, c.ID, blocker, instanceID)
		})
}

// ScheduleDesktopOfflineCheck plans the next self-check for an unreachable
// remote desktop. Uses a 24-hour rolling attempt count so recurring schedules
// get a fresh recovery budget each day.
func (s *Service) ScheduleDesktopOfflineCheck(ctx context.Context, commitmentID, blocker, instanceID string) (int, bool, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0, false, fmt.Errorf("commitment store is unavailable")
	}
	commitmentID = strings.TrimSpace(commitmentID)
	now := time.Now().UTC()
	prior, err := db.CountCommitmentEventsSince(ctx, commitmentID, commitmentEventDesktopOfflineCheck, now.Add(-24*time.Hour))
	if err != nil {
		return 0, false, err
	}
	attempt := prior + 1
	if attempt > CommitmentDesktopOfflineMaxAttempts {
		return attempt, false, nil
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return attempt, false, err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		return attempt, false, nil
	}
	payload, _ := json.Marshal(map[string]string{
		"condition_kind": CommitmentConditionDesktopOffline,
		"blocker":        strings.TrimSpace(blocker),
		"attempt":        strconv.Itoa(attempt),
		"instance_id":    strings.TrimSpace(instanceID),
		"tenant_id":      c.TenantID,
		"user_id":        c.UserID,
		"session_id":     c.SessionID,
	})
	fireKey := commitmentID + ":desktop-offline-recheck:" + strconv.Itoa(c.ExecutionEpoch) + ":" + strconv.Itoa(attempt)
	delay := commitmentDesktopOfflineFirstDelay
	if prior > 0 {
		delay = commitmentDesktopOfflineRecheckDelay(attempt)
	}
	if _, created, err := db.EnsureWakeup(ctx, commitmentID, fireKey, CommitmentBlockerRecheckReason, string(payload), now.Add(delay)); err != nil {
		return attempt, false, err
	} else if !created {
		return attempt, true, nil
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, commitmentEventDesktopOfflineCheck, "maclawsrv", `{"attempt":`+strconv.Itoa(attempt)+`}`)
	return attempt, true, nil
}

func commitmentDesktopOfflineRecheckDelay(attempt int) time.Duration {
	switch {
	case attempt <= 2:
		return 3 * time.Minute
	case attempt <= 4:
		return 5 * time.Minute
	case attempt <= 7:
		return 10 * time.Minute
	default:
		return 15 * time.Minute
	}
}

func (s *Service) parkLLMCredentialCommitment(ctx context.Context, db *SQLiteStore, lease WorkerLease, c Commitment, blocker string, notify bool) {
	question := "模型服务凭证暂时失效，凭证恢复或客户端重新登录后会自动接着做。"
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	s.parkConditionCommitment(ctx, db, lease, c, CommitmentConditionLLMCredential, question, CommitmentLLMCredentialFallbackAsk, "llm_credential_wait_started", notify,
		func() (int, bool, error) {
			return s.ScheduleLLMCredentialCheck(ctx, c.ID, blocker, instanceID)
		})
}

// ScheduleLLMCredentialCheck plans the next self-check for an expired/invalid
// LLM credential. GUI config updates also wake parked commitments immediately
// via ResumeLLMCredentialCommitmentsForUser.
func (s *Service) ScheduleLLMCredentialCheck(ctx context.Context, commitmentID, blocker, instanceID string) (int, bool, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0, false, fmt.Errorf("commitment store is unavailable")
	}
	commitmentID = strings.TrimSpace(commitmentID)
	now := time.Now().UTC()
	prior, err := db.CountCommitmentEventsSince(ctx, commitmentID, commitmentEventLLMCredentialCheck, now.Add(-24*time.Hour))
	if err != nil {
		return 0, false, err
	}
	attempt := prior + 1
	if attempt > CommitmentLLMCredentialMaxAttempts {
		return attempt, false, nil
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return attempt, false, err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		return attempt, false, nil
	}
	payload, _ := json.Marshal(map[string]string{
		"condition_kind": CommitmentConditionLLMCredential,
		"blocker":        strings.TrimSpace(blocker),
		"attempt":        strconv.Itoa(attempt),
		"instance_id":    strings.TrimSpace(instanceID),
		"tenant_id":      c.TenantID,
		"user_id":        c.UserID,
		"session_id":     c.SessionID,
		"parked_at":      strconv.FormatInt(now.Unix(), 10),
	})
	fireKey := commitmentID + ":llm-credential-recheck:" + strconv.Itoa(c.ExecutionEpoch) + ":" + strconv.Itoa(attempt)
	delay := commitmentLLMCredentialFirstDelay
	if prior > 0 {
		delay = commitmentLLMCredentialRecheckDelay(attempt)
	}
	if _, created, err := db.EnsureWakeup(ctx, commitmentID, fireKey, CommitmentBlockerRecheckReason, string(payload), now.Add(delay)); err != nil {
		return attempt, false, err
	} else if !created {
		return attempt, true, nil
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, commitmentEventLLMCredentialCheck, "maclawsrv", `{"attempt":`+strconv.Itoa(attempt)+`}`)
	return attempt, true, nil
}

func commitmentLLMCredentialRecheckDelay(attempt int) time.Duration {
	switch {
	case attempt <= 2:
		return 5 * time.Minute
	case attempt <= 5:
		return 10 * time.Minute
	case attempt <= 8:
		return 20 * time.Minute
	default:
		return 30 * time.Minute
	}
}

// ResumeLLMCredentialCommitmentsForUser immediately resumes any commitments
// belonging to (tenantID, userID) that are parked waiting for LLM credential
// recovery. Called when the GUI or operator updates the user's LLM config.
func (s *Service) ResumeLLMCredentialCommitmentsForUser(ctx context.Context, tenantID, userID string) int {
	if s == nil {
		return 0
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	waiting, err := db.ListWaitingRecheckCommitmentsForUser(ctx, tenantID, userID, 50)
	if err != nil || len(waiting) == 0 {
		return 0
	}
	resumed := 0
	for _, c := range waiting {
		okWake, err := db.HasPendingConditionRecheckWakeup(ctx, c.ID, CommitmentConditionLLMCredential)
		if err != nil || !okWake {
			continue
		}
		if err := s.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "模型服务凭证已更新恢复，接着做刚才中断的任务。"); err != nil {
			log.Printf("[commitment] resume llm_credential commitment=%s failed: %v", c.ID, err)
			continue
		}
		log.Printf("[commitment] resumed llm_credential commitment=%s", c.ID)
		resumed++
	}
	return resumed
}

// ResumeCommitmentAfterConditionCleared continues a duty whose machine
// condition cleared.
//
// This is the other half of the machine wait: the duty checked, the machine
// is back, and the work continues without the person typing anything. The
// note is what the duty's own turn reads, so it says what happened.
func (s *Service) ResumeCommitmentAfterConditionCleared(ctx context.Context, commitmentID, note string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return fmt.Errorf("commitment store is unavailable")
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		return nil
	}
	return s.resumeCommitmentWithNote(ctx, db, c, note, "condition_cleared", "recheck")
}

// FallbackCommitmentToPerson parks a machine wait as a person wait.
//
// A machine wait that never ends is a duty nobody is watching: after enough
// checks the person is asked, and the duty waits for their words.
func (s *Service) FallbackCommitmentToPerson(ctx context.Context, commitmentID, question string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return fmt.Errorf("commitment store is unavailable")
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return err
	}
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitRecheck {
		return nil
	}
	if s.commitmentIsUnaskedInternalWake(ctx, db, c) {
		return db.CancelCommitment(ctx, c.ID, "internal_wake_blocked", "internal hub wake machine recheck gave up")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		question = "我一直没能连上那台机器。你确认一下它开着、和你这台电脑在同一个网段，我就接着做。"
	}
	nextAction := commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitUserInput)
	// SetCommitmentWait clears the answer policy in the same statement: the
	// default that belonged to the machine wait must not fire on the person
	// wait.
	if err := db.SetCommitmentWait(ctx, c.ID, c.ExecutionEpoch, CommitmentWaitUserInput, nextAction, question); err != nil {
		return err
	}
	_ = db.AppendCommitmentEvent(ctx, c.ID, "machine_wait_gave_up", "maclawsrv", `{"question":`+quoteJSON(question)+`}`)
	if updated, err := db.GetCommitment(ctx, c.ID); err == nil {
		s.ensureWaitingCommitmentReminder(ctx, db, updated, 2*time.Minute)
	}
	return nil
}

// syncCommitmentOpenQuestion records the question a parked duty is waiting
// on, and clears it when the wait is over.
//
// The question is what the person has to answer, so the decision model can
// see it. Without it, "waiting for your answer" is all the classifier gets,
// and a reply to that question looks like a new job (2026-12-13: the bot
// asked 「你到 Windows 前跟我说一声，我再开隧道」, the person answered
// 「已经在电脑 前面了」, and a second task was opened for those words while
// the first one waited for an answer that had already arrived).
//
// The wait ends in two ways: the duty leaves the waiting state, or it asks
// a new question. Both write, so the question on the row is always the one
// that is actually open.
func (s *Service) syncCommitmentOpenQuestion(db *SQLiteStore, lease WorkerLease, run *Run) {
	if db == nil || run == nil || strings.TrimSpace(lease.CommitmentID) == "" {
		return
	}
	ctx := context.Background()
	c, err := db.GetCommitment(ctx, lease.CommitmentID)
	if err != nil {
		return
	}
	stillWaitingForAnswer := c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput
	question := ""
	if c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitUserInput || (c.WaitReason == CommitmentWaitManualReview && run.Status != RunStatusFailed)) {
		// A run that parked without naming the question keeps the one on
		// the record (and its contract): it is still the question this duty
		// is waiting on, and a question nobody can name helps nobody.
		// A failed run (e.g. HTTP 402) that fell into manual_review did NOT
		// ask a question and must clear any previously-answered open_question.
		question = s.askQuestionOfRun(run)
		if question == "" {
			if stillWaitingForAnswer && strings.TrimSpace(c.OpenQuestion) == "" {
				// Never leave a waiting/user_input card with an empty question:
				// otherwise the UI shows "需要你回复" above a plain report statement
				// and the person has no idea what to answer.
				question = commitmentActionablePromptForOutcome(c, run.Metadata[TaskOutcomeKey])
			}
			if question == "" {
				return
			}
		}
	}
	if strings.TrimSpace(c.OpenQuestion) != question {
		if err := db.SetCommitmentOpenQuestion(ctx, lease.CommitmentID, lease.ExecutionEpoch, question); err != nil {
			log.Printf("[commitment] open question commitment=%s failed: %v", lease.CommitmentID, err)
		}
	}
	if !stillWaitingForAnswer {
		// The wait ended or changed kind: the old question's default must not
		// fire on a later, different wait.
		if err := db.SetCommitmentAnswerPolicy(ctx, c.ID, lease.ExecutionEpoch, AnswerRequirementRequired, "", time.Time{}); err != nil && err != ErrStaleCommitmentEpoch {
			log.Printf("[commitment] clear answer policy commitment=%s failed: %v", c.ID, err)
		}
		return
	}
	// The same question carries its waiting contract: whether the person
	// must answer, or which safe option the host continues with when they
	// stay silent. Questions without a declared default stay required.
	requirement, defaultAnswer, applyAt := s.answerPolicyOfRun(c, run, question)
	if err := db.SetCommitmentAnswerPolicy(ctx, c.ID, lease.ExecutionEpoch, requirement, defaultAnswer, applyAt); err != nil && err != ErrStaleCommitmentEpoch {
		log.Printf("[commitment] answer policy commitment=%s failed: %v", c.ID, err)
	}
	if requirement == AnswerRequirementDefaultable && defaultAnswer != "" &&
		(c.AnswerRequirement != AnswerRequirementDefaultable || c.DefaultAnswer != defaultAnswer || !c.DefaultApplyAt.Equal(applyAt)) {
		// One event per offered default: the metrics denominator counts
		// questions a default could have answered, not sync passes.
		_ = db.AppendCommitmentEvent(ctx, c.ID, commitmentEventAnswerDefaultOffered, "maclawsrv", `{"answer":`+quoteJSON(defaultAnswer)+`,"apply_at":`+strconv.FormatInt(applyAt.Unix(), 10)+`}`)
	}
}

// answerPolicyOfRun derives the waiting contract of the question this run
// put to the person. The ask's own metadata is authoritative: a default is
// only set when the model declared one, and the host safety gate still runs
// here because the policy also guards a recovered question.
func (s *Service) answerPolicyOfRun(c Commitment, run *Run, question string) (string, string, time.Time) {
	var meta map[string]string
	if msg, err := s.store.GetMessage(run.SessionID, run.AssistantMessageID); err == nil {
		meta = msg.Metadata
	}
	inputType := strings.TrimSpace(meta[metaAskUserInputType])
	options := parsePendingAskUserOptions(meta[metaAskUserOptionsJSON])
	defaultOption := strings.TrimSpace(meta[metaAskUserDefaultAnswer])
	askedAt := parsePendingAskTime(meta[metaAskUserAskedAt])
	if askedAt.IsZero() {
		// Fall back to the commitment's own timestamp, not now(): a moving
		// fallback would shift applyAt on every sync pass and record the
		// offered-default event again for the same question.
		askedAt = c.UpdatedAt
		if askedAt.IsZero() {
			askedAt = time.Now().UTC()
		}
	}
	applyAtHint := parsePendingAskTime(meta[metaAskUserDefaultApplyAt])
	afterSeconds := 0
	if applyAtHint.After(askedAt) {
		afterSeconds = int(applyAtHint.Sub(askedAt).Seconds())
	}
	requirement, defaultAnswer, after := NormalizeAnswerRequirement(
		inputType, question, options, defaultOption,
		strings.TrimSpace(meta[metaAskUserTakeover]) == "1",
		strings.TrimSpace(meta[metaAskUserHandoffAnswers]) == "1",
		strings.TrimSpace(meta[metaAskUserSecretName]),
		afterSeconds,
	)
	if requirement != AnswerRequirementDefaultable || defaultAnswer == "" {
		return AnswerRequirementRequired, "", time.Time{}
	}
	applyAt := applyAtHint
	if applyAt.IsZero() || !applyAt.After(askedAt) {
		applyAt = askedAt.Add(after)
	}
	return requirement, defaultAnswer, applyAt
}

// askQuestionOfRun reads the question this run put to the person.
//
// The explicit ask is the question. When the run ended on a report instead
// of an ask, the sentence the person read is the closest thing to one, and
// it is only used when the run was waiting for an answer: a report is not a
// question, and putting one in the record would send the decision model
// after a question nobody asked.
func (s *Service) askQuestionOfRun(run *Run) string {
	if run == nil || s.store == nil || run.Status == RunStatusFailed {
		return ""
	}
	outcome := strings.TrimSpace(run.Metadata[TaskOutcomeKey])
	if msg, err := s.store.GetMessage(run.SessionID, run.AssistantMessageID); err == nil && msg.Metadata != nil {
		if q := strings.TrimSpace(msg.Metadata[metaAskUserQuestion]); q != "" {
			return q
		}
		asked := outcome == TaskOutcomeAwaitingUser || strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "ask"
		if asked {
			if q := strings.TrimSpace(msg.Metadata["send_to_user"]); q != "" {
				return q
			}
		}
	}
	// The ask_user tool keeps its question on the session, so a run that
	// asked through the tool still leaves the question on the record.
	if sess, err := s.store.GetSession(run.TenantID, run.UserID, run.InstanceID, run.SessionID); err == nil {
		if sess.PendingAsk != nil {
			if q := strings.TrimSpace(sess.PendingAsk.Question); q != "" {
				return q
			}
		}
		if sess.Metadata != nil {
			if q := strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserQuestion]); q != "" {
				return q
			}
		}
	}
	return ""
}

func commitmentWaitSubject(c Commitment) string {
	if title := strings.TrimSpace(commitmentWaitTitle(c)); title != "" &&
		!strings.HasPrefix(title, "这一轮是例行检查") &&
		!strings.HasPrefix(title, "主人在群聊里说了话") &&
		!strings.HasPrefix(title, "你的 Hub 信箱里") &&
		!strings.HasPrefix(title, "转发主人通知") {
		return "「" + title + "」"
	}
	return "这项任务"
}

const (
	legacyOutcomePromptPartial     = "这项任务只完成了一部分，需要我继续处理剩余部分，还是先到这里就行？"
	legacyOutcomePromptUnverified  = "这项任务的结果还没完全核实，需要我再检查一遍，还是这样就可以了？"
	legacyOutcomePromptBlocked     = "这一步遇到阻碍停下来了，需要我换种方式重试，还是先停止？"
	legacyOutcomePromptUnconfirmed = "这一步还没确认提交成功，需要我重新检查并补发，还是先不管？"
)

// commitmentActionablePromptForOutcome supplies a clear, actionable question
// derived purely from the structured TaskOutcome enum when a run parks in
// waiting/user_input without having asked an explicit question.
func commitmentActionablePromptForOutcome(c Commitment, taskOutcome string) string {
	subject := commitmentWaitSubject(c)
	switch strings.TrimSpace(taskOutcome) {
	case TaskOutcomePartial:
		return subject + "只完成了一部分，需要我继续处理剩余部分，还是先到这里就行？"
	case TaskOutcomeUnverified:
		return subject + "的结果还没完全核实，需要我再检查一遍，还是这样就可以了？"
	case TaskOutcomeBlocked:
		if subject == "这项任务" {
			return legacyOutcomePromptBlocked
		}
		return subject + "遇到阻碍停下来了，需要我换种方式重试，还是先停止？"
	case TaskOutcomeNotSubmitted, TaskOutcomeUnconfirmed:
		if subject == "这项任务" {
			return legacyOutcomePromptUnconfirmed
		}
		return subject + "还没确认提交成功，需要我重新检查并补发，还是先不管？"
	default:
		return ""
	}
}

const commitmentResultExcerptPrefix = "上次整理的结果：\n"

func isHostOutcomeResultPrompt(c Commitment, body string) bool {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return false
	}
	return trimmed == legacyOutcomePromptUnverified ||
		trimmed == legacyOutcomePromptPartial ||
		trimmed == strings.TrimSpace(commitmentActionablePromptForOutcome(c, TaskOutcomeUnverified)) ||
		trimmed == strings.TrimSpace(commitmentActionablePromptForOutcome(c, TaskOutcomePartial))
}

func (s *Service) latestCommitmentResultExcerpt(c Commitment, excludeBody string) string {
	if s == nil || s.store == nil || strings.TrimSpace(c.SessionID) == "" {
		return ""
	}
	msgs, err := s.store.ListMessages(c.SessionID)
	if err != nil {
		return ""
	}
	excludeBody = strings.TrimSpace(excludeBody)
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != MessageRoleAssistant {
			continue
		}
		if msg.Metadata != nil && (strings.TrimSpace(msg.Metadata["commitment_reminder"]) == "1" || strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "reminder") {
			continue
		}
		text := ""
		if msg.Metadata != nil {
			text = strings.TrimSpace(msg.Metadata["send_to_user"])
		}
		if text == "" {
			text = strings.TrimSpace(msg.Content)
		}
		if text == "" || text == excludeBody || isHostOutcomeResultPrompt(c, text) || strings.HasPrefix(text, commitmentResultExcerptPrefix) || text == "服务刚重启，这项任务接着做。" {
			continue
		}
		return clipVerificationEvidence(text, 600)
	}
	return ""
}

// qualifyGenericCommitmentPrompt upgrades legacy anonymous host-generated
// open_question rows already stored in SQLite so reminders name the task.
func qualifyGenericCommitmentPrompt(c Commitment, body string) string {
	subject := commitmentWaitSubject(c)
	if subject == "这项任务" {
		return body
	}
	switch strings.TrimSpace(body) {
	case legacyOutcomePromptPartial:
		return subject + "只完成了一部分，需要我继续处理剩余部分，还是先到这里就行？"
	case legacyOutcomePromptUnverified:
		return subject + "的结果还没完全核实，需要我再检查一遍，还是这样就可以了？"
	case legacyOutcomePromptBlocked:
		return subject + "遇到阻碍停下来了，需要我换种方式重试，还是先停止？"
	case legacyOutcomePromptUnconfirmed:
		return subject + "还没确认提交成功，需要我重新检查并补发，还是先不管？"
	default:
		return body
	}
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
	// The wakeup scan doubles as the schedule_timer clock edge, so the tick
	// must be well under the one-minute granularity of calendar specs. Lease
	// expiry and notification scans are cheap SQL and benefit from the same
	// responsiveness.
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	lastForwardPathScan := time.Time{}
	for {
		select {
		case <-ticker.C:
			now := time.Now().UTC()
			if n, err := db.ReconcileCommitmentLeasesPeriodic(context.Background(), now); err != nil {
				log.Printf("[commitment] lease reconciliation failed: %v", err)
			} else if n > 0 {
				log.Printf("[commitment] marked %d in-progress commitment(s) unknown after lease expiry", n)
			}
			if now.Sub(lastForwardPathScan) >= time.Minute {
				lastForwardPathScan = now
				if n := s.recoverCommitmentsMissingForwardPath(context.Background(), db, now, 200); n > 0 {
					log.Printf("[commitment] forward-path recovery applied %d action(s)", n)
				}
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

// ensureCommitmentForActiveRun backfills the control-plane row for a run that
// was admitted before commitment shadow writing existed, or whose lease write
// was lost during an upgrade. Supplement durability must not depend on that
// accident: the original user message/run metadata becomes the idempotent
// ingress key, then the active run receives its missing lease.
func (s *Service) ensureCommitmentForActiveRun(ctx context.Context, p Principal, instanceID string, run Run) (Commitment, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return Commitment{}, fmt.Errorf("commitment store is unavailable")
	}
	if c, err := db.CommitmentForRun(ctx, run.ID); err == nil {
		return c, nil
	} else if !errors.Is(err, ErrCommitmentNotFound) {
		return Commitment{}, err
	}
	botID := strings.TrimSpace(run.Metadata["bot_id"])
	if botID == "" {
		botID = strings.TrimSpace(instanceID)
	}
	request := strings.TrimSpace(run.Metadata[botTaskMetaKey])
	messageID := strings.TrimSpace(run.UserMessageID)
	if messageID != "" {
		if original, err := s.store.GetMessage(run.SessionID, messageID); err == nil && strings.TrimSpace(original.Content) != "" {
			request = strings.TrimSpace(original.Content)
		}
	}
	if request == "" {
		request = "run " + run.ID
	}
	if messageID == "" {
		messageID = run.ID + ":original"
	}
	c, _, err := db.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: messageID,
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: run.SessionID,
		Title:     strings.TrimSpace(run.Metadata[botTaskMetaKey]),
		Request:   request,
	})
	if err != nil {
		return Commitment{}, err
	}
	if _, err := db.BeginExecution(ctx, c.ID, run.ID, "maclawsrv", commitmentWorkerID(), 10*time.Minute); err != nil {
		return Commitment{}, err
	}
	return c, nil
}

// recordCommitmentSpecPresented is the durable proof that a continuation run
// received the commitment's current spec as execution input. It intentionally
// records version/hash rather than duplicating the spec text in the event log.
func (s *Service) recordCommitmentSpecPresented(ctx context.Context, meta map[string]string, run Run) {
	if s == nil || strings.TrimSpace(run.ID) == "" || meta == nil {
		return
	}
	spec := strings.TrimSpace(meta["commitment_current_spec"])
	if spec == "" {
		return
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	commitmentID := strings.TrimSpace(meta["commitment_id"])
	if commitmentID == "" {
		if c, err := db.CommitmentForRun(ctx, run.ID); err == nil {
			commitmentID = c.ID
		}
	}
	if commitmentID == "" {
		return
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte(spec))
	payload := `{"run_id":` + quoteJSON(run.ID) + `,"spec_version":` + fmt.Sprintf("%d", c.SpecVersion) + `,"spec_sha256":` + quoteJSON(fmt.Sprintf("%x", sum[:])) + `}`
	if err := db.AppendCommitmentEvent(context.Background(), c.ID, "requirements_presented", "maclawsrv", payload); err != nil {
		log.Printf("[commitment] requirements presented commitment=%s run=%s failed: %v", c.ID, run.ID, err)
	}
}

// intakeOpenCommitments is the read-only routing projection for one bot. It
// includes paused/waiting/interrupted commitments, not just live runs, so the
// router can attach follow-ups to the responsibility the user can see rather
// than treating every message as a new job. The run map is only a hint: the
// commitment id remains the durable identity.
//
// instanceID is the bot's MaClawSrv instance. Shadow writes that lacked a
// hub bot_id stamped BotID=instanceID (see shadowCreateCommitmentForRun);
// those rows must still surface under the hub bot that owns the instance.
func (s *Service) intakeOpenCommitments(ctx context.Context, p Principal, botID, instanceID string) ([]Commitment, map[string]string) {
	out := []Commitment{}
	runs := map[string]string{}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(botID) == "" {
		return out, runs
	}
	seen := map[string]struct{}{}
	owners := []string{strings.TrimSpace(botID)}
	if inst := strings.TrimSpace(instanceID); inst != "" && inst != owners[0] {
		owners = append(owners, inst)
	}
	for _, owner := range owners {
		items, err := db.ListOpenCommitments(ctx, p.TenantID, p.UserID, owner)
		if err != nil {
			return out, runs
		}
		for _, c := range items {
			if _, dup := seen[c.ID]; dup {
				continue
			}
			if len(out) >= 8 {
				return out, runs
			}
			// Internal Hub wake turns (xwake-/xroom-/xcollab-) and cross-bot
			// delegates (xdel-) that parked without asking the person a
			// question must not surface in intake as open user-answerable
			// tasks (their title is the internal wake/delegate prompt).
			if c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitUserInput || c.WaitReason == CommitmentWaitManualReview || c.WaitReason == CommitmentWaitRecheck) {
				if s.commitmentIsUnaskedHubDispatchWithDB(ctx, db, c) {
					continue
				}
			}
			seen[c.ID] = struct{}{}
			// A duty that parked before the question was recorded carries
			// none, and the decision model is blind to a question nobody
			// wrote down: it sees "waiting for your answer" and cannot tell
			// the answer from a new job. The ask is in the chat, so it is
			// recovered once, and the card that is waiting can be answered
			// instead of starting a second one.
			if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput && strings.TrimSpace(c.OpenQuestion) == "" {
				if question := s.commitmentOpenQuestionFromChat(ctx, c); question != "" {
					if err := db.SetCommitmentOpenQuestion(ctx, c.ID, c.ExecutionEpoch, question); err != nil {
						log.Printf("[commitment] backfill open question commitment=%s failed: %v", c.ID, err)
					} else {
						c.OpenQuestion = question
					}
				}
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
	}
	return out, runs
}

// intakeCommitmentOwnedByBot reports whether a commitment row belongs to this
// hub bot. Shadow rows may carry the instance id as BotID when the admit
// metadata lacked bot_id.
func intakeCommitmentOwnedByBot(commitmentBotID, botID, instanceID string) bool {
	owner := strings.TrimSpace(commitmentBotID)
	return owner != "" && (owner == strings.TrimSpace(botID) || owner == strings.TrimSpace(instanceID))
}

// commitmentOpenQuestionFromChat recovers the question a parked duty is
// waiting on from the chat it came from.
//
// The question is written when the duty parks. A duty that parked before
// that write existed carries none, and the decision model is blind to a
// question nobody recorded.
//
// The newest thing the bot said to the person is what the person is
// answering, so that is the question: the explicit ask when the bot asked
// one, and otherwise the sentence it sent them.
func (s *Service) commitmentOpenQuestionFromChat(ctx context.Context, c Commitment) string {
	if s == nil || s.store == nil || strings.TrimSpace(c.SessionID) == "" {
		return ""
	}
	msgs, err := s.store.ListMessages(c.SessionID)
	if err != nil {
		return ""
	}
	return newestAssistantQuestion(msgs)
}

// newestAssistantQuestion reads the newest answerable line the bot sent the
// person: the explicit ask when there was one, otherwise the last sentence it
// delivered. The task list and the intake recovery share this one reading so
// the question shown on the card is the same one the reply is routed to.
func newestAssistantQuestion(msgs []Message) string {
	fallback := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != MessageRoleAssistant || msg.Metadata == nil {
			continue
		}
		if q := strings.TrimSpace(msg.Metadata[metaAskUserQuestion]); q != "" {
			return q
		}
		sent := strings.TrimSpace(msg.Metadata["send_to_user"])
		if sent == "" {
			continue
		}
		if strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "ask" {
			return sent
		}
		// The newest sentence the bot sent is the fallback: the duty
		// parked on it, and it is what the person's words answer.
		fallback = sent
		break
	}
	return fallback
}

// shadowAttachCommitmentForContinuationRun attaches an internal follow-up run
// to the commitment that caused it. Long-job watches and recovery turns are
// execution attempts of the original responsibility; they must not become new
// user-facing commitments merely because they have their own run row.
func (s *Service) shadowAttachCommitmentForContinuationRun(ctx context.Context, meta map[string]string, run Run) bool {
	commitmentID := strings.TrimSpace(meta["commitment_id"])
	sourceRunID := firstNonEmpty(strings.TrimSpace(meta["source_run_id"]), strings.TrimSpace(meta["outcome_parent"]))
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

var errCommitmentUserPauseDeferred = errors.New("commitment is paused by user")

// processDueCommitmentWakeups is the durable scheduler edge. It claims rows
// first so a crash cannot fire the same wakeup in two workers. The host handler
// must make the actual external check idempotent; this layer only guarantees
// the wakeup is not lost.
func (s *Service) processDueCommitmentWakeups(db *SQLiteStore) {
	now := time.Now().UTC()
	_ = db.ReclaimExpiredWakeupClaims(context.Background(), now, commitmentWakeupClaimTTL)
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
				if errors.Is(err, errCommitmentUserPauseDeferred) {
					// A user pause is indefinite. Wakeups must not be consumed, but they
					// also should not spin or execute the external continuation. A rare
					// control-plane retry keeps the row alive; resume pulls it back to now.
					_ = db.RetryWakeup(context.Background(), wakeup.ID, workerID, time.Now().UTC().Add(5*time.Minute))
					return
				}
				log.Printf("[commitment] wakeup=%s commitment=%s failed: %v", wakeup.ID, wakeup.CommitmentID, err)
				retryDelay := time.Minute
				if strings.TrimSpace(wakeup.Reason) == "question_answered" {
					// A person just answered from the task list; if a short competing
					// turn is still winding down, retry promptly instead of stalling
					// the resumed task for a full minute.
					retryDelay = 5 * time.Second
				}
				_ = db.RetryWakeup(context.Background(), wakeup.ID, workerID, time.Now().UTC().Add(retryDelay))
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
	s.ScheduleCommitmentExternalJobWakeupForCommitment(ctx, c.ID, jobID, wakeAt, payload, sourceWakeupID...)
}

// ScheduleCommitmentExternalJobWakeupForCommitment is the same durable edge
// keyed by the commitment the wakeup handler already owns. Long-job recovery
// must not depend on a legacy payload or job row still carrying source_run.
func (s *Service) ScheduleCommitmentExternalJobWakeupForCommitment(ctx context.Context, commitmentID, jobID string, wakeAt time.Time, payload string, sourceWakeupID ...string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(commitmentID) == "" || strings.TrimSpace(jobID) == "" {
		return
	}
	if wakeAt.IsZero() {
		wakeAt = time.Now().UTC().Add(time.Minute)
	}
	fireKey := commitmentID + ":longjob:" + jobID + ":" + strconv.FormatInt(wakeAt.Unix(), 10)
	if len(sourceWakeupID) > 0 && strings.TrimSpace(sourceWakeupID[0]) != "" {
		// A recurring external job needs a new row after the current wakeup is
		// marked fired. The source wakeup id makes the retry of the same handler
		// idempotent without re-opening the row that is currently being fired.
		fireKey += ":from:" + strings.TrimSpace(sourceWakeupID[0])
	}
	_, _ = db.ScheduleWakeup(ctx, commitmentID, fireKey, "external_job", payload, wakeAt)
}

// EnsureCommitmentWakeup inserts a one-shot wakeup row unless a row with the
// same fire key already exists. Calendar timer occurrences use this rather
// than ScheduleWakeup: a crashed-and-healed replan must never reopen an
// occurrence that already fired, and rescheduling is expressed with a new
// fire key instead of a mutation.
func (s *Service) EnsureCommitmentWakeup(ctx context.Context, commitmentID, fireKey, reason, payload string, wakeAt time.Time) bool {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(commitmentID) == "" || strings.TrimSpace(fireKey) == "" {
		return false
	}
	if wakeAt.IsZero() {
		return false
	}
	_, inserted, err := db.EnsureWakeup(ctx, commitmentID, fireKey, reason, payload, wakeAt)
	if err != nil {
		log.Printf("[commitment] ensure wakeup commitment=%s reason=%s failed: %v", commitmentID, reason, err)
		return false
	}
	return inserted
}

// HasPendingCommitmentWakeup reports whether the commitment already holds a
// pending wakeup with the given reason. The schedule clock uses it during
// startup reconciliation to heal a series whose next occurrence was never
// planned.
func (s *Service) HasPendingCommitmentWakeup(ctx context.Context, commitmentID, reason string) bool {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return false
	}
	return db.HasPendingWakeupForCommitment(ctx, commitmentID, reason)
}

func commitmentRunEvidence(run *Run) string {
	if run == nil || run.Metadata == nil {
		return ""
	}
	if v := strings.TrimSpace(run.Metadata[CommitmentVerificationEvidenceKey]); v != "" {
		return clipVerificationEvidence(v, 500)
	}
	if v := strings.TrimSpace(run.Metadata[TaskOutcomeEvidenceKey]); strongHostOutcomeEvidence(v) {
		return clipVerificationEvidence(v, 500)
	}
	return summarizeVerificationFacts(metadataVerificationFacts(run))
}

// runSuccessfulToolSteps is the runtime-observed count of tool results that
// completed without an error flag in this process. It is evidence the host
// really did work; it is not evidence that the work achieved the goal.
func (s *Service) runSuccessfulToolSteps(runID string) int64 {
	if s == nil || strings.TrimSpace(runID) == "" {
		return 0
	}
	current, ok := s.runToolSuccess.Load(runID)
	if !ok {
		return 0
	}
	counter, ok := current.(*int64)
	if !ok || counter == nil {
		return 0
	}
	return atomic.LoadInt64(counter)
}

// inMemoryMeasuredVerificationFacts snapshots this process's host-measured
// fact pools for one run. Download/artifact pools carry trusted success lines
// and are projected here; probe entries were already graded into structured
// positive/negative facts before entering their pool.
func (s *Service) inMemoryMeasuredVerificationFacts(runID string) []VerificationFact {
	if s == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	out := make([]VerificationFact, 0, 4)
	for _, measured := range []struct {
		kind string
		pool *sync.Map
	}{{"download_verified", &s.runDownloadedFacts}, {"artifact_verified", &s.runArtifactFacts}} {
		if lines, ok := measured.pool.Load(runID); ok {
			if entries, ok := lines.(*[]string); ok {
				s.runDownloadedFactsMu.Lock()
				snapshot := append([]string(nil), (*entries)...)
				s.runDownloadedFactsMu.Unlock()
				for _, line := range snapshot {
					out = append(out, VerificationFact{Kind: measured.kind, Source: "agent_runtime", Summary: line})
				}
			}
		}
	}
	if value, ok := s.runProbeFacts.Load(runID); ok {
		if entries, ok := value.(*[]VerificationFact); ok {
			s.runDownloadedFactsMu.Lock()
			out = append(out, (*entries)...)
			s.runDownloadedFactsMu.Unlock()
		}
	}
	return out
}

// measurementProjectionKind projects a strong host-measured outcome line
// into the most specific direct fact kind the line supports. Specific kinds
// let criterion coverage reconcile kind-to-effect; a line that names no
// effect stays a generic measurement, which covers non-strict effects only.
func measurementProjectionKind(evidence string) string {
	lower := strings.ToLower(evidence)
	// Only explicit verified-X phrasing projects a specific kind. Bare topic
	// substrings must not: a longjob metric line like “已测得 订单处理准确率
	// 0.9” merely mentions orders and projecting payment_confirmed from it
	// would launder a strict payment criterion the host never measured.
	switch {
	case strings.Contains(lower, "verified post") || strings.Contains(lower, "verified publish"):
		return "publish_confirmed"
	case strings.Contains(lower, "verified payment") || strings.Contains(lower, "verified order"):
		return "payment_confirmed"
	case strings.Contains(lower, "verified download"):
		return "download_verified"
	case strings.Contains(lower, "verified install"):
		return "install_verified"
	case strings.Contains(lower, "verified deploy"):
		return "deploy_verified"
	case strings.Contains(lower, "verified upload"):
		return "upload_verified"
	default:
		return "measurement"
	}
}

// structuredVerificationFactsForRun projects one run's metadata into the fact
// shape coverage consumes: runtime-emitted facts plus the synthetic direct
// fact for a strong host-measured outcome line.
func structuredVerificationFactsForRun(run *Run) []VerificationFact {
	if run == nil || run.Metadata == nil {
		return nil
	}
	facts := metadataVerificationFacts(run)
	evidence := strings.TrimSpace(run.Metadata[TaskOutcomeEvidenceKey])
	hasDirect := false
	for _, fact := range facts {
		if directVerificationFactKind(fact.Kind) {
			hasDirect = true
			break
		}
	}
	if !hasDirect && strongHostOutcomeEvidence(evidence) {
		facts = append(facts, VerificationFact{Kind: measurementProjectionKind(evidence), Source: "desktop_host", Summary: clipVerificationEvidence(evidence, 180)})
	}
	return facts
}

// commitmentPriorRunVerificationFacts aggregates host facts measured by
// earlier runs of the same commitment. A multi-run task often measures the
// irreversible effect in one run and only reports in a later one; the direct
// measurement does not stop being true because the reporting run did not
// repeat it. Facts are scoped through the lease chain, so a run can only
// contribute to the commitment it actually executed.
func (s *Service) commitmentPriorRunVerificationFacts(db *SQLiteStore, c Commitment, currentRunID string) []VerificationFact {
	if db == nil || strings.TrimSpace(c.ID) == "" {
		return nil
	}
	// Spec-change awareness: a fact measured before the user supplemented or
	// changed the requirements must not validate criteria that did not exist
	// when it was measured — otherwise publishing to platform A last epoch
	// would "satisfy" a brand-new strict criterion to publish on platform B.
	// The lease start is the lower bound of when the run could have measured
	// anything, so only runs that started after the last requirement addition
	// contribute facts. This is conservative for a run that started earlier
	// but applied the supplement live; such a run normally carries the fact in
	// its own metadata when it finishes, so the cost only hits the narrow
	// crash-before-finish case, and the honest direction there is re-verify.
	var specChangedAt int64
	_ = db.db.QueryRowContext(context.Background(), `SELECT COALESCE(MAX(created_at),0) FROM commitment_events WHERE commitment_id=? AND type='requirement_added'`, c.ID).Scan(&specChangedAt)
	rows, err := db.db.QueryContext(context.Background(), `SELECT run_id, MIN(created_at) FROM worker_leases WHERE commitment_id=? AND run_id<>? GROUP BY run_id`, c.ID, currentRunID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var runIDs []string
	for rows.Next() {
		var id string
		var leaseStart int64
		if err := rows.Scan(&id, &leaseStart); err == nil && strings.TrimSpace(id) != "" {
			if specChangedAt > 0 && leaseStart < specChangedAt {
				continue
			}
			runIDs = append(runIDs, id)
		}
	}
	seen := map[string]bool{}
	var out []VerificationFact
	for _, runID := range runIDs {
		var payload []byte
		if err := db.db.QueryRowContext(context.Background(), `SELECT v FROM as_runs WHERE k=?`, runID).Scan(&payload); err != nil {
			continue
		}
		var prior Run
		if err := json.Unmarshal(payload, &prior); err != nil {
			continue
		}
		for _, fact := range structuredVerificationFactsForRun(&prior) {
			key := fact.Kind + "|" + fact.Summary
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, fact)
		}
		if len(out) >= 12 {
			break
		}
	}
	return out
}

// assessRunVerificationEvidence layers the generic runtime observation under
// the host-specific evidence. A host measurement hook (desktop publish/order
// facts, measured outcome lines) always outranks it; the generic count only
// rescues runtimes that have no richer producer, such as the interactive
// coding surface. Like the desktop step inference it is inference-grade: it
// proves steps ran, not that the goal was directly measured.
func (s *Service) assessRunVerificationEvidence(run *Run, c Commitment, externalRequired bool) CommitmentVerificationInput {
	input := assessCommitmentVerification(run, c, externalRequired)
	structuredFacts := structuredVerificationFactsForRun(run)
	if run != nil {
		mergeFact := func(fact VerificationFact) {
			duplicate := false
			for _, existing := range structuredFacts {
				if existing.Kind == fact.Kind && existing.Summary == fact.Summary {
					duplicate = true
					break
				}
			}
			if !duplicate {
				structuredFacts = append(structuredFacts, fact)
			}
		}
		for _, fact := range s.inMemoryMeasuredVerificationFacts(run.ID) {
			mergeFact(fact)
		}
		// The terminal receipt normally runs in the process that observed the
		// tools, but restart recovery deliberately completes or refuses a run in
		// a new process. Durable outbox events are the only evidence that survives
		// that boundary.
		for _, fact := range s.durableRunVerificationFacts(*run) {
			mergeFact(fact)
		}
	}
	if input.EvidenceClass == VerificationEvidenceNone && externalRequired && run != nil {
		if n := s.runSuccessfulToolSteps(run.ID); n > 0 {
			// The legacy OnToolResult callback surface carries no error flag, so
			// this count honestly means "tool executions completed", not "every
			// step succeeded". It still separates real host-side work from a pure
			// narrative completion claim, which is what inference-grade evidence
			// is for. Runtimes that do emit payload error=true are excluded at
			// the counting point.
			fact := VerificationFact{
				Kind:    "tool_steps_executed",
				Source:  "agent_runtime",
				Summary: fmt.Sprintf("运行时观察到 %d 个效果类工具步骤执行完成；这是间接证据，不代表每步都成功，也不等同于目标已被直接核验", n),
			}
			structuredFacts = append(structuredFacts, fact)
			input = CommitmentVerificationInput{
				Evidence:      summarizeVerificationFacts([]VerificationFact{fact}),
				EvidenceClass: VerificationEvidenceHostInferred,
				Facts:         verificationFactLines([]VerificationFact{fact}),
			}
		}
	}
	// Facts measured by earlier runs of the same commitment still count: a
	// multi-run task often publishes in one run and only reports in the next.
	// The lease chain scopes the lookup, so unrelated runs never contribute.
	if db, ok := s.store.(*SQLiteStore); ok && run != nil {
		for _, fact := range s.commitmentPriorRunVerificationFacts(db, c, run.ID) {
			duplicate := false
			for _, existing := range structuredFacts {
				if existing.Kind == fact.Kind && existing.Summary == fact.Summary {
					duplicate = true
					break
				}
			}
			if !duplicate {
				structuredFacts = append(structuredFacts, fact)
			}
		}
	}
	// A direct measurement anywhere in the commitment outranks inference-grade
	// step evidence, and it rescues a pure-text reporting run that executed no
	// tools of its own: the measurement did happen, just in an earlier run.
	directFacts := make([]VerificationFact, 0, len(structuredFacts))
	for _, fact := range structuredFacts {
		if directVerificationFactKind(fact.Kind) {
			directFacts = append(directFacts, fact)
		}
	}
	if len(directFacts) > 0 {
		switch input.EvidenceClass {
		case VerificationEvidenceNone:
			input = CommitmentVerificationInput{
				Evidence:      summarizeVerificationFacts(directFacts),
				EvidenceClass: VerificationEvidenceHostObserved,
				Facts:         verificationFactLines(directFacts),
			}
		case VerificationEvidenceHostInferred:
			input.EvidenceClass = VerificationEvidenceHostObserved
		}
	}
	if !verificationEvidenceAccepted(input.EvidenceClass) {
		return input
	}
	// Criterion-level acceptance: every user requirement must be covered by
	// evidence of the right grade. A strict publish/payment criterion is only
	// satisfied by the same-kind direct measurement — inference-grade steps
	// cannot prove an irreversible effect happened. A strict gap demotes the
	// whole assessment back to none, so the receipt boundary treats it exactly
	// like a no-evidence completion claim.
	var coverage []CriterionCoverage
	if declaredEffects, declared := runRequiredEffects(run); declared {
		coverage = assessDeclaredEffectsCoverage(declaredEffects, structuredFacts)
	} else {
		coverage = assessAcceptanceCriteriaCoverage(c.AcceptanceCriteria, structuredFacts)
	}
	if len(coverage) == 0 {
		return input
	}
	input.Criteria = coverage
	input.AcceptanceScope = acceptanceScopeFromCoverage(coverage, input.EvidenceClass)
	if gap := strictCriterionGap(coverage); gap != nil {
		// Keep the original evidence and facts on the demoted assessment. The
		// evidence class is none so it cannot verify completion, but the
		// verification_missing event should still show what the host did
		// observe — that is the difference between "nothing happened" and
		// "steps ran, yet the irreversible effect was never measured".
		return CommitmentVerificationInput{
			Evidence:         input.Evidence,
			EvidenceClass:    VerificationEvidenceNone,
			Facts:            input.Facts,
			AcceptanceScope:  "criterion_uncovered",
			Criteria:         coverage,
			UnverifiedReason: "验收标准「" + clipVerificationEvidence(gap.Criterion, 120) + "」缺少直接测量证据；执行步骤证据不能替代不可逆效果的核验",
		}
	}
	if gap := contradictedCriterionGap(coverage); gap != nil {
		// A probe measured the absence of the required effect. This is the
		// strongest failure signal the host can produce: the completion claim
		// is not merely unproven, it is contradicted.
		return CommitmentVerificationInput{
			Evidence:         input.Evidence,
			EvidenceClass:    VerificationEvidenceNone,
			Facts:            input.Facts,
			AcceptanceScope:  "criterion_uncovered",
			Criteria:         coverage,
			UnverifiedReason: "验收标准「" + clipVerificationEvidence(gap.Criterion, 120) + "」被探测测量证伪：宿主确认该效果未发生，完成声明与测量矛盾",
		}
	}
	return input
}

func stripLeadingCompletionStamp(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) == 0 {
		return ""
	}
	switch strings.TrimSpace(lines[0]) {
	case "做成了。", "做完了。", "完成了。", "已经做完了。", "已完成。", "做好了。":
		return strings.TrimSpace(strings.Join(lines[1:], "\n"))
	default:
		return strings.TrimSpace(text)
	}
}

func prependCommitmentVerificationNotice(text, notice string) string {
	text = stripLeadingCompletionStamp(text)
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return text
	}
	if strings.Contains(text, notice) {
		return text
	}
	if text == "" {
		return notice
	}
	return notice + "\n" + text
}

// annotateCommitmentVerificationReceipt makes the evidence boundary part of
// the terminal receipt itself. A done claim for an external effect with no
// host fact is downgraded before the receipt is committed; the model's prose
// remains visible, but it is not allowed to become completion proof.
func (s *Service) annotateCommitmentVerificationReceipt(run *Run, msg *Message) {
	if s == nil || run == nil || msg == nil {
		return
	}
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	outcome := strings.TrimSpace(run.Metadata[TaskOutcomeKey])
	if outcome != "" && outcome != TaskOutcomeDone {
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
	c, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	commitmentKnown := err == nil
	if !commitmentKnown {
		c = Commitment{ID: lease.CommitmentID}
	}
	externalRequired := true
	if commitmentKnown {
		externalRequired = commitmentRequiresExternalEvidenceForRun(c, run)
	}
	verification := s.assessRunVerificationEvidence(run, c, externalRequired)
	// The evidence branch is only for grades that may verify completion. A
	// none-grade assessment may still carry evidence (inference facts kept for
	// diagnosis after a strict-criterion demotion); that evidence explains
	// what happened but must fall through to the boundary below.
	if verification.Evidence != "" && verificationEvidenceAccepted(verification.EvidenceClass) {
		for _, metadata := range []map[string]string{run.Metadata, msg.Metadata} {
			if metadata != nil {
				metadata[CommitmentVerificationEvidenceKey] = verification.Evidence
				metadata[VerificationEvidenceClassKey] = verification.EvidenceClass
				delete(metadata, CommitmentUnverifiedReasonKey)
			}
		}
		return
	}
	reason := strings.TrimSpace(verification.UnverifiedReason)
	if reason == "" {
		reason = "completion claim has no host verification facts"
	}
	for _, metadata := range []map[string]string{run.Metadata, msg.Metadata} {
		if metadata != nil {
			metadata[VerificationEvidenceClassKey] = VerificationEvidenceNone
			metadata[CommitmentUnverifiedReasonKey] = reason
		}
	}
	if !externalRequired {
		return
	}
	// This is the hard boundary: an external-effect task cannot become done
	// solely because the final reply says it is done. It becomes an explicit
	// unverified outcome, which the existing task-outcome layer treats as
	// waiting for a person rather than completed work. The boundary only
	// rewrites an explicit done claim: hosts without outcome measurement (the
	// interactive coding surface today) never emit one, and treating their
	// missing outcome as a false claim would downgrade every ordinary run.
	// Their honest unverified reason is still recorded by the finish path.
	if outcome != TaskOutcomeDone {
		return
	}
	// A silent round (NO_UPDATE or a scheduled check silenced by the rewrite
	// gate because nothing changed) has nothing to report and nothing to ask
	// the user. Never mark it WaitingForUser or attach a verification notice,
	// otherwise it parks in "等待回复" with no question and spams
	// "任务还需要你的输入才能继续。".
	if commitmentSilentMessage(msg) || commitmentRunSilencedSchedule(run, msg) {
		return
	}
	run.Metadata[CommitmentVerificationDowngradedKey] = TaskOutcomeDone
	msg.Metadata[CommitmentVerificationDowngradedKey] = TaskOutcomeDone
	run.Metadata[TaskOutcomeKey] = TaskOutcomeUnverified
	msg.Metadata[TaskOutcomeKey] = TaskOutcomeUnverified
	run.WaitingForUser = true
	if strings.TrimSpace(msg.Metadata["send_to_user"]) == "" && strings.TrimSpace(msg.Content) != "" {
		msg.Metadata["send_to_user"] = strings.TrimSpace(msg.Content)
	}
	if strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "" {
		msg.Metadata["send_to_user_kind"] = "report"
	}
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

// commitmentWaitingWorkerOfflineText is the line the commitment says when
// its worker went away. A restart notice replaces it, so a row that still
// carries it can be recognized as the old, retracted bubble.
const commitmentWaitingWorkerOfflineText = "任务执行中断，服务会尝试恢复；如果仍无法继续，会明确告诉你。"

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
			if msg.Metadata != nil {
				if text := strings.TrimSpace(msg.Metadata["outcome_results"]); text != "" && !commitmentNotificationIsSilent(text) {
					return text
				}
			}
		}
	}
	switch c.Status {
	case CommitmentStatusCompleted:
		if strings.TrimSpace(c.ProgressSummary) != "" {
			return strings.TrimSpace(c.ProgressSummary)
		}
		return ""
	case CommitmentStatusClosed:
		return "任务已停止。"
	case CommitmentStatusWaiting:
		switch c.WaitReason {
		case CommitmentWaitUserInput:
			if strings.TrimSpace(c.OpenQuestion) != "" {
				return strings.TrimSpace(c.OpenQuestion)
			}
			if strings.TrimSpace(c.ProgressSummary) != "" {
				return strings.TrimSpace(c.ProgressSummary)
			}
			return ""
		case CommitmentWaitManualReview:
			if strings.TrimSpace(c.OpenQuestion) != "" {
				return strings.TrimSpace(c.OpenQuestion)
			}
			if blocker := humanizeManualReviewBlocker(c.Blocker); blocker != "" {
				return blocker
			}
			return ""
		case CommitmentWaitWorkerOffline:
			return commitmentWaitingWorkerOfflineText
		}
	}
	return ""
}

// commitmentSilentToken is the word a watcher turn uses to say "nothing
// new to report". It is a machine signal, not a sentence for the person.
//
// The long-job watcher drops it on its own delivery path (MaClawSrv's
// desktopLongJobWatchReply), but the commitment notice is a SEPARATE
// channel: the watcher turn is also a commitment run, so this path queues
// its reply as a user-visible notice. Without this filter the token
// reached the chat verbatim, next to the verification notice, and the
// person read a machine word as an answer (2026-12-07, Bot 9).
const commitmentSilentToken = "NO_UPDATE"

// isCommitmentSilentTokenLine reports whether a line is only the machine
// silent token, tolerating light formatting a model sometimes wraps it in
// (backticks, bold markers, quotes, or trailing sentence punctuation).
func isCommitmentSilentTokenLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	trimmed = strings.Trim(trimmed, "`*_\"'“”‘’()（）[]【】.。!！ ")
	return trimmed == commitmentSilentToken
}

// commitmentNotificationIsSilent reports whether a body is only the machine
// silent token. A body that also carries a sentence for the person is not
// silent: the sentence is what the person must read, and it must keep its
// verification notice.
func commitmentNotificationIsSilent(body string) bool {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return false
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !isCommitmentSilentTokenLine(line) {
			return false
		}
	}
	return true
}

// commitmentNotificationBody drops the machine token from a notice body. A
// watcher round answers a sweep with that word and drops it on its own
// delivery path; the commitment notice is a separate channel, and the token
// reached the chat there verbatim (2026-12-07, Bot 9). A body that was only
// the token has nothing left to say, so it is not queued at all.
func commitmentNotificationBody(body string) (string, bool) {
	lines := strings.Split(body, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if isCommitmentSilentTokenLine(line) {
			continue
		}
		kept = append(kept, line)
	}
	cleaned := strings.TrimSpace(strings.Join(kept, "\n"))
	return cleaned, cleaned != ""
}

// commitmentSilentMessage reports whether the round's own words are only the
// machine token. Such a round reported no change; it has nothing to say.
func commitmentSilentMessage(msg *Message) bool {
	if msg == nil {
		return false
	}
	if commitmentNotificationIsSilent(msg.Content) {
		return true
	}
	return commitmentNotificationIsSilent(msg.Metadata["send_to_user"])
}

// commitmentRunSilencedSchedule reports whether a scheduled polling run's
// assistant message was intentionally cleared (empty Content and empty
// send_to_user) because nothing changed worth notifying the user about.
func commitmentRunSilencedSchedule(run *Run, msg *Message) bool {
	if run == nil || run.Metadata == nil || !strings.EqualFold(strings.TrimSpace(run.Metadata["bot_origin"]), "schedule") {
		return false
	}
	if msg == nil {
		return false
	}
	return strings.TrimSpace(msg.Content) == "" && strings.TrimSpace(msg.Metadata["send_to_user"]) == ""
}

// flushDeferredCommitmentNotification runs a commitment notification that was
// held while RunReceiptInFlight(run.ID) was true. Called after PersistRunReceipt
// (or when FinishExecution returns) so the notification observes the final
// AssistantMessageID and never races ahead of the host's failure receipt.
func (s *Service) flushDeferredCommitmentNotification(run *Run) {
	if s == nil || run == nil || strings.TrimSpace(run.ID) == "" {
		return
	}
	raw, ok := s.deferredCommitmentNotice.LoadAndDelete(run.ID)
	if !ok {
		return
	}
	lease, ok := raw.(WorkerLease)
	if !ok {
		return
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	s.queueCommitmentRunNotification(db, lease, run)
}

// runHadUserSupplement reports whether a human interactively supplemented this
// run (via AppendRunSupplement) while it was executing. Such a run promised
// the person a follow-up in chat, so its result must not be silently dropped
// when a recurring schedule commitment reopens to timer waiting.
func (s *Service) runHadUserSupplement(run *Run) bool {
	if s == nil || run == nil {
		return false
	}
	if run.Metadata != nil && strings.TrimSpace(run.Metadata["user_supplemented"]) == "1" {
		return true
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.supplements == nil {
		return false
	}
	return len(s.supplements.outcome(run.ID)) > 0
}

// queueCommitmentRunNotification writes the user-visible delivery fact before
// trying to deliver it. If the run already committed an assistant report, the
// outbox row is still useful as the durable receipt pointer; delivery then
// marks that existing report rather than creating a duplicate bubble.
func (s *Service) queueCommitmentRunNotification(db *SQLiteStore, lease WorkerLease, run *Run) {
	if db == nil || run == nil {
		return
	}
	// A run that ended because of a restart speaks through the restart
	// notice: the resume line ("服务刚重启，这项任务接着做。") or the stop
	// line. The commitment's own notification ("任务执行中断，服务会尝试
	// 恢复…", or the same sentence a second time) would be a second
	// bubble about the same interruption, so it is never queued. The
	// decision is made HERE, where the run's terminal state is known:
	// deciding it at delivery time would race with the resume, which flips
	// the same row to running before the outbox row is read.
	if restartRunSpokeForItself(run) {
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
		switch c.WaitReason {
		case CommitmentWaitUserInput, CommitmentWaitManualReview, CommitmentWaitWorkerOffline:
			notify, kind = true, "waiting"
		case CommitmentWaitTimer:
			// ReopenScheduleCommitmentAfterRun flips a recurring schedule
			// commitment from Completed back to Waiting/timer BEFORE this
			// function runs — whether the occurrence was fired by the timer
			// (bot_origin="schedule") or resumed via a user answer/recovery
			// wakeup (bot_origin="recovery") on that schedule commitment.
			// When a human interactively supplemented this occurrence (and
			// received an ack), or when any occurrence on a schedule commitment
			// produced a non-silent user-facing report/question (silent
			// NO_UPDATE / empty rounds are filtered immediately below), we
			// must still enqueue its outbox delivery instead of dropping it.
			isScheduleCommitment := ScheduleTaskIDFromCommitmentID(c.ID) != "" ||
				(run.Metadata != nil && strings.EqualFold(strings.TrimSpace(run.Metadata["bot_origin"]), "schedule"))
			if s.runHadUserSupplement(run) {
				notify = true
				if run.WaitingForUser || run.Status == RunStatusPaused {
					kind = "waiting"
				} else {
					kind = "final"
				}
			} else if isScheduleCommitment && strings.TrimSpace(run.AssistantMessageID) != "" && (run.Status == RunStatusSucceeded || (run.Status == RunStatusPaused && run.WaitingForUser)) {
				notify = true
				if run.WaitingForUser || run.Status == RunStatusPaused {
					kind = "waiting"
				} else {
					kind = "final"
				}
			}
		}
	}
	if !notify {
		return
	}
	// A worker bot handling an internal cross-bot delegation (xdel-) reports
	// back to its router bot via action=report, and a group-chat room wake
	// (xroom-) speaks directly in the room via action=say; terminal completions
	// and unasked waits must never push redundant DM notifications.
	sess, hasSess := commitmentSession(context.Background(), db, c.TenantID, c.UserID, c.SessionID)
	if hasSess && (hubDelegateSessionKey(sessionClientKey(sess)) || hubRoomSessionKey(sessionClientKey(sess)) || hubCollabSessionKey(sessionClientKey(sess))) {
		if kind == "final" || sessionIsUnaskedHubDispatch(sess) {
			return
		}
	}
	// A scheduled polling run or internal Hub mailbox wake (xwake-) whose
	// assistant message was silenced to empty (e.g. NO_UPDATE stripped) and
	// has no explicit OpenQuestion must stay completely silent — never fall
	// back to generic filler like "任务还需要你的输入才能继续。" or "任务已完成。".
	if strings.TrimSpace(c.OpenQuestion) == "" && strings.TrimSpace(run.AssistantMessageID) != "" {
		if msg, msgErr := s.store.GetMessage(run.SessionID, run.AssistantMessageID); msgErr == nil {
			sendToUser := stripLeadingCompletionStamp(msg.Metadata["send_to_user"])
			bareOrEmpty := strings.TrimSpace(msg.Content) == "" && sendToUser == ""
			silencedWake := hasSess && hubInternalWakeSessionKey(sessionClientKey(sess)) && bareOrEmpty
			silencedToken := bareOrEmpty && strings.EqualFold(strings.TrimSpace(msg.Metadata["outcome_results"]), commitmentSilentToken)
			silencedOutcome := !s.runHadUserSupplement(run) && sendToUser == "" && commitmentNotificationIsSilent(msg.Metadata["outcome_results"])
			if commitmentRunSilencedSchedule(run, &msg) || silencedWake || silencedToken || silencedOutcome {
				return
			}
		}
	}
	body, keep := commitmentNotificationBody(commitmentNotificationText(s.store, c, run))
	if !keep {
		return
	}
	// An internal Hub mailbox wake (xwake-) whose only reply is "没有新消息" /
	// "信箱里没有新消息" carries zero new information for the human and must
	// stay silent instead of nagging them seconds after an open question.
	if hasSess && hubInternalWakeSessionKey(sessionClientKey(sess)) && sessionIsUnaskedHubDispatch(sess) {
		trimmed := strings.TrimSpace(body)
		if strings.HasPrefix(trimmed, "没有新消息") || strings.HasPrefix(trimmed, "信箱里没有新消息") || strings.HasPrefix(trimmed, "暂无新消息") || strings.HasPrefix(trimmed, "没有新增") {
			return
		}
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
		ExpiredWaiting     bool   `json:"expired_waiting"`
	}
	_ = json.Unmarshal([]byte(n.Payload), &payload)
	// A stale "waiting" notification for a commitment that has already closed
	// or completed — or one that sat undelivered in the outbox for >24h (e.g.
	// behind a head-of-line backlog or outage) — must never pollute the chat
	// with days-old "today's weather..." text. The timeout-close notice itself
	// carries expired_waiting=true and still delivers.
	if strings.EqualFold(strings.TrimSpace(n.Kind), "waiting") && !payload.ExpiredWaiting {
		if c.Status == CommitmentStatusClosed || c.Status == CommitmentStatusCompleted {
			return nil
		}
		if !n.CreatedAt.IsZero() && s.now().Sub(n.CreatedAt) > 24*time.Hour {
			return nil
		}
	}
	sessionID := strings.TrimSpace(c.SessionID)
	instanceID := firstNonEmpty(payload.InstanceID, c.BotID)
	// A row an older build queued for an interruption the restart notice
	// already spoke about is dropped whole: neither the session nor the
	// chat may show that line again. The run row cannot answer this (the
	// resume flips it to running before the outbox row is read), so the
	// SESSION does — it is durable, and a resume does not change it.
	if s.commitmentNoticeSupersededByRestartNotice(c, n, payload.RunID, instanceID) {
		return nil
	}
	stored := false
	if strings.TrimSpace(payload.AssistantMessageID) != "" && sessionID != "" {
		if msg, err := s.store.GetMessage(sessionID, payload.AssistantMessageID); err == nil {
			visible := strings.TrimSpace(msg.Content)
			if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["send_to_user"]) != "" {
				visible = strings.TrimSpace(msg.Metadata["send_to_user"])
			}
			if visible != "" {
				stored = true
			}
		}
	}
	if !stored && sessionID != "" {
		if msgs, err := s.store.ListMessages(sessionID); err == nil {
			wantBody := strings.TrimSpace(n.Body)
			for _, msg := range msgs {
				if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["commitment_notification_id"]) == n.ID {
					stored = true
					break
				}
			}
			// Never append consecutive identical waiting fallback bubbles back-to-back
			// into the session transcript when multiple runs fail before the user replies.
			if !stored && strings.EqualFold(strings.TrimSpace(n.Kind), "waiting") && wantBody != "" {
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].Role == MessageRoleAssistant {
						if strings.TrimSpace(msgs[i].Content) == wantBody {
							stored = true
						}
						break
					}
				}
			}
		}
	}
	if sessionID == "" || strings.TrimSpace(instanceID) == "" {
		return fmt.Errorf("notification destination incomplete")
	}
	if !stored {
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
	}
	// The session record alone reaches nobody: it is the durable receipt, not
	// the display channel. A turn admitted through a client already delivers
	// its reply on the reply/pending path, so only turns this server started
	// itself (commitment wakeups, schedule fires, reminders) go out-of-band.
	if s.CommitmentNotificationDeliverer != nil && s.commitmentNotificationNeedsDelivery(c, payload.RunID, instanceID) {
		if err := s.CommitmentNotificationDeliverer(context.Background(), n, c, strings.TrimSpace(n.Body)); err != nil {
			return err
		}
	}
	return nil
}

// commitmentNoticeSupersededByRestartNotice reports whether this
// notification is a restart line that the restart notice already spoke. The
// rows of an older build still carry the old waiting line, and the restart
// notice replaces it: the person must not read both.
func (s *Service) commitmentNoticeSupersededByRestartNotice(c Commitment, n NotificationOutbox, runID, instanceID string) bool {
	if s == nil || s.store == nil {
		return false
	}
	if !restartNoticeText(n.Body) {
		return false
	}
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(instanceID) == "" {
		return false
	}
	run, err := s.store.GetRun(c.TenantID, c.UserID, instanceID, runID)
	if err != nil {
		return false
	}
	return s.restartNoticeSpokeForRun(run.SessionID, run.ID)
}

// commitmentNotificationNeedsDelivery reports whether nobody is waiting on
// this notification's turn: reminders have no run at all, internal turns
// mint their own client message ids (commitment-…, sched-…) instead of
// carrying one a relayed request supplied, and restart-resumed runs outlive
// the original relayed poll (which exited when the process restarted and the
// run became interrupted). A fresh relayed turn's reply already arrives
// through the run delivery path, and mailbox/delegate turns arrive through
// the feed; offering those here would double the bubble.
func (s *Service) commitmentNotificationNeedsDelivery(c Commitment, runID, instanceID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return true
	}
	run, err := s.store.GetRun(c.TenantID, c.UserID, instanceID, runID)
	if err != nil {
		return true
	}
	if runWasRestartResumed(run) || s.restartNoticeSpokeForRun(run.SessionID, run.ID) {
		if sess, serr := s.store.GetSession(c.TenantID, c.UserID, instanceID, run.SessionID); serr == nil && sess.Metadata != nil {
			key := strings.TrimSpace(sess.Metadata["client_session_key"])
			// Delegate, group-chat room, and collab wake sessions belong to their
			// own room/feed, never the bot's 1-on-1 DM say channel (room="").
			if hubInternalWakeSessionKey(key) || hubDelegateSessionKey(key) {
				return false
			}
		}
		return true
	}
	if strings.TrimSpace(run.UserMessageID) == "" {
		return true
	}
	msg, err := s.store.GetMessage(run.SessionID, run.UserMessageID)
	if err != nil || msg.Metadata == nil {
		return true
	}
	return internalTurnClientMessageID(msg.Metadata["client_message_id"])
}

func runWasRestartResumed(run Run) bool {
	if run.Metadata == nil {
		return false
	}
	raw := strings.TrimSpace(run.Metadata[metaRestartCheckpoint])
	if raw == "" {
		return false
	}
	var cp restartCheckpoint
	if err := json.Unmarshal([]byte(raw), &cp); err != nil {
		return false
	}
	return cp.Resumed || cp.Attempts > 0
}

func internalTurnClientMessageID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "sched-") || strings.HasPrefix(id, "commitment-") {
		// Every commitment-* turn (including commitment-answer:<cid>:<src>) is
		// admitted internally by the commitment wakeup worker after Hub already
		// settled the user's answer request with an ack; no relayed run poll
		// watches it, so its terminal reply / follow-up ask must be delivered
		// out-of-band via CommitmentNotificationDeliverer.
		return true
	}
	return false
}

// handleCommitmentWakeup owns commitment-internal wakeup kinds and delegates
// external facts (notably long jobs) to the host handler. Unknown host kinds
// keep the previous retry behavior because consuming them would lose wakeups
// for a host that was not fully initialized yet.
func (s *Service) handleCommitmentWakeup(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause && strings.TrimSpace(wakeup.Reason) != "schedule_timer" {
		// Calendar timer wakeups are exempt from the indefinite user-pause
		// deferral: a paused series must not retry-fire a missed slot every few
		// minutes, and resume re-plans the next future slot instead. The host
		// handler discards paused timer wakeups as consumed no-ops.
		return errCommitmentUserPauseDeferred
	}
	switch strings.TrimSpace(wakeup.Reason) {
	case "open_recovery":
		return s.executeOpenCommitmentRecovery(ctx, db, c, wakeup)
	case "user_input_reminder":
		return s.executeUserInputReminder(context.Background(), db, c, wakeup)
	case CommitmentAnswerDefaultReason:
		return s.executeDefaultAnswerWakeup(context.Background(), db, c, wakeup)
	case "question_answered":
		return s.executeQuestionAnsweredRecovery(context.Background(), db, c, wakeup)
	}
	if s.CommitmentWakeupHandler == nil {
		return fmt.Errorf("no commitment wakeup handler for %q", wakeup.Reason)
	}
	return s.CommitmentWakeupHandler(ctx, c, wakeup)
}

func addCommitmentCheckpointBrief(ctx context.Context, db *SQLiteStore, commitmentID string, meta map[string]string) {
	if db == nil || meta == nil || strings.TrimSpace(commitmentID) == "" {
		return
	}
	cp, err := db.LatestCommitmentCheckpoint(ctx, commitmentID)
	if err != nil {
		return
	}
	if brief := commitmentRestartBrief(cp); brief != "" {
		meta["commitment_checkpoint_brief"] = brief
	}
}

// executeOpenCommitmentRecovery starts the first execution attempt for a
// commitment that was created but crashed before BeginExecution. The original
// user message is already in the session; the recovery turn is a host
// continuation, not a duplicate user request.
func (s *Service) executeOpenCommitmentRecovery(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	manualReview := c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitManualReview
	interruptedWait := c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitWorkerOffline || c.WaitReason == CommitmentWaitResource)
	if c.Status != CommitmentStatusOpen && !manualReview && !interruptedWait && !(c.Status == CommitmentStatusInProgress && c.ExecutionHealth == CommitmentHealthUnknown) {
		return nil
	}
	instanceID, err := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		if errors.Is(err, ErrSessionNotFound) {
			return s.CloseCommitmentUnrecoverable(ctx, c.ID, "执行会话或机器人已经删除，无法恢复任务")
		}
		return fmt.Errorf("recover commitment %s: instance for session %s unavailable: %w", c.ID, c.SessionID, err)
	}
	recoveryMessageID := "commitment-open-recovery:" + c.ID
	if wid := strings.TrimSpace(wakeup.ID); wid != "" {
		recoveryMessageID += ":" + wid
	}
	meta := map[string]string{
		"commitment_id":       c.ID,
		"commitment_recovery": "1",
		"client_message_id":   recoveryMessageID,
		"bot_id":              c.BotID,
		"bot_origin":          "recovery",
		"task_request":        clipTaskRequest(c.CurrentSpec),
	}
	if strings.TrimSpace(meta["task_request"]) == "" {
		meta["task_request"] = clipTaskRequest(c.OriginalRequest)
	}
	if spec := clipTaskRequest(c.CurrentSpec); spec != "" {
		meta["commitment_current_spec"] = spec
	}
	if scheduleTaskID := ScheduleTaskIDFromCommitmentID(c.ID); scheduleTaskID != "" {
		meta["schedule_task"] = scheduleTaskID
	}
	addCommitmentCheckpointBrief(ctx, db, c.ID, meta)
	content := restartNoticeContinue
	if manualReview {
		content = "系统正在复核这项中断的任务。先核实已经发生的副作用和当前真实状态，能安全继续就继续；不能安全继续就明确说明还需要什么。"
	}
	in := PostMessageInput{Content: content, ClientMessageID: recoveryMessageID, Metadata: meta}
	_, err = s.postCommitmentRecoveryTurn(context.WithoutCancel(ctx), Principal{TenantID: c.TenantID, UserID: c.UserID}, instanceID, c.SessionID, in, wakeup.ID)
	if err != nil {
		if errors.Is(err, ErrInstanceNotFound) || errors.Is(err, ErrSessionNotFound) {
			return s.CloseCommitmentUnrecoverable(ctx, c.ID, "执行机器人或会话已经删除，无法恢复任务")
		}
		return err
	}
	_ = db.AppendCommitmentEvent(context.Background(), c.ID, "recovery_started", "maclawsrv", `{"kind":"open_recovery"}`)
	return nil
}

func (s *Service) executeQuestionAnsweredRecovery(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	var payload struct {
		Answer       string `json:"answer"`
		MessageID    string `json:"message_id"`
		AnswerSource string `json:"answer_source"`
	}
	_ = json.Unmarshal([]byte(wakeup.Payload), &payload)
	answer := strings.TrimSpace(payload.Answer)
	if answer == "" {
		answer = restartNoticeContinue
	}
	messageID := strings.TrimSpace(payload.MessageID)
	if messageID == "" {
		messageID = wakeup.ID
	}
	return s.resumeCommitmentWithNoteSource(ctx, db, c, answer, "answer", messageID, payload.AnswerSource)
}

// resumeCommitmentWithNote posts the turn that continues a parked duty.
//
// One place does it for every reason a duty can continue: the person
// answered, or the machine the duty was waiting for came back. The origin
// says which one it was, so the duty's own turn reads the right thing.
func (s *Service) resumeCommitmentWithNote(ctx context.Context, db *SQLiteStore, c Commitment, note, origin, messageID string) error {
	return s.resumeCommitmentWithNoteSource(ctx, db, c, note, origin, messageID, "")
}

func (s *Service) resumeCommitmentWithNoteSource(ctx context.Context, db *SQLiteStore, c Commitment, note, origin, messageID, source string) error {
	if c.Status == CommitmentStatusCompleted || c.Status == CommitmentStatusClosed || c.WaitReason == CommitmentWaitUserPause {
		return nil
	}
	note = strings.TrimSpace(note)
	if note == "" {
		note = restartNoticeContinue
	}
	instanceID, err := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		if errors.Is(err, ErrSessionNotFound) {
			return s.CloseCommitmentUnrecoverable(ctx, c.ID, "执行会话或机器人已经删除，无法继续任务")
		}
		return fmt.Errorf("%s recovery commitment %s: instance for session %s unavailable: %w", origin, c.ID, c.SessionID, err)
	}
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		messageID = c.ID
	}
	recoveryMessageID := "commitment-" + origin + ":" + c.ID + ":" + messageID
	meta := map[string]string{
		"commitment_id":     c.ID,
		"commitment_answer": "1",
		"client_message_id": recoveryMessageID,
		"bot_id":            c.BotID,
		"bot_origin":        origin,
		"task_request":      clipTaskRequest(c.CurrentSpec),
	}
	if spec := clipTaskRequest(c.CurrentSpec); spec != "" {
		meta["commitment_current_spec"] = spec
	}
	if scheduleTaskID := ScheduleTaskIDFromCommitmentID(c.ID); scheduleTaskID != "" {
		meta["schedule_task"] = scheduleTaskID
	}
	if source = strings.TrimSpace(source); source != "" && source != "user" {
		meta["commitment_answer_source"] = source
	}
	content := note
	if source == "default" {
		// The model must not read a host-applied default as the person's own
		// strong confirmation: the person may still correct it.
		meta["commitment_default_answer"] = note
		content = "系统在等待回复超时后按默认选项「" + note + "」代为作出了如下回答（这不是用户原话，用户可能随后纠正）：\n" + note + "\n如果这一步仍有不可逆风险，请先向用户说明，不要把它当成强确认。"
	}
	addCommitmentCheckpointBrief(ctx, db, c.ID, meta)
	_, err = s.postCommitmentRecoveryTurn(context.WithoutCancel(ctx), Principal{TenantID: c.TenantID, UserID: c.UserID}, instanceID, c.SessionID, PostMessageInput{Content: content, ClientMessageID: recoveryMessageID, Metadata: meta}, messageID)
	if err != nil {
		if errors.Is(err, ErrInstanceNotFound) || errors.Is(err, ErrSessionNotFound) {
			return s.CloseCommitmentUnrecoverable(ctx, c.ID, "执行机器人或会话已经删除，无法继续任务")
		}
		return err
	}
	_ = db.AppendCommitmentEvent(context.Background(), c.ID, "recovery_started", "maclawsrv", `{"kind":`+quoteJSON(origin)+`}`)
	return nil
}

// postCommitmentRecoveryTurn admits one recovery turn. The deterministic
// client key dedupes a crash between admission and the lease write, but it
// can also replay a turn that is already dead: a revived wakeup row keeps
// its id (two identical answers share one fire key), and a constant key
// outlives the first run it created. A replayed run that is not running
// executes nothing, so the recovery reposts once with a fresh key.
func (s *Service) postCommitmentRecoveryTurn(ctx context.Context, p Principal, instanceID, sessionID string, in PostMessageInput, wakeupID string) (*Run, error) {
	s.installRecoveryExecutionHooks(p, instanceID, &in)
	run, err := s.PostMessageAsync(ctx, p, instanceID, sessionID, in)
	if err != nil || run == nil || run.Status == RunStatusRunning || strings.TrimSpace(wakeupID) == "" {
		return run, err
	}
	key := fmt.Sprintf("%s:%s:re%d", strings.TrimSpace(in.ClientMessageID), strings.TrimSpace(wakeupID), time.Now().UnixNano())
	in.ClientMessageID = key
	if in.Metadata == nil {
		in.Metadata = map[string]string{}
	}
	in.Metadata["client_message_id"] = key
	return s.PostMessageAsync(ctx, p, instanceID, sessionID, in)
}

// installRecoveryExecutionHooks gives a commitment recovery turn the host's
// reply slot. A recovery turn is an ordinary turn: it drives the desktop, it
// ends with a receipt, and it can hand the desktop back to the person.
// Without the slot it had none of that, so a payment ask inside the recovery
// produced a sentence nobody could act on: no receipt, no ledger entry, and
// a takeover flag that stayed behind in the host until some later turn picked
// it up and answered for an ask it never made.
func (s *Service) installRecoveryExecutionHooks(p Principal, instanceID string, in *PostMessageInput) {
	if s == nil || in == nil || s.ResumeExecutionHooks == nil || s.store == nil {
		return
	}
	if in.PrepareExecution != nil || in.FinishExecution != nil {
		return
	}
	inst, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return
	}
	ask := strings.TrimSpace(in.Content)
	in.PrepareExecution, in.FinishExecution = s.ResumeExecutionHooks(p, inst, ask)
}

const (
	commitmentEventManualReviewRetry    = "manual_review_recovery_scheduled"
	commitmentTransientManualMaxRetries = 5
)

// isTransientInfraManualReviewBlocker reports whether a manual_review blocker
// carries a structured protocol/runtime error token for a transient
// infrastructure failure (rate limit, 5xx, network timeout, or service
// restart) that can safely retry with bounded backoff rather than stranding
// the commitment in manual_review until 72h expiry.
func isTransientInfraManualReviewBlocker(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if isRestartManualReviewBlocker(trimmed) {
		return true
	}
	low := strings.ToLower(trimmed)
	for _, token := range []string{
		"free_rate_limited",
		"rate_limit",
		"rate limited",
		"too many requests",
		"status=429",
		"http 429",
		"status=502",
		"status=503",
		"status=504",
		"http 502",
		"http 503",
		"http 504",
		"context deadline exceeded",
		"connection reset",
		"connection refused",
		"unexpected eof",
		"dial tcp",
		"lease_expired",
	} {
		if strings.Contains(low, token) {
			return true
		}
	}
	return strings.Contains(low, "429") && strings.Contains(low, "llm")
}

func commitmentTransientManualRetryDelay(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 2 * time.Minute
	case attempt == 2:
		return 5 * time.Minute
	case attempt == 3:
		return 10 * time.Minute
	case attempt == 4:
		return 20 * time.Minute
	default:
		return 30 * time.Minute
	}
}

func (s *Service) ensureManualReviewRecovery(ctx context.Context, db *SQLiteStore, c Commitment, delay time.Duration) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitManualReview || strings.TrimSpace(c.OpenQuestion) != "" {
		return false
	}
	open, err := db.HasOpenWakeup(ctx, c.ID, "open_recovery")
	if err != nil || open {
		return false
	}
	now := time.Now().UTC()
	transient := isTransientInfraManualReviewBlocker(c.Blocker)
	fireKey := c.ID + ":manual-review-recovery"
	attempt := 1
	if transient {
		prior, err := db.CountCommitmentEventsSince(ctx, c.ID, commitmentEventManualReviewRetry, now.Add(-24*time.Hour))
		if err != nil {
			return false
		}
		attempt = prior + 1
		if attempt > commitmentTransientManualMaxRetries {
			return false
		}
		fireKey = fmt.Sprintf("%s:manual-review-recovery:%d:%d", c.ID, c.ExecutionEpoch, attempt)
		if delay <= 0 && (prior > 0 || !isRestartManualReviewBlocker(c.Blocker)) {
			delay = commitmentTransientManualRetryDelay(attempt)
		}
	} else {
		var recoveryStarts int
		if err := db.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, c.ID).Scan(&recoveryStarts); err != nil || recoveryStarts > 0 {
			return false
		}
	}
	if delay < 0 {
		delay = 0
	}
	wakeAt := now.Add(delay)
	payload := `{"kind":"manual_review_reconcile","attempt":` + strconv.Itoa(attempt) + `}`
	if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "open_recovery", payload, wakeAt); err != nil {
		log.Printf("[commitment] schedule manual-review recovery commitment=%s failed: %v", c.ID, err)
		return false
	}
	if transient {
		_ = db.AppendCommitmentEvent(ctx, c.ID, commitmentEventManualReviewRetry, "maclawsrv", `{"attempt":`+strconv.Itoa(attempt)+`,"epoch":`+strconv.Itoa(c.ExecutionEpoch)+`}`)
	}
	return true
}

func (s *Service) ensureWaitingCommitmentReminder(ctx context.Context, db *SQLiteStore, c Commitment, delay time.Duration) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
		return false
	}
	if AnswerRequirementOrDefault(c.AnswerRequirement) == AnswerRequirementOptional {
		// An informational notice never waits on the person.
		return false
	}
	scheduledDefault := s.ensureDefaultAnswerWakeup(ctx, db, c)
	open, err := db.HasOpenWakeup(ctx, c.ID, "user_input_reminder")
	if err != nil || open {
		return scheduledDefault
	}
	if delay < 0 {
		delay = 0
	}
	now := time.Now().UTC()
	if AnswerRequirementOrDefault(c.AnswerRequirement) == AnswerRequirementDefaultable && !c.DefaultApplyAt.IsZero() {
		// The person should hear about the default before it applies, not
		// after: keep the first reminder at least a minute ahead of the
		// deadline (and never later than the regular first reminder).
		lead := c.DefaultApplyAt.Sub(now) - time.Minute
		if lead < 30*time.Second {
			lead = 30 * time.Second
		}
		if delay > lead {
			delay = lead
		}
	}
	wakeAt := now.Add(delay)
	fireKey := c.ID + ":user-input-reminder"
	if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, wakeAt); err != nil {
		log.Printf("[commitment] schedule waiting reminder commitment=%s failed: %v", c.ID, err)
		return scheduledDefault
	}
	return true
}

// ensureDefaultAnswerWakeup plans the one wakeup that applies a defaultable
// answer. A required wait never gets one. The deadline is stored on the
// commitment so the task list can show the countdown and a restart keeps the
// same moment instead of restarting the grace window.
func (s *Service) ensureDefaultAnswerWakeup(ctx context.Context, db *SQLiteStore, c Commitment) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
		return false
	}
	if AnswerRequirementOrDefault(c.AnswerRequirement) != AnswerRequirementDefaultable || strings.TrimSpace(c.DefaultAnswer) == "" {
		return false
	}
	now := time.Now().UTC()
	applyAt := c.DefaultApplyAt
	if applyAt.IsZero() {
		applyAt = now.Add(commitmentDefaultAnswerAfter)
		if err := db.SetCommitmentDefaultApplyAt(ctx, c.ID, c.ExecutionEpoch, applyAt); err != nil {
			log.Printf("[commitment] default apply deadline commitment=%s failed: %v", c.ID, err)
			return false
		}
	}
	// The deadline is the identity of this wakeup: unrelated updates to the
	// row change UpdatedAt, but the same wait keeps its one fire key so a
	// restart (or a re-park) never schedules a second default. A different
	// question gets a different deadline and therefore its own wakeup; the
	// old timer must be retired instead of firing early against the new one.
	stamp := applyAt.Unix()
	if stamp <= 0 {
		stamp = now.Unix()
	}
	fireKey := c.ID + ":default-answer:" + strconv.FormatInt(stamp, 10)
	if open, err := db.HasOpenWakeupWithFireKey(ctx, c.ID, CommitmentAnswerDefaultReason, fireKey); err != nil {
		log.Printf("[commitment] check default answer wakeup commitment=%s failed: %v", c.ID, err)
		return false
	} else if open {
		return false
	}
	if err := db.SupersedeOpenWakeups(ctx, c.ID, CommitmentAnswerDefaultReason, fireKey); err != nil {
		log.Printf("[commitment] supersede default answer wakeup commitment=%s failed: %v", c.ID, err)
		return false
	}
	delay := applyAt.Sub(now)
	if delay < 0 {
		delay = 0
	}
	payload := `{"default_answer":` + quoteJSON(c.DefaultAnswer) + `,"requirement":"defaultable","apply_at":` + quoteJSON(strconv.FormatInt(stamp, 10)) + `}`
	// EnsureWakeup never revives a row that already fired: a deadline that
	// passed and was consumed must not reopen because a scan ran late.
	if _, created, err := db.EnsureWakeup(ctx, c.ID, fireKey, CommitmentAnswerDefaultReason, payload, now.Add(delay)); err != nil {
		log.Printf("[commitment] default answer wakeup commitment=%s failed: %v", c.ID, err)
		return false
	} else if !created {
		return false
	}
	return true
}

// executeDefaultAnswerWakeup applies the declared default after the grace
// window passed without a reply. The safety gate runs again here: a stored
// policy never overrides the host's deny list, and an option that is no
// longer offered is never sent as the person's answer.
func (s *Service) executeDefaultAnswerWakeup(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	if db == nil {
		return nil
	}
	// The scheduler prefetches the commitment before dispatching the wakeup;
	// the person may have answered or the question may have been replaced in
	// between. Re-read the authoritative row before deciding anything.
	latest, err := db.GetCommitment(ctx, c.ID)
	if errors.Is(err, ErrCommitmentNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	c = latest
	if c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
		return nil
	}
	if AnswerRequirementOrDefault(c.AnswerRequirement) != AnswerRequirementDefaultable {
		return nil
	}
	answer := strings.TrimSpace(c.DefaultAnswer)
	if answer == "" {
		return nil
	}
	var planned struct {
		ApplyAt string `json:"apply_at"`
	}
	if err := json.Unmarshal([]byte(wakeup.Payload), &planned); err != nil {
		_ = s.ensureDefaultAnswerWakeup(ctx, db, c)
		return nil
	}
	plannedAt, _ := strconv.ParseInt(strings.TrimSpace(planned.ApplyAt), 10, 64)
	// A wakeup belongs to one deadline. If the commitment's deadline moved
	// (or its window has not closed yet), applying now would answer a newer
	// question early: re-plan the current deadline instead of applying this
	// stale timer. Once the deadline matches and is due, the live row is
	// authoritative for which safe default applies, even when the timer was
	// written before the default changed.
	if plannedAt == 0 || c.DefaultApplyAt.IsZero() ||
		plannedAt != c.DefaultApplyAt.Unix() || time.Now().UTC().Unix() < c.DefaultApplyAt.Unix() {
		_ = s.ensureDefaultAnswerWakeup(ctx, db, c)
		return nil
	}
	if !s.defaultAnswerStillSafe(ctx, db, c, answer) {
		_ = db.AppendCommitmentEvent(ctx, c.ID, commitmentEventAnswerDefaultSkipped, "maclawsrv", `{"answer":`+quoteJSON(answer)+`,"reason":"unsafe"}`)
		_ = db.SetCommitmentAnswerPolicy(ctx, c.ID, c.ExecutionEpoch, AnswerRequirementRequired, "", time.Time{})
		return nil
	}
	messageID := "default:" + c.ID
	applied, err := s.answerCommitmentQuestionWithSource(ctx, Principal{TenantID: c.TenantID, UserID: c.UserID}, c.ID, messageID, answer, "default")
	if err != nil {
		return err
	}
	if !applied {
		// Someone answered (or the wait ended) between the read and the
		// update. Nothing was applied by the host, so nothing may be
		// announced as a default either.
		return nil
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	body := "没等到你的回复，我先按默认选项「" + answer + "」继续了；想改随时告诉我。"
	payload := `{"instance_id":` + quoteJSON(instanceID) + `,"answer_source":"default","wakeup_id":` + quoteJSON(wakeup.ID) + `}`
	n := NotificationOutbox{
		ID:           "notice:answer-default:" + c.ID,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         "progress",
		Body:         body,
		Payload:      payload,
	}
	if _, err := db.QueueNotification(ctx, n); err != nil && !strings.Contains(strings.ToLower(err.Error()), "unique") {
		log.Printf("[commitment] default answer notification commitment=%s failed: %v", c.ID, err)
	}
	s.processDueCommitmentNotifications(db)
	_ = db.AppendCommitmentEvent(ctx, c.ID, commitmentEventAnswerDefaultApplied, "maclawsrv", `{"answer":`+quoteJSON(answer)+`,"message_id":`+quoteJSON(messageID)+`}`)
	return nil
}

// defaultAnswerStillSafe re-checks the stored default against the question
// and its offered choices before the host sends it as an answer.
func (s *Service) defaultAnswerStillSafe(ctx context.Context, db *SQLiteStore, c Commitment, answer string) bool {
	proj := commitmentProjection(c)
	ask := pendingAskOfCommitmentSession(ctx, db, &proj)
	inputType := ""
	options := []string(nil)
	if ask != nil {
		inputType = strings.ToLower(strings.TrimSpace(ask.InputType))
		options = ask.Options
	}
	switch inputType {
	case "secret", "secret_fill", "multi_choice", "takeover":
		return false
	}
	if len(options) > 0 {
		found := false
		for _, option := range options {
			if strings.TrimSpace(option) == answer {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	question := strings.TrimSpace(c.OpenQuestion)
	if question == "" && ask != nil {
		question = strings.TrimSpace(ask.Question)
	}
	return answerDefaultSafe(question, answer, options)
}

// commitmentReminderInterval is how long the host waits between gentle
// reminders for a duty left waiting on the person. A high-priority duty
// is reminded more often; a low-priority one is left alone longer. The
// default keeps the historical 24h rhythm.
func commitmentReminderInterval(c Commitment) time.Duration {
	switch {
	case c.Priority >= 5:
		return 6 * time.Hour
	case c.Priority >= 1:
		return 12 * time.Hour
	case c.Priority <= -1:
		return 48 * time.Hour
	default:
		return 24 * time.Hour
	}
}

func (s *Service) executeUserInputReminder(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
		return nil
	}
	if s.commitmentIsUnaskedHubDispatchWithDB(ctx, db, c) {
		_ = db.CancelCommitment(ctx, c.ID, "internal_wake_blocked", "unasked hub dispatch skipped reminder")
		return nil
	}
	// A recurring scheduled commitment stuck in manual_review solely because a
	// prior server restart interrupted one occurrence should self-heal back to
	// timer waiting instead of nagging the person with raw internal errors.
	if ScheduleTaskIDFromCommitmentID(c.ID) != "" && c.WaitReason == CommitmentWaitManualReview && isRestartManualReviewBlocker(c.Blocker) {
		_ = db.ReopenScheduleCommitmentAfterRestart(ctx, c.ID, c.ExecutionEpoch)
		return nil
	}
	now := time.Now().UTC()
	waitingSince := c.UpdatedAt
	if waitingSince.IsZero() {
		waitingSince = c.CreatedAt
	}
	if !waitingSince.IsZero() && now.Sub(waitingSince) >= commitmentWaitingCloseAfter {
		what := "你的回复"
		if c.WaitReason == CommitmentWaitManualReview {
			what = "人工确认"
		}
		subject := "这项任务"
		if title := strings.TrimSpace(commitmentWaitTitle(c)); title != "" &&
			!strings.HasPrefix(title, "这一轮是例行检查") &&
			!strings.HasPrefix(title, "主人在群聊里说了话") &&
			!strings.HasPrefix(title, "你的 Hub 信箱里") &&
			!strings.HasPrefix(title, "转发主人通知") {
			subject = "「" + title + "」"
		}
		body := subject + "等待" + what + "已超过 " + strconv.FormatInt(int64(commitmentWaitingCloseAfter/time.Hour), 10) + " 小时，我先按未继续关闭，避免它一直占着任务列表。若还需要继续，直接重新告诉我一声即可。"
		if question := strings.TrimSpace(c.OpenQuestion); question != "" {
			body += "\n\n当时等待确认的问题：" + question
		} else if blocker := humanizeManualReviewBlocker(c.Blocker); blocker != "" && c.WaitReason == CommitmentWaitManualReview {
			body += "\n\n关闭前的原因：" + blocker
		}
		instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
		payload := `{"instance_id":` + quoteJSON(instanceID) + `,"expired_waiting":true,"wakeup_id":` + quoteJSON(wakeup.ID) + `}`
		n := NotificationOutbox{
			ID:           "notice:expired-waiting:" + c.ID,
			CommitmentID: c.ID,
			TenantID:     c.TenantID,
			UserID:       c.UserID,
			BotID:        c.BotID,
			Kind:         "closed",
			Body:         body,
			Payload:      payload,
		}
		if err := db.CloseCommitmentExpiredWaiting(ctx, c.ID, "maclawsrv", "waiting input expired without user response", n); err != nil {
			return err
		}
		s.processDueCommitmentNotifications(db)
		return nil
	}
	var reminderOptions []string
	var hasPendingAsk bool
	{
		proj := commitmentProjection(c)
		if sessionAsk := pendingAskOfCommitmentSession(ctx, db, &proj); sessionAsk != nil {
			hasPendingAsk = true
		}
		attachCommitmentPendingAsk(ctx, db, &proj)
		if proj.PendingAsk != nil {
			reminderOptions = proj.PendingAsk.Options
		}
	}
	body := qualifyGenericCommitmentPrompt(c, strings.TrimSpace(c.OpenQuestion))
	if isHostOutcomeResultPrompt(c, body) {
		if excerpt := s.latestCommitmentResultExcerpt(c, body); excerpt != "" {
			body = commitmentResultExcerptPrefix + excerpt + "\n\n" + body
		}
	}
	if body == "" && c.WaitReason == CommitmentWaitManualReview {
		// When a commitment paused for manual_review with no OpenQuestion
		// (e.g. rate limit, timeout, or restart interruption), any PendingAsk
		// lingering in the session belongs to an older unrelated turn — never
		// append stale option labels onto a blocker reminder.
		reminderOptions = nil
		subject := commitmentWaitSubject(c)
		if blocker := humanizeManualReviewBlocker(c.Blocker); blocker != "" {
			body = subject + "暂时停住了（" + blocker + "）。回复「继续」我就接着做，不需要的话直接说取消。"
		} else {
			body = subject + "暂时停住了，需要你确认一下：回复「继续」我就接着做，不需要的话直接说取消。"
		}
	}
	if body == "" && c.WaitReason == CommitmentWaitUserInput && !hasPendingAsk {
		// No explicit OpenQuestion and no pending ask card: the bot already
		// delivered a failure/status report rather than asking the person a
		// question. Do not re-send that wall of text as a "reminder".
		next := now.Add(commitmentReminderInterval(c))
		fireKey := c.ID + ":user-input-reminder:" + strconv.FormatInt(next.Unix(), 10)
		_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, next)
		return nil
	}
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
		title := strings.TrimSpace(commitmentWaitTitle(c))
		if title == "" || strings.HasPrefix(title, "这一轮是例行检查") || strings.HasPrefix(title, "主人在群聊里说了话") || strings.HasPrefix(title, "你的 Hub 信箱里") || strings.HasPrefix(title, "转发主人通知") {
			// Never push a zero-information "这项任务还在等你的输入" reminder
			// when neither the question nor a human-readable task title exists.
			next := now.Add(commitmentReminderInterval(c))
			fireKey := c.ID + ":user-input-reminder:" + strconv.FormatInt(next.Unix(), 10)
			_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, next)
			return nil
		}
		body = "之前那件「" + title + "」还在等你的回复，有空回一句我就接着做。"
	}
	if len(reminderOptions) > 0 {
		labels := make([]string, 0, len(reminderOptions))
		for i, option := range reminderOptions {
			option = strings.TrimSpace(option)
			if option == "" {
				continue
			}
			labels = append(labels, string(rune('A'+i%26))+". "+option)
		}
		if len(labels) > 0 {
			body += "\n可回复的选项：" + strings.Join(labels, " / ")
		}
	}
	if AnswerRequirementOrDefault(c.AnswerRequirement) == AnswerRequirementDefaultable && strings.TrimSpace(c.DefaultAnswer) != "" {
		remaining := commitmentDefaultAnswerAfter
		if !c.DefaultApplyAt.IsZero() {
			remaining = c.DefaultApplyAt.Sub(now)
		}
		body += "\n如果你不回复，约 " + formatApproxWait(remaining) + "后我会按默认「" + strings.TrimSpace(c.DefaultAnswer) + "」继续；想改随时直接回复。"
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	payload := `{"instance_id":` + quoteJSON(instanceID) + `,"reminder":true,"wakeup_id":` + quoteJSON(wakeup.ID) + `,"commitment_id":` + quoteJSON(c.ID) + `,"session_id":` + quoteJSON(c.SessionID) + `,"bot_id":` + quoteJSON(c.BotID) + `,"timeout_sec":` + strconv.FormatInt(int64(commitmentWaitingCloseAfter/time.Second), 10) + `}`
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
	// Waiting remains durable responsibility inside the bounded window. Schedule
	// the next gentle reminder; if the user answers, the commitment leaves its
	// waiting state and this wakeup becomes a no-op when it fires.
	next := now.Add(commitmentReminderInterval(c))
	fireKey := c.ID + ":user-input-reminder:" + strconv.FormatInt(next.Unix(), 10)
	_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, next)
	return nil
}

// IsRestartManualReviewBlocker reports whether a manual_review blocker string
// came from a process restart interrupting an in-flight run rather than a real
// human review or approval gate.
func IsRestartManualReviewBlocker(raw string) bool {
	return isRestartManualReviewBlocker(raw)
}

// ReopenScheduleCommitmentAfterRestart returns a recurring schedule commitment
// stuck in waiting/manual_review after a server restart back to timer waiting.
func (s *Service) ReopenScheduleCommitmentAfterRestart(ctx context.Context, commitmentID string, epoch int) error {
	if s == nil {
		return nil
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return nil
	}
	return db.ReopenScheduleCommitmentAfterRestart(ctx, commitmentID, epoch)
}

func isRestartManualReviewBlocker(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return false
	}
	return strings.Contains(low, "interrupted by restart") ||
		strings.Contains(low, "service restarted while the run was in progress") ||
		strings.EqualFold(low, strings.TrimSpace(runRestartStoppedError)) ||
		strings.EqualFold(low, strings.TrimSpace(runInterruptedError))
}

func humanizeManualReviewBlocker(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isRestartManualReviewBlocker(trimmed) {
		return "服务重启导致上次执行中断"
	}
	low := strings.ToLower(trimmed)
	switch {
	case strings.Contains(low, "free_rate_limited") ||
		strings.Contains(low, "rate_limit") ||
		strings.Contains(low, "rate limited") ||
		strings.Contains(low, "too many requests") ||
		strings.Contains(low, "status=429") ||
		strings.Contains(low, "429") && strings.Contains(low, "llm") ||
		strings.Contains(low, "insufficient_quota") ||
		strings.Contains(low, "buy_credits"):
		return "模型接口触发限流或额度不足"
	case strings.Contains(low, "unauthorized") ||
		strings.Contains(low, "invalid_api_key") ||
		strings.Contains(low, "authentication failed") ||
		(strings.Contains(low, "401") || strings.Contains(low, "403")) && strings.Contains(low, "llm"):
		return "模型服务鉴权失败或密钥失效"
	case strings.Contains(low, "context deadline exceeded") ||
		strings.Contains(low, "timed out") ||
		strings.Contains(low, "timeout") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "dial tcp") ||
		strings.Contains(low, "unexpected eof"):
		return "模型或网络请求超时/连接中断"
	case strings.Contains(low, "llm call failed") ||
		strings.Contains(low, "stream provider") ||
		strings.Contains(low, "/chat/completions") ||
		strings.Contains(low, "invalid_request_error") ||
		strings.Contains(low, "http://") ||
		strings.Contains(low, "https://"):
		return "模型服务暂时返回异常"
	}
	runes := []rune(trimmed)
	if len(runes) > 120 {
		return strings.TrimSpace(string(runes[:120])) + "…"
	}
	return trimmed
}

// LatestCommitmentExternalJob returns the newest durable external-job edge
// recorded for a commitment. Recovery-scan wakeups deliberately do not carry
// host-private job state; the commitment event log is the durable handoff.
func (s *Service) LatestCommitmentExternalJob(ctx context.Context, commitmentID string) (runID, jobID string, ok bool) {
	db, okStore := s.store.(*SQLiteStore)
	if !okStore || db == nil || strings.TrimSpace(commitmentID) == "" {
		return "", "", false
	}
	var payload string
	if err := db.db.QueryRowContext(ctx, `SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='external_job_started' ORDER BY created_at DESC,rowid DESC LIMIT 1`, commitmentID).Scan(&payload); err != nil {
		return "", "", false
	}
	var decoded struct {
		RunID string `json:"run_id"`
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		return "", "", false
	}
	runID = strings.TrimSpace(decoded.RunID)
	jobID = strings.TrimSpace(decoded.JobID)
	return runID, jobID, jobID != ""
}

// ProjectTerminalRunOutcomeForWaitingCommitment adopts the already terminal
// outcome run of an external job into the commitment that is still waiting
// for that job. This is a recovery projection, not a second execution lease:
// pre-fix outcome turns could finish under a different commitment, but their
// terminal receipt is still the best durable evidence for the original duty.
func (s *Service) ProjectTerminalRunOutcomeForWaitingCommitment(ctx context.Context, commitmentID, runID string) (bool, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(commitmentID) == "" || strings.TrimSpace(runID) == "" {
		return false, nil
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitExternalJob {
		return false, err
	}
	var payload []byte
	if err := db.db.QueryRowContext(ctx, `SELECT v FROM as_runs WHERE k=?`, strings.TrimSpace(runID)).Scan(&payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrRunNotFound
		}
		return false, err
	}
	var run Run
	if err := json.Unmarshal(payload, &run); err != nil || strings.TrimSpace(run.ID) == "" {
		return false, ErrRunNotFound
	}
	if run.TenantID != c.TenantID || run.UserID != c.UserID {
		return false, ErrRunNotFound
	}
	if strings.TrimSpace(c.SessionID) != "" && strings.TrimSpace(run.SessionID) != "" && run.SessionID != c.SessionID {
		return false, nil
	}
	switch run.Status {
	case RunStatusSucceeded, RunStatusPaused, RunStatusFailed, RunStatusCancelled, RunStatusInterrupted:
	default:
		return false, nil
	}
	verification := CommitmentVerificationInput{}
	if run.Status == RunStatusSucceeded {
		verification = s.assessRunVerificationEvidence(&run, c, commitmentRequiresExternalEvidenceForRun(c, &run))
	}
	err = db.ProjectRecoveredRunOutcomeWithVerification(ctx, c.ID, c.ExecutionEpoch, string(run.Status), strings.TrimSpace(run.Metadata[TaskOutcomeKey]), run.Error, verification)
	if errors.Is(err, ErrStaleCommitmentEpoch) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CloseCommitmentUnrecoverable closes a duty whose external owner or machine
// is gone. It also tells the user once; a silent close would make the task
// disappear while the person still expects a result.
func (s *Service) CloseCommitmentUnrecoverable(ctx context.Context, commitmentID, detail string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return ErrCommitmentNotFound
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return err
	}
	if c.Status == CommitmentStatusCompleted || c.Status == CommitmentStatusClosed {
		return nil
	}
	if strings.TrimSpace(detail) == "" {
		detail = "外部执行状态已无法恢复"
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	body := "这项任务的外部执行状态已经丢失或无法恢复，我只能先把它关闭，避免一直卡住。原因：" + detail + "\n如果还需要这个结果，请重新告诉我一声，我会重新执行。"
	notice := NotificationOutbox{
		ID:           "notice:unrecoverable:" + c.ID,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         "closed",
		Body:         body,
		Payload:      `{"instance_id":` + quoteJSON(instanceID) + `,"unrecoverable":true}`,
	}
	if err := db.CloseCommitmentUnrecoverable(ctx, commitmentID, "maclawsrv", detail, notice); err != nil {
		return err
	}
	s.processDueCommitmentNotifications(db)
	return nil
}

// recoverVerifiedWaitingCommitment repairs the narrow crash/verification gap
// where a run stopped after the host had already delivered the required effect.
// The durable tool-result outbox is stronger than a stale paused/failed run
// receipt, but only a fully criterion-covered direct measurement may close the
// commitment; anything less remains waiting exactly as before.
func (s *Service) recoverVerifiedWaitingCommitment(ctx context.Context, db *SQLiteStore, c Commitment) bool {
	if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
		return false
	}
	runID, err := db.LatestRunForCommitment(ctx, c.ID)
	if err != nil {
		return false
	}
	var payload []byte
	if err := db.db.QueryRowContext(ctx, `SELECT v FROM as_runs WHERE k=?`, runID).Scan(&payload); err != nil {
		return false
	}
	var run Run
	if err := json.Unmarshal(payload, &run); err != nil || strings.TrimSpace(run.ID) == "" {
		return false
	}
	switch run.Status {
	case RunStatusSucceeded, RunStatusPaused, RunStatusFailed, RunStatusCancelled:
	default:
		return false
	}
	assessment, complete := s.interruptedCompletionAssessment(&run)
	if !complete {
		return false
	}
	lease, err := db.LatestLeaseForRun(ctx, run.ID)
	if err != nil || lease.CommitmentID != c.ID {
		return false
	}
	detail := strings.TrimSpace(run.Error)
	if detail == "" {
		detail = "completed before recovery; verified from durable host evidence"
	}
	if err := db.ProjectRecoveredRunOutcomeWithVerification(ctx, c.ID, lease.ExecutionEpoch, string(run.Status), TaskOutcomeDone, detail, assessment); err != nil {
		return false
	}
	return true
}

// expireExternalJobCommitment closes a duty whose external job left no
// forward edge behind for the whole bounded window: nothing will ever check
// it again, and the row would keep occupying the bot's task list. The person
// is told once, because a silent close would make the task disappear while
// they still expect a result.
func (s *Service) expireExternalJobCommitment(ctx context.Context, db *SQLiteStore, c Commitment) error {
	if db == nil {
		return nil
	}
	fresh, err := db.GetCommitment(ctx, c.ID)
	if err != nil {
		return err
	}
	if fresh.Status != CommitmentStatusWaiting || fresh.WaitReason != CommitmentWaitExternalJob {
		return nil
	}
	hours := int64(commitmentWaitingCloseAfter / time.Hour)
	body := "这项任务等待外部任务已超过 " + strconv.FormatInt(hours, 10) + " 小时，期间没有可核对的进展，我先按未继续关闭，避免它一直占着任务列表。若还需要继续，直接重新告诉我一声即可。"
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	payload := `{"instance_id":` + quoteJSON(instanceID) + `,"expired_waiting":true}`
	n := NotificationOutbox{
		ID:           "notice:expired-external-job:" + c.ID,
		CommitmentID: c.ID,
		TenantID:     c.TenantID,
		UserID:       c.UserID,
		BotID:        c.BotID,
		Kind:         "closed",
		Body:         body,
		Payload:      payload,
	}
	if err := db.CloseCommitmentExpiredWaiting(ctx, c.ID, "maclawsrv", "external job produced no verifiable progress within the bounded wait", n); err != nil {
		return err
	}
	s.processDueCommitmentNotifications(db)
	return nil
}

// recoverCommitmentsMissingForwardPath is the periodic complement to startup
// recovery. Startup repair is not enough: a wakeup can be consumed as a no-op
// after its external owner disappeared, and a run can end after the process
// crashed between terminal projection and follow-up scheduling. Any open duty
// without both a live lease and a wakeup must regain exactly one forward edge.
func (s *Service) recoverCommitmentsMissingForwardPath(ctx context.Context, db *SQLiteStore, now time.Time, limit int) int {
	actions := 0
	expired, expiredErr := db.ListExpiredWaitingCommitments(ctx, now.Add(-commitmentWaitingCloseAfter), now, limit)
	if expiredErr != nil {
		log.Printf("[commitment] expired-waiting scan failed: %v", expiredErr)
	}
	for _, c := range expired {
		if s.recoverVerifiedWaitingCommitment(ctx, db, c) {
			actions++
			continue
		}
		if err := s.executeUserInputReminder(ctx, db, c, Wakeup{CommitmentID: c.ID}); err != nil {
			log.Printf("[commitment] expired-waiting close commitment=%s failed: %v", c.ID, err)
			continue
		}
		actions++
	}
	expiredJobs, expiredJobsErr := db.ListExpiredExternalJobCommitments(ctx, now.Add(-commitmentWaitingCloseAfter), now, limit)
	if expiredJobsErr != nil {
		log.Printf("[commitment] expired-external-job scan failed: %v", expiredJobsErr)
	}
	for _, c := range expiredJobs {
		if err := s.expireExternalJobCommitment(ctx, db, c); err != nil {
			log.Printf("[commitment] expired-external-job close commitment=%s failed: %v", c.ID, err)
			continue
		}
		actions++
	}
	items, err := db.ListCommitmentsMissingForwardPath(ctx, now, limit)
	if err != nil {
		log.Printf("[commitment] forward-path scan failed: %v", err)
		return actions
	}
	for _, c := range items {
		if s.recoverVerifiedWaitingCommitment(ctx, db, c) {
			actions++
			continue
		}
		switch {
		case c.Status == CommitmentStatusOpen || (c.Status == CommitmentStatusInProgress && c.ExecutionHealth == CommitmentHealthUnknown) || (c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitWorkerOffline || c.WaitReason == CommitmentWaitResource)):
			fireKey := c.ID + ":open-recovery"
			if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "open_recovery", `{"kind":"missing_forward_path"}`, now); err == nil {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitManualReview:
			waitingSince := c.UpdatedAt
			if waitingSince.IsZero() {
				waitingSince = c.CreatedAt
			}
			remDelay := waitingSince.Add(commitmentReminderInterval(c)).Sub(now)
			if remDelay < 0 {
				remDelay = 0
			}
			if s.ensureManualReviewRecovery(ctx, db, c, 0) || s.ensureWaitingCommitmentReminder(ctx, db, c, remDelay) {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput:
			waitingSince := c.UpdatedAt
			if waitingSince.IsZero() {
				waitingSince = c.CreatedAt
			}
			remDelay := waitingSince.Add(commitmentReminderInterval(c)).Sub(now)
			if remDelay < 0 {
				remDelay = 0
			}
			if s.ensureWaitingCommitmentReminder(ctx, db, c, remDelay) {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitExternalJob:
			fireKey := c.ID + ":external-job-scan"
			if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "external_job", `{"recovery_scan":true}`, now); err == nil {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause:
			// Deliberate operator pause has no automatic edge.
		default:
			_ = db.AppendCommitmentEvent(ctx, c.ID, "recovery_scan", "maclawsrv", `{"reason":"missing_forward_path"}`)
		}
	}
	return actions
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
		if s.recoverVerifiedWaitingCommitment(ctx, db, c) {
			actions++
			continue
		}
		switch {
		case c.Status == CommitmentStatusOpen:
			fireKey := c.ID + ":open-recovery"
			if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "open_recovery", `{"kind":"never_started"}`, now); err == nil {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitManualReview:
			if s.ensureManualReviewRecovery(ctx, db, c, 0) || s.ensureWaitingCommitmentReminder(ctx, db, c, commitmentReminderInterval(c)) {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput:
			if s.ensureWaitingCommitmentReminder(ctx, db, c, commitmentReminderInterval(c)) {
				actions++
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

func (s *Service) commitmentOwnedByPrincipal(ctx context.Context, p Principal, commitmentID string) (Commitment, *SQLiteStore, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return Commitment{}, nil, ErrCommitmentNotFound
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return Commitment{}, db, err
	}
	if c.TenantID != p.TenantID || c.UserID != p.UserID {
		return Commitment{}, db, ErrCommitmentNotFound
	}
	return c, db, nil
}

// ListCommitmentEvents returns the owner's durable audit trail in creation
// order. The events are already user-facing control-plane facts; payload bodies
// stay small and never carry tool arguments or secrets.
func (s *Service) ListCommitmentEvents(ctx context.Context, p Principal, commitmentID string, limit int) ([]CommitmentEvent, error) {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return nil, err
	}
	return db.ListCommitmentEvents(ctx, c.ID, limit)
}

func (s *Service) commitmentExecutionTarget(ctx context.Context, db *SQLiteStore, c Commitment) (instanceID, runID string, err error) {
	runID = strings.TrimSpace(c.ActiveRunID)
	if runID == "" {
		return "", "", ErrRunNotRunning
	}
	instanceID, err = db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		return "", "", ErrRunNotFound
	}
	return instanceID, runID, nil
}

func commitmentControlPlanePausable(c Commitment) bool {
	if c.Status == CommitmentStatusCompleted || c.Status == CommitmentStatusClosed {
		return false
	}
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause {
		return true
	}
	if c.Status == CommitmentStatusOpen {
		return true
	}
	return c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitExternalJob || c.WaitReason == CommitmentWaitTimer || c.WaitReason == CommitmentWaitUserInput || c.WaitReason == CommitmentWaitManualReview)
}

// GetCommitment is the host-internal read model for executor reconciliation.
// User-facing handlers continue through commitmentOwnedByPrincipal.
func (s *Service) GetCommitment(ctx context.Context, commitmentID string) (Commitment, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return Commitment{}, fmt.Errorf("commitment store is unavailable")
	}
	return db.GetCommitment(ctx, strings.TrimSpace(commitmentID))
}

// GetCommitmentForRun is the host-internal lookup from one execution attempt
// to its durable responsibility. Continuation builders use it to carry forward
// requirements that arrived while no run was live.
func (s *Service) GetCommitmentForRun(ctx context.Context, runID string) (Commitment, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return Commitment{}, fmt.Errorf("commitment store is unavailable")
	}
	return db.CommitmentForRun(ctx, strings.TrimSpace(runID))
}

// HealStaleScheduleCommitmentWait heals a recurring schedule commitment that
// was parked in waiting/user_input by legacy code with no explicit user
// question (empty open_question or one of the 4 exact host-generated generic
// verification prompts) back to waiting/timer so it stops nagging.
func (s *Service) HealStaleScheduleCommitmentWait(ctx context.Context, commitmentID string) bool {
	if s == nil || ScheduleTaskIDFromCommitmentID(commitmentID) == "" {
		return false
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return false
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitUserInput {
		return false
	}
	q := strings.TrimSpace(c.OpenQuestion)
	if q != "" && !isExactHostGenericOpenQuestion(q) {
		return false
	}
	if err := db.SetCommitmentWait(ctx, c.ID, c.ExecutionEpoch, CommitmentWaitTimer, commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitTimer), ""); err != nil {
		return false
	}
	log.Printf("[commitment] healed stale schedule user_input wait -> timer commitment=%s", c.ID)
	return true
}

func isExactHostGenericOpenQuestion(q string) bool {
	switch strings.TrimSpace(q) {
	case "这项任务只完成了一部分，需要我继续处理剩余部分，还是先到这里就行？",
		"这项任务的结果还没完全核实，需要我再检查一遍，还是这样就可以了？",
		"这一步遇到阻碍停下来了，需要我换种方式重试，还是先停止？",
		"这项任务已暂停等待你的确认，要继续执行还是停止？":
		return true
	default:
		return false
	}
}

// CloseScheduleCommitment closes a host-owned recurring timer projection when
// the scheduler row itself is cancelled. It does not require a user principal
// because the schedule tool has already authenticated the bot turn.
func (s *Service) CloseScheduleCommitment(ctx context.Context, commitmentID, reason string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return fmt.Errorf("commitment store is unavailable")
	}
	return db.CancelCommitment(ctx, commitmentID, "scheduler", reason)
}

// EnsureScheduleCommitment is the host-facing write model for a recurring
// scheduler row. The scheduler remains the clock; this projection makes the
// series visible, pausable, resumable, and cancellable as one commitment.
func (s *Service) EnsureScheduleCommitment(ctx context.Context, in ScheduleCommitmentProjectionInput) (Commitment, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return Commitment{}, fmt.Errorf("commitment store is unavailable")
	}
	return db.UpsertScheduleCommitment(ctx, in)
}

func (s *Service) notifyCommitmentControl(ctx context.Context, commitmentID, action string) {
	if s == nil || s.CommitmentControlHandler == nil || strings.TrimSpace(commitmentID) == "" {
		return
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return
	}
	if err := s.CommitmentControlHandler(ctx, c, action); err != nil {
		log.Printf("[commitment] control mirror commitment=%s action=%s failed: %v", commitmentID, action, err)
	}
}

func (s *Service) pauseCommitmentControlPlane(ctx context.Context, db *SQLiteStore, c Commitment, reason string) (*RunPauseState, error) {
	if err := db.SetCommitmentUserPauseControl(ctx, c.ID, c.ExecutionEpoch, true, reason); err != nil {
		return nil, err
	}
	s.notifyCommitmentControl(context.Background(), c.ID, "pause")
	now := s.now()
	return &RunPauseState{RunID: strings.TrimSpace(c.ActiveRunID), Paused: true, Held: true, PausedAt: &now, HeldAt: &now, Reason: reason, OnTimeout: "hold"}, nil
}

func (s *Service) resumeCommitmentControlPlane(ctx context.Context, db *SQLiteStore, c Commitment, runID string) (*RunPauseState, error) {
	if err := db.SetCommitmentUserPauseControl(ctx, c.ID, c.ExecutionEpoch, false, ""); err != nil {
		return nil, err
	}
	s.notifyCommitmentControl(context.Background(), c.ID, "resume")
	now := time.Now().UTC()
	if n, err := db.WakePendingCommitmentWakeups(ctx, c.ID, now); err == nil && n > 0 {
		go s.processDueCommitmentWakeups(db)
	}
	if restored, err := db.GetCommitment(ctx, c.ID); err == nil && restored.Status == CommitmentStatusOpen {
		fireKey := restored.ID + ":user-resume-open-recovery"
		if _, err := db.ScheduleWakeup(ctx, restored.ID, fireKey, "open_recovery", `{"kind":"user_resume"}`, now); err == nil {
			go s.processDueCommitmentWakeups(db)
		}
	}
	return &RunPauseState{RunID: strings.TrimSpace(runID), Outcome: "resumed"}, nil
}

// CommitmentUserPausedForRun is a host-facing read model for external-job
// watchers. Fact collection may continue while paused, but user notification
// and continuation turns must be held until the explicit user resume.
func (s *Service) CommitmentUserPausedForRun(runID string) bool {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := db.CommitmentForRun(ctx, strings.TrimSpace(runID))
	return err == nil && c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause
}

// PauseCommitment holds the commitment's active fenced run at its next safe
// step boundary. PauseRun owns the actual execution gate and also projects the
// user_pause wait onto this commitment through the lease.
func (s *Service) PauseCommitment(ctx context.Context, p Principal, commitmentID, reason string, timeout time.Duration) (*RunPauseState, error) {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return nil, err
	}
	instanceID, runID, targetErr := s.commitmentExecutionTarget(ctx, db, c)
	if targetErr != nil {
		if errors.Is(targetErr, ErrRunNotRunning) && commitmentControlPlanePausable(c) {
			reason = strings.TrimSpace(reason)
			if reason == "" {
				reason = CommitmentWaitUserPause
			}
			return s.pauseCommitmentControlPlane(ctx, db, c, reason)
		}
		return nil, targetErr
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = CommitmentWaitUserPause
	}
	// A commitment pause is a durable user command, not a bounded execution
	// convenience pause. The negative duration is the internal run-gate
	// representation of an indefinite user_pause. Bounded pauses remain
	// available only on the lower-level run pause API.
	timeout = -1
	lease, leaseErr := db.ActiveLeaseForRun(ctx, runID)
	if leaseErr != nil {
		// A terminal run id can remain attached when the finish projection raced
		// the user's pause. In that case there is no execution gate left to hold;
		// the durable external/timer wait itself is the thing being paused.
		run, runErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID)
		if commitmentControlPlanePausable(c) && (runErr != nil || run.Status != RunStatusRunning) {
			return s.pauseCommitmentControlPlane(ctx, db, c, reason)
		}
		return nil, ErrRunNotRunning
	}
	// The control-plane pause must be durable before the execution gate is
	// entered. Otherwise a process crash in the small window after pausing
	// could restart recovery as if the user had never asked for the hold.
	if err := db.SetCommitmentUserPause(ctx, lease.LeaseID, lease.ExecutionEpoch, true, reason); err != nil {
		return nil, err
	}
	st, err := s.PauseRun(ctx, p, instanceID, runID, reason, timeout)
	if err != nil {
		// PauseRun validates before it creates the gate, so no execution-side
		// pause exists on this error path. Roll the projection back rather
		// than leaving a durable pause with no executor behind it.
		_ = db.SetCommitmentUserPause(context.Background(), lease.LeaseID, lease.ExecutionEpoch, false, "")
		return nil, err
	}
	return st, nil
}

// ResumeCommitment releases an explicit user pause. While the original process
// is alive this is the same fenced run continuing at its held boundary. If the
// process restarted, the paused run is an interrupted checkpoint instead: the
// command atomically claims the durable pause transition and then uses the
// restart recovery path, so startup recovery cannot race the user's click.
func (s *Service) ResumeCommitment(ctx context.Context, p Principal, commitmentID string) (*RunPauseState, error) {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return nil, err
	}
	// A duty parked on a self-checking condition (desktop busy, machine
	// unreachable) can be resumed right now: "立即继续" is the person asking
	// the wait to stop and the work to go on without waiting for the next
	// scheduled check.
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitRecheck {
		if err := s.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "用户让我立即继续。"); err != nil {
			return nil, err
		}
		return &RunPauseState{Outcome: "resumed"}, nil
	}
	instanceID, runID, targetErr := s.commitmentExecutionTarget(ctx, db, c)
	if targetErr != nil {
		if errors.Is(targetErr, ErrRunNotRunning) && c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause {
			return s.resumeCommitmentControlPlane(ctx, db, c, "")
		}
		return nil, targetErr
	}
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause {
		if run, runErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID); runErr == nil && run.Status == RunStatusInterrupted {
			transitioned, markErr := db.MarkCommitmentUserResumeRequested(ctx, c.ID, c.ExecutionEpoch)
			if markErr != nil {
				return nil, markErr
			}
			if transitioned {
				if !s.resumeOneWithOptions(ctx, p, Instance{}, run, true) {
					if _, busy := s.restartResumeClaims.Load(run.ID); busy {
						return &RunPauseState{RunID: runID, Outcome: "resume_in_progress"}, nil
					}
					if current, curErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID); curErr == nil && current.Status == RunStatusRunning {
						return &RunPauseState{RunID: runID, Outcome: "resumed"}, nil
					}
					return &RunPauseState{RunID: runID, Outcome: "blocked"}, nil
				}
				return &RunPauseState{RunID: runID, Outcome: "resumed"}, nil
			}
			if current, curErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID); curErr == nil && current.Status == RunStatusInterrupted {
				return &RunPauseState{RunID: runID, Outcome: "resume_in_progress"}, nil
			}
		}
	}
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause {
		if run, runErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID); runErr == nil && run.Status != RunStatusRunning && run.Status != RunStatusInterrupted {
			// The run attached to the pause already reached a terminal waiting
			// projection (most often task_outcome=running for an external job).
			// Resume reopens the durable wait; it must not try to release a dead
			// in-process gate or restart a finished run.
			return s.resumeCommitmentControlPlane(ctx, db, c, runID)
		}
	}
	if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserPause {
		if run, runErr := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID); runErr == nil && run.Status == RunStatusRunning {
			lease, leaseErr := db.ActiveLeaseForRun(ctx, runID)
			if leaseErr != nil {
				return nil, ErrRunNotRunning
			}
			// Clear the durable pause before releasing the in-process gate. If
			// the release validation fails, restore the pause projection; if it
			// succeeds, ResumeRun's own best-effort projection is idempotent.
			if err := db.SetCommitmentUserPause(ctx, lease.LeaseID, lease.ExecutionEpoch, false, ""); err != nil {
				return nil, err
			}
			st, err := s.ResumeRun(ctx, p, instanceID, runID)
			if err != nil {
				rollbackReason := strings.TrimSpace(c.Blocker)
				if rollbackReason == "" {
					rollbackReason = CommitmentWaitUserPause
				}
				_ = db.SetCommitmentUserPause(context.Background(), lease.LeaseID, lease.ExecutionEpoch, true, rollbackReason)
				return nil, err
			}
			return st, nil
		}
	}
	return s.ResumeRun(ctx, p, instanceID, runID)
}

// CancelCommitment cancels the live execution attempt when one exists, then
// records cancellation in the commitment control plane. The order matters: the
// user-visible stop request is best-effort immediately, while the durable close
// is the final guard against a late executor reopening the duty.
func (s *Service) CancelCommitment(ctx context.Context, p Principal, commitmentID, reason string) error {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return err
	}
	if runID := strings.TrimSpace(c.ActiveRunID); runID != "" {
		if instanceID, instErr := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID); instErr == nil && strings.TrimSpace(instanceID) != "" {
			_, cancelErr := s.CancelRun(ctx, p, instanceID, runID)
			if cancelErr != nil && !errors.Is(cancelErr, ErrRunNotRunning) && !errors.Is(cancelErr, ErrRunNotFound) {
				return cancelErr
			}
		}
	}
	if err := db.CancelCommitment(ctx, commitmentID, "user", reason); err != nil {
		return err
	}
	s.notifyCommitmentControl(context.Background(), commitmentID, "cancel")
	return nil
}

// CompleteCommitment confirms a waiting/unverified commitment as completed by
// the person. If a live run is still attached, it is stopped first so late
// output cannot reopen the commitment.
func (s *Service) CompleteCommitment(ctx context.Context, p Principal, commitmentID, reason string) error {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return err
	}
	if runID := strings.TrimSpace(c.ActiveRunID); runID != "" {
		if instanceID, instErr := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID); instErr == nil && strings.TrimSpace(instanceID) != "" {
			_, cancelErr := s.CancelRun(ctx, p, instanceID, runID)
			if cancelErr != nil && !errors.Is(cancelErr, ErrRunNotRunning) && !errors.Is(cancelErr, ErrRunNotFound) {
				return cancelErr
			}
		}
	}
	if err := db.CompleteCommitment(ctx, commitmentID, "user", reason); err != nil {
		return err
	}
	if s.store != nil && strings.TrimSpace(c.SessionID) != "" {
		if instanceID, instErr := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID); instErr == nil && strings.TrimSpace(instanceID) != "" {
			if sess, getErr := s.store.GetSession(c.TenantID, c.UserID, instanceID, c.SessionID); getErr == nil {
				if sess.PendingAsk == nil || strings.TrimSpace(c.OpenQuestion) == "" || pendingAskAnswersQuestion(sess.PendingAsk, c.OpenQuestion) {
					sess.PendingAsk = nil
					sess.Metadata = clearPendingAskUserMetadata(sess.Metadata)
					_ = s.store.SaveSession(sess)
				}
			}
		}
	}
	s.notifyCommitmentControl(context.Background(), commitmentID, "complete")
	return nil
}

func (s *Service) ReprioritizeCommitment(ctx context.Context, p Principal, commitmentID string, priority int) error {
	_, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return err
	}
	return db.ReprioritizeCommitment(ctx, commitmentID, priority, "user")
}

// CommitmentPriorityForRun is the scheduler-facing read model for local
// executors. A missing commitment is priority zero; the lookup deliberately
// stays non-fatal because resource admission must never fail just because the
// projection is unavailable.
func (s *Service) CommitmentPriorityForRun(runID string) int {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(runID) == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lease, err := db.ActiveLeaseForRun(ctx, strings.TrimSpace(runID))
	if err != nil {
		return 0
	}
	c, err := db.GetCommitment(ctx, lease.CommitmentID)
	if err != nil {
		return 0
	}
	return c.Priority
}

// ReportCommitmentResourceWait projects executor queueing onto the durable
// commitment. It is best-effort: resource waiting is transient host state,
// while the lease/event rows remain the authoritative recovery facts.
func (s *Service) ReportCommitmentResourceWait(runID string, waiting bool, detail string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(runID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lease, err := db.ActiveLeaseForRun(ctx, strings.TrimSpace(runID))
	if err != nil {
		return
	}
	if err := db.SetCommitmentResourceWait(ctx, lease.LeaseID, lease.ExecutionEpoch, waiting, detail); err != nil && err != ErrStaleCommitmentEpoch {
		log.Printf("[commitment] resource wait projection run=%s waiting=%v failed: %v", runID, waiting, err)
	}
}

func (s *Service) AnswerCommitmentQuestion(ctx context.Context, p Principal, commitmentID, messageID, answer string) error {
	_, err := s.answerCommitmentQuestionWithSource(ctx, p, commitmentID, messageID, answer, "user")
	return err
}

// answerCommitmentQuestionWithSource records an answer and wakes the duty.
// source is "user" for a real reply and "default" when the host applied a
// declared default after the person did not answer in time. The bool reports
// whether this call actually ended a waiting question, so a caller that
// applied a default can avoid announcing one it did not apply.
func (s *Service) answerCommitmentQuestionWithSource(ctx context.Context, p Principal, commitmentID, messageID, answer, source string) (bool, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "user"
	}
	_, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return false, err
	}
	applied, err := db.AnswerCommitmentQuestionWithSourceTransition(ctx, commitmentID, messageID, answer, source)
	if err != nil {
		return false, err
	}
	if applied {
		go s.processDueCommitmentWakeups(db)
	}
	return applied, nil
}

type CommitmentProjection struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenant_id"`
	UserID          string `json:"user_id"`
	BotID           string `json:"bot_id"`
	SessionID       string `json:"session_id"`
	Title           string `json:"title"`
	Status          string `json:"status"`
	WaitReason      string `json:"wait_reason"`
	ExecutionHealth string `json:"execution_health"`
	CloseReason     string `json:"close_reason"`
	Priority        int    `json:"priority"`
	ProgressSummary string `json:"progress_summary"`
	NextAction      string `json:"next_action"`
	OpenQuestion    string `json:"open_question"`
	Blocker         string `json:"blocker"`
	// AnswerRequirement / DefaultAnswer / DefaultApplyAt are the waiting
	// contract of a person wait: required, defaultable with a safe option,
	// or optional. The task list shows the default and its countdown.
	AnswerRequirement string    `json:"answer_requirement,omitempty"`
	DefaultAnswer     string    `json:"default_answer,omitempty"`
	DefaultApplyAt    time.Time `json:"default_apply_at,omitempty"`
	// PendingAsk is the question this duty is parked on, with the choices the
	// bot offered. A duty that waits for the person used to say only
	// 「等待回复」: the question lived in the chat, so a person who missed it
	// had nowhere to answer and the duty hung. The session keeps the question
	// and its options, so the task list can carry them.
	PendingAsk                  *SessionPendingAsk `json:"pending_ask,omitempty"`
	ActiveRunID                 string             `json:"active_run_id"`
	ExecutionEpoch              int                `json:"execution_epoch"`
	CheckpointVersion           int                `json:"checkpoint_version"`
	UnverifiedReason            string             `json:"unverified_reason"`
	NextWakeAt                  time.Time          `json:"next_wake_at,omitempty"`
	WakeReason                  string             `json:"wake_reason,omitempty"`
	VerificationEvidenceClass   string             `json:"verification_evidence_class,omitempty"`
	VerificationAcceptanceScope string             `json:"verification_acceptance_scope,omitempty"`
	VerificationFacts           []string           `json:"verification_facts,omitempty"`
	CreatedAt                   time.Time          `json:"created_at"`
	UpdatedAt                   time.Time          `json:"updated_at"`
	CompletedAt                 time.Time          `json:"completed_at,omitempty"`
	ClosedAt                    time.Time          `json:"closed_at,omitempty"`
}

func commitmentProjection(c Commitment) CommitmentProjection {
	out := CommitmentProjection{
		ID: c.ID, TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, SessionID: c.SessionID, Title: c.Title,
		Status: c.Status, WaitReason: c.WaitReason, ExecutionHealth: c.ExecutionHealth, CloseReason: c.CloseReason,
		Priority: c.Priority, ProgressSummary: c.ProgressSummary, NextAction: c.NextAction, OpenQuestion: c.OpenQuestion,
		Blocker: c.Blocker, AnswerRequirement: AnswerRequirementOrDefault(c.AnswerRequirement), DefaultAnswer: strings.TrimSpace(c.DefaultAnswer), DefaultApplyAt: c.DefaultApplyAt,
		ActiveRunID: c.ActiveRunID, ExecutionEpoch: c.ExecutionEpoch, CheckpointVersion: c.CheckpointVersion,
		UnverifiedReason: c.UnverifiedReason, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, CompletedAt: c.CompletedAt, ClosedAt: c.ClosedAt,
		NextWakeAt: c.NextWakeAt, WakeReason: c.WakeReason,
	}
	var verification struct {
		EvidenceClass   string   `json:"evidence_class"`
		AcceptanceScope string   `json:"acceptance_scope"`
		Facts           []string `json:"facts"`
	}
	if err := json.Unmarshal([]byte(c.Verification), &verification); err == nil {
		out.VerificationEvidenceClass = strings.TrimSpace(verification.EvidenceClass)
		out.VerificationAcceptanceScope = strings.TrimSpace(verification.AcceptanceScope)
		out.VerificationFacts = append([]string(nil), verification.Facts...)
	}
	return out
}

func (s *Service) CommitmentMetricsSnapshot(ctx context.Context) (CommitmentMetricsSnapshot, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return CommitmentMetricsSnapshot{GeneratedAt: time.Now().UTC()}, nil
	}
	return db.CommitmentMetricsSnapshot(ctx)
}

func (s *Service) ListCommitmentProjections(ctx context.Context, limit int) ([]CommitmentProjection, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return []CommitmentProjection{}, nil
	}
	items, err := db.ListCommitments(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]CommitmentProjection, 0, len(items))
	for _, c := range items {
		out = append(out, commitmentProjection(c))
	}
	return out, nil
}

func (s *Service) ControlPlaneCancelCommitment(ctx context.Context, commitmentID, actor, reason string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return ErrCommitmentNotFound
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return err
	}
	if err := s.CancelCommitment(ctx, Principal{TenantID: c.TenantID, UserID: c.UserID}, commitmentID, reason); err != nil {
		return err
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, "control_plane_cancel_observed", actor, `{}`)
	return nil
}

func (s *Service) ControlPlaneReprioritizeCommitment(ctx context.Context, commitmentID string, priority int, actor string) error {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return ErrCommitmentNotFound
	}
	c, err := db.GetCommitment(ctx, commitmentID)
	if err != nil {
		return err
	}
	if err := s.ReprioritizeCommitment(ctx, Principal{TenantID: c.TenantID, UserID: c.UserID}, commitmentID, priority); err != nil {
		return err
	}
	_ = db.AppendCommitmentEvent(ctx, commitmentID, "control_plane_reprioritize_observed", actor, `{}`)
	return nil
}

func (s *Service) ListCommitmentProjectionsForPrincipal(ctx context.Context, p Principal, limit int) ([]CommitmentProjection, error) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return []CommitmentProjection{}, nil
	}
	items, err := db.ListCommitmentsForUser(ctx, p.TenantID, p.UserID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]CommitmentProjection, 0, len(items))
	for _, c := range items {
		if retireWaitingCommitmentIfAnsweredInChat(ctx, db, c) {
			c.Status = CommitmentStatusClosed
			c.WaitReason = CommitmentWaitNone
			c.CloseReason = "cancelled"
			c.Blocker = "answered in chat"
		}
		projection := commitmentProjection(c)
		attachCommitmentPendingAsk(ctx, db, &projection)
		out = append(out, projection)
	}
	return out, nil
}

// attachCommitmentPendingAsk puts the question a duty is parked on onto its
// projection, with the choices the bot offered.
//
// Only a duty that waits on the person gets one: a timer wait, an external
// wait and a resource wait are not questions.
//
// The duty's own open question is what it waits for. The session keeps the
// choices that go with it, and they are attached only when they belong to
// that question: a session parked on an older question must not lend its
// buttons to a different one.
//
// A session that cannot be read leaves the projection with the question and
// no choices. The task list then offers the answer in the person's own
// words instead of buttons that answer the wrong question.
func attachCommitmentPendingAsk(ctx context.Context, db *SQLiteStore, out *CommitmentProjection) {
	if db == nil || out == nil {
		return
	}
	if out.Status != CommitmentStatusWaiting {
		return
	}
	if out.WaitReason != CommitmentWaitUserInput && out.WaitReason != CommitmentWaitManualReview {
		return
	}
	sessionAsk := pendingAskOfCommitmentSession(ctx, db, out)
	question := strings.TrimSpace(out.OpenQuestion)
	if question == "" && sessionAsk != nil {
		question = sessionAsk.Question
	}
	if question == "" {
		// A duty that parked without recording a question — the desktop was
		// in use by the person and the run ended on its report, for example —
		// still has to say what it waits for. The newest line the bot sent
		// the person is what they are answering, and without it the task
		// list offers only 「等待回复」 next to a blank reply box.
		question = commitmentChatQuestion(ctx, db, out.SessionID)
	}
	if question == "" {
		// Nothing was asked and nothing was said: never hand the person a
		// blank box. A plain hint still says the task is waiting for them.
		question = commitmentWaitingHint
	}
	ask := &SessionPendingAsk{Question: question}
	ask.Requirement = AnswerRequirementOrDefault(out.AnswerRequirement)
	ask.DefaultAnswer = strings.TrimSpace(out.DefaultAnswer)
	ask.AskedAt = out.UpdatedAt
	ask.DefaultApplyAt = out.DefaultApplyAt
	if pendingAskAnswersQuestion(sessionAsk, question) {
		ask.InputType = sessionAsk.InputType
		ask.SecretName = sessionAsk.SecretName
		ask.Options = sessionAsk.Options
		ask.HandoffAnswers = sessionAsk.HandoffAnswers
		if ask.Requirement != AnswerRequirementDefaultable {
			if req := AnswerRequirementOrDefault(sessionAsk.Requirement); req == AnswerRequirementDefaultable && strings.TrimSpace(sessionAsk.DefaultAnswer) != "" {
				ask.Requirement = req
				ask.DefaultAnswer = strings.TrimSpace(sessionAsk.DefaultAnswer)
				if !sessionAsk.AskedAt.IsZero() {
					ask.AskedAt = sessionAsk.AskedAt
				}
				ask.DefaultApplyAt = sessionAsk.DefaultApplyAt
			}
		}
	}
	// A handoff ask has exactly two real answers: the person did the step on
	// the computer, or the step is not theirs to do. The chat keeps this ask
	// free text on purpose — the phone renders it as a takeover card, and a
	// card with chips would lose the 「接管」 entry — so the task list is
	// where the choices belong. Without them the person gets an empty text
	// box for a question that only has two answers.
	if len(ask.Options) == 0 && ask.HandoffAnswers {
		ask.Options = commitmentHandoffAskOptions()
		ask.InputType = "choice"
	}
	// A question this build knows the answer set of gets buttons too, even
	// when it never came through ask_user (a duty parked because the person
	// was using the desktop). The free-text entry stays beside them.
	if len(ask.Options) == 0 {
		if options := commitmentSuggestedAnswers(question); len(options) > 0 {
			ask.Options = options
			ask.InputType = "choice"
		}
	}
	out.PendingAsk = ask
}

// commitmentWaitingHint is what a waiting duty says when neither the duty nor
// the chat carries a question. It names the wait instead of leaving the reply
// box empty.
const commitmentWaitingHint = "这个任务在等你的回复。告诉我下一步怎么做，或者选下面的选项。"

// commitmentChatQuestion reads the newest line the bot sent the person in the
// session, so a duty parked without a recorded question can still show what it
// waits for.
func commitmentChatQuestion(ctx context.Context, db *SQLiteStore, sessionID string) string {
	if db == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	msgs, err := db.ListMessages(sessionID)
	if err != nil {
		return ""
	}
	return newestAssistantQuestion(msgs)
}

// commitmentSuggestedAnswers are the reply buttons a known wait carries. The
// answer set has to be safe to send as the person's own words: each option
// wakes the duty with a real answer, so only lines that clearly mean
// 「go on with the work」 belong here. A pause or a cancel stays on the task
// row's own controls.
func commitmentSuggestedAnswers(question string) []string {
	text := strings.TrimSpace(question)
	if text == "" {
		return nil
	}
	for _, word := range commitmentDesktopBusyWords {
		if strings.Contains(text, word) {
			return []string{"我已经用完桌面了，请继续"}
		}
	}
	if strings.Contains(text, "一直没能连上那台机器") || strings.Contains(text, "连不上那台机器") {
		return []string{"机器已经开着了，你再试一次"}
	}
	return nil
}

// commitmentHandoffAskOptions are the two answers a handoff ask has. They
// read as the person's own words because they are what the person sends.
func commitmentHandoffAskOptions() []string {
	return []string{"我已完成这一步，请继续", "这一步我过不去，请帮我换个方式"}
}

// pendingAskOfCommitmentSession reads the pending question of the session the
// duty ran in. A session that cannot be read, or one that is not waiting,
// has no pending ask.
func pendingAskOfCommitmentSession(ctx context.Context, db *SQLiteStore, out *CommitmentProjection) *SessionPendingAsk {
	sess, ok := commitmentSession(ctx, db, out.TenantID, out.UserID, out.SessionID)
	if !ok {
		return nil
	}
	return pendingAskOfSession(sess)
}

func commitmentSession(ctx context.Context, db *SQLiteStore, tenantID, userID, sessionID string) (Session, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if db == nil || sessionID == "" {
		return Session{}, false
	}
	instanceID, err := db.InstanceIDForSession(ctx, tenantID, userID, sessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		return Session{}, false
	}
	sess, err := db.GetSession(tenantID, userID, instanceID, sessionID)
	if err != nil {
		return Session{}, false
	}
	return sess, true
}

// commitmentIsUnaskedInternalWake reports whether c belongs to a Hub internal
// wake session (xwake-/xroom-/xcollab-) that has no explicit pending ask for
// the human user.
func (s *Service) commitmentIsUnaskedInternalWake(ctx context.Context, db *SQLiteStore, c Commitment) bool {
	sess, ok := commitmentSession(ctx, db, c.TenantID, c.UserID, c.SessionID)
	if !ok {
		return false
	}
	if !hubInternalWakeSessionKey(sessionClientKey(sess)) {
		return false
	}
	return pendingAskOfSession(sess) == nil
}

// commitmentIsUnaskedHubDispatchWithDB reports whether c belongs to a Hub
// internal wake or cross-bot delegate session (xwake-/xroom-/xcollab-/xdel-)
// that has no explicit pending ask for the human user.
func (s *Service) commitmentIsUnaskedHubDispatchWithDB(ctx context.Context, db *SQLiteStore, c Commitment) bool {
	sess, ok := commitmentSession(ctx, db, c.TenantID, c.UserID, c.SessionID)
	if !ok {
		return false
	}
	return sessionIsUnaskedHubDispatch(sess)
}

func sessionIsUnaskedHubDispatch(sess Session) bool {
	key := sessionClientKey(sess)
	if !hubInternalWakeSessionKey(key) && !hubDelegateSessionKey(key) {
		return false
	}
	return pendingAskOfSession(sess) == nil
}

// retireUnaskedInternalWakeWait closes a waiting (user_input / manual_review)
// commitment from a Hub internal wake session when the turn blocked or failed
// without explicitly asking the person a question. Leaving it parked leaks the
// internal dispatch wake prompt into reminders and disambiguation cards.
func (s *Service) retireUnaskedInternalWakeWait(db *SQLiteStore, lease WorkerLease) {
	if db == nil || strings.TrimSpace(lease.CommitmentID) == "" {
		return
	}
	ctx := context.Background()
	c, err := db.GetCommitment(ctx, lease.CommitmentID)
	if err != nil {
		return
	}
	if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
		return
	}
	if !s.commitmentIsUnaskedInternalWake(ctx, db, c) {
		return
	}
	if err := db.CancelCommitment(ctx, c.ID, "internal_wake_blocked", "internal hub wake ended without user question"); err == nil {
		log.Printf("[commitment] closed unasked internal wake wait commitment=%s session=%s", c.ID, c.SessionID)
	}
}

// pendingAskAnswersQuestion reports whether the choices belong to the
// question the duty is waiting on. A session that names no question of its
// own goes with the duty's; otherwise the two have to be the same sentence.
func pendingAskAnswersQuestion(ask *SessionPendingAsk, question string) bool {
	if ask == nil {
		return false
	}
	if strings.TrimSpace(ask.Question) == "" {
		return true
	}
	return commitmentAskKey(ask.Question) == commitmentAskKey(question)
}

// commitmentAskKey compares two questions the way a person reads them:
// trimmed, with the runs of spaces collapsed.
func commitmentAskKey(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func (s *Service) GetCommitmentProjection(ctx context.Context, p Principal, commitmentID string) (CommitmentProjection, error) {
	c, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return CommitmentProjection{}, err
	}
	projection := commitmentProjection(c)
	attachCommitmentPendingAsk(ctx, db, &projection)
	return projection, nil
}

func (s *Service) GetCommitmentCheckpoint(ctx context.Context, p Principal, commitmentID string) (CommitmentCheckpoint, error) {
	_, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return CommitmentCheckpoint{}, err
	}
	return db.LatestCommitmentCheckpoint(ctx, commitmentID)
}
