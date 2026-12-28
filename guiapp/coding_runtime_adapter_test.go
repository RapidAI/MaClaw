package guiapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
)

func TestDefaultGUICodingRuntimeOptionsDeclareWriterScope(t *testing.T) {
	root := t.TempDir()
	options := defaultGUICodingRuntimeOptions(&TaskItem{
		RequestKind: codingRequestImplementation,
		Files:       []string{"src/main.go"},
	}, root)
	if options == nil || options.ReadOnly || !options.RequireFinalWorkspaceGate {
		t.Fatalf("writer options=%+v", options)
	}
	if len(options.DeclaredWrites) != 1 || options.DeclaredWrites[0] != "src/main.go" {
		t.Fatalf("declared writes=%#v", options.DeclaredWrites)
	}
	inquiry := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestInquiry}, root)
	if inquiry == nil || !inquiry.ReadOnly || inquiry.RequireFinalWorkspaceGate || len(inquiry.DeclaredWrites) != 0 {
		t.Fatalf("inquiry options=%+v", inquiry)
	}
	plan := defaultGUICodingRuntimeOptions(&TaskItem{
		Description: "[系统续接][plan] 先理解并分解目标，不要实现。\n\n目标：开发一个贪吃蛇游戏\n\n本轮只做规划：\n1. 复述。\n2. 分解。\n",
	}, root)
	if plan == nil || !plan.ReadOnly || plan.RequireFinalWorkspaceGate || len(plan.DeclaredWrites) != 0 {
		t.Fatalf("goal plan options=%+v", plan)
	}
	execute := defaultGUICodingRuntimeOptions(&TaskItem{
		Title:       "使用macmini作为测试环境，优化neon指令及metalGPU指令推理性能。",
		Description: "[系统续接][execute] 按步骤执行目标：优化neon指令及metalGPU指令推理性能。\n\n本轮只能提交步骤 1：确认优化边界。",
		RequestKind: codingRequestImplementation,
	}, root)
	if execute == nil || execute.ReadOnly || execute.RequireFinalWorkspaceGate || len(execute.DeclaredWrites) != 1 {
		t.Fatalf("goal execute options=%+v", execute)
	}
	rootClaim := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestImplementation}, root)
	if rootClaim == nil || len(rootClaim.DeclaredWrites) != 1 || !strings.HasSuffix(rootClaim.DeclaredWrites[0], string(filepath.Separator)) {
		t.Fatalf("dynamic writer root claim=%+v", rootClaim)
	}
	relative := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestImplementation}, "repo")
	if relative == nil || len(relative.DeclaredWrites) != 1 || relative.DeclaredWrites[0] != "."+string(filepath.Separator) {
		t.Fatalf("relative writer root claim=%+v", relative)
	}
}

