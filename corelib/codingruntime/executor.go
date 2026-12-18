package codingruntime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ExecutionRequest is the host-neutral input supplied to a local, SSH, or
// container adapter. The adapter must not use a prior attempt's command or
// tool payload as an implicit replay source.
type ExecutionRequest struct {
	Task    Task
	Attempt Attempt
}

// ApprovalRequiredError lets an adapter decline execution before model/tool
// invocation. The stable task remains waiting_approval rather than being
// collapsed into a generic failed/skipped result.
type ApprovalRequiredError struct{ Summary string }

func (e ApprovalRequiredError) Error() string { return e.Summary }

type ApprovalGate interface {
	Check(Task, PolicySnapshot) error
}

// ExecutionResult is deliberately bounded. Detailed provider/tool output
// stays with the host; only summaries and evidence digests belong in Ledger.
type ExecutionResult struct {
	Status          TaskStatus
	SideEffectState SideEffectState
	WorkspaceAfter  *WorkspaceProbe
	ErrorCode       string
	ErrorSummary    string
	Evidence        []Evidence
	// FinalDiffGatePassed is supplied by an isolated writer adapter after it
	// has checked its final diff and performed (or staged for) a controlled
	// merge. It is ignored for ordinary serialized writers.
	FinalDiffGatePassed bool
	// NoWorkspaceChangeEvidenceDigest permits an explicitly verified no-op
	// implementation result to complete when FinalWorkspaceGateRequired is
	// enabled and the final probe equals the baseline. It must be a bounded
	// non-secret digest produced by a host quality gate, never a model's prose
	// claim, and must be duplicated by Evidence{Type: "verified_no_change"}
	// in the same result. That paired evidence makes the no-op acceptance an
	// auditable host assertion rather than an arbitrary adapter escape hatch.
	// Empty means no exception: unchanged writers are blocked.
	NoWorkspaceChangeEvidenceDigest string
}

// Evidence is an auditable, non-secret execution fact. Digest must be a hash
// or bounded summary, never a raw command output or credential.
type Evidence struct {
	Type   string
	Digest string
}

// Executor is implemented by each host adapter. GUI may wrap its current
// CodingSubAgent or RemoteCodingSubAgent; MaclawSrv/TUI can supply different
// tool and transport implementations without duplicating runtime semantics.
type Executor interface {
	Execute(context.Context, ExecutionRequest) ExecutionResult
}

// Runner gives every adapter the same durable lifecycle: create a task,
// atomically acquire an attempt lease, record bounded evidence, then commit a
// terminal result. Cancellation is always uncertain because the host may have
// reached a side-effecting tool just before context delivery.
type Runner struct {
	Store         Store
	LeaseOwner    string
	LeaseDuration time.Duration
	Now           func() time.Time
	ApprovalGate  ApprovalGate
	// WorkspaceProber is optional and must be read-only. When present it
	// captures the baseline for recovery before the host invokes a model/tool.
	WorkspaceProber WorkspaceProber
	// OnAdmissionWait is notified once when this run cannot start because
	// another live writer holds an overlapping claim. The runner then waits
	// and retries. Hosts use it to say the task is queued, not failed.
	OnAdmissionWait func(WriteSetConflict)
}

// ContinuationReview carries the opaque parent Attempt identity selected by
// PrepareParentContinuation. It lets Runner atomically consume that handoff
// after acquiring the fresh attempt and before an adapter/model can execute.
// A zero value is an ordinary task execution.
type ContinuationReview struct {
	ParentAttemptID string
}

func (r Runner) Run(ctx context.Context, task Task, policy PolicySnapshot, executor Executor) (*Task, *Attempt, error) {
	return r.RunWithContinuation(ctx, task, policy, ContinuationReview{}, executor)
}

