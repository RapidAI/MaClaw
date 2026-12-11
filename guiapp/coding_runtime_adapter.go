package guiapp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
)

// guiCodingRuntimeAdapter is intentionally small: the existing GUI SubAgent
// remains the tool/UI host while codingruntime owns attempt IDs, leases and
// terminal evidence semantics. MaclawSrv and TUI can replace this adapter
// without importing GUI internals.
type guiCodingRuntimeAdapter struct {
	run              func() *CodingSubAgentResult
	onStart          func(codingruntime.ExecutionRequest)
	onExecutorCancel func()
	finalizeWriter   func(*CodingSubAgentResult) (bool, error)
	result           *CodingSubAgentResult
}

// guiCodingRuntimeOptions is an opt-in bridge for an already-isolated GUI
// execution. The finalizer runs before the ledger attempt reaches a terminal
// state, so a successful status cannot be recorded until the controlled
// worktree merge/diff gate has succeeded.
type guiCodingRuntimeOptions struct {
	// ExistingTaskID makes this a new Attempt of an existing Runtime task. It
	// is used only by an explicit child-result review handoff; callers must
	// obtain the bounded continuation before setting it.
	ExistingTaskID              string
	ParentContinuationAttemptID string
	DeclaredWrites              []string
	// OnExecutorCancel is the host cancellation boundary that must be signaled
	// when the runtime-owned executor context is cancelled independently of the
	// originating turn (for example a data-dir hard reset). Context cancellation
	// is one-directional in Go, so the runner cannot cancel the host LoopContext
	// through its child context.
	OnExecutorCancel func()
	// ReadOnly is an explicit host assertion for inquiry/reviewer turns. It is
	// intentionally separate from an empty DeclaredWrites slice: an empty
	// writer declaration is unknown and must never silently become read-only.
	ReadOnly bool
	// PolicyProjectRoot is the stable logical workspace used for write-set
	// locking. An isolated worktree executes under a temporary checkout but
	// still locks the primary repository that its controlled merge will change.
	PolicyProjectRoot    string
	WorkspaceIsolated    bool
	RequireFinalDiffGate bool
	// DeferredWorktree admits this attempt beside another writer of the same
	// project. The executor must already be pointed at a private worktree.
	// FinalizeWriter performs the merge and reports whether every file landed.
	DeferredWorktree bool
	// RequireFinalWorkspaceGate enables the serialized-writer baseline/final
	// probe. Production GUI implementation and operational turns set this
	// even when they cannot create an isolated worktree. A goal-continuation
	// execute step does not: that turn is complete when the goal call is saved.
	RequireFinalWorkspaceGate bool
	FinalizeWriter            func(*CodingSubAgentResult) (bool, error)
	// AdmissionWait is called once when this turn cannot start because another
	// live writer holds the same directory. The turn waits; it is not a failure.
	AdmissionWait func(reason string)
}

type codingRuntimeApprovalGate func() string

func (g codingRuntimeApprovalGate) Check(task codingruntime.Task, policy codingruntime.PolicySnapshot) error {
	if g == nil {
		return nil
	}
	if rejection := strings.TrimSpace(g()); rejection != "" {
		return codingruntime.ApprovalRequiredError{Summary: rejection}
	}
	return nil
}

type guiRemoteCodingRuntimeAdapter struct {
	run              func() *RemoteCodingSubAgentResult
	onStart          func(codingruntime.ExecutionRequest)
	onExecutorCancel func()
	result           *RemoteCodingSubAgentResult
}