func TestDefaultGUICodingRuntimeOptionsSanitizeUntrustedTaskFiles(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	rootClaim := guiCodingProjectRootDirectoryClaim(root)

	for _, tc := range []struct {
		name  string
		files []string
		want  []string
	}{
		{
			name:  "bare dot promotes to root directory claim",
			files: []string{"."},
			want:  []string{rootClaim},
		},
		{
			name:  "bare project root path promotes to root directory claim",
			files: []string{root},
			want:  []string{rootClaim},
		},
		{
			name:  "parent traversal collapsing to root promotes to root directory claim",
			files: []string{"pkg/.."},
			want:  []string{rootClaim},
		},
		{
			name:  "subdir wildcard widens to directory claim",
			files: []string{"pkg/*.go", "internal/**/*.go"},
			want:  []string{"internal/", "pkg/"},
		},
		{
			name:  "top-level wildcard widens to root directory claim",
			files: []string{"*.go", "./*.go", "pkg/../*.go"},
			want:  []string{rootClaim},
		},
		{
			name:  "external reference paths are dropped while keeping valid project files",
			files: []string{filepath.Join(outside, "ref.rs"), "../escape.go", "~/secret", "${HOME}/x", "pkg/clock.go"},
			want:  []string{"pkg/clock.go"},
		},
		{
			name:  "only external paths falls back to root directory claim",
			files: []string{filepath.Join(outside, "ref.rs"), "../other/*.go"},
			want:  []string{rootClaim},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := defaultGUICodingRuntimeOptions(&TaskItem{
				RequestKind: codingRequestImplementation,
				Files:       tc.files,
			}, root)
			if len(options.DeclaredWrites) != len(tc.want) {
				t.Fatalf("DeclaredWrites=%#v, want %#v", options.DeclaredWrites, tc.want)
			}
			for i := range tc.want {
				if options.DeclaredWrites[i] != tc.want[i] {
					t.Fatalf("DeclaredWrites[%d]=%q, want %q (all=%#v)", i, options.DeclaredWrites[i], tc.want[i], options.DeclaredWrites)
				}
			}
			policy := codingruntime.PolicySnapshot{
				ProjectRoot:                root,
				Mode:                       "local",
				FinalWorkspaceGateRequired: options.RequireFinalWorkspaceGate,
			}
			for _, p := range options.DeclaredWrites {
				policy.WriteSet.Claims = append(policy.WriteSet.Claims, codingruntime.WriteClaim{
					Path:      p,
					Directory: strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`),
				})
			}
			if _, err := codingruntime.PolicyDigest(policy); err != nil {
				t.Fatalf("PolicyDigest(%#v) failed: %v", options.DeclaredWrites, err)
			}
		})
	}
}

func TestGUILocalCodingLedgerFreezesPolicyWhenTaskFilesContainProjectRoot(t *testing.T) {
	root := initRecoveryGitFixture(t)
	options := defaultGUICodingRuntimeOptions(&TaskItem{
		RequestKind: codingRequestImplementation,
		Files:       []string{".", root},
	}, root)
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), codingruntime.NewMemoryStore(), "gui:test", "workflow", "phase", root, "resume plan step", nil, nil, options,
		func() *CodingSubAgentResult {
			if writeErr := os.WriteFile(filepath.Join(root, "clock.go"), []byte("package main\n"), 0o644); writeErr != nil {
				t.Fatalf("write clock.go: %v", writeErr)
			}
			return &CodingSubAgentResult{
				Status:              TaskExecPassed,
				Summary:             "done",
				FilesCreated:        []string{"clock.go"},
				QualityStatus:       codingSubAgentQualityPassed,
				VerificationSummary: "verified",
			}
		},
	)
	if err != nil {
		t.Fatalf("ledger failed: %v", err)
	}
	if result == nil || result.Status != TaskExecPassed || attempt == nil || attempt.Status != codingruntime.TaskCompleted {
		t.Fatalf("result=%#v attempt=%#v", result, attempt)
	}
}

func TestGoalExecuteTurnCompletesWithoutWorkspaceChange(t *testing.T) {
	root := initRecoveryGitFixture(t)
	task := &TaskItem{
		Title:       "使用macmini作为测试环境，优化neon指令及metalGPU指令推理性能。",
		Description: "[系统续接][execute] 按步骤执行目标：优化neon指令及metalGPU指令推理性能。\n\n本轮只能提交步骤 1：确认优化边界。",
		RequestKind: codingRequestImplementation,
	}
	options := defaultGUICodingRuntimeOptions(task, root)
	if options == nil || options.ReadOnly || options.RequireFinalWorkspaceGate || len(options.DeclaredWrites) == 0 {
		t.Fatalf("goal execute options=%+v", options)
	}
	deferred := (&codingParallelTurn{primary: root, deferred: true}).runtimeOptions(task)
	if deferred == nil || deferred.ReadOnly || deferred.RequireFinalWorkspaceGate || !deferred.DeferredWorktree || !deferred.RequireFinalDiffGate || !deferred.WorkspaceIsolated {
		t.Fatalf("deferred goal execute options=%+v", deferred)
	}
	if normalizeProjectSessionPath(deferred.PolicyProjectRoot) != normalizeProjectSessionPath(root) || len(deferred.DeclaredWrites) == 0 {
		t.Fatalf("deferred goal execute lost its writer scope: %+v", deferred)
	}
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), codingruntime.NewMemoryStore(), "gui:test", "workflow", "phase", root, "confirm", nil, nil, options,
		func() *CodingSubAgentResult {
			return &CodingSubAgentResult{
				Status:              TaskExecPassed,
				Summary:             "优化边界已确认",
				QualityStatus:       codingSubAgentQualityNotNeeded,
				ExplorationSummary:  "goal continuation: file audit does not apply",
				VerificationSummary: "goal continuation: no file audit",
			}
		},
	)
	if err != nil || result == nil || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
	if result.Status != TaskExecPassed || attempt.Status != codingruntime.TaskCompleted || attempt.ErrorCode != "" || attempt.Policy.FinalWorkspaceGateRequired || attempt.Policy.ReadOnly {
		t.Fatalf("unchanged goal execute was blocked: result=%#v attempt=%#v", result, attempt)
	}
	writer := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestImplementation, Files: []string{"file.txt"}}, root)
	_, blocked, blockedErr := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), codingruntime.NewMemoryStore(), "gui:test", "workflow", "phase", root, "implement", nil, nil, writer,
		func() *CodingSubAgentResult {
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "done"}
		},
	)
	if blockedErr != nil || blocked == nil || blocked.Status != codingruntime.TaskBlocked || blocked.ErrorCode != "final_workspace_unchanged" {
		t.Fatalf("ordinary unchanged writer attempt=%#v err=%v", blocked, blockedErr)
	}
}

func TestGoalPlanTurnStartsWithoutWorkspaceProbe(t *testing.T) {
	root := t.TempDir()
	options := defaultGUICodingRuntimeOptions(&TaskItem{
		Description: "[系统续接][plan] 先理解并分解目标，不要实现。\n\n目标：开发一个贪吃蛇游戏\n\n本轮只做规划：\n1. 复述。\n2. 分解。\n",
	}, root)
	store := codingruntime.NewMemoryStore()
	calls := 0
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), store, "gui:test", "workflow", "phase", root, "plan", nil, nil, options,
		func() *CodingSubAgentResult {
			calls++
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "planned"}
		},
	)
	if err != nil || calls != 1 || result == nil || result.Status != TaskExecPassed || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v calls=%d", result, attempt, err, calls)
	}
	if !attempt.Policy.ReadOnly || attempt.Policy.FinalWorkspaceGateRequired || attempt.WorkspaceBefore != nil {
		t.Fatalf("plan attempt=%#v", attempt)
	}
	events, eventErr := store.ListEvents(attempt.AttemptID)
	if eventErr != nil {
		t.Fatal(eventErr)
	}
	for _, event := range events {
		if strings.Contains(event.Type, "workspace_") {
			t.Fatalf("plan turn probed the workspace: %s", event.Type)
		}
	}
}

func TestGUIGatedWriterRejectsUnknownClaimsBeforeExecutor(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	calls := 0
	_, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), store, "gui:test", "workflow", "phase", t.TempDir(), "write", nil, nil,
		&guiCodingRuntimeOptions{RequireFinalWorkspaceGate: true},
		func() *CodingSubAgentResult {
			calls++
			return &CodingSubAgentResult{Status: TaskExecPassed}
		},
	)
	if err == nil || !strings.Contains(err.Error(), "declared write claims") || attempt != nil || calls != 0 {
		t.Fatalf("unknown gated writer err=%v attempt=%#v calls=%d", err, attempt, calls)
	}
}

func TestGUICodingProductionWriterRunsOnlyWithWorkspaceGate(t *testing.T) {
	root := initRecoveryGitFixture(t)
	options := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestImplementation, Files: []string{"generated.txt"}}, root)
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), codingruntime.NewMemoryStore(), "gui:test", "workflow", "phase", root, "implement", nil, nil, options,
		func() *CodingSubAgentResult {
			if writeErr := os.WriteFile(filepath.Join(root, "generated.txt"), []byte("generated\n"), 0o600); writeErr != nil {
				t.Fatalf("write generated file: %v", writeErr)
			}
			return &CodingSubAgentResult{Status: TaskExecPassed, FilesCreated: []string{"generated.txt"}, Summary: "generated"}
		},
	)
	if err != nil || result == nil || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
	if result.Status != TaskExecPassed || attempt.Status != codingruntime.TaskCompleted || !attempt.Policy.FinalWorkspaceGateRequired || attempt.Policy.WriteSet.Unknown || len(attempt.Policy.WriteSet.Claims) != 1 {
		t.Fatalf("result=%#v attempt=%#v", result, attempt)
	}
}

func TestGUIGatedWriterInitializesGitBaselineForNonGitWorkspace(t *testing.T) {
	root := t.TempDir()
	options := defaultGUICodingRuntimeOptions(&TaskItem{RequestKind: codingRequestImplementation, Files: []string{"generated.txt"}}, root)
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), codingruntime.NewMemoryStore(), "gui:test", "workflow", "phase", root, "implement", nil, nil, options,
		func() *CodingSubAgentResult {
			if writeErr := os.WriteFile(filepath.Join(root, "generated.txt"), []byte("generated\n"), 0o600); writeErr != nil {
				t.Fatalf("write generated file: %v", writeErr)
			}
			return &CodingSubAgentResult{Status: TaskExecPassed, FilesCreated: []string{"generated.txt"}, Summary: "generated"}
		},
	)
	if err != nil || result == nil || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
	if result.Status != TaskExecPassed || attempt.Status != codingruntime.TaskCompleted {
		t.Fatalf("gated writer should complete after baseline init: result=%#v attempt=%#v", result, attempt)
	}
	if attempt.WorkspaceBefore == nil || len(attempt.WorkspaceBefore.Head) != 40 {
		t.Fatalf("baseline probe should be recorded: %#v", attempt.WorkspaceBefore)
	}
}

func TestGUILiveWriterInterruptBecomesTheStepResult(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	started := make(chan codingruntime.ExecutionRequest, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	var (
		result *CodingSubAgentResult
		err    error
	)
	go func() {
		result, _, err = runGUICodingTaskWithLedgerWithStart(context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "build the sdk", nil, func(request codingruntime.ExecutionRequest) {
			started <- request
		}, func() *CodingSubAgentResult {
			<-release
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "cmake finished"}
		})
		close(done)
	}()
	request := <-started
	if _, finishErr := store.FinishAttempt(request.Attempt.AttemptID, "gui:test", codingruntime.FinishInput{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain}, time.Now()); finishErr != nil {
		t.Fatal(finishErr)
	}
	close(release)
	<-done
	if err != nil || result == nil || result.Status != TaskExecPassed || result.Summary != "cmake finished" {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if strings.Contains(result.Summary, "stale attempt") || strings.Contains(result.Error, "ledger failed") {
		t.Fatalf("live writer was published as a ledger failure: %#v", result)
	}
}

func TestGUIReplacedAttemptDoesNotFailTheStepWithTheStaleSentinel(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	started := make(chan codingruntime.ExecutionRequest, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	var (
		result *CodingSubAgentResult
		err    error
	)
	go func() {
		result, _, err = runGUICodingTaskWithLedgerWithStart(context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "build the sdk", nil, func(request codingruntime.ExecutionRequest) {
			started <- request
		}, func() *CodingSubAgentResult {
			<-release
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "late completion"}
		})
		close(done)
	}()
	request := <-started
	now := time.Now()
	if _, finishErr := store.FinishAttempt(request.Attempt.AttemptID, "gui:test", codingruntime.FinishInput{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain}, now); finishErr != nil {
		t.Fatal(finishErr)
	}
	if _, readyErr := store.MarkTaskReadyForRecovery(request.Task.TaskID, now); readyErr != nil {
		t.Fatal(readyErr)
	}
	newer, startErr := store.StartAttempt(request.Task.TaskID, "recovery", time.Hour, codingruntime.PolicySnapshot{}, now)
	if startErr != nil {
		t.Fatal(startErr)
	}
	close(release)
	<-done
	if err != nil || result == nil || result.Status != TaskExecInterrupted {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if strings.Contains(result.Summary, "stale attempt") || strings.Contains(result.Error, "ledger failed") || strings.Contains(result.Summary, "coding execution ledger failed") {
		t.Fatalf("discarded callback was published as the step failure: %#v", result)
	}
	current, getErr := store.GetAttempt(newer.AttemptID)
	if getErr != nil || current.Status != codingruntime.TaskRunning {
		t.Fatalf("newer attempt=%#v err=%v", current, getErr)
	}
}

func TestGUILoopCancellationPersistsRuntimeCancellationAndDiscardsLateResult(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	loop := NewLoopContext("coding-runtime-cancel", 3, nil)
	ctx, cancel := loop.Context()
	defer cancel()
	started := make(chan codingruntime.ExecutionRequest, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	var (
		result  *CodingSubAgentResult
		attempt *codingruntime.Attempt
		runErr  error
	)
	go func() {
		result, attempt, runErr = runGUICodingTaskWithLedgerWithStart(ctx, store, "gui:test", "workflow", "phase", "D:/repo", "change", nil, func(request codingruntime.ExecutionRequest) {
			started <- request
		}, func() *CodingSubAgentResult {
			<-release
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "late completion"}
		})
		close(done)
	}()
	request := <-started
	loop.RegisterCancelHook(func() { _, _ = store.CancelTask(request.Task.TaskID, request.Attempt.StartedAt.Add(time.Second)) })
	loop.Cancel()
	close(release)
	<-done
	if runErr != nil || result == nil || result.Status != TaskExecInterrupted || attempt == nil || attempt.Status != codingruntime.TaskCancelled {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, runErr)
	}
	task, err := store.GetTask(request.Task.TaskID)
	if err != nil || task.Status != codingruntime.TaskCancelled {
		t.Fatalf("task=%#v err=%v", task, err)
	}
	events, err := store.ListEvents(request.Attempt.AttemptID)
	if err != nil || len(events) < 3 || events[len(events)-2].Type != "task_cancelled" || events[len(events)-1].Type != "stale_callback_discarded" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestLoopContextCancellationHookRunsOnceAndCanBeUnregistered(t *testing.T) {
	loop := NewLoopContext("cancel-hook", 1, nil)
	calls := 0
	remove := loop.RegisterCancelHook(func() { calls++ })
	remove()
	loop.RegisterCancelHook(func() { calls++ })
	loop.Cancel()
	loop.Cancel()
	if calls != 1 {
		t.Fatalf("cancel hook calls=%d, want 1", calls)
	}
	calledAfterCancellation := false
	loop.RegisterCancelHook(func() { calledAfterCancellation = true })
	if !calledAfterCancellation {
		t.Fatal("hook registered after cancellation must execute immediately")
	}
}

func TestLoopContextUnregisterAfterCancellationDoesNotBlock(t *testing.T) {
	loop := NewLoopContext("cancel-unregister", 1, nil)
	remove := loop.RegisterCancelHook(func() {})
	loop.Cancel()
	done := make(chan struct{})
	go func() {
		remove()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("unregister blocked after cancellation")
	}
}

func TestLoopContextCancellationInitializesMissingSignal(t *testing.T) {
	loop := &LoopContext{}
	remove := loop.RegisterCancelHook(func() {})
	loop.Cancel()
	remove()
	if !loop.IsCancelled() {
		t.Fatal("missing cancellation signal was not initialized and closed")
	}
}

func TestRunGUICodingTaskWithLedger_WaitsForScopeApprovalBeforeExecutor(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	calls := 0
	result, attempt, err := runGUICodingTaskWithLedger(
		context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "edit external file",
		codingRuntimeApprovalGate(func() string { return "external project path requires approval" }),
		func() *CodingSubAgentResult {
			calls++
			return &CodingSubAgentResult{Status: TaskExecPassed}
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || calls != 0 {
		t.Fatalf("attempt=%+v executor_calls=%d; executor must not start before approval", attempt, calls)
	}
	if result == nil || result.Status != TaskExecWaitingApproval {
		t.Fatalf("result=%+v; want waiting approval", result)
	}
}

func TestGUILocalWorkspaceProberUsesReadOnlyGitBaseline(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The fixture is intentionally not a git repository: the prober must fail
	// safely and never create metadata or write a baseline by itself.
	prober := newGUILocalWorkspaceProber(dir)
	if prober == nil {
		t.Fatal("expected local prober")
	}
	if _, err := prober.ProbeWorkspace(context.Background(), codingruntime.Task{ProjectRef: dir}, codingruntime.Attempt{}); err == nil {
		t.Fatal("expected non-git probe failure")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("read-only probe unexpectedly created .git: %v", err)
	}
}

func TestRemoteCodingLedgerReadOnlyFollowsLatestAttempt(t *testing.T) {
	if !remoteCodingLedgerReadOnly(true, nil) || remoteCodingLedgerReadOnly(false, nil) {
		t.Fatal("a new turn must follow the request kind")
	}
	writer := &codingruntime.Attempt{Policy: codingruntime.PolicySnapshot{ReadOnly: false}}
	inquiry := &codingruntime.Attempt{Policy: codingruntime.PolicySnapshot{ReadOnly: true}}
	if remoteCodingLedgerReadOnly(false, []*codingruntime.Attempt{writer, inquiry}) != true {
		t.Fatal("review of an inquiry parent must stay read-only")
	}
	if remoteCodingLedgerReadOnly(true, []*codingruntime.Attempt{inquiry, writer}) != false {
		t.Fatal("review of a writer parent must stay a writer")
	}
	if remoteCodingLedgerReadOnly(false, []*codingruntime.Attempt{inquiry, nil}) != true {
		t.Fatal("a nil tail must not hide the latest real attempt")
	}
	if !remoteCodingLedgerReadOnly(true, []*codingruntime.Attempt{nil}) || remoteCodingLatestAttempt(nil) != nil {
		t.Fatal("no real attempt falls back to the turn kind")
	}
}

func TestRemoteCodingBaselineBlockErrorKeepsUnrelatedFailures(t *testing.T) {
	baselineErr := errors.New("remote git baseline: git is unavailable or could not create an empty HEAD")
	blocked := &codingruntime.Attempt{ErrorCode: "workspace_before_probe_failed"}
	if got := remoteCodingBaselineBlockError(baselineErr, blocked, "writer execution requires a successful read-only workspace baseline"); got != baselineErr.Error() {
		t.Fatalf("blocked empty directory surfaced %q", got)
	}
	other := &codingruntime.Attempt{ErrorCode: "final_workspace_unchanged"}
	if got := remoteCodingBaselineBlockError(baselineErr, other, "unchanged"); got != "unchanged" {
		t.Fatalf("unrelated failure was replaced: %q", got)
	}
	if got := remoteCodingBaselineBlockError(nil, blocked, "generic"); got != "generic" {
		t.Fatalf("missing baseline error was replaced: %q", got)
	}
}

func TestRunGUIRemoteCodingTaskWaitsForScopeApprovalBeforeExecutor(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	calls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithStartAndContinuation(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "edit external file", false,
		nil, "", "", codingRuntimeApprovalGate(func() string { return "external project path requires approval" }), nil,
		func() *RemoteCodingSubAgentResult {
			calls++
			return &RemoteCodingSubAgentResult{Status: "success"}
		},
	)
	if err != nil || attempt != nil || calls != 0 || result == nil || result.Status != "waiting_approval" || !strings.Contains(result.Error, "scope_approval_required") {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, calls, err)
	}
	task, getErr := store.GetTask(result.RuntimeTaskID)
	if getErr != nil || task == nil || task.Status != codingruntime.TaskWaitingApproval {
		t.Fatalf("task=%#v err=%v; approval pause must stay resumable", task, getErr)
	}
}

func TestRunGUIRemoteCodingTaskReadOnlyInquiryProceedsWithoutWorkspaceBaseline(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	calls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithStartAndContinuation(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/home/prj001", "查看本机状态", true,
		codingruntime.WorkspaceProberFunc(func(context.Context, codingruntime.Task, codingruntime.Attempt) (*codingruntime.WorkspaceProbe, error) {
			return nil, errors.New("not a git repository")
		}),
		"", "", nil, nil,
		func() *RemoteCodingSubAgentResult {
			calls++
			return &RemoteCodingSubAgentResult{Status: "success", Summary: "host is up"}
		},
	)
	if err != nil || result == nil || attempt == nil || calls != 1 || attempt.Status != codingruntime.TaskCompleted || !attempt.Policy.ReadOnly || attempt.Policy.FinalWorkspaceGateRequired {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, calls, err)
	}
}

func TestRunGUIRemoteCodingTaskWriterStillBlocksWhenEmptyDirectoryHasNoBaseline(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	calls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithStartAndContinuation(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/home/prj001", "add main.go", false,
		codingruntime.WorkspaceProberFunc(func(context.Context, codingruntime.Task, codingruntime.Attempt) (*codingruntime.WorkspaceProbe, error) {
			return nil, errors.New("remote read-only git probe returned no unambiguous HEAD")
		}),
		"", "", nil, nil,
		func() *RemoteCodingSubAgentResult {
			calls++
			return &RemoteCodingSubAgentResult{Status: "success"}
		},
	)
	if err != nil || calls != 0 || result == nil || attempt == nil || attempt.Status != codingruntime.TaskBlocked || attempt.ErrorCode != "workspace_before_probe_failed" || !strings.Contains(result.Error, "no unambiguous HEAD") {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, calls, err)
	}
}

func TestRunGUIRemoteCodingTaskWithLedgerCapturesRemoteBaselineThroughAdapter(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	proberCalls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithLedger(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "fix",
		codingruntime.WorkspaceProberFunc(func(context.Context, codingruntime.Task, codingruntime.Attempt) (*codingruntime.WorkspaceProbe, error) {
			proberCalls++
			return &codingruntime.WorkspaceProbe{ProjectRef: "/srv/repo", Head: "abc", HostKey: "remote-target", WorkDir: "/srv/repo"}, nil
		}),
		func() *RemoteCodingSubAgentResult {
			return &RemoteCodingSubAgentResult{Status: "success", Summary: "done"}
		},
	)
	// A remote implementation task now requires the same pre/post read-only
	// workspace evidence as other writers. An unchanged workspace without a
	// quality-gated no-change marker is blocked rather than falsely completed.
	if err != nil || result == nil || attempt == nil || proberCalls != 2 {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, proberCalls, err)
	}
	if attempt.Status != codingruntime.TaskBlocked || attempt.ErrorCode != "final_workspace_unchanged" || attempt.WorkspaceBefore == nil || attempt.WorkspaceBefore.Head != "abc" || result.RuntimeTaskID == "" {
		t.Fatalf("missing remote baseline/runtime ID: attempt=%#v result=%#v", attempt, result)
	}
}

func TestRunGUIRemoteCodingTaskWithLedgerAcceptsVerifiedNoChangeEvidence(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	proberCalls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithLedger(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "fix",
		codingruntime.WorkspaceProberFunc(func(context.Context, codingruntime.Task, codingruntime.Attempt) (*codingruntime.WorkspaceProbe, error) {
			proberCalls++
			return &codingruntime.WorkspaceProbe{ProjectRef: "/srv/repo", Head: "abc", HostKey: "remote-target", WorkDir: "/srv/repo"}, nil
		}),
		func() *RemoteCodingSubAgentResult {
			return &RemoteCodingSubAgentResult{
				Status:              "success",
				Summary:             "checked remote target",
				VerifiedNoChange:    true,
				QualityStatus:       codingSubAgentQualityPassed,
				QualitySummary:      "verified no-change acceptance",
				ExplorationSummary:  "inspected remote target",
				VerificationSummary: "acceptance command passed",
			}
		},
	)
	if err != nil || result == nil || attempt == nil || proberCalls != 2 || attempt.Status != codingruntime.TaskCompleted || result.RuntimeTaskID == "" {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, proberCalls, err)
	}
}

func TestRunGUICodingTaskWithLedgerReportsWaitingChildWithoutOverwritingLease(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, attempt, err := runGUICodingTaskWithLedgerWithStart(
		context.Background(), store, "owner", "workflow", "phase", "D:/repo", "inspect in children", nil,
		func(request codingruntime.ExecutionRequest) {
			_, admissionErr := (codingruntime.ChildTaskService{Store: store}).AdmitReadOnlyChild(request.Attempt.AttemptID, "owner", codingruntime.ChildTaskSpec{Name: "explorer", RequestedWork: "inspect", ProjectRef: "D:/repo", Mode: "local"}, codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local", ReadOnly: true})
			if admissionErr != nil {
				t.Fatalf("admit child: %v", admissionErr)
			}
		},
		func() *CodingSubAgentResult {
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "old parent result"}
		},
	)
	if err != nil || result == nil || result.Status != TaskExecWaitingChild || attempt == nil || attempt.Status != codingruntime.TaskWaitingChild {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
}

func TestRunGUICodingTaskWithLedgerStartsFreshAttemptForExplicitChildReview(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, parentAttempt, err := runGUICodingTaskWithLedgerWithStart(
		context.Background(), store, "owner", "workflow", "phase", "D:/repo", "inspect in child", nil,
		func(request codingruntime.ExecutionRequest) {
			_, admissionErr := (codingruntime.ChildTaskService{Store: store}).AdmitReadOnlyChild(request.Attempt.AttemptID, "owner", codingruntime.ChildTaskSpec{Name: "explorer", RequestedWork: "inspect", ProjectRef: "D:/repo", Mode: "local"}, codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local", ReadOnly: true})
			if admissionErr != nil {
				t.Fatalf("admit child: %v", admissionErr)
			}
		},
		func() *CodingSubAgentResult { return &CodingSubAgentResult{Status: TaskExecPassed} },
	)
	if err != nil || result == nil || parentAttempt == nil || result.RuntimeTaskID == "" {
		t.Fatalf("handoff result=%#v attempt=%#v err=%v", result, parentAttempt, err)
	}
	children, err := store.ListAttempts(result.RuntimeTaskID)
	if err != nil || len(children) != 1 {
		t.Fatalf("parent attempts=%#v err=%v", children, err)
	}
	service := codingruntime.ChildTaskService{Store: store}
	handles, err := store.ListChildTasks(result.RuntimeTaskID)
	if err != nil || len(handles) != 1 {
		t.Fatalf("child tasks=%#v err=%v", handles, err)
	}
	childRunner := codingruntime.Runner{Store: store, LeaseOwner: "child", LeaseDuration: time.Minute}
	if _, _, _, err := service.RunReadOnlyChild(context.Background(), childRunner, handles[0].TaskID, codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local", ReadOnly: true}, codingruntimeReadOnlyChildExecutorFunc(func(context.Context, codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
		return codingruntime.ChildTaskResult{Status: codingruntime.TaskCompleted, Summary: "bounded child finding", EvidenceDigest: "sha256:child"}
	})); err != nil {
		t.Fatalf("deliver child result: %v", err)
	}
	continuation, err := service.PrepareParentContinuation(result.RuntimeTaskID)
	if err != nil || continuation == nil {
		t.Fatalf("prepare continuation=%#v err=%v", continuation, err)
	}
	review, reviewAttempt, err := runGUICodingTaskWithLedgerWithOptions(context.Background(), store, "owner", "workflow", "phase", "D:/repo", "review only bounded child result", nil, nil, &guiCodingRuntimeOptions{ExistingTaskID: continuation.Task.TaskID, ParentContinuationAttemptID: continuation.ParentAttemptID}, func() *CodingSubAgentResult {
		return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "reviewed child evidence"}
	})
	if err != nil || review == nil || reviewAttempt == nil || reviewAttempt.AttemptID == parentAttempt.AttemptID || reviewAttempt.AttemptNo != 2 || review.RuntimeTaskID != result.RuntimeTaskID {
		t.Fatalf("review=%#v attempt=%#v parent=%#v err=%v", review, reviewAttempt, parentAttempt, err)
	}
}

func TestRunGUICodingTaskWithLedgerConsumesChildHandoffOnlyOnce(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, _, err := runGUICodingTaskWithLedgerWithStart(context.Background(), store, "owner", "workflow", "phase", "D:/repo", "inspect in child", nil, func(request codingruntime.ExecutionRequest) {
		_, err := (codingruntime.ChildTaskService{Store: store}).AdmitReadOnlyChild(request.Attempt.AttemptID, "owner", codingruntime.ChildTaskSpec{Name: "explorer", RequestedWork: "inspect", ProjectRef: "D:/repo", Mode: "local"}, codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local", ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
	}, func() *CodingSubAgentResult { return &CodingSubAgentResult{Status: TaskExecPassed} })
	if err != nil || result == nil {
		t.Fatalf("handoff result=%#v err=%v", result, err)
	}
	children, err := store.ListChildTasks(result.RuntimeTaskID)
	if err != nil || len(children) != 1 {
		t.Fatalf("children=%#v err=%v", children, err)
	}
	service := codingruntime.ChildTaskService{Store: store}
	if _, _, _, err := service.RunReadOnlyChild(context.Background(), codingruntime.Runner{Store: store, LeaseOwner: "child", LeaseDuration: time.Minute}, children[0].TaskID, codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local", ReadOnly: true}, codingruntimeReadOnlyChildExecutorFunc(func(context.Context, codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
		return codingruntime.ChildTaskResult{Status: codingruntime.TaskCompleted, Summary: "finding", EvidenceDigest: "sha256:child"}
	})); err != nil {
		t.Fatal(err)
	}
	continuation, err := service.PrepareParentContinuation(result.RuntimeTaskID)
	if err != nil {
		t.Fatal(err)
	}
	first, firstAttempt, err := runGUICodingTaskWithLedgerWithOptions(context.Background(), store, "owner", "workflow", "phase", "D:/repo", "fresh review", nil, nil, &guiCodingRuntimeOptions{ExistingTaskID: continuation.Task.TaskID, ParentContinuationAttemptID: continuation.ParentAttemptID}, func() *CodingSubAgentResult { return &CodingSubAgentResult{Status: TaskExecPassed} })
	if err != nil || first == nil || firstAttempt == nil || first.Status != TaskExecPassed {
		t.Fatalf("first=%#v attempt=%#v err=%v", first, firstAttempt, err)
	}
	calls := 0
	second, secondAttempt, err := runGUICodingTaskWithLedgerWithOptions(context.Background(), store, "owner", "workflow", "phase", "D:/repo", "duplicate review", nil, nil, &guiCodingRuntimeOptions{ExistingTaskID: continuation.Task.TaskID, ParentContinuationAttemptID: continuation.ParentAttemptID}, func() *CodingSubAgentResult {
		calls++
		return &CodingSubAgentResult{Status: TaskExecPassed}
	})
	if err != nil || second == nil || second.Error != "runtime_child_review_consumed" || calls != 0 || secondAttempt != nil {
		t.Fatalf("second=%#v attempt=%#v calls=%d err=%v", second, secondAttempt, calls, err)
	}
}

func TestRunGUICodingTaskWithLedgerRejectsConcurrentChildReviewWithoutSecondAttempt(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	task, err := store.CreateTask(codingruntime.Task{TaskID: "parent", WorkflowID: "workflow", PhaseID: "phase", ProjectRef: "D:/repo", Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	policy := codingruntime.PolicySnapshot{ProjectRoot: "D:/repo", Mode: "local"}
	digest, err := codingruntime.PolicyDigest(policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Digest = digest
	if _, err := store.StartAttempt(task.TaskID, "active-review", time.Minute, policy, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(context.Background(), store, "second-review", "workflow", "phase", "D:/repo", "review", nil, nil, &guiCodingRuntimeOptions{ExistingTaskID: task.TaskID}, func() *CodingSubAgentResult {
		calls++
		return &CodingSubAgentResult{Status: TaskExecPassed}
	})
	if err != nil || result == nil || result.Error != "runtime_child_review_in_progress" || !result.RuntimeHandoff || calls != 0 || attempt != nil {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, calls, err)
	}
	attempts, err := store.ListAttempts(task.TaskID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts=%#v err=%v", attempts, err)
	}
}

type codingruntimeReadOnlyChildExecutorFunc func(context.Context, codingruntime.ExecutionRequest) codingruntime.ChildTaskResult

func (f codingruntimeReadOnlyChildExecutorFunc) ExecuteReadOnlyChild(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
	return f(ctx, request)
}

func TestRunGUIRemoteCodingTaskWithLedgerReportsWaitingChildWithoutFalseSuccess(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, attempt, err := runGUIRemoteCodingTaskWithLedgerWithStart(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "inspect in children", nil,
		func(request codingruntime.ExecutionRequest) {
			_, admissionErr := (codingruntime.ChildTaskService{Store: store}).AdmitReadOnlyChild(request.Attempt.AttemptID, "owner", codingruntime.ChildTaskSpec{Name: "explorer", RequestedWork: "inspect", ProjectRef: "/srv/repo", Mode: "remote"}, codingruntime.PolicySnapshot{ProjectRoot: "/srv/repo", RemoteTarget: "remote-target", Mode: "remote", ReadOnly: true})
			if admissionErr != nil {
				t.Fatalf("admit child: %v", admissionErr)
			}
		},
		func() *RemoteCodingSubAgentResult {
			return &RemoteCodingSubAgentResult{Status: "success", Summary: "obsolete parent completion"}
		},
	)
	if err != nil || result == nil || result.Status != "waiting_child" || attempt == nil || attempt.Status != codingruntime.TaskWaitingChild {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
}

func TestRunGUIRemoteCodingTaskWithLedgerStartsFreshAttemptForExplicitChildReview(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, parentAttempt, err := runGUIRemoteCodingTaskWithLedgerWithStart(
		context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "inspect in child", nil,
		func(request codingruntime.ExecutionRequest) {
			_, admissionErr := (codingruntime.ChildTaskService{Store: store}).AdmitReadOnlyChild(request.Attempt.AttemptID, "owner", codingruntime.ChildTaskSpec{Name: "explorer", RequestedWork: "inspect", ProjectRef: "/srv/repo", Mode: "remote"}, codingruntime.PolicySnapshot{ProjectRoot: "/srv/repo", RemoteTarget: "remote-target", Mode: "remote", ReadOnly: true})
			if admissionErr != nil {
				t.Fatalf("admit child: %v", admissionErr)
			}
		},
		func() *RemoteCodingSubAgentResult { return &RemoteCodingSubAgentResult{Status: "success"} },
	)
	if err != nil || result == nil || parentAttempt == nil || result.RuntimeTaskID == "" {
		t.Fatalf("handoff result=%#v attempt=%#v err=%v", result, parentAttempt, err)
	}
	children, err := store.ListChildTasks(result.RuntimeTaskID)
	if err != nil || len(children) != 1 {
		t.Fatalf("child tasks=%#v err=%v", children, err)
	}
	service := codingruntime.ChildTaskService{Store: store}
	childRunner := codingruntime.Runner{Store: store, LeaseOwner: "child", LeaseDuration: time.Minute}
	if _, _, _, err := service.RunReadOnlyChild(context.Background(), childRunner, children[0].TaskID, codingruntime.PolicySnapshot{ProjectRoot: "/srv/repo", RemoteTarget: "remote-target", Mode: "remote", ReadOnly: true}, codingruntimeReadOnlyChildExecutorFunc(func(context.Context, codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
		return codingruntime.ChildTaskResult{Status: codingruntime.TaskCompleted, Summary: "bounded remote child finding", EvidenceDigest: "sha256:remote-child"}
	})); err != nil {
		t.Fatalf("deliver child result: %v", err)
	}
	continuation, err := service.PrepareParentContinuation(result.RuntimeTaskID)
	if err != nil || continuation == nil {
		t.Fatalf("prepare continuation=%#v err=%v", continuation, err)
	}
	review, reviewAttempt, err := runGUIRemoteCodingTaskWithStartAndContinuation(context.Background(), store, "owner", "workflow", "phase", "remote-target", "/srv/repo", "review only bounded remote child result", false, nil, continuation.Task.TaskID, continuation.ParentAttemptID, nil, nil, func() *RemoteCodingSubAgentResult {
		return &RemoteCodingSubAgentResult{Status: "success", Summary: "reviewed remote child evidence"}
	})
	if err != nil || review == nil || reviewAttempt == nil || reviewAttempt.AttemptID == parentAttempt.AttemptID || reviewAttempt.AttemptNo != 2 || review.RuntimeTaskID != result.RuntimeTaskID {
		t.Fatalf("review=%#v attempt=%#v parent=%#v err=%v", review, reviewAttempt, parentAttempt, err)
	}
}

func TestRunGUIRemoteCodingTaskWithLedgerRejectsConcurrentChildReviewWithoutSecondAttempt(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	task, err := store.CreateTask(codingruntime.Task{TaskID: "parent", WorkflowID: "workflow", PhaseID: "phase", ProjectRef: "/srv/repo", Mode: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	policy := codingruntime.PolicySnapshot{ProjectRoot: "/srv/repo", RemoteTarget: "remote-target", Mode: "remote"}
	digest, err := codingruntime.PolicyDigest(policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Digest = digest
	if _, err := store.StartAttempt(task.TaskID, "active-review", time.Minute, policy, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	result, attempt, err := runGUIRemoteCodingTaskWithStartAndContinuation(context.Background(), store, "second-review", "workflow", "phase", "remote-target", "/srv/repo", "review", false, nil, task.TaskID, "", nil, nil, func() *RemoteCodingSubAgentResult {
		calls++
		return &RemoteCodingSubAgentResult{Status: "success"}
	})
	if err != nil || result == nil || result.Error != "runtime_child_review_in_progress" || !result.RuntimeHandoff || calls != 0 || attempt != nil {
		t.Fatalf("result=%#v attempt=%#v calls=%d err=%v", result, attempt, calls, err)
	}
	attempts, err := store.ListAttempts(task.TaskID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts=%#v err=%v", attempts, err)
	}
}

func TestRunGUICodingTaskWithLedgerBlocksIsolatedWriterWhenMergeGateFails(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	gateCalls := 0
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "change a.go", nil, nil,
		&guiCodingRuntimeOptions{
			DeclaredWrites:       []string{"a.go"},
			PolicyProjectRoot:    "D:/primary-repo",
			WorkspaceIsolated:    true,
			RequireFinalDiffGate: true,
			FinalizeWriter: func(*CodingSubAgentResult) (bool, error) {
				gateCalls++
				return false, fmt.Errorf("controlled cherry-pick conflict")
			},
		},
		func() *CodingSubAgentResult {
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "agent changed a.go"}
		},
	)
	if err != nil || result == nil || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
	if gateCalls != 1 || result.Status != TaskExecSkipped || attempt.Status != codingruntime.TaskBlocked || attempt.ErrorCode != "final_diff_gate_failed" {
		t.Fatalf("gate=%d result=%#v attempt=%#v", gateCalls, result, attempt)
	}
}

func TestRunGUICodingTaskWithLedgerPersistsIsolatedWriterGateSuccess(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	result, attempt, err := runGUICodingTaskWithLedgerWithOptions(
		context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "change a.go", nil, nil,
		&guiCodingRuntimeOptions{
			DeclaredWrites:       []string{"a.go"},
			PolicyProjectRoot:    "D:/primary-repo",
			WorkspaceIsolated:    true,
			RequireFinalDiffGate: true,
			FinalizeWriter:       func(*CodingSubAgentResult) (bool, error) { return true, nil },
		},
		func() *CodingSubAgentResult {
			return &CodingSubAgentResult{Status: TaskExecPassed, Summary: "agent changed a.go"}
		},
	)
	if err != nil || result == nil || attempt == nil {
		t.Fatalf("result=%#v attempt=%#v err=%v", result, attempt, err)
	}
	if result.Status != TaskExecPassed || attempt.Status != codingruntime.TaskCompleted || !attempt.Policy.FinalDiffGateRequired || !attempt.Policy.WorkspaceIsolated || len(attempt.Policy.WriteSet.Claims) != 1 || filepath.Clean(attempt.Policy.ProjectRoot) != filepath.Clean("D:/primary-repo") {
		t.Fatalf("result=%#v attempt=%#v", result, attempt)
	}
}

func TestGUICodingRuntimeVerifiedNoChangeEvidencePassesFinalWorkspaceGate(t *testing.T) {
	adapter := &guiCodingRuntimeAdapter{run: func() *CodingSubAgentResult {
		return &CodingSubAgentResult{
			Status:             TaskExecPassed,
			ExplorationStatus:  codingSubAgentQualityPassed,
			ExplorationSummary: "read target implementation",
			QualityStatus:      codingSubAgentQualityPassed,
			QualitySummary:     "inspection confirms requested behavior already exists",
		}
	}}
	out := adapter.Execute(context.Background(), codingruntime.ExecutionRequest{})
	if out.Status != codingruntime.TaskCompleted || out.NoWorkspaceChangeEvidenceDigest == "" {
		t.Fatalf("execution result=%#v", out)
	}
}

func TestGUICodingRuntimeAdapterExecutorCancelSignalsHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	hostCancelled := make(chan struct{})
	adapter := &guiCodingRuntimeAdapter{
		onExecutorCancel: func() { close(hostCancelled) },
		run: func() *CodingSubAgentResult {
			close(started)
			<-hostCancelled
			return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: "host cancelled"}
		},
	}
	done := make(chan codingruntime.ExecutionResult, 1)
	go func() { done <- adapter.Execute(ctx, codingruntime.ExecutionRequest{}) }()
	<-started
	cancel()
	select {
	case <-hostCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime executor cancellation did not reach the host cancellation boundary")
	}
	select {
	case result := <-done:
		if result.Status != codingruntime.TaskInterrupted || result.ErrorCode != "cancelled_during_executor" {
			t.Fatalf("execution result=%#v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not finish after host cancellation")
	}
}

func TestGUIRemoteCodingRuntimeAdapterExecutorCancelSignalsHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	hostCancelled := make(chan struct{})
	adapter := &guiRemoteCodingRuntimeAdapter{
		onExecutorCancel: func() { close(hostCancelled) },
		run: func() *RemoteCodingSubAgentResult {
			close(started)
			<-hostCancelled
			return &RemoteCodingSubAgentResult{Status: "cancelled", Summary: "host cancelled"}
		},
	}
	done := make(chan codingruntime.ExecutionResult, 1)
	go func() { done <- adapter.Execute(ctx, codingruntime.ExecutionRequest{}) }()
	<-started
	cancel()
	select {
	case <-hostCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime executor cancellation did not reach the remote host cancellation boundary")
	}
	select {
	case result := <-done:
		if result.Status != codingruntime.TaskInterrupted || result.ErrorCode != "cancelled_during_remote_executor" {
			t.Fatalf("execution result=%#v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remote executor did not finish after host cancellation")
	}
}

func TestRunGUICodingTaskLedgerCancelPropagatesThroughRuntimeOptions(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	started := make(chan struct{})
	hostCancelled := make(chan struct{})
	type outcome struct {
		result *CodingSubAgentResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, _, err := runGUICodingTaskWithLedgerWithOptions(
			context.Background(), store, "gui:test", "workflow", "phase", "D:/repo", "change", nil, nil,
			&guiCodingRuntimeOptions{ReadOnly: true, OnExecutorCancel: func() { close(hostCancelled) }},
			func() *CodingSubAgentResult {
				close(started)
				<-hostCancelled
				return &CodingSubAgentResult{Status: TaskExecInterrupted, Summary: "host cancelled"}
			},
		)
		done <- outcome{result: result, err: err}
	}()
	<-started
	codingruntime.CancelLiveCodingAttempts()
	select {
	case <-hostCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime cancellation did not reach the options host-cancel boundary")
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("ledger run err=%v", out.err)
		}
		if out.result == nil || out.result.Status != TaskExecInterrupted {
			t.Fatalf("result=%#v", out.result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ledger run did not finish after cancellation")
	}
}
