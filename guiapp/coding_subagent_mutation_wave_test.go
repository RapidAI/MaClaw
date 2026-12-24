package guiapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// A wave that wrote nothing on an implementation task must not buy another
// full wave of the same rotation. The first stalled boundary is converted
// into the one-shot wrap-up wave with a directive; the next stalled boundary
// gets nothing. Regression for the 2026-12-21 incident: five consecutive
// mutation-free waves (1,600+ iterations of git status / rg / read_file
// variants) all passed ExtendIterationBudget because every call succeeded.
func TestCodingSubAgentBudgetRefusesAMutationFreeWave(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 3, Title: "修复可处理的已知问题", Kind: v2.TaskKindImplement},
	}

	extra := cb.ExtendIterationBudget(300, 250)
	if extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("stalled first wave extension = %d, want the wrap-up wave %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	directive := cb.IterationExtensionGuidance()
	if directive == "" {
		t.Fatalf("wrap-up wave must carry a change-or-report directive")
	}
	if cb.IterationExtensionGuidance() != "" {
		t.Fatalf("directive must be one-shot, got a second read")
	}

	if again := cb.ExtendIterationBudget(308, 258); again != 0 {
		t.Fatalf("second stalled extension = %d, want 0", again)
	}
	prompt, errText := cb.IterationRefusalReport(308, 258)
	if prompt == "" {
		t.Fatalf("refused stalled wave must return a closing report prompt")
	}
	if !codingLoopMutationStalled(errText) {
		t.Fatalf("refused stalled wave errText = %q, want mutation stalled prefix", errText)
	}
	if codingLoopIterationExhausted(errText) {
		t.Fatalf("mutation stalled error %q must not look like ordinary iteration exhaustion", errText)
	}
	if note := codingMutationStalledParagraph(errText); note == "" || note == codingIterationLimitParagraph() {
		t.Fatalf("unexpected stall paragraph: %q", note)
	}
}

func TestMutationStallCountsIdleRoundsNotTotalTurnRounds(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 3, Title: "修复可处理的已知问题", Kind: v2.TaskKindImplement},
	}
	// Model wrote files through round 366, then did 322 read-only rounds.
	for _, r := range []int{80, 160, 240, 320, 366} {
		cb.TurnIterationCeiling(r)
	}
	cb.trackFile("src/main.go")
	if extra := cb.ExtendIterationBudget(366, 300); extra <= 0 {
		t.Fatalf("mutating wave boundary should refill, got %d", extra)
	}
	for _, r := range []int{400, 480, 560, 640, 688} {
		cb.TurnIterationCeiling(r)
	}
	if extra := cb.ExtendIterationBudget(688, 600); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("expected wrap-up wave, got %d", extra)
	}
	if d := cb.IterationExtensionGuidance(); !strings.Contains(d, "322") {
		t.Fatalf("wrap-up directive should cite 322 idle rounds, got %q", d)
	}
	if again := cb.ExtendIterationBudget(696, 608); again != 0 {
		t.Fatalf("wrap-up already spent, want refusal, got %d", again)
	}
	prompt, errText := cb.IterationRefusalReport(696, 608)
	if got := codingMutationStalledIterations(errText); got != 322 {
		t.Fatalf("stall error idle rounds = %d (%q), want 322", got, errText)
	}
	if !strings.Contains(prompt, "322") {
		t.Fatalf("stall report prompt should cite 322 idle rounds, got %q", prompt)
	}
}

// A wave that wrote something keeps the normal refill, and the next boundary
// judges only the work done since that wave.
func TestCodingSubAgentBudgetContinuesAfterAMutatingWave(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "implement", Kind: v2.TaskKindImplement},
	}
	cb.trackFile("src/main.go")

	extra := cb.ExtendIterationBudget(80, 60)
	if extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("mutating wave extension = %d, want the normal wave %d", extra, codingSubAgentPerTaskMaxIterations)
	}
	if got := cb.IterationExtensionGuidance(); got != "" {
		t.Fatalf("a mutating wave must not carry the wrap-up directive, got %q", got)
	}

	cb.trackFile("src/other.go")
	if extra := cb.ExtendIterationBudget(160, 140); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("second mutating wave extension = %d, want %d", extra, codingSubAgentPerTaskMaxIterations)
	}
}

