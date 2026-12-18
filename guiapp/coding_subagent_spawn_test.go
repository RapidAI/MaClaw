package guiapp

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestParseCodingSubAgentRole(t *testing.T) {
	cases := []struct {
		in   string
		want codingSubAgentRole
	}{
		{"", codingRoleWorker},
		{"worker", codingRoleWorker},
		{"implement", codingRoleWorker},
		{"explorer", codingRoleExplorer},
		{"explore", codingRoleExplorer},
		{"reviewer", codingRoleReviewer},
		{"review", codingRoleReviewer},
	}
	for _, tc := range cases {
		got, err := parseCodingSubAgentRole(tc.in)
		if err != nil {
			t.Fatalf("role %q: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("role %q = %q want %q", tc.in, got, tc.want)
		}
	}
	if _, err := parseCodingSubAgentRole("wizard"); err == nil {
		t.Fatal("expected error for unknown role")
	}
}

func TestLocalRuntimeSpawnRejectsClosedParentAttempt(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	now := time.Now().UTC()
	task, err := store.CreateTask(codingruntime.Task{TaskID: "local-spawn-closed", ProjectRef: t.TempDir(), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(task.TaskID, "owner", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: task.ProjectRef, Mode: "local"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CancelTask(task.TaskID, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{fullEnvironment: true, runtimeStore: store, runtimeAttempt: attempt}}
	result := cb.executeSpawnCodingAgent(map[string]interface{}{"role": "explorer", "task": "inspect"})
	if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "runtime parent attempt is no longer running") {
		t.Fatalf("closed Runtime attempt must reject spawn, got %#v", result)
	}
}

func TestParseCodingSpawnSpecsSingleAndParallel(t *testing.T) {
	specs, err := parseCodingSpawnSpecs(map[string]interface{}{
		"role": "explorer",
		"task": "map auth package",
	})
	if err != nil || len(specs) != 1 || specs[0].Role != codingRoleExplorer {
		t.Fatalf("single = %#v err=%v", specs, err)
	}

	specs, err = parseCodingSpawnSpecs(map[string]interface{}{
		"agents": []interface{}{
			map[string]interface{}{"role": "explorer", "task": "A"},
			map[string]interface{}{"role": "reviewer", "task": "B", "context": "use A"},
		},
	})
	if err != nil || len(specs) != 2 {
		t.Fatalf("parallel = %#v err=%v", specs, err)
	}
	if specs[1].Context != "use A" || specs[1].Role != codingRoleReviewer {
		t.Fatalf("second agent = %#v", specs[1])
	}
	// Coerce non-string task/role from loose tool arg decoding.
	specs, err = parseCodingSpawnSpecs(map[string]interface{}{
		"role": "explorer",
		"task": float64(42),
	})
	if err != nil || len(specs) != 1 || specs[0].Task != "42" {
		t.Fatalf("numeric task coerce = %#v err=%v", specs, err)
	}
	if _, err := parseCodingSpawnSpecs(map[string]interface{}{"role": "worker", "task": "write"}); err == nil {
		t.Fatal("worker without files write-set must be rejected")
	}
	specs, err = parseCodingSpawnSpecs(map[string]interface{}{
		"role":  "worker",
		"task":  "write helper",
		"files": []interface{}{"src/helper.go"},
	})
	if err != nil || len(specs) != 1 || specs[0].Role != codingRoleWorker || len(specs[0].Files) != 1 {
		t.Fatalf("worker with files = %#v err=%v", specs, err)
	}

	_, err = parseCodingSpawnSpecs(map[string]interface{}{
		"agents": []interface{}{
			map[string]interface{}{"task": "1"},
			map[string]interface{}{"task": "2"},
			map[string]interface{}{"task": "3"},
			map[string]interface{}{"task": "4"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "max parallel") {
		t.Fatalf("expected max parallel error, got %v", err)
	}
}

func TestShouldParallelizeCodingSpawn(t *testing.T) {
	if shouldParallelizeCodingSpawn([]codingSpawnSpec{{Role: codingRoleExplorer, Task: "a"}}) {
		t.Fatal("single agent should not parallelize")
	}
	if !shouldParallelizeCodingSpawn([]codingSpawnSpec{
		{Role: codingRoleExplorer, Task: "a"},
		{Role: codingRoleExplorer, Task: "b"},
	}) {
		t.Fatal("multi explorer should parallelize")
	}
	if shouldParallelizeCodingSpawn([]codingSpawnSpec{
		{Role: codingRoleExplorer, Task: "a"},
		{Role: codingRoleWorker, Task: "b", Files: []string{"a.go"}},
	}) {
		t.Fatal("mixed with worker must be sequential")
	}
	if shouldParallelizeCodingSpawn([]codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"a.go"}},
		{Role: codingRoleWorker, Task: "b", Files: []string{"b.go"}},
	}) {
		t.Fatal("inspection parallelizer must never treat workers as read-only children")
	}
	if !shouldParallelizeCodingSpawn([]codingSpawnSpec{
		{Role: codingRoleReviewer, Task: "a"},
		{Role: codingRoleReviewer, Task: "b"},
	}) {
		t.Fatal("read-only reviewers may parallelize")
	}
}

func TestCanSpawnCodingAgentDepthAndRole(t *testing.T) {
	root := &CodingSubAgent{fullEnvironment: true, nestDepth: 0}
	if !root.canSpawnCodingAgent() {
		t.Fatal("root full env should spawn")
	}
	child := &CodingSubAgent{fullEnvironment: true, nestDepth: 1, role: codingRoleWorker}
	if child.canSpawnCodingAgent() {
		t.Fatal("depth 1 must not spawn")
	}
	explorer := &CodingSubAgent{fullEnvironment: true, nestDepth: 0, role: codingRoleExplorer}
	if explorer.canSpawnCodingAgent() {
		t.Fatal("explorer root should not spawn")
	}
	nonFull := &CodingSubAgent{fullEnvironment: false, nestDepth: 0}
	if nonFull.canSpawnCodingAgent() {
		t.Fatal("non-full env should not spawn")
	}
}

func TestToolAllowedForRole(t *testing.T) {
	ex := &CodingSubAgent{role: codingRoleExplorer, nestDepth: 1}
	if !ex.toolAllowedForRole("read_file") || !ex.toolAllowedForRole("Glob") || !ex.toolAllowedForRole("ocr_recognize") {
		t.Fatal("explorer should read/search/ocr")
	}
	if ok, _ := ex.toolCallAllowedForRole("ocr_recognize", map[string]interface{}{"output_path": "ocr.txt"}); ok {
		t.Fatal("explorer OCR output_path must not write")
	}
	if ex.toolAllowedForRole("write_file") || ex.toolAllowedForRole("edit_file") || ex.toolAllowedForRole("bash") {
		t.Fatal("explorer must not write or bash")
	}
	if ex.toolAllowedForRole(codingSubAgentSpawnToolName) {
		t.Fatal("explorer must not spawn")
	}

	rev := &CodingSubAgent{role: codingRoleReviewer, nestDepth: 1}
	if !rev.toolAllowedForRole("git_diff") || !rev.toolAllowedForRole("ocr_recognize") {
		t.Fatal("reviewer should inspect git diff and OCR images")
	}
	if rev.toolAllowedForRole("write_file") || rev.toolAllowedForRole("edit_file") {
		t.Fatal("reviewer must not write")
	}
	// Reviewer bash is definition-visible but execution-gated: the whitelist
	// in codingagent admits read-only validation forms only.
	if !rev.toolAllowedForRole("bash") {
		t.Fatal("reviewer should see bash for validation (whitelist-gated)")
	}
	if ok, _ := rev.toolCallAllowedForRole("bash", map[string]interface{}{"command": "go test ./..."}); !ok {
		t.Fatal("reviewer bash should run read-only validation (go test)")
	}
	for _, denied := range []string{"rm -rf /", "echo x > build.log", "git commit -m w", "python -c 'import os'"} {
		if ok, _ := rev.toolCallAllowedForRole("bash", map[string]interface{}{"command": denied}); ok {
			t.Fatalf("reviewer bash %q must be denied", denied)
		}
	}
	for _, key := range []string{"save_path", "output", "dest", "path", "filename"} {
		if ok, _ := rev.toolCallAllowedForRole("web_fetch", map[string]interface{}{key: "report.pdf"}); ok {
			t.Fatalf("reviewer web_fetch %s must not write", key)
		}
	}

	worker := &CodingSubAgent{fullEnvironment: true, nestDepth: 0, role: codingRoleWorker}
	if !worker.toolAllowedForRole("write_file") || !worker.toolAllowedForRole(codingSubAgentSpawnToolName) {
		t.Fatal("root worker should write and spawn")
	}
	nestedWorker := &CodingSubAgent{fullEnvironment: true, nestDepth: 1, role: codingRoleWorker}
	if nestedWorker.toolAllowedForRole(codingSubAgentSpawnToolName) {
		t.Fatal("nested worker must not spawn")
	}
}

func TestNestedCodingSpawnUsesRoleIterationBudget(t *testing.T) {
	loopCtx := NewLoopContext("spawn-budget", 180, nil)
	root := &codingSubAgentCallbacks{subagent: &CodingSubAgent{fullEnvironment: true, nestDepth: 0, loopCtx: loopCtx}}
	if got := root.GetMaxIterations(); got != 180 {
		t.Fatalf("root budget = %d, want parent loopCtx 180", got)
	}

	cases := []struct {
		role codingSubAgentRole
		want int
	}{
		{codingRoleExplorer, codingSpawnRoleMaxIterations(codingRoleExplorer)},
		{codingRoleReviewer, codingSpawnRoleMaxIterations(codingRoleReviewer)},
		{codingRoleWorker, codingSpawnRoleMaxIterations(codingRoleWorker)},
		{"", codingSpawnRoleMaxIterations(codingRoleWorker)},
	}
	for _, tc := range cases {
		cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
			fullEnvironment: true, nestDepth: 1, role: tc.role, loopCtx: loopCtx,
		}}
		got := cb.GetMaxIterations()
		want := config.EffectiveMaxIterations(tc.want)
		if got != want {
			t.Fatalf("nested role %q budget = %d, want role cap %d (not parent 180)", tc.role, got, want)
		}
	}
}

func TestBuildToolsIncludesSpawnForFullEnvRoot(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true, nestDepth: 0},
		task:     &TaskItem{Index: 1, Title: "T", Description: "do work"},
	}
	tools := cb.BuildTools("implement feature")
	names := map[string]bool{}
	for _, d := range tools {
		fn, _ := d["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	if !names[codingSubAgentSpawnToolName] {
		t.Fatalf("full-env root BuildTools missing %s; got %#v", codingSubAgentSpawnToolName, names)
	}
	if !names["web_search"] || !names["read_file"] {
		t.Fatalf("expected baseline tools, got %#v", names)
	}
}

