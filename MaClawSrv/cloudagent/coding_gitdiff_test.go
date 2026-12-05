package cloudagent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// cloudGitForTest returns the git executable, skipping the test when git is
// not installed.
func cloudGitForTest(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("git"); err == nil {
		return path
	}
	if runtime.GOOS == "windows" {
		for _, path := range []string{
			`C:\Program Files\Git\cmd\git.exe`,
			`C:\Program Files\Git\bin\git.exe`,
			`C:\Program Files (x86)\Git\cmd\git.exe`,
		} {
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}
	t.Skip("git executable not found in PATH")
	return ""
}

// cloudRunGit runs git in dir with the same environment the tool uses, so
// the expected output and the tool's output are produced by the same git.
func cloudRunGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(cloudGitForTest(t), args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(nil)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

// cloudDiffRepo prepares a coding instance whose workspace holds a real git
// repository: one committed file, one modified file and one untracked file.
func cloudDiffRepo(t *testing.T, rt *Runtime) (Spec, string, *agentHost) {
	t.Helper()
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	repo := filepath.Join(instanceDir(rt, spec), "workspace", "repo")
	// putCoding faked a .git/HEAD so the jail root is the checkout; a real
	// repository replaces it.
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	cloudRunGit(t, repo, "-c", "init.defaultBranch=main", "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cloudRunGit(t, repo, "add", "main.go")
	cloudRunGit(t, repo,
		"-c", "user.email=test@example.com", "-c", "user.name=test",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "init")
	// The change under review: one modified file and one new untracked file.
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() { println(\"hi\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "newmodule.go"), []byte("package main\n\nfunc added() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{rt: rt, inst: inst, root: repo, coding: true, turn: context.Background()}
	return spec, repo, host
}

// cloudDiffTree lists the files of a directory, ignoring .git, so a test can
// prove that a read-only tool created or removed nothing.
func cloudDiffTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if rel == ".git" {
			return filepath.SkipDir
		}
		if info.IsDir() {
			return nil
		}
		out = append(out, fmt.Sprintf("%s:%d", rel, info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func cloudNormalizeNewlines(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// The cloud diff must read exactly like the shared contract: the same diff
// body git printed, plus the same untracked block.
func TestCloudGitDiffMatchesTheSharedResult(t *testing.T) {
	rt := openRuntime(t)
	_, repo, host := cloudDiffRepo(t, rt)

	stdout, stderr := cloudCaptureGit(t, repo, "diff", "--", ".")
	rawUntracked := cloudRunGit(t, repo, "ls-files", "--others", "--exclude-standard", "--", ".")
	expected := codingagent.GitDiffUntrackedSection(
		codingagent.GitDiffJoinOutput(stdout, stderr),
		strings.Split(strings.TrimSpace(rawUntracked), "\n"))

	out, failed := host.runTool("git_diff", "{}")
	if failed {
		t.Fatalf("git_diff failed: %s", out)
	}
	if cloudNormalizeNewlines(out) != cloudNormalizeNewlines(expected) {
		t.Fatalf("git_diff =\n%q\nwant\n%q", out, expected)
	}
	if !strings.Contains(out, "func main()") {
		t.Fatalf("git_diff lost the diff body: %q", out)
	}
	if !strings.Contains(out, "Untracked files:\n- newmodule.go") {
		t.Fatalf("git_diff lost the untracked block: %q", out)
	}
}

// git_diff must not touch the work tree: no staging, no index rewrite, no
// file written or removed, no commit.
func TestCloudGitDiffIsReadOnly(t *testing.T) {
	rt := openRuntime(t)
	_, repo, host := cloudDiffRepo(t, rt)

	// git status may refresh the index, so the snapshot comes after it.
	statusBefore := cloudRunGit(t, repo, "status", "--porcelain")
	indexBefore := cloudReadBytes(t, filepath.Join(repo, ".git", "index"))
	headBefore := strings.TrimSpace(cloudRunGit(t, repo, "rev-parse", "HEAD"))
	mainBefore := cloudReadBytes(t, filepath.Join(repo, "main.go"))
	newBefore := cloudReadBytes(t, filepath.Join(repo, "newmodule.go"))
	treeBefore := cloudDiffTree(t, repo)

	if _, failed := host.runTool("git_diff", "{}"); failed {
		t.Fatal("git_diff failed")
	}

	if got := cloudReadBytes(t, filepath.Join(repo, ".git", "index")); !bytes.Equal(got, indexBefore) {
		t.Fatal("git_diff rewrote the index: it must not stage anything")
	}
	if got := cloudRunGit(t, repo, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("git status changed:\n%q\n%q", statusBefore, got)
	}
	if got := strings.TrimSpace(cloudRunGit(t, repo, "rev-parse", "HEAD")); got != headBefore {
		t.Fatalf("git_diff moved HEAD: %q -> %q", headBefore, got)
	}
	if got := cloudReadBytes(t, filepath.Join(repo, "main.go")); !bytes.Equal(got, mainBefore) {
		t.Fatal("git_diff changed the modified file")
	}
	if got := cloudReadBytes(t, filepath.Join(repo, "newmodule.go")); !bytes.Equal(got, newBefore) {
		t.Fatal("git_diff changed the untracked file")
	}
	if got := cloudDiffTree(t, repo); strings.Join(got, "|") != strings.Join(treeBefore, "|") {
		t.Fatalf("git_diff changed the file tree:\n%v\n%v", treeBefore, got)
	}
}

// The staged view shows what is staged; the unstaged view does not.
func TestCloudGitDiffStagedMode(t *testing.T) {
	rt := openRuntime(t)
	_, repo, host := cloudDiffRepo(t, rt)
	cloudRunGit(t, repo, "add", "main.go")

	staged, failed := host.runTool("git_diff", `{"staged":true}`)
	if failed {
		t.Fatalf("staged git_diff failed: %s", staged)
	}
	if !strings.Contains(staged, "func main()") {
		t.Fatalf("the staged diff must show the staged change: %q", staged)
	}
	unstaged, failed := host.runTool("git_diff", "{}")
	if failed {
		t.Fatalf("git_diff failed: %s", unstaged)
	}
	if strings.Contains(unstaged, "func main()") {
		t.Fatalf("the unstaged diff must not repeat the staged change: %q", unstaged)
	}
	if !strings.Contains(unstaged, "Untracked files:\n- newmodule.go") {
		t.Fatalf("the unstaged diff must still list the untracked file: %q", unstaged)
	}
}

// A large diff must be trimmed by the shared rule, the same way the
// desktop trims it: the same head, the same omission marker.
func TestCloudGitDiffLargeResultUsesTheSharedTruncation(t *testing.T) {
	rt := openRuntime(t)
	_, repo, host := cloudDiffRepo(t, rt)
	// The body has to be over the shared token gate (about 5 KB) and under
	// the 8 KB stdout cap, so both surfaces trim it the same way.
	lines := make([]string, 0, 220)
	for i := 0; i < 220; i++ {
		lines = append(lines, fmt.Sprintf("changed line %03d payload", i))
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr := cloudCaptureGit(t, repo, "diff", "--", ".")
	rawUntracked := cloudRunGit(t, repo, "ls-files", "--others", "--exclude-standard", "--", ".")
	expected := codingagent.GitDiffTruncateIfLarge(codingagent.GitDiffUntrackedSection(
		codingagent.GitDiffJoinOutput(stdout, stderr),
		strings.Split(strings.TrimSpace(rawUntracked), "\n")))

	out, failed := host.runTool("git_diff", "{}")
	if failed {
		t.Fatalf("git_diff failed: %s", out)
	}
	if !strings.Contains(out, "more diff lines omitted") {
		t.Fatalf("a large diff must be trimmed by the shared rule: %q", out[:min(len(out), 200)])
	}
	if cloudNormalizeNewlines(out) != cloudNormalizeNewlines(expected) {
		t.Fatalf("git_diff =\n%q\nwant\n%q", out, expected)
	}
}

// A workspace without a repository is not a failure: there was nothing to
// diff, and the file changes were tracked elsewhere.
func TestCloudGitDiffWithoutARepositoryIsSoft(t *testing.T) {
	rt := openRuntime(t)
	root := t.TempDir()
	// The temporary directory can sit inside an unrelated checkout (a home
	// directory that happens to be a repository); the ceiling stops git from
	// walking up into it.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	host := &agentHost{rt: rt, coding: true, turn: context.Background(), root: root}
	out, failed := host.runTool("git_diff", "{}")
	if failed {
		t.Fatalf("a workspace without a repository must not fail: %s", out)
	}
	if !strings.Contains(out, "not a Git repository") {
		t.Fatalf("git_diff = %q", out)
	}
}

// The diff must stay inside the jail.
func TestCloudGitDiffRefusesToLeaveTheJail(t *testing.T) {
	rt := openRuntime(t)
	_, _, host := cloudDiffRepo(t, rt)
	for _, path := range []string{"../..", "/etc", "..\\.."} {
		out, failed := host.runTool("git_diff", fmt.Sprintf(`{"path":%q}`, path))
		if !failed {
			t.Fatalf("path %q must be refused, got %q", path, out)
		}
	}
}

// The diff tool works on directories: a path that points at a file is
// refused with the shared error shape.
func TestCloudGitDiffRefusesAFilePath(t *testing.T) {
	rt := openRuntime(t)
	_, _, host := cloudDiffRepo(t, rt)
	out, failed := host.runTool("git_diff", "{\"path\":\"main.go\"}")
	if !failed {
		t.Fatalf("a file path must be refused, got %q", out)
	}
	if !strings.Contains(out, "is not a directory") {
		t.Fatalf("git_diff = %q", out)
	}
}

// The cloud joins git's two streams itself, so the capture has to keep them
// apart. The bound must not break the pipe: git has to be able to finish
// writing after the cap is reached.
func TestCloudGitCommandKeepsTheStreamsApart(t *testing.T) {
	cloudGitForTest(t)
	result := gitCommand(context.Background(), gitCommandSpec{
		env:      gitEnv(nil),
		timeout:  10 * time.Second,
		separate: true,
		limit:    64 << 10,
	}, "-c", "alias.probe=!echo TO_STDERR 1>&2", "probe")
	if result.err != nil {
		t.Fatalf("git command failed: %v (stdout=%q stderr=%q)", result.err, result.stdout, result.stderr)
	}
	if strings.Contains(result.stdout, "TO_STDERR") {
		t.Fatalf("the warning block must not land in the diff body: %q", result.stdout)
	}
	if !strings.Contains(result.stderr, "TO_STDERR") {
		t.Fatalf("stderr = %q", result.stderr)
	}
	if result.truncated {
		t.Fatal("a short command must not report truncation")
	}
}

// A stream that hits the capture limit must report it: the reader has to
// know the answer is incomplete.
func TestCloudGitCommandReportsTruncation(t *testing.T) {
	result := gitCommand(context.Background(), gitCommandSpec{
		env:      gitEnv(nil),
		timeout:  10 * time.Second,
		separate: true,
		limit:    16,
	}, "-c", "alias.probe=!echo AAAAAAAAAAAAAAAA", "probe")
	if result.err != nil {
		t.Fatalf("git command failed: %v", result.err)
	}
	if !result.truncated {
		t.Fatal("a stream past the limit must report truncation")
	}
	if len(result.stdout) > 16 {
		t.Fatalf("the captured stream must stay bounded, got %d bytes", len(result.stdout))
	}
}

// A read-only child may read the diff; it still may not write.
func TestCloudChildSeesGitDiff(t *testing.T) {
	explorer, err := cloudChildRolePolicy(codingagent.RoleExplorer)
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := cloudChildRolePolicy(codingagent.RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if !explorer.Allows("git_diff") || !reviewer.Allows("git_diff") {
		t.Fatal("a read-only child must be able to read the diff")
	}
	host := &agentHost{coding: true, policy: explorer}
	names := map[string]bool{}
	for _, tool := range host.BuildTools("") {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	if !names["git_diff"] {
		t.Fatal("a child must see git_diff")
	}
	gate := &agentHost{policy: explorer}
	if reason, denied := gate.denyChildTool("git_diff", `{"path":"."}`); denied {
		t.Fatalf("git_diff must stay available to a read-only child, got %q", reason)
	}
}

// cloudCaptureGit keeps git's stdout and stderr apart, the way the tool
// reads them.
func cloudCaptureGit(t *testing.T, dir string, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(cloudGitForTest(t), args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(nil)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, stderr.String())
	}
	return stdout.String(), stderr.String()
}

func cloudReadBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}