func (a *guiRemoteCodingRuntimeAdapter) Execute(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ExecutionResult {
	if ctx != nil && ctx.Err() != nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "cancelled_before_remote_executor", ErrorSummary: "remote execution cancelled before executor started"}
	}
	if a.run == nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectNone, ErrorCode: "nil_remote_executor", ErrorSummary: "remote coding executor is unavailable"}
	}
	if a.onStart != nil {
		a.onStart(request)
	}
	var result *RemoteCodingSubAgentResult
	if a.onExecutorCancel == nil || ctx == nil {
		result = a.run()
	} else {
		done := make(chan *RemoteCodingSubAgentResult, 1)
		go func() { done <- a.run() }()
		select {
		case result = <-done:
		case <-ctx.Done():
			a.onExecutorCancel()
			result = <-done
		}
	}
	a.result = result
	if ctx != nil && ctx.Err() != nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "cancelled_during_remote_executor", ErrorSummary: "remote execution cancelled; remote workspace requires read-only recovery probe"}
	}
	if result == nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "nil_remote_result", ErrorSummary: "remote coding SubAgent returned no result"}
	}
	status, effects := codingruntime.TaskFailed, codingruntime.SideEffectUncertain
	switch strings.ToLower(strings.TrimSpace(result.Status)) {
	case "success", "passed", "completed", "done":
		status, effects = codingruntime.TaskCompleted, codingruntime.SideEffectConfirmed
	case "cancelled", "canceled":
		status = codingruntime.TaskCancelled
	}
	evidence := []codingruntime.Evidence{{Type: "remote_result_summary", Digest: codingRuntimeDigest(result.Summary)}}
	if len(result.FilesModified) > 0 || len(result.FilesCreated) > 0 {
		evidence = append(evidence, codingruntime.Evidence{Type: "remote_file_activity", Digest: codingRuntimeDigest(strings.Join(append(append([]string{}, result.FilesModified...), result.FilesCreated...), "\n"))})
	}
	noChangeDigest := ""
	if status == codingruntime.TaskCompleted && len(result.FilesModified) == 0 && len(result.FilesCreated) == 0 && verifiedGUIRemoteNoChangeResult(result) {
		// Persist a host digest, paired with an explicit evidence type, so corelib
		// can accept an unchanged remote workspace without trusting the model's
		// summary prose. A disabled programming quality gate uses a fixed host
		// assertion; an enabled gate uses the bounded audit text.
		noChangeDigest = codingRuntimeVerifiedNoChangeDigest(result.ExplorationSummary, result.VerificationSummary, result.QualitySummary, result.QualityStatus == codingSubAgentQualityNotNeeded)
		evidence = append(evidence, codingruntime.Evidence{Type: "verified_no_change", Digest: noChangeDigest})
	}
	return codingruntime.ExecutionResult{Status: status, SideEffectState: effects, ErrorCode: remoteCodingRuntimeErrorCode(result), ErrorSummary: result.Error, Evidence: evidence, NoWorkspaceChangeEvidenceDigest: noChangeDigest}
}

// verifiedGUIRemoteNoChangeResult accepts a host-marked unchanged workspace.
// The quality audit sets VerifiedNoChange after inspection evidence. With the
// programming quality gate off, a successful turn that did not edit files sets
// the same flag, and the digest is a fixed host assertion rather than model prose.
func verifiedGUIRemoteNoChangeResult(result *RemoteCodingSubAgentResult) bool {
	if result == nil {
		return false
	}
	return result.VerifiedNoChange
}