// Read-only contracts legitimately finish without touching a file; the gate
// never judges them. Verify joins explore and review: a verification step
// runs tests and builds and can spend a whole wave without one edit.
func TestCodingSubAgentBudgetNeverGatesReadOnlyKinds(t *testing.T) {
	for _, kind := range []string{v2.TaskKindExplore, v2.TaskKindReview, v2.TaskKindVerify} {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 2, Title: "review the tree", Kind: kind},
		}
		if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("kind %q stalled extension = %d, want the normal wave %d", kind, extra, codingSubAgentPerTaskMaxIterations)
		}
	}
}

// A model that heeds the wrap-up directive and writes something is back on
// the normal refill path: the fence is per-stall, not a life sentence.
func TestCodingSubAgentBudgetRecoversWhenWrapUpWaveMutates(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 4, Title: "implement", Kind: v2.TaskKindImplement},
	}

	if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("stalled wave extension = %d, want %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	cb.IterationExtensionGuidance()

	// The model edits inside the wrap-up wave; the next boundary is judged
	// against work done since that grant.
	cb.trackCreatedFile("docs/finding.md")
	if extra := cb.ExtendIterationBudget(308, 258); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("post-wrap-up mutating extension = %d, want %d", extra, codingSubAgentPerTaskMaxIterations)
	}
	// Recovering into a normal wave must clear wrapUpWaveGranted so read-only
	// tools are not immediately blocked at the start of the new wave.
	if reason := cb.wrapUpWaveExplorationBlock("read_file", nil); reason != "" {
		t.Fatalf("read_file must stay unblocked after recovering from wrap-up wave, got %q", reason)
	}
	// A later independent stalled wave gets a fresh wrap-up wave, not instant refusal.
	if extra := cb.ExtendIterationBudget(388, 320); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("later independent stall after recovery = %d, want fresh wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}
}