func TestBuildToolsExplorerFiltersWrites(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath:     t.TempDir(),
			fullEnvironment: false,
			nestDepth:       1,
			role:            codingRoleExplorer,
		},
		task: &TaskItem{Index: 1, Title: "Explore", Description: "map code"},
	}
	tools := cb.BuildTools("map auth")
	names := map[string]bool{}
	for _, d := range tools {
		fn, _ := d["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	if names["write_file"] || names["edit_file"] || names["edit_lines"] || names["bash"] {
		t.Fatalf("explorer tools leaked writes/bash: %#v", names)
	}
	if !names["read_file"] || !names["Glob"] || !names["ocr_recognize"] {
		t.Fatalf("explorer missing read/OCR tools: %#v", names)
	}
	if names[codingSubAgentSpawnToolName] {
		t.Fatal("explorer must not expose spawn")
	}
}

func TestCodingSpawnLocalPathsEqual(t *testing.T) {
	dir := t.TempDir()
	if !codingSpawnLocalPathsEqual(dir, dir) {
		t.Fatal("same path should compare equal")
	}
	if codingSpawnLocalPathsEqual(dir, "") || codingSpawnLocalPathsEqual("", dir) {
		t.Fatal("empty path must not compare equal")
	}
}

func TestIsolatedWorkerShouldKeepWorktree(t *testing.T) {
	if isolatedWorkerShouldKeepWorktree(nil, &CodingSubAgentResult{FilesModified: []string{"a.go"}}) != true {
		t.Fatal("audit files should keep the worktree")
	}
	if isolatedWorkerShouldKeepWorktree(&codingWorkbenchWorktree{}, &CodingSubAgentResult{}) {
		t.Fatal("empty unused worktree should not be kept")
	}
	if !isolatedWorkerShouldKeepWorktree(&codingWorkbenchWorktree{created: true}, &CodingSubAgentResult{}) {
		t.Fatal("created worktree with no probeable path must be kept")
	}
	if !isolatedWorkerShouldKeepWorktree(&codingWorkbenchWorktree{created: true, Path: t.TempDir()}, &CodingSubAgentResult{}) {
		t.Fatal("git status failure must keep the worktree")
	}
}

