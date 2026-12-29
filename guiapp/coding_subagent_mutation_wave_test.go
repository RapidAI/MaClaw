package guiapp

import (
	"fmt"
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

// The wrap-up wave enforces its bound via the short iteration budget
// (codingSubAgentWrapUpWaveIterations) and directive, never by blocking tools
// at execution time. Blocking read_file / ripgrep / code_navigation deadlocks
// with edit prerequisites (requireReadBeforeModify / editNeedsCodegraph),
// contradicts the closing prompt ("tools remained available"), and pushes the
// model into raw bash workarounds.
func TestCodingSubAgentWrapUpWaveKeepsToolsAvailable(t *testing.T) {
	proj := t.TempDir()
	doc := filepath.Join(proj, "README.md")
	if err := os.WriteFile(doc, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath: proj,
			handler:     &IMMessageHandler{},
		},
		task: &TaskItem{Index: 2, Title: "fix legacy issues", Kind: v2.TaskKindImplement},
	}
	// Crossing the stalled boundary activates the wrap-up wave.
	if extra := cb.ExtendIterationBudget(80, 100); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("expected wrap-up wave, got %d", extra)
	}
	// read_file must still execute cleanly during the wrap-up wave.
	res := cb.executeToolWithOutcome("read_file", `{"path":"README.md"}`)
	if res.Outcome != codingToolOutcomeSuccess || !strings.Contains(res.Text, "line1") {
		t.Fatalf("read_file during wrap-up wave = (%q, %q), want success with file content", res.Outcome, res.Text)
	}
	// If the wrap-up wave still ends with zero mutations, the budget gate
	// refuses further continuation.
	if again := cb.ExtendIterationBudget(88, 101); again != 0 {
		t.Fatalf("unmutated wrap-up wave must stop at budget boundary, got extra=%d", again)
	}
}