// TestRemoteCodingBudgetMirrorGateOnRootWorkerWaves pins the remote mirror of
// the gate: a root worker wave without a remote write gets the one-shot
// wrap-up, then refusal; read-only contracts and nested children stay exempt.
func TestRemoteCodingBudgetMirrorGateOnRootWorkerWaves(t *testing.T) {
	mk := func(role codingSubAgentRole, nestDepth int) *remoteCodingCallbacks {
		return &remoteCodingCallbacks{
			agent: &RemoteCodingSubAgent{role: role, nestDepth: nestDepth},
		}
	}

	cb := mk(codingRoleWorker, 0)
	if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("remote stalled wave extension = %d, want the wrap-up wave %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	if cb.IterationExtensionGuidance() == "" {
		t.Fatalf("remote wrap-up wave must carry the directive")
	}
	if again := cb.ExtendIterationBudget(308, 258); again != 0 {
		t.Fatalf("remote second stalled extension = %d, want 0", again)
	}
	if prompt, errText := cb.IterationRefusalReport(308, 258); prompt == "" || !codingLoopMutationStalled(errText) {
		t.Fatalf("remote refused stalled wave report = (%q, %q), want non-empty prompt and mutation stalled error", prompt, errText)
	}

	// A mutating wave continues on the normal refill and advances the
	// watermark: only work done since the boundary is judged next time.
	mutating := mk(codingRoleWorker, 0)
	mutating.trackRemoteFileChanged("src/main.go", false)
	if extra := mutating.ExtendIterationBudget(300, 250); extra != mutating.GetMaxIterations() {
		t.Fatalf("remote mutating wave extension = %d, want the normal refill", extra)
	}
	if mutating.IterationExtensionGuidance() != "" {
		t.Fatalf("a mutating wave must not carry the wrap-up directive")
	}

	// Recovering from a remote wrap-up wave resets the per-stall fence.
	recovering := mk(codingRoleWorker, 0)
	if extra := recovering.ExtendIterationBudget(300, 250); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("remote first stalled wave = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	recovering.IterationExtensionGuidance()
	recovering.trackRemoteFileChanged("src/fix.go", false)
	if extra := recovering.ExtendIterationBudget(308, 258); extra != recovering.GetMaxIterations() {
		t.Fatalf("remote post-wrap-up mutating extension = %d, want normal refill", extra)
	}
	if extra := recovering.ExtendIterationBudget(388, 320); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("remote later independent stall after recovery = %d, want fresh wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}

	// Read-only contracts and nested children keep their documented budgets.
	for _, exempt := range []*remoteCodingCallbacks{
		mk(codingRoleExplorer, 0),
		mk(codingRoleReviewer, 0),
		mk(codingRoleWorker, 1),
	} {
		if extra := exempt.ExtendIterationBudget(300, 250); extra != exempt.GetMaxIterations() {
			t.Fatalf("exempt remote wave extension = %d, want the normal refill", extra)
		}
	}
}

func TestCodingSubAgentStallPromptsFollowResponseLanguage(t *testing.T) {
	if got := codingSubAgentWrapUpDirectiveForLang("en", 80); !strings.Contains(got, "[System] 80 consecutive iterations") {
		t.Fatalf("en wrap-up directive = %q", got)
	}
	if got := codingSubAgentWrapUpDirectiveForLang("zh-Hant", 80); !strings.Contains(got, "[系統] 已連續 80 次迭代") {
		t.Fatalf("zh-Hant wrap-up directive = %q", got)
	}
	if got := codingSubAgentStallReportPromptForLang("en", 88); !strings.Contains(got, "while all tools remained available") || !strings.Contains(got, "do NOT report disabled tools as a blocker") {
		t.Fatalf("en stall report prompt = %q", got)
	}
	if got := codingSubAgentStallReportPromptForLang("zh-Hans", 88); !strings.Contains(got, "执行期间工具并未被禁用") || !strings.Contains(got, "不要把「工具已禁用」写成卡点") {
		t.Fatalf("zh-Hans stall report prompt = %q", got)
	}
	if got := codingSubAgentStallReportPromptForLang("zh-Hant", 88); !strings.Contains(got, "執行期間工具並未被停用") || !strings.Contains(got, "不要把「工具已停用」寫成卡點") {
		t.Fatalf("zh-Hant stall report prompt = %q", got)
	}
}

func TestCodingSubAgentWrapUpWaveBlocksExploratoryToolsUntilMutation(t *testing.T) {
	proj := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: proj},
		task:     &TaskItem{Index: 2, Title: "fix legacy issues", Kind: v2.TaskKindImplement},
	}
	// Before the wrap-up wave, read-only exploration is allowed.
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": "README.md"}); reason != "" {
		t.Fatalf("read_file should not be blocked before wrap-up wave, got %q", reason)
	}
	// Crossing the stalled boundary activates the wrap-up wave.
	if extra := cb.ExtendIterationBudget(80, 100); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("expected wrap-up wave, got %d", extra)
	}
	for _, roTool := range []string{"read_file", "read_tool_result", "ripgrep", "Glob", "list_directory", "current_datetime"} {
		if reason := cb.wrapUpWaveExplorationBlock(roTool, nil); reason == "" {
			t.Fatalf("expected %s to be blocked during unmutated wrap-up wave", roTool)
		}
	}
	// Write tools and bash stay open so the model can apply a minimal edit and verify.
	for _, allowedTool := range []string{"edit_file", "edit_lines", "write_file", "bash"} {
		if reason := cb.wrapUpWaveExplorationBlock(allowedTool, nil); reason != "" {
			t.Fatalf("expected %s to stay allowed during wrap-up wave, got %q", allowedTool, reason)
		}
	}
	// If edit_file fails requireReadBeforeModify during wrap-up, that exact path
	// gets a one-shot read_file pass so the two gates cannot deadlock.
	target := filepath.Join(proj, "README.md")
	other := filepath.Join(proj, "OTHER.md")
	cb.unlockWrapUpReadForEdit(target)
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": other}); reason == "" {
		t.Fatalf("unrelated file read_file must stay blocked during wrap-up wave")
	}
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": target}); reason != "" {
		t.Fatalf("edit target read_file should be unlocked once, got %q", reason)
	}
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": target}); reason == "" {
		t.Fatalf("second read_file on edit target must be blocked again")
	}
	// write_file on an existing unread file also unlocks its one-shot read_file pass.
	if err := os.WriteFile(other, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := cb.requireReadBeforeWriteExisting(other, nil); msg == "" {
		t.Fatalf("expected requireReadBeforeWriteExisting to ask for read_file")
	}
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": other}); reason != "" {
		t.Fatalf("write_file target read_file should be unlocked once, got %q", reason)
	}
	// Once a workspace edit lands, exploratory tools are unblocked again.
	cb.trackFile("README.md")
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": other}); reason != "" {
		t.Fatalf("expected read_file to unblock after mutation, got %q", reason)
	}
}

