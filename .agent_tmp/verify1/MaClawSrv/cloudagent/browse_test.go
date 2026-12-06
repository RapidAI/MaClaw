package cloudagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func control(t *testing.T, rt *Runtime, id, op, body string) json.RawMessage {
	t.Helper()
	raw, err := rt.Control(context.Background(), id, "user-a", op, []byte(body))
	if err != nil {
		t.Fatalf("%s err=%v", op, err)
	}
	return raw
}

func controlErr(t *testing.T, rt *Runtime, id, op, body string) error {
	t.Helper()
	_, err := rt.Control(context.Background(), id, "user-a", op, []byte(body))
	if err == nil {
		t.Fatalf("%s %s unexpectedly succeeded", op, body)
	}
	return err
}

func seedWorkspace(t *testing.T, rt *Runtime, id string) string {
	t.Helper()
	inst, err := rt.instance(id)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(inst.dir, "workspace")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello-world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hidden and secret-looking entries must never leave the jail.
	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "llm.json"), []byte(`{"key":"secret"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBrowseListDir(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)

	raw := control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	var out struct {
		Path    string `json:"path"`
		Entries []struct {
			Name  string `json:"name"`
			Path  string `json:"path"`
			IsDir bool   `json:"is_dir"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Path != "/" {
		t.Fatalf("root path=%q", out.Path)
	}
	names := map[string]bool{}
	dirs := map[string]bool{}
	for _, e := range out.Entries {
		names[e.Name] = true
		dirs[e.Name] = e.IsDir
	}
	for _, want := range []string{"a.txt", "sub"} {
		if !names[want] {
			t.Fatalf("missing %s in %s", want, raw)
		}
	}
	if !dirs["sub"] || dirs["a.txt"] {
		t.Fatalf("is_dir wrong: %s", raw)
	}
	if names[".hidden"] || names["llm.json"] {
		t.Fatalf("hidden/secret leaked: %s", raw)
	}
	// dirs sort before files
	if len(out.Entries) >= 2 && !out.Entries[0].IsDir {
		t.Fatalf("dir not first: %s", raw)
	}

	raw = control(t, rt, spec.ID, "cloud_list_dir", `{"path":"sub"}`)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != 1 || out.Entries[0].Name != "b.go" || out.Entries[0].Path != "sub/b.go" {
		t.Fatalf("subdir listing=%s", raw)
	}
}

func TestBrowseListDirTransferFilterKeepsCopyableDotfiles(t *testing.T) {
	for _, name := range []string{".git", ".GIT", ".maclaw-cloud", "git.json", "LLM.JSON", " ", "git.json "} {
		if !browseTransferHidden(name) {
			t.Fatalf("transfer filter showed %q", name)
		}
	}
	for _, name := range []string{".gitignore", ".github", ".env", ".hidden", "a.txt", ".Maclaw-Cloud"} {
		if browseTransferHidden(name) {
			t.Fatalf("transfer filter hid %q", name)
		}
	}
	if !browseHidden(".gitignore") || !browseHidden(".github") {
		t.Fatal("default filter showed a dotfile")
	}
}

