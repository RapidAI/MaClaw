package agentservice

import (
	"context"
	"errors"
	"strings"
)

func (s *Service) registerRunCancel(runID string, cancel context.CancelFunc) {
	if strings.TrimSpace(runID) == "" || cancel == nil {
		return
	}
	s.runMu.Lock()
	if s.closed {
		s.runMu.Unlock()
		// Close may have taken its cancellation snapshot just before this run
		// was registered. Cancel immediately so a late admission cannot keep
		// shutdown waiting on an uncancellable executor.
		cancel()
		return
	}
	if s.runningRuns == nil {
		s.runningRuns = map[string]context.CancelFunc{}
	}
	s.runningRuns[runID] = cancel
	s.runMu.Unlock()
}

func (s *Service) takeRunCancel(runID string) (context.CancelFunc, bool) {
	if strings.TrimSpace(runID) == "" {
		return nil, false
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	cancel, ok := s.runningRuns[runID]
	if ok {
		delete(s.runningRuns, runID)
	}
	if s.draining.Load() && s.drainCond != nil {
		s.drainCond.Broadcast()
	}
	return cancel, ok
}

// peekRunCancel reports whether this process holds runID's cancel func.
func (s *Service) peekRunCancel(runID string) (context.CancelFunc, bool) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	cancel, ok := s.runningRuns[runID]
	return cancel, ok
}

func (s *Service) clearRunCancel(runID string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	s.runMu.Lock()
	delete(s.runningRuns, runID)
	if s.draining.Load() && s.drainCond != nil {
		s.drainCond.Broadcast()
	}
	s.runMu.Unlock()
	ClearRunTool(runID)
	if RunEnded != nil {
		RunEnded(runID)
	}
}

func (s *Service) GetRun(ctx context.Context, p Principal, instanceID, runID string) (*Run, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	v, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID)
	if err != nil {
		return nil, err
	}
	enriched, err := s.enrichRun(v)
	if err != nil {
		return nil, err
	}
	return &enriched, nil
}

// AfterRunCancelled runs after a run is recorded cancelled. The host stops
// a background job that this run started. A watch report of another job is
// not that run. Nil is a no-op.
var AfterRunCancelled func(instanceID, runID string)

func (s *Service) CancelRun(ctx context.Context, p Principal, instanceID, runID string) (*Run, error) {
	return s.CancelRunWithReason(ctx, p, instanceID, runID, "")
}

// CancelRunWithReason stops a run and records why it stopped. The reason is
// what the reader can act on: "run cancelled" alone is a dead end, because
// nothing says whether the person asked, the desktop hung, or the host gave
// up (2026-12-07, Bot 2's cancelled test run reached nobody).
func (s *Service) CancelRunWithReason(ctx context.Context, p Principal, instanceID, runID, reason string) (*Run, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	_ = ctx
	if _, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID); err != nil {
		return nil, err
	}
	run, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID)
	if err != nil {
		return nil, err
	}
	cancel, ok := s.takeRunCancel(run.ID)
	if !ok && run.Status == RunStatusRunning && s.now().Sub(run.StartedAt) > orphanCancelGrace {
		// No executor in this process holds the run (it died with an earlier
		// process). Stop means stop: record it cancelled so it no longer
		// blocks the session. A just-admitted run (cancel not registered
		// yet) is inside the grace window and keeps the old answer.
		cancel, ok = func() {}, true
	}
	if !ok || run.Status != RunStatusRunning {
		if run.Status == RunStatusCancelled {
			enriched, enrichErr := s.enrichRun(run)
			if enrichErr != nil {
				return nil, enrichErr
			}
			return &enriched, nil
		}
		return nil, ErrRunNotRunning
	}
	cancel()
	// A run held at a step boundary must wake to see its context cancelled.
	if s.pauses.release(run.ID) {
		s.persistPauses()
	}
	completed := s.now()
	// Whatever was queued for this run will never be consumed now. Reaping
	// reports each item once so the caller can tell the person it did not
	// apply, instead of leaving their input unaccounted for.
	s.reapRunSupplements(run.ID)
	run.Status = RunStatusCancelled
	run.Error = "run cancelled"
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		run.Error = "run cancelled: " + trimmed
	}
	run.CompletedAt = &completed
	run.DurationMs = completed.Sub(run.StartedAt).Milliseconds()
	cancelledEvent := runTerminalEventFor(run, "run.cancelled", map[string]any{"error": run.Error, "reason": strings.TrimSpace(reason)})
	committed, terminalErr := s.saveRunTerminalWithEvents(run, []RunEvent{cancelledEvent})
	if terminalErr != nil {
		// Keep cancellation authoritative even when an optional event
		// transaction is unavailable; the executor will replay the same
		// deterministic event id when it observes context cancellation.
		if saveErr := s.store.SaveRun(run); saveErr != nil {
			return nil, saveErr
		}
		committed = false
		terminalErr = nil
	}
	if !committed {
		s.emitRunEvent(run, cancelledEvent.Type, cancelledEvent.Payload)
	}
	_ = s.recordAudit(auditRecord{TenantID: p.TenantID, UserID: p.UserID, Action: "run.cancel_requested", ResourceType: "run", ResourceID: run.ID, ActorType: "user", ActorTenantID: p.TenantID, ActorUserID: p.UserID, Metadata: map[string]string{"instance_id": instanceID, "session_id": run.SessionID, "reason": strings.TrimSpace(reason)}})
	if AfterRunCancelled != nil {
		AfterRunCancelled(instanceID, run.ID)
	}
	enriched, err := s.enrichRun(run)
	if err != nil {
		return nil, err
	}
	return &enriched, nil
}

