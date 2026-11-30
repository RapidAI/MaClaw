package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCloudAgentTaskTransferCreateKeepsShortTitle(t *testing.T) {
	app := newProjectSearchTestApp(t)
	dir := t.TempDir()
	if got := app.CreateTask("继续", dir); got.ProjectPath != "" {
		t.Fatalf("automatic create kept a generic title: %#v", got)
	}
	created, err := app.CreateTaskForTransfer("继续", dir, "")
	if err != nil {
		t.Fatalf("transfer create: %v", err)
	}
	if created.ProjectPath == "" || created.Name != "继续" {
		t.Fatalf("created = %#v", created)
	}
	if created.WorkingDir == "" {
		t.Fatal("working directory was not stored")
	}
	coding, err := app.CreateTaskForTransfer("Build dashboard", dir, "coding_dev")
	if err != nil {
		t.Fatalf("coding create: %v", err)
	}
	foundMode := false
	for _, tag := range coding.Tags {
		if tag == "coding_dev" {
			foundMode = true
		}
	}
	if !foundMode {
		t.Fatalf("coding tags = %#v", coding.Tags)
	}
	if _, err := app.CreateTaskForTransfer("  ", dir, ""); err == nil {
		t.Fatal("blank title was accepted")
	}
}

func TestCloudAgentTaskTransferRejectsEmptyArgs(t *testing.T) {
	app := &App{}
	if _, err := app.CopyTaskFilesToCloudAgent("", "inst"); err == nil {
		t.Fatal("empty source was accepted")
	}
	if _, err := app.CopyTaskFilesToCloudAgent("D:/work/task", ""); err == nil {
		t.Fatal("empty instance was accepted")
	}
	if err := app.ClearTransferredTaskFiles("  "); err == nil {
		t.Fatal("empty clear was accepted")
	}
	if _, err := app.CopyCloudAgentFilesToLocal("", t.TempDir()); err == nil {
		t.Fatal("empty download instance was accepted")
	}
	if _, err := app.CopyCloudAgentFilesToLocal("inst", " "); err == nil {
		t.Fatal("empty download directory was accepted")
	}
}

func TestCloudAgentTaskTransferUploadsWorkspaceRoot(t *testing.T) {
	src := t.TempDir()
	writeTransferTestFile(t, filepath.Join(src, "notes", "a.txt"), "hello")
	writeTransferTestFile(t, filepath.Join(src, ".gitignore"), "ignored\n")
	writeTransferTestFile(t, filepath.Join(src, ".git", "config"), "[core]")
	writeTransferTestFile(t, filepath.Join(src, "llm.json"), `{"key":"secret"}`)
	writeTransferTestFile(t, filepath.Join(src, "notes", "git.json"), `{"repo":"x"}`)
	writeTransferTestFile(t, filepath.Join(src, "bag", "git.json", "nested.txt"), "no")

	link := filepath.Join(src, "link.txt")
	linkIsReal := false
	if err := os.Symlink(filepath.Join(src, "notes", "a.txt"), link); err == nil {
		info, statErr := os.Lstat(link)
		linkIsReal = statErr == nil && info.Mode()&os.ModeSymlink != 0
		if !linkIsReal {
			_ = os.Remove(link)
		}
	}

	var wrote []string
	cloudAgentOpOverride = func(_ *App, instanceID, op string, body map[string]any) (string, error) {
		if instanceID != "inst" {
			t.Errorf("instance = %q", instanceID)
		}
		path, _ := body["path"].(string)
		wrote = append(wrote, op+" "+path)
		return `{}`, nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })

	result, err := (&App{}).copyLocalDirToCloudAgent("inst", src)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if result.Files != 2 {
		t.Fatalf("files = %d, want notes/a.txt and .gitignore", result.Files)
	}
	joined := strings.Join(wrote, "\n")
	for _, want := range []string{"cloud_mkdir notes", "cloud_write_file notes/a.txt", "cloud_write_file .gitignore"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ops missing %q:\n%s", want, joined)
		}
	}
	for _, line := range wrote {
		path := line
		if i := strings.IndexByte(line, ' '); i >= 0 {
			path = line[i+1:]
		}
		for _, seg := range strings.Split(path, "/") {
			if strings.EqualFold(seg, ".git") || strings.EqualFold(seg, "git.json") || strings.EqualFold(seg, "llm.json") {
				t.Fatalf("secret path was uploaded: %s", line)
			}
		}
		if linkIsReal && strings.HasSuffix(path, "link.txt") {
			t.Fatalf("symlink was uploaded: %s", line)
		}
	}
}

