package codingruntime

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type executorFunc func(context.Context, ExecutionRequest) ExecutionResult

func (f executorFunc) Execute(ctx context.Context, request ExecutionRequest) ExecutionResult {
	return f(ctx, request)
}

func TestCancelLiveCodingAttemptsTreatsWindowsCaseOnlyPathAsSameLedger(t *testing.T) {
	ledgerPath := filepath.Join(t.TempDir(), "coding_runtime.db")
	alternateCasePath := strings.ToUpper(ledgerPath)
	if alternateCasePath == ledgerPath {
		t.Skip("test path has no case-sensitive characters")
	}
	cancelled := false
	token := new(int)
	localLiveAttemptCancels.Store(token, liveCodingAttemptCancel{
		sqlitePath: ledgerPath,
		cancel: func() {
			cancelled = true
		},
	})
	defer localLiveAttemptCancels.Delete(token)

	got := CancelLiveCodingAttemptsOutsideSQLiteStorePath(alternateCasePath)
	if runtime.GOOS == "windows" {
		if got != 0 || cancelled {
			t.Fatalf("case-only path cancelled replacement attempt: count=%d cancelled=%v", got, cancelled)
		}
		if !WaitLiveCodingAttemptsOutsideSQLiteStorePath(alternateCasePath, 20*time.Millisecond) {
			t.Fatal("case-only path made replacement attempt look outside its own ledger while waiting")
		}
		return
	}
	if got != 1 || !cancelled {
		t.Fatalf("case-sensitive path should remain outside replacement ledger: count=%d cancelled=%v", got, cancelled)
	}
	if WaitLiveCodingAttemptsOutsideSQLiteStorePath(alternateCasePath, 20*time.Millisecond) {
		t.Fatal("case-sensitive path should remain a live outside-ledger attempt while waiting")
	}
}

func TestCancelLiveCodingAttemptsCancelsRunnerContext(t *testing.T) {
	store := NewMemoryStore()
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Minute}
	started := make(chan struct{})
	type outcome struct {
		task *Task
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		task, _, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, executorFunc(func(ctx context.Context, _ ExecutionRequest) ExecutionResult {
			close(started)
			<-ctx.Done()
			return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
		}))
		done <- outcome{task: task, err: err}
	}()
	<-started
	if cancelled := CancelLiveCodingAttempts(); cancelled != 1 {
		t.Fatalf("cancelled live attempts = %d, want 1", cancelled)
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.task == nil || result.task.Status != TaskInterrupted {
		t.Fatalf("task=%+v, want interrupted", result.task)
	}
}

func TestSQLiteStoreCloseCancelsRegisteredRunner(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Minute}
	started := make(chan struct{})
	cancelled := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, executorFunc(func(ctx context.Context, _ ExecutionRequest) ExecutionResult {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return ExecutionResult{Status: TaskInterrupted, SideEffectState: SideEffectUncertain}
		}))
	}()
	<-started
	if err := store.Close(); err != nil {
		t.Fatalf("close sqlite store: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("sqlite store close did not cancel the registered runner context")
	}
	<-done
}