func TestCanParallelizeIsolatedWorkers(t *testing.T) {
	project := t.TempDir()
	if !canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"src/a.go"}},
		{Role: codingRoleWorker, Task: "b", Files: []string{"src/b.go"}},
	}) {
		t.Fatal("two isolated workers with disjoint files should parallelize")
	}
	if canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"src/shared.go"}},
		{Role: codingRoleWorker, Task: "b", Files: []string{"src/shared.go"}},
	}) {
		t.Fatal("overlapping write-sets must not parallelize")
	}
	if canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"src/a.go"}},
		{Role: codingRoleWorker, Task: "b", Files: []string{"src/"}},
	}) {
		t.Fatal("file vs containing directory must not parallelize")
	}
	if canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"a.go"}},
		{Role: codingRoleExplorer, Task: "inspect"},
	}) {
		t.Fatal("mixed explorer+worker must stay sequential")
	}
	if canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"a.go"}},
		{Role: codingRoleWorker, Task: "b", Files: []string{"b.go"}},
		{Role: codingRoleWorker, Task: "c", Files: []string{"c.go"}},
	}) {
		t.Fatal("more than two isolated workers must stay sequential")
	}
	if canParallelizeIsolatedWorkers(project, []codingSpawnSpec{
		{Role: codingRoleWorker, Task: "a", Files: []string{"a.go"}},
	}) {
		t.Fatal("a single worker has nothing to parallelize")
	}
}

func TestValidateIsolatedWorkerSpecs(t *testing.T) {
	project := t.TempDir()
	if err := validateIsolatedWorkerSpecs(project, []codingSpawnSpec{{
		Role: codingRoleWorker, Task: "write", Files: []string{"src/helper.go"},
	}}); err != nil {
		t.Fatalf("declared worker files should validate, got %v", err)
	}
	if err := validateIsolatedWorkerSpecs(project, []codingSpawnSpec{{
		Role: codingRoleWorker, Task: "write", Files: []string{"src/*.go"},
	}}); err == nil {
		t.Fatal("wildcard write-set must be rejected")
	}
	if err := validateIsolatedWorkerSpecs(project, []codingSpawnSpec{{
		Role: codingRoleExplorer, Task: "inspect",
	}}); err != nil {
		t.Fatalf("inspection spec should skip write-set, got %v", err)
	}
}

func TestRunNestedCodingAgentWorkerRequiresIsolate(t *testing.T) {
	parent := &CodingSubAgent{fullEnvironment: true, projectPath: t.TempDir()}
	res := parent.runNestedCodingAgent(codingSpawnSpec{
		Role: codingRoleWorker, Task: "write helper", Files: []string{"src/a.go"},
	}, nil, nil)
	if res == nil || res.Status != TaskExecFailed || !strings.Contains(res.Error, "isolated workspace") {
		t.Fatalf("worker without isolate must fail closed, got %#v", res)
	}
	res = parent.runNestedCodingAgent(codingSpawnSpec{
		Role: codingRoleWorker, Task: "write helper", Files: []string{"src/a.go"}, projectPath: parent.projectPath,
	}, nil, nil)
	if res == nil || res.Status != TaskExecFailed || !strings.Contains(res.Error, "primary project") {
		t.Fatalf("worker isolate equal to primary must fail closed, got %#v", res)
	}
}

func TestNestedCodingAgentDoesNotInheritCallbackControlPlaneState(t *testing.T) {
	parent := &CodingSubAgent{fullEnvironment: true, projectPath: t.TempDir()}
	parentCB := &codingSubAgentCallbacks{subagent: parent, task: &TaskItem{Title: "fix bug"}}
	_ = parentCB.BuildToolsForModelRequest("fix bug", 0)
	parentCB.localization.setForRevision(CodingSubAgentLocalizationEvidence{RootCauseFile: "root.go"}, parentCB.currentControlPlaneRevision())
	parentCB.todos.bindControlPlaneRevision(parentCB.currentControlPlaneRevision())
	_, _ = parentCB.todos.applyTodoWriteCAS([]codingAgentTodoItem{{ID: "1", Content: "parent todo", Status: codingAgentTodoInProgress}}, false, 1, 0, true)

	child := NewCodingSubAgent(parent.handler, parent.cfg, parent.httpClient, parent.projectPath, parent.loopCtx)
	childCB := newCodingSubAgentCallbacks(child, &TaskItem{Title: "child inspect"}, "", "", nil)
	if childCB.currentControlPlaneRevision() != 0 || childCB.localizationForCurrentControlPlaneRevision() != nil {
		t.Fatalf("child must begin with independent control-plane state: revision=%d evidence=%#v", childCB.currentControlPlaneRevision(), childCB.localizationForCurrentControlPlaneRevision())
	}
	if got := childCB.todos.controlPlaneSnapshot(); got.Revision != 0 || got.Version != 0 || len(got.Items) != 0 {
		t.Fatalf("child inherited parent todo state: %+v", got)
	}
}

func TestNestedCodingAgentsUseRestrictedChildLoopContexts(t *testing.T) {
	parentLoop := NewLoopContext("parent-loop", 91, nil)
	parentLoop.UserID = "parent-user"
	parentLoop.Runtime.RequestID = "parent-request"
	parentLoop.Runtime.PolicyOwnerID = "parent-owner"
	parentLoop.CodingTaskIngressToken = "parent-ingress"
	parentLoop.CodingAttachments = []agent.MessageAttachment{{}}
	parentLoop.WorkflowID = "parent-workflow"
	parentLoop.codeSessionID = "parent-preview"

	localParent := &CodingSubAgent{
		fullEnvironment: true,
		projectPath:     t.TempDir(),
		loopCtx:         parentLoop,
		scopeApproval:   newScopeApprovalState(nil, true),
	}
	localChild := localParent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleExplorer, Task: "inspect"}, nil)
	if localChild.loopCtx == nil || localChild.loopCtx == parentLoop {
		t.Fatal("local detached child must receive a fresh loop context")
	}
	if localChild.scopeApproval != nil {
		t.Fatal("local child must not inherit parent scope approval")
	}
	assertRestrictedCodingChildLoopContext(t, localChild.loopCtx, parentLoop)

	remoteParent := &RemoteCodingSubAgent{
		loopCtx:              parentLoop,
		highRiskApproval:     newRemoteHighRiskApprovalState(nil, true),
		sourcePreviewEnabled: true,
	}
	remoteChild := remoteParent.newReadOnlyNestedRemoteCodingAgent(codingSpawnSpec{Role: codingRoleReviewer, Task: "review"}, nil)
	if remoteChild.loopCtx == nil || remoteChild.loopCtx == parentLoop {
		t.Fatal("remote detached child must receive a fresh loop context")
	}
	if remoteChild.highRiskApproval != nil {
		t.Fatal("remote child must not inherit parent high-risk approval")
	}
	assertRestrictedCodingChildLoopContext(t, remoteChild.loopCtx, parentLoop)
}