func TestCodingSubAgentWrapUpWaveUnblocksAfterBashGitMutation(t *testing.T) {
	dir := t.TempDir()
	// Windows creates .git/objects files read-only; make them writable before
	// TempDir cleanup runs so RemoveAll succeeds.
	t.Cleanup(func() {
		_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err == nil && info != nil && !info.IsDir() {
				_ = os.Chmod(p, 0o666)
			}
			return nil
		})
	})
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: dir},
		task:     &TaskItem{Index: 2, Title: "fix docs", Kind: v2.TaskKindImplement},
	}
	if extra := cb.ExtendIterationBudget(80, 100); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("expected wrap-up wave, got %d", extra)
	}
	// Record baseline as bash would before running.
	cb.ensureWaveGitBaseline()
	// Still unchanged: read_file remains blocked.
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": readme}); reason == "" {
		t.Fatalf("expected read_file blocked before bash modifies workspace")
	}
	// Simulate a bash edit modifying the tracked file.
	if err := os.WriteFile(readme, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Verification read now unlocks immediately without waiting for wave boundary.
	if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": readme}); reason != "" {
		t.Fatalf("expected read_file unblocked after bash git mutation, got %q", reason)
	}
}

func TestCodingSubAgentEarlyStallCeilingTriggersAt80OnlyWhenUnmutated(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 3, Title: "implement", Kind: v2.TaskKindImplement},
	}
	if _, apply := cb.TurnIterationCeiling(79); apply {
		t.Fatalf("ceiling must not fire before %d", codingSubAgentMutationStallCheckIterations)
	}
	if n, apply := cb.TurnIterationCeiling(80); !apply || n != 80 {
		t.Fatalf("ceiling at 80 = (%d, %v), want (80, true)", n, apply)
	}
	// Mutating the workspace disables the early ceiling for the wave.
	cb.trackFile("src/main.go")
	if _, apply := cb.TurnIterationCeiling(80); apply {
		t.Fatalf("ceiling must not fire after a workspace mutation")
	}

	// Read-only kinds and nested children stay exempt.
	for _, exempt := range []*codingSubAgentCallbacks{
		{subagent: &CodingSubAgent{projectPath: t.TempDir()}, task: &TaskItem{Index: 1, Kind: v2.TaskKindExplore}},
		{subagent: &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1}, task: &TaskItem{Index: 2, Kind: v2.TaskKindImplement}},
	} {
		if _, apply := exempt.TurnIterationCeiling(80); apply {
			t.Fatalf("exempt callback must not trigger early stall ceiling")
		}
	}
}

func TestCodingSubAgentMutationGateDetectsBashGitWrites(t *testing.T) {
	dir := t.TempDir()
	// Windows creates .git/objects files read-only; make them writable before
	// TempDir cleanup runs so RemoveAll succeeds.
	t.Cleanup(func() {
		_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err == nil && info != nil && !info.IsDir() {
				_ = os.Chmod(p, 0o666)
			}
			return nil
		})
	})
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	target := filepath.Join(dir, "main.txt")
	if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatalf("write initial file: %v", err)
	}
	runGit("add", "main.txt")
	runGit("commit", "-m", "init")

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: dir},
		task:     &TaskItem{Index: 1, Title: "implement", Kind: v2.TaskKindImplement},
	}
	cb.ensureWaveGitBaseline()
	// No bash write -> wave boundary treats it as stalled and grants wrap-up.
	if extra := cb.ExtendIterationBudget(80, 10); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("read-only bash wave extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}

	// Simulate a bash command mutating the tracked file directly (no edit_file).
	cb2 := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: dir},
		task:     &TaskItem{Index: 2, Title: "implement", Kind: v2.TaskKindImplement},
	}
	cb2.ensureWaveGitBaseline()
	if err := os.WriteFile(target, []byte("v2\n"), 0o644); err != nil {
		t.Fatalf("simulate bash write: %v", err)
	}
	if extra := cb2.ExtendIterationBudget(80, 10); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("bash-mutating wave extension = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
	}
}

