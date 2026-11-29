package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanRepoWikiPagePath(t *testing.T) {
	for _, input := range []string{
		".repowiki/index.md",
		".repowiki/architecture.md",
	} {
		got, err := cleanRepoWikiPagePath(input)
		if err != nil || got != input {
			t.Fatalf("cleanRepoWikiPagePath(%q)=%q, %v", input, got, err)
		}
	}
	for _, input := range []string{
		"index.md",
		".repowiki/../escape.md",
		".repowiki/sub/index.md",
		".repowiki/.state.json",
		".repowiki/page.txt",
	} {
		if _, err := cleanRepoWikiPagePath(input); err == nil {
			t.Fatalf("cleanRepoWikiPagePath(%q) unexpectedly succeeded", input)
		}
	}
}

func TestRepoWikiFallbackPagesAreNavigableAndEvidenceBased(t *testing.T) {
	snapshot := repoWikiSnapshot{
		RootName: "sample",
		Files: []repoWikiSnapshotFile{
			{Path: "README.md", Content: "# Sample\n\nA sample service."},
			{Path: "go.mod", Content: "module example.com/sample\n"},
			{Path: "server/main.go", Content: "package main\nfunc main() {}\n"},
			{Path: "server/api.go", Content: "package server\n// GET /health\n"},
		},
	}
	pages := fallbackRepoWikiPages(snapshot)
	if len(pages) != len(repoWikiRequiredPages) {
		t.Fatalf("pages=%d", len(pages))
	}
	byPath := map[string]string{}
	for _, page := range pages {
		byPath[page.Path] = page.Content
	}
	for _, required := range repoWikiRequiredPages {
		if strings.TrimSpace(byPath[repoWikiDir+"/"+required]) == "" {
			t.Fatalf("missing required page %s", required)
		}
	}
	for _, link := range []string{"(architecture.md)", "(modules.md)", "(files.md)", "(api.md)"} {
		if !strings.Contains(byPath[repoWikiDir+"/index.md"], link) {
			t.Fatalf("index missing link %q", link)
		}
	}
	if !strings.Contains(byPath[repoWikiDir+"/api.md"], "GET /health") {
		t.Fatal("fallback did not extract the visible API route")
	}
	if !strings.Contains(byPath[repoWikiDir+"/architecture.md"], "Go") {
		t.Fatal("fallback did not identify the Go stack")
	}
	if !strings.Contains(byPath[repoWikiDir+"/files.md"], "## server") || !strings.Contains(byPath[repoWikiDir+"/files.md"], "`server/main.go`") {
		t.Fatal("fallback file list is not grouped by module")
	}
}

func TestRepoWikiAnchorMatchesFrontendConvention(t *testing.T) {
	for input, want := range map[string]string{
		"项目介绍":          "项目介绍",
		"API / Routes":  "api-routes",
		"Hello, World!": "hello-world",
	} {
		if got := repoWikiAnchor(input); got != want {
			t.Fatalf("repoWikiAnchor(%q)=%q, want %q", input, got, want)
		}
	}
}

func TestScanLocalRepoWikiSnapshotTruncatesUTF8Safely(t *testing.T) {
	root := t.TempDir()
	content := strings.Repeat("a", repoWikiReadFileBytes-1) + "中"
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 1 {
		t.Fatalf("files=%+v", snapshot.Files)
	}
	file := snapshot.Files[0]
	if !file.Truncated || !utf8.ValidString(file.Content) || !strings.HasSuffix(file.Content, "a") {
		t.Fatalf("unsafe truncation: %+v", file)
	}
}

func TestRepoWikiLocalWriteDoesNotRecreateDeletedDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, repoWikiDir, "index.md")
	if err := writeRepoWikiLocalFile(target, []byte("# Wiki\n")); err == nil {
		t.Fatal("write unexpectedly recreated .repowiki")
	}
	if _, err := os.Stat(filepath.Join(root, repoWikiDir)); !os.IsNotExist(err) {
		t.Fatalf(".repowiki was recreated: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, repoWikiDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRepoWikiLocalFile(target, []byte("# Wiki\n")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "# Wiki\n" {
		t.Fatalf("read=%q err=%v", data, err)
	}
}

func TestRepoWikiLocalStateAndDirectoryChecks(t *testing.T) {
	root := t.TempDir()
	ws := &repoWikiWorkspace{kind: "local", root: root}
	if err := os.WriteFile(filepath.Join(root, repoWikiDir), []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if exists, err := ws.dirExists(); err != nil || exists {
		t.Fatalf("file must not enable Repo Wiki: exists=%v err=%v", exists, err)
	}
	if err := os.Remove(filepath.Join(root, repoWikiDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, repoWikiDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ws.writeFile(repoWikiStateFile, []byte(`{"version":1,"fingerprint":"abc","updated_at":"now"}`)); err != nil {
		t.Fatal(err)
	}
	state, err := ws.readState()
	if err != nil || state.Fingerprint != "abc" {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

func TestRepoWikiRemoteScriptsRejectSymlinkedDirectory(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(script string, args ...string) ([]byte, error) {
		commandArgs := append([]string{"-c", script, root}, args...)
		output, runErr := exec.Command(python, commandArgs...).CombinedOutput()
		if runErr != nil {
			return output, fmt.Errorf("%w: %s", runErr, strings.TrimSpace(string(output)))
		}
		return output, nil
	}

	wikiDir := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := run(repoWikiRemoteWriteScript, "index.md", "# Wiki\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wikiDir); err != nil {
		t.Fatal(err)
	}
	if _, err := run(repoWikiRemoteWriteScript, "index.md", "recreated"); err == nil {
		t.Fatal("remote write recreated a deleted .repowiki")
	}
	if _, err := os.Stat(wikiDir); !os.IsNotExist(err) {
		t.Fatalf(".repowiki was recreated: %v", err)
	}
	if err := os.Symlink(outside, wikiDir); err != nil {
		output, linkErr := exec.Command("cmd", "/c", "mklink", "/J", wikiDir, outside).CombinedOutput()
		if linkErr != nil {
			t.Skipf("symlinks unavailable in this test environment: %v: %s", err, strings.TrimSpace(string(output)))
		}
	}

	output, err := run(repoWikiRemoteExistsScript)
	if err != nil {
		t.Fatal(err)
	}
	var exists struct {
		Exists bool `json:"exists"`
	}
	if err := json.Unmarshal(output, &exists); err != nil || exists.Exists {
		t.Fatalf("symlinked .repowiki must stay disabled: output=%s err=%v", output, err)
	}
	for name, script := range map[string]string{
		"read":   repoWikiRemoteReadScript,
		"write":  repoWikiRemoteWriteScript,
		"mkdir":  repoWikiRemoteMkdirScript,
		"remove": repoWikiRemoteRemoveScript,
	} {
		t.Run(name, func(t *testing.T) {
			args := []string(nil)
			switch name {
			case "read":
				args = []string{"secret.md", "1024"}
			case "write":
				args = []string{"secret.md", "overwritten"}
			}
			if _, err := run(script, args...); err == nil {
				t.Fatalf("%s followed a symlinked .repowiki", name)
			}
		})
	}
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: data=%q err=%v", data, err)
	}
}
