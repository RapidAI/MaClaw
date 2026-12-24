package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// desktopTurnResult is the reply a background desktop run finished with.
// The admitting HTTP call has already returned, so the screenshot and the
// handoff cannot ride on that response. A later read of the run returns them.
// The picture stays in memory: the stored message is text only.
type desktopTurnResult struct {
	Ready         bool
	Handoff       bool
	Attention     string
	ScanReason    string
	ScanDirection string
	TenantID      string
	UserID        string
	InstanceID    string
	PersistErr    string
	Message       *agentservice.Message
	StoredAt      time.Time
}

const desktopTurnResultTTL = 6 * time.Hour

var (
	desktopTurnResults           sync.Map
	desktopTurnResultCleanupOnce sync.Once
)

func storeDesktopTurnResult(run *agentservice.Run, msg *agentservice.Message, handoff bool, attention string) {
	if run == nil || run.ID == "" {
		return
	}
	var copied *agentservice.Message
	if msg != nil {
		clone := *msg
		if len(msg.Attachments) > 0 {
			clone.Attachments = append([]agent.MessageAttachment(nil), msg.Attachments...)
		}
		if len(msg.Metadata) > 0 {
			meta := make(map[string]string, len(msg.Metadata))
			for key, value := range msg.Metadata {
				meta[key] = value
			}
			clone.Metadata = meta
		}
		copied = &clone
	}
	clearDesktopActivity(run.ID)
	scanReason, scanDirection := "", ""
	if notice, found := peekDesktopScan(run.TenantID, run.UserID, run.InstanceID); found {
		scanReason, scanDirection = notice.Reason, notice.Direction
	}
	desktopTurnResults.Store(run.ID, desktopTurnResult{
		Ready:         true,
		Handoff:       handoff,
		Attention:     attention,
		ScanReason:    scanReason,
		ScanDirection: scanDirection,
		TenantID:      run.TenantID,
		UserID:        run.UserID,
		InstanceID:    run.InstanceID,
		Message:       copied,
		StoredAt:      time.Now(),
	})
	desktopTurnResultCleanupOnce.Do(func() {
		go runDesktopTurnResultCleanup()
	})
	cleanupDesktopTurnResults(time.Now())
}

func runDesktopTurnResultCleanup() {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for now := range ticker.C {
		cleanupDesktopTurnResults(now)
	}
}

func cleanupDesktopTurnResults(now time.Time) {
	cutoff := now.Add(-desktopTurnResultTTL)
	desktopTurnResults.Range(func(key, value any) bool {
		item, _ := value.(desktopTurnResult)
		if !item.StoredAt.IsZero() && item.StoredAt.Before(cutoff) {
			desktopTurnResults.Delete(key)
		}
		return true
	})
}

func loadDesktopTurnAttempt(runID string) (desktopTurnResult, bool) {
	value, ok := desktopTurnResults.Load(runID)
	if !ok {
		return desktopTurnResult{}, false
	}
	item, _ := value.(desktopTurnResult)
	return item, true
}

func loadDesktopTurnResult(runID string) (desktopTurnResult, bool) {
	item, ok := loadDesktopTurnAttempt(runID)
	if !ok || !item.Ready {
		return desktopTurnResult{}, false
	}
	return item, true
}

func storeDesktopTurnFailure(run *agentservice.Run, err error) {
	if run == nil || run.ID == "" || err == nil {
		return
	}
	desktopTurnResults.Store(run.ID, desktopTurnResult{
		Ready:      false,
		PersistErr: err.Error(),
		StoredAt:   time.Now(),
	})
}

// desktopRunAPI is a run plus the desktop reply captured after admission.
type desktopRunAPI struct {
	agentservice.Run
	DesktopReady    bool                  `json:"desktop_ready"`
	DesktopHandoff  bool                  `json:"desktop_handoff"`
	AttentionReason string                `json:"attention_reason,omitempty"`
	ScanReason      string                `json:"scan_reason,omitempty"`
	ScanDirection   string                `json:"scan_direction,omitempty"`
	Message         *agentservice.Message `json:"message,omitempty"`
	// Activity is the step this run is in right now. It is empty once the
	// run has a finished reply. The words are a fixed phrase, never the
	// text the step typed.
	Activity string `json:"activity,omitempty"`
	// ScreenQueue is set while this run waits for another task of the same
	// bot to release the screen.
	ScreenQueue string `json:"screen_queue,omitempty"`
	// StatusLine is the live status for the bot's status area: run id,
	// step, latest progress, background job and its next check.
	StatusLine    string   `json:"status_line,omitempty"`
	ReceiptError  string   `json:"receipt_error,omitempty"`
	Process       []string `json:"process,omitempty"`
	ProgressWhere string   `json:"progress_where,omitempty"`
	ProgressNext  string   `json:"progress_next,omitempty"`
	ProgressOpen  string   `json:"progress_open,omitempty"`
	ProgressPath  string   `json:"progress_path,omitempty"`
}

