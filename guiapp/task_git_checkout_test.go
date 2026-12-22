package guiapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func createTestRemoteRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()
	work := filepath.Join(base, "seed")
	bare := filepath.Join(base, "demo.git")

	mustGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	if err := os.MkdirAll(filepath.Join(work, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "sub", "app.txt"), []byte("sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(work, "add", ".")
	mustGit(work, "commit", "-m", "initial")

	mustGit(base, "clone", "--bare", work, bare)
	return bare
}

func TestPrepareTaskGitWorkspace_CacheAndIsolatedWorktrees(t *testing.T) {
	bare := createTestRemoteRepo(t)
	dataDir := t.TempDir()
	meta := CloudGitPublic{
		Connected: true,
		Service:   "github",
		Origin:    "https://github.com",
		Repo:      "acme/demo",
		Dir:       "sub",
	}

	first, err := prepareTaskGitWorkspace(dataDir, bare, meta, "", "", "")
	if err != nil {
		t.Fatalf("first checkout failed: %v", err)
	}
	if first.ReusedCache {
		t.Fatalf("expected first checkout to clone cache, got reused")
	}
	if !first.IsWorktree {
		t.Fatalf("expected first checkout to use worktree")
	}
	if filepath.Base(first.WorkDir) != "sub" {
		t.Fatalf("expected subdir work_dir, got %s", first.WorkDir)
	}
	if !strings.HasPrefix(first.Branch, "task/") {
		t.Fatalf("expected task/* branch, got %s", first.Branch)
	}

	second, err := prepareTaskGitWorkspace(dataDir, bare, meta, "", "", "")
	if err != nil {
		t.Fatalf("second checkout failed: %v", err)
	}
	if !second.ReusedCache {
		t.Fatalf("expected second checkout to reuse cache")
	}
	if !second.IsWorktree {
		t.Fatalf("expected second checkout to use worktree")
	}
	if second.RepoRoot == first.RepoRoot {
		t.Fatalf("expected distinct worktree roots, both got %s", first.RepoRoot)
	}
	if second.Branch == first.Branch {
		t.Fatalf("expected distinct branches, both got %s", first.Branch)
	}
	if second.CacheDir != first.CacheDir {
		t.Fatalf("expected shared cache dir, got %s vs %s", first.CacheDir, second.CacheDir)
	}
}

func TestPrepareTaskGitWorkspace_CustomDirReuseAndMismatch(t *testing.T) {
	bare := createTestRemoteRepo(t)
	otherBare := createTestRemoteRepo(t)
	dataDir := t.TempDir()
	customDir := filepath.Join(t.TempDir(), "my-demo")
	meta := CloudGitPublic{
		Connected: true,
		Service:   "github",
		Origin:    "https://github.com",
		Repo:      "acme/demo",
	}

	first, err := prepareTaskGitWorkspace(dataDir, bare, meta, customDir, "", "")
	if err != nil {
		t.Fatalf("custom dir clone failed: %v", err)
	}
	if first.IsWorktree || first.ReusedCache {
		t.Fatalf("expected fresh direct clone, got %+v", first)
	}

	second, err := prepareTaskGitWorkspace(dataDir, bare, meta, customDir, "", "")
	if err != nil {
		t.Fatalf("custom dir reuse failed: %v", err)
	}
	if !second.ReusedCache || second.IsWorktree {
		t.Fatalf("expected direct reuse, got %+v", second)
	}

	if _, err := prepareTaskGitWorkspace(dataDir, otherBare, meta, customDir, "", ""); err == nil {
		t.Fatalf("expected error on mismatched remote")
	}

	nonGit := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonGit, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareTaskGitWorkspace(dataDir, bare, meta, nonGit, "", ""); err == nil {
		t.Fatalf("expected error on non-empty non-git directory")
	}
}

func TestResolveTaskGitSubdirRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveTaskGitSubdir(root, "../escape"); err == nil {
		t.Fatalf("expected traversal error")
	}
	if _, err := resolveTaskGitSubdir(root, "/abs"); err == nil {
		t.Fatalf("expected absolute path error")
	}
}

func TestPrepareTaskGitWorkspace_DisambiguatesSameLeafRepoAndCleansUpBadSubdir(t *testing.T) {
	firstBare := createTestRemoteRepo(t)
	secondBare := createTestRemoteRepo(t)
	dataDir := t.TempDir()

	firstMeta := CloudGitPublic{Connected: true, Service: "github", Origin: "https://github.com", Repo: "alice/demo"}
	secondMeta := CloudGitPublic{Connected: true, Service: "github", Origin: "https://github.com", Repo: "bob/demo"}

	first, err := prepareTaskGitWorkspace(dataDir, firstBare, firstMeta, "", "", "")
	if err != nil {
		t.Fatalf("first repo checkout failed: %v", err)
	}
	second, err := prepareTaskGitWorkspace(dataDir, secondBare, secondMeta, "", "", "")
	if err != nil {
		t.Fatalf("second repo with same leaf name failed: %v", err)
	}
	if first.CacheDir == second.CacheDir {
		t.Fatalf("expected distinct cache dirs for alice/demo and bob/demo, both got %s", first.CacheDir)
	}

	// Bad subdirectory must fail without leaving an orphan worktree behind.
	beforeList, _ := runPlainGit(first.CacheDir, "worktree", "list", "--porcelain")
	badMeta := CloudGitPublic{Connected: true, Service: "github", Origin: "https://github.com", Repo: "alice/demo", Dir: "does-not-exist"}
	if _, err := prepareTaskGitWorkspace(dataDir, firstBare, badMeta, "", "", ""); err == nil {
		t.Fatalf("expected error for nonexistent subdir")
	}
	afterList, _ := runPlainGit(first.CacheDir, "worktree", "list", "--porcelain")
	if beforeList != afterList {
		t.Fatalf("expected failed subdir checkout to clean up worktree\nbefore:\n%s\nafter:\n%s", beforeList, afterList)
	}

	// Regular file occupying the leaf slot must also disambiguate cleanly.
	fileDataDir := t.TempDir()
	blocker := filepath.Join(fileDataDir, "github", "demo")
	if err := os.MkdirAll(filepath.Dir(blocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	third, err := prepareTaskGitWorkspace(fileDataDir, firstBare, firstMeta, "", "", "")
	if err != nil {
		t.Fatalf("expected file blocker to disambiguate cache key, got error: %v", err)
	}
	if filepath.Base(third.CacheDir) != "alice__demo" {
		t.Fatalf("expected alice__demo cache dir, got %s", third.CacheDir)
	}
}