func TestRetiredSQLiteStoreFencesNewRunner(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task, err := store.CreateTask(Task{ProjectRef: "repo", Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(task.TaskID, "owner", time.Minute, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	store.RetireForReplacement()
	if _, err = store.RegisterSemanticTaskAnchor(SemanticTaskAnchor{RuntimeTaskID: task.TaskID, RuntimeAttemptID: attempt.AttemptID, TenantID: "tenant", PrincipalID: "principal", SessionID: "session", RootTaskID: "root", TurnID: "turn"}); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired anchor registration err=%v, want ErrStoreRetired", err)
	}
	if err = store.RenewAttemptLease(attempt.AttemptID, "owner", time.Minute, time.Now().UTC()); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired lease renewal err=%v, want ErrStoreRetired", err)
	}
	if _, err = store.AppendEvent(attempt.AttemptID, "owner", "post_retire", "digest", time.Now().UTC()); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired event append err=%v, want ErrStoreRetired", err)
	}
	if _, err = store.FinishAttempt(attempt.AttemptID, "owner", FinishInput{Status: TaskCompleted, SideEffectState: SideEffectConfirmed, EvidenceDigest: "evidence", ExpectedVersion: attempt.Version}, time.Now().UTC()); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired finish err=%v, want ErrStoreRetired", err)
	}
	if _, err = store.ExpireLeases(time.Now().UTC()); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired lease sweep err=%v, want ErrStoreRetired", err)
	}
	if _, err = store.InterruptAbandonedRuns(time.Now().UTC()); !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("retired restart reconciliation err=%v, want ErrStoreRetired", err)
	}
	stored, err := store.GetAttempt(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != TaskRunning {
		t.Fatalf("retired finish changed attempt status to %q", stored.Status)
	}
	called := false
	_, _, err = (Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Minute}).Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		called = true
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if !errors.Is(err, ErrStoreRetired) {
		t.Fatalf("err=%v, want ErrStoreRetired", err)
	}
	if called {
		t.Fatal("retired store still invoked an executor")
	}
}

func TestCancelLiveCodingAttemptsOutsideSQLiteStorePathSparesReplacementLedger(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Minute}
	started := make(chan struct{})
	runnerCtx := make(chan context.Context, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, executorFunc(func(ctx context.Context, _ ExecutionRequest) ExecutionResult {
			runnerCtx <- ctx
			close(started)
			<-ctx.Done()
			return ExecutionResult{Status: TaskInterrupted, SideEffectState: SideEffectUncertain}
		}))
	}()
	<-started
	ctx := <-runnerCtx
	if cancelled := CancelLiveCodingAttemptsOutsideSQLiteStorePath(store.path); cancelled != 0 {
		t.Fatalf("replacement-ledger cancellations=%d, want 0", cancelled)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("replacement-ledger runner context was cancelled: %v", err)
	}
	if cancelled := CancelLiveCodingAttempts(); cancelled != 1 {
		t.Fatalf("cleanup cancellations=%d, want 1", cancelled)
	}
	<-done
}

type approvalGateFunc func(Task, PolicySnapshot) error

func (f approvalGateFunc) Check(task Task, policy PolicySnapshot) error { return f(task, policy) }

func TestRunnerPersistsBoundedEvidenceAndTerminalResult(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 10, 1, 2, 3, 0, time.UTC)
	runner := Runner{Store: store, LeaseOwner: "gui:test", Now: func() time.Time { return now }}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", RequestedWork: "fix"}, PolicySnapshot{Digest: "policy"}, executorFunc(func(ctx context.Context, request ExecutionRequest) ExecutionResult {
		if request.Attempt.AttemptNo != 1 || request.Attempt.Status != TaskRunning {
			t.Fatalf("request=%+v", request)
		}
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed, Evidence: []Evidence{{Type: "verification", Digest: "sha256:test"}}}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != TaskCompleted || attempt.Status != TaskCompleted {
		t.Fatalf("task=%+v attempt=%+v", task, attempt)
	}
}

