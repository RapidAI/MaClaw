package guiapp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// The desktop and the cloud must read the same diff: the body git printed
// plus the shared untracked block. A reviewer that moves between the two
// surfaces may not see two different diffs of the same change.
func TestCodingSubAgentGitDiffMatchesTheSharedResult(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "main.go")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "-c", "commit.gpgsign=false", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc changed() {}\n"), 0644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "new_feature.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write untracked file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 7, Title: "diff matches the shared result"},
	}
	result := cb.executeToolWithOutcome("git_diff", `{}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("git_diff outcome = %q, text=%q", result.Outcome, result.Text)
	}

	stdout, stderr := gitCaptureForTest(t, repo, "diff", "--", ".")
	rawUntracked := gitOutputForTest(t, repo, "ls-files", "--others", "--exclude-standard", "--", ".")
	expected := codingagent.GitDiffUntrackedSection(
		codingagent.GitDiffJoinOutput(stdout, stderr),
		strings.Split(strings.TrimSpace(rawUntracked), "\n"))
	// The shell may hand the diff back with CRLF line endings; the content is
	// what both surfaces have to agree on.
	if normalizeGitDiffText(result.Text) != normalizeGitDiffText(expected) {
		t.Fatalf("git_diff =\n%q\nwant\n%q", result.Text, expected)
	}
	if !strings.Contains(result.Text, "func changed") {
		t.Fatalf("git_diff lost the diff body: %q", result.Text)
	}
	if !strings.Contains(result.Text, "Untracked files:\n- new_feature.go") {
		t.Fatalf("git_diff lost the untracked block: %q", result.Text)
	}
}

// The desktop git_diff must not stage, commit or write anything either.
func TestCodingSubAgentGitDiffIsReadOnly(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "main.go")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "-c", "commit.gpgsign=false", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc changed() {}\n"), 0644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 8, Title: "diff stays read only"},
	}
	statusBefore := gitOutputForTest(t, repo, "status", "--porcelain")
	indexBefore, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	headBefore := strings.TrimSpace(gitOutputForTest(t, repo, "rev-parse", "HEAD"))
	mainBefore, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}

	if result := cb.executeToolWithOutcome("git_diff", `{}`); result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("git_diff outcome = %q, text=%q", result.Outcome, result.Text)
	}

	indexAfter, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	if string(indexAfter) != string(indexBefore) {
		t.Fatal("git_diff rewrote the index: it must not stage anything")
	}
	if got := gitOutputForTest(t, repo, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("git status changed:\n%q\n%q", statusBefore, got)
	}
	if got := strings.TrimSpace(gitOutputForTest(t, repo, "rev-parse", "HEAD")); got != headBefore {
		t.Fatalf("git_diff moved HEAD: %q -> %q", headBefore, got)
	}
	mainAfter, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if string(mainAfter) != string(mainBefore) {
		t.Fatal("git_diff changed the modified file")
	}
}

// gitCaptureForTest keeps git's stdout and stderr apart, the way the
// shell wrapper presents them to the tool.
// A large diff must be trimmed by the shared rule, the same way the cloud
// trims it: the same head, the same omission marker.
func TestCodingSubAgentGitDiffLargeResultUsesTheSharedTruncation(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	runGitForTest(t, "", "init", repo)
	// The body has to be over the shared token gate (about 5 KB) and under
	// the 8 KB stdout cap, so both surfaces trim it the same way.
	lines := make([]string, 0, 220)
	for i := 0; i < 220; i++ {
		lines = append(lines, fmt.Sprintf("changed line %03d payload", i))
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(body), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "big.txt")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "-c", "commit.gpgsign=false", "commit", "-m", "init")
	changed := make([]string, 0, 220)
	for i := 0; i < 220; i++ {
		changed = append(changed, fmt.Sprintf("edited line %03d payload", i))
	}
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(strings.Join(changed, "\n")+"\n"), 0644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 9, Title: "large diff uses the shared truncation"},
	}
	result := cb.executeToolWithOutcome("git_diff", `{}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("git_diff outcome = %q, text=%q", result.Outcome, result.Text)
	}
	truncated := truncateToolResultForSubAgent("git_diff", result.Text)

	stdout, stderr := gitCaptureForTest(t, repo, "diff", "--", ".")
	expected := codingagent.GitDiffTruncateIfLarge(codingagent.GitDiffUntrackedSection(
		codingagent.GitDiffJoinOutput(stdout, stderr), nil))
	if !strings.Contains(truncated, "more diff lines omitted") {
		t.Fatalf("a large diff must be trimmed by the shared rule: %q", truncated)
	}
	if normalizeGitDiffText(truncated) != normalizeGitDiffText(expected) {
		t.Fatalf("truncated git_diff =\n%q\nwant\n%q", truncated, expected)
	}
}

