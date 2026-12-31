package guiapp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func requireGitForVRepoTest(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not available")
	}
	return path
}

func gitTestRun(t *testing.T, git, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := runVCSCommand(ctx, git, dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func TestGitVirtualRepositoryCommitPushAndRevert(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")
	gitTestRun(t, git, root, "init", "--bare", remote)
	gitTestRun(t, git, root, "clone", remote, work)
	gitTestRun(t, git, work, "config", "user.email", "test@example.com")
	gitTestRun(t, git, work, "config", "user.name", "VRepo Test")
	file := filepath.Join(work, "hello.txt")
	if err := os.WriteFile(file, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := VirtualRepositoryOperationRequest{Action: "commit_push", Message: "initial"}
	if _, err := executeGitVirtualRepositoryOperation(context.Background(), git, work, req, nil, "", remote); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, git, work, "status", "--porcelain"); got != "" {
		t.Fatalf("working tree not clean: %q", got)
	}
	if err := os.WriteFile(file, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "untracked.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := executeGitVirtualRepositoryOperation(context.Background(), git, work, VirtualRepositoryOperationRequest{Action: "revert"}, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil || strings.ReplaceAll(string(data), "\r\n", "\n") != "one\n" {
		t.Fatalf("tracked file was not reverted: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(work, "untracked.txt")); err != nil {
		t.Fatalf("untracked file should remain: %v", err)
	}
}

func TestGitAskPassScriptDoesNotContainSecret(t *testing.T) {
	askpass, err := createGitAskPassScript()
	if err != nil {
		t.Fatal(err)
	}
	defer askpass.cleanup()
	data, err := os.ReadFile(askpass.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "super-secret") {
		t.Fatal("askpass script contains a secret")
	}
}

func TestGitVirtualRepositoryCheckoutBranchAndDefault(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root := t.TempDir()
	remote, seed := filepath.Join(root, "remote.git"), filepath.Join(root, "seed")
	gitTestRun(t, git, root, "init", "--bare", remote)
	gitTestRun(t, git, root, "clone", remote, seed)
	gitTestRun(t, git, seed, "config", "user.email", "test@example.com")
	gitTestRun(t, git, seed, "config", "user.name", "VRepo Test")
	if err := os.WriteFile(filepath.Join(seed, "main.txt"), []byte("main"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, seed, "add", ".")
	gitTestRun(t, git, seed, "commit", "-m", "main")
	gitTestRun(t, git, seed, "push", "origin", "HEAD")
	gitTestRun(t, git, seed, "checkout", "-b", "feature/test")
	if err := os.WriteFile(filepath.Join(seed, "feature.txt"), []byte("feature"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, seed, "add", ".")
	gitTestRun(t, git, seed, "commit", "-m", "feature")
	gitTestRun(t, git, seed, "push", "origin", "feature/test")

	repo := &VirtualRepository{Version: 1, ID: "repo", Name: "Repo", RootPath: root, Nodes: []VirtualRepositoryNode{{ID: "feature", Name: "Feature", Repository: &VirtualRepositoryBinding{Kind: "git", RelativePath: "feature", RemoteURL: remote, RefType: "branch", RefName: "feature/test", Enabled: true}}}}
	if err := (&App{}).checkoutVirtualRepositoryNode(context.Background(), repo, "feature"); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, git, filepath.Join(root, "feature"), "branch", "--show-current"); got != "feature/test" {
		t.Fatalf("branch=%q", got)
	}

	repo.Nodes = []VirtualRepositoryNode{{ID: "default", Name: "Default", Repository: &VirtualRepositoryBinding{Kind: "git", RelativePath: "default", RemoteURL: remote, Enabled: true}}}
	if err := (&App{}).checkoutVirtualRepositoryNode(context.Background(), repo, "default"); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, git, filepath.Join(root, "default"), "branch", "--show-current"); got == "feature/test" {
		t.Fatalf("blank ref cloned feature branch")
	}
}

func setupGitRepoWithSubmodule(t *testing.T, git string) (root, mainRemote string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")

	root = t.TempDir()
	subRemote, subSeed := filepath.Join(root, "sub.git"), filepath.Join(root, "sub-seed")
	mainRemote, mainSeed := filepath.Join(root, "main.git"), filepath.Join(root, "main-seed")
	gitTestRun(t, git, root, "init", "--bare", subRemote)
	gitTestRun(t, git, root, "clone", subRemote, subSeed)
	gitTestRun(t, git, subSeed, "config", "user.email", "test@example.com")
	gitTestRun(t, git, subSeed, "config", "user.name", "VRepo Test")
	if err := os.WriteFile(filepath.Join(subSeed, "sub.txt"), []byte("submodule content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, subSeed, "add", ".")
	gitTestRun(t, git, subSeed, "commit", "-m", "init sub")
	gitTestRun(t, git, subSeed, "push", "origin", "HEAD")

	gitTestRun(t, git, root, "init", "--bare", mainRemote)
	gitTestRun(t, git, root, "clone", mainRemote, mainSeed)
	gitTestRun(t, git, mainSeed, "config", "user.email", "test@example.com")
	gitTestRun(t, git, mainSeed, "config", "user.name", "VRepo Test")
	if err := os.WriteFile(filepath.Join(mainSeed, "main.txt"), []byte("main content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, mainSeed, "submodule", "add", subRemote, "deps/sub")
	gitTestRun(t, git, mainSeed, "add", ".")
	gitTestRun(t, git, mainSeed, "commit", "-m", "add submodule")
	gitTestRun(t, git, mainSeed, "push", "origin", "HEAD")
	return root, mainRemote
}

func TestGitVirtualRepositoryCheckoutRecursivelyInitializesSubmodules(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root, mainRemote := setupGitRepoWithSubmodule(t, git)

	repo := &VirtualRepository{
		Version:  1,
		ID:       "repo",
		Name:     "Repo",
		RootPath: root,
		Nodes: []VirtualRepositoryNode{{
			ID:   "main",
			Name: "Main",
			Repository: &VirtualRepositoryBinding{
				Kind:         "git",
				RelativePath: "checkout",
				RemoteURL:    mainRemote,
				Enabled:      true,
			},
		}},
	}
	if err := (&App{}).checkoutVirtualRepositoryNode(context.Background(), repo, "main"); err != nil {
		t.Fatal(err)
	}
	subFile := filepath.Join(root, "checkout", "deps", "sub", "sub.txt")
	data, err := os.ReadFile(subFile)
	if err != nil {
		t.Fatalf("expected submodule file to be checked out: %v", err)
	}
	if strings.ReplaceAll(string(data), "\r\n", "\n") != "submodule content\n" {
		t.Fatalf("unexpected submodule content: %q", string(data))
	}
}

func TestGitVirtualRepositorySyncInitializesExistingCheckoutSubmodules(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root, mainRemote := setupGitRepoWithSubmodule(t, git)

	// Simulate an existing checkout created before --recurse-submodules was enabled.
	work := filepath.Join(root, "existing")
	gitTestRun(t, git, root, "clone", mainRemote, work)
	subFile := filepath.Join(work, "deps", "sub", "sub.txt")
	if _, err := os.Stat(subFile); err == nil {
		t.Fatal("expected submodule file to be absent before sync")
	}

	if _, err := executeGitVirtualRepositoryOperation(context.Background(), git, work, VirtualRepositoryOperationRequest{Action: "sync"}, nil, "", mainRemote); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(subFile)
	if err != nil {
		t.Fatalf("expected submodule file to be checked out after sync: %v", err)
	}
	if strings.ReplaceAll(string(data), "\r\n", "\n") != "submodule content\n" {
		t.Fatalf("unexpected submodule content after sync: %q", string(data))
	}
}

func TestInspectGitVirtualRepositoryReportsTagMismatch(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	gitTestRun(t, git, root, "init", "--bare", remote)
	gitTestRun(t, git, root, "clone", remote, work)
	gitTestRun(t, git, work, "config", "user.email", "test@example.com")
	gitTestRun(t, git, work, "config", "user.name", "VRepo Test")
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, work, "add", ".")
	gitTestRun(t, git, work, "commit", "-m", "one")
	gitTestRun(t, git, work, "tag", "v1")
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, git, work, "commit", "-am", "two")
	status := (&App{}).inspectVirtualRepositoryNodeContext(context.Background(), root, VirtualRepositoryNode{
		ID: "tag", Name: "Tag",
		Repository: &VirtualRepositoryBinding{Kind: "git", RelativePath: "work", RemoteURL: remote, RefType: "tag", RefName: "v1", Enabled: true},
	})
	if status.ErrorCode != "ref_mismatch" {
		t.Fatalf("tag mismatch code=%q error=%q", status.ErrorCode, status.Error)
	}
}

func TestInspectEmptyGitVirtualRepositoryUsesUnbornDefaultBranch(t *testing.T) {
	git := requireGitForVRepoTest(t)
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	gitTestRun(t, git, root, "init", "--bare", remote)
	gitTestRun(t, git, root, "clone", remote, work)
	wantBranch := gitTestRun(t, git, work, "symbolic-ref", "--short", "HEAD")
	status := (&App{}).inspectVirtualRepositoryNodeContext(context.Background(), root, VirtualRepositoryNode{
		ID: "empty", Name: "Empty",
		Repository: &VirtualRepositoryBinding{Kind: "git", RelativePath: "work", RemoteURL: remote, Enabled: true},
	})
	if status.ErrorCode != "" || !status.Clean || status.Branch != wantBranch {
		t.Fatalf("empty repository status=%+v, want clean unborn branch %q", status, wantBranch)
	}
}
