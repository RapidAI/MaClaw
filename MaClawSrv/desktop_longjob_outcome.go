package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// A finished or failed background job is one structured completion. The raw
// log is context for a single summary turn and a file on the job record.
// It is not posted in the chat. Jobs that share a goal share that one turn.

func desktopLongJobTerminal(j *desktopLongJob) bool {
	return j != nil && (j.Status == "done" || j.Status == "failed")
}

// desktopControlTaskLabel is the short title a machine-injected turn carries
// in the person's task list. MaClawSrv keeps no per-user language setting, so
// the words follow the language of the work itself: the reference is the
// person's own text (the source run's task line, or the plan being
// continued). An empty reference defaults to Chinese — that is the product's
// first language, and the lookup only fails when nothing better is known.
func desktopControlTaskLabel(kind, reference string) string {
	zh := strings.TrimSpace(reference) == ""
	for _, r := range reference {
		if unicode.Is(unicode.Han, r) {
			zh = true
			break
		}
	}
	if zh {
		switch kind {
		case "outcome":
			return "后台任务完成汇报"
		case "watch":
			return "后台长任务巡查"
		}
		return "自动继续上一步"
	}
	switch kind {
	case "outcome":
		return "Background task report"
	case "watch":
		return "Background job check"
	}
	return "Resuming the previous step"
}

// desktopControlSourceTask reads the task line of the run that started this
// job — the person's own words, in their own language. Any failure is quiet:
// the label helper treats an empty reference as Chinese.
func desktopControlSourceTask(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, j *desktopLongJob) string {
	if svc == nil || j == nil || strings.TrimSpace(j.SourceRun) == "" {
		return ""
	}
	run, err := svc.GetRun(ctx, principal, j.InstanceID, j.SourceRun)
	if err != nil || run == nil {
		return ""
	}
	return strings.TrimSpace(run.Metadata["bot_task"])
}

// desktopControlSourceOrigin propagates bot_origin (e.g. "schedule") from the
// source run onto machine-injected follow-ups so scheduled background turns
// keep their schedule classification (suppressing interim stall telemetry).
func desktopControlSourceOrigin(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, j *desktopLongJob) string {
	if svc == nil || j == nil || strings.TrimSpace(j.SourceRun) == "" {
		return ""
	}
	run, err := svc.GetRun(ctx, principal, j.InstanceID, j.SourceRun)
	if err != nil || run == nil {
		return ""
	}
	return strings.TrimSpace(run.Metadata["bot_origin"])
}

// desktopLongJobGoalKey is the conversation goal, not a phrase in the command.
// Rounds of one experiment share a lineage. Other jobs share the session they
// were started in.
func desktopLongJobGoalKey(j *desktopLongJob) string {
	if j == nil {
		return ""
	}
	if lin := strings.TrimSpace(j.Lineage); lin != "" {
		return "lineage:" + lin
	}
	if sid := strings.TrimSpace(j.SessionID); sid != "" {
		return "session:" + strings.TrimSpace(j.InstanceID) + ":" + sid
	}
	return "job:" + j.ID
}

// desktopLongJobExitKind is why a failed job has the exit it has.
// code: the process wrote job.exit. no_exit: the process is gone and job.exit
// was not. process_gone: there is no process id to read. unknown: none of those.
func desktopLongJobExitKind(j *desktopLongJob) string {
	if j == nil || j.Status != "failed" {
		if j != nil && j.ExitCode != nil {
			return "code"
		}
		return ""
	}
	if j.ExitCode != nil {
		return "code"
	}
	if strings.TrimSpace(j.PID) == "" && !j.Alive {
		return "process_gone"
	}
	if !j.Alive {
		return "no_exit"
	}
	return "unknown"
}

func desktopLongJobOutcomeMode(jobs []*desktopLongJob) string {
	ask, cont := false, false
	for _, j := range jobs {
		switch strings.ToLower(strings.TrimSpace(j.Decision)) {
		case "ask_user":
			ask = true
		case "continue":
			cont = true
		}
	}
	if ask {
		return "ask"
	}
	if cont {
		return "continue"
	}
	return "judge"
}

func desktopLongJobGoalJobs(goal string) []*desktopLongJob {
	var out []*desktopLongJob
	for _, j := range desktopLongJobAll() {
		if desktopLongJobGoalKey(j) != goal || !desktopLongJobTerminal(j) {
			continue
		}
		out = append(out, j)
	}
	return out
}