func desktopRunAPIBody(dataRoot string, run *agentservice.Run, stored *agentservice.Message) any {
	sanitized := sanitizeRunPtrForAPI(dataRoot, run)
	if run == nil {
		return sanitized
	}
	if pending, found := loadDesktopTurnAttempt(run.ID); found && !pending.Ready {
		return desktopRunAPI{Run: sanitized, DesktopReady: false, ReceiptError: pending.PersistErr}
	}
	activity := loadDesktopActivity(run.ID)
	queue := desktopScreenQueue(run.ID)
	result, ok := loadDesktopTurnResult(run.ID)
	where, next, open, path, hasProgress := desktopProgressFields(run, result.Message)
	status := ""
	if !ok && run.Status == agentservice.RunStatusRunning {
		status = desktopRunStatusLine(run.ID, desktopRunLang(run))
		if queue != "" {
			if status != "" {
				status += " · " + queue
			} else {
				status = queue
			}
		}
		if note := restartNoticeOf(run); note != "" {
			if status != "" {
				status += " · " + note
			} else {
				status = note
			}
		}
	}
	if !ok && stored != nil && desktopTerminalRun(run.Status) && receiptOutcomesAgree(run, stored) {
		body := desktopRunAPI{Run: sanitized, Activity: activity, ScreenQueue: queue, StatusLine: status, DesktopReady: true, Message: stored}
		if notice, found := peekDesktopScan(run.TenantID, run.UserID, run.InstanceID); found {
			body.ScanReason = notice.Reason
			body.ScanDirection = notice.Direction
		}
		if hasProgress {
			body.ProgressWhere = where
			body.ProgressNext = next
			body.ProgressOpen = open
			body.ProgressPath = path
		}
		return body
	}
	if !ok && activity == "" && queue == "" && !hasProgress && status == "" {
		if notice, found := peekDesktopScan(run.TenantID, run.UserID, run.InstanceID); found {
			return desktopRunAPI{Run: sanitized, ScanReason: notice.Reason, ScanDirection: notice.Direction}
		}
		return sanitized
	}
	body := desktopRunAPI{Run: sanitized, Activity: activity, ScreenQueue: queue, StatusLine: status, Process: desktopProcessOf(run.ID)}
	if notice, found := peekDesktopScan(run.TenantID, run.UserID, run.InstanceID); found {
		body.ScanReason = notice.Reason
		body.ScanDirection = notice.Direction
	}
	if hasProgress {
		body.ProgressWhere = where
		body.ProgressNext = next
		body.ProgressOpen = open
		body.ProgressPath = path
	}
	if !ok {
		return body
	}
	body.DesktopReady = true
	body.DesktopHandoff = result.Handoff
	body.AttentionReason = result.Attention
	// A stored result keeps the scan only until the GUI takes it. Filling it
	// back in after ack would open the popup again on the next poll.
	if body.ScanReason == "" && !scanAcked(run.TenantID, run.UserID, run.InstanceID) {
		body.ScanReason = result.ScanReason
		body.ScanDirection = result.ScanDirection
	}
	body.Message = result.Message
	return body
}

// clearStoredDesktopScan drops a scan copied into a finished turn result.
// The GUI ack already blocks that copy; a later request_scan has to be able
// to publish a new popup without the old stored reason winning the poll.
func clearStoredDesktopScan(tenantID, userID, instanceID string) {
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	desktopTurnResults.Range(func(key, value any) bool {
		item, _ := value.(desktopTurnResult)
		if strings.TrimSpace(item.InstanceID) != instanceID {
			return true
		}
		if tenantID != "" && strings.TrimSpace(item.TenantID) != "" && strings.TrimSpace(item.TenantID) != tenantID {
			return true
		}
		if userID != "" && strings.TrimSpace(item.UserID) != "" && strings.TrimSpace(item.UserID) != userID {
			return true
		}
		item.ScanReason = ""
		item.ScanDirection = ""
		desktopTurnResults.Store(key, item)
		return true
	})
}

// receiptOutcomesAgree reports whether the run row and the reply name the
// same task outcome. A read that crosses the receipt write must not publish
// one new half beside the other old half.
func receiptOutcomesAgree(run *agentservice.Run, msg *agentservice.Message) bool {
	if run == nil || msg == nil {
		return false
	}
	runOutcome := ""
	if run.Metadata != nil {
		runOutcome = strings.TrimSpace(run.Metadata[agentservice.TaskOutcomeKey])
	}
	msgOutcome := ""
	if msg.Metadata != nil {
		msgOutcome = strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	}
	return runOutcome == msgOutcome
}

