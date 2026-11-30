package cloudagent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBrowseRepoWikiSnapshotIsBoundedAndSkipsWikiOutput(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	if err := os.MkdirAll(filepath.Join(root, ".repowiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".repowiki", "index.md"), []byte("old wiki"), 0o644); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", repoWikiSnapshotReadFileBytes-1) + "中"
	if err := os.WriteFile(filepath.Join(root, "long.md"), []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}

	raw := control(t, rt, spec.ID, "cloud_repo_wiki_snapshot", `{}`)
	var snapshot repoWikiSnapshotResult
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.RootName != "workspace" || len(snapshot.Files) > repoWikiSnapshotMaxFiles {
		t.Fatalf("unexpected snapshot: %s", raw)
	}
	for _, file := range snapshot.Files {
		if strings.HasPrefix(file.Path, ".repowiki/") {
			t.Fatalf("wiki output leaked into its own input: %+v", file)
		}
		if file.Path == "long.md" {
			if !file.Truncated || !utf8.ValidString(file.Content) || !strings.HasSuffix(file.Content, "a") {
				t.Fatalf("UTF-8 truncation was not repaired: %+v", file)
			}
		}
	}
}

func TestRepoWikiSnapshotDirRankOrdersSrcBeforePad(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"0pad", "src", "sub"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	sortRepoWikiSnapshotEntries(entries)
	if len(entries) != 4 || entries[0].Name() != "src" || !entries[0].IsDir() {
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = fmt.Sprintf("%s dir=%v rank=%d", entry.Name(), entry.IsDir(), repoWikiSnapshotDirRank(entry.Name()))
		}
		t.Fatalf("dir order = %s", strings.Join(names, ", "))
	}
}