func TestCodingChildLoopCancellationBoundary(t *testing.T) {
	parent := NewLoopContext("parent-loop", 0, nil)
	synchronous := newCodingChildExecutionContext(parent, nil, false)
	detached := newCodingChildExecutionContext(parent, nil, true)
	defer synchronous.release()
	defer detached.release()

	parent.Cancel()
	deadline := time.After(time.Second)
	for !synchronous.loopCtx.IsCancelled() {
		select {
		case <-deadline:
			t.Fatal("parent cancellation must reach synchronous child bridge")
		case <-time.After(time.Millisecond):
		}
	}
	if detached.loopCtx.IsCancelled() {
		t.Fatal("parent cancellation must not cancel detached child loop context")
	}
}

func TestCodingChildTraceAndIngressAreIndependentFromParent(t *testing.T) {
	parent := NewLoopContext("parent-loop", 0, nil)
	parent.UserID = "parent-user"
	parent.Runtime.RequestID = "parent-request"
	parent.Runtime.PolicyOwnerID = "parent-owner"
	parent.CodingTaskIngressToken = "parent-ingress"
	childExecution := newCodingChildExecutionContext(parent, nil, true)
	defer childExecution.release()

	ctx, finish, err := codingLoopLLMRequestContext(nil, childExecution.loopCtx, "coding-child-test", 1)
	if err != nil {
		t.Fatalf("child request context: %v", err)
	}
	defer finish(nil)
	trace, ok := llm.RequestTraceFromContext(ctx)
	if !ok {
		t.Fatal("child request context must carry a trace")
	}
	if trace.LoopID != childExecution.loopCtx.ID || trace.LoopID == parent.ID {
		t.Fatalf("child trace loop=%q parent=%q child=%q", trace.LoopID, parent.ID, childExecution.loopCtx.ID)
	}
	if trace.OwnerID != "" || trace.RequestID != "" {
		t.Fatalf("child trace inherited parent request identity: %+v", trace)
	}
	if (&RemoteCodingSubAgent{nestDepth: 1}).mayReadDesktopCodingIngress() {
		t.Fatal("nested remote child must never read desktop root ingress")
	}
	if !(&RemoteCodingSubAgent{}).mayReadDesktopCodingIngress() {
		t.Fatal("root remote agent remains eligible for authenticated ingress handling")
	}
}

func TestNestedWorkersReceiveChildScopedApprovals(t *testing.T) {
	parentLoop := NewLoopContext("parent-loop", 0, nil)
	localParent := &CodingSubAgent{
		loopCtx:       parentLoop,
		projectPath:   t.TempDir(),
		scopeApproval: newScopeApprovalState(nil, true),
	}
	localIsolate := t.TempDir()
	child := NewCodingSubAgent(nil, corelib.MaclawLLMConfig{}, nil, localIsolate, NewLoopContext("child", 0, nil))
	child.nestDepth, child.role = 1, codingRoleWorker
	child.setNestedWorkerScopeApproval(nil)
	if child.scopeApproval == nil || child.scopeApproval == localParent.scopeApproval || child.scopeApproval.fullAccess {
		t.Fatal("local worker requires a fresh, non-full-access approval state")
	}
	if !child.scopeApproval.isApproved(localIsolate) {
		t.Fatal("local worker isolate root must be the only pre-approved scope")
	}

	remoteParent := &RemoteCodingSubAgent{highRiskApproval: newRemoteHighRiskApprovalState(nil, true)}
	remoteChild := &RemoteCodingSubAgent{projectDir: "/isolated", nestDepth: 1, role: codingRoleWorker}
	remoteChild.setNestedRemoteWorkerApproval(nil)
	if remoteChild.highRiskApproval == nil || remoteChild.highRiskApproval == remoteParent.highRiskApproval || remoteChild.highRiskApproval.highRiskFullAccess || remoteChild.highRiskApproval.pathFullAccess {
		t.Fatal("remote worker requires a fresh, non-full-access approval state")
	}
	remoteChild.highRiskApproval.mu.Lock()
	remoteRootApproved := remoteChild.highRiskApproval.isApprovedLocked("/isolated")
	remoteChild.highRiskApproval.mu.Unlock()
	if !remoteRootApproved {
		t.Fatal("remote worker isolate root must be the only pre-approved scope")
	}
}

func TestNestedWorkerInheritsTaskCommandAllowanceWithoutPathTrust(t *testing.T) {
	localParent := &CodingSubAgent{
		projectPath:   t.TempDir(),
		scopeApproval: newScopeApprovalState(nil, false),
	}
	localParent.scopeApproval.grantHighRiskFullAccess()
	localChild := NewCodingSubAgent(nil, corelib.MaclawLLMConfig{}, nil, t.TempDir(), NewLoopContext("child", 0, nil))
	localChild.nestDepth, localChild.role = 1, codingRoleWorker
	localChild.setNestedWorkerScopeApproval(nil)
	inheritLocalTaskCommandAllowance(localParent, localChild)
	if !localChild.scopeApproval.highRiskApproved() {
		t.Fatal("local worker must inherit the current task command allowance")
	}
	if localChild.scopeApproval.pathFullAccessGranted() {
		t.Fatal("local worker must not inherit path full access")
	}
	ownerParent := &CodingSubAgent{permissionOwnerID: "task-tab-user", projectPath: t.TempDir()}
	ownerChild := ownerParent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleExplorer}, nil)
	if ownerChild.permissionOwnerID != "task-tab-user" {
		t.Fatalf("nested child owner=%q", ownerChild.permissionOwnerID)
	}
	if ownerChild.loopCtx != nil && strings.TrimSpace(ownerChild.loopCtx.UserID) == "task-tab-user" {
		t.Fatal("nested child loop must stay separate from the task tab owner")
	}

	remoteParent := &RemoteCodingSubAgent{highRiskApproval: newRemoteHighRiskApprovalState(nil, true)}
	remoteChild := &RemoteCodingSubAgent{projectDir: "/isolated", nestDepth: 1, role: codingRoleWorker}
	remoteChild.setNestedRemoteWorkerApproval(nil)
	inheritRemoteTaskCommandAllowance(remoteParent, remoteChild)
	if !remoteChild.highRiskApproval.highRiskApproved() {
		t.Fatal("remote worker must inherit full-control command auto-allow")
	}
	if remoteChild.highRiskApproval.pathApproved() {
		t.Fatal("remote worker must not inherit path full access")
	}

	askParent := &RemoteCodingSubAgent{highRiskApproval: newRemoteHighRiskApprovalState(nil, false)}
	askChild := &RemoteCodingSubAgent{projectDir: "/isolated", nestDepth: 1, role: codingRoleWorker}
	askChild.setNestedRemoteWorkerApproval(nil)
	inheritRemoteTaskCommandAllowance(askParent, askChild)
	if askChild.highRiskApproval.highRiskApproved() {
		t.Fatal("ask mode without 以后允许 must still prompt the worker")
	}
}