func TestRunnerCancellationNeverCommitsAutomaticRetrySafeResult(t *testing.T) {
	store := NewMemoryStore()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := Runner{Store: store, LeaseOwner: "tui:test"}
	_, attempt, err := runner.Run(ctx, Task{}, PolicySnapshot{}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status != TaskInterrupted || attempt.SideEffectState != SideEffectUncertain {
		t.Fatalf("attempt=%+v", attempt)
	}
}

func TestRunnerApprovalGateDoesNotStartExecutor(t *testing.T) {
	store := NewMemoryStore()
	calls := 0
	runner := Runner{Store: store, LeaseOwner: "gui:test", ApprovalGate: approvalGateFunc(func(Task, PolicySnapshot) error {
		return ApprovalRequiredError{Summary: "external project path"}
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo"}, PolicySnapshot{}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{}
	}))
	if err == nil || attempt != nil || task.Status != TaskWaitingApproval || calls != 0 {
		t.Fatalf("task=%+v attempt=%+v err=%v calls=%d", task, attempt, err, calls)
	}
}

func TestRunnerRejectsChangedPolicyForExistingTask(t *testing.T) {
	store := NewMemoryStore()
	_, err := store.CreateTask(Task{TaskID: "stable-task", ProjectRef: "repo", PolicyDigest: "policy-a"})
	if err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store, LeaseOwner: "gui:test"}
	_, attempt, err := runner.Run(context.Background(), Task{TaskID: "stable-task"}, PolicySnapshot{Digest: "policy-b"}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		t.Fatal("executor must not run under a changed policy")
		return ExecutionResult{}
	}))
	if err != ErrPolicyMismatch || attempt != nil {
		t.Fatalf("attempt=%+v err=%v", attempt, err)
	}
}

func TestRunnerContinuationCannotCreateUnknownOrNewTask(t *testing.T) {
	store := NewMemoryStore()
	runner := Runner{Store: store, LeaseOwner: "review"}
	calls := 0
	executor := executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{Status: TaskCompleted}
	})
	if task, attempt, err := runner.RunWithContinuation(context.Background(), Task{TaskID: "unknown-parent"}, PolicySnapshot{}, ContinuationReview{ParentAttemptID: "waiting-parent-attempt"}, executor); !errors.Is(err, ErrNotFound) || task != nil || attempt != nil {
		t.Fatalf("unknown continuation task=%#v attempt=%#v err=%v", task, attempt, err)
	}
	if task, attempt, err := runner.RunWithContinuation(context.Background(), Task{ProjectRef: "repo"}, PolicySnapshot{}, ContinuationReview{ParentAttemptID: "waiting-parent-attempt"}, executor); !errors.Is(err, ErrInvalidTransition) || task != nil || attempt != nil {
		t.Fatalf("new continuation task=%#v attempt=%#v err=%v", task, attempt, err)
	}
	if calls != 0 {
		t.Fatalf("executor calls=%d", calls)
	}
	if _, err := store.GetTask("unknown-parent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown task was persisted: %v", err)
	}
	if attempts, err := store.ListRecoveryCandidates(); err != nil || len(attempts) != 0 {
		t.Fatalf("unexpected persisted continuation state attempts=%#v err=%v", attempts, err)
	}
}

func TestRunnerRejectsChangedFrozenWritePolicyEvenWhenDigestIsReused(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 10, 4, 0, 0, 0, time.UTC)
	const legacyDigest = "host-supplied-legacy-digest"
	task, err := store.CreateTask(Task{TaskID: "stable-write-task", ProjectRef: "repo", Mode: "local", PolicyDigest: legacyDigest})
	if err != nil {
		t.Fatal(err)
	}
	firstPolicy := PolicySnapshot{
		Digest: legacyDigest, ProjectRoot: "repo", Mode: "local",
		WorkspaceIsolated: true, FinalDiffGateRequired: true,
		WriteSet: WriteSet{Claims: []WriteClaim{{Path: "internal/auth.go"}}},
	}
	first, err := store.StartAttempt(task.TaskID, "old", time.Minute, firstPolicy, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishAttempt(first.AttemptID, "old", FinishInput{Status: TaskInterrupted, SideEffectState: SideEffectUncertain}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkTaskReadyForRecovery(task.TaskID, now); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Store: store, LeaseOwner: "new", Now: func() time.Time { return now.Add(time.Second) }}
	_, attempt, err := runner.Run(context.Background(), Task{TaskID: task.TaskID}, PolicySnapshot{
		Digest: legacyDigest, ProjectRoot: "repo", Mode: "local",
		WorkspaceIsolated: true, FinalDiffGateRequired: true,
		WriteSet: WriteSet{Claims: []WriteClaim{{Path: "internal/billing.go"}}},
	}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		t.Fatal("executor must not run under a changed write declaration")
		return ExecutionResult{}
	}))
	if err != ErrPolicyMismatch || attempt != nil {
		t.Fatalf("attempt=%+v err=%v", attempt, err)
	}
}

