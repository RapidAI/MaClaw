package codingagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// fakeGitDiffRunner is a scripted runner: the shared flow must not depend on
// a real repository to be testable.
type fakeGitDiffRunner struct {
	diff       string
	diffErr    error
	untracked  []string
	listErr    error
	workTree   bool
	workRaw    string
	workErr    error
	diffDir    string
	diffStaged bool
}

func (f *fakeGitDiffRunner) Diff(ctx context.Context, dir string, staged bool) (string, error) {
	f.diffDir = dir
	f.diffStaged = staged
	if f.diffErr != nil {
		return "", f.diffErr
	}
	return f.diff, nil
}

func (f *fakeGitDiffRunner) UntrackedFiles(ctx context.Context, dir string) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.untracked, nil
}

func (f *fakeGitDiffRunner) WorkTree(ctx context.Context, dir string) (bool, string, error) {
	return f.workTree, f.workRaw, f.workErr
}

func TestGitDiffCommand(t *testing.T) {
	if got := GitDiffCommand(false); got != "git diff -- ." {
		t.Fatalf("unstaged command = %q", got)
	}
	if got := GitDiffCommand(true); got != "git diff --staged -- ." {
		t.Fatalf("staged command = %q", got)
	}
}

func TestGitDiffUntrackedSectionSortsAndDedupes(t *testing.T) {
	got := GitDiffUntrackedSection("diff --git a/a.go b/a.go", []string{"b.txt", "a.txt", "b.txt", "  ", "a.txt"})
	want := "diff --git a/a.go b/a.go\n\nUntracked files:\n- a.txt\n- b.txt"
	if got != want {
		t.Fatalf("untracked section = %q, want %q", got, want)
	}
	if got := GitDiffUntrackedSection("diff", nil); got != "diff" {
		t.Fatalf("no untracked files must leave the diff alone, got %q", got)
	}
	if got := GitDiffUntrackedSection("", []string{"a.txt"}); got != "Untracked files:\n- a.txt" {
		t.Fatalf("empty diff section = %q", got)
	}
}

func TestGitDiffTruncateKeepsTheHead(t *testing.T) {
	short := "one\ntwo"
	if got := GitDiffTruncate(short); got != short {
		t.Fatalf("short diff must pass through, got %q", got)
	}
	lines := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	long := strings.Join(lines, "\n")
	got := GitDiffTruncate(long)
	gotLines := strings.Split(got, "\n")
	if len(gotLines) <= GitDiffKeepLines {
		t.Fatalf("truncated diff kept %d lines", len(gotLines))
	}
	if !strings.Contains(got, "line 0\n") || !strings.Contains(got, "more diff lines omitted") {
		t.Fatalf("truncated diff lost its head or marker: %q", got[:200])
	}
	if !strings.Contains(got, "120 more diff lines omitted") {
		t.Fatalf("truncated diff must count the omitted lines: %q", got[len(got)-120:])
	}
}

func TestGitDiffTruncateIfLargeUsesTheSharedThreshold(t *testing.T) {
	small := strings.Repeat("x", 100)
	if got := GitDiffTruncateIfLarge(small); got != small {
		t.Fatal("a small diff must not be trimmed")
	}
	large := strings.Repeat("diff line\n", GitDiffTruncateTokens)
	if got := GitDiffTruncateIfLarge(large); got == large {
		t.Fatal("a large diff must be trimmed")
	}
}

func TestGitDiffInspectBuildsTheSharedResult(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{diff: "diff --git a/a.go b/a.go", workTree: true, untracked: []string{"new.txt"}}
	text, nonGit, err := GitDiffInspect(context.Background(), runner, dir, false)
	if err != nil || nonGit {
		t.Fatalf("inspect = %q nonGit=%v err=%v", text, nonGit, err)
	}
	if runner.diffDir != dir || runner.diffStaged {
		t.Fatalf("runner saw dir=%q staged=%v", runner.diffDir, runner.diffStaged)
	}
	if !strings.Contains(text, "diff --git a/a.go b/a.go") || !strings.Contains(text, "Untracked files:\n- new.txt") {
		t.Fatalf("inspect text = %q", text)
	}
}

func TestGitDiffInspectSkipsUntrackedForStaged(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{diff: "staged diff", workTree: true, untracked: []string{"new.txt"}}
	text, _, err := GitDiffInspect(context.Background(), runner, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "Untracked files") {
		t.Fatalf("a staged diff must not list untracked files: %q", text)
	}
}

func TestGitDiffInspectReportsNonGitSoftly(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{workErr: errors.New("exit status 128"), workRaw: "fatal: not a git repository"}
	_, nonGit, err := GitDiffInspect(context.Background(), runner, dir, false)
	if !nonGit {
		t.Fatal("a workspace without a repository must be reported as nonGit")
	}
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("err = %v", err)
	}
	runner = &fakeGitDiffRunner{workTree: false, workRaw: "false"}
	_, nonGit, err = GitDiffInspect(context.Background(), runner, dir, false)
	if !nonGit || err == nil || !strings.Contains(err.Error(), "not a git work tree") {
		t.Fatalf("nonGit=%v err=%v", nonGit, err)
	}
}

