package agentservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const metaRestartCheckpoint = "restart_checkpoint"
const metaRestartTrajectory = "restart_trajectory"

// metaRestartTrajectoryFresh marks a stored trajectory that THIS process
// produced at the moment the run was interrupted. It is the difference
// between "the conversation this run was having" and "a conversation an
// earlier attempt left behind", and it is what lets a restart continue a
// task that was already continued once.
const metaRestartTrajectoryFresh = "restart_trajectory_fresh"

// restartResumeAttemptCeiling bounds how often ONE run may be continued
// across restarts. Every continuation has to carry a fresh trajectory or an
// admitted execution, so a run that keeps making progress is not stopped by
// this bound; a run that is restarted over and over is, because every
// attempt costs a model turn and the task is not getting anywhere.
const restartResumeAttemptCeiling = 32

// restartTrajectory is the conversation the loop had committed at the last
// step boundary, plus the task workspace. It is the checkpoint a restart
// continues from. Tool calls stay structured so the next turn does not
// flatten them into prose and run them again.
type restartTrajectory struct {
	Entries []agent.ConversationEntry `json:"entries"`
	Working *agent.WorkingState       `json:"working,omitempty"`
}

const restartTrajectoriesMaxEntries = 256

var restartTrajectories sync.Map // run id -> restartTrajectory

// stashRestartTrajectory keeps the loop's committed history until the run
// is stored as interrupted. An empty history is not a checkpoint.
func stashRestartTrajectory(runID string, entries []agent.ConversationEntry, working *agent.WorkingState) {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(entries) == 0 {
		return
	}
	copied := append([]agent.ConversationEntry(nil), entries...)
	restartTrajectories.Store(runID, restartTrajectory{Entries: copied, Working: agent.CloneWorkingState(working)})
	live := 0
	restartTrajectories.Range(func(_, _ any) bool {
		live++
		return true
	})
	for live > restartTrajectoriesMaxEntries {
		removed := false
		restartTrajectories.Range(func(key, _ any) bool {
			if key == runID {
				return true
			}
			restartTrajectories.Delete(key)
			removed = true
			live--
			return false
		})
		if !removed {
			return
		}
	}
}

// ClearRestartTrajectory drops a stashed restart trajectory when a run no
// longer needs one.
func ClearRestartTrajectory(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	restartTrajectories.Delete(runID)
}

func loadRestartTrajectory(raw string) (restartTrajectory, bool) {
	var traj restartTrajectory
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &traj) != nil || len(traj.Entries) == 0 {
		return restartTrajectory{}, false
	}
	return traj, true
}

// restartNoticeContinue is the sentence a person sees when a task goes on
// after the service process comes back.
const restartNoticeContinue = "服务刚重启，这项任务接着做。"

// clipTaskRequest keeps a resumed turn's original ask short enough for
// message metadata. A long article often puts "发到知乎、CSDN和小红书" at
// the end; cutting only the head would drop the sites.
func clipTaskRequest(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || text == restartNoticeContinue {
		return ""
	}
	r := []rune(text)
	const limit = 2000
	if len(r) <= limit {
		return text
	}
	const tail = 700
	head := limit - tail - 1
	return string(r[:head]) + "\n" + string(r[len(r)-tail:])
}

// restartPersonAsk is the message the person sent, so a resumed turn still
// knows they asked for a screenshot or a file. The restart notice is not
// that message. The stored user message wins; the checkpoint's user rows
// cover a run whose message row was not kept.
func restartPersonAsk(s *Service, run Run) string {
	if s != nil && s.store != nil {
		if id := strings.TrimSpace(run.UserMessageID); id != "" && strings.TrimSpace(run.SessionID) != "" {
			if msgs, err := s.store.ListMessages(run.SessionID); err == nil {
				for _, m := range msgs {
					if m.ID == id {
						if text := strings.TrimSpace(m.Content); text != "" {
							return text
						}
					}
				}
			}
		}
	}
	raw := ""
	if run.Metadata != nil {
		raw = run.Metadata[metaRestartTrajectory]
	}
	traj, ok := loadRestartTrajectory(raw)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, entry := range traj.Entries {
		if entry.HostContinuation || entry.Role != "user" {
			continue
		}
		text, _ := entry.Content.(string)
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		if b.Len() > 4000 {
			break
		}
	}
	return b.String()
}

// restartNoticeStopped is the sentence when that task cannot be continued.
const restartNoticeStopped = "这项任务被服务重启打断了，没法接着做。"

// restartNoticeKeptGoing is the sentence when THIS run cannot continue but
// the duty is still open: the task was not lost, and the person can ask for
// the continuation. Saying "没法接着做" there is what made a task that was
// still alive read as dead.
const restartNoticeKeptGoing = "服务刚重启，这项任务没丢。要我接着做的话说一声。"

// restartNoticeAlreadyComplete is the sentence when the duty was already done
// before the restart.
const restartNoticeAlreadyComplete = "服务刚重启。核对到这项任务在重启前已经完成。"

// runRestartStoppedError marks a run that a restart ended on purpose. The
// commitment's own waiting notice is not repeated for such a run: the run
// speaks for itself, with the resume line or the stop line.
const runRestartStoppedError = "interrupted by restart"

// RunHaltedError ends a run with a sentence the person can see. It is not a
// cancel and not a model retry.
type RunHaltedError struct {
	Sentence string
	// Code is a stable log token. The person sees Sentence, not Code.
	Code string
}

func (e *RunHaltedError) Error() string {
	if e == nil {
		return "run halted"
	}
	if e.Code != "" && e.Sentence != "" {
		return e.Code + ": " + e.Sentence
	}
	if e.Sentence != "" {
		return e.Sentence
	}
	return e.Code
}

// RestartYielding is set while the process is draining so a loop stops at
// the next step boundary.
var restartYielding atomic.Bool

func RestartYielding() bool { return restartYielding.Load() }

// RunHaltReason is the host's terminal cause for a run, if it must stop
// before another model call. Nil means none.
var RunHaltReason func(runID string) error

var runInFlightTool sync.Map // run id -> RestartInFlight

// RunEnded drops process-local run state. The host sets it to clear its own
// maps. Nil is a no-op.
var RunEnded func(runID string)

// ClearRunTool drops the in-memory in-flight call for a run that has ended.
func ClearRunTool(runID string) {
	runInFlightTool.Delete(strings.TrimSpace(runID))
}