func TestCodingSubAgentWrapUpWaveDetectsBashGitMutation(t *testing.T) {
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
	if cb.detectBashGitMutation() {
		t.Fatalf("expected no bash git mutation before workspace changes")
	}
	// Simulate a bash edit modifying the tracked file.
	if err := os.WriteFile(readme, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !cb.detectBashGitMutation() {
		t.Fatalf("expected detectBashGitMutation to observe tracked file write")
	}
	if extra := cb.ExtendIterationBudget(88, 105); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("post-wrap-up bash git mutation extension = %d, want normal refill %d", extra, codingSubAgentPerTaskMaxIterations)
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
			reqCtx: "[系统续接][plan] 本轮只做规划",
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
		if cb.detectBashGitMutation() {
			t.Fatalf("expected no bash mutation before file write in non-git workspace")
		}
		if err := os.WriteFile(doc, []byte("v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !cb.detectBashGitMutation() {
			t.Fatalf("expected detectBashGitMutation to detect bash write in non-git workspace")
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

func TestCodingSubAgentMidWaveExplorationNudgeAndWrapUpCountdown(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 4, Title: "新增 CI 配置", Kind: v2.TaskKindImplement},
	}

	// No nudge early in exploration.
	cb.TurnIterationCeiling(10)
	if got := cb.pendingMidWaveExplorationNudge(); got != "" {
		t.Fatalf("unexpected early nudge at iter 10: %q", got)
	}

	// Repeatedly re-reading the same file >= 4 times after iter 12 triggers Nudge #1 early.
	for i := 0; i < codingSubAgentMidWaveRepeatReadLimit; i++ {
		cb.noteWaveFileRead(".github/workflows/ci.yml")
	}
	cb.TurnIterationCeiling(codingSubAgentMidWaveRepeatReadMinIdle)
	nudge1 := cb.pendingMidWaveExplorationNudge()
	if nudge1 == "" || !strings.Contains(nudge1, "ci.yml") {
		t.Fatalf("expected repeat-read nudge #1 naming ci.yml, got %q", nudge1)
	}
	// One-shot at level 1.
	if again := cb.pendingMidWaveExplorationNudge(); again != "" {
		t.Fatalf("nudge #1 must be one-shot, got %q", again)
	}

	// Escalation nudge #2 fires at codingSubAgentMidWaveNudge2Idle.
	cb.TurnIterationCeiling(codingSubAgentMidWaveNudge2Idle)
	nudge2 := cb.pendingMidWaveExplorationNudge()
	if nudge2 == "" || !strings.Contains(nudge2, "45") {
		t.Fatalf("expected escalation nudge #2 at 45 idle rounds, got %q", nudge2)
	}
	if again := cb.pendingMidWaveExplorationNudge(); again != "" {
		t.Fatalf("nudge #2 must be one-shot, got %q", again)
	}

	// Entering wrap-up wave at 80 carries remaining budget in directive and
	// fires a countdown reminder when <= 3 wrap-up rounds remain.
	cb.TurnIterationCeiling(80)
	if extra := cb.ExtendIterationBudget(80, 120); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("expected wrap-up wave %d, got %d", codingSubAgentWrapUpWaveIterations, extra)
	}
	directive := cb.IterationExtensionGuidance()
	if !strings.Contains(directive, "8") {
		t.Fatalf("wrap-up directive should mention remaining 8 rounds, got %q", directive)
	}
	// At iter 82 (6 remaining), countdown should not fire yet.
	cb.TurnIterationCeiling(82)
	if got := cb.pendingMidWaveExplorationNudge(); got != "" {
		t.Fatalf("unexpected countdown at iter 82: %q", got)
	}
	// At iter 85 (3 remaining), countdown fires once.
	cb.TurnIterationCeiling(85)
	countdown := cb.pendingMidWaveExplorationNudge()
	if countdown == "" || !strings.Contains(countdown, "3") {
		t.Fatalf("expected wrap-up countdown at 3 remaining, got %q", countdown)
	}
	if again := cb.pendingMidWaveExplorationNudge(); again != "" {
		t.Fatalf("wrap-up countdown must be one-shot, got %q", again)
	}

	// Mutating resets all nudge state for subsequent waves.
	cb.trackFile(".github/workflows/ci.yml")
	if cb.midWaveNudgeLevel != 0 || cb.wrapUpMidNudgeSent || cb.readCountsInWave != nil {
		t.Fatalf("mutation must reset mid-wave nudge state: level=%d wrapUpMid=%v reads=%v",
			cb.midWaveNudgeLevel, cb.wrapUpMidNudgeSent, cb.readCountsInWave)
	}
	// Post-edit read-only stretch inside a normal wave triggers Nudge #1 again
	// once idle reaches codingSubAgentMidWaveNudge1Idle.
	cb.noteWaveMutated()
	cb.TurnIterationCeiling(105) // 20 rounds after lastMutationLoopIteration=85
	if got := cb.pendingMidWaveExplorationNudge(); got == "" || !strings.Contains(got, "20") {
		t.Fatalf("expected post-edit mid-wave nudge after 20 idle rounds, got %q", got)
	}
}

func TestCodingSubAgentMidWaveNudgeExemptsReadOnlyTasks(t *testing.T) {
	for _, kind := range []string{v2.TaskKindExplore, v2.TaskKindReview, v2.TaskKindVerify} {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 1, Title: "check repo", Kind: kind},
		}
		cb.TurnIterationCeiling(50)
		if got := cb.pendingMidWaveExplorationNudge(); got != "" {
			t.Fatalf("read-only kind %q must not get mid-wave mutation nudge, got %q", kind, got)
		}
	}
}

