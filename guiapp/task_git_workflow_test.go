package guiapp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeTaskGitPolicy(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", TaskGitPolicyAutoDraftPR, true},
		{"manual", TaskGitPolicyManual, true},
		{"AUTO_DRAFT_PR", TaskGitPolicyAutoDraftPR, true},
		{"auto_pr", TaskGitPolicyAutoPR, true},
		{"bogus", "", false},
	}
	for _, tc := range cases {
		got, err := normalizeTaskGitPolicy(tc.in)
		if (err == nil) != tc.ok {
			t.Errorf("normalizeTaskGitPolicy(%q) err=%v, want ok=%v", tc.in, err, tc.ok)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeTaskGitPolicy(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTaskGitViewFromTagsIncludesPolicy(t *testing.T) {
	view := taskGitViewFromTags([]string{
		"task_git_service:github",
		"task_git_origin:https://github.com",
		"task_git_repo:acme/app",
		"task_git_policy:manual",
	})
	if !view.Connected || view.CommitPolicy != TaskGitPolicyManual {
		t.Fatalf("unexpected view: %+v", view)
	}

	defaulted := taskGitViewFromTags([]string{
		"task_git_service:github",
		"task_git_origin:https://github.com",
		"task_git_repo:acme/app",
	})
	if defaulted.CommitPolicy != TaskGitPolicyAutoDraftPR {
		t.Fatalf("expected default auto_draft_pr, got %q", defaulted.CommitPolicy)
	}
}

func TestListTaskGitDirtyFilesSubdirScoping(t *testing.T) {
	dir := t.TempDir()
	if _, err := runPlainGit(dir, "init", "-b", "main"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if _, err := runPlainGit(dir, "config", "user.email", "test@example.com"); err != nil {
		t.Fatalf("git config email: %v", err)
	}
	if _, err := runPlainGit(dir, "config", "user.name", "Test"); err != nil {
		t.Fatalf("git config name: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "modules", "foo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "modules", "foo", "a.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}

	inDir, outsideDir, all := listTaskGitDirtyFiles(dir, "modules/foo")
	if len(inDir) != 1 || len(outsideDir) != 1 || len(all) != 2 {
		t.Fatalf("unexpected split: in=%v outside=%v all=%v", inDir, outsideDir, all)
	}
}

func TestIsLikelyBaseBranchUsesResolvedDefault(t *testing.T) {
	if !isLikelyBaseBranch("develop", "", "develop") {
		t.Fatalf("expected resolved default branch develop to be treated as base branch")
	}
	if isLikelyBaseBranch("task/1234", "", "develop") {
		t.Fatalf("expected task branch not to be treated as base branch")
	}
	if !isLikelyBaseBranch("release/v1", "release/v1", "main") {
		t.Fatalf("expected configured ref to be treated as base branch")
	}
}

func TestFirstLineTruncated(t *testing.T) {
	if got := firstLineTruncated("feat: line one\nline two\nline three", 120); got != "feat: line one" {
		t.Fatalf("unexpected first line: %q", got)
	}
	long := "abcdefghij"
	if got := firstLineTruncated(long, 5); got != "abcde…" {
		t.Fatalf("unexpected truncated value: %q", got)
	}
}