func (a *guiCodingRuntimeAdapter) Execute(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ExecutionResult {
	if ctx != nil && ctx.Err() != nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "cancelled_before_executor", ErrorSummary: "execution cancelled before GUI executor started"}
	}
	if a.run == nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectNone, ErrorCode: "nil_gui_executor", ErrorSummary: "GUI coding executor is unavailable"}
	}
	if a.onStart != nil {
		a.onStart(request)
	}
	var result *CodingSubAgentResult
	if a.onExecutorCancel == nil || ctx == nil {
		result = a.run()
	} else {
		done := make(chan *CodingSubAgentResult, 1)
		go func() { done <- a.run() }()
		select {
		case result = <-done:
		case <-ctx.Done():
			a.onExecutorCancel()
			result = <-done
		}
	}
	a.result = result
	if ctx != nil && ctx.Err() != nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "cancelled_during_executor", ErrorSummary: "execution cancelled; workspace requires read-only recovery probe"}
	}
	if result == nil {
		return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "nil_subagent_result", ErrorSummary: "coding SubAgent returned no result"}
	}
	status := codingruntime.TaskFailed
	sideEffects := codingruntime.SideEffectNone
	if len(result.FilesModified) > 0 || len(result.FilesCreated) > 0 || len(result.CommandsRun) > 0 || len(result.DynamicToolsRun) > 0 {
		sideEffects = codingruntime.SideEffectObserved
	}
	switch result.Status {
	case TaskExecPassed:
		status, sideEffects = codingruntime.TaskCompleted, codingruntime.SideEffectConfirmed
	case TaskExecSkipped:
		status = codingruntime.TaskBlocked
	}
	finalDiffGatePassed := false
	if status == codingruntime.TaskCompleted && a.finalizeWriter != nil {
		passed, finalizeErr := a.finalizeWriter(result)
		if finalizeErr != nil {
			result.Status = TaskExecSkipped
			result.Error = compactSubAgentErrorSummary(finalizeErr.Error())
			result.QualityStatus = codingSubAgentQualityFailed
			result.QualitySummary = result.Error
			return codingruntime.ExecutionResult{
				Status: codingruntime.TaskBlocked, SideEffectState: codingruntime.SideEffectObserved,
				ErrorCode: "final_diff_gate_failed", ErrorSummary: result.Error,
				Evidence: []codingruntime.Evidence{{Type: "final_diff_gate_failed", Digest: codingRuntimeDigest(finalizeErr.Error())}},
			}
		}
		finalDiffGatePassed = passed
	}
	if status == codingruntime.TaskFailed && sideEffects != codingruntime.SideEffectNone {
		sideEffects = codingruntime.SideEffectUncertain
	}
	evidence := []codingruntime.Evidence{{Type: "result_summary", Digest: codingRuntimeDigest(result.Summary)}}
	if len(result.FilesModified) > 0 || len(result.FilesCreated) > 0 {
		evidence = append(evidence, codingruntime.Evidence{Type: "file_activity", Digest: codingRuntimeDigest(strings.Join(append(append([]string{}, result.FilesModified...), result.FilesCreated...), "\n"))})
	}
	if result.VerificationSummary != "" {
		evidence = append(evidence, codingruntime.Evidence{Type: "verification", Digest: codingRuntimeDigest(result.VerificationSummary)})
	}
	noChangeDigest := ""
	if status == codingruntime.TaskCompleted && len(result.FilesModified) == 0 && len(result.FilesCreated) == 0 && verifiedGUINoChangeResult(result) {
		// Persist a host digest rather than the model's free-form completion text.
		// A disabled programming quality gate uses a fixed host assertion; an
		// enabled gate uses the bounded audit text.
		noChangeDigest = codingRuntimeVerifiedNoChangeDigest(result.ExplorationSummary, result.VerificationSummary, result.QualitySummary, result.qualityGateDisabled)
		evidence = append(evidence, codingruntime.Evidence{Type: "verified_no_change", Digest: noChangeDigest})
	}
	return codingruntime.ExecutionResult{Status: status, SideEffectState: sideEffects, ErrorCode: codingRuntimeErrorCode(result), ErrorSummary: compactSubAgentErrorSummary(result.Error), Evidence: evidence, FinalDiffGatePassed: finalDiffGatePassed, NoWorkspaceChangeEvidenceDigest: noChangeDigest}
}

// codingQualityGateDisabledNoChangeSource is the host assertion recorded when
// a successful turn leaves the workspace unchanged and the programming quality
// gate is off. It is not derived from the model summary.
const codingQualityGateDisabledNoChangeSource = "coding_quality_gate_disabled"

func codingRuntimeVerifiedNoChangeDigest(exploration, verification, quality string, gateDisabled bool) string {
	source := exploration + "\n" + verification + "\n" + quality
	if gateDisabled {
		source = codingQualityGateDisabledNoChangeSource
	}
	return codingRuntimeDigest(source)
}