func TestCodingSubAgentHooksAppendsMidWaveNudgeAfterCompaction(t *testing.T) {
	fired := false
	hooks := &codingSubAgentHooks{
		midWaveNudgeFn: func() string {
			if fired {
				return ""
			}
			fired = true
			return "[系统] 测试中轮推进提醒"
		},
	}
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "task"},
		map[string]interface{}{"role": "assistant", "content": ""},
		map[string]interface{}{"role": "tool", "content": "ok"},
	}
	out := hooks.TransformConversation(conv)
	if len(out) != len(conv)+1 {
		t.Fatalf("expected nudge appended, got len %d -> %d", len(conv), len(out))
	}
	last, _ := out[len(out)-1].(map[string]interface{})
	if last["role"] != "user" || last["content"] != "[系统] 测试中轮推进提醒" {
		t.Fatalf("unexpected appended message: %#v", last)
	}
	if again := hooks.TransformConversation(out); again != nil {
		t.Fatalf("expected nil when no nudge and no compaction, got %d messages", len(again))
	}

	// When conversation already ends with a user message (e.g. steer or
	// wrap-up directive), the nudge merges instead of creating consecutive
	// user messages.
	fired = false
	userTail := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "existing user note"},
	}
	merged := hooks.TransformConversation(userTail)
	if len(merged) != len(userTail) {
		t.Fatalf("expected merge into trailing user message, got len %d -> %d", len(userTail), len(merged))
	}
	mergedLast, _ := merged[len(merged)-1].(map[string]interface{})
	if got, _ := mergedLast["content"].(string); !strings.Contains(got, "existing user note") || !strings.Contains(got, "测试中轮推进提醒") {
		t.Fatalf("unexpected merged user content: %q", got)
	}
	// Original map must not be mutated in place.
	origLast, _ := userTail[len(userTail)-1].(map[string]interface{})
	if origLast["content"] != "existing user note" {
		t.Fatalf("original trailing user message was mutated: %#v", origLast)
	}
}