func (r Runner) RunWithContinuation(ctx context.Context, task Task, policy PolicySnapshot, continuation ContinuationReview, executor Executor) (*Task, *Attempt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	cancelToken := new(int)
	sqliteStore, _ := r.Store.(*SQLiteStore)
	sqlitePath := ""
	if sqliteStore != nil {
		sqlitePath = sqliteStore.path
	}
	localLiveAttemptCancels.Store(cancelToken, liveCodingAttemptCancel{sqliteStore: sqliteStore, sqlitePath: sqlitePath, cancel: cancel})
	defer func() {
		localLiveAttemptCancels.Delete(cancelToken)
		cancel()
	}()
	if r.Store == nil || executor == nil {
		return nil, nil, fmt.Errorf("coding runtime runner requires store and executor")
	}
	if r.LeaseOwner == "" {
		return nil, nil, fmt.Errorf("coding runtime runner requires lease owner")
	}
	if sqliteStore != nil && sqliteStore.retired() {
		return nil, nil, ErrStoreRetired
	}
	parentAttemptID := strings.TrimSpace(continuation.ParentAttemptID)
	// A continuation is a capability for one already-persisted parent task; it
	// must never turn an unknown task ID (or an empty task ID) into a newly
	// created task. Besides rejecting forged cross-task references, this avoids
	// leaving orphan queued tasks behind when a host presents stale handoff data.
	if parentAttemptID != "" && strings.TrimSpace(task.TaskID) == "" {
		return nil, nil, fmt.Errorf("%w: parent continuation requires an existing task", ErrInvalidTransition)
	}
	leaseFor := r.LeaseDuration
	if leaseFor <= 0 {
		leaseFor = 10 * time.Minute
	}
	now := r.now()
	var created *Task
	var err error
	if task.TaskID != "" {
		created, err = r.Store.GetTask(task.TaskID)
		if err != nil && err != ErrNotFound {
			return nil, nil, err
		}
		if err == ErrNotFound && parentAttemptID != "" {
			return nil, nil, ErrNotFound
		}
	}
	if created == nil {
		if task.PolicyDigest == "" {
			task.PolicyDigest = policy.Digest
		}
		created, err = r.Store.CreateTask(task)
		if err != nil {
			return nil, nil, err
		}
	}
	// A parent that admitted children is intentionally queued once every
	// result is durable. That does not make it an ordinary runnable task:
	// only the bounded ParentContinuation may begin its next Attempt. Enforce
	// this in core so GUI, TUI, and service hosts cannot bypass the review
	// boundary by calling Run with only the stable TaskID.
	attempts, listErr := r.Store.ListAttempts(created.TaskID)
	if listErr != nil {
		return created, nil, listErr
	}
	pendingParentAttemptID := ""
	for _, prior := range attempts {
		if prior == nil || prior.Status != TaskWaitingChild {
			continue
		}
		consumed, consumedErr := r.Store.IsParentContinuationConsumed(prior.AttemptID)
		if consumedErr != nil {
			return created, nil, consumedErr
		}
		if !consumed {
			if pendingParentAttemptID != "" {
				return created, nil, fmt.Errorf("%w: multiple pending parent continuations", ErrInvalidTransition)
			}
			pendingParentAttemptID = prior.AttemptID
		}
	}
	if pendingParentAttemptID != "" && parentAttemptID != pendingParentAttemptID {
		return created, nil, ErrContinuationRequired
	}
	if parentAttemptID != "" {
		// A supplied identity must name the actual waiting_child Attempt for
		// this task. This rejects cross-task handoffs before a new lease/Attempt
		// is created.
		if pendingParentAttemptID == "" {
			prior, priorErr := r.Store.GetAttempt(parentAttemptID)
			if priorErr != nil {
				return created, nil, priorErr
			}
			if prior.TaskID != created.TaskID || prior.Status != TaskWaitingChild {
				return created, nil, fmt.Errorf("%w: parent continuation does not match task", ErrInvalidTransition)
			}
			return created, nil, ErrContinuationConsumed
		}
	}
	// A recovery/new attempt cannot silently run under a looser or unrelated
	// policy. Hosts must make a new task when they need a materially different
	// policy snapshot.
	if created.PolicyDigest != "" && policy.Digest != "" && created.PolicyDigest != policy.Digest {
		return created, nil, ErrPolicyMismatch
	}
	if len(attempts) > 0 {
		// The task digest remains compatible with older hosts, but an existing
		// task can never change actual authority fields under the same digest.
		// Compare the new frozen policy with the latest persisted snapshot.
		if same, compareErr := sameFrozenPolicy(attempts[len(attempts)-1].Policy, policy); compareErr != nil {
			return created, nil, compareErr
		} else if !same {
			return created, nil, ErrPolicyMismatch
		}
	}
	if r.ApprovalGate != nil {
		if err := r.ApprovalGate.Check(*created, policy); err != nil {
			if _, markErr := r.Store.MarkTaskWaitingApproval(created.TaskID, r.now()); markErr != nil {
				return created, nil, markErr
			}
			created.Status = TaskWaitingApproval
			return created, nil, err
		}
	}
	attempt, err := r.acquireAttempt(ctx, created.TaskID, leaseFor, policy, now)
	if err != nil {
		return created, nil, err
	}
	// The lease has to stay visible until FinishAttempt, including the final
	// workspace probe. Stopping it when the model returns lets the next task
	// on this directory start while this attempt is still running.
	stopLease := r.keepAttemptLease(attempt.AttemptID, leaseFor)
	defer stopLease()
	if parentAttemptID != "" {
		if err := r.Store.ConsumeParentContinuation(created.TaskID, parentAttemptID, attempt.AttemptID, r.now()); err != nil {
			// StartAttempt acquired the lease first. Close only this new attempt;
			// never mutate a previously consumed review or resurrect its handoff.
			_, _ = r.Store.FinishAttempt(attempt.AttemptID, r.LeaseOwner, FinishInput{
				Status:          TaskBlocked,
				SideEffectState: SideEffectNone,
				ErrorCode:       "parent_continuation_unavailable",
				ErrorSummary:    "parent child-result continuation was already consumed or is invalid",
			}, r.now())
			return created, attempt, err
		}
	}
	// StartAttempt owns normalization because it must compare the exact
	// persisted policy against other live attempts. Continue from its returned
	// snapshot so adapter-visible ExecutionRequest and final-diff enforcement
	// cannot drift from the ledger fact.
	policy = attempt.Policy
	_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "attempt_started", policy.Digest, attempt.StartedAt)
	// A final-workspace gate is an execution precondition, not merely a
	// completion check.  Before this guard, a writer could advertise
	// FinalWorkspaceGateRequired while the host forgot to provide a prober (or
	// the baseline probe failed), then still invoke the model and mutating
	// tools.  That is precisely the unsafe shape observed in the runtime audit:
	// an unknown write set had no trustworthy workspace baseline but the attempt
	// was allowed to run.  Keep the attempt in the ledger as blocked so callers
	// receive a durable, reviewable decision and no executor is started.
	requiresWorkspaceGate := attempt.Policy.FinalWorkspaceGateRequired && !attempt.Policy.ReadOnly
	// A cancelled context cannot reach the model or any mutating tool, so the
	// pre-execution workspace gate has nothing to authorize: its probe is
	// guaranteed to fail under a dead context, and blocking here would
	// misreport a cancelled attempt as blocked-before-probe instead of the
	// ordinary interrupted/uncertain terminal state produced by the
	// cancellation mapping after Execute. Keep the probe's audit events;
	// skip only the block decisions.
	ctxLive := ctx == nil || ctx.Err() == nil
	if requiresWorkspaceGate && ctxLive && r.WorkspaceProber == nil {
		return r.blockBeforeExecution(created, attempt, "workspace_probe_unavailable", "writer completion requires a read-only workspace probe before execution")
	}
	if r.WorkspaceProber != nil {
		probe, probeErr := r.WorkspaceProber.ProbeWorkspace(ctx, *created, *attempt)
		if probeErr != nil || probe == nil {
			// A failed baseline remains useful bounded evidence for recovery, but
			// it cannot authorize a mutating attempt when the final workspace gate
			// is enabled.  Read-only and legacy non-gated callers retain the old
			// diagnostic-only behavior. A cancellation that arrives while git
			// status is still running is not a baseline failure: the attempt
			// stays interrupted, and the executor sees the cancelled context.
			if ctx != nil && ctx.Err() != nil {
				ctxLive = false
			}
			digest := "workspace_before_probe_failed"
			if probeErr != nil {
				digest = codingRuntimeErrorDigest(probeErr.Error())
			}
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_before_probe_failed", digest, r.now())
			if requiresWorkspaceGate && ctxLive {
				// The event digest is not reviewable. The block summary is the
				// probe failure itself, bounded by the ledger, so a missing
				// baseline still says why it was missing.
				return r.blockBeforeExecution(created, attempt, "workspace_before_probe_failed", probeFailureSummary("writer execution requires a successful read-only workspace baseline", probeErr))
			}
		} else if updatedAttempt, recordErr := r.Store.RecordWorkspaceBefore(attempt.AttemptID, r.LeaseOwner, probe, r.now()); recordErr == nil {
			attempt = updatedAttempt
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_before_probed", workspaceProbeDigest(*probe), r.now())
			// A probe that was returned but could not be durably recorded is not a
			// usable baseline for a gated writer.  Do not let a transient ledger
			// write failure turn into an untracked mutation.
		} else {
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_before_probe_record_failed", codingRuntimeErrorDigest(recordErr.Error()), r.now())
			if requiresWorkspaceGate && ctxLive {
				return r.blockBeforeExecution(created, attempt, "workspace_before_probe_record_failed", "writer execution requires a durably recorded workspace baseline")
			}
		}
	}

	var result ExecutionResult
	if sqliteStore != nil && sqliteStore.retired() {
		result = ExecutionResult{Status: TaskInterrupted, SideEffectState: SideEffectUncertain, ErrorCode: "coding_runtime_store_retired", ErrorSummary: "coding runtime data directory was replaced; inspect workspace before continuation"}
	} else {
		result = executor.Execute(ctx, ExecutionRequest{Task: *created, Attempt: *attempt})
	}
	// An executor may admit read-only child work through ChildTaskService. That
	// transition closes the parent attempt and releases its lease while the
	// host callback is still on the stack. Do not append a competing terminal
	// event or overwrite it with the executor's ordinary return value.
	currentAttempt, currentErr := r.Store.GetAttempt(attempt.AttemptID)
	if currentErr != nil {
		return created, attempt, currentErr
	}
	if currentAttempt.Status == TaskWaitingChild {
		updated, err := r.Store.GetTask(created.TaskID)
		if err != nil {
			return created, currentAttempt, err
		}
		return updated, currentAttempt, nil
	}
	// A newer attempt or an explicit cancellation owns the task. This
	// executor's return must not overwrite either. An interrupt of THIS
	// attempt while its executor is still on the stack does not: the sweep
	// closed the row out from under the writer, and the writer's result is
	// the outcome.
	adoptInterrupted := false
	if currentAttempt.Status != TaskRunning {
		discard, discardErr := r.discardClosedAttempt(created.TaskID, currentAttempt)
		if discardErr != nil {
			return created, currentAttempt, discardErr
		}
		if discard {
			_, _ = r.Store.RecordStaleCallback(attempt.AttemptID, staleCallbackDigest(result), r.now())
			updated, err := r.Store.GetTask(created.TaskID)
			if err != nil {
				return created, currentAttempt, err
			}
			return updated, currentAttempt, ErrStaleAttempt
		}
		adoptInterrupted = true
	}
	if ctx != nil && ctx.Err() != nil {
		result = ExecutionResult{
			Status:          TaskInterrupted,
			SideEffectState: SideEffectUncertain,
			ErrorCode:       "cancelled_or_interrupted",
			ErrorSummary:    "execution context ended; side effects require read-only recovery probe",
		}
	}
	if !validTerminalStatus(result.Status) {
		// An adapter cannot leave a live attempt without a lease holder. An
		// unexpected/non-terminal return is treated as an uncertain interruption.
		result.Status = TaskInterrupted
		result.SideEffectState = SideEffectUncertain
		if result.ErrorCode == "" {
			result.ErrorCode = "non_terminal_executor_result"
		}
		if result.ErrorSummary == "" {
			result.ErrorSummary = "executor returned without a terminal result"
		}
	}
	if r.WorkspaceProber != nil && result.Status == TaskCompleted {
		probe, probeErr := r.WorkspaceProber.ProbeWorkspace(ctx, *created, *attempt)
		if probeErr != nil || probe == nil {
			digest := "workspace_after_probe_failed"
			if probeErr != nil {
				digest = codingRuntimeErrorDigest(probeErr.Error())
			}
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_after_probe_failed", digest, r.now())
			if attempt.Policy.FinalWorkspaceGateRequired && !attempt.Policy.ReadOnly {
				result.Status = TaskBlocked
				result.SideEffectState = SideEffectObserved
				result.ErrorCode = "final_workspace_probe_failed"
				result.ErrorSummary = probeFailureSummary("writer completion requires a successful read-only final workspace probe", probeErr)
			}
		} else {
			result.WorkspaceAfter = probe
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_after_probed", workspaceProbeDigest(*probe), r.now())
			if attempt.Policy.FinalWorkspaceGateRequired && !attempt.Policy.ReadOnly {
				if attempt.WorkspaceBefore == nil {
					result.Status = TaskBlocked
					result.SideEffectState = SideEffectObserved
					result.ErrorCode = "workspace_baseline_missing"
					result.ErrorSummary = "writer completion requires a read-only workspace baseline"
				} else if !workspaceProbeChanged(attempt.WorkspaceBefore, nil, probe) {
					if noChangeEvidenceAccepted(result) {
						// A host-side quality gate may establish that the requested
						// implementation was already satisfied. Record only its digest;
						// never persist the model explanation or raw tool output.
						_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "final_workspace_no_change_accepted", strings.TrimSpace(result.NoWorkspaceChangeEvidenceDigest), r.now())
					} else if digest, ok := hostFileActivityEvidence(result); ok {
						// git status does not change when an already-untracked file is
						// edited, and the host forbids an unsolicited commit. The
						// adapter's file-activity digest is the write evidence. Do not
						// turn that into a confirmation the user cannot answer.
						_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "final_workspace_file_activity_accepted", digest, r.now())
					} else if strings.TrimSpace(result.NoWorkspaceChangeEvidenceDigest) != "" {
						result.Status = TaskBlocked
						result.SideEffectState = SideEffectObserved
						result.ErrorCode = "verified_no_change_evidence_missing"
						result.ErrorSummary = "writer no-change completion requires a matching verified_no_change evidence digest"
					} else {
						result.Status = TaskBlocked
						result.SideEffectState = SideEffectObserved
						result.ErrorCode = "final_workspace_unchanged"
						result.ErrorSummary = "writer completion requires observable workspace change evidence or verified no-change evidence"
					}
				} else {
					_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "final_workspace_gate_passed", workspaceProbeDigest(*probe), r.now())
				}
			}
		}
	}
	if attempt.Policy.FinalDiffGateRequired && !attempt.Policy.ReadOnly && result.Status == TaskCompleted && !result.FinalDiffGatePassed {
		result.Status = TaskBlocked
		result.SideEffectState = SideEffectObserved
		result.ErrorCode = "final_diff_gate_missing"
		result.ErrorSummary = "isolated writer did not report a successful final diff/merge gate"
	}
	for _, evidence := range result.Evidence {
		evidence = normalizeEvidenceForLedger(evidence)
		if evidence.Type != "" {
			_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, evidence.Type, evidence.Digest, r.now())
		}
	}
	terminalDigest := result.ErrorCode
	if terminalDigest == "" {
		terminalDigest = string(result.Status)
	}
	// AppendEvent only accepts an attempt that is still running. An adopt
	// writes its own terminal event inside the settle, after that write lands.
	_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "attempt_terminal_"+string(result.Status), terminalDigest, r.now())
	finishInput := FinishInput{
		Status: result.Status, SideEffectState: result.SideEffectState, WorkspaceAfter: result.WorkspaceAfter,
		ErrorCode: result.ErrorCode, ErrorSummary: result.ErrorSummary,
		ExpectedVersion: attempt.Version, EvidenceDigest: completionEvidenceDigest(result),
	}
	var finished *Attempt
	if adoptInterrupted {
		finished, err = r.Store.SettleWriterAttempt(attempt.AttemptID, r.LeaseOwner, finishInput, r.now())
		if errors.Is(err, ErrStaleAttempt) {
			_, _ = r.Store.RecordStaleCallback(attempt.AttemptID, staleCallbackDigest(result), r.now())
			updated, getErr := r.Store.GetTask(created.TaskID)
			if getErr != nil {
				return created, currentAttempt, getErr
			}
			return updated, currentAttempt, ErrStaleAttempt
		}
	} else {
		finished, err = r.Store.FinishAttempt(attempt.AttemptID, r.LeaseOwner, finishInput, r.now())
	}
	if err != nil {
		return created, attempt, err
	}
	updated, err := r.Store.GetTask(created.TaskID)
	if err != nil {
		return created, finished, err
	}
	return updated, finished, nil
}