// Operational (run/build/test/demo), read-only inquiry, and host /goal plan
// turns strip write tools or forbid source edits by contract. Even when their
// task Kind defaults to implement, the mutation-stall gate must never force an
// early ceiling, inject a wrap-up edit directive, block read-only tools, or
// refuse wave refills. Regression for the 2026-12-24 Kylin ARM64 test failure.
func TestCodingSubAgentBudgetNeverGatesOperationalInquiryOrGoalPlan(t *testing.T) {
	cases := []struct {
		name   string
		task   *TaskItem
		reqCtx string
	}{
		{
			name: "operational with implement kind",
			task: &TaskItem{Index: 1, Title: "在kylin 服务器上测试arm64", Kind: v2.TaskKindImplement, RequestKind: codingRequestOperational},
		},
		{
			name: "operational with empty kind",
			task: &TaskItem{Index: 1, Title: "run demo", RequestKind: codingRequestOperational},
		},
		{
			name: "inquiry with implement kind",
			task: &TaskItem{Index: 1, Title: "explain architecture", Kind: v2.TaskKindImplement, RequestKind: codingRequestInquiry},
		},
		{
			name:   "goal plan phase",
			task:   &TaskItem{Index: 1, Title: "plan goal", Kind: v2.TaskKindImplement, RequestKind: codingRequestImplementation},
			reqCtx: "Goal continuation phase: plan",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cb := &codingSubAgentCallbacks{
				subagent: &CodingSubAgent{projectPath: t.TempDir()},
				task:     tc.task,
				reqCtx:   tc.reqCtx,
			}
			if _, apply := cb.TurnIterationCeiling(codingSubAgentMutationStallCheckIterations); apply {
				t.Fatalf("exempt turn %q must not trigger early stall ceiling at %d", tc.name, codingSubAgentMutationStallCheckIterations)
			}
			if extra := cb.ExtendIterationBudget(80, 80); extra != codingSubAgentPerTaskMaxIterations {
				t.Fatalf("exempt turn %q wave 1 extension = %d, want normal refill %d", tc.name, extra, codingSubAgentPerTaskMaxIterations)
			}
			if d := cb.IterationExtensionGuidance(); d != "" {
				t.Fatalf("exempt turn %q must not receive a mutation wrap-up directive, got %q", tc.name, d)
			}
			if extra := cb.ExtendIterationBudget(160, 160); extra != codingSubAgentPerTaskMaxIterations {
				t.Fatalf("exempt turn %q wave 2 extension = %d, want normal refill %d", tc.name, extra, codingSubAgentPerTaskMaxIterations)
			}
			if reason := cb.wrapUpWaveExplorationBlock("read_file", nil); reason != "" {
				t.Fatalf("exempt turn %q must not block read_file, got %q", tc.name, reason)
			}
		})
	}
}