func TestBrowseListDirIncludesTransferDotfiles(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(inst.dir, "workspace")
	for _, dir := range []string{".github", ".git", ".maclaw-cloud"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"a.txt":               "hello",
		".gitignore":          "*.log\n",
		".hidden":             "x",
		".github/ci.yml":      "ci\n",
		".git/config":         "[core]\n",
		"git.json":            `{"repo":"x"}`,
		"llm.json":            `{"key":"secret"}`,
		".maclaw-cloud/state": "cache",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	type listed struct {
		Entries []struct {
			Name  string `json:"name"`
			IsDir bool   `json:"is_dir"`
		} `json:"entries"`
		DotfilesIncluded bool `json:"dotfiles_included"`
	}
	raw := control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	var plain map[string]any
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	if _, ok := plain["dotfiles_included"]; ok {
		t.Fatalf("default listing acknowledged transfer dotfiles: %s", raw)
	}
	var out listed
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, entry := range out.Entries {
		names[entry.Name] = true
	}
	if !names["a.txt"] || names[".gitignore"] || names[".github"] || names[".hidden"] || names[".git"] || names["git.json"] || names["llm.json"] || names[".maclaw-cloud"] {
		t.Fatalf("default listing=%s", raw)
	}

	raw = control(t, rt, spec.ID, "cloud_list_dir", `{"path":"","include_dotfiles":true}`)
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	included, _ := plain["dotfiles_included"].(bool)
	if !included {
		t.Fatalf("transfer listing did not acknowledge dotfiles: %s", raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	names = map[string]bool{}
	dirs := map[string]bool{}
	for _, entry := range out.Entries {
		names[entry.Name] = true
		dirs[entry.Name] = entry.IsDir
	}
	for _, want := range []string{"a.txt", ".gitignore", ".hidden", ".github"} {
		if !names[want] {
			t.Fatalf("transfer listing missing %s: %s", want, raw)
		}
	}
	if !dirs[".github"] {
		t.Fatalf(".github was not a directory: %s", raw)
	}
	for _, hidden := range []string{".git", "git.json", "llm.json", ".maclaw-cloud"} {
		if names[hidden] {
			t.Fatalf("transfer listing showed %s: %s", hidden, raw)
		}
	}

	raw = control(t, rt, spec.ID, "cloud_list_dir", `{"path":".github","include_dotfiles":true}`)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !out.DotfilesIncluded || len(out.Entries) != 1 || out.Entries[0].Name != "ci.yml" {
		t.Fatalf("nested transfer listing=%s", raw)
	}
}

func TestBrowseListDirPagesPastTheCap(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(inst.dir, "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	total := browseListLimit + 1
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("f%04d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	type page struct {
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
		Truncated  bool `json:"truncated"`
		NextOffset int  `json:"next_offset"`
	}
	var first page
	raw := control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Entries) != browseListLimit || !first.Truncated || first.NextOffset != browseListLimit {
		t.Fatalf("first page len=%d truncated=%v next=%d", len(first.Entries), first.Truncated, first.NextOffset)
	}
	if first.Entries[0].Name != "f0000.txt" {
		t.Fatalf("first name %s", first.Entries[0].Name)
	}
	lastOfFirst := fmt.Sprintf("f%04d.txt", browseListLimit-1)
	if first.Entries[len(first.Entries)-1].Name != lastOfFirst {
		t.Fatalf("end of first page %s want %s", first.Entries[len(first.Entries)-1].Name, lastOfFirst)
	}
	past := fmt.Sprintf("f%04d.txt", browseListLimit)
	for _, entry := range first.Entries {
		if entry.Name == ".hidden" || entry.Name == past {
			t.Fatalf("first page leaked %s", entry.Name)
		}
	}

	var second page
	raw = control(t, rt, spec.ID, "cloud_list_dir", fmt.Sprintf(`{"path":"","offset":%d}`, browseListLimit))
	if err := json.Unmarshal(raw, &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Entries) != 1 || second.Entries[0].Name != past || second.Truncated || second.NextOffset != total {
		t.Fatalf("second page=%s", raw)
	}

	if err := os.Remove(filepath.Join(root, past)); err != nil {
		t.Fatal(err)
	}
	var exact page
	raw = control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	if err := json.Unmarshal(raw, &exact); err != nil {
		t.Fatal(err)
	}
	if len(exact.Entries) != browseListLimit || exact.Truncated {
		t.Fatalf("cap plus a hidden name was truncated: len=%d truncated=%v", len(exact.Entries), exact.Truncated)
	}
	for _, entry := range exact.Entries {
		if entry.Name == ".hidden" {
			t.Fatal("hidden name consumed a page slot")
		}
	}
}

func TestBrowseListDirReportsSymlinkAsNonRegular(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeCloudRepoWikiDirLink(t, outside, filepath.Join(root, "index.md"))
	raw := control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	var out struct {
		Entries []struct {
			Name      string `json:"name"`
			IsRegular bool   `json:"is_regular"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range out.Entries {
		if entry.Name == "index.md" {
			found = true
			if entry.IsRegular {
				t.Fatalf("symlink reported as regular: %s", raw)
			}
		}
	}
	if !found {
		t.Fatalf("symlink missing from listing: %s", raw)
	}
}

func TestBrowseReadFile(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)

	raw := control(t, rt, spec.ID, "cloud_read_file", `{"path":"a.txt"}`)
	var out struct {
		Name      string `json:"name"`
		Size      int64  `json:"size"`
		Truncated bool   `json:"truncated"`
		Data      string `json:"data_base64"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello-world" || out.Size != 11 || out.Truncated || out.Name != "a.txt" {
		t.Fatalf("read=%s", raw)
	}

	raw = control(t, rt, spec.ID, "cloud_read_file", `{"path":"a.txt","max_bytes":4}`)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	data, _ = base64.StdEncoding.DecodeString(out.Data)
	if string(data) != "hell" || !out.Truncated {
		t.Fatalf("capped read=%s", raw)
	}
}

func TestBrowseReadFileRejectsFileReplacedAfterLstat(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "a.txt")
	if err := os.WriteFile(secretPath, []byte("outside-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous := browseReadAfterLstat
	t.Cleanup(func() { browseReadAfterLstat = previous })
	replaced := false
	browseReadAfterLstat = func() {
		if replaced {
			return
		}
		replaced = true
		if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "a-original.txt")); err != nil {
			t.Fatal(err)
		}
		makeCloudRepoWikiDirLink(t, outside, filepath.Join(root, "a.txt"))
	}
	controlErr(t, rt, spec.ID, "cloud_read_file", `{"path":"a.txt"}`)
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "outside-secret" {
		t.Fatalf("outside file changed: data=%q err=%v", data, err)
	}
}

func TestBrowseReadFileReturnsStashedOriginal(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	inst.rememberPreviewBaseline("a.txt", "old-text")
	inst.rememberPreviewBaseline("a.txt", "newer-text")

	raw := control(t, rt, spec.ID, "cloud_read_file", `{"path":"a.txt"}`)
	var out struct {
		Original  string `json:"original"`
		Data      string `json:"data_base64"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello-world" || out.Truncated || out.Original != "old-text" {
		t.Fatalf("read with original=%s", raw)
	}

	raw = control(t, rt, spec.ID, "cloud_read_file", `{"path":"a.txt","max_bytes":4}`)
	out = struct {
		Original  string `json:"original"`
		Data      string `json:"data_base64"`
		Truncated bool   `json:"truncated"`
	}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Original != "" || !out.Truncated {
		t.Fatalf("truncated read must omit the baseline: %s", raw)
	}
}

func TestBrowseStat(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)

	raw := control(t, rt, spec.ID, "cloud_stat", `{"path":"sub/b.go"}`)
	var out struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		IsDir     bool   `json:"is_dir"`
		Size      int64  `json:"size"`
		SizeKnown bool   `json:"size_known"`
		Mode      string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "b.go" || out.Path != "sub/b.go" || out.IsDir || !out.SizeKnown || out.Size != 12 || out.Mode == "" {
		t.Fatalf("stat=%s", raw)
	}
	raw = control(t, rt, spec.ID, "cloud_stat", `{"path":""}`)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !out.IsDir || out.Path != "/" {
		t.Fatalf("root stat=%s", raw)
	}
}

func TestBrowseDelete(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)

	control(t, rt, spec.ID, "cloud_delete_file", `{"path":"a.txt"}`)
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("a.txt still there: %v", err)
	}
	control(t, rt, spec.ID, "cloud_delete_file", `{"path":"sub"}`)
	if _, err := os.Stat(filepath.Join(root, "sub")); !os.IsNotExist(err) {
		t.Fatalf("sub still there: %v", err)
	}
	controlErr(t, rt, spec.ID, "cloud_delete_file", `{"path":""}`)
	controlErr(t, rt, spec.ID, "cloud_delete_file", `{"path":"/"}`)
}

func TestBrowsePackDir(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)

	raw := control(t, rt, spec.ID, "cloud_pack_dir", `{"path":"sub"}`)
	var out struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		Data string `json:"data_base64"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "sub.tar.gz" {
		t.Fatalf("name=%s", out.Name)
	}
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	gzr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("pack is not gzip: %v", err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
	if len(names) != 1 || names[0] != "b.go" {
		t.Fatalf("tar=%v", names)
	}
}

func TestBrowsePackDirChunked(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	raw := control(t, rt, spec.ID, "cloud_pack_dir", `{"path":"/","chunked":true}`)
	var pack struct {
		ArchiveID string `json:"archive_id"`
		Name      string `json:"name"`
		Format    string `json:"format"`
		Size      int64  `json:"size"`
		Data      string `json:"data_base64"`
	}
	if err := json.Unmarshal(raw, &pack); err != nil {
		t.Fatal(err)
	}
	if pack.ArchiveID == "" || pack.Name != "workspace.tar.gz" || pack.Format != "tar.gz" || pack.Size <= 0 || pack.Data != "" {
		t.Fatalf("chunked pack=%s", raw)
	}
	info, err := os.Stat(filepath.Join(inst.dir, browseArchiveDir, pack.ArchiveID))
	if err != nil || info.Size() != pack.Size {
		t.Fatalf("archive stat info=%v err=%v", info, err)
	}

	var archive []byte
	for offset := int64(0); offset < pack.Size; {
		body, _ := json.Marshal(map[string]any{"archive_id": pack.ArchiveID, "offset": offset, "max_bytes": 7})
		raw = control(t, rt, spec.ID, "cloud_read_archive", string(body))
		var chunk struct {
			ArchiveID string `json:"archive_id"`
			Offset    int64  `json:"offset"`
			Size      int64  `json:"size"`
			Data      string `json:"data_base64"`
		}
		if err := json.Unmarshal(raw, &chunk); err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil || len(data) == 0 || len(data) > 7 {
			t.Fatalf("chunk data len=%d err=%v", len(data), err)
		}
		if chunk.ArchiveID != pack.ArchiveID || chunk.Offset != offset || chunk.Size != pack.Size {
			t.Fatalf("chunk metadata=%s", raw)
		}
		archive = append(archive, data...)
		offset += int64(len(data))
	}
	if int64(len(archive)) != pack.Size {
		t.Fatalf("archive size=%d want=%d", len(archive), pack.Size)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	names := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[hdr.Name] = true
	}
	for _, want := range []string{"a.txt", "sub/", "sub/b.go"} {
		if !names[want] {
			t.Fatalf("archive missing %s: %v", want, names)
		}
	}
	for _, hidden := range []string{".hidden", "llm.json"} {
		if names[hidden] {
			t.Fatalf("archive leaked %s", hidden)
		}
	}

	control(t, rt, spec.ID, "cloud_delete_archive", `{"archive_id":"`+pack.ArchiveID+`"}`)
	controlErr(t, rt, spec.ID, "cloud_read_archive", `{"archive_id":"`+pack.ArchiveID+`","offset":0}`)
	controlErr(t, rt, spec.ID, "cloud_read_archive", `{"archive_id":"`+pack.ArchiveID+`","offset":-1}`)
}

func TestBrowsePackDirChunkedExceedsLegacyLimit(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)
	payload := make([]byte, (5<<20)+128)
	if _, err := rand.New(rand.NewSource(1)).Read(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "large.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	raw := control(t, rt, spec.ID, "cloud_pack_dir", `{"path":"/","chunked":true}`)
	var pack struct {
		ArchiveID string `json:"archive_id"`
		Size      int64  `json:"size"`
	}
	if err := json.Unmarshal(raw, &pack); err != nil {
		t.Fatal(err)
	}
	if pack.Size <= browsePackMaxBytes {
		t.Fatalf("archive size=%d, want > %d", pack.Size, browsePackMaxBytes)
	}
	body, _ := json.Marshal(map[string]any{"archive_id": pack.ArchiveID, "offset": 0, "max_bytes": browseReadMaxBytes})
	raw = control(t, rt, spec.ID, "cloud_read_archive", string(body))
	var chunk struct {
		Data string `json:"data_base64"`
	}
	if err := json.Unmarshal(raw, &chunk); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(chunk.Data)
	if err != nil || len(data) != browseReadMaxBytes {
		t.Fatalf("first chunk len=%d err=%v", len(data), err)
	}
	control(t, rt, spec.ID, "cloud_delete_archive", `{"archive_id":"`+pack.ArchiveID+`"}`)
}

func TestBrowseArchiveRetentionDoesNotDeleteExisting(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	pack := func() string {
		t.Helper()
		raw := control(t, rt, spec.ID, "cloud_pack_dir", `{"path":"/","chunked":true}`)
		var out struct {
			ArchiveID string `json:"archive_id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.ArchiveID == "" {
			t.Fatalf("pack=%s err=%v", raw, err)
		}
		return out.ArchiveID
	}
	ids := make([]string, 0, browseArchiveMaxRetained)
	for i := 0; i < browseArchiveMaxRetained; i++ {
		ids = append(ids, pack())
	}
	controlErr(t, rt, spec.ID, "cloud_pack_dir", `{"path":"/","chunked":true}`)
	control(t, rt, spec.ID, "cloud_read_archive", `{"archive_id":"`+ids[0]+`","offset":0}`)
	control(t, rt, spec.ID, "cloud_delete_archive", `{"archive_id":"`+ids[0]+`"}`)
	pack()

	old := time.Now().Add(-2 * browseArchiveMaxAge * time.Second)
	path := filepath.Join(inst.dir, browseArchiveDir, ids[1])
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	control(t, rt, spec.ID, "cloud_read_archive", `{"archive_id":"`+ids[1]+`","offset":0}`)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().After(old) {
		t.Fatalf("archive read did not refresh retention: %v", info.ModTime())
	}
}

func TestPruneBrowseArchivesRemovesExpiredOnly(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(inst.dir, browseArchiveDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	expired := filepath.Join(dir, browseArchivePrefix+"expired"+browseArchiveSuffix)
	fresh := filepath.Join(dir, browseArchivePrefix+"fresh"+browseArchiveSuffix)
	other := filepath.Join(dir, "keep.txt")
	for _, path := range []string{expired, fresh, other} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	old := now.Add(-time.Duration(browseArchiveMaxAge+10) * time.Second)
	if err := os.Chtimes(expired, old, old); err != nil {
		t.Fatal(err)
	}

	rt.pruneBrowseArchives(now)
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired archive still exists: %v", err)
	}
	for _, path := range []string{fresh, other} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("live file %s was removed: %v", filepath.Base(path), err)
		}
	}
}

func TestBrowseArchiveRejectsInvalidIDsAndRanges(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	raw := control(t, rt, spec.ID, "cloud_pack_dir", `{"path":"/","chunked":true}`)
	var pack struct {
		ArchiveID string `json:"archive_id"`
		Size      int64  `json:"size"`
	}
	if err := json.Unmarshal(raw, &pack); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../archive-x.tar.gz", `..\archive-x.tar.gz`, "archive-x.tar.gz/../../x", "archive-C:foo.tar.gz", "archive-" + strings.Repeat("a", 200) + ".tar.gz", "not-an-archive"} {
		body, _ := json.Marshal(map[string]any{"archive_id": id, "offset": 0})
		controlErr(t, rt, spec.ID, "cloud_read_archive", string(body))
		controlErr(t, rt, spec.ID, "cloud_delete_archive", string(body))
	}
	body, _ := json.Marshal(map[string]any{"archive_id": pack.ArchiveID, "offset": pack.Size + 1})
	controlErr(t, rt, spec.ID, "cloud_read_archive", string(body))
	control(t, rt, spec.ID, "cloud_delete_archive", `{"archive_id":"`+pack.ArchiveID+`"}`)
}

func TestBrowseJailEscapeRefused(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)

	for _, op := range []string{"cloud_list_dir", "cloud_read_file", "cloud_stat", "cloud_delete_file", "cloud_pack_dir", "cloud_write_file", "cloud_mkdir"} {
		controlErr(t, rt, spec.ID, op, `{"path":"../"}`)
		controlErr(t, rt, spec.ID, op, `{"path":"a/../../b"}`)
		controlErr(t, rt, spec.ID, op, `{"path":"llm.json"}`)
		controlErr(t, rt, spec.ID, op, `{"path":".git"}`)
		controlErr(t, rt, spec.ID, op, `{"path":"x/.git/hooks/pre-push"}`)
	}
	controlErr(t, rt, spec.ID, "cloud_read_file", `{"path":"sub"}`)
	controlErr(t, rt, spec.ID, "cloud_list_dir", `{"path":"a.txt"}`)
}

func TestBrowseWriteFile(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)

	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	write := func(path, body string, offset int64) json.RawMessage {
		payload, _ := json.Marshal(map[string]any{"path": path, "data_base64": body, "offset": offset})
		return control(t, rt, spec.ID, "cloud_write_file", string(payload))
	}
	// Chunked append: first chunk creates, the second must match the offset.
	write("new/deep/f.txt", b64("hello"), 0)
	write("new/deep/f.txt", b64("-world"), 5)
	raw, err := os.ReadFile(filepath.Join(root, "new", "deep", "f.txt"))
	if err != nil || string(raw) != "hello-world" {
		t.Fatalf("written=%q err=%v", raw, err)
	}
	// offset==0 truncates an existing file.
	write("new/deep/f.txt", b64("x"), 0)
	raw, _ = os.ReadFile(filepath.Join(root, "new", "deep", "f.txt"))
	if string(raw) != "x" {
		t.Fatalf("truncated=%q", raw)
	}
	// A mismatched offset and a missing target both refuse rather than corrupt.
	controlErr(t, rt, spec.ID, "cloud_write_file", `{"path":"new/deep/f.txt","data_base64":"`+b64("y")+`","offset":7}`)
	controlErr(t, rt, spec.ID, "cloud_write_file", `{"path":"gone.txt","data_base64":"`+b64("y")+`","offset":3}`)
	controlErr(t, rt, spec.ID, "cloud_write_file", `{"path":"sub","data_base64":"`+b64("y")+`","offset":0}`)
	controlErr(t, rt, spec.ID, "cloud_write_file", `{"path":"","data_base64":"`+b64("y")+`","offset":0}`)
	controlErr(t, rt, spec.ID, "cloud_write_file", `{"path":"f.txt","data_base64":"%%%","offset":0}`)
}

func TestBrowseMkdir(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	root := seedWorkspace(t, rt, spec.ID)

	created := control(t, rt, spec.ID, "cloud_mkdir", `{"path":"deep/nested/dir"}`)
	info, err := os.Stat(filepath.Join(root, "deep", "nested", "dir"))
	if err != nil || !info.IsDir() {
		t.Fatalf("mkdir err=%v", err)
	}
	var createdPayload struct {
		Created  bool   `json:"created"`
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal(created, &createdPayload); err != nil || !createdPayload.Created {
		t.Fatalf("new directory created=%s err=%v", created, err)
	}
	if runtime.GOOS != "windows" && createdPayload.Identity == "" {
		t.Fatalf("new directory has no identity: %s", created)
	}
	// Existing dir is a no-op; a file at that path refuses.
	existed := control(t, rt, spec.ID, "cloud_mkdir", `{"path":"sub"}`)
	createdPayload.Created = true
	if err := json.Unmarshal(existed, &createdPayload); err != nil || createdPayload.Created {
		t.Fatalf("existing directory created=%s err=%v", existed, err)
	}
	controlErr(t, rt, spec.ID, "cloud_mkdir", `{"path":"a.txt"}`)
	controlErr(t, rt, spec.ID, "cloud_mkdir", `{"path":""}`)
	if runtime.GOOS != "windows" {
		path := filepath.Join(root, "deep", "nested", "dir")
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]any{"path": "deep/nested/dir", "expected_identity": createdPayload.Identity})
		controlErr(t, rt, spec.ID, "cloud_repo_wiki_remove", string(body))
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("replacement directory was removed: %v", err)
		}
	}
}

func TestBrowseMkdirConcurrentCreationHasOneOwner(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	seedWorkspace(t, rt, spec.ID)
	const callers = 8
	results := make(chan bool, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := rt.Control(context.Background(), spec.ID, "user-a", "cloud_mkdir", []byte(`{"path":"shared/dir"}`))
			if err != nil {
				t.Errorf("mkdir: %v", err)
				results <- false
				return
			}
			var payload struct {
				Created bool `json:"created"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Errorf("decode: %v", err)
			}
			results <- payload.Created
		}()
	}
	wg.Wait()
	close(results)
	owners := 0
	for created := range results {
		if created {
			owners++
		}
	}
	if owners != 1 {
		t.Fatalf("created owners=%d want 1", owners)
	}
}

func TestBrowseCodingWithoutCheckoutUsesWorkspace(t *testing.T) {
	rt := openRuntime(t)
	spec := Spec{
		ID:          newID("cag_"),
		TenantID:    "tenant-a",
		OwnerUserID: "user-a",
		Name:        "coding",
		Kind:        KindCoding,
		HubOrigin:   "https://hub.example",
		HubLoopback: "http://127.0.0.1:9",
	}
	if err := rt.Put(spec); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	// No checkout: the bare workspace is the jail root.
	if err := os.WriteFile(filepath.Join(inst.dir, "workspace", "main.cpp"), []byte("int main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	if !strings.Contains(string(raw), "main.cpp") {
		t.Fatalf("repo-less listing=%s", raw)
	}
	// A directory holding .git is just data until the binding in git.json
	// names it: without one the bare workspace stays the root.
	repo := filepath.Join(inst.dir, "workspace", "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeGit(inst.dir, gitSecret{Token: "bind-token-01234567", Clone: "https://github.com/acme/repo.git", Repo: "acme/repo"}); err != nil {
		t.Fatal(err)
	}
	raw = control(t, rt, spec.ID, "cloud_list_dir", `{"path":""}`)
	if !strings.Contains(string(raw), "main.go") || strings.Contains(string(raw), "main.cpp") {
		t.Fatalf("listing=%s", raw)
	}
}