func TestBrowseRepoWikiSnapshotKeepsHighValueFiles(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pad := filepath.Join(root, "0pad")
	if err := os.MkdirAll(pad, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < repoWikiSnapshotMaxEntriesPerDir+5; i++ {
		if err := os.WriteFile(filepath.Join(pad, fmt.Sprintf("f%04d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < repoWikiSnapshotMaxDirs; i++ {
		if err := os.MkdirAll(filepath.Join(pad, fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	raw := control(t, rt, spec.ID, "cloud_repo_wiki_snapshot", `{}`)
	var snapshot repoWikiSnapshotResult
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) == 0 || len(snapshot.Files) > repoWikiSnapshotMaxFiles || !snapshot.Truncated {
		t.Fatalf("unexpected sample: files=%d truncated=%v", len(snapshot.Files), snapshot.Truncated)
	}
	var sawReadme, sawMain bool
	for _, file := range snapshot.Files {
		switch file.Path {
		case "README.md":
			sawReadme = strings.Contains(file.Content, "Keep")
		case "src/main.go":
			sawMain = true
		}
	}
	if !sawReadme || !sawMain {
		extra := make([]string, 0)
		for _, file := range snapshot.Files {
			if !strings.HasPrefix(file.Path, "0pad/") {
				extra = append(extra, file.Path)
			}
		}
		t.Fatalf("high-value files dropped: readme=%v main=%v others=%s", sawReadme, sawMain, strings.Join(extra, ","))
	}
}

func TestBrowseRepoWikiSnapshotDoesNotFollowLinkedDirectory(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("package secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "src")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		output, linkErr := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput()
		if linkErr != nil {
			t.Skipf("symlinks and junctions unavailable: %s", strings.TrimSpace(string(output)))
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	raw := control(t, rt, spec.ID, "cloud_repo_wiki_snapshot", `{}`)
	var snapshot repoWikiSnapshotResult
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	var sawMain bool
	for _, file := range snapshot.Files {
		if strings.Contains(file.Path, "secret") || strings.HasPrefix(file.Path, "src/") {
			t.Fatalf("followed linked directory: %s", file.Path)
		}
		if file.Path == "app/main.go" {
			sawMain = true
		}
	}
	if !sawMain {
		t.Fatal("real directory was not scanned")
	}
}

func TestBrowseRepoWikiWriteRequiresExistingDirectory(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	body, _ := json.Marshal(map[string]string{
		"path":        ".repowiki/index.md",
		"data_base64": base64.StdEncoding.EncodeToString([]byte("# Wiki\n")),
	})
	controlErr(t, rt, spec.ID, "cloud_repo_wiki_write", string(body))
	if _, err := os.Stat(filepath.Join(root, ".repowiki")); !os.IsNotExist(err) {
		t.Fatalf("write recreated disabled .repowiki: %v", err)
	}

	if err := os.Mkdir(filepath.Join(root, ".repowiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	control(t, rt, spec.ID, "cloud_repo_wiki_write", string(body))
	data, err := os.ReadFile(filepath.Join(root, ".repowiki", "index.md"))
	if err != nil || string(data) != "# Wiki\n" {
		t.Fatalf("write=%q err=%v", data, err)
	}
	replacement, _ := json.Marshal(map[string]string{
		"path":        ".repowiki/index.md",
		"data_base64": base64.StdEncoding.EncodeToString([]byte("# Wiki v2\n")),
	})
	control(t, rt, spec.ID, "cloud_repo_wiki_write", string(replacement))
	data, err = os.ReadFile(filepath.Join(root, ".repowiki", "index.md"))
	if err != nil || string(data) != "# Wiki v2\n" {
		t.Fatalf("replacement=%q err=%v", data, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, ".repowiki"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "index.md" {
		t.Fatalf("atomic write left debris: entries=%v err=%v", entries, err)
	}

	controlErr(t, rt, spec.ID, "cloud_repo_wiki_write", `{"path":".repowiki/../escape.md","data_base64":"eA=="}`)
	if _, err := os.Stat(filepath.Join(root, "escape.md")); !os.IsNotExist(err) {
		t.Fatalf("traversal escaped jail: %v", err)
	}
}

func TestBrowseRepoWikiWriteRejectsRedirectedDirectory(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeCloudRepoWikiDirLink(t, outside, filepath.Join(root, ".repowiki"))
	body, _ := json.Marshal(map[string]string{
		"path":        ".repowiki/secret.md",
		"data_base64": base64.StdEncoding.EncodeToString([]byte("overwritten")),
	})
	controlErr(t, rt, spec.ID, "cloud_repo_wiki_write", string(body))
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: data=%q err=%v", data, err)
	}
}

func TestBrowseRepoWikiWriteRejectsDirectoryReplacedAfterResolve(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "index.md")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous := repoWikiCloudWriteRoot
	t.Cleanup(func() { repoWikiCloudWriteRoot = previous })
	repoWikiCloudWriteRoot = func(root string) (*os.Root, error) {
		opened, err := previous(root)
		if err != nil {
			return nil, err
		}
		original := filepath.Join(root, ".repowiki-original")
		if err := os.Rename(wiki, original); err != nil {
			_ = opened.Close()
			return nil, err
		}
		makeCloudRepoWikiDirLink(t, outside, wiki)
		return opened, nil
	}
	body, _ := json.Marshal(map[string]string{
		"path":        ".repowiki/index.md",
		"data_base64": base64.StdEncoding.EncodeToString([]byte("# Safe wiki\n")),
	})
	control(t, rt, spec.ID, "cloud_repo_wiki_write", string(body))
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed after directory replacement: data=%q err=%v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(root, ".repowiki-original", "index.md"))
	if err != nil || string(data) != "# Safe wiki\n" {
		t.Fatalf("rooted wiki write=%q err=%v", data, err)
	}
}

func makeCloudRepoWikiDirLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	} else if runtime.GOOS != "windows" {
		t.Skipf("symlinks unavailable in this test environment: %v", err)
	}
	output, linkErr := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if linkErr != nil {
		t.Skipf("symlinks and junctions unavailable in this test environment: %s", strings.TrimSpace(string(output)))
	}
}
