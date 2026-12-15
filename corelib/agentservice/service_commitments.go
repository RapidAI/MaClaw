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
	defer s.runToolSuccess.Delete(run.ID)
	defer s.runDownloadedFacts.Delete(run.ID)
	defer s.runArtifactFacts.Delete(run.ID)
	defer s.runProbeFacts.Delete(run.ID)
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
						if err := db.SaveRun(*run); err != nil {
							log.Printf("[commitment] persist %s facts run=%s failed: %v", measured.kind, run.ID, err)
						}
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
					if err := db.SaveRun(*run); err != nil {
						log.Printf("[commitment] persist verification probe facts run=%s failed: %v", run.ID, err)
					}
				}
			}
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
			externalRequired = commitmentRequiresExternalEvidence(c)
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
	if scheduleTaskID := strings.TrimSpace(run.Metadata["schedule_task"]); scheduleTaskID != "" && run.Status == RunStatusSucceeded {
		if err := db.ReopenScheduleCommitmentAfterRun(context.Background(), lease.CommitmentID, lease.ExecutionEpoch); err != nil && err != ErrStaleCommitmentEpoch {
			log.Printf("[commitment] reopen schedule commitment=%s task=%s failed: %v", lease.CommitmentID, scheduleTaskID, err)
		}
	}
	if run.Status == RunStatusInterrupted || run.Status == RunStatusPaused || run.Status == RunStatusFailed {
		s.saveCommitmentTerminalCheckpoint(db, lease, run)
	}
	s.queueCommitmentRunNotification(db, lease, run)
	if c, err := db.GetCommitment(context.Background(), lease.CommitmentID); err == nil {
		s.ensureManualReviewRecovery(context.Background(), db, c, time.Minute)
		s.ensureWaitingCommitmentReminder(context.Background(), db, c, 30*time.Minute)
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
	if blocker == "" || !commitmentMachineBlockers[blocker] {
		return
	}
	ctx := context.Background()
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
	nextAction := commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitRecheck)
	if err := db.SetCommitmentWait(ctx, c.ID, lease.ExecutionEpoch, CommitmentWaitRecheck, nextAction, question); err != nil {
		log.Printf("[commitment] machine wait commitment=%s failed: %v", c.ID, err)
		return
	}
	instanceID, _ := db.InstanceIDForSession(ctx, c.TenantID, c.UserID, c.SessionID)
	target := strings.TrimSpace(run.Metadata[CommitmentMachineTargetKey])
	attempt, planned, err := s.ScheduleMachineCheck(ctx, c.ID, blocker, instanceID, target)
	if err != nil {
		// The duty cannot check itself. A machine wait without a check is
		// a duty nobody wakes: the waiting reminder only covers the waits
		// that wait for a person, so this one would lie on the task list
		// for good. The person is asked instead.
		log.Printf("[commitment] machine wait schedule commitment=%s failed: %v", c.ID, err)
		if err := s.FallbackCommitmentToPerson(ctx, c.ID, ""); err != nil {
			log.Printf("[commitment] machine wait fallback commitment=%s failed: %v", c.ID, err)
		}
		return
	}
	if !planned {
		// The duty already used up its checks: the person is asked
		// instead of the duty checking itself for good.
		if err := s.FallbackCommitmentToPerson(ctx, c.ID, ""); err != nil {
			log.Printf("[commitment] machine wait fallback commitment=%s failed: %v", c.ID, err)
		}
		return
	}
	log.Printf("[commitment] machine wait planned commitment=%s blocker=%s attempt=%d", c.ID, blocker, attempt)
	_ = db.AppendCommitmentEvent(ctx, c.ID, "machine_wait_started", "maclawsrv", `{"blocker":`+quoteJSON(blocker)+`}`)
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
		"blocker":     strings.TrimSpace(blocker),
		"attempt":     strconv.Itoa(attempt),
		"instance_id": strings.TrimSpace(instanceID),
		"tenant_id":   c.TenantID,
		"user_id":     c.UserID,
		"session_id":  c.SessionID,
		"target":      strings.TrimSpace(target),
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
	question = strings.TrimSpace(question)
	if question == "" {
		question = "我一直没能连上那台机器。你确认一下它开着、和你这台电脑在同一个网段，我就接着做。"
	}
	nextAction := commitmentNextActionForProjection(CommitmentStatusWaiting, CommitmentWaitUserInput)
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
	question := ""
	if c.Status == CommitmentStatusWaiting && (c.WaitReason == CommitmentWaitUserInput || c.WaitReason == CommitmentWaitManualReview) {
		// A run that parked without naming the question keeps the one on
		// the record: it is still the question this duty is waiting on,
		// and a question nobody can name helps nobody.
		question = s.askQuestionOfRun(run)
		if question == "" {
			return
		}
	}
	if strings.TrimSpace(c.OpenQuestion) == question {
		return
	}
	if err := db.SetCommitmentOpenQuestion(ctx, lease.CommitmentID, lease.ExecutionEpoch, question); err != nil {
		log.Printf("[commitment] open question commitment=%s failed: %v", lease.CommitmentID, err)
	}
}