// failPanickedRun records an admitted run that crashed. CancelRun only
// accepts a run whose cancel func is already registered, and it stores
// "run cancelled", which hides the crash from the poller. A run that
// already reached a terminal status is left alone.
func (s *Service) failPanickedRun(p Principal, instanceID, runID, reason string) (*Run, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	if cancel, ok := s.takeRunCancel(runID); ok && cancel != nil {
		cancel()
	}
	// A crashed run still owes the person a report for whatever it queued but
	// never consumed. This is the only path that observes a panic, so the reap
	// cannot live only on the normal completion path.
	s.reapRunSupplements(runID)
	run, err := s.store.GetRun(p.TenantID, p.UserID, instanceID, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != RunStatusRunning {
		enriched, enrichErr := s.enrichRun(run)
		if enrichErr != nil {
			return nil, enrichErr
		}
		return &enriched, nil
	}
	completed := s.now()
	run.Status = RunStatusFailed
	run.Error = reason
	run.CompletedAt = &completed
	run.DurationMs = completed.Sub(run.StartedAt).Milliseconds()
	failedEvent := runTerminalEventFor(run, "run.failed", map[string]any{"error": run.Error})
	committed, terminalErr := s.saveRunTerminalWithEvents(run, []RunEvent{failedEvent})
	if terminalErr != nil {
		if saveErr := s.store.SaveRun(run); saveErr != nil {
			return nil, saveErr
		}
		committed = false
	}
	if !committed {
		s.emitRunEvent(run, failedEvent.Type, failedEvent.Payload)
	}
	enriched, err := s.enrichRun(run)
	if err != nil {
		return nil, err
	}
	return &enriched, nil
}

func (s *Service) ListRuns(ctx context.Context, p Principal, instanceID string, in ListRunsInput) ([]Run, error) {
	if err := s.beginRequest(); err != nil {
		return nil, err
	}
	defer s.activeRequests.Done()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if _, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID); err != nil {
		return nil, err
	}
	items, err := s.store.ListRuns(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return nil, err
	}
	status := in.Status
	sessionID := strings.TrimSpace(in.SessionID)
	responseSource := strings.TrimSpace(in.ResponseSource)
	filtered := make([]Run, 0, len(items))
	for _, item := range items {
		if status != "" && item.Status != status {
			continue
		}
		if sessionID != "" && item.SessionID != sessionID {
			continue
		}
		if responseSource != "" && strings.TrimSpace(item.ResponseSource) != responseSource {
			continue
		}
		if in.WaitingForUser != nil && item.WaitingForUser != *in.WaitingForUser {
			continue
		}
		filtered = append(filtered, item)
	}
	return s.enrichRuns(filtered)
}

func (s *Service) hasRunningRuns(tenantID, userID, instanceID, sessionID string) (bool, error) {
	runs, err := s.store.ListRuns(tenantID, userID, instanceID)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if sessionID != "" && run.SessionID != sessionID {
			continue
		}
		if run.Status == RunStatusRunning {
			return true, nil
		}
	}
	return false, nil
}