func TestReadOnlyChildAdmissionDoesNotRetainParentSemanticIdentity(t *testing.T) {
	parentIdentity := &trustedCodingInvocationIdentity{
		RootTaskID: "parent-root", TenantID: "tenant", PrincipalID: "principal", SessionID: "session",
	}
	parent := &CodingSubAgent{
		role:                      codingRoleExplorer,
		dynamicInvocationIdentity: parentIdentity,
		staticShadowPlan:          &codingStaticPlanPreparation{},
	}
	child := *parent
	child.prepareAdmittedReadOnlyChildSemanticState(codingruntime.ExecutionRequest{})
	if child.dynamicInvocationIdentity != nil || child.staticShadowPlan != nil || child.staticWorkspaceBinding.complete() || child.verifiedTaskHandle != nil || child.verifiedTaskRelationService != nil {
		t.Fatalf("local child retained parent semantic state: %#v", child)
	}

	remoteParent := &RemoteCodingSubAgent{
		role:                      codingRoleExplorer,
		dynamicInvocationIdentity: parentIdentity,
	}
	remoteChild := *remoteParent
	remoteChild.prepareAdmittedReadOnlyChildSemanticState(codingruntime.ExecutionRequest{})
	if remoteChild.dynamicInvocationIdentity != nil || remoteChild.verifiedTaskHandle != nil || remoteChild.verifiedTaskRelationService != nil {
		t.Fatalf("remote child retained parent semantic state: %#v", remoteChild)
	}
}

func TestAdmittedLocalChildShadowPlanCannotReuseParentWorkspaceBinding(t *testing.T) {
	identity := &trustedCodingInvocationIdentity{
		RootTaskID: "root", TurnID: "child-turn", TenantID: "tenant", PrincipalID: "principal", SessionID: "session",
	}
	child := &CodingSubAgent{
		dynamicInvocationIdentity: identity,
		staticWorkspaceBinding:    codingStaticWorkspaceBinding{WorkspaceHandle: "parent-workspace", HostKind: "local"},
	}
	request := codingruntime.ExecutionRequest{Attempt: codingruntime.Attempt{Policy: codingruntime.PolicySnapshot{ReadOnly: true}}}
	child.staticWorkspaceBinding = codingStaticWorkspaceBinding{}
	prepared := prepareAdmittedLocalChildStaticShadowPlan(child, request)
	if prepared == nil {
		t.Fatal("child without workspace binding must still expose catalog-incomplete shadow plan")
	}
	if len(prepared.Plan.Selections) != 0 || len(prepared.Plan.Unmet) == 0 {
		t.Fatalf("child shadow plan must not reuse parent workspace: %#v", prepared.Plan)
	}
}

func assertRestrictedCodingChildLoopContext(t *testing.T, child, parent *LoopContext) {
	t.Helper()
	if child.ID == "" || child.ID == parent.ID {
		t.Fatalf("child diagnostic loop ID must be fresh: child=%q parent=%q", child.ID, parent.ID)
	}
	if child.UserID != "" || child.Runtime.RequestID != "" || child.Runtime.PolicyOwnerID != "" || child.CodingTaskIngressToken != "" {
		t.Fatalf("child inherited parent identity/ingress state: %+v", child)
	}
	if len(child.CodingAttachments) != 0 || child.WorkflowID != "" || child.codeSessionID != "" {
		t.Fatalf("child inherited parent attachment/workflow/preview state: %+v", child)
	}
}

func TestExecuteIsolatedWorkerSpawnRequiresGitRepo(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{fullEnvironment: true, projectPath: t.TempDir()},
	}
	res := cb.executeSpawnCodingAgent(map[string]interface{}{
		"role":  "worker",
		"task":  "add helper",
		"files": []interface{}{"src/helper.go"},
	})
	if res.Outcome != codingToolOutcomeFailed || !strings.Contains(res.Text, "git repository") {
		t.Fatalf("non-git worker spawn = %#v", res)
	}
	res = cb.executeSpawnCodingAgent(map[string]interface{}{
		"agents": []interface{}{
			map[string]interface{}{"role": "worker", "task": "a", "files": []interface{}{"src/a.go"}},
			map[string]interface{}{"role": "worker", "task": "b", "files": []interface{}{"src/b.go"}},
		},
	})
	if res.Outcome != codingToolOutcomeFailed || !strings.Contains(res.Text, "git repository") {
		t.Fatalf("non-git parallel worker spawn = %#v", res)
	}
}

func TestExecuteSpawnBlockedAtDepth(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{fullEnvironment: true, nestDepth: 1, role: codingRoleWorker},
	}
	res := cb.executeSpawnCodingAgent(map[string]interface{}{
		"role": "explorer",
		"task": "should fail",
	})
	if res.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("outcome=%v text=%s", res.Outcome, res.Text)
	}
	if !strings.Contains(res.Text, "unavailable") {
		t.Fatalf("text=%s", res.Text)
	}
}

func TestFormatAdmittedReadOnlyChildHandlesReturnsHandoffOnly(t *testing.T) {
	text := formatAdmittedReadOnlyChildHandles([]codingruntime.ChildTaskHandle{{
		TaskID: "child-1", Name: "explorer", Status: codingruntime.TaskQueued,
	}})
	if !strings.Contains(text, "child-1") || !strings.Contains(text, "fresh parent attempt") {
		t.Fatalf("handoff text=%q", text)
	}
	if strings.Contains(text, "completed") {
		t.Fatalf("admission response must not claim child completion: %q", text)
	}
}

func TestBuildFullEnvPreambleMentionsSpawn(t *testing.T) {
	preamble := buildFullCodingEnvironmentPromptPreamble()
	if !strings.Contains(preamble, codingSubAgentSpawnToolName) {
		t.Fatal("preamble should document spawn_coding_agent")
	}
	if !strings.Contains(preamble, "explorer") || !strings.Contains(preamble, "reviewer") || !strings.Contains(preamble, "files") {
		t.Fatal("preamble should list roles and worker files contract")
	}
	if !strings.Contains(preamble, "不重叠") || !strings.Contains(preamble, "远程 worker 一律顺序") {
		t.Fatal("preamble should document local parallel workers and sequential remote workers")
	}
	nested := buildNestedFullCodingEnvironmentPromptPreamble()
	if strings.Contains(nested, codingSubAgentSpawnToolName) {
		t.Fatal("nested worker preamble must not advertise spawn")
	}
}