// askQuestionOfRun reads the question this run put to the person.
//
// The explicit ask is the question. When the run ended on a report instead
// of an ask, the sentence the person read is the closest thing to one, and
// it is only used when the run was waiting for an answer: a report is not a
// question, and putting one in the record would send the decision model
// after a question nobody asked.
func (s *Service) askQuestionOfRun(run *Run) string {
	if run == nil || s.store == nil {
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
	coverage := assessAcceptanceCriteriaCoverage(c.AcceptanceCriteria, structuredFacts)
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

func prependCommitmentVerificationNotice(text, notice string) string {
	text = strings.TrimSpace(text)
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

func appendCommitmentVerificationNote(text, note string) string {
	text = strings.TrimSpace(text)
	note = strings.TrimSpace(note)
	if note == "" {
		return text
	}
	if strings.Contains(text, note) {
		return text
	}
	if text == "" {
		return note
	}
	return text + "\n" + note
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
		externalRequired = commitmentRequiresExternalEvidence(c)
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
		if externalRequired && verification.EvidenceClass == VerificationEvidenceHostInferred {
			note := "核验说明：系统确认执行步骤成功结束，但还没有逐项核验最终结果。"
			msg.Content = appendCommitmentVerificationNote(msg.Content, note)
			if send := strings.TrimSpace(msg.Metadata["send_to_user"]); send != "" {
				msg.Metadata["send_to_user"] = appendCommitmentVerificationNote(send, note)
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
	run.Metadata[CommitmentVerificationDowngradedKey] = TaskOutcomeDone
	msg.Metadata[CommitmentVerificationDowngradedKey] = TaskOutcomeDone
	run.Metadata[TaskOutcomeKey] = TaskOutcomeUnverified
	msg.Metadata[TaskOutcomeKey] = TaskOutcomeUnverified
	run.WaitingForUser = true
	// A round that reported no change has nothing to say. The bookkeeping
	// above still stands — the run produced no evidence, so the commitment
	// is not verified — but the words must not be built from it. The
	// verification notice attached to a silent round is what carried the
	// machine token into the chat (2026-12-07, Bot 9).
	if commitmentSilentMessage(msg) {
		return
	}
	notice := "这件还不能确认已经完成：系统没有拿到可核验的结果证据，不能只凭执行自述视为完成。"
	msg.Content = prependCommitmentVerificationNotice(msg.Content, notice)
	if send := strings.TrimSpace(msg.Metadata["send_to_user"]); send != "" {
		msg.Metadata["send_to_user"] = prependCommitmentVerificationNotice(send, notice)
	} else {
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
			return commitmentWaitingWorkerOfflineText
		}
	}
	return "任务状态有更新。"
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
		if strings.TrimSpace(line) != commitmentSilentToken {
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
		if strings.TrimSpace(line) == commitmentSilentToken {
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
		notify = c.WaitReason == CommitmentWaitUserInput || c.WaitReason == CommitmentWaitManualReview || c.WaitReason == CommitmentWaitWorkerOffline
		kind = "waiting"
	}
	if !notify {
		return
	}
	body, keep := commitmentNotificationBody(commitmentNotificationText(s.store, c, run))
	if !keep {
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
			for _, msg := range msgs {
				if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["commitment_notification_id"]) == n.ID {
					stored = true
					break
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
// this notification's turn: reminders have no run at all, and internal turns
// mint their own client message ids (commitment-…, sched-…) instead of
// carrying one a relayed request supplied. A relayed turn's reply already
// arrives through the run delivery path, and mailbox/delegate turns arrive
// through the feed; offering either here would double the bubble.
func (s *Service) commitmentNotificationNeedsDelivery(c Commitment, runID, instanceID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return true
	}
	run, err := s.store.GetRun(c.TenantID, c.UserID, instanceID, runID)
	if err != nil {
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

func internalTurnClientMessageID(id string) bool {
	id = strings.TrimSpace(id)
	return id == "" || strings.HasPrefix(id, "commitment-") || strings.HasPrefix(id, "sched-")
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
		Answer    string `json:"answer"`
		MessageID string `json:"message_id"`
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
	return s.resumeCommitmentWithNote(ctx, db, c, answer, "answer", messageID)
}

// resumeCommitmentWithNote posts the turn that continues a parked duty.
//
// One place does it for every reason a duty can continue: the person
// answered, or the machine the duty was waiting for came back. The origin
// says which one it was, so the duty's own turn reads the right thing.
func (s *Service) resumeCommitmentWithNote(ctx context.Context, db *SQLiteStore, c Commitment, note, origin, messageID string) error {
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
	addCommitmentCheckpointBrief(ctx, db, c.ID, meta)
	_, err = s.postCommitmentRecoveryTurn(context.WithoutCancel(ctx), Principal{TenantID: c.TenantID, UserID: c.UserID}, instanceID, c.SessionID, PostMessageInput{Content: note, ClientMessageID: recoveryMessageID, Metadata: meta}, messageID)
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

func (s *Service) ensureManualReviewRecovery(ctx context.Context, db *SQLiteStore, c Commitment, delay time.Duration) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || c.WaitReason != CommitmentWaitManualReview || strings.TrimSpace(c.OpenQuestion) != "" {
		return false
	}
	var recoveryStarts int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='recovery_started'`, c.ID).Scan(&recoveryStarts); err != nil || recoveryStarts > 0 {
		return false
	}
	open, err := db.HasOpenWakeup(ctx, c.ID, "open_recovery")
	if err != nil || open {
		return false
	}
	if delay < 0 {
		delay = 0
	}
	wakeAt := time.Now().UTC().Add(delay)
	fireKey := c.ID + ":manual-review-recovery"
	payload := `{"kind":"manual_review_reconcile"}`
	if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "open_recovery", payload, wakeAt); err != nil {
		log.Printf("[commitment] schedule manual-review recovery commitment=%s failed: %v", c.ID, err)
		return false
	}
	return true
}

func (s *Service) ensureWaitingCommitmentReminder(ctx context.Context, db *SQLiteStore, c Commitment, delay time.Duration) bool {
	if db == nil || c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
		return false
	}
	open, err := db.HasOpenWakeup(ctx, c.ID, "user_input_reminder")
	if err != nil || open {
		return false
	}
	if delay < 0 {
		delay = 0
	}
	wakeAt := time.Now().UTC().Add(delay)
	fireKey := c.ID + ":user-input-reminder"
	if _, err := db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, wakeAt); err != nil {
		log.Printf("[commitment] schedule waiting reminder commitment=%s failed: %v", c.ID, err)
		return false
	}
	return true
}

func (s *Service) executeUserInputReminder(ctx context.Context, db *SQLiteStore, c Commitment, wakeup Wakeup) error {
	if c.Status != CommitmentStatusWaiting || (c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview) {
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
		body := "这项任务等待" + what + "已超过 " + strconv.FormatInt(int64(commitmentWaitingCloseAfter/time.Hour), 10) + " 小时，我先按未继续关闭，避免它一直占着任务列表。若还需要继续，直接重新告诉我一声即可。"
		if question := strings.TrimSpace(c.OpenQuestion); question != "" {
			body += "\n\n当时等待确认的问题：" + question
		} else if blocker := strings.TrimSpace(c.Blocker); blocker != "" && c.WaitReason == CommitmentWaitManualReview {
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
	body := strings.TrimSpace(c.OpenQuestion)
	if body == "" && c.WaitReason == CommitmentWaitManualReview {
		if blocker := strings.TrimSpace(c.Blocker); blocker != "" {
			body = "这项任务需要人工确认后才能安全继续。原因：" + blocker + "\n如果确认可以继续，请直接回复；如果不需要继续，也可以明确说取消。"
		} else {
			body = "这项任务需要人工确认后才能安全继续。请回复是否继续，或明确说取消。"
		}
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
	// Waiting remains durable responsibility inside the bounded window. Schedule
	// the next gentle reminder; if the user answers, the commitment leaves its
	// waiting state and this wakeup becomes a no-op when it fires.
	next := time.Now().UTC().Add(24 * time.Hour)
	fireKey := c.ID + ":user-input-reminder:" + strconv.FormatInt(next.Unix(), 10)
	_, _ = db.ScheduleWakeup(ctx, c.ID, fireKey, "user_input_reminder", `{}`, next)
	return nil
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
		verification = s.assessRunVerificationEvidence(&run, c, commitmentRequiresExternalEvidence(c))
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
			if s.ensureManualReviewRecovery(ctx, db, c, 0) || s.ensureWaitingCommitmentReminder(ctx, db, c, 0) {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput:
			if s.ensureWaitingCommitmentReminder(ctx, db, c, 0) {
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
			if s.ensureManualReviewRecovery(ctx, db, c, 0) || s.ensureWaitingCommitmentReminder(ctx, db, c, 30*time.Minute) {
				actions++
			}
		case c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitUserInput:
			if s.ensureWaitingCommitmentReminder(ctx, db, c, 30*time.Minute) {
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
	_, db, err := s.commitmentOwnedByPrincipal(ctx, p, commitmentID)
	if err != nil {
		return err
	}
	transitioned, err := db.AnswerCommitmentQuestionWithTransition(ctx, commitmentID, messageID, answer)
	if err != nil {
		return err
	}
	if transitioned {
		fireKey := commitmentID + ":answer:" + strings.TrimSpace(messageID)
		if strings.TrimSpace(messageID) == "" {
			fireKey = commitmentID + ":answer:" + fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))
		}
		payload := `{"message_id":` + quoteJSON(messageID) + `,"answer":` + quoteJSON(answer) + `}`
		if _, err := db.ScheduleWakeup(ctx, commitmentID, fireKey, "question_answered", payload, time.Now().UTC()); err != nil {
			return err
		}
		go s.processDueCommitmentWakeups(db)
	}
	return nil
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
		Blocker: c.Blocker, ActiveRunID: c.ActiveRunID, ExecutionEpoch: c.ExecutionEpoch, CheckpointVersion: c.CheckpointVersion,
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
		return
	}
	ask := &SessionPendingAsk{Question: question}
	if pendingAskAnswersQuestion(sessionAsk, question) {
		ask.InputType = sessionAsk.InputType
		ask.Options = sessionAsk.Options
		ask.HandoffAnswers = sessionAsk.HandoffAnswers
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
	out.PendingAsk = ask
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
	sessionID := strings.TrimSpace(out.SessionID)
	if sessionID == "" {
		return nil
	}
	instanceID, err := db.InstanceIDForSession(ctx, out.TenantID, out.UserID, sessionID)
	if err != nil || strings.TrimSpace(instanceID) == "" {
		return nil
	}
	sess, err := db.GetSession(out.TenantID, out.UserID, instanceID, sessionID)
	if err != nil {
		return nil
	}
	return pendingAskOfSession(sess)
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