// RestartInFlight is one side-effecting call that had been dispatched and
// had not returned. The id is the model tool_call_id, so resume rewrites
// that call's result and leaves every other call alone.
type RestartInFlight struct {
	RunID string `json:"run_id,omitempty"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Args  string `json:"args"`
}

// restartOutcomeUnknown replaces the stored result of a call that was in
// flight when the process stopped. It is not a successful result and not an
// instruction to run the call again.
const restartOutcomeUnknown = "outcome unknown: interrupted by restart, verify before repeating"

type restartCheckpoint struct {
	SessionID  string `json:"session_id"`
	InstanceID string `json:"instance_id"`
	Resumed    bool   `json:"resumed,omitempty"`
	Attempts   int    `json:"attempts,omitempty"`
	// Running says the run was really executing when the process stopped.
	// A claim that was stored but never admitted leaves it false, so a
	// start that never ran is not started a second time.
	Running  bool             `json:"running,omitempty"`
	InFlight *RestartInFlight `json:"in_flight,omitempty"`
}

// ResumeProbe is one read of the world at the start of a resumed turn.
// The host sets it. A desktop call reads the page; a bash call reads the
// exit file and the process. Nil leaves the unknown result without a probe.
var ResumeProbe func(ctx context.Context, tenantID, userID, instanceID, sessionID, runID string, call RestartInFlight) string

func (s *Service) drainingNow() bool {
	return s != nil && s.draining.Load()
}

// refuseNewRun rejects a run admitted after shutdown has started.
func (s *Service) refuseNewRun() error {
	if s.drainingNow() {
		return ErrServiceDraining
	}
	return nil
}

// Drain stops new runs, lets in-flight runs reach a step boundary until ctx
// ends, then stores whatever is still running as interrupted.
func (s *Service) Drain(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.draining.Store(true)
	restartYielding.Store(true)
	defer restartYielding.Store(false)
	s.runMu.Lock()
	if s.drainCond == nil {
		s.drainCond = sync.NewCond(&s.runMu)
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.runMu.Lock()
			s.drainCond.Broadcast()
			s.runMu.Unlock()
		case <-stopped:
		}
	}()
	for len(s.runningRuns) > 0 && ctx.Err() == nil {
		s.drainCond.Wait()
	}
	cancels := make([]context.CancelFunc, 0, len(s.runningRuns))
	for _, cancel := range s.runningRuns {
		cancels = append(cancels, cancel)
	}
	s.runMu.Unlock()
	close(stopped)
	for _, cancel := range cancels {
		cancel()
	}
	s.activeRequests.Wait()
	s.markStillRunningInterrupted()
}

func (s *Service) mergedCheckpoint(run Run) restartCheckpoint {
	var cp restartCheckpoint
	if run.Metadata != nil {
		_ = json.Unmarshal([]byte(run.Metadata[metaRestartCheckpoint]), &cp)
	}
	if s != nil && s.store != nil && strings.TrimSpace(run.ID) != "" {
		if stored, err := s.store.GetRun(run.TenantID, run.UserID, run.InstanceID, run.ID); err == nil && stored.Metadata != nil {
			var disk restartCheckpoint
			_ = json.Unmarshal([]byte(stored.Metadata[metaRestartCheckpoint]), &disk)
			if disk.Resumed {
				cp.Resumed = true
			}
			if disk.Attempts > cp.Attempts {
				cp.Attempts = disk.Attempts
			}
			if disk.Running {
				cp.Running = true
			}
			if cp.InFlight == nil {
				cp.InFlight = disk.InFlight
			}
			cp.SessionID = firstNonEmpty(cp.SessionID, disk.SessionID)
			cp.InstanceID = firstNonEmpty(cp.InstanceID, disk.InstanceID)
		}
	}
	cp.SessionID = firstNonEmpty(cp.SessionID, run.SessionID)
	cp.InstanceID = firstNonEmpty(cp.InstanceID, run.InstanceID)
	return cp
}

func (s *Service) finishInterrupted(run *Run) {
	if run == nil {
		return
	}
	// The run was executing when the process stopped. That fact decides
	// whether the next start may continue it again: a claim that was
	// stored but never admitted leaves it false.
	executing := run.Status == RunStatusRunning
	completed := s.now()
	run.Status = RunStatusInterrupted
	run.Error = runInterruptedError
	run.CompletedAt = &completed
	if !run.StartedAt.IsZero() {
		run.DurationMs = completed.Sub(run.StartedAt).Milliseconds()
	}
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	cp := s.mergedCheckpoint(*run)
	cp.Running = executing
	raw, _ := json.Marshal(cp)
	run.Metadata[metaRestartCheckpoint] = string(raw)
	// The trajectory this process holds IS the run's own conversation up
	// to the interrupt, so it replaces whatever an earlier attempt stored:
	// that one is behind the world now. A process that holds none (a
	// SIGKILL, an OOM, or a run it never executed) drops the stored
	// trajectory instead, so no stale conversation is ever replayed.
	//
	// The fresh marker is what makes the difference visible to the next
	// start: a trajectory this process produced may be continued again,
	// even when the run was already continued once.
	delete(run.Metadata, metaRestartTrajectoryFresh)
	if v, ok := restartTrajectories.LoadAndDelete(run.ID); ok {
		if traj, ok := v.(restartTrajectory); ok && len(traj.Entries) > 0 {
			if body, err := json.Marshal(traj); err == nil {
				run.Metadata[metaRestartTrajectory] = string(body)
				run.Metadata[metaRestartTrajectoryFresh] = "1"
			} else {
				delete(run.Metadata, metaRestartTrajectory)
			}
		} else {
			delete(run.Metadata, metaRestartTrajectory)
		}
	} else {
		delete(run.Metadata, metaRestartTrajectory)
	}
	ClearRunTool(run.ID)
	ev := runTerminalEventFor(*run, "run.interrupted", map[string]any{"error": run.Error})
	committed, err := s.saveRunTerminalWithEvents(*run, []RunEvent{ev})
	if err != nil {
		_ = s.store.SaveRun(*run)
		committed = false
	}
	if !committed {
		s.emitRunEvent(*run, ev.Type, ev.Payload)
	}
}

func (s *Service) markStillRunningInterrupted() {
	if s == nil || s.store == nil {
		return
	}
	store, err := snapshotStore(s.store)
	if err != nil {
		return
	}
	tenants, err := store.ListTenants()
	if err != nil {
		return
	}
	for _, t := range tenants {
		users, _ := store.ListUsers(t.ID)
		for _, u := range users {
			instances, _ := store.ListInstances(t.ID, u.ID)
			for _, inst := range instances {
				runs, _ := store.ListRuns(t.ID, u.ID, inst.ID)
				for _, run := range runs {
					if run.Status != RunStatusRunning {
						continue
					}
					if _, live := s.peekRunCancel(run.ID); live {
						continue
					}
					s.finishInterrupted(&run)
				}
			}
		}
	}
}

// ResumeInterruptedRuns continues each interrupted desktop run once. A run
// that cannot continue is ended with restartNoticeStopped.
func (s *Service) ResumeInterruptedRuns(ctx context.Context) int {
	if s == nil || s.store == nil || ctx == nil {
		return 0
	}
	store, err := snapshotStore(s.store)
	if err != nil {
		log.Printf("[agentservice] resume interrupted: snapshot: %v", err)
		return 0
	}
	tenants, err := store.ListTenants()
	if err != nil {
		log.Printf("[agentservice] resume interrupted: list tenants: %v", err)
		return 0
	}
	n := 0
	for _, t := range tenants {
		users, err := store.ListUsers(t.ID)
		if err != nil {
			continue
		}
		for _, u := range users {
			instances, err := store.ListInstances(t.ID, u.ID)
			if err != nil {
				continue
			}
			byID := map[string]Instance{}
			for _, inst := range instances {
				byID[inst.ID] = inst
			}
			for _, inst := range instances {
				runs, err := store.ListRuns(t.ID, u.ID, inst.ID)
				if err != nil {
					continue
				}
				for _, run := range runs {
					if run.Status != RunStatusInterrupted {
						continue
					}
					if s.resumeOne(ctx, Principal{TenantID: t.ID, UserID: u.ID}, byID[run.InstanceID], run) {
						n++
					}
				}
			}
		}
	}
	return n
}

func (s *Service) resumeOne(ctx context.Context, p Principal, inst Instance, run Run) bool {
	return s.resumeOneWithOptions(ctx, p, inst, run, false)
}

// resumeOneWithOptions continues an interrupted run. Startup recovery passes
// includeUserPaused=false: an explicit user pause is durable intent, so a
// process restart must not silently turn it into execution. The user resume
// command passes true after atomically claiming that pause transition.
func (s *Service) resumeOneWithOptions(ctx context.Context, p Principal, inst Instance, run Run, includeUserPaused bool) bool {
	if db, ok := s.store.(*SQLiteStore); ok && db != nil {
		if c, err := db.CommitmentForRun(ctx, run.ID); err == nil && c.Status == CommitmentStatusWaiting {
			switch c.WaitReason {
			case CommitmentWaitUserPause:
				if !includeUserPaused {
					_ = db.AppendCommitmentEvent(ctx, c.ID, "recovery_deferred", "maclawsrv", `{"run_id":`+quoteJSON(run.ID)+`,"reason":"user_pause"}`)
					return false
				}
			case CommitmentWaitManualReview:
				// A human review is the deliberate answer to an uncertain
				// outcome. Continuing the duty silently would answer for the
				// reviewer, so every path waits for the review: the restart
				// does not get to decide what the reviewer decides.
				if !includeUserPaused {
					log.Printf("[agentservice] resume run %s: deferred, the commitment is under manual review", run.ID)
					_ = db.AppendCommitmentEvent(ctx, c.ID, "recovery_deferred", "maclawsrv", `{"run_id":`+quoteJSON(run.ID)+`,"reason":"manual_review"}`)
					return false
				}
			}
		}
	}
	// The pause check must happen before claiming: startup recovery never holds
	// a claim for a run it merely defers. Once the user has atomically cleared
	// that durable pause, either path may claim the one continuation admission.
	if _, loaded := s.restartResumeClaims.LoadOrStore(run.ID, struct{}{}); loaded {
		return false
	}
	defer s.restartResumeClaims.Delete(run.ID)
	// A step whose prepared journal row survived the process may already have
	// performed its side effect. Resuming from the next step would either
	// repeat it or silently skip the verification that decides what happened,
	// so this run is escalated for manual review instead of replayed blindly.
	if db, ok := s.store.(*SQLiteStore); ok && db != nil {
		if summary, err := db.DesktopStepRecoverySummary(run.ID); err == nil && len(summary.UnknownEffects) > 0 {
			if s.commitmentStillAlive(run) {
				// The commitment supervisor will automatically run a
				// verification turn to check the side effect and continue.
				// Stay silent in user chat until an actual decision or final
				// outcome is needed.
				s.endInterruptedWithNotice(p, run, "", false)
			} else {
				s.endInterrupted(p, run, "服务重启后发现上一个操作的结果不确定。为避免重复执行，我先停在这里；请确认后让我继续。")
			}
			if lease, leaseErr := db.LatestLeaseForRun(context.Background(), run.ID); leaseErr == nil {
				_ = db.AppendCommitmentEvent(context.Background(), lease.CommitmentID, "unknown_side_effect_blocked", "maclawsrv", `{"run_id":`+quoteJSON(run.ID)+`,"unknown_count":`+fmt.Sprintf("%d", len(summary.UnknownEffects))+`}`)
			}
			return false
		}
	}
	// The checkpoint is read through the merged view: a concurrent
	// interrupt may have stored a higher attempt count on the row than
	// the copy this call carries.
	cp := s.mergedCheckpoint(run)
	// The one-shot claim says: do not start this run a second time. It
	// exists for the process that died after storing the claim but before
	// the continuation was running again — starting it twice would run the
	// same task twice.
	//
	// Two facts lift the claim, and both are about what actually ran:
	//
	//   - a FRESH trajectory: the process that stored the claim also
	//     produced the conversation the run was having when it was
	//     interrupted, so the restart continues that conversation instead
	//     of starting the task over.
	//   - an ADMITTED run: the run was really executing when the process
	//     stopped, so the conversation may be gone (a SIGKILL took it) but
	//     the durable facts still carry the task.
	//
	// The claim is not ignored, it is spent: the fresh marker is cleared
	// when the continuation is admitted, so a later hard kill cannot leave
	// a "continue from here" claim behind.
	fresh := strings.TrimSpace(run.Metadata[metaRestartTrajectoryFresh]) != ""
	if (cp.Resumed || cp.Attempts >= 1) && !fresh && !cp.Running {
		// The flag was stored and the process died before the run was
		// executing again. Continuing now would be a second start.
		if run.Status == RunStatusInterrupted {
			s.endInterrupted(p, run, restartNoticeStopped)
		}
		return false
	}
	if cp.Attempts >= restartResumeAttemptCeiling {
		// Too many restarts already carried this run. The duty goes back
		// to its own edge instead of being continued again here.
		log.Printf("[agentservice] resume run %s: refused, %d continuations already happened", run.ID, cp.Attempts)
		if run.Status == RunStatusInterrupted {
			s.endInterrupted(p, run, restartNoticeStopped)
		}
		return false
	}
	cp.Resumed = true
	cp.Attempts++
	// The continuation is not running yet: until it is, a start that
	// never ran must not be started again.
	cp.Running = false
	cp.SessionID = firstNonEmpty(cp.SessionID, run.SessionID)
	cp.InstanceID = firstNonEmpty(cp.InstanceID, run.InstanceID)
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	traj, trajOK := loadRestartTrajectory(run.Metadata[metaRestartTrajectory])
	durable := restartDurableDecision{}
	if trajOK {
		calls := s.listInFlight(run.ID)
		if cp.InFlight != nil && strings.TrimSpace(cp.InFlight.ID) != "" {
			seen := false
			for _, call := range calls {
				if call.ID == cp.InFlight.ID {
					seen = true
					break
				}
			}
			if !seen {
				calls = append(calls, *cp.InFlight)
			}
		}
		for _, call := range calls {
			if strings.TrimSpace(call.ID) == "" {
				continue
			}
			probe := ""
			if ResumeProbe != nil {
				probe = ResumeProbe(ctx, p.TenantID, p.UserID, cp.InstanceID, cp.SessionID, run.ID, call)
			}
			traj.Entries = rewriteInterruptedResult(traj.Entries, call, probe)
		}
		if body, err := json.Marshal(traj); err == nil {
			run.Metadata[metaRestartTrajectory] = string(body)
		}
	} else {
		// The trajectory lived in this process's memory. A SIGKILL or an OOM
		// took it with the process, and the run row keeps no copy of it. What
		// survived is durable: the commitment's specification, its recovery
		// checkpoint and the person's own request. A continuation built from
		// those is not the interrupted conversation, but it is a
		// continuation, and it is the difference between "接着做" and
		// "没法接着做".
		durable = s.restartDurableMaterialFor(ctx, run)
	}
	raw, _ := json.Marshal(cp)
	run.Metadata[metaRestartCheckpoint] = string(raw)
	// The fresh marker is spent here: from this moment on this process
	// owns the trajectory. A hard kill would leave a stored trajectory that
	// is behind the world, and the next start must not treat it as current.
	delete(run.Metadata, metaRestartTrajectoryFresh)
	// Stored before the run is admitted again, so a crash cannot start it twice.
	_ = s.store.SaveRun(run)
	instLive, err := s.store.GetInstance(p.TenantID, p.UserID, cp.InstanceID)
	desktop := err == nil && strings.TrimSpace(instLive.Metadata["hub_bot"]) == "1"
	if err != nil || !desktop || strings.TrimSpace(cp.SessionID) == "" || (!trajOK && !durable.Allowed) {
		s.endInterrupted(p, run, restartNoticeStopped)
		return false
	}
	_ = inst
	notice := run
	notice.InstanceID = cp.InstanceID
	notice.SessionID = cp.SessionID
	alreadyNoticed := s.sessionEndsWithRestartNotice(cp.SessionID, restartNoticeContinue)
	if !s.isScheduledRestartRun(run) && !alreadyNoticed {
		s.writeRestartNotice(p, notice, cp.Attempts, restartNoticeContinue)
	}
	meta := map[string]string{"restart_resume": "1", "restart_from": run.ID}
	// A timer firing is its own recovery task. Dropping bot_origin here made
	// the continuation look like the long-lived chat, so the 90-minute span
	// of the first weather PDF refused the resumed one.
	for _, key := range []string{"bot_id", "bot_phase", "bot_origin", "bot_desktop", "computer_helper", "bot_task", "schedule_task", "commitment_id", "source_run_id", "control_input", "user_supplemented"} {
		if v := strings.TrimSpace(run.Metadata[key]); v != "" {
			meta[key] = v
		}
	}
	if strings.TrimSpace(instLive.Metadata["hub_bot_desktop"]) == "none" {
		meta["bot_desktop"] = "none"
		delete(meta, "computer_helper")
	}
	if text := clipTaskRequest(restartPersonAsk(s, run)); text != "" {
		meta["task_request"] = text
	}
	if db, ok := s.store.(*SQLiteStore); ok && db != nil {
		if lease, err := db.LatestLeaseForRun(ctx, run.ID); err == nil {
			meta["commitment_id"] = lease.CommitmentID
			if commitment, err := db.GetCommitment(ctx, lease.CommitmentID); err == nil {
				if spec := clipTaskRequest(commitment.CurrentSpec); spec != "" {
					meta["commitment_current_spec"] = spec
				}
			}
			if cp, err := db.LatestCommitmentCheckpoint(ctx, lease.CommitmentID); err == nil {
				if brief := commitmentRestartBrief(cp); brief != "" {
					meta["commitment_checkpoint_brief"] = brief
				}
			}
		}
	}
	if !trajOK {
		// The continuation has no conversation to continue from, so the brief
		// has to say what the process lost and which calls must be checked
		// before anything is repeated.
		meta["restart_recovery_without_trajectory"] = "1"
		if brief := durable.Material.brief(); brief != "" {
			meta["commitment_checkpoint_brief"] = brief
		}
		if strings.TrimSpace(meta["commitment_current_spec"]) == "" && strings.TrimSpace(durable.Material.Spec) != "" {
			meta["commitment_current_spec"] = durable.Material.Spec
		}
	}
	continuing := run
	in := PostMessageInput{
		Content:   restartNoticeContinue,
		Metadata:  meta,
		resumeRun: &continuing,
	}
	if s.ResumeExecutionHooks != nil {
		in.PrepareExecution, in.FinishExecution = s.ResumeExecutionHooks(p, instLive, restartPersonAsk(s, run))
	}
	var release func()
	if s.ResumeHold != nil {
		release = s.ResumeHold(run)
	}
	if release != nil {
		prev := in.FinishExecution
		in.FinishExecution = func(ctx context.Context, finished *Run, msg *Message, err error) {
			if prev != nil {
				prev(ctx, finished, msg, err)
			}
			release()
		}
	}
	_, err = s.PostMessageAsync(ctx, p, cp.InstanceID, cp.SessionID, in)
	if err != nil {
		if release != nil {
			release()
		}
		log.Printf("[agentservice] resume run %s: %v", run.ID, err)
		s.endInterrupted(p, run, restartNoticeStopped)
		return false
	}
	// The continuation is admitted now, so the CHAT may hear that the task
	// carries on. Before this point the line is only a session receipt: a
	// promise the person must not read as a fact, because an admission
	// that fails leaves the stop line as the only true sentence.
	if !s.isScheduledRestartRun(run) && !alreadyNoticed {
		s.offerRestartNotice(notice, cp.Attempts, restartNoticeContinue)
	}
	return true
}

// adoptRestartTrajectory replaces the flattened session tail with the
// committed conversation. Messages before the interrupted turn stay.
// The continuation sentence is the current user message and is not part
// of this history.
func (c *coreAgentCallbacks) adoptRestartTrajectory(req ExecuteRequest) {
	if c == nil || req.Message.Metadata == nil || c.executor == nil {
		return
	}
	from := strings.TrimSpace(req.Message.Metadata["restart_from"])
	if from == "" {
		return
	}
	svc := c.executor.getService()
	if svc == nil || svc.store == nil {
		return
	}
	run, err := svc.store.GetRun(req.Principal.TenantID, req.Principal.UserID, req.Instance.ID, from)
	if err != nil || run.Metadata == nil {
		return
	}
	traj, ok := loadRestartTrajectory(run.Metadata[metaRestartTrajectory])
	if !ok {
		return
	}
	prior := []agent.ConversationEntry{}
	if id := strings.TrimSpace(run.UserMessageID); id != "" {
		if msgs, err := svc.store.ListMessages(req.Session.ID); err == nil {
			var kept []Message
			for _, m := range msgs {
				if m.ID == id || m.ID == req.Message.ID {
					break
				}
				kept = append(kept, m)
			}
			prior = convertHistoryToEntries(kept, "")
		}
	}
	c.history = append(prior, traj.Entries...)
	c.restartWorking = traj.Working
}

func (c *coreAgentCallbacks) LoadWorkingState() *agent.WorkingState {
	if c == nil {
		return nil
	}
	return c.restartWorking
}

func (c *coreAgentCallbacks) SaveWorkingState(state *agent.WorkingState) {
	if c == nil {
		return
	}
	c.restartWorking = state
}

// rewriteInterruptedResult replaces the result of the in-flight call.
// A different call, including another click, is left as it was stored.
func rewriteInterruptedResult(entries []agent.ConversationEntry, call RestartInFlight, probe string) []agent.ConversationEntry {
	id := strings.TrimSpace(call.ID)
	if id == "" {
		return entries
	}
	body := restartOutcomeUnknown
	if text := strings.TrimSpace(probe); text != "" {
		body += "\n" + text
	}
	out := append([]agent.ConversationEntry(nil), entries...)
	found := false
	for i := range out {
		if out[i].Role != "tool" || strings.TrimSpace(out[i].ToolCallID) != id {
			continue
		}
		out[i].Content = body
		out[i].ToolOutcome = "uncertain"
		found = true
	}
	if !found {
		out = append(out, agent.ConversationEntry{
			Role: "tool", ToolCallID: id, ToolName: call.Name, Content: body, ToolOutcome: "uncertain",
		})
	}
	return out
}

func inflightKey(runID, callID string) string {
	return strings.TrimSpace(runID) + "\x00" + strings.TrimSpace(callID)
}

func (s *Service) inflightPath() string {
	if s == nil || strings.TrimSpace(s.dataRoot) == "" {
		return ""
	}
	return filepath.Join(s.dataRoot, "restart-inflight.json")
}

func (s *Service) loadInFlight() {
	if s == nil || s.inflightLoaded {
		return
	}
	s.inflightLoaded = true
	if s.inflight == nil {
		s.inflight = map[string]RestartInFlight{}
	}
	path := s.inflightPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var rows []RestartInFlight
	if json.Unmarshal(raw, &rows) != nil {
		return
	}
	for _, row := range rows {
		if strings.TrimSpace(row.RunID) == "" || strings.TrimSpace(row.ID) == "" {
			continue
		}
		s.inflight[inflightKey(row.RunID, row.ID)] = row
	}
}

func (s *Service) flushInFlight() error {
	path := s.inflightPath()
	if path == "" {
		return nil
	}
	rows := make([]RestartInFlight, 0, len(s.inflight))
	for _, row := range s.inflight {
		rows = append(rows, row)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// RecordInFlight stores one dispatched call in its own row. It does not
// rewrite the run row. Several calls in one step each have a row.
func (s *Service) RecordInFlight(p Principal, instanceID, runID string, call RestartInFlight) error {
	if s == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(call.ID) == "" {
		return nil
	}
	_ = p
	_ = instanceID
	call.RunID = runID
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	s.loadInFlight()
	s.inflight[inflightKey(runID, call.ID)] = call
	return s.flushInFlight()
}

// ClearInFlight drops one call that has returned, including during drain.
func (s *Service) ClearInFlight(p Principal, instanceID, runID, toolCallID string) error {
	if s == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(toolCallID) == "" {
		return nil
	}
	_ = p
	_ = instanceID
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	s.loadInFlight()
	delete(s.inflight, inflightKey(runID, toolCallID))
	return s.flushInFlight()
}

func (s *Service) listInFlight(runID string) []RestartInFlight {
	if s == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	s.loadInFlight()
	var out []RestartInFlight
	prefix := strings.TrimSpace(runID) + "\x00"
	for key, row := range s.inflight {
		if strings.HasPrefix(key, prefix) {
			out = append(out, row)
		}
	}
	return out
}

func commitmentRestartBrief(cp CommitmentCheckpoint) string {
	body := commitmentRestartBriefBody(cp)
	if body == "" {
		return ""
	}
	return "[任务恢复检查点]\n" + body + "先核实当前真实状态，再继续；不要从头重做。"
}

// commitmentRestartBriefBody is the recovery checkpoint's body without its
// header and without its closing rule. A continuation that has no trajectory
// to continue from adds its own facts around it.
func commitmentRestartBriefBody(cp CommitmentCheckpoint) string {
	if strings.TrimSpace(cp.CommitmentID) == "" {
		return ""
	}
	list := func(raw string) string {
		var items []string
		if json.Unmarshal([]byte(raw), &items) != nil || len(items) == 0 {
			return "无"
		}
		if len(items) > 8 {
			items = items[len(items)-8:]
		}
		return strings.Join(items, "；")
	}
	var b strings.Builder
	if strings.TrimSpace(cp.GoalSummary) != "" {
		b.WriteString("目标：" + strings.TrimSpace(cp.GoalSummary) + "\n")
	}
	if strings.TrimSpace(cp.WhereWeAre) != "" {
		b.WriteString("当前位置：" + strings.TrimSpace(cp.WhereWeAre) + "\n")
	}
	if strings.TrimSpace(cp.NextSafeAction) != "" {
		b.WriteString("安全下一步：" + strings.TrimSpace(cp.NextSafeAction) + "\n")
	}
	b.WriteString("已完成且不得盲目重复的副作用：" + list(cp.MustNotRepeat) + "\n")
	if artifacts := commitmentDeliveredArtifactsBrief(cp.ExternalRefs); artifacts != "" {
		b.WriteString("已生成并交付过的文件：" + artifacts + "\n")
		b.WriteString("这些文件只有在回复真正发出时才会到达聊天：先看聊天里有没有附件，没有就重新 deliver 一次同一个文件，不要从头重做整条管线。\n")
		b.WriteString("括号里是文件在桌面上的路径：文件还在就直接 deliver 那个路径，不要重新生成同名文件。重新生成会得到另一份内容不同、人却认不出的同名文件。这个路径只用来再次 deliver，不要把它当作给人打开的路径写进回复。\n")
	}
	b.WriteString("结果不确定、必须先核实的副作用：" + list(cp.UnknownEffects) + "\n")
	if refs := commitmentCheckpointExternalRefsBrief(cp.ExternalRefs); refs != "" {
		b.WriteString("外部环境事实：" + refs + "\n")
	}
	if recovery := commitmentEnvironmentRecoveryBrief(cp.ExternalRefs); recovery != "" {
		b.WriteString("环境恢复判断：" + recovery + "\n")
	}
	return b.String()
}

// commitmentDeliveredArtifactsBrief names the files an earlier attempt
// delivered. A delivery is not a machine side effect: the bytes reach the
// person only when the reply is published, so a continuation has to check the
// chat and deliver the same file again when the chat carries no attachment.
func commitmentDeliveredArtifactsBrief(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var refs map[string]string
	if json.Unmarshal([]byte(raw), &refs) != nil {
		return ""
	}
	return strings.TrimSpace(refs["delivered_artifacts"])
}

func commitmentCheckpointExternalRefsBrief(raw string) string {
	var refs map[string]string
	if json.Unmarshal([]byte(raw), &refs) != nil || len(refs) == 0 {
		return ""
	}
	keys := []string{"browser_site", "browser_login_page", "longjob_id", "longjob_status", "longjob_keep_running", "longjob_next_check"}
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := strings.TrimSpace(refs[key])
		if value == "" {
			continue
		}
		if len(value) > 120 {
			value = value[:120]
		}
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, "；")
}

// commitmentEnvironmentRecoveryBrief turns the closed external facts into the
// three recovery classes the model must not conflate: recoverable state,
// rebuild-needed state, and user-login-needed state. The facts are hints for
// reconciliation, never proof that a side effect did or did not happen.
func commitmentEnvironmentRecoveryBrief(raw string) string {
	var refs map[string]string
	if json.Unmarshal([]byte(raw), &refs) != nil || len(refs) == 0 {
		return "可能需要重建（rebuild_needed）：没有可用的外部环境事实；先核实产物、页面和副作用，再恢复执行环境"
	}
	parts := []string{}
	if strings.EqualFold(strings.TrimSpace(refs["browser_login_page"]), "true") {
		parts = append(parts, "需要用户登录（user_login_needed）：当前事实指向登录页；不要假设登录态或表单内容仍然存在，先请用户完成登录/验证码或核实页面")
	}
	if jobID := strings.TrimSpace(refs["longjob_id"]); jobID != "" {
		status := strings.ToLower(strings.TrimSpace(refs["longjob_status"]))
		switch status {
		case "running", "pending", "queued", "started", "alive":
			parts = append(parts, "外部长任务可接管核对（recoverable）：先读取该 longjob 的实时状态和日志，不要重新启动同一命令")
		case "succeeded", "done", "exited", "failed", "stopped":
			parts = append(parts, "外部长任务已有终态（recoverable）：先读取退出码/日志和产物，再决定下一步")
		default:
			parts = append(parts, "外部长任务状态不确定（rebuild_needed）：先按 longjob id 对账进程、退出文件和日志，不要重启命令")
		}
	}
	if site := strings.TrimSpace(refs["browser_site"]); site != "" && !strings.EqualFold(strings.TrimSpace(refs["browser_login_page"]), "true") {
		parts = append(parts, "浏览器状态可能可恢复（recoverable）：回到原站点后先重新 probe/观察当前页面，不要复用旧元素引用或坐标")
	}
	if len(parts) == 0 {
		parts = append(parts, "环境状态未知（rebuild_needed）：先核实浏览器/桌面是否仍存在，再决定恢复或重建")
	}
	if len(parts) > 3 {
		parts = parts[:3]
	}
	return strings.Join(parts, "；")
}

// writeRestartNotice records the restart line in the session. The session
// record is the durable receipt; the CHAT is the hub's say channel, and that
// is what the person actually reads (offerRestartNotice).
//
// The receipt is written when the restart is ATTEMPTED, not when it works:
// the transcript says what the service tried. The chat only ever says what
// is true.
// sessionEndsWithRestartNotice reports whether the latest non-synthetic message
// in sessionID is already the exact same host restart notice (structured via
// Metadata["restart_notice"] == "1"). Consecutive restarts during a deploy
// window must not stack duplicate "服务刚重启，这项任务接着做。" bubbles in chat.
func (s *Service) sessionEndsWithRestartNotice(sessionID, text string) bool {
	if s == nil || s.store == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	msgs, err := s.store.ListMessages(sessionID)
	if err != nil || len(msgs) == 0 {
		return false
	}
	want := strings.TrimSpace(text)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Metadata != nil && m.Metadata["restart_resume"] == "1" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		if m.Role == MessageRoleAssistant && m.Metadata != nil && m.Metadata["restart_notice"] == "1" && strings.TrimSpace(m.Content) == want {
			return true
		}
		return false
	}
	return false
}

func (s *Service) writeRestartNotice(p Principal, run Run, attempt int, text string) {
	msg := Message{
		ID: NewID("msg"), SessionID: run.SessionID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: run.InstanceID,
		Role: MessageRoleAssistant, OutputType: "text/plain", Content: text,
		Metadata: map[string]string{
			"send_to_user": text, "restart_notice": "1",
			"restart_run_id": run.ID, "restart_attempt": strconv.Itoa(attempt),
		},
		CreatedAt: s.now(),
	}
	_ = s.store.SaveMessage(msg)
}

// offerRestartNotice hands the restart line to the host, which speaks it
// into the chat. A failed delivery is logged and never stops anything: the
// line is a courtesy, the task does not depend on it.
func (s *Service) offerRestartNotice(run Run, attempt int, text string) {
	if s == nil || s.RestartNoticeDeliverer == nil {
		return
	}
	if err := s.RestartNoticeDeliverer(context.Background(), run, attempt, text); err != nil {
		log.Printf("[agentservice] restart notice for run %s was not delivered: %v", run.ID, err)
		s.retryRestartNotice(run, attempt, text)
	}
}

// restartNoticeRetryDelays is how long the service waits before it tries the
// restart line again.
var restartNoticeRetryDelays = []time.Duration{250 * time.Millisecond, 900 * time.Millisecond}

// retryRestartNotice tries the line again in the background. A hub that is
// unreachable for a moment would otherwise swallow the only sentence the
// person gets about an interruption, and silence is exactly what this line
// exists to end. The retry runs in the background so a hub outage cannot
// hold up the continuation, and the key is unchanged, so a late retry lands
// on the bubble the hub already wrote instead of a second one.
func (s *Service) retryRestartNotice(run Run, attempt int, text string) {
	go func() {
		for _, delay := range restartNoticeRetryDelays {
			time.Sleep(delay)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := s.RestartNoticeDeliverer(ctx, run, attempt, text)
			cancel()
			if err == nil {
				return
			}
			log.Printf("[agentservice] restart notice for run %s still not delivered: %v", run.ID, err)
		}
	}()
}

// restartAttemptOf is the number of continuations this run already had.
func restartAttemptOf(run Run) int {
	if run.Metadata == nil {
		return 0
	}
	var cp restartCheckpoint
	_ = json.Unmarshal([]byte(run.Metadata[metaRestartCheckpoint]), &cp)
	return cp.Attempts
}

// restartNoticeMessages returns the restart notices this session carries for
// this run. The SESSION is the durable evidence that a run spoke about its
// own interruption: the run row is mutable (a resume flips it to running),
// so it cannot answer that question on its own.
func (s *Service) restartNoticeMessages(sessionID, runID string) []Message {
	if s == nil || s.store == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(runID) == "" {
		return nil
	}
	msgs, err := s.store.ListMessages(sessionID)
	if err != nil {
		return nil
	}
	var out []Message
	for _, m := range msgs {
		if m.Metadata == nil || m.Metadata["restart_notice"] != "1" {
			continue
		}
		if m.Metadata["restart_run_id"] != runID {
			continue
		}
		out = append(out, m)
	}
	return out
}

// restartNoticeSent reports whether this session already carries this exact
// notice for this run at this attempt. One interruption is one sentence: two
// paths can end the same run (the startup resume and the reconciliation that
// follows it), and the person must not read the same line three times.
func (s *Service) restartNoticeSent(sessionID, runID string, attempt int, text string) (string, bool) {
	for _, m := range s.restartNoticeMessages(sessionID, runID) {
		if m.Metadata["restart_attempt"] != strconv.Itoa(attempt) {
			continue
		}
		if m.Content != text {
			continue
		}
		return m.ID, true
	}
	return "", false
}

// restartNoticeSpokeForRun reports whether this session already carries a
// restart notice for this run.
func (s *Service) restartNoticeSpokeForRun(sessionID, runID string) bool {
	return len(s.restartNoticeMessages(sessionID, runID)) > 0
}

// restartNoticeText reports whether this sentence is a restart line. The
// restart notice speaks these; a commitment notification that carries one of
// them is the restart talking twice.
func restartNoticeText(text string) bool {
	switch strings.TrimSpace(text) {
	case restartNoticeContinue, restartNoticeStopped, restartNoticeKeptGoing, restartNoticeAlreadyComplete, commitmentWaitingWorkerOfflineText:
		return true
	}
	return false
}

// restartRunSpokeForItself reports whether this run already spoke to the
// person about its own interruption. The restart notice carries that line
// (the resume line or the stop line), so the commitment's own notification
// would be a second bubble about the same interruption.
func restartRunSpokeForItself(run *Run) bool {
	if run == nil {
		return false
	}
	switch run.Status {
	case RunStatusInterrupted:
		return strings.TrimSpace(run.Error) == runInterruptedError
	case RunStatusFailed:
		return strings.TrimSpace(run.Error) == runRestartStoppedError
	}
	return false
}

// commitmentStillAlive reports whether the duty this run belonged to is still
// alive: it is neither completed nor closed, and the person has not paused
// it.
//
// A duty that waits for the PERSON (a manual review, a question) is alive as
// well — the person unblocks it — so it must not be announced as lost either.
// That matters because the run's own recovery projection parks a
// restart-stopped duty in manual_review: the wording has to agree with the
// commitment the person will see in their task list.
func (s *Service) commitmentStillAlive(run Run) bool {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return false
	}
	commitment, err := db.CommitmentForRun(context.Background(), run.ID)
	if err != nil {
		return false
	}
	switch commitment.Status {
	case CommitmentStatusCompleted, CommitmentStatusClosed:
		return false
	}
	if commitment.Status == CommitmentStatusWaiting && commitment.WaitReason == CommitmentWaitUserPause {
		return false
	}
	return true
}

// interruptedCompletionAssessment asks whether the interrupted run had, in
// fact, already satisfied its commitment before the process died. The answer
// comes only from host-measured durable evidence and acceptance coverage — a
// model's unfinished prose cannot promote a stopped run. This matters because
// desktop delivery often happens before the final reporting step; without it
// a restart turned an already delivered PDF into "blocked".
func (s *Service) interruptedCompletionAssessment(run *Run) (CommitmentVerificationInput, bool) {
	if s == nil || run == nil {
		return CommitmentVerificationInput{}, false
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return CommitmentVerificationInput{}, false
	}
	lease, err := db.LatestLeaseForRun(context.Background(), run.ID)
	if err != nil {
		return CommitmentVerificationInput{}, false
	}
	commitment, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	if err != nil || commitment.Status == CommitmentStatusCompleted || commitment.Status == CommitmentStatusClosed {
		return CommitmentVerificationInput{}, false
	}
	assessment := s.assessRunVerificationEvidence(run, commitment, commitmentRequiresExternalEvidenceForRun(commitment, run))
	if !verificationEvidenceAccepted(assessment.EvidenceClass) || len(assessment.Criteria) == 0 {
		return CommitmentVerificationInput{}, false
	}
	direct := false
	for _, fact := range s.durableRunVerificationFacts(*run) {
		if directVerificationFactKind(fact.Kind) {
			direct = true
			break
		}
	}
	if !direct {
		return CommitmentVerificationInput{}, false
	}
	for _, criterion := range assessment.Criteria {
		if criterion.Coverage != "direct" && criterion.Coverage != "not_external" {
			return CommitmentVerificationInput{}, false
		}
	}
	return assessment, true
}

func (s *Service) endInterrupted(p Principal, run Run, text string) {
	s.endInterruptedWithNotice(p, run, text, true)
}

// isScheduledRestartRun reports whether run was triggered by a recurring
// scheduled timer (directly or via an auto-continue/recovery child run on a
// commitment_schedule_* commitment) rather than an interactive user request.
// A routine scheduled check interrupted by a server restart must not spam
// "服务刚重启，这项任务…" into the user's chat; the series simply continues
// or waits for its next tick.
func isScheduledRestartRun(run Run) bool {
	if run.Metadata == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(run.Metadata["bot_origin"]), "schedule") ||
		strings.TrimSpace(run.Metadata["schedule_task"]) != "" ||
		ScheduleTaskIDFromCommitmentID(run.Metadata["commitment_id"]) != ""
}

func (s *Service) isScheduledRestartRun(run Run) bool {
	if isScheduledRestartRun(run) {
		return true
	}
	if s == nil || s.store == nil {
		return false
	}
	if c, err := s.GetCommitmentForRun(context.Background(), run.ID); err == nil && ScheduleTaskIDFromCommitmentID(c.ID) != "" {
		return true
	}
	seen := map[string]bool{strings.TrimSpace(run.ID): true}
	cur := run
	for depth := 0; depth < 5 && cur.Metadata != nil; depth++ {
		nextID := strings.TrimSpace(cur.Metadata["source_run_id"])
		if nextID == "" {
			nextID = strings.TrimSpace(cur.Metadata["restart_from"])
		}
		if nextID == "" || seen[nextID] {
			break
		}
		seen[nextID] = true
		parent, err := s.store.GetRun(cur.TenantID, cur.UserID, cur.InstanceID, nextID)
		if err != nil {
			break
		}
		if isScheduledRestartRun(parent) {
			return true
		}
		cur = parent
	}
	return false
}

func (s *Service) endInterruptedWithNotice(p Principal, run Run, text string, notify bool) {
	outcome := TaskOutcomeBlocked
	evidence := runRestartStoppedError
	verificationFacts := ""
	var recoveredVerification CommitmentVerificationInput
	if assessment, complete := s.interruptedCompletionAssessment(&run); complete {
		recoveredVerification = assessment
		outcome = TaskOutcomeDone
		text = restartNoticeAlreadyComplete
		notify = true
		evidence = strings.TrimSpace(assessment.Evidence)
		if evidence == "" {
			evidence = "host measurements show the commitment was already complete"
		}
		verificationFacts = MarshalVerificationFacts(s.durableRunVerificationFacts(run))
	}
	if notify && text == restartNoticeStopped && s.commitmentStillAlive(run) {
		// The duty is still alive: it was not lost even though THIS run
		// cannot continue. Saying "没法接着做" here is what made a task
		// that was still alive read as dead.
		text = restartNoticeKeptGoing
	}
	if notify && s.isScheduledRestartRun(run) && (text == restartNoticeStopped || text == restartNoticeKeptGoing) {
		notify = false
	}
	attempt := restartAttemptOf(run)
	msgID := ""
	if notify && strings.TrimSpace(text) != "" {
		msg := Message{
			ID: NewID("msg"), SessionID: run.SessionID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: run.InstanceID,
			Role: MessageRoleAssistant, OutputType: "text/plain", Content: text,
			Metadata: map[string]string{
				"send_to_user": text, "restart_notice": "1",
				"task_outcome": outcome, "task_outcome_evidence": evidence,
				"restart_run_id": run.ID, "restart_attempt": strconv.Itoa(attempt),
			},
			CreatedAt: s.now(),
		}
		// One interruption is one sentence. Two paths can end the same run (the
		// startup resume and the reconciliation that follows it), and the person
		// must not read the same line three times. The run state and the
		// commitment projection still happen; only the second copy of the
		// sentence is dropped, and the run points at the sentence that was
		// actually written.
		if existing, sent := s.restartNoticeSent(run.SessionID, run.ID, attempt, text); sent {
			msg.ID = existing
		} else {
			_ = s.store.SaveMessage(msg)
		}
		msgID = msg.ID
	}
	completed := s.now()
	run.Status = RunStatusFailed
	run.Error = runRestartStoppedError
	run.CompletedAt = &completed
	if msgID != "" {
		run.AssistantMessageID = msgID
	}
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	run.Metadata["task_outcome"] = outcome
	run.Metadata["task_outcome_evidence"] = evidence
	if verificationFacts != "" {
		run.Metadata[VerificationFactsKey] = verificationFacts
	}
	if notify && strings.TrimSpace(text) != "" {
		run.Metadata["send_to_user"] = text
	}
	_ = s.store.SaveRun(run)
	// The line the person reads is the chat, not this session record. The
	// restart notice is the ONLY channel for it: the commitment's own
	// notification is skipped for a run that ended because of a restart
	// (queueCommitmentRunNotification), so without this the person would
	// read nothing at all about the interruption.
	if notify && strings.TrimSpace(text) != "" {
		s.offerRestartNotice(run, attempt, text)
	}
	// A restart resume can itself fail before another execution attempt is
	// admitted. The original lease has usually been expired by startup
	// reconciliation, so project the terminal outcome through the recovery
	// path instead of pretending the commitment is still merely offline.
	if db, ok := s.store.(*SQLiteStore); ok && db != nil {
		if lease, err := db.LatestLeaseForRun(context.Background(), run.ID); err == nil {
			if err := db.ProjectRecoveredRunOutcomeWithVerification(context.Background(), lease.CommitmentID, lease.ExecutionEpoch, string(run.Status), strings.TrimSpace(run.Metadata[TaskOutcomeKey]), run.Error, recoveredVerification); err == nil {
				scheduleTaskID := strings.TrimSpace(run.Metadata["schedule_task"])
				if scheduleTaskID == "" {
					scheduleTaskID = ScheduleTaskIDFromCommitmentID(lease.CommitmentID)
				}
				if scheduleTaskID != "" && outcome != TaskOutcomeDone {
					_ = db.ReopenScheduleCommitmentAfterRestart(context.Background(), lease.CommitmentID, lease.ExecutionEpoch)
				}
				s.queueCommitmentRunNotification(db, lease, &run)
			}
		}
	}
}

// shutdownGrace is how long a stop waits for a step boundary. The unit's
// TimeoutStopSec must be longer than this plus the HTTP shutdown.
func ShutdownGrace() time.Duration {
	return 20 * time.Second
}

// errors.Is helper so a wrapped halt is recognized.
func IsRunHalted(err error) (*RunHaltedError, bool) {
	var halt *RunHaltedError
	if errors.As(err, &halt) {
		return halt, true
	}
	return nil, false
}