// Regression for the 2026-12-28 incident: a nested explorer task (T1, kind=explore,
// role=explorer, wave=64) ran 107 waves (6,885 iterations, 12,148 read/search
// calls, 207 compactions) over 4+ hours because mutationStalledWave exempted
// non-mutation tasks and nested children.
func TestNestedExplorerZeroNoveltyWaveEntersWrapUpThenRefuses(t *testing.T) {
	dir := t.TempDir()
	cmakePath := filepath.Join(dir, "sdk", "CMakeLists.txt")
	exportPath := filepath.Join(dir, "sdk", "include", "qmstamp", "export.h")
	if err := os.MkdirAll(filepath.Dir(exportPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmakePath, []byte("project(sdk)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exportPath, []byte("#pragma once\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath: dir,
			nestDepth:   1,
			role:        codingRoleExplorer,
		},
		task: &TaskItem{Index: 1, Title: "复核 SDK 导出/安装与跨平台缺口", Kind: v2.TaskKindExplore},
	}

	// Wave 0 discovers real new files -> continues with a normal explorer wave.
	cb.noteWaveFileRead(cmakePath)
	cb.trackReadFile(cmakePath)
	cb.noteWaveFileRead(exportPath)
	cb.trackReadFile(exportPath)
	wave := codingSpawnRoleMaxIterations(codingRoleExplorer)
	if extra := cb.ExtendIterationBudget(64, 40); extra != wave {
		t.Fatalf("productive wave 0 extension = %d, want %d", extra, wave)
	}
	if got := cb.IterationExtensionGuidance(); got != "" {
		t.Fatalf("productive wave 0 must not carry wrap-up directive, got %q", got)
	}

	// Wave 1 re-reads already-seen files with zero new files -> enters wrap-up wave.
	for i := 0; i < 10; i++ {
		cb.noteWaveFileRead(cmakePath)
	}
	if extra := cb.ExtendIterationBudget(128, 80); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("zero-novelty wave 1 extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	directive := cb.IterationExtensionGuidance()
	if directive == "" {
		t.Fatalf("exploration wrap-up wave must carry a synthesize-and-report directive")
	}
	if cb.IterationExtensionGuidance() != "" {
		t.Fatalf("exploration wrap-up directive must be one-shot")
	}

	// Countdown reminder fires inside the exploration wrap-up wave when <= 3 rounds remain.
	cb.TurnIterationCeiling(133)
	countdown := cb.pendingMidWaveExplorationNudge()
	if countdown == "" || !strings.Contains(countdown, "3") {
		t.Fatalf("expected exploration wrap-up countdown at 3 remaining, got %q", countdown)
	}
	if again := cb.pendingMidWaveExplorationNudge(); again != "" {
		t.Fatalf("exploration wrap-up countdown must be one-shot, got %q", again)
	}

	// Model ignores wrap-up directive and keeps reading -> refused with closing report.
	cb.noteWaveFileRead(exportPath)
	if again := cb.ExtendIterationBudget(136, 88); again != 0 {
		t.Fatalf("post-wrap-up exploration extension = %d, want 0", again)
	}
	prompt, errText := cb.IterationRefusalReport(136, 88)
	if prompt == "" {
		t.Fatalf("refused exploration wave must return a closing report prompt")
	}
	if !codingLoopExplorationStalled(errText) {
		t.Fatalf("refused exploration errText = %q, want exploration stalled prefix", errText)
	}
	if codingLoopMutationStalled(errText) || codingLoopIterationExhausted(errText) {
		t.Fatalf("exploration stalled error %q must be distinct from mutation/exhaustion errors", errText)
	}
	if note := codingExplorationStalledParagraph(errText); note == "" || !strings.Contains(note, "136") {
		t.Fatalf("unexpected exploration stall paragraph: %q", note)
	}
}

func TestExplorationStallCatchesCompactionAmnesiaAndHardCap(t *testing.T) {
	t.Run("compaction amnesia low-novelty churn", func(t *testing.T) {
		dir := t.TempDir()
		cmakePath := filepath.Join(dir, "CMakeLists.txt")
		if err := os.WriteFile(cmakePath, []byte("project(sdk)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		compactor := &SubAgentCompactor{compactionCount: 1}
		cb := &codingSubAgentCallbacks{
			subagent:  &CodingSubAgent{projectPath: dir, nestDepth: 1, role: codingRoleExplorer},
			task:      &TaskItem{Index: 1, Title: "audit", Kind: v2.TaskKindExplore},
			compactor: compactor,
		}
		// 30 reads/searches in wave 0 with 1 compaction and only 1 new file.
		cb.trackReadFile(cmakePath)
		for i := 0; i < 30; i++ {
			cb.noteWaveFileRead(cmakePath)
		}
		if extra := cb.ExtendIterationBudget(64, 50); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("compaction-amnesia wave extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
	})

	t.Run("total iteration backstop on trickle discovery", func(t *testing.T) {
		dir := t.TempDir()
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir, nestDepth: 1, role: codingRoleExplorer},
			task:     &TaskItem{Index: 1, Title: "audit", Kind: v2.TaskKindExplore},
		}
		// Even if 5 new files were read in this wave, hitting the 256-iteration
		// read-only backstop enters the wrap-up wave instead of exploring forever.
		for i := 0; i < 5; i++ {
			f := filepath.Join(dir, "file_"+string(rune('a'+i))+".cpp")
			if err := os.WriteFile(f, []byte("int x;\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cb.noteWaveFileRead(f)
			cb.trackReadFile(f)
		}
		if extra := cb.ExtendIterationBudget(codingSubAgentExploreHardCapIterations, 300); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("hard-cap wave extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
	})

	t.Run("verify task running new commands is not stalled", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 2, Title: "verify build", Kind: v2.TaskKindVerify},
		}
		cb.noteWaveFileRead("CMakeLists.txt")
		cb.commandsRun = append(cb.commandsRun, CodingSubAgentCommandResult{
			Command:    "ctest --output-on-failure",
			WorkingDir: ".",
			Succeeded:  true,
		})
		if extra := cb.ExtendIterationBudget(300, 120); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("verify wave with new command = %d, want normal wave %d", extra, codingSubAgentPerTaskMaxIterations)
		}
	})

	t.Run("windowed or redirected reads count as new files", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1, role: codingRoleExplorer},
			task:     &TaskItem{Index: 1, Title: "audit indexed files", Kind: v2.TaskKindExplore},
		}
		// Simulate line-windowed reads of indexed files where trackReadFile is
		// intentionally skipped so edit snapshots are not populated.
		cb.noteWaveFileRead("sdk/src/a.cpp")
		cb.noteWaveFileRead("sdk/src/b.cpp")
		want := codingSpawnRoleMaxIterations(codingRoleExplorer)
		if extra := cb.ExtendIterationBudget(64, 20); extra != want {
			t.Fatalf("wave with new windowed reads = %d, want normal wave %d", extra, want)
		}
		// Re-reading the same windowed files with zero new files triggers wrap-up.
		cb.noteWaveFileRead("sdk/src/a.cpp")
		if extra := cb.ExtendIterationBudget(128, 30); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("wave re-reading same windowed files = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
	})

	t.Run("web_fetch of new URLs is not stalled", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 1, Title: "research docs", Kind: v2.TaskKindExplore},
		}
		cb.searchesRun = append(cb.searchesRun, CodingSubAgentSearchResult{
			Tool:             "web_fetch",
			FetchResolvedURL: "https://example.com/spec",
			Succeeded:        true,
		})
		if extra := cb.ExtendIterationBudget(64, 10); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("wave fetching new URL = %d, want normal wave %d", extra, codingSubAgentPerTaskMaxIterations)
		}
		// Re-fetching the exact same URL with no new files/URLs enters wrap-up.
		cb.searchesRun = append(cb.searchesRun, CodingSubAgentSearchResult{
			Tool:             "web_fetch",
			FetchResolvedURL: "https://example.com/spec",
			Succeeded:        true,
		})
		if extra := cb.ExtendIterationBudget(128, 20); extra != codingSubAgentWrapUpWaveIterations {
			t.Fatalf("wave re-fetching same URL = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
		}
	})

	t.Run("nested worker mutating workspace is not stalled", func(t *testing.T) {
		dir := t.TempDir()
		srcPath := filepath.Join(dir, "sdk", "src", "qmstamp_reg.cpp")
		if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcPath, []byte("// ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: dir, nestDepth: 1, role: codingRoleWorker},
			task:     &TaskItem{Index: 3, Title: "fix sdk", Kind: v2.TaskKindImplement},
		}
		cb.noteWaveFileRead(srcPath)
		cb.trackFile(srcPath)
		want := codingSpawnRoleMaxIterations(codingRoleWorker)
		if extra := cb.ExtendIterationBudget(300, 120); extra != want {
			t.Fatalf("mutating nested worker wave = %d, want %d", extra, want)
		}
		// Subsequent wave past 256 total iterations that discovers 5 new files
		// must measure idle iterations since the last mutation (64 < 256), not
		// trip the read-only hard cap.
		for i := 0; i < 5; i++ {
			f := filepath.Join(dir, "next_"+string(rune('a'+i))+".cpp")
			if err := os.WriteFile(f, []byte("int y;\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cb.noteWaveFileRead(f)
			cb.trackReadFile(f)
		}
		if extra := cb.ExtendIterationBudget(364, 150); extra != want {
			t.Fatalf("post-mutation nested worker wave with new reads = %d, want %d", extra, want)
		}
	})
}

func TestRemoteExplorerZeroNoveltyWaveEntersWrapUpThenRefuses(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{role: codingRoleExplorer, nestDepth: 1},
	}
	// Wave 0 discovers a new remote file -> continues normally.
	cb.trackRemoteFileRead("sdk/CMakeLists.txt")
	if extra := cb.ExtendIterationBudget(64, 20); extra != cb.GetMaxIterations() {
		t.Fatalf("remote productive wave 0 = %d, want %d", extra, cb.GetMaxIterations())
	}
	// Wave 1 re-reads the same file with zero new files -> wrap-up wave.
	cb.trackRemoteFileRead("sdk/CMakeLists.txt")
	if extra := cb.ExtendIterationBudget(128, 40); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("remote zero-novelty wave 1 = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	if cb.IterationExtensionGuidance() == "" {
		t.Fatalf("remote exploration wrap-up must carry directive")
	}
	// Wave 2 after wrap-up without finishing -> refused with closing report.
	cb.trackRemoteFileRead("sdk/CMakeLists.txt")
	if again := cb.ExtendIterationBudget(136, 48); again != 0 {
		t.Fatalf("remote post-wrap-up exploration = %d, want 0", again)
	}
	prompt, errText := cb.IterationRefusalReport(136, 48)
	if prompt == "" || !codingLoopExplorationStalled(errText) {
		t.Fatalf("remote exploration refusal report = (%q, %q), want non-empty prompt and exploration stalled error", prompt, errText)
	}
}

