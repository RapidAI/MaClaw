package main

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// A watcher turn (a check, or the resume after a job ends) is started by
// this server, not by Hub, so nobody fetches its final reply: papers 11-12
// 00:18, Bot 1's check read the real training log (dev F1 0.9109, 24.6 → 4–5
// samples/s, will hit the 2-hour limit), wrote it as its final reply, said
// 「已把这一情况告知本人」, and the person never saw it (no say was made).
// The final reply of a watcher turn is therefore delivered through the same
// say path, unless the turn already said something or has nothing new
// (empty reply or the silent token).
const desktopLongJobSilentToken = "NO_UPDATE"

var (
	desktopLongJobFollowEvery = 10 * time.Second
	desktopLongJobFollowMax   = 45 * time.Minute
)

// desktopLongJobRunGetter reads a run and its reply; tests replace it.
var desktopLongJobRunGetter = func(ctx context.Context, p agentservice.Principal, instanceID, sessionID, runID string) (status agentservice.RunStatus, reply string, err error) {
	svc := desktopLongJobService
	if svc == nil {
		return "", "", nil
	}
	run, err := svc.GetRun(ctx, p, instanceID, runID)
	if err != nil || run == nil {
		return "", "", err
	}
	if run.Status == agentservice.RunStatusRunning || strings.TrimSpace(run.AssistantMessageID) == "" {
		return run.Status, "", nil
	}
	msg, err := svc.GetMessage(ctx, p, instanceID, sessionID, run.AssistantMessageID)
	if err != nil || msg == nil {
		return run.Status, "", err
	}
	// The person's result is the structured finish recorded at completion.
	// Recomputing it here is too late: the receipt already dropped the
	// in-memory steps, and the model's raw reply would become the outcome.
	return run.Status, desktopLongJobDeliveredOutcome(runID, *msg), nil
}

// desktopLongJobDeliveredOutcome is what a finished watcher turn says.
// The completion hook already stored the sentence. That file is what is
// said after the receipt cleanup. A finish still in memory is only the
// fallback for a run whose receipt has not been written yet.
func desktopLongJobDeliveredOutcome(runID string, msg agentservice.Message) string {
	if sentence, ok := desktopStoredFinishSentence(runID); ok {
		return sentence
	}
	outcome, why := desktopRunOutcome(runID, &msg)
	if fin, ok := desktopComposeRunFinish(runID, msg, outcome, why); ok {
		// The composition can raise a takeover for this run. This path runs
		// AFTER the receipt was written, so no receipt is left to carry it:
		// take the flags for this run and drop them, rather than leaving
		// them for an unrelated later turn — a stale flag would hand the
		// desktop over there.
		scope := desktopOwner(agentruntime.Scope{TenantID: msg.TenantID, UserID: msg.UserID, InstanceID: msg.InstanceID, RunID: runID})
		takeDesktopTurn(scope.TenantID, scope.UserID, scope.InstanceID, runID)
		if sentence := strings.TrimSpace(fin.Sentence()); sentence != "" {
			return sentence
		}
	}
	return msg.Content
}

// desktopLongJobSourceSentence is the launcher run's stored finish.
// The watch run is not that run: its reply is the model's log, and its
// own receipt does not carry the measured result.
func desktopLongJobSourceSentence(j *desktopLongJob) (string, bool) {
	if j == nil {
		return "", false
	}
	source := strings.TrimSpace(j.SourceRun)
	if source == "" {
		return "", false
	}
	return desktopStoredFinishSentence(source)
}

// desktopLongJobRunSaid: the turn already spoke with action=say.
func desktopLongJobRunSaid(instanceID, runID string) bool {
	key := instanceID + "|" + runID + "|"
	desktopSayRuns.mu.Lock()
	defer desktopSayRuns.mu.Unlock()
	return desktopSayRuns.runs[key].n > 0
}

// desktopLongJobWatchReply is what of a watcher turn's final reply goes to
// the person: "" when there is nothing to send.
func desktopLongJobWatchReply(reply string) string {
	reply = strings.TrimSpace(reply)
	if reply == "" || strings.Contains(reply, desktopLongJobSilentToken) {
		return ""
	}
	return correctDesktopAttachClaim(reply, 0)
}