func TestRunnerCapturesReadOnlyWorkspaceBaselineBeforeExecutor(t *testing.T) {
	store := NewMemoryStore()
	proberCalls := 0
	runner := Runner{
		Store: store, LeaseOwner: "gui:test",
		WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
			proberCalls++
			return &WorkspaceProbe{ProjectRef: "repo", Head: "abc", StatusHash: "clean"}, nil
		}),
	}
	_, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo"}, PolicySnapshot{}, executorFunc(func(_ context.Context, request ExecutionRequest) ExecutionResult {
		if request.Attempt.WorkspaceBefore == nil || request.Attempt.WorkspaceBefore.Head != "abc" {
			t.Fatalf("executor did not receive baseline: %#v", request.Attempt.WorkspaceBefore)
		}
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	// Completed attempts capture both the recovery baseline and a final
	// read-only observation. The final probe remains useful even when the
	// host did not opt into the strict final-workspace completion gate.
	if err != nil || proberCalls != 2 || attempt.WorkspaceBefore == nil || attempt.WorkspaceAfter == nil {
		t.Fatalf("attempt=%#v proberCalls=%d err=%v", attempt, proberCalls, err)
	}
}

func TestRunnerBlocksGatedWriterBeforeExecutorWhenBaselineProbeFails(t *testing.T) {
	store := NewMemoryStore()
	calls := 0
	runner := Runner{
		Store: store, LeaseOwner: "gated-writer",
		WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
			return nil, errors.New("git is unavailable")
		}),
	}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{
		ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true,
	}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("executor calls=%d; gated writer must not execute without baseline", calls)
	}
	if task == nil || task.Status != TaskBlocked || attempt == nil || attempt.Status != TaskBlocked || attempt.ErrorCode != "workspace_before_probe_failed" || !strings.Contains(attempt.ErrorSummary, "git is unavailable") {
		t.Fatalf("task=%+v attempt=%+v", task, attempt)
	}
	events, err := store.ListEvents(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	seenFailure, seenBlock := false, false
	for _, event := range events {
		seenFailure = seenFailure || event.Type == "workspace_before_probe_failed"
		seenBlock = seenBlock || event.Type == "workspace_gate_blocked"
	}
	if !seenFailure || !seenBlock {
		t.Fatalf("events=%+v; missing baseline failure/block audit", events)
	}
}