func TestCloudAgentTaskTransferEmptyDirCopiesNothing(t *testing.T) {
	src := t.TempDir()
	called := false
	cloudAgentOpOverride = func(_ *App, _, _ string, _ map[string]any) (string, error) {
		called = true
		return `{}`, nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	result, err := (&App{}).copyLocalDirToCloudAgent("inst", src)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if result.Files != 0 || called {
		t.Fatalf("files=%d called=%v, want an empty success", result.Files, called)
	}
}

// A directory that exists and holds no regular files is a zero-file success.
// A directory the resolver cannot open is not: a move would hide the local
// task and leave an empty cloud Agent.
func TestCloudAgentTaskTransferMissingSourceIsNotAnEmptyCopy(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created, err := app.CreateTaskForTransfer("空目录", "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	workspace := filepath.Join(created.ProjectPath, "workspace")
	readme := filepath.Join(workspace, "README.md")
	if err := os.Remove(readme); err != nil {
		t.Fatalf("remove readme: %v", err)
	}

	called := false
	cloudAgentOpOverride = func(_ *App, _, _ string, _ map[string]any) (string, error) {
		called = true
		return `{}`, nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })

	result, err := app.CopyTaskFilesToCloudAgent(created.ProjectPath, "inst")
	if err != nil {
		t.Fatalf("empty workspace: %v", err)
	}
	if result.Files != 0 || called {
		t.Fatalf("empty workspace files=%d called=%v", result.Files, called)
	}
	if normalizeProjectSessionPath(result.SourceDir) != normalizeProjectSessionPath(workspace) {
		t.Fatalf("source = %q, want %q", result.SourceDir, workspace)
	}
	if err := app.ClearTransferredTaskFiles(created.ProjectPath); err != nil {
		t.Fatalf("clear empty workspace: %v", err)
	}
	if _, err := os.Stat(workspace); err != nil {
		t.Fatalf("empty workspace was removed: %v", err)
	}

	if err := os.RemoveAll(workspace); err != nil {
		t.Fatalf("remove workspace: %v", err)
	}
	called = false
	if _, err := app.CopyTaskFilesToCloudAgent(created.ProjectPath, "inst"); err == nil || !strings.Contains(err.Error(), "工作目录不存在") {
		t.Fatalf("missing workspace err = %v", err)
	}
	if called {
		t.Fatal("missing workspace started an upload")
	}
	if err := app.ClearTransferredTaskFiles(created.ProjectPath); err == nil || !strings.Contains(err.Error(), "工作目录不存在") {
		t.Fatalf("clear missing workspace err = %v", err)
	}
}

func TestCloudAgentTaskTransferAuditRejectsOversizedTree(t *testing.T) {
	src := t.TempDir()
	writeTransferTestFile(t, filepath.Join(src, "a.txt"), "aa")
	writeTransferTestFile(t, filepath.Join(src, "b.txt"), "b")
	if _, _, err := auditCloudAgentUploadSourceLimited(src, 1, 1<<20); !errors.Is(err, errTaskTransferTooLarge) {
		t.Fatalf("file budget err = %v", err)
	}
	if _, _, err := auditCloudAgentUploadSourceLimited(src, 10, 1); !errors.Is(err, errTaskTransferTooLarge) {
		t.Fatalf("byte budget err = %v", err)
	}
	files, _, err := auditCloudAgentUploadSourceLimited(src, 10, 1<<20)
	if err != nil || files != 2 {
		t.Fatalf("within budget files=%d err=%v", files, err)
	}
	secret := t.TempDir()
	writeTransferTestFile(t, filepath.Join(secret, "llm.json"), strings.Repeat("x", 64))
	writeTransferTestFile(t, filepath.Join(secret, "keep.txt"), "ok")
	files, _, err = auditCloudAgentUploadSourceLimited(secret, 1, 10)
	if err != nil || files != 1 {
		t.Fatalf("secret file counted toward the budget: files=%d err=%v", files, err)
	}
}

func TestCloudAgentTaskTransferClearKeepsSkippedPaths(t *testing.T) {
	root := t.TempDir()
	writeTransferTestFile(t, filepath.Join(root, "notes", "a.txt"), "hello")
	writeTransferTestFile(t, filepath.Join(root, ".gitignore"), "ignored\n")
	writeTransferTestFile(t, filepath.Join(root, ".git", "config"), "[core]")
	writeTransferTestFile(t, filepath.Join(root, "llm.json"), `{"key":"secret"}`)
	writeTransferTestFile(t, filepath.Join(root, "notes", "git.json"), `{"repo":"x"}`)
	writeTransferTestFile(t, filepath.Join(root, "bag", "git.json", "nested.txt"), "no")
	writeTransferTestFile(t, filepath.Join(root, "empty", "gone.txt"), "x")
	link := filepath.Join(root, "link.txt")
	linkIsReal := false
	if err := os.Symlink(filepath.Join(root, "notes", "a.txt"), link); err == nil {
		info, statErr := os.Lstat(link)
		linkIsReal = statErr == nil && info.Mode()&os.ModeSymlink != 0
		if !linkIsReal {
			_ = os.Remove(link)
		}
	}
	if err := removeTransferredWorkingDirFiles(root); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("copied file still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "notes")); err != nil {
		t.Fatalf("notes removed with the skipped git.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf(".gitignore still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "empty")); !os.IsNotExist(err) {
		t.Fatalf("empty directory still present: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, ".git", "config"))
	if err != nil || string(got) != "[core]" {
		t.Fatalf(".git config = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "llm.json"))
	if err != nil || !strings.Contains(string(got), "secret") {
		t.Fatalf("llm.json = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "notes", "git.json"))
	if err != nil || !strings.Contains(string(got), "repo") {
		t.Fatalf("notes/git.json = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "bag", "git.json", "nested.txt"))
	if err != nil || string(got) != "no" {
		t.Fatalf("bag/git.json/nested.txt = %q, %v", got, err)
	}
	if linkIsReal {
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink was removed: %v", err)
		}
	}
}

func TestCloudAgentTaskTransferDirIsRoot(t *testing.T) {
	if taskTransferDirIsRoot(t.TempDir()) {
		t.Fatal("temp dir reported as a filesystem root")
	}
	if !taskTransferDirIsRoot(".") || !taskTransferDirIsRoot(" ") {
		t.Fatal("blank path should be treated as a root")
	}
	if runtime.GOOS == "windows" {
		root := filepath.VolumeName(t.TempDir()) + `\`
		if !taskTransferDirIsRoot(root) {
			t.Fatalf("%s should be a filesystem root", root)
		}
	} else if !taskTransferDirIsRoot("/") {
		t.Fatal("/ should be a filesystem root")
	}
}

func TestCloudAgentTaskTransferDownloadWritesPlannedTree(t *testing.T) {
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, body map[string]any) (string, error) {
		path, _ := body["path"].(string)
		switch op {
		case "cloud_list_dir":
			switch path {
			case "":
				return cloudAgentTransferListJSON(
					cloudAgentTransferRow{Name: "a.txt", IsRegular: true, Size: 5},
					cloudAgentTransferRow{Name: "sub", IsDir: true},
				), nil
			case "sub":
				return cloudAgentTransferListJSON(
					cloudAgentTransferRow{Name: "b.txt", IsRegular: true, Size: 3},
				), nil
			default:
				t.Fatalf("list %q", path)
			}
		case "cloud_read_file":
			bodyText := map[string]string{"a.txt": "hello", "sub/b.txt": "bye"}[path]
			if bodyText == "" {
				t.Fatalf("read %q", path)
			}
			raw, _ := json.Marshal(map[string]any{
				"name":        filepath.Base(path),
				"size":        len(bodyText),
				"truncated":   false,
				"data_base64": base64.StdEncoding.EncodeToString([]byte(bodyText)),
			})
			return string(raw), nil
		default:
			t.Fatalf("op %s", op)
		}
		return "", nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })

	result, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if result.Files != 2 {
		t.Fatalf("files = %d, want 2", result.Files)
	}
	got, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("a.txt = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(dest, "sub", "b.txt"))
	if err != nil || string(got) != "bye" {
		t.Fatalf("sub/b.txt = %q, %v", got, err)
	}
}

func TestCloudAgentTaskTransferDownloadStopsBeforeWriteWhenListingIsTruncated(t *testing.T) {
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, body map[string]any) (string, error) {
		if op != "cloud_list_dir" {
			t.Fatalf("read started before the plan finished: %s", op)
		}
		path, _ := body["path"].(string)
		if path == "" {
			return cloudAgentTransferListJSON(
				cloudAgentTransferRow{Name: "a.txt", IsRegular: true, Size: 1},
				cloudAgentTransferRow{Name: "sub", IsDir: true},
			), nil
		}
		raw, _ := json.Marshal(map[string]any{
			"entries": []map[string]any{{
				"name": "b.txt", "is_dir": false, "is_regular": true, "size": 1,
			}},
			"truncated": true,
		})
		return string(raw), nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	if _, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest); err == nil {
		t.Fatal("truncated listing was accepted")
	}
	left, err := os.ReadDir(dest)
	if err != nil || len(left) != 0 {
		t.Fatalf("destination was written: %v %v", left, err)
	}
}

func TestCloudAgentTaskTransferDownloadContinuesATruncatedPage(t *testing.T) {
	dest := t.TempDir()
	reads := 0
	cloudAgentOpOverride = func(_ *App, _, op string, body map[string]any) (string, error) {
		path, _ := body["path"].(string)
		switch op {
		case "cloud_list_dir":
			if path != "" {
				t.Fatalf("list %q", path)
			}
			offset := 0
			if body["offset"] != nil {
				got, ok := body["offset"].(int)
				if !ok || got != 1 {
					t.Fatalf("offset %#v", body["offset"])
				}
				offset = got
			}
			name := "a.txt"
			size := 5
			next := 1
			truncated := true
			if offset == 1 {
				name = "b.txt"
				size = 3
				next = 2
				truncated = false
			}
			raw, _ := json.Marshal(map[string]any{
				"entries": []map[string]any{{
					"name": name, "is_dir": false, "is_regular": true, "size": size,
				}},
				"truncated":   truncated,
				"next_offset": next,
			})
			return string(raw), nil
		case "cloud_read_file":
			reads++
			bodyText := map[string]string{"a.txt": "hello", "b.txt": "bye"}[path]
			if bodyText == "" {
				t.Fatalf("read %q", path)
			}
			raw, _ := json.Marshal(map[string]any{
				"name":        filepath.Base(path),
				"size":        len(bodyText),
				"truncated":   false,
				"data_base64": base64.StdEncoding.EncodeToString([]byte(bodyText)),
			})
			return string(raw), nil
		default:
			t.Fatalf("op %s", op)
		}
		return "", nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })

	result, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if result.Files != 2 || reads != 2 {
		t.Fatalf("files=%d reads=%d", result.Files, reads)
	}
	got, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("a.txt = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(dest, "b.txt"))
	if err != nil || string(got) != "bye" {
		t.Fatalf("b.txt = %q, %v", got, err)
	}
}

func TestCloudAgentTaskTransferDownloadStopsWhenTheNextPageDoesNotAdvance(t *testing.T) {
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, body map[string]any) (string, error) {
		if op != "cloud_list_dir" {
			t.Fatalf("read started before the plan finished: %s", op)
		}
		offset := 0
		if body["offset"] != nil {
			got, ok := body["offset"].(int)
			if !ok {
				t.Fatalf("offset %#v", body["offset"])
			}
			offset = got
		}
		next := offset + 1
		if offset > 0 {
			next = offset
		}
		raw, _ := json.Marshal(map[string]any{
			"entries": []map[string]any{{
				"name": "a.txt", "is_dir": false, "is_regular": true, "size": 1,
			}},
			"truncated":   true,
			"next_offset": next,
		})
		return string(raw), nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	if _, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest); err == nil {
		t.Fatal("a page that does not advance was accepted")
	}
	left, err := os.ReadDir(dest)
	if err != nil || len(left) != 0 {
		t.Fatalf("destination was written: %v %v", left, err)
	}
}

func TestCloudAgentTaskTransferDownloadRejectsEscapingName(t *testing.T) {
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		if op != "cloud_list_dir" {
			t.Fatalf("read started for an illegal name: %s", op)
		}
		return cloudAgentTransferListJSON(
			cloudAgentTransferRow{Name: "../maclaw-transfer-escape", IsRegular: true, Size: 1},
		), nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	if _, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest); err == nil {
		t.Fatal("escaping name was accepted")
	}
	escaped := filepath.Join(filepath.Dir(dest), "maclaw-transfer-escape")
	if _, err := os.Lstat(escaped); !os.IsNotExist(err) {
		t.Fatalf("escaped path exists: %v", err)
	}
	left, err := os.ReadDir(dest)
	if err != nil || len(left) != 0 {
		t.Fatalf("destination was written: %v %v", left, err)
	}
}

func TestCloudAgentTaskTransferDownloadRejectsOversizedFile(t *testing.T) {
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		if op != "cloud_list_dir" {
			t.Fatalf("read started for an oversized file: %s", op)
		}
		return cloudAgentTransferListJSON(
			cloudAgentTransferRow{Name: "big.bin", IsRegular: true, Size: cloudAgentDownloadMaxFileBytes + 1},
		), nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	if _, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest); err == nil {
		t.Fatal("oversized file was accepted")
	}
	left, err := os.ReadDir(dest)
	if err != nil || len(left) != 0 {
		t.Fatalf("destination was written: %v %v", left, err)
	}
}

func TestCloudAgentTaskTransferDownloadNameRules(t *testing.T) {
	dest := t.TempDir()
	clash := []cloudAgentDownloadItem{{rel: "Readme.txt"}, {rel: "readme.txt"}}
	if err := cloudAgentDownloadRejectNames(dest, clash, true, false); err == nil {
		t.Fatal("case clash was accepted")
	}
	if err := cloudAgentDownloadRejectNames(dest, clash, false, false); err != nil {
		t.Fatal(err)
	}
	mergedDirs := []cloudAgentDownloadItem{
		{rel: "Sub", isDir: true},
		{rel: "sub", isDir: true},
		{rel: "Sub/a.txt"},
		{rel: "sub/b.txt"},
	}
	if err := cloudAgentDownloadRejectNames(dest, mergedDirs, true, false); err != nil {
		t.Fatal(err)
	}
	fileClash := []cloudAgentDownloadItem{{rel: "Sub/a.txt"}, {rel: "sub/a.txt"}}
	if err := cloudAgentDownloadRejectNames(dest, fileClash, true, false); err == nil {
		t.Fatal("files inside case-variant directories were both accepted")
	}
	if err := cloudAgentDownloadRejectNames(dest, []cloudAgentDownloadItem{{rel: "notes/a..b.txt"}}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := cloudAgentDownloadRejectNames(dest, []cloudAgentDownloadItem{{rel: "aux.txt"}}, false, true); err == nil || !strings.Contains(err.Error(), "无法保存") {
		t.Fatalf("reserved name: %v", err)
	}
	if err := cloudAgentDownloadRejectNames(dest, []cloudAgentDownloadItem{{rel: "aux.txt"}}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := cloudAgentDownloadRejectNames(dest, []cloudAgentDownloadItem{{rel: "trail."}}, false, true); err == nil {
		t.Fatal("trailing dot was accepted")
	}
	if err := cloudAgentDownloadRejectNames(dest, []cloudAgentDownloadItem{{rel: "Foo", isDir: true}, {rel: "foo"}}, true, false); err == nil {
		t.Fatal("a file and a directory that fold together were accepted")
	}
}

func TestCloudAgentTaskTransferDownloadStopsBeforeWriteWhenNamesClash(t *testing.T) {
	if !cloudAgentDownloadFoldsCase() {
		t.Skip("case-sensitive filesystem keeps both names")
	}
	dest := t.TempDir()
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		if op != "cloud_list_dir" {
			t.Fatalf("read started before the name check: %s", op)
		}
		return cloudAgentTransferListJSON(
			cloudAgentTransferRow{Name: "Readme.txt", IsRegular: true, Size: 1},
			cloudAgentTransferRow{Name: "readme.txt", IsRegular: true, Size: 1},
		), nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	_, err := (&App{}).CopyCloudAgentFilesToLocal("inst", dest)
	if err == nil || !strings.Contains(err.Error(), "同一个路径") {
		t.Fatalf("clash: %v", err)
	}
	left, readErr := os.ReadDir(dest)
	if readErr != nil || len(left) != 0 {
		t.Fatalf("destination was written: %v %v", left, readErr)
	}
}

func TestCloudAgentTaskTransferDownloadKeepsDoubleDotInAName(t *testing.T) {
	root := t.TempDir()
	dest, err := cloudAgentDownloadDest(root, "notes/a..b.txt")
	if err != nil {
		t.Fatalf("dest: %v", err)
	}
	if !pathWithinDir(root, dest) {
		t.Fatalf("dest %s escaped %s", dest, root)
	}
	if filepath.Base(dest) != "a..b.txt" {
		t.Fatalf("base = %s", filepath.Base(dest))
	}
}

type cloudAgentTransferRow struct {
	Name      string
	IsDir     bool
	IsRegular bool
	Size      int64
}

func cloudAgentTransferListJSON(rows ...cloudAgentTransferRow) string {
	entries := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, map[string]any{
			"name":       row.Name,
			"is_dir":     row.IsDir,
			"is_regular": row.IsRegular,
			"size":       row.Size,
		})
	}
	raw, _ := json.Marshal(map[string]any{"entries": entries, "truncated": false})
	return string(raw)
}