func desktopLongJobWriteCompletion(j *desktopLongJob) {
	if j == nil || strings.TrimSpace(j.Dir) == "" {
		return
	}
	rec := map[string]any{
		"job_id":    j.ID,
		"goal":      desktopLongJobGoalKey(j),
		"status":    j.Status,
		"exit_kind": desktopLongJobExitKind(j),
		"exit_code": j.ExitCode,
		"tail":      j.LastTail,
		"log_file":  j.LogFile,
		"command":   j.Command,
		"recorded":  desktopLongJobNow().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(j.Dir, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(j.Dir, "completion.json"), raw, 0o644)
}

var desktopLongJobOutcomeMu sync.Mutex

// desktopLongJobScheduleOutcome records the completion and starts at most
// one summary turn for the goal. A run that is already going does not drop
// the summary: it is queued until that run ends.
func desktopLongJobScheduleOutcome(ctx context.Context, j *desktopLongJob) error {
	if !desktopLongJobTerminal(j) {
		return nil
	}
	desktopLongJobOutcomeMu.Lock()
	if cur := desktopLongJobGet(j.ID); cur != nil {
		if j.OutcomeState == "" || cur.OutcomeRun != "" || cur.OutcomeState == "sent" || cur.OutcomeState == "folded" || cur.OutcomeState == "record" {
			j.OutcomeState = cur.OutcomeState
			j.OutcomeRun = cur.OutcomeRun
			j.OutcomeWait = cur.OutcomeWait
		}
	}
	goal := desktopLongJobGoalKey(j)
	j.OutcomeGoal = goal
	desktopLongJobWriteCompletion(j)
	if j.OutcomeState == "sent" && strings.TrimSpace(j.OutcomeRun) == "" {
		if outcomeRun := desktopLongJobFindOutcomeRun(ctx, j); outcomeRun != "" {
			// The process may have died in the small window after admitting the
			// outcome turn but before writing its id onto the job. The durable run
			// metadata is the same edge, so adopt it instead of duplicating the turn.
			j.OutcomeRun = outcomeRun
			_ = desktopLongJobSave(j)
		} else if desktopLongJobOutcomeSendStale(j, time.Now()) {
			// The pre-send mark is only a crash guard, not a terminal fact. If the
			// process died after persisting "sent" but before recording the outcome
			// run, keeping that mark forever would recreate the exact orphan this
			// reconciliation exists to remove. A slow in-flight admission gets a wide
			// grace period; after it the next scan may retry the summary.
			log.Printf("[desktop-longjob] job=%s outcome send mark is stale; reopening summary edge", j.ID)
			j.OutcomeState = "pending"
			j.OutcomeWait = ""
			_ = desktopLongJobSave(j)
		}
	}
	if j.OutcomeState == "record" && desktopLongJobCommitmentStillWaitingExternal(j) {
		// The generic owner-conclusion optimization may suppress a user-facing
		// duplicate, but it must not suppress the terminal turn that settles the
		// commitment. Reopen the outcome edge for that narrow case.
		j.OutcomeState = ""
	}
	if j.OutcomeState == "sent" || j.OutcomeState == "folded" || j.OutcomeState == "queued" || j.OutcomeState == "record" {
		_ = desktopLongJobSave(j)
		desktopLongJobOutcomeMu.Unlock()
		return nil
	}
	_ = desktopLongJobSave(j)
	siblings := desktopLongJobGoalJobs(goal)
	desktopLongJobOutcomeMu.Unlock()
	if desktopLongJobTryFoldIntoRunningOutcome(ctx, j, goal, siblings) {
		return nil
	}
	var waitRun string
	for _, s := range siblings {
		if s.OutcomeWait != "" && s.OutcomeRun == "" {
			waitRun = s.OutcomeWait
		}
	}
	if waitRun != "" && desktopLongJobService == nil {
		desktopLongJobOutcomeMu.Lock()
		if cur := desktopLongJobGet(j.ID); cur != nil {
			j = cur
		}
		if j.OutcomeRun == "" && j.OutcomeState != "sent" && j.OutcomeState != "folded" && j.OutcomeState != "record" {
			j.OutcomeState = "queued"
			j.OutcomeWait = waitRun
			_ = desktopLongJobSave(j)
		}
		desktopLongJobOutcomeMu.Unlock()
		log.Printf("[desktop-longjob] job=%s outcome queued with %s until run %s ends", j.ID, goal, waitRun)
		return nil
	}
	block, err := desktopLongJobBlockingRun(ctx, j)
	if err != nil {
		log.Printf("[desktop-longjob] job=%s outcome skipped: %v", j.ID, err)
		return err
	}
	if block != "" {
		desktopLongJobOutcomeMu.Lock()
		queued := 0
		for _, s := range siblings {
			if cur := desktopLongJobGet(s.ID); cur != nil {
				s = cur
			}
			if s.OutcomeRun != "" || s.OutcomeState == "sent" || s.OutcomeState == "folded" || s.OutcomeState == "record" {
				continue
			}
			s.OutcomeGoal = goal
			s.OutcomeState = "queued"
			s.OutcomeWait = block
			_ = desktopLongJobSave(s)
			queued++
		}
		desktopLongJobOutcomeMu.Unlock()
		log.Printf("[desktop-longjob] goal=%s outcome queued until run %s ends (%d jobs)", goal, block, queued)
		return nil
	}
	return desktopLongJobStartOutcome(ctx, siblings)
}

func desktopLongJobStartOutcome(ctx context.Context, jobs []*desktopLongJob) error {
	if len(jobs) == 0 {
		return nil
	}
	desktopLongJobOutcomeMu.Lock()
	fresh := make([]*desktopLongJob, 0, len(jobs))
	for _, j := range jobs {
		if j == nil {
			continue
		}
		if cur := desktopLongJobGet(j.ID); cur != nil {
			j = cur
		}
		if j.OutcomeRun != "" || j.OutcomeState == "sent" || j.OutcomeState == "folded" || j.OutcomeState == "record" {
			continue
		}
		fresh = append(fresh, j)
	}
	if len(fresh) == 0 {
		desktopLongJobOutcomeMu.Unlock()
		return nil
	}
	anchor := fresh[0]
	prompt := desktopLongJobOutcomePrompt(fresh)
	for _, j := range fresh {
		j.OutcomeGoal = desktopLongJobGoalKey(anchor)
		j.OutcomeState = "sent"
		j.OutcomeWait = ""
		_ = desktopLongJobSave(j)
	}
	desktopLongJobOutcomeMu.Unlock()

	runID, err := desktopLongJobOutcomeSend(ctx, anchor, prompt)

	desktopLongJobOutcomeMu.Lock()
	defer desktopLongJobOutcomeMu.Unlock()
	if err != nil {
		for _, j := range fresh {
			j.OutcomeState = "pending"
			_ = desktopLongJobSave(j)
		}
		log.Printf("[desktop-longjob] job=%s outcome skipped: %v", anchor.ID, err)
		return err
	}
	for _, j := range fresh {
		j.OutcomeRun = runID
		j.OutcomeState = "sent"
		_ = desktopLongJobSave(j)
	}
	log.Printf("[desktop-longjob] goal=%s outcome run %s covers %d jobs", desktopLongJobGoalKey(anchor), runID, len(fresh))
	return nil
}

func desktopLongJobFindOutcomeRun(ctx context.Context, j *desktopLongJob) string {
	svc := desktopLongJobService
	if svc == nil || j == nil || strings.TrimSpace(j.InstanceID) == "" || strings.TrimSpace(j.SessionID) == "" {
		return ""
	}
	if j.PrincipalUser == "" {
		if a, ok := desktopInstancePrincipal(j.InstanceID); ok {
			j.PrincipalTenant, j.PrincipalUser = a.TenantID, a.UserID
		} else if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
			j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
		}
	}
	if strings.TrimSpace(j.PrincipalUser) == "" {
		return ""
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	runs, err := svc.ListRuns(ctx, principal, j.InstanceID, agentservice.ListRunsInput{SessionID: j.SessionID})
	if err != nil {
		return ""
	}
	best := ""
	goal := desktopLongJobGoalKey(j)
	var bestStarted time.Time
	for _, run := range runs {
		if run.Metadata == nil {
			continue
		}
		// Siblings deliberately share one goal-scoped outcome turn. The admitted
		// run is labelled with the anchor job id, so after a crash a sibling must
		// also recognize the shared goal edge.
		if strings.TrimSpace(run.Metadata["long_job_id"]) != j.ID && strings.TrimSpace(run.Metadata["long_job_outcome"]) != goal {
			continue
		}
		if strings.TrimSpace(run.Metadata["long_job_outcome"]) == "" {
			continue
		}
		if best == "" || run.StartedAt.After(bestStarted) {
			best, bestStarted = run.ID, run.StartedAt
		}
	}
	return best
}

func desktopLongJobOutcomeSendStale(j *desktopLongJob, now time.Time) bool {
	if j == nil || j.OutcomeState != "sent" || strings.TrimSpace(j.OutcomeRun) != "" {
		return false
	}
	basis := j.LastPoll
	if basis.IsZero() {
		basis = j.LastChange
	}
	if basis.IsZero() {
		basis = j.Started
	}
	if basis.IsZero() {
		return true
	}
	return now.Sub(basis) >= 10*time.Minute
}

// desktopLongJobOutcomeSend starts the summary turn. Tests replace it.
var desktopLongJobOutcomeSend = desktopLongJobOutcomeSendDefault

func desktopLongJobOutcomeSendDefault(ctx context.Context, j *desktopLongJob, prompt string) (string, error) {
	svc := desktopLongJobService
	if j.PrincipalUser == "" {
		if a, ok := desktopInstancePrincipal(j.InstanceID); ok {
			j.PrincipalTenant, j.PrincipalUser = a.TenantID, a.UserID
		} else if svc != nil {
			if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
				j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
			}
		}
	}
	if svc == nil || j.PrincipalUser == "" {
		return "", fmt.Errorf("no service principal for this job")
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	srcTask := desktopControlSourceTask(ctx, svc, principal, j)
	metadata := map[string]string{
		"long_job_id":       j.ID,
		"long_job_outcome":  desktopLongJobGoalKey(j),
		"client_message_id": "longjob-outcome:" + j.ID,
		"control_input":     "true",
		"bot_task":          desktopControlTaskLabel("outcome", srcTask),
	}
	if srcTask != "" {
		metadata["commitment_title"] = srcTask
	}
	if origin := desktopControlSourceOrigin(ctx, svc, principal, j); origin != "" {
		metadata["bot_origin"] = origin
	}
	if sourceRun := strings.TrimSpace(j.SourceRun); sourceRun != "" {
		metadata["source_run_id"] = sourceRun
		if c, err := svc.GetCommitmentForRun(ctx, sourceRun); err == nil && strings.TrimSpace(c.ID) != "" {
			metadata["commitment_id"] = c.ID
			metadata["bot_id"] = c.BotID
			if strings.TrimSpace(metadata["commitment_title"]) == "" && strings.TrimSpace(c.Title) != "" {
				metadata["commitment_title"] = strings.TrimSpace(c.Title)
			}
			prompt = desktopLongJobPromptWithCommitmentSpec(prompt, c)
		}
	}
	in := agentservice.SendMessageInput{
		Content:   prompt,
		SessionID: j.SessionID,
		Metadata:  metadata,
	}
	files := &desktopWatchFiles{}
	in.PrepareExecution = files.prepare
	// The summary turn ends like an HTTP turn: one receipt, one ledger
	// entry and one trace (desktop_turn_settle.go).
	in.FinishExecution = desktopTurnSettleFinishHook(svc, desktopTurnSettleScope(principal.TenantID, principal.UserID, j.InstanceID), desktopTurnSettleBotID(j.InstanceID, j.BotID), desktopTurnSettleKindLongJob, desktopLongJobInstanceHasNoDesktop(j))
	_, run, err := svc.SendMessageAsync(context.WithoutCancel(ctx), principal, j.InstanceID, in)
	if err != nil {
		return "", desktopLongJobPermanent(err)
	}
	if run == nil {
		return "", fmt.Errorf("outcome run was not started")
	}
	desktopLongJobNoteWatchRun(run.ID, j.ID)
	go desktopLongJobFollowRunFiles(context.WithoutCancel(ctx), principal, j, run.ID, longJobResume, files)
	return run.ID, nil
}

func desktopLongJobBlockingRun(ctx context.Context, j *desktopLongJob) (string, error) {
	svc := desktopLongJobService
	if j == nil || strings.TrimSpace(j.SessionID) == "" {
		return "", nil
	}
	if j.PrincipalUser == "" {
		if a, ok := desktopInstancePrincipal(j.InstanceID); ok {
			j.PrincipalTenant, j.PrincipalUser = a.TenantID, a.UserID
		} else if svc != nil {
			if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
				j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
			}
		}
	}
	// No owner on record means there is no running run to wait for. The
	// summary send reports a missing principal itself.
	if svc == nil || j.PrincipalUser == "" {
		return "", nil
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	runs, err := svc.ListRuns(ctx, principal, j.InstanceID, agentservice.ListRunsInput{Status: agentservice.RunStatusRunning, SessionID: j.SessionID})
	if err != nil {
		return "", desktopLongJobPermanent(err)
	}
	if len(runs) == 0 {
		return "", nil
	}
	return runs[0].ID, nil
}

// desktopLongJobTryFoldIntoRunningOutcome folds j into a sibling's outcome run
// only when that outcome run is still actively running and accepts the
// supplement. Folding into an already-finished historical outcome run from the
// same session would drop j's completion and cause commitment reconciliation to
// misclassify the live task as unrecoverable.
func desktopLongJobTryFoldIntoRunningOutcome(ctx context.Context, j *desktopLongJob, goal string, siblings []*desktopLongJob) bool {
	seen := map[string]bool{}
	var candidates []string
	for _, s := range siblings {
		if s == nil || s.ID == j.ID {
			continue
		}
		runID := strings.TrimSpace(s.OutcomeRun)
		if runID == "" || seen[runID] {
			continue
		}
		seen[runID] = true
		candidates = append(candidates, runID)
	}
	if len(candidates) == 0 {
		return false
	}
	if desktopLongJobService == nil {
		sentRun := candidates[len(candidates)-1]
		j.OutcomeState = "folded"
		j.OutcomeRun = sentRun
		_ = desktopLongJobSave(j)
		log.Printf("[desktop-longjob] job=%s folded into outcome run %s for %s", j.ID, sentRun, goal)
		return true
	}
	svc := desktopLongJobService
	if j.PrincipalUser == "" {
		if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
			j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
		}
	}
	if j.PrincipalUser == "" || strings.TrimSpace(j.SessionID) == "" {
		return false
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	running, err := svc.ListRuns(ctx, principal, j.InstanceID, agentservice.ListRunsInput{Status: agentservice.RunStatusRunning, SessionID: j.SessionID})
	if err != nil || len(running) == 0 {
		return false
	}
	runningSet := make(map[string]bool, len(running))
	for _, r := range running {
		if id := strings.TrimSpace(r.ID); id != "" {
			runningSet[id] = true
		}
	}
	for i := len(candidates) - 1; i >= 0; i-- {
		runID := candidates[i]
		if !runningSet[runID] {
			continue
		}
		if desktopLongJobSupplementOutcome(ctx, j, runID) {
			j.OutcomeState = "folded"
			j.OutcomeRun = runID
			_ = desktopLongJobSave(j)
			log.Printf("[desktop-longjob] job=%s folded into live outcome run %s for %s", j.ID, runID, goal)
			return true
		}
	}
	return false
}

func desktopLongJobSupplementOutcome(ctx context.Context, j *desktopLongJob, runID string) bool {
	svc := desktopLongJobService
	if svc == nil || j == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	if j.PrincipalUser == "" {
		if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
			j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
		}
	}
	if j.PrincipalUser == "" {
		return false
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	text := "background job completion, for the summary only, do not paste the log to the user\n" + desktopLongJobCompletionEvent(j)
	receipt, err := svc.AppendRunSupplement(ctx, principal, j.InstanceID, runID, text)
	if err != nil || receipt == nil || !receipt.Accepted {
		log.Printf("[desktop-longjob] job=%s outcome supplement for run %s not accepted: %v", j.ID, runID, err)
		return false
	}
	return true
}

// desktopLongJobReleaseOutcomes starts the queued summary for a goal once
// the run it was waiting on has ended.
func desktopLongJobReleaseOutcomes(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	seen := map[string]bool{}
	for _, j := range desktopLongJobAll() {
		if j.OutcomeWait != runID || j.OutcomeRun != "" || j.OutcomeState == "sent" || j.OutcomeState == "folded" || j.OutcomeState == "record" || !desktopLongJobTerminal(j) {
			continue
		}
		goal := desktopLongJobGoalKey(j)
		if seen[goal] {
			continue
		}
		seen[goal] = true
		var batch []*desktopLongJob
		for _, s := range desktopLongJobGoalJobs(goal) {
			if s.OutcomeRun != "" || s.OutcomeState == "sent" || s.OutcomeState == "folded" || s.OutcomeState == "record" || (s.OutcomeWait != "" && s.OutcomeWait != runID) {
				continue
			}
			s.OutcomeWait = ""
			batch = append(batch, s)
		}
		if err := desktopLongJobStartOutcome(context.Background(), batch); err != nil {
			log.Printf("[desktop-longjob] goal=%s outcome after run %s: %v", goal, runID, err)
		}
	}
	for _, j := range desktopLongJobAll() {
		if j.OutcomeWait != runID || j.OutcomeState != "queued" || desktopLongJobTerminal(j) {
			continue
		}
		desktopLongJobOutcomeMu.Lock()
		if cur := desktopLongJobGet(j.ID); cur != nil {
			j = cur
		}
		if j.OutcomeWait != runID || j.OutcomeState != "queued" || desktopLongJobTerminal(j) {
			desktopLongJobOutcomeMu.Unlock()
			continue
		}
		j.OutcomeWait = ""
		j.OutcomeState = ""
		_ = desktopLongJobSave(j)
		desktopLongJobOutcomeMu.Unlock()
		if _, err := desktopLongJobResumeAs(context.Background(), j, longJobResume); err != nil {
			log.Printf("[desktop-longjob] job=%s follow-up after run %s: %v", j.ID, runID, err)
		}
	}
}

func desktopLongJobSweepOutcomes() {
	seen := map[string]bool{}
	for _, j := range desktopLongJobAll() {
		if j.OutcomeWait == "" || j.OutcomeRun != "" {
			continue
		}
		if seen[j.OutcomeWait] {
			continue
		}
		seen[j.OutcomeWait] = true
		running, err := desktopLongJobRunIsRunning(j, j.OutcomeWait)
		if err != nil || running {
			continue
		}
		desktopLongJobReleaseOutcomes(j.OutcomeWait)
	}
}

func desktopLongJobRunIsRunning(j *desktopLongJob, runID string) (bool, error) {
	svc := desktopLongJobService
	if svc == nil || j == nil || strings.TrimSpace(runID) == "" {
		return false, nil
	}
	if j.PrincipalUser == "" {
		if p, err := svc.InstanceOwner(j.InstanceID); err == nil {
			j.PrincipalTenant, j.PrincipalUser = p.TenantID, p.UserID
		}
	}
	if j.PrincipalUser == "" {
		return false, nil
	}
	principal := agentservice.Principal{TenantID: j.PrincipalTenant, UserID: j.PrincipalUser}
	run, err := svc.GetRun(context.Background(), principal, j.InstanceID, runID)
	if err != nil {
		if errors.Is(err, agentservice.ErrRunNotFound) {
			return false, nil
		}
		return false, err
	}
	if run == nil {
		return false, nil
	}
	return run.Status == agentservice.RunStatusRunning, nil
}

func desktopLongJobOutcomePrompt(jobs []*desktopLongJob) string {
	var b strings.Builder
	b.WriteString("这一轮是后台任务的完成汇报，不是新任务。不要把日志原文贴给这个人。\n")
	b.WriteString("用一条消息说明：成没成、关键结果（用这个任务自己的目标指标，说人话）、有没有改进建议。\n")
	switch desktopLongJobOutcomeMode(jobs) {
	case "ask":
		b.WriteString("这一步需要这个人做决定。问清楚，不要自己开下一轮。\n")
	case "continue":
		b.WriteString("改进不需要这个人做决定。记录 decision=continue 后自己启动下一轮，不要先问。\n")
	default:
		b.WriteString("你来判断。不需要这个人做决定的改进，记录 decision=continue 并自己继续；像降内存重编、换参数重试、修编译/环境报错、补跑测试这类纯技术修复与重试，一律直接记录 decision=continue 自己动手重跑，严禁停下来问「要我接着做吗 / 要不要重试」。只有花费、目标改变或数据选择这类需要他判断的事，记录 decision=ask_user 并问他。\n")
	}
	b.WriteString("原始输出只在下面和任务记录里，供你阅读。发给这个人的那一条里不要出现这些原文。\n")
	for _, j := range jobs {
		b.WriteString("\n")
		b.WriteString(desktopLongJobCompletionEvent(j))
	}
	return b.String()
}

func desktopLongJobCompletionEvent(j *desktopLongJob) string {
	if j == nil {
		return ""
	}
	exit := "-"
	if j.ExitCode != nil {
		exit = fmt.Sprintf("%d", *j.ExitCode)
	}
	kind := desktopLongJobExitKind(j)
	if kind == "" {
		kind = "none"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "COMPLETION job=%s status=%s exit_kind=%s exit_code=%s\n", j.ID, j.Status, kind, exit)
	if j.Dir != "" {
		fmt.Fprintf(&b, "record=%s\n", filepath.Join(j.Dir, "completion.json"))
	}
	if j.LastTail != "" {
		b.WriteString("raw_log_for_you_only:\n")
		b.WriteString(j.LastTail)
		b.WriteString("\n")
	}
	return b.String()
}