// desktopLongJobWatchReplyWith: attached is how many files go out with it.
func desktopLongJobWatchReplyWith(reply string, attached int) string {
	reply = strings.TrimSpace(reply)
	if reply == "" || strings.Contains(reply, desktopLongJobSilentToken) {
		return ""
	}
	return correctDesktopAttachClaim(reply, attached)
}

func desktopLongJobFollowRun(ctx context.Context, p agentservice.Principal, j *desktopLongJob, runID string, dec desktopLongJobDecision) {
	desktopLongJobFollowRunFiles(ctx, p, j, runID, dec, nil)
}

func desktopLongJobFollowRunFiles(ctx context.Context, p agentservice.Principal, j *desktopLongJob, runID string, dec desktopLongJobDecision, files *desktopWatchFiles) {
	if j == nil || strings.TrimSpace(runID) == "" {
		return
	}
	jobID, instanceID, sessionID := j.ID, j.InstanceID, j.SessionID
	deadline := desktopLongJobNow().Add(desktopLongJobFollowMax)
	for {
		if !desktopLongJobSleep(ctx, desktopLongJobFollowEvery) {
			return
		}
		status, reply, err := desktopLongJobRunGetter(ctx, p, instanceID, sessionID, runID)
		if err != nil {
			log.Printf("[desktop-longjob] job=%s watch run %s: %v", jobID, runID, err)
		}
		if status == agentservice.RunStatusRunning || status == "" {
			if desktopLongJobNow().After(deadline) {
				log.Printf("[desktop-longjob] job=%s watch run %s still running after %s; not followed further", jobID, runID, desktopLongJobFollowMax)
				return
			}
			continue
		}
		if status != agentservice.RunStatusSucceeded {
			log.Printf("[desktop-longjob] job=%s watch run %s ended %s", jobID, runID, status)
			return
		}
		attached := files.take()
		if cur := desktopLongJobGet(jobID); cur != nil {
			j = cur
		}
		if sentence, ok := desktopLongJobSourceSentence(j); ok && strings.TrimSpace(j.SourceRun) != strings.TrimSpace(runID) {
			reply = sentence
		}
		spoke := desktopLongJobRunSaid(instanceID, runID)
		if spoke && len(attached) == 0 {
			log.Printf("[desktop-longjob] job=%s watch run %s (%s) spoke itself", jobID, runID, dec)
			return
		}
		text := ""
		if !spoke {
			text = desktopLongJobWatchReplyWith(desktopGuardDeliveryText(runID, reply), len(attached))
		}
		if text == "" && len(attached) == 0 {
			log.Printf("[desktop-longjob] job=%s watch run %s (%s): nothing new, silent", jobID, runID, dec)
			return
		}
		text = desktopWatchFilesText(text, attached)
		cur := desktopLongJobGet(jobID)
		if cur == nil {
			cur = j
		}
		body := map[string]any{
			"tenant_id":    cur.TenantID,
			"user_id":      desktopOwnerUserID(cur.UserID),
			"instance_id":  instanceID,
			"room":         "",
			"text":         text,
			"message_kind": desktopMsgOutcome,
			"key":          desktopMessageKey(instanceID+"|"+runID, "watch-reply", text),
		}
		if len(attached) > 0 {
			body["files"] = desktopWatchFilesBody(attached)
		}
		err = desktopLongJobSayFunc(context.WithoutCancel(ctx), body)
		if err != nil && len(attached) > 0 && desktopSayRefusedFiles(err) {
			// An older Hub reads a small say body only: say the text and
			// name the files that stayed on the computer.
			delete(body, "files")
			body["text"] = correctDesktopAttachClaim(text, 0) + "\n" + desktopWatchFilesMissed(attached)
			body["key"] = desktopMessageKey(instanceID+"|"+runID, "watch-reply-nofiles", text)
			err = desktopLongJobSayFunc(context.WithoutCancel(ctx), body)
			attached = nil
		}
		if err != nil && !strings.Contains(err.Error(), "ALREADY_SAID") && !strings.Contains(err.Error(), "409") {
			log.Printf("[desktop-longjob] job=%s watch run %s reply not delivered: %v", jobID, runID, err)
			return
		}
		log.Printf("[desktop-longjob] job=%s watch run %s (%s) reply delivered len=%d files=%d", jobID, runID, dec, len([]rune(text)), len(attached))
		if cur != nil {
			cur.LastNotice = desktopLongJobNow()
			_ = desktopLongJobSave(cur)
		}
		return
	}
}