func TestLocalInspectionRoleSystemPrompt(t *testing.T) {
	p := buildLocalInspectionRoleSystemPrompt("D:/repo", codingRoleExplorer, "map auth")
	if !strings.Contains(p, "Local Inspection SubAgent") {
		t.Fatal("expected inspection header")
	}
	if strings.Contains(p, "write_file") || strings.Contains(p, "edit_file") {
		t.Fatal("inspection prompt must not advertise write tools")
	}
	if !strings.Contains(p, "map auth") {
		t.Fatal("expected req context")
	}
	if !strings.Contains(p, "ocr_recognize") || !strings.Contains(p, "省略 output_path") {
		t.Fatal("inspection prompt should document read-only OCR use")
	}
}

func TestFinishInspectionRoleTaskRequiresEvidence(t *testing.T) {
	sa := &CodingSubAgent{nestDepth: 1, role: codingRoleExplorer, projectPath: t.TempDir()}
	cb := &codingSubAgentCallbacks{subagent: sa, task: &TaskItem{Index: 1, Title: "explore"}}
	// No tool activity → fail.
	got := sa.finishInspectionRoleTask(cb, cb.task, "explore", agent.LoopResult{
		Text: "looked around", Iterations: 1, ToolCalls: 0,
	})
	if got.Status != TaskExecFailed {
		t.Fatalf("expected fail without tools, got %+v", got)
	}
	// With a read audit → pass.
	cb.filesRead = map[string]bool{"a.go": true}
	// Ensure tool call count is positive via LoopResult.
	got = sa.finishInspectionRoleTask(cb, cb.task, "explore", agent.LoopResult{
		Text: "found a.go", Iterations: 2, ToolCalls: 2,
	})
	if got.Status != TaskExecPassed {
		t.Fatalf("expected pass with read evidence, got status=%s err=%s", got.Status, got.Error)
	}
	if !strings.Contains(got.Summary, "inspection-only") {
		t.Fatalf("expected inspection note, summary=%q", got.Summary)
	}
}

func TestFinishInspectionRoleTaskHardExitDoesNotUseModelProse(t *testing.T) {
	sa := &CodingSubAgent{nestDepth: 1, role: codingRoleExplorer, projectPath: t.TempDir()}
	cb := &codingSubAgentCallbacks{subagent: sa, task: &TaskItem{Index: 1, Title: "explore"}}
	cb.filesRead = map[string]bool{"a.go": true}
	prose := "已完成探查，没有发现问题。"
	got := sa.finishInspectionRoleTask(cb, cb.task, "explore", agent.LoopResult{
		Text: prose, HardExit: true, Iterations: 2, ToolCalls: 2,
	})
	if got.Status != TaskExecFailed {
		t.Fatalf("status=%s, want failed", got.Status)
	}
	if got.Error != "模型连续返回空响应，任务中断" {
		t.Fatalf("error=%q, model prose must not be the cause", got.Error)
	}
	if strings.Contains(got.Error, prose) {
		t.Fatalf("error reused model prose: %q", got.Error)
	}
	named := sa.finishInspectionRoleTask(cb, cb.task, "explore", agent.LoopResult{
		Text: prose, Error: "工具 bash 连续失败 3 次，已停止执行。", HardExit: true, Iterations: 2, ToolCalls: 2,
	})
	if !strings.Contains(named.Error, "连续失败") {
		t.Fatalf("named hard-exit cause was replaced: %q", named.Error)
	}
}

func TestCodingNestedChildUsesReviewModelForReadOnlyInvestigation(t *testing.T) {
	parent := corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coder", RouteSource: "base"}
	review := corelib.MaclawLLMConfig{URL: "https://review.example/v1", Model: "deepseek-reasoner", RouteSource: "base", Profile: "coding"}
	got := codingNestedChildLLMConfig(parent, review, codingRoleExplorer)
	if got.Model != "deepseek-reasoner" || got.URL != review.URL || got.RouteSource != codingReviewModelRoute || !got.EnablePromptCache {
		t.Fatalf("explorer child: %+v", got)
	}
	if codingNestedChildLLMConfig(parent, review, codingRoleReviewer).Model != "deepseek-reasoner" {
		t.Fatal("reviewer child lost the review model")
	}
	worker := codingNestedChildLLMConfig(parent, review, codingRoleWorker)
	if worker.Model != "coder" || worker.RouteSource != "base" {
		t.Fatalf("worker must keep the coding model: %+v", worker)
	}
	mcp := review
	mcp.RouteSource = mcpCallerModelRoute
	if got := codingNestedChildLLMConfig(parent, mcp, codingRoleExplorer); got.RouteSource != mcpCallerModelRoute || got.Model != "deepseek-reasoner" {
		t.Fatalf("mcp review pair: %+v", got)
	}
	if got := codingNestedChildLLMConfig(parent, corelib.MaclawLLMConfig{}, codingRoleExplorer); got.Model != "coder" {
		t.Fatalf("empty review pair must stay on the coding model: %+v", got)
	}
}