func TestRunnerCancelledContextNeverBlocksGatedWriterOnBaselineProbe(t *testing.T) {
	// The pre-execution workspace gate exists to stop mutating execution
	// without a baseline. A cancelled context never executes anything, so the
	// gate must not turn the attempt into blocked-before-probe: the ordinary
	// cancelled-context mapping (interrupted/uncertain) owns the terminal
	// state, and the probe failure remains bounded audit evidence only.
	store := NewMemoryStore()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	runner := Runner{
		Store: store, LeaseOwner: "gated-writer",
		WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
			return nil, errors.New("probe fails instantly under a cancelled context")
		}),
	}
	task, attempt, err := runner.Run(ctx, Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{
		ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true,
	}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if task == nil || task.Status != TaskInterrupted || attempt == nil || attempt.Status != TaskInterrupted || attempt.SideEffectState != SideEffectUncertain {
		t.Fatalf("cancelled attempt must stay interrupted/uncertain: task=%+v attempt=%+v", task, attempt)
	}
	if calls != 1 {
		t.Fatalf("executor calls=%d; a cancelled context still reaches the executor and its result is overridden", calls)
	}
	events, err := store.ListEvents(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	seenFailure, seenBlock := false, false
	for _, event := range events {
		seenFailure = seenFailure || event.Type == "workspace_before_probe_failed"
		seenBlock = seenBlock || event.Type == "workspace_gate_blocked"
	}
	if !seenFailure || seenBlock {
		t.Fatalf("events=%+v; cancelled context must keep the probe audit but never the block", events)
	}
}

func TestRunnerCancelDuringBaselineProbeDoesNotBlock(t *testing.T) {
	store := NewMemoryStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	runner := Runner{
		Store: store, LeaseOwner: "gated-writer",
		WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
			cancel()
			return nil, errors.New("read-only git status: timed out")
		}),
	}
	task, attempt, err := runner.Run(ctx, Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{
		ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true,
	}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if task == nil || task.Status != TaskInterrupted || attempt == nil || attempt.Status != TaskInterrupted || attempt.ErrorCode == "workspace_before_probe_failed" {
		t.Fatalf("cancel during the probe must not block the turn: task=%+v attempt=%+v", task, attempt)
	}
	if calls != 1 {
		t.Fatalf("executor calls=%d; cancellation still reaches the executor and its result is overridden", calls)
	}
}

func TestRunnerBlocksGatedWriterBeforeExecutorWithoutWorkspaceProber(t *testing.T) {
	store := NewMemoryStore()
	calls := 0
	runner := Runner{Store: store, LeaseOwner: "gated-writer"}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{
		ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true,
	}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		calls++
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("executor calls=%d; gated writer must not execute without a prober", calls)
	}
	if task == nil || task.Status != TaskBlocked || attempt == nil || attempt.Status != TaskBlocked || attempt.ErrorCode != "workspace_probe_unavailable" {
		t.Fatalf("task=%+v attempt=%+v", task, attempt)
	}
}