// Regression for the 2026-12-29 incident: a nested explorer (T1, kind=explore,
// role=explorer, wave=64) ran 192+ iterations (3 waves, 313 tool calls, 4
// compactions, sdk/CMakeLists.txt read 38 times) because Wave 1 (97 calls, 6
// stray new files, 2 compactions) and Wave 2 (122 calls, 7 stray new files, 1
// compaction) exceeded the flat newUniqueFiles<=2 threshold and the 256 hard
// cap had not fired yet.
func TestExplorationStallCatchesHighChurnLowNoveltyRatio(t *testing.T) {
	dir := t.TempDir()
	compactor := &SubAgentCompactor{}
	cb := &codingSubAgentCallbacks{
		subagent:  &CodingSubAgent{projectPath: dir, nestDepth: 1, role: codingRoleExplorer},
		task:      &TaskItem{Index: 1, Title: "盘点 SDK 结构与跨平台风险", Kind: v2.TaskKindExplore},
		compactor: compactor,
	}

	// Wave 0: 12 unique files across 88 read/search calls with 1 compaction
	// (7.3 calls/new file < 10) -> productive initial survey, continues.
	for i := 0; i < 12; i++ {
		cb.noteWaveFileRead(fmt.Sprintf("file_%02d.cpp", i))
	}
	for i := 0; i < 53; i++ {
		cb.noteWaveFileRead("sdk/CMakeLists.txt")
	}
	for i := 0; i < 23; i++ {
		cb.searchesRun = append(cb.searchesRun, CodingSubAgentSearchResult{Tool: "ripgrep", Query: "q"})
	}
	compactor.compactionCount = 1
	want := codingSpawnRoleMaxIterations(codingRoleExplorer)
	if extra := cb.ExtendIterationBudget(64, 88); extra != want {
		t.Fatalf("productive wave 0 extension = %d, want %d", extra, want)
	}

	// Wave 1: 97 read/search calls with 6 stray new files (16.2 calls/new file
	// >= 10) and 2 compactions -> saturated churn, enters wrap-up wave instead
	// of continuing for another 64 iterations.
	for i := 0; i < 6; i++ {
		cb.noteWaveFileRead(fmt.Sprintf("stray_%02d.h", i))
	}
	for i := 0; i < 38; i++ {
		cb.noteWaveFileRead("sdk/CMakeLists.txt")
	}
	for i := 0; i < 53; i++ {
		cb.searchesRun = append(cb.searchesRun, CodingSubAgentSearchResult{Tool: "ripgrep", Query: "q2"})
	}
	compactor.compactionCount = 3
	if extra := cb.ExtendIterationBudget(128, 185); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("high-churn wave 1 extension = %d, want wrap-up %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	if cb.IterationExtensionGuidance() == "" {
		t.Fatalf("high-churn exploration wrap-up must carry synthesize directive")
	}

	// Productive wave 1 with high novelty (10 new files in 50 calls = 5 calls/file)
	// stays below the churn ratio and continues normally.
	if stalled, _ := explorationWaveIsStalled(explorationWaveStats{
		idleIterations:    96,
		waveExtensions:    1,
		readSearchCalls:   50,
		newUniqueFiles:    10,
		compactionsInWave: 1,
	}); stalled {
		t.Fatalf("productive wave (50 calls, 10 new files) must not stall")
	}
}