// verifiedGUINoChangeResult recognizes a host-accepted unchanged workspace.
// The programming quality gate, when on, requires a passing audit plus a
// concrete inspection or verification fact. When that gate is off, a passed
// turn carries qualityGateDisabled and that host flag is the evidence.
// Model prose such as "already implemented" is never inspected.
func verifiedGUINoChangeResult(result *CodingSubAgentResult) bool {
	if result == nil {
		return false
	}
	if result.qualityGateDisabled {
		return true
	}
	if result.QualityStatus != codingSubAgentQualityPassed {
		return false
	}
	return strings.TrimSpace(result.ExplorationSummary) != "" || strings.TrimSpace(result.VerificationSummary) != ""
}

// codingClosedAttemptStepResult is the step outcome when the ledger refused
// to apply a late callback. The step is interrupted, not failed, and the
// text is the attempt's own record. The stale-callback sentinel is not a
// description of the work.
func codingClosedAttemptStepResult(task *codingruntime.Task, attempt *codingruntime.Attempt) *CodingSubAgentResult {
	summary := "Execution interrupted; read-only recovery probe required"
	if attempt != nil && strings.TrimSpace(attempt.ErrorSummary) != "" {
		summary = attempt.ErrorSummary
	}
	taskID := ""
	if task != nil {
		taskID = task.TaskID
	}
	return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: summary, Error: summary, RuntimeTaskID: taskID}
}

func codingRuntimeDigest(value string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return fmt.Sprintf("sha256:%x", sum[:])
}

func codingRuntimeErrorCode(result *CodingSubAgentResult) string {
	if result == nil || strings.TrimSpace(result.Error) == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(result.Error)), "scope_approval_required:") {
		return "scope_approval_required"
	}
	return "executor_failed"
}

func logCodingWriterAdmissionWait(conflict codingruntime.WriteSetConflict) {
	log.Printf("[coding-runtime] waiting for another writer to finish (%s)", conflict.Reason)
}

func runGUICodingTaskWithLedger(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, projectPath, requestedWork string, approvalGate codingruntime.ApprovalGate, run func() *CodingSubAgentResult) (*CodingSubAgentResult, *codingruntime.Attempt, error) {
	return runGUICodingTaskWithLedgerWithStart(ctx, store, ownerID, workflowID, phaseID, projectPath, requestedWork, approvalGate, nil, run)
}

func runGUICodingTaskWithLedgerWithStart(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, projectPath, requestedWork string, approvalGate codingruntime.ApprovalGate, onStart func(codingruntime.ExecutionRequest), run func() *CodingSubAgentResult) (*CodingSubAgentResult, *codingruntime.Attempt, error) {
	return runGUICodingTaskWithLedgerWithOptions(ctx, store, ownerID, workflowID, phaseID, projectPath, requestedWork, approvalGate, onStart, nil, run)
}