func TestRunnerDoesNotOverwriteParentAfterChildAdmission(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)
	runner := Runner{Store: store, LeaseOwner: "gui:parent", Now: func() time.Time { return now }}
	service := ChildTaskService{Store: store, Now: func() time.Time { return now }}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local"}, executorFunc(func(_ context.Context, request ExecutionRequest) ExecutionResult {
		if _, err := service.AdmitReadOnlyChild(request.Attempt.AttemptID, "gui:parent", ChildTaskSpec{Name: "inspect", RequestedWork: "inspect", ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local", ReadOnly: true}); err != nil {
			t.Fatal(err)
		}
		// The host may naturally return its normal loop result after child
		// admission; Runner must preserve waiting_child instead.
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
	}))
	if err != nil || task.Status != TaskWaitingChild || attempt.Status != TaskWaitingChild || !attempt.LeaseUntil.IsZero() {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerFinalWorkspaceGateRequiresChangedReadOnlyProbe(t *testing.T) {
	store := NewMemoryStore()
	probes := []*WorkspaceProbe{
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
	}
	runner := Runner{Store: store, LeaseOwner: "tui:test", WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
		probe := probes[0]
		probes = probes[1:]
		return probe, nil
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectObserved}
	}))
	if err != nil || task.Status != TaskBlocked || attempt.Status != TaskBlocked || attempt.ErrorCode != "final_workspace_unchanged" || attempt.WorkspaceAfter == nil {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerFinalWorkspaceGateAcceptsHostFileActivityWhenPorcelainUnchanged(t *testing.T) {
	store := NewMemoryStore()
	probes := []*WorkspaceProbe{
		{ProjectRef: "/home/prj8", Head: "abc", StatusHash: "untracked"},
		{ProjectRef: "/home/prj8", Head: "abc", StatusHash: "untracked"},
	}
	runner := Runner{Store: store, LeaseOwner: "gui:test", WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
		probe := probes[0]
		probes = probes[1:]
		return probe, nil
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "/home/prj8", Mode: "remote"}, PolicySnapshot{ProjectRoot: "/home/prj8", Mode: "remote", RemoteTarget: "sha256:host", FinalWorkspaceGateRequired: true}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{
			Status:          TaskCompleted,
			SideEffectState: SideEffectConfirmed,
			Evidence:        []Evidence{{Type: "remote_file_activity", Digest: "sha256:edited-untracked"}},
		}
	}))
	if err != nil || task.Status != TaskCompleted || attempt.Status != TaskCompleted || attempt.ErrorCode != "" {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerFinalWorkspaceGateAcceptsChangedReadOnlyProbe(t *testing.T) {
	store := NewMemoryStore()
	probes := []*WorkspaceProbe{
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
		{ProjectRef: "repo", Head: "abc", StatusHash: "dirty"},
	}
	runner := Runner{Store: store, LeaseOwner: "srv:test", WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
		probe := probes[0]
		probes = probes[1:]
		return probe, nil
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectObserved}
	}))
	if err != nil || task.Status != TaskCompleted || attempt.Status != TaskCompleted || attempt.WorkspaceAfter == nil {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerFinalWorkspaceGateAcceptsExplicitVerifiedNoChangeEvidence(t *testing.T) {
	store := NewMemoryStore()
	probes := []*WorkspaceProbe{
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
	}
	runner := Runner{Store: store, LeaseOwner: "gui:test", WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
		probe := probes[0]
		probes = probes[1:]
		return probe, nil
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{
			Status:                          TaskCompleted,
			SideEffectState:                 SideEffectNone,
			NoWorkspaceChangeEvidenceDigest: "sha256:verified-no-change",
			Evidence:                        []Evidence{{Type: "verified_no_change", Digest: "sha256:verified-no-change"}},
		}
	}))
	if err != nil || task.Status != TaskCompleted || attempt.Status != TaskCompleted || attempt.WorkspaceAfter == nil {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerFinalWorkspaceGateRejectsUnpairedNoChangeDigest(t *testing.T) {
	store := NewMemoryStore()
	probes := []*WorkspaceProbe{
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
		{ProjectRef: "repo", Head: "abc", StatusHash: "clean"},
	}
	runner := Runner{Store: store, LeaseOwner: "host:test", WorkspaceProber: WorkspaceProberFunc(func(context.Context, Task, Attempt) (*WorkspaceProbe, error) {
		probe := probes[0]
		probes = probes[1:]
		return probe, nil
	})}
	task, attempt, err := runner.Run(context.Background(), Task{ProjectRef: "repo", Mode: "local"}, PolicySnapshot{ProjectRoot: "repo", Mode: "local", FinalWorkspaceGateRequired: true}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectNone, NoWorkspaceChangeEvidenceDigest: "sha256:unpaired"}
	}))
	if err != nil || task.Status != TaskBlocked || attempt.Status != TaskBlocked || attempt.ErrorCode != "verified_no_change_evidence_missing" {
		t.Fatalf("task=%#v attempt=%#v err=%v", task, attempt, err)
	}
}