func TestReadOnlyMidWaveConvergenceNudgeAndObservedFilesRead(t *testing.T) {
	t.Run("repeat read of same file triggers one-shot convergence nudge", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1, role: codingRoleExplorer},
			task:     &TaskItem{Index: 1, Title: "盘点 SDK 结构", Kind: v2.TaskKindExplore},
		}
		for i := 0; i < codingSubAgentExploreMidWaveRepeatReadLimit; i++ {
			cb.noteWaveFileRead("sdk/CMakeLists.txt")
		}
		cb.TurnIterationCeiling(codingSubAgentMidWaveRepeatReadMinIdle)
		nudge := cb.pendingMidWaveExplorationNudge()
		if nudge == "" || !strings.Contains(nudge, "sdk/CMakeLists.txt") {
			t.Fatalf("expected read-only repeat-read convergence nudge naming sdk/CMakeLists.txt, got %q", nudge)
		}
		if again := cb.pendingMidWaveExplorationNudge(); again != "" {
			t.Fatalf("read-only mid-wave nudge must be one-shot per wave, got %q", again)
		}
	})

	t.Run("post-compaction read churn triggers convergence nudge", func(t *testing.T) {
		compactor := &SubAgentCompactor{compactionCount: 1}
		cb := &codingSubAgentCallbacks{
			subagent:  &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1, role: codingRoleExplorer},
			task:      &TaskItem{Index: 1, Title: "盘点 SDK 结构", Kind: v2.TaskKindExplore},
			compactor: compactor,
		}
		for i := 0; i < codingSubAgentExploreChurnCalls; i++ {
			cb.noteWaveFileRead(fmt.Sprintf("f_%02d.h", i))
		}
		cb.TurnIterationCeiling(30)
		nudge := cb.pendingMidWaveExplorationNudge()
		if nudge == "" {
			t.Fatalf("expected post-compaction read-only convergence nudge")
		}
		if again := cb.pendingMidWaveExplorationNudge(); again != "" {
			t.Fatalf("post-compaction convergence nudge must be one-shot, got %q", again)
		}
	})

	t.Run("search-heavy post-compaction churn triggers convergence nudge", func(t *testing.T) {
		compactor := &SubAgentCompactor{compactionCount: 1}
		cb := &codingSubAgentCallbacks{
			subagent:  &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1, role: codingRoleExplorer},
			task:      &TaskItem{Index: 1, Title: "盘点 SDK 结构", Kind: v2.TaskKindExplore},
			compactor: compactor,
		}
		for i := 0; i < codingSubAgentExploreChurnCalls; i++ {
			cb.searchesRun = append(cb.searchesRun, CodingSubAgentSearchResult{Tool: "ripgrep", Query: "q"})
		}
		cb.TurnIterationCeiling(30)
		if nudge := cb.pendingMidWaveExplorationNudge(); nudge == "" {
			t.Fatalf("expected search-heavy post-compaction read-only convergence nudge")
		}
	})

	t.Run("verify task running new commands is exempt from read-only convergence nudge", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 2, Title: "运行构建与测试", Kind: v2.TaskKindVerify},
			commandsRun: []CodingSubAgentCommandResult{
				{Command: "ctest --output-on-failure", WorkingDir: ".", Succeeded: true},
			},
		}
		for i := 0; i < codingSubAgentExploreMidWaveRepeatReadLimit; i++ {
			cb.noteWaveFileRead("build/Testing/Temporary/LastTest.log")
		}
		cb.TurnIterationCeiling(20)
		if nudge := cb.pendingMidWaveExplorationNudge(); nudge != "" {
			t.Fatalf("verify wave with new commands must not get read-only convergence nudge, got %q", nudge)
		}
	})

	t.Run("observed files read includes windowed seenReadFiles for compaction", func(t *testing.T) {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir(), nestDepth: 1, role: codingRoleExplorer},
			task:     &TaskItem{Index: 1, Title: "盘点 SDK 结构", Kind: v2.TaskKindExplore},
		}
		cb.noteWaveFileRead("src/stamp_chain.cpp")
		cb.noteWaveFileRead("sdk/src/qmstamp_reg.cpp")
		if len(cb.getFilesRead()) != 0 {
			t.Fatalf("windowed reads must not populate edit-snapshot filesRead, got %v", cb.getFilesRead())
		}
		observed := cb.getObservedFilesRead()
		if len(observed) != 2 || observed[0] != "sdk/src/qmstamp_reg.cpp" || observed[1] != "src/stamp_chain.cpp" {
			t.Fatalf("getObservedFilesRead() = %v, want [sdk/src/qmstamp_reg.cpp src/stamp_chain.cpp]", observed)
		}
	})
}