func runGUICodingTaskWithLedgerWithOptions(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, projectPath, requestedWork string, approvalGate codingruntime.ApprovalGate, onStart func(codingruntime.ExecutionRequest), options *guiCodingRuntimeOptions, run func() *CodingSubAgentResult) (*CodingSubAgentResult, *codingruntime.Attempt, error) {
	if store == nil {
		return nil, nil, fmt.Errorf("coding runtime store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" {
		ownerID = "gui:local"
	}
	waitHook := logCodingWriterAdmissionWait
	if options != nil && options.AdmissionWait != nil {
		notify := options.AdmissionWait
		waitHook = func(conflict codingruntime.WriteSetConflict) {
			logCodingWriterAdmissionWait(conflict)
			notify(conflict.Reason)
		}
	}
	// Read-only turns (inquiry, goal planning) do not write, so they do not
	// take a workspace baseline. Probing first would run git status on the
	// working directory before the model starts.
	var workspaceProber codingruntime.WorkspaceProber
	if options == nil || !options.ReadOnly {
		workspaceProber = newGUILocalWorkspaceProber(projectPath)
	}
	runner := codingruntime.Runner{
		Store: store, LeaseOwner: ownerID, LeaseDuration: 15 * time.Minute,
		ApprovalGate: approvalGate, WorkspaceProber: workspaceProber,
		OnAdmissionWait: waitHook,
	}
	adapter := &guiCodingRuntimeAdapter{run: run, onStart: onStart}
	if options != nil {
		adapter.onExecutorCancel = options.OnExecutorCancel
	}
	// GUI's existing quality and isolated-worktree gates support non-Git local
	// projects as well. The stricter final-workspace Git gate is therefore an
	// explicit host policy (currently used by TUI/MaClawSrv), not an implicit
	// behavior change for every established GUI coding session.
	policy := codingruntime.PolicySnapshot{ProjectRoot: projectPath, Mode: "local"}
	if options != nil {
		if root := strings.TrimSpace(options.PolicyProjectRoot); root != "" {
			policy.ProjectRoot = root
		}
		policy.ReadOnly = options.ReadOnly
		policy.WorkspaceIsolated = options.WorkspaceIsolated
		policy.FinalDiffGateRequired = options.RequireFinalDiffGate
		policy.DeferredWorktree = options.DeferredWorktree
		if policy.DeferredWorktree {
			policy.WorkspaceIsolated = true
			policy.FinalDiffGateRequired = true
		}
		policy.FinalWorkspaceGateRequired = options.RequireFinalWorkspaceGate
		if policy.FinalWorkspaceGateRequired && !policy.ReadOnly && len(options.DeclaredWrites) == 0 {
			// A final workspace probe proves that *something* changed, but it
			// cannot establish which scope the writer was admitted for. Reject an
			// explicitly gated unknown write set before an executor can mutate the
			// workspace; callers should derive claims from the task plan (or use
			// the explicit project-root directory claim for dynamic file discovery).
			return nil, nil, fmt.Errorf("GUI final workspace gate requires declared write claims")
		}
		policy.WriteSet.Claims = make([]codingruntime.WriteClaim, 0, len(options.DeclaredWrites))
		for _, path := range options.DeclaredWrites {
			policy.WriteSet.Claims = append(policy.WriteSet.Claims, codingruntime.WriteClaim{Path: path, Directory: strings.HasSuffix(strings.TrimSpace(path), "/") || strings.HasSuffix(strings.TrimSpace(path), `\`)})
		}
		adapter.finalizeWriter = options.FinalizeWriter
	}
	policyDigest, digestErr := codingruntime.PolicyDigest(policy)
	if digestErr != nil {
		return nil, nil, fmt.Errorf("freeze GUI local coding policy: %w", digestErr)
	}
	policy.Digest = policyDigest
	if policy.Mode == "local" && !policy.ReadOnly && policy.FinalWorkspaceGateRequired {
		if err := codingruntime.EnsureLocalGitBaseline(ctx, projectPath); err != nil {
			log.Printf("[coding-runtime] GUI local git baseline init failed for %s: %v", projectPath, err)
		}
	}
	runtimeTask := codingruntime.Task{WorkflowID: workflowID, PhaseID: phaseID, OwnerID: ownerID, ProjectRef: projectPath, Mode: "local", RequestedWork: requestedWork, PolicyDigest: policyDigest}
	if options != nil {
		runtimeTask.TaskID = strings.TrimSpace(options.ExistingTaskID)
	}
	continuation := codingruntime.ContinuationReview{}
	if options != nil {
		continuation.ParentAttemptID = strings.TrimSpace(options.ParentContinuationAttemptID)
	}
	task, attempt, err := runner.RunWithContinuation(ctx, runtimeTask, policy, continuation, adapter)
	if _, waiting := err.(codingruntime.ApprovalRequiredError); waiting {
		return scopeApprovalRequiredCodingSubAgentResult(err.Error()), nil, nil
	}
	if options != nil && strings.TrimSpace(options.ExistingTaskID) != "" && errors.Is(err, codingruntime.ErrLeaseHeld) && task != nil {
		// A second explicit review click raced an already-started fresh parent
		// attempt. Keep the handoff eligible rather than collapsing it into a
		// failed checkpoint that could overwrite the in-flight review's result.
		return &CodingSubAgentResult{
			Status:         TaskExecSkipped,
			Summary:        "Child-result review is already in progress; no second parent attempt was started.",
			Error:          "runtime_child_review_in_progress",
			RuntimeTaskID:  task.TaskID,
			RuntimeHandoff: true,
		}, attempt, nil
	}
	if options != nil && strings.TrimSpace(options.ExistingTaskID) != "" && errors.Is(err, codingruntime.ErrContinuationConsumed) && task != nil {
		return &CodingSubAgentResult{Status: TaskExecSkipped, Summary: "Child-result handoff was already consumed; no parent executor was started.", Error: "runtime_child_review_consumed", RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if options != nil && strings.TrimSpace(options.ExistingTaskID) != "" && errors.Is(err, codingruntime.ErrContinuationRequired) && task != nil {
		return &CodingSubAgentResult{Status: TaskExecSkipped, Summary: "Child results require an explicit review handoff; no parent executor was started.", Error: "runtime_child_review_required", RuntimeTaskID: task.TaskID, RuntimeHandoff: true}, attempt, nil
	}
	if errors.Is(err, codingruntime.ErrStaleAttempt) && task != nil && task.Status == codingruntime.TaskCancelled {
		return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: "Execution cancelled by user; no further tool work will be accepted.", Error: "task_cancelled", RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if errors.Is(err, codingruntime.ErrStaleAttempt) {
		// The sentinel is an audit fact. Publishing it as the step failure
		// makes a discarded callback look like the work failed, and later
		// steps then stop on that sentence.
		return codingClosedAttemptStepResult(task, attempt), attempt, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		runtimeTaskID := ""
		if task != nil {
			runtimeTaskID = task.TaskID
		}
		return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: "Execution cancelled by user; no further tool work will be accepted.", Error: "task_cancelled", RuntimeTaskID: runtimeTaskID}, attempt, nil
	}
	if err != nil {
		return nil, attempt, err
	}
	if task.Status == codingruntime.TaskInterrupted {
		return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: "Execution interrupted; read-only recovery probe required", Error: attempt.ErrorSummary, RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if attempt != nil && attempt.Status == codingruntime.TaskWaitingChild {
		return &CodingSubAgentResult{Status: TaskExecWaitingChild, Summary: "Read-only child tasks were admitted; start a fresh parent attempt to review their bounded results.", RuntimeTaskID: task.TaskID, Children: codingLedgerChildren(store, task.TaskID)}, attempt, nil
	}
	if task.Status == codingruntime.TaskBlocked && attempt != nil && strings.HasPrefix(attempt.ErrorCode, "final_diff_gate") {
		if adapter.result != nil {
			adapter.result.RuntimeTaskID = task.TaskID
			return adapter.result, attempt, nil
		}
		return &CodingSubAgentResult{Status: TaskExecSkipped, Summary: "Final diff/merge gate blocked the isolated writer", Error: attempt.ErrorSummary, RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if adapter.result != nil {
		adapter.result.RuntimeTaskID = task.TaskID
		return adapter.result, attempt, nil
	}
	status := TaskExecFailed
	switch task.Status {
	case codingruntime.TaskCompleted:
		status = TaskExecPassed
	case codingruntime.TaskBlocked:
		status = TaskExecSkipped
	}
	return &CodingSubAgentResult{Status: status, Summary: "Execution ledger attempt: " + attempt.AttemptID, Error: attempt.ErrorSummary, RuntimeTaskID: task.TaskID}, attempt, nil
}

// newGUILocalWorkspaceProber records a compact baseline using only git's
// read-only inspection commands. A non-git directory or unavailable git is a
// recoverable probe failure, not a reason to execute a mutating fallback.
func newGUILocalWorkspaceProber(projectPath string) codingruntime.WorkspaceProber {
	return codingruntime.NewLocalGitWorkspaceProber(projectPath)
}

func openGUICodingRuntimeStore(handler *IMMessageHandler) (codingruntime.Store, func(), error) {
	if handler == nil || handler.app == nil {
		return codingruntime.NewMemoryStore(), func() {}, nil
	}
	store := handler.app.ensureCodingRuntimeStore()
	if store == nil {
		return nil, nil, fmt.Errorf("unable to initialize coding runtime store")
	}
	return store, func() {}, nil
}

func runGUIRemoteCodingTaskWithLedger(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, remoteTarget, projectPath, requestedWork string, workspaceProber codingruntime.WorkspaceProber, run func() *RemoteCodingSubAgentResult) (*RemoteCodingSubAgentResult, *codingruntime.Attempt, error) {
	return runGUIRemoteCodingTaskWithStartAndContinuation(ctx, store, ownerID, workflowID, phaseID, remoteTarget, projectPath, requestedWork, false, workspaceProber, "", "", nil, nil, run)
}

func runGUIRemoteCodingTaskWithLedgerWithStart(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, remoteTarget, projectPath, requestedWork string, workspaceProber codingruntime.WorkspaceProber, onStart func(codingruntime.ExecutionRequest), run func() *RemoteCodingSubAgentResult) (*RemoteCodingSubAgentResult, *codingruntime.Attempt, error) {
	return runGUIRemoteCodingTaskWithStartAndContinuation(ctx, store, ownerID, workflowID, phaseID, remoteTarget, projectPath, requestedWork, false, workspaceProber, "", "", nil, onStart, run)
}

// runGUIRemoteCodingTaskWithLedgerWithStartAndTaskID starts a new attempt of
// an existing task only when the caller has already performed the Runtime's
// explicit recovery/continuation admission.
func runGUIRemoteCodingTaskWithStartAndContinuation(ctx context.Context, store codingruntime.Store, ownerID, workflowID, phaseID, remoteTarget, projectPath, requestedWork string, readOnly bool, workspaceProber codingruntime.WorkspaceProber, existingTaskID, parentContinuationAttemptID string, approvalGate codingruntime.ApprovalGate, onStart func(codingruntime.ExecutionRequest), run func() *RemoteCodingSubAgentResult, executorCancelHooks ...func()) (*RemoteCodingSubAgentResult, *codingruntime.Attempt, error) {
	if store == nil {
		return nil, nil, fmt.Errorf("coding runtime store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" {
		ownerID = "gui:remote"
	}
	adapter := &guiRemoteCodingRuntimeAdapter{run: run, onStart: onStart}
	if len(executorCancelHooks) > 0 {
		adapter.onExecutorCancel = func() {
			for _, hook := range executorCancelHooks {
				if hook != nil {
					hook()
				}
			}
		}
	}
	remoteTarget = strings.TrimSpace(remoteTarget)
	runner := codingruntime.Runner{Store: store, LeaseOwner: ownerID, LeaseDuration: 15 * time.Minute, ApprovalGate: approvalGate, WorkspaceProber: workspaceProber, OnAdmissionWait: logCodingWriterAdmissionWait}
	// Inquiry matches the local workbench: it is read-only and does not need a
	// Git baseline. A new remote directory can have no files and no HEAD yet;
	// that must not block a status check. Writers keep the baseline gate.
	policy := codingruntime.PolicySnapshot{ProjectRoot: projectPath, RemoteTarget: remoteTarget, Mode: "remote", ReadOnly: readOnly, FinalWorkspaceGateRequired: workspaceProber != nil && !readOnly}
	policyDigest, digestErr := codingruntime.PolicyDigest(policy)
	if digestErr != nil {
		return nil, nil, fmt.Errorf("freeze GUI remote coding policy: %w", digestErr)
	}
	policy.Digest = policyDigest
	task, attempt, err := runner.RunWithContinuation(ctx, codingruntime.Task{TaskID: strings.TrimSpace(existingTaskID), WorkflowID: workflowID, PhaseID: phaseID, OwnerID: ownerID, ProjectRef: projectPath, Mode: "remote", RequestedWork: requestedWork, PolicyDigest: policyDigest}, policy, codingruntime.ContinuationReview{ParentAttemptID: strings.TrimSpace(parentContinuationAttemptID)}, adapter)
	if strings.TrimSpace(existingTaskID) != "" && errors.Is(err, codingruntime.ErrLeaseHeld) && task != nil {
		return &RemoteCodingSubAgentResult{
			Status:         "skipped",
			Summary:        "Child-result review is already in progress; no second remote parent attempt was started.",
			Error:          "runtime_child_review_in_progress",
			RuntimeTaskID:  task.TaskID,
			RuntimeHandoff: true,
		}, attempt, nil
	}
	if strings.TrimSpace(existingTaskID) != "" && errors.Is(err, codingruntime.ErrContinuationConsumed) && task != nil {
		return &RemoteCodingSubAgentResult{Status: "skipped", Summary: "Child-result handoff was already consumed; no remote parent executor was started.", Error: "runtime_child_review_consumed", RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if strings.TrimSpace(existingTaskID) != "" && errors.Is(err, codingruntime.ErrContinuationRequired) && task != nil {
		return &RemoteCodingSubAgentResult{Status: "skipped", Summary: "Child results require an explicit review handoff; no remote parent executor was started.", Error: "runtime_child_review_required", RuntimeTaskID: task.TaskID, RuntimeHandoff: true}, attempt, nil
	}
	if errors.Is(err, codingruntime.ErrStaleAttempt) && task != nil && task.Status == codingruntime.TaskCancelled {
		return &RemoteCodingSubAgentResult{Status: "cancelled", Summary: "Execution cancelled by user; no further remote tool work will be accepted.", Error: "task_cancelled", RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if errors.Is(err, codingruntime.ErrStaleAttempt) {
		closed := codingClosedAttemptStepResult(task, attempt)
		return &RemoteCodingSubAgentResult{Status: "interrupted", Summary: closed.Summary, Error: closed.Error, RuntimeTaskID: closed.RuntimeTaskID}, attempt, nil
	}
	if _, waiting := err.(codingruntime.ApprovalRequiredError); waiting && task != nil {
		return &RemoteCodingSubAgentResult{
			Status:        "waiting_approval",
			Summary:       "Coding task was not started because required scope approval was not granted.",
			Error:         "scope_approval_required: " + err.Error(),
			RuntimeTaskID: task.TaskID,
		}, nil, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		runtimeTaskID := ""
		if task != nil {
			runtimeTaskID = task.TaskID
		}
		return &RemoteCodingSubAgentResult{Status: "cancelled", Summary: "Execution cancelled by user; no further remote tool work will be accepted.", Error: "task_cancelled", RuntimeTaskID: runtimeTaskID}, attempt, nil
	}
	if err != nil {
		return nil, attempt, err
	}
	if task.Status == codingruntime.TaskInterrupted {
		return &RemoteCodingSubAgentResult{Status: "interrupted", Summary: "Execution interrupted; read-only recovery probe required", Error: attempt.ErrorSummary, RuntimeTaskID: task.TaskID}, attempt, nil
	}
	if attempt != nil && attempt.Status == codingruntime.TaskWaitingChild {
		return &RemoteCodingSubAgentResult{Status: "waiting_child", Summary: "Read-only child tasks were admitted; start a fresh parent attempt after their bounded results are delivered.", RuntimeTaskID: task.TaskID, Children: codingLedgerChildren(store, task.TaskID)}, attempt, nil
	}
	if adapter.result != nil {
		adapter.result.RuntimeTaskID = task.TaskID
		return adapter.result, attempt, nil
	}
	status := "failed"
	if task.Status == codingruntime.TaskCompleted {
		status = "success"
	}
	return &RemoteCodingSubAgentResult{Status: status, Summary: "Execution ledger attempt: " + attempt.AttemptID, Error: attempt.ErrorSummary, RuntimeTaskID: task.TaskID}, attempt, nil
}

func remoteCodingRuntimeErrorCode(result *RemoteCodingSubAgentResult) string {
	if result == nil || strings.TrimSpace(result.Error) == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(result.Error), "cancel") {
		return "cancelled_or_interrupted"
	}
	return "remote_executor_failed"
}