func TestRunnerDiscardsLateExecutorResultAfterAttemptWasClosed(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var (
		gotTask    *Task
		gotAttempt *Attempt
		gotErr     error
	)
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Hour, Now: func() time.Time { return now }}
	go func() {
		gotTask, gotAttempt, gotErr = runner.Run(context.Background(), Task{TaskID: "late-callback"}, PolicySnapshot{}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
			close(started)
			<-release
			return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
		}))
		close(done)
	}()
	<-started
	attempts, err := store.ListAttempts("late-callback")
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts=%+v err=%v", attempts, err)
	}
	if _, err := store.FinishAttempt(attempts[0].AttemptID, "owner", FinishInput{Status: TaskInterrupted, SideEffectState: SideEffectUncertain}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkTaskReadyForRecovery("late-callback", now); err != nil {
		t.Fatal(err)
	}
	newAttempt, err := store.StartAttempt("late-callback", "new-owner", time.Hour, PolicySnapshot{}, now)
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if !errors.Is(gotErr, ErrStaleAttempt) || gotAttempt == nil || gotAttempt.Status != TaskInterrupted || gotTask == nil || gotTask.Status != TaskRunning {
		t.Fatalf("result task=%#v attempt=%#v err=%v", gotTask, gotAttempt, gotErr)
	}
	if current, err := store.GetAttempt(newAttempt.AttemptID); err != nil || current.Status != TaskRunning {
		t.Fatalf("new attempt=%#v err=%v", current, err)
	}
	events, err := store.ListEvents(attempts[0].AttemptID)
	if err != nil || len(events) != 2 || events[1].Type != "stale_callback_discarded" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestRunnerAdoptsTheLiveWritersResultAfterItsOwnInterrupt(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var (
		gotTask    *Task
		gotAttempt *Attempt
		gotErr     error
	)
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Hour, Now: func() time.Time { return now }}
	go func() {
		gotTask, gotAttempt, gotErr = runner.Run(context.Background(), Task{TaskID: "adopt-own"}, PolicySnapshot{}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
			close(started)
			<-release
			return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
		}))
		close(done)
	}()
	<-started
	attempts, err := store.ListAttempts("adopt-own")
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts=%+v err=%v", attempts, err)
	}
	if _, err := store.FinishAttempt(attempts[0].AttemptID, "owner", FinishInput{Status: TaskInterrupted, SideEffectState: SideEffectUncertain}, now); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if gotErr != nil || gotTask == nil || gotTask.Status != TaskCompleted || gotAttempt == nil || gotAttempt.Status != TaskCompleted {
		t.Fatalf("task=%#v attempt=%#v err=%v", gotTask, gotAttempt, gotErr)
	}
	events, err := store.ListEvents(attempts[0].AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	adopted := false
	terminal := false
	for _, event := range events {
		if event.Type == "stale_callback_discarded" {
			t.Fatalf("live writer was discarded: %+v", events)
		}
		if event.Type == "writer_result_adopted" {
			adopted = true
		}
		if event.Type == "attempt_terminal_completed" {
			terminal = true
		}
	}
	if !adopted || !terminal {
		t.Fatalf("events=%+v, want writer_result_adopted and attempt_terminal_completed", events)
	}
}