func TestReadOnlyChildConstructorUsesReviewModel(t *testing.T) {
	prev := codingReviewModelForChild
	t.Cleanup(func() { codingReviewModelForChild = prev })
	codingReviewModelForChild = func(h *IMMessageHandler, ownerID string) corelib.MaclawLLMConfig {
		if h == nil || ownerID != "owner-1" {
			t.Fatalf("resolver called handler=%v owner=%q", h != nil, ownerID)
		}
		return corelib.MaclawLLMConfig{URL: "https://review.example/v1", Model: "review-model"}
	}
	parent := &CodingSubAgent{
		handler:           &IMMessageHandler{},
		cfg:               corelib.MaclawLLMConfig{URL: "https://coding.example/v1", Model: "coder"},
		permissionOwnerID: "owner-1",
		projectPath:       t.TempDir(),
	}
	child := parent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleExplorer, Task: "find the nil panic"}, nil)
	if child == nil || child.cfg.Model != "review-model" || child.cfg.RouteSource != codingReviewModelRoute || !child.reviewModelLocked {
		t.Fatalf("background child missing review lock: nil=%v", child == nil)
	}
	worker := parent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleWorker, Task: "edit"}, nil)
	if worker.reviewModelLocked || worker.cfg.Model != "coder" {
		t.Fatalf("worker must keep the coding model unlocked: %+v locked=%v", worker.cfg, worker.reviewModelLocked)
	}
	codingReviewModelForChild = func(*IMMessageHandler, string) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{}
	}
	fallback := parent.newReadOnlyNestedCodingAgent(codingSpawnSpec{Role: codingRoleExplorer, Task: "find the nil panic"}, nil)
	if fallback.reviewModelLocked || fallback.cfg.Model != "coder" {
		t.Fatalf("unusable review must stay on the coding model unlocked: %+v locked=%v", fallback.cfg, fallback.reviewModelLocked)
	}
	remoteParent := &RemoteCodingSubAgent{
		handler: parent.handler, cfg: parent.cfg, permissionOwnerID: "owner-1",
	}
	codingReviewModelForChild = func(h *IMMessageHandler, ownerID string) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{URL: "https://review.example/v1", Model: "review-model", RouteSource: mcpCallerModelRoute}
	}
	remoteChild := remoteParent.newReadOnlyNestedRemoteCodingAgent(codingSpawnSpec{Role: codingRoleExplorer, Task: "find the nil panic"}, nil)
	if remoteChild == nil || remoteChild.cfg.Model != "review-model" || remoteChild.cfg.RouteSource != mcpCallerModelRoute || !remoteChild.reviewModelLocked {
		t.Fatalf("remote background child cfg: %+v", remoteChild)
	}
}

func TestReviewChildRouteTurnKeepsReviewModel(t *testing.T) {
	app := &App{}
	app.ohModules.modelRouter = llm.NewModelRouter(map[string]llm.ModelRoute{
		string(llm.TaskReasoning): {Model: "routed-coder"},
	})
	cfg := corelib.MaclawLLMConfig{
		URL: "https://review.example/v1", Model: "deepseek-reasoner",
		Profile: "coding", RouteSource: codingReviewModelRoute,
	}
	h := &IMMessageHandler{app: app}
	if got := h.routeCodingLLMConfig(llm.TaskReasoning, cfg); got.Model != "deepseek-reasoner" || got.RouteSource != codingReviewModelRoute {
		t.Fatalf("reasoning route replaced the review model: %+v", got)
	}
	cb := &codingSubAgentCallbacks{subagent: NewCodingSubAgent(h, cfg, nil, "", nil)}
	routed, decision, applied := cb.RouteTurn("why does this panic")
	if !applied || routed.Model != "deepseek-reasoner" || decision.Source == "route" || !strings.Contains(decision.Reason, "review model kept") {
		t.Fatalf("route turn replaced the review model: cfg=%+v decision=%+v applied=%v", routed, decision, applied)
	}
}

func TestReviewChildRouteTurnKeepsHubReviewModel(t *testing.T) {
	app := &App{}
	app.ohModules.modelRouter = llm.NewModelRouter(map[string]llm.ModelRoute{
		string(llm.TaskReasoning): {Model: "routed-coder", URL: "https://routed.example/v1"},
	})
	cfg := corelib.MaclawLLMConfig{
		URL: "https://hub.example.com/api/llm/v1", Model: "mid",
		Profile: "coding", RouteSource: codingReviewModelRoute,
	}
	h := &IMMessageHandler{app: app}
	loop := &LoopContext{WorkflowAgentLoop: true, WorkflowType: "coding", WorkflowPhaseKind: "execution"}
	cb := &codingSubAgentCallbacks{subagent: NewCodingSubAgent(h, cfg, nil, "", loop)}
	routed, decision, applied := cb.RouteTurn("why does this panic")
	if !applied || routed.Model != "mid" || routed.URL != cfg.URL || routed.TaskTypeHint != "" || routed.HubManaged {
		t.Fatalf("hub review child took a workload hint: cfg=%+v decision=%+v", routed, decision)
	}
	if !strings.Contains(decision.Reason, "review model kept") {
		t.Fatalf("reason=%q", decision.Reason)
	}
	if kept := cb.subagent.cfg; kept.Model != "mid" || kept.TaskTypeHint != "" {
		t.Fatalf("stored review config changed: %+v", kept)
	}
	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{handler: h, cfg: cfg, loopCtx: loop}}
	routed, decision, applied = remote.RouteTurn("why does this panic")
	if !applied || routed.Model != "mid" || routed.TaskTypeHint != "" || routed.HubManaged || !strings.Contains(decision.Reason, "review model kept") {
		t.Fatalf("remote hub review child: cfg=%+v decision=%+v applied=%v", routed, decision, applied)
	}
	// An MCP caller review pair keeps route source mcp-caller. The lock is
	// what stops Hub from serving a stronger upstream under that same model id.
	mcpCfg := cfg
	mcpCfg.RouteSource = mcpCallerModelRoute
	mcpChild := &codingSubAgentCallbacks{subagent: NewCodingSubAgent(h, mcpCfg, nil, "", loop)}
	mcpChild.subagent.reviewModelLocked = true
	routed, decision, applied = mcpChild.RouteTurn("why does this panic")
	if !applied || routed.Model != "mid" || routed.TaskTypeHint != "" || routed.HubManaged || !strings.Contains(decision.Reason, "review model kept") {
		t.Fatalf("mcp review child took a workload hint: cfg=%+v decision=%+v", routed, decision)
	}
	if kept := mcpChild.subagent.cfg; kept.Model != "mid" || kept.RouteSource != mcpCallerModelRoute || kept.TaskTypeHint != "" {
		t.Fatalf("stored mcp review config changed: %+v", kept)
	}
	mcpRemote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{handler: h, cfg: mcpCfg, loopCtx: loop, reviewModelLocked: true}}
	routed, decision, applied = mcpRemote.RouteTurn("why does this panic")
	if !applied || routed.Model != "mid" || routed.TaskTypeHint != "" || routed.HubManaged || !strings.Contains(decision.Reason, "review model kept") {
		t.Fatalf("remote mcp review child: cfg=%+v decision=%+v applied=%v", routed, decision, applied)
	}
	// The coding parent that selected the same MCP pair is not a review child.
	mcpParent := &codingSubAgentCallbacks{subagent: NewCodingSubAgent(h, mcpCfg, nil, "", loop)}
	routed, decision, applied = mcpParent.RouteTurn("implement the fix")
	if !applied || routed.Model != "mid" || routed.TaskTypeHint == "" || !routed.HubManaged {
		t.Fatalf("mcp coding parent must still take hub hints: cfg=%+v decision=%+v", routed, decision)
	}
}

