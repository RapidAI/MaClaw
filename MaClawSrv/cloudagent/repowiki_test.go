package cloudagent

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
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

	controlErr(t, rt, spec.ID, "cloud_repo_wiki_write", `{"path":".repowiki/../escape.md","data_base64":"eA=="}`)
	if _, err := os.Stat(filepath.Join(root, "escape.md")); !os.IsNotExist(err) {
		t.Fatalf("traversal escaped jail: %v", err)
	}
}