// A workspace without a repository is not a failure: there was nothing to
// diff, and the file changes were tracked by the coding audit instead.
func TestCodingSubAgentGitDiffWithoutARepositoryIsSoft(t *testing.T) {
	root := t.TempDir()
	// The temporary directory can sit inside an unrelated checkout (a home
	// directory that happens to be a repository); the ceiling stops git from
	// walking up into it.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: root},
		task:     &TaskItem{Index: 10, Title: "a workspace without a repository is soft"},
	}
	result := cb.executeToolWithOutcome("git_diff", "{}")
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("git_diff outcome = %q, text=%q", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "not a Git repository") {
		t.Fatalf("git_diff = %q", result.Text)
	}
}

// A probe that could not run is not a workspace without a repository. The
// self-check has to fail loudly, or the final gate would pass without a
// diff.
func TestLocalGitDiffRunnerFailsHardWhenTheProbeCannotRun(t *testing.T) {
	root := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: root},
		task:     &TaskItem{Index: 11, Title: "a probe that cannot run fails loudly"},
	}
	// A cancelled context is the portable way to stop the work-tree probe
	// from running: the git binary itself is resolved to an absolute path
	// on this host, so an empty PATH would not break it.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, nonGit, err := codingagent.GitDiffInspect(ctx, localGitDiffRunner{c: cb}, root, false)
	if nonGit {
		t.Fatal("a probe that could not run must not be read as a missing repository")
	}
	if err == nil || !strings.Contains(err.Error(), "cannot inspect") {
		t.Fatalf("err = %v", err)
	}
}

// The git diff joins git's two streams itself, so the audited shell has to
// hand them over separately. An ordinary command must not keep a second
// copy of its raw output.
func TestCodingBashCapturedKeepsTheStreamsApart(t *testing.T) {
	cmd := "printf OUT; printf ERR 1>&2"
	if runtime.GOOS == "windows" {
		cmd = "Write-Output OUT; Write-Error ERR"
	}
	captured := executeCodingBashCaptured(context.Background(), map[string]interface{}{"command": cmd})
	if !strings.Contains(captured.Stdout, "OUT") {
		t.Fatalf("stdout = %q", captured.Stdout)
	}
	if !strings.Contains(captured.Stderr, "ERR") {
		t.Fatalf("stderr = %q", captured.Stderr)
	}
	if strings.Contains(captured.Stdout, "ERR") {
		t.Fatalf("the warning block must not land in the diff body: %q", captured.Stdout)
	}
	plain := executeCodingBashWithContext(context.Background(), map[string]interface{}{"command": cmd}, nil)
	if plain.Stdout != "" || plain.Stderr != "" {
		t.Fatalf("an ordinary command must not keep its raw streams: %q %q", plain.Stdout, plain.Stderr)
	}
}

func gitCaptureForTest(t *testing.T, dir string, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(gitForTest(t), args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, stderr.String())
	}
	return stdout.String(), stderr.String()
}

func gitOutputForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitForTest(t), args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(output))
	}
	return string(output)
}

func normalizeGitDiffText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}