// acquireAttempt starts the attempt. It waits only when StartAttempt reports
// a real admission conflict: an unknown write set, an overlapping shared-tree
// claim, an unknown scope, a remote shared tree, or an isolated merge that is
// not ready. Disjoint files on one shared tree still start together. A
// deferred worktree does not wait on the primary writer. Failing the second
// task is still the wrong outcome when a wait remains: this loop holds until
// the holder finishes or the caller cancels.
func (r Runner) acquireAttempt(ctx context.Context, taskID string, leaseFor time.Duration, policy PolicySnapshot, now time.Time) (*Attempt, error) {
	notified := false
	sqliteStore, isSQLite := r.Store.(*SQLiteStore)
	for {
		var attempt *Attempt
		var err error
		if isSQLite {
			attempt, err = sqliteStore.startAttemptForRunner(taskID, r.LeaseOwner, leaseFor, policy, now)
		} else {
			attempt, err = r.Store.StartAttempt(taskID, r.LeaseOwner, leaseFor, policy, now)
		}
		if err == nil {
			return attempt, nil
		}
		var admission WriterAdmissionError
		if !errors.As(err, &admission) {
			return nil, err
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !notified {
			notified = true
			if r.OnAdmissionWait != nil {
				r.OnAdmissionWait(admission.Conflict)
			}
		}
		if !waitCodingWriterTurn(ctx, time.Second) {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		now = r.now()
	}
}

func waitCodingWriterTurn(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	if ctx == nil {
		<-timer.C
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// localLiveWriters records attempts whose executor is still on this
// process's stack. Admission treats those as holders even when the stored
// lease clock has passed (the process was suspended). A dead process cannot
// be in this set, so its expired row does not lock the directory.
var localLiveWriters sync.Map

func markLocalLiveWriter(attemptID string) {
	if attemptID != "" {
		localLiveWriters.Store(attemptID, struct{}{})
	}
}

func unmarkLocalLiveWriter(attemptID string) {
	localLiveWriters.Delete(attemptID)
}

func localWriterLive(attemptID string) bool {
	_, ok := localLiveWriters.Load(attemptID)
	return ok
}

var localLiveAttemptCancels sync.Map

type liveCodingAttemptCancel struct {
	sqliteStore *SQLiteStore
	sqlitePath  string
	cancel      context.CancelFunc
}

func CancelLiveCodingAttempts() int {
	return cancelLiveCodingAttemptsMatching(func(liveCodingAttemptCancel) bool { return true })
}

// CancelLiveCodingAttemptsOutsideSQLiteStorePath fences attempts owned by a
// retired data directory without cancelling attempts that have already opened
// the replacement ledger. Memory-store attempts have no durable directory and
// are therefore outside every persistent replacement path.
func CancelLiveCodingAttemptsOutsideSQLiteStorePath(currentPath string) int {
	return cancelLiveCodingAttemptsMatching(func(entry liveCodingAttemptCancel) bool {
		return !sameSQLiteStorePath(entry.sqlitePath, currentPath)
	})
}

func sameSQLiteStorePath(left, right string) bool {
	left = filepath.Clean(left)
	right = filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func cancelLiveCodingAttemptsForSQLiteStore(store *SQLiteStore) int {
	return cancelLiveCodingAttemptsMatching(func(entry liveCodingAttemptCancel) bool {
		return store != nil && entry.sqliteStore == store
	})
}

func cancelLiveCodingAttemptsMatching(match func(liveCodingAttemptCancel) bool) int {
	cancelled := 0
	localLiveAttemptCancels.Range(func(_, value any) bool {
		if entry, ok := value.(liveCodingAttemptCancel); ok && entry.cancel != nil && match(entry) {
			entry.cancel()
			cancelled++
		}
		return true
	})
	return cancelled
}

func WaitLiveCodingAttempts(timeout time.Duration) bool {
	return waitLiveCodingAttemptsMatching(timeout, func(liveCodingAttemptCancel) bool { return true })
}

// WaitLiveCodingAttemptsOutsideSQLiteStorePath is the scoped counterpart to
// CancelLiveCodingAttemptsOutsideSQLiteStorePath. A data-dir reset must not
// wait behind (or cancel) a replacement-directory attempt that legitimately
// started while teardown was in progress.
func WaitLiveCodingAttemptsOutsideSQLiteStorePath(currentPath string, timeout time.Duration) bool {
	return waitLiveCodingAttemptsMatching(timeout, func(entry liveCodingAttemptCancel) bool {
		return !sameSQLiteStorePath(entry.sqlitePath, currentPath)
	})
}

func waitLiveCodingAttemptsMatching(timeout time.Duration, match func(liveCodingAttemptCancel) bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		live := false
		localLiveAttemptCancels.Range(func(_, value any) bool {
			if entry, ok := value.(liveCodingAttemptCancel); ok && match(entry) {
				live = true
				return false
			}
			return true
		})
		if !live {
			return true
		}
		if timeout <= 0 || !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// runningAttemptDead is the one rule for a running row that no longer holds
// the directory. Admission, lease expiry, and the task-list projection all
// use it. An open lease is a holder. An expired lease is a holder only while
// this process is still inside that attempt.
func runningAttemptDead(leaseUntil, now time.Time, attemptID string) bool {
	return !leaseUntil.After(now) && !localWriterLive(attemptID)
}

// leaseDeathTime is when a dead running attempt stopped being a holder.
// Callers record finished_at and the task's updated_at at this instant.
// Noticing the corpse later, including a sweep days afterward, must not
// make that row newer than work that already finished after the lease ended.
func leaseDeathTime(leaseUntil, now time.Time) time.Time {
	if leaseUntil.IsZero() || leaseUntil.After(now) {
		return now
	}
	return leaseUntil
}

// discardClosedAttempt reports whether a finished executor must not write.
// Cancellation and a newer attempt own the task. An interrupt of this same
// attempt, while this process is still inside its executor, does not: the
// writer's result is still the outcome.
func (r Runner) discardClosedAttempt(taskID string, current *Attempt) (bool, error) {
	if current == nil || current.Status != TaskInterrupted || !localWriterLive(current.AttemptID) {
		return true, nil
	}
	attempts, err := r.Store.ListAttempts(taskID)
	if err != nil {
		return false, err
	}
	for _, other := range attempts {
		if other != nil && other.AttemptNo > current.AttemptNo {
			return true, nil
		}
	}
	return false, nil
}

// keepAttemptLease renews the admission lease until stop is called. The
// interval stays inside the lease so a long step never becomes invisible to
// the next task's admission check.
func (r Runner) keepAttemptLease(attemptID string, leaseFor time.Duration) func() {
	if leaseFor <= 0 {
		leaseFor = 10 * time.Minute
	}
	interval := leaseFor / 3
	if interval < time.Second {
		interval = time.Second
	}
	if interval > time.Minute {
		interval = time.Minute
	}
	markLocalLiveWriter(attemptID)
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				err := r.Store.RenewAttemptLease(attemptID, r.LeaseOwner, leaseFor, r.now())
				if err == nil {
					continue
				}
				// A locked ledger is transient. Dropping the goroutine here
				// expires the claim while the step is still writing.
				if errors.Is(err, ErrAttemptNotRunning) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrLeaseOwnerMismatch) {
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() {
			unmarkLocalLiveWriter(attemptID)
			close(stop)
			if sqliteStore, ok := r.Store.(*SQLiteStore); ok {
				sqliteStore.releaseAttemptLiveLock(attemptID)
			}
		})
	}
}

// probeFailureSummary keeps a blocked writer reviewable. Callers used to
// replace every probe error with one fixed sentence and store only a digest
// of the real cause, so a transport failure, a missing HEAD, and a rejected
// attestation were indistinguishable.
func probeFailureSummary(fallback string, probeErr error) string {
	if probeErr == nil {
		return fallback
	}
	if detail := strings.TrimSpace(probeErr.Error()); detail != "" {
		return detail
	}
	return fallback
}

// blockBeforeExecution closes a just-started Attempt without invoking its
// executor.  It is used for safety-critical preconditions which are known
// before a model/tool call (for example, a missing or failed workspace
// baseline).  Keeping the transition in Runner makes MemoryStore and
// SQLiteStore callers observe the same durable blocked state.
func (r Runner) blockBeforeExecution(created *Task, attempt *Attempt, code, summary string) (*Task, *Attempt, error) {
	if attempt == nil {
		return created, nil, fmt.Errorf("coding runtime pre-execution block requires an attempt")
	}
	code = boundedLedgerText(code, maxErrorCodeRunes)
	summary = boundedLedgerText(summary, maxErrorSummaryRunes)
	_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "workspace_gate_blocked", codingRuntimeErrorDigest(code), r.now())
	_, _ = r.Store.AppendEvent(attempt.AttemptID, r.LeaseOwner, "attempt_terminal_"+string(TaskBlocked), code, r.now())
	finished, err := r.Store.FinishAttempt(attempt.AttemptID, r.LeaseOwner, FinishInput{
		Status: TaskBlocked, SideEffectState: SideEffectNone, ErrorCode: code, ErrorSummary: summary,
	}, r.now())
	if err != nil {
		return created, attempt, err
	}
	updated, err := r.Store.GetTask(created.TaskID)
	if err != nil {
		return created, finished, err
	}
	return updated, finished, nil
}

// hostFileActivityEvidence is the adapter's record that this attempt wrote
// or created files. Porcelain status cannot see a content edit inside a file
// that was already untracked, so that digest is the change evidence.
func hostFileActivityEvidence(result ExecutionResult) (string, bool) {
	for _, evidence := range result.Evidence {
		switch strings.TrimSpace(evidence.Type) {
		case "file_activity", "remote_file_activity":
			if digest := strings.TrimSpace(evidence.Digest); digest != "" {
				return digest, true
			}
		}
	}
	return "", false
}

// noChangeEvidenceAccepted checks the paired host-quality assertion required
// to bypass a writer's final workspace-change gate. The digest is intentionally
// opaque to corelib, but it must be a non-empty value also recorded as bounded
// evidence in this exact result. Model prose alone cannot satisfy this rule.
func noChangeEvidenceAccepted(result ExecutionResult) bool {
	digest := strings.TrimSpace(result.NoWorkspaceChangeEvidenceDigest)
	if digest == "" {
		return false
	}
	for _, evidence := range result.Evidence {
		if strings.TrimSpace(evidence.Type) == "verified_no_change" && strings.TrimSpace(evidence.Digest) == digest {
			return true
		}
	}
	return false
}

// completionEvidenceDigest folds every bounded evidence digest plus the
// terminal facts into one hash recorded on the attempt row. A completed
// attempt must reach FinishAttempt with this non-empty digest; the Store
// refuses a completion that has none, so a verified outcome can never be
// persisted as an undifferentiated success.
func completionEvidenceDigest(result ExecutionResult) string {
	var b strings.Builder
	b.WriteString(string(result.Status))
	b.WriteString("|")
	b.WriteString(string(result.SideEffectState))
	for _, evidence := range result.Evidence {
		if digest := strings.TrimSpace(normalizeEvidenceForLedger(evidence).Digest); digest != "" {
			b.WriteString("|")
			b.WriteString(digest)
		}
	}
	if digest := strings.TrimSpace(result.NoWorkspaceChangeEvidenceDigest); digest != "" {
		b.WriteString("|")
		b.WriteString(digest)
	}
	if result.WorkspaceAfter != nil {
		b.WriteString("|")
		b.WriteString(workspaceProbeDigest(*result.WorkspaceAfter))
	}
	return codingRuntimeErrorDigest(b.String())
}

func codingRuntimeErrorDigest(value string) string {
	if value == "" {
		return ""
	}
	return workspaceProbeDigest(WorkspaceProbe{ProjectRef: value})
}

func staleCallbackDigest(result ExecutionResult) string {
	value := string(result.Status) + "|" + result.ErrorCode
	if value == "|" {
		value = "terminal_result"
	}
	return codingRuntimeErrorDigest(value)
}

func sameFrozenPolicy(left, right PolicySnapshot) (bool, error) {
	left.Digest, right.Digest = "", ""
	leftDigest, err := PolicyDigest(left)
	if err != nil {
		return false, err
	}
	rightDigest, err := PolicyDigest(right)
	if err != nil {
		return false, err
	}
	return leftDigest == rightDigest, nil
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}