func restartNoticeOf(run *agentservice.Run) string {
	if run == nil || run.Metadata == nil {
		return ""
	}
	return strings.TrimSpace(run.Metadata["restart_notice"])
}

func desktopTerminalRun(status agentservice.RunStatus) bool {
	switch status {
	case agentservice.RunStatusSucceeded, agentservice.RunStatusPaused, agentservice.RunStatusFailed, agentservice.RunStatusCancelled:
		return true
	default:
		return false
	}
}

// desktopStoredTerminalMessage is the assistant reply already stored for a
// finished run. A receipt still being written in this process is not
// served. A pending receipt whose writer is gone (a restart) is finalized
// as unverified instead of being treated as the pre-receipt outcome.
func desktopStoredTerminalMessage(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, run *agentservice.Run) *agentservice.Message {
	if svc == nil || run == nil || strings.TrimSpace(run.AssistantMessageID) == "" {
		return nil
	}
	if _, ok := loadDesktopTurnResult(run.ID); ok {
		return nil
	}
	if pending, found := loadDesktopTurnAttempt(run.ID); found && !pending.Ready {
		return nil
	}
	if !desktopTerminalRun(run.Status) {
		return nil
	}
	if agentservice.RunReceiptInFlight(run.ID) {
		return nil
	}
	if run.Metadata != nil && strings.TrimSpace(run.Metadata[agentservice.ReceiptPendingKey]) == "1" {
		return desktopAbandonPendingReceipt(ctx, svc, p, run)
	}
	msg, err := svc.GetMessage(ctx, p, run.InstanceID, run.SessionID, run.AssistantMessageID)
	if err != nil {
		return nil
	}
	return msg
}

// desktopAbandonPendingReceipt finalizes a receipt whose writer is gone.
// A pre-receipt "done" becomes unverified. An outcome that was already
// not done is kept. The pending flag is cleared with that write.
func desktopAbandonPendingReceipt(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, run *agentservice.Run) *agentservice.Message {
	msg, err := svc.GetMessage(ctx, p, run.InstanceID, run.SessionID, run.AssistantMessageID)
	if err != nil || msg == nil {
		return nil
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	outcome := strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	switch outcome {
	case agentservice.TaskOutcomePartial, agentservice.TaskOutcomeBlocked, agentservice.TaskOutcomeNotSubmitted, agentservice.TaskOutcomeUnconfirmed, agentservice.TaskOutcomeUnverified, agentservice.TaskOutcomeAwaitingUser, agentservice.TaskOutcomeRunning:
	default:
		outcome = agentservice.TaskOutcomeUnverified
		msg.Metadata[agentservice.TaskOutcomeKey] = outcome
		alreadyNoticed := desktopNoticeAttached(msg.Metadata)
		if !alreadyNoticed && !desktopHasUnverifiedNotice(msg.Content) {
			if strings.TrimSpace(msg.Content) == "" {
				msg.Content = desktopUnverifiedSentence
			} else {
				msg.Content = desktopUnverifiedSentence + "\n" + msg.Content
			}
			msg.Metadata[agentservice.TaskOutcomeNoticeAttached] = "1"
		}
		if !alreadyNoticed && !desktopHasUnverifiedNotice(msg.Metadata["send_to_user"]) {
			msg.Metadata["send_to_user"] = strings.TrimSpace(msg.Content)
			msg.Metadata["send_to_user_kind"] = "report"
		}
	}
	if err := svc.PersistRunReceipt(run, msg); err != nil {
		return nil
	}
	return msg
}

func desktopProgressFields(run *agentservice.Run, msg *agentservice.Message) (where, next, open, path string, ok bool) {
	if msg != nil && msg.Metadata != nil {
		where = strings.TrimSpace(msg.Metadata["progress_where"])
		next = strings.TrimSpace(msg.Metadata["progress_next"])
		open = strings.TrimSpace(msg.Metadata["progress_open"])
		path = strings.TrimSpace(msg.Metadata["progress_path"])
		if where != "" || next != "" || open != "" {
			return where, next, open, path, true
		}
	}
	ids := make([]string, 0, 2)
	if run != nil {
		if id := strings.TrimSpace(run.SessionID); id != "" {
			ids = append(ids, id)
		}
		if id := strings.TrimSpace(run.ID); id != "" && id != strings.TrimSpace(run.SessionID) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		copy, found := desktopbot.RecallProgress(id)
		if !found {
			continue
		}
		return copy.Sections.WhereWeAre, copy.Sections.NextStep, copy.Sections.OpenProblems, copy.Path, true
	}
	return "", "", "", "", false
}