// Bash-driven edits to untracked (??) files inside a git repo (which git diff
// ignores and git status --porcelain reports identically before and after) as
// well as edits in non-git workspaces must still be detected via fileSnapshots
// without hiding drift from collectFileDriftAudit or double-counting in later
// read-only waves.
func TestCodingSubAgentMutationGateDetectsBashWritesToUntrackedAndNonGitFiles(t *testing.T) {
	t.Run("untracked file in git repo", func(t *testing.T) {
		dir := t.TempDir()
		t.Cleanup(func() {
			_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
				if err == nil && info != nil && !info.IsDir() {
					_ = os.Chmod(p, 0o666)
				}
				return nil
			})
		})
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		runGit("init")
		runGit("config", "user.email", "test@example.com")
		runGit("config", "user.name", "Test")
		tracked := filepath.Join(dir, "tracked.txt")
		if err := os.WriteFile(tracked, []byte("init\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "tracked.txt")
		runGit("commit", "-m", "init")

		untracked := filepath.Join(dir, "README.md")
		if err := os.WriteFile(untracked, []byte("before\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir},
			task:     &TaskItem{Index: 1, Title: "update docs", Kind: v2.TaskKindImplement},
		}
		cb.trackReadFile(untracked)
		cb.ensureWaveGitBaseline()

		// Modify the untracked file via bash (git status --porcelain still prints ?? README.md).
		if err := os.WriteFile(untracked, []byte("after\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if extra := cb.ExtendIterationBudget(80, 20); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("bash write to untracked file extension = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
		}

		// A subsequent wave with only a read-only bash call must not double-count wave 1's edit.
		cb.ensureWaveGitBaseline()
		if extra := cb.ExtendIterationBudget(160, 40); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("subsequent read-only bash wave extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}

		// collectFileDriftAudit must still report the untracked file as read-only drift.
		_, readOnlyDrift := cb.collectFileDriftAudit()
		if len(readOnlyDrift) != 1 {
			t.Fatalf("collectFileDriftAudit readOnly = %v, want 1 drifted file", readOnlyDrift)
		}
	})

	t.Run("non-git workspace", func(t *testing.T) {
		dir := t.TempDir()
		doc := filepath.Join(dir, "notes.md")
		if err := os.WriteFile(doc, []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir},
			task:     &TaskItem{Index: 1, Title: "update notes", Kind: v2.TaskKindImplement},
		}
		cb.trackReadFile(doc)
		if extra := cb.ExtendIterationBudget(80, 20); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("initial read-only wave extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
		cb.ensureWaveGitBaseline()
		if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": doc}); reason == "" {
			t.Fatalf("expected read_file blocked before bash write in non-git workspace")
		}
		if err := os.WriteFile(doc, []byte("v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if reason := cb.wrapUpWaveExplorationBlock("read_file", map[string]interface{}{"path": doc}); reason != "" {
			t.Fatalf("expected read_file unblocked after bash write in non-git workspace, got %q", reason)
		}
		if extra := cb.ExtendIterationBudget(88, 25); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("post-wrap-up bash write extension = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
		}
	})

	t.Run("external mutation via ssh upload", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 1, Title: "deploy and test on remote", Kind: v2.TaskKindImplement},
		}
		if extra := cb.ExtendIterationBudget(80, 30); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("initial stalled wave = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
		cb.recordExternalMutation()
		if reason := cb.wrapUpWaveExplorationBlock("read_file", nil); reason != "" {
			t.Fatalf("expected read_file unblocked after external mutation, got %q", reason)
		}
		if extra := cb.ExtendIterationBudget(88, 35); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("post-upload wave extension = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
		}
	})

	t.Run("tracked git bash edit does not false-positive in next read-only wave", func(t *testing.T) {
		dir := t.TempDir()
		t.Cleanup(func() {
			_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
				if err == nil && info != nil && !info.IsDir() {
					_ = os.Chmod(p, 0o666)
				}
				return nil
			})
		})
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		runGit("init")
		runGit("config", "user.email", "test@example.com")
		runGit("config", "user.name", "Test")
		tracked := filepath.Join(dir, "main.go")
		if err := os.WriteFile(tracked, []byte("package main // v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "main.go")
		runGit("commit", "-m", "init")

		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir},
			task:     &TaskItem{Index: 1, Title: "implement", Kind: v2.TaskKindImplement},
		}
		cb.trackReadFile(tracked)
		cb.ensureWaveGitBaseline()
		// Wave 1 modifies tracked file via bash -> detected via git fast-path.
		if err := os.WriteFile(tracked, []byte("package main // v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if extra := cb.ExtendIterationBudget(80, 20); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("wave 1 tracked bash edit = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
		}
		// Wave 2 runs only a read-only bash command: snapshot baseline captured
		// before wave 2 bash sees v2 on disk, so wave 1's edit must not count again.
		cb.ensureWaveGitBaseline()
		if extra := cb.ExtendIterationBudget(160, 40); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("wave 2 read-only bash after wave 1 git edit = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
	})

	t.Run("re-reading file after bash edit preserves mutation evidence", func(t *testing.T) {
		dir := t.TempDir()
		doc := filepath.Join(dir, "README.md")
		if err := os.WriteFile(doc, []byte("before\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir},
			task:     &TaskItem{Index: 1, Title: "update docs", Kind: v2.TaskKindImplement},
		}
		cb.trackReadFile(doc)
		cb.ensureWaveGitBaseline()
		// Bash modifies the file, then model calls read_file to verify before wave boundary.
		if err := os.WriteFile(doc, []byte("after\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cb.trackReadFile(doc)
		if extra := cb.ExtendIterationBudget(80, 20); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("bash edit followed by verification read_file = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
		}
	})

	t.Run("ssh exec records remote build/test command evidence for operational quality gate", func(t *testing.T) {
		task := &TaskItem{
			Index:                 1,
			Title:                 "在kylin 服务器上测试arm64",
			Kind:                  v2.TaskKindImplement,
			RequestKind:           codingRequestOperational,
			OperationalAcceptance: codingOperationalAcceptanceLaunch,
		}
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     task,
		}
		// Local bash only inspected files; actual build/test ran over ssh.
		cb.trackCommandResult(map[string]interface{}{"command": "Get-ChildItem"}, "README.md", true)
		cb.trackSSHExecution(map[string]interface{}{
			"action":  "exec",
			"command": "cd ~/kylin_t8/repo_t3/b-t3 && ctest --output-on-failure",
		}, "100% tests passed, 0 tests failed out of 20", true)
		audit := collectSubAgentAudit(cb)
		status, summary, issues := summarizeOperationalSubAgentQualityForTask(task, audit, agent.LoopResult{ToolCalls: 2})
		if status != codingSubAgentQualityPassed || issues != 0 {
			t.Fatalf("operational quality with ssh ctest = (%s, %q, %d), want passed", status, summary, issues)
		}
	})
}