// stopRunningRunsForDelete cancels every running run on this instance so
// DeleteInstance can remove it. CancelRun already records a live or orphaned
// run as cancelled. A run still marked running (just admitted, cancel not
// registered yet) is recorded the same way, and its executor is cancelled if
// it appears in the meantime.
func (s *Service) stopRunningRunsForDelete(ctx context.Context, p Principal, instanceID string) error {
	runs, err := s.store.ListRuns(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.Status != RunStatusRunning {
			continue
		}
		if _, err := s.CancelRun(ctx, p, instanceID, run.ID); err != nil && !errors.Is(err, ErrRunNotRunning) && !errors.Is(err, ErrRunNotFound) {
			return err
		}
	}
	runs, err = s.store.ListRuns(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return err
	}
	now := s.now()
	for _, run := range runs {
		if run.Status != RunStatusRunning {
			continue
		}
		if cancel, ok := s.takeRunCancel(run.ID); ok && cancel != nil {
			cancel()
		}
		if s.pauses.release(run.ID) {
			s.persistPauses()
		}
		s.reapRunSupplements(run.ID)
		run.Status = RunStatusCancelled
		run.Error = "run cancelled"
		completed := now
		run.CompletedAt = &completed
		run.DurationMs = completed.Sub(run.StartedAt).Milliseconds()
		if err := s.store.SaveRun(run); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) collectRunningRunBlockers(tenantID, userID string) ([]DeleteBlocker, error) {
	instances, err := s.store.ListInstances(tenantID, userID)
	if err != nil {
		return nil, err
	}
	blockers := make([]DeleteBlocker, 0)
	for _, inst := range instances {
		runs, err := s.store.ListRuns(tenantID, userID, inst.ID)
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if run.Status != RunStatusRunning {
				continue
			}
			blockers = append(blockers, DeleteBlocker{
				Kind:       "running_run",
				TenantID:   tenantID,
				UserID:     userID,
				InstanceID: inst.ID,
				SessionID:  run.SessionID,
				RunID:      run.ID,
				Reason:     "instance has a running run",
			})
		}
	}
	return blockers, nil
}

func (s *Service) enrichSessions(items []Session) ([]Session, error) {
	out := make([]Session, 0, len(items))
	for _, item := range items {
		enriched, err := s.enrichSession(item)
		if err != nil {
			return nil, err
		}
		out = append(out, enriched)
	}
	return out, nil
}

func (s *Service) enrichSession(sess Session) (Session, error) {
	sess.WaitingForUser = sess.Metadata != nil && sess.Metadata[sessionMetaPendingAskUser] == "true"
	if sess.WaitingForUser {
		sess.PendingAsk = &SessionPendingAsk{
			Question:  strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserQuestion]),
			InputType: strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserInputType]),
			Options:   parsePendingAskUserOptions(sess.Metadata[sessionMetaPendingAskUserOptions]),
		}
	}
	messages, err := s.store.ListMessages(sess.ID)
	if err != nil {
		return Session{}, err
	}
	if len(messages) > 0 {
		last := messages[len(messages)-1].CreatedAt
		sess.LastMessageAt = &last
	}
	return sess, nil
}

func (s *Service) enrichRuns(items []Run) ([]Run, error) {
	out := make([]Run, 0, len(items))
	for _, item := range items {
		enriched, err := s.enrichRun(item)
		if err != nil {
			return nil, err
		}
		out = append(out, enriched)
	}
	return out, nil
}

func (s *Service) enrichRun(run Run) (Run, error) {
	if run.CompletedAt != nil {
		run.DurationMs = run.CompletedAt.Sub(run.StartedAt).Milliseconds()
	}
	s.fillBotTask(&run)
	if strings.TrimSpace(run.AssistantMessageID) == "" {
		return run, nil
	}
	msg, err := s.store.GetMessage(run.SessionID, run.AssistantMessageID)
	if errors.Is(err, ErrMessageNotFound) {
		return run, nil
	}
	if err != nil {
		return Run{}, err
	}
	if msg.Metadata != nil {
		run.ResponseSource = strings.TrimSpace(msg.Metadata[metaResponseSource])
		run.WaitingForUser = normalizeResponseSourceKind(run.ResponseSource).IsWaitingForUser()
	}
	if TaskOutcomeNeedsUser(runTaskOutcome(run, &msg)) {
		run.WaitingForUser = true
	}
	return run, nil
}

// fillBotTask copies the user line onto a running run that was admitted
// before the run itself stored one. A missing message leaves the row as it is
// so one gap cannot blank the whole task list.
func (s *Service) fillBotTask(run *Run) {
	if s == nil || run == nil || run.Status != RunStatusRunning {
		return
	}
	task := strings.TrimSpace(run.Metadata[botTaskMetaKey])
	if task != "" && task != restartNoticeContinue && strings.TrimSpace(run.Metadata["bot_id"]) != "" {
		return
	}
	if strings.TrimSpace(run.UserMessageID) == "" || strings.TrimSpace(run.SessionID) == "" {
		return
	}
	msg, err := s.store.GetMessage(run.SessionID, run.UserMessageID)
	if err != nil {
		return
	}
	// The store may hand back its live map. Copy before adding the line so a
	// list does not rewrite the saved run.
	run.Metadata = cloneMap(run.Metadata)
	if task == restartNoticeContinue {
		delete(run.Metadata, botTaskMetaKey)
	}
	stampBotRunIdentity(run, msg.Metadata, msg.Content)
}