func TestRunnerDiscardsLateExecutorResultAfterExplicitCancellation(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 8, 11, 11, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var gotErr error
	runner := Runner{Store: store, LeaseOwner: "owner", LeaseDuration: time.Hour, Now: func() time.Time { return now }}
	go func() {
		_, _, gotErr = runner.Run(context.Background(), Task{TaskID: "cancel-late"}, PolicySnapshot{}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
			close(started)
			<-release
			return ExecutionResult{Status: TaskCompleted, SideEffectState: SideEffectConfirmed}
		}))
		close(done)
	}()
	<-started
	if _, err := store.CancelTask("cancel-late", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if !errors.Is(gotErr, ErrStaleAttempt) {
		t.Fatalf("runner error=%v, want stale callback", gotErr)
	}
	task, err := store.GetTask("cancel-late")
	if err != nil || task.Status != TaskCancelled {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	attempts, err := store.ListAttempts("cancel-late")
	if err != nil || len(attempts) != 1 || attempts[0].Status != TaskCancelled {
		t.Fatalf("attempts=%+v err=%v", attempts, err)
	}
	events, err := store.ListEvents(attempts[0].AttemptID)
	if err != nil || len(events) != 3 || events[0].Type != "attempt_started" || events[1].Type != "task_cancelled" || events[2].Type != "stale_callback_discarded" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestRunnerSecondTaskWaitsForSameDirectoryWriter(t *testing.T) {
	store := NewMemoryStore()
	root := `D:\shared`
	hold := make(chan struct{})
	started := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		_, _, err := (Runner{Store: store, LeaseOwner: "holder", LeaseDuration: time.Minute}).Run(context.Background(), Task{ProjectRef: root, Mode: "local"}, PolicySnapshot{ProjectRoot: root, Mode: "local"}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
			close(started)
			<-hold
			return ExecutionResult{Status: TaskCompleted}
		}))
		holderDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("holder did not start")
	}
	waited := make(chan struct{})
	waiterDone := make(chan error, 1)
	go func() {
		_, _, err := (Runner{
			Store: store, LeaseOwner: "waiter", LeaseDuration: time.Minute,
			OnAdmissionWait: func(WriteSetConflict) { close(waited) },
		}).Run(context.Background(), Task{ProjectRef: root, Mode: "local"}, PolicySnapshot{ProjectRoot: root, Mode: "local"}, executorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
			return ExecutionResult{Status: TaskCompleted}
		}))
		waiterDone <- err
	}()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not queue behind the live writer")
	}
	select {
	case err := <-waiterDone:
		t.Fatalf("waiter finished while the directory was still held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(hold)
	select {
	case err := <-waiterDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not run after the directory writer finished")
	}
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
}

func TestRenewedLeaseKeepsDirectoryClaimPastOriginalDeadline(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 10, 13, 5, 38, 0, 0, time.UTC)
	root := `D:\shared`
	first, err := store.CreateTask(Task{ProjectRef: root, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateTask(Task{ProjectRef: root, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	policy := PolicySnapshot{ProjectRoot: root, Mode: "local"}
	attempt, err := store.StartAttempt(first.TaskID, "holder", time.Minute, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RenewAttemptLease(attempt.AttemptID, "holder", time.Minute, now.Add(50*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.StartAttempt(second.TaskID, "waiter", time.Minute, policy, now.Add(90*time.Second)); err != nil {
		t.Fatalf("renewed local writer blocked the shared tree: %v", err)
	}
}

func TestExpiredRunningWriterDoesNotBlockWithoutLocalExecutor(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 10, 13, 5, 38, 0, 0, time.UTC)
	root := `D:\shared`
	first, err := store.CreateTask(Task{ProjectRef: root, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateTask(Task{ProjectRef: root, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	third, err := store.CreateTask(Task{ProjectRef: root, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	policy := PolicySnapshot{ProjectRoot: root, Mode: "local"}
	attempt, err := store.StartAttempt(first.TaskID, "holder", time.Minute, policy, now)
	if err != nil {
		t.Fatal(err)
	}
	markLocalLiveWriter(attempt.AttemptID)
	t.Cleanup(func() { unmarkLocalLiveWriter(attempt.AttemptID) })
	if _, err := store.StartAttempt(second.TaskID, "waiter", time.Minute, policy, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("local writer was blocked on a shared tree: %v", err)
	}
	held, err := store.GetTask(first.TaskID)
	if err != nil || held.Status != TaskRunning {
		t.Fatalf("local executor was interrupted while still running: %+v %v", held, err)
	}
	unmarkLocalLiveWriter(attempt.AttemptID)
	if _, err := store.StartAttempt(third.TaskID, "next", time.Minute, policy, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("dead expired writer still locked the directory: %v", err)
	}
	leaseEnd := now.Add(time.Minute)
	closed, err := store.GetTask(first.TaskID)
	if err != nil || closed.Status != TaskInterrupted || !closed.UpdatedAt.Equal(leaseEnd) {
		t.Fatalf("dead writer task=%+v err=%v, want interrupted at %s", closed, err, leaseEnd)
	}
	attempts, err := store.ListAttempts(first.TaskID)
	if err != nil || len(attempts) != 1 || attempts[0].Status != TaskInterrupted || !attempts[0].FinishedAt.Equal(leaseEnd) || !attempts[0].LeaseUntil.IsZero() {
		t.Fatalf("dead writer attempt=%+v err=%v", attempts, err)
	}
}