func ledgerBugInvestigationRoot(t *testing.T) *codingSubAgentCallbacks {
	t.Helper()
	return &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath:     t.TempDir(),
			fullEnvironment: true,
			runtimeAttempt:  &codingruntime.Attempt{AttemptID: "parent-attempt"},
		},
		task: &TaskItem{Title: "fix crash bug", Description: "panic on save"},
	}
}

func TestBugInvestigationRootCannotLocalizeOrEditBeforeReadOnlyChild(t *testing.T) {
	cb := ledgerBugInvestigationRoot(t)
	cb.prevOutputs = []string{codingChildReviewContextHeader + "\nchild said the panic is in save"}
	if !cb.bugInvestigationNeedsReviewChild() {
		t.Fatal("an echoed review header must not authorize the coding-model root")
	}
	report := cb.executeReportLocalization(map[string]interface{}{})
	if report.Outcome != codingToolOutcomeBlocked || !strings.Contains(report.Text, "background read-only") {
		t.Fatalf("report: %+v", report)
	}
	edit := cb.requireLocalizationBeforeExistingBugEdit("bug.go", false)
	if !strings.Contains(edit, "background read-only") {
		t.Fatalf("edit: %q", edit)
	}
	if got := cb.requireLocalizationBeforeExistingBugEdit("new.go", true); got != "" {
		t.Fatalf("a new file stays outside the existing-file gate, got %q", got)
	}
	feature := ledgerBugInvestigationRoot(t)
	feature.task = &TaskItem{Title: "add a settings page", Description: "label and layout"}
	if feature.bugInvestigationNeedsReviewChild() {
		t.Fatal("a feature task must not wait for a review child")
	}
	if got := feature.requireLocalizationBeforeExistingBugEdit("page.go", false); got != "" {
		t.Fatalf("feature edit: %q", got)
	}
}

func TestChildResultReviewKeepsLocalizationGate(t *testing.T) {
	sa := &CodingSubAgent{}
	applyCodingChildResultReview(sa, "  ")
	if sa.childResultReview {
		t.Fatal("blank continuation id marked a review")
	}
	applyCodingChildResultReview(sa, "parent-attempt")
	if !sa.childResultReview {
		t.Fatal("continuation id did not mark the review attempt")
	}
	cb := ledgerBugInvestigationRoot(t)
	cb.subagent.childResultReview = true
	if cb.bugInvestigationNeedsReviewChild() {
		t.Fatal("the host review continuation must file localization itself")
	}
	edit := cb.requireLocalizationBeforeExistingBugEdit("bug.go", false)
	if !strings.Contains(edit, "report_localization") || strings.Contains(edit, "background read-only") {
		t.Fatalf("review continuation edit: %q", edit)
	}
	report := cb.executeReportLocalization(map[string]interface{}{})
	if strings.Contains(report.Text, "background read-only") {
		t.Fatalf("review continuation report: %+v", report)
	}
}

func TestBugInvestigationRootRejectsWorkerAndAdmitsExplorer(t *testing.T) {
	cb := ledgerBugInvestigationRoot(t)
	worker := cb.executeSpawnCodingAgent(map[string]interface{}{
		"role": "worker", "task": "edit the panic", "files": []interface{}{"bug.go"},
	})
	if worker.Outcome != codingToolOutcomeBlocked || !strings.Contains(worker.Text, "background read-only") {
		t.Fatalf("worker: %+v", worker)
	}
	explorer := cb.executeSpawnCodingAgent(map[string]interface{}{
		"role": "explorer", "task": "find the panic",
	})
	if strings.Contains(explorer.Text, "background read-only") || !strings.Contains(explorer.Text, "runtime child admission is unavailable") {
		t.Fatalf("explorer: %+v", explorer)
	}
	cb.subagent.childResultReview = true
	if cb.bugInvestigationNeedsReviewChild() {
		t.Fatal("review continuation must be allowed to spawn a worker")
	}
}

func TestRemoteBugInvestigationRootWaitsForReadOnlyChild(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent:       &RemoteCodingSubAgent{runtimeAttempt: &codingruntime.Attempt{AttemptID: "parent-attempt"}},
		task:        "fix crash bug",
		taskContext: codingChildReviewContextHeader + "\npanic on save",
	}
	if !cb.bugInvestigationNeedsReviewChild() {
		t.Fatal("remote echoed header must not authorize the root")
	}
	if report := cb.executeRemoteReportLocalization(map[string]interface{}{}); !strings.Contains(report, "background read-only") {
		t.Fatalf("remote report: %q", report)
	}
	edit := cb.requireRemoteLocalizationBeforeBugEdit(map[string]interface{}{"path": "bug.go"}, true)
	if !strings.Contains(edit, "background read-only") {
		t.Fatalf("remote edit: %q", edit)
	}
	cb.knownExisting = map[string]bool{"new_helper.go": false}
	if got := cb.requireRemoteLocalizationBeforeBugEdit(map[string]interface{}{"path": "new_helper.go"}, false); got != "" {
		t.Fatalf("known-absent remote file: %q", got)
	}
	worker := cb.executeSpawnRemoteCodingAgent(map[string]interface{}{
		"role": "worker", "task": "edit the panic", "files": []interface{}{"bug.go"},
	})
	if !strings.Contains(worker, "background read-only") {
		t.Fatalf("remote worker: %q", worker)
	}
	cb.agent.runtimeParentContinuationAttemptID = "parent-attempt"
	if cb.bugInvestigationNeedsReviewChild() {
		t.Fatal("remote continuation id must release the review gate")
	}
	edit = cb.requireRemoteLocalizationBeforeBugEdit(map[string]interface{}{"path": "bug.go"}, true)
	if !strings.Contains(edit, "report_localization") || strings.Contains(edit, "background read-only") {
		t.Fatalf("remote review edit: %q", edit)
	}
}

func TestNestedCodingExtendIterationBudgetContinuesWithoutWaveBound(t *testing.T) {
	mk := func(ext int) *codingSubAgentCallbacks {
		return &codingSubAgentCallbacks{
			subagent:            &CodingSubAgent{nestDepth: 1, role: codingRoleExplorer},
			iterationExtensions: ext,
		}
	}
	wave := codingSpawnRoleMaxIterations(codingRoleExplorer)
	if got := mk(0).ExtendIterationBudget(64, 3); got != wave {
		t.Fatalf("first nested wave = %d, want %d", got, wave)
	}
	if got := mk(codingSubAgentPerTaskMaxIterations).ExtendIterationBudget(64, 3); got != wave {
		t.Fatalf("nested continuation must not be wave-bounded, got %d", got)
	}
}