func TestGitDiffInspectKeepsTheDiffWhenTheUntrackedListFails(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{diff: "diff body", workTree: true, listErr: errors.New("boom")}
	text, _, err := GitDiffInspect(context.Background(), runner, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if text != "diff body" {
		t.Fatalf("text = %q", text)
	}
}

func TestGitDiffInspectFailsOnADiffError(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{workTree: true, diffErr: errors.New("git diff failed")}
	_, nonGit, err := GitDiffInspect(context.Background(), runner, dir, false)
	if err == nil || nonGit {
		t.Fatalf("err = %v nonGit = %v", err, nonGit)
	}
}

func TestGitDiffInspectReportsAnEmptyWorkTree(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{workTree: true}
	text, _, err := GitDiffInspect(context.Background(), runner, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if text != GitDiffNoChanges {
		t.Fatalf("text = %q, want %q", text, GitDiffNoChanges)
	}
}

func TestGitDiffJoinOutputPutsTheWarningAfterTheDiff(t *testing.T) {
	if got := GitDiffJoinOutput("diff body\n", ""); got != "diff body\n" {
		t.Fatalf("a clean diff must pass through, got %q", got)
	}
	got := GitDiffJoinOutput("diff body\n", "warning: LF will be replaced by CRLF\n")
	want := "diff body\n\n[stderr] warning: LF will be replaced by CRLF"
	if got != want {
		t.Fatalf("joined output = %q, want %q", got, want)
	}
}

func TestGitDiffJoinOutputCapsTheDiffBody(t *testing.T) {
	big := strings.Repeat("x", GitDiffOutputCap+500)
	got := GitDiffJoinOutput(big, "")
	if len(got) >= len(big) {
		t.Fatalf("a huge diff must be capped, got %d bytes", len(got))
	}
	if !strings.HasSuffix(got, "\n... (output truncated)") {
		t.Fatalf("capped diff must say it was cut: %q", got[len(got)-40:])
	}
	if !utf8.ValidString(got) {
		t.Fatal("a capped diff must not end in a broken code point")
	}
}

// A probe that failed for another reason - git is missing, the directory
// cannot be read - is not "not a repository". Reporting it as such would let
// a final self-check pass without a diff.
func TestGitDiffInspectFailsHardWhenTheProbeFailsWithoutAMarker(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeGitDiffRunner{workErr: errors.New("exec: git not found in PATH")}
	_, nonGit, err := GitDiffInspect(context.Background(), runner, dir, false)
	if nonGit {
		t.Fatal("a broken git must not be reported as a workspace without a repository")
	}
	if err == nil || !strings.Contains(err.Error(), "cannot inspect") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "git diff unavailable") {
		t.Fatalf("the failure must keep the shared prefix: %v", err)
	}
}

// The marker list belongs to the contract: the desktop gate and the cloud
// tool have to read "not a repository" the same way.
func TestGitDiffOutputLooksNonGit(t *testing.T) {
	if !GitDiffOutputLooksNonGit("fatal: not a git repository (or any of the parent directories): .git") {
		t.Fatal("git's own message must be recognized")
	}
	if !GitDiffOutputLooksNonGit("这不是 git 仓库") {
		t.Fatal("the Chinese marker must be recognized")
	}
	if GitDiffOutputLooksNonGit("") {
		t.Fatal("an empty output must not be read as a non-git answer")
	}
	if GitDiffOutputLooksNonGit("fatal: detected dubious ownership in repository at '/repo'") {
		t.Fatal("a repository git refuses to touch is not a missing repository")
	}
}

// The warning block is capped like the desktop shell wrapper caps it, and it
// stands alone when the diff body is empty.
func TestGitDiffJoinOutputCapsTheWarningBlock(t *testing.T) {
	warning := strings.Repeat("w", GitDiffStderrCap+500)
	got := GitDiffJoinOutput("", warning)
	if !strings.HasPrefix(got, "[stderr] ") {
		t.Fatalf("an empty diff body must not leave a leading blank line: %q", got[:40])
	}
	if !strings.HasSuffix(got, "\n... (stderr truncated)") {
		t.Fatalf("a long warning must say it was cut: %q", got[len(got)-40:])
	}
	if len(got) > GitDiffStderrCap+64 {
		t.Fatalf("the warning block must stay capped, got %d bytes", len(got))
	}
}

// A diff that ends with a newline has no extra line: the omission count
// must match the lines the reader actually lost.
func TestGitDiffTruncateCountsRealLines(t *testing.T) {
	body := strings.Repeat("line\n", 200)
	got := GitDiffTruncate(body)
	if !strings.Contains(got, "120 more diff lines omitted") {
		t.Fatalf("truncated diff = %q", got[len(got)-80:])
	}
}

// The failure text is the same on both surfaces.
func TestGitDiffFailedMessage(t *testing.T) {
	if got := GitDiffFailedMessage("fatal: bad object"); got != "git diff failed: fatal: bad object" {
		t.Fatalf("failed message = %q", got)
	}
	if got := GitDiffFailedMessage("  "); got != "git diff failed" {
		t.Fatalf("failed message = %q", got)
	}
}

// A cut untracked list must say so: a reader that took it for the whole
// list would miss the files that were dropped.
func TestGitDiffUntrackedSectionMarksACutList(t *testing.T) {
	got := GitDiffUntrackedSection("diff body", []string{"a.txt", GitDiffUntrackedTruncated})
	want := "diff body\n\nUntracked files:\n- a.txt\n[(untracked list truncated)]"
	if got != want {
		t.Fatalf("untracked section = %q, want %q", got, want)
	}
}

func TestGitDiffNonGitSummaryKeepsTheSoftWording(t *testing.T) {
	summary := GitDiffNonGitSummary("/tmp/project")
	if !strings.Contains(summary, "not a Git repository") || !strings.Contains(summary, "coding audit") {
		t.Fatalf("summary = %q", summary)
	}
	if !strings.Contains(GitDiffNonGitSummary(""), "is not a Git repository") {
		t.Fatal("an empty label must still read as a repository answer")
	}
}
