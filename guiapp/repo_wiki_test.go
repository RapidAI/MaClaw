package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

func TestRepoWikiLocalSymlinkedDirectoryStaysDisabled(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeRepoWikiDirLink(t, outside, filepath.Join(root, repoWikiDir))
	ws := &repoWikiWorkspace{kind: "local", root: root}
	if exists, err := ws.dirExists(); err != nil || exists {
		t.Fatalf("symlinked .repowiki must stay disabled: exists=%v err=%v", exists, err)
	}
	if err := ws.writeFile(repoWikiDir+"/index.md", []byte("# Wiki\n")); err == nil {
		t.Fatal("local write followed a symlinked .repowiki")
	}
	if err := ws.mkdirDir(); err == nil {
		t.Fatal("local mkdir accepted a symlinked .repowiki")
	}
	if err := ws.removeDir(); err == nil {
		t.Fatal("local remove accepted a symlinked .repowiki")
	}
	if _, err := ws.listPages(); err == nil {
		t.Fatal("local listing followed a symlinked .repowiki")
	}
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: data=%q err=%v", data, err)
	}
}

func TestRepoWikiUTF8TruncationKeepsValidText(t *testing.T) {
	long := strings.Repeat("a", 128*1024-1) + "中"
	raw, err := json.Marshal(map[string]any{
		"pages": []map[string]string{{"path": "index.md", "content": long}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := parseRepoWikiPages(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 {
		t.Fatalf("model page truncation lost the page: %d pages", len(pages))
	}
	if content := pages[0].Content; !utf8.ValidString(content) || !strings.HasSuffix(content, "a") {
		t.Fatalf("model page truncation split UTF-8: len=%d", len(content))
	}
	readme := repoWikiReadmeExcerpt(repoWikiSnapshot{
		Files: []repoWikiSnapshotFile{{Path: "README.md", Content: strings.Repeat("b", 2999) + "中"}},
	})
	if !utf8.ValidString(readme) || !strings.HasSuffix(readme, "...") {
		t.Fatalf("README excerpt truncation split UTF-8: %q", readme)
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
	if _, err := run(repoWikiRemoteWriteScript, "index.md", repoWikiRemotePayload([]byte("# Wiki\n"))); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wikiDir); err != nil {
		t.Fatal(err)
	}
	if _, err := run(repoWikiRemoteWriteScript, "index.md", repoWikiRemotePayload([]byte("recreated"))); err == nil {
		t.Fatal("remote write recreated a deleted .repowiki")
	}
	if _, err := os.Stat(wikiDir); !os.IsNotExist(err) {
		t.Fatalf(".repowiki was recreated: %v", err)
	}
	makeRepoWikiDirLink(t, outside, wikiDir)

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
				args = []string{"secret.md", repoWikiRemotePayload([]byte("overwritten"))}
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

func repoWikiRemotePayload(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

func TestRepoWikiStateSkipsOnlyACleanMatchingSnapshot(t *testing.T) {
	now := time.Now()
	state := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree"}
	if !repoWikiStateMatches(state, nil, "tree", "", false, "", false, now) {
		t.Fatal("matching tree fingerprint should skip regeneration")
	}
	if repoWikiStateMatches(state, nil, "tree", "", true, "", false, now) {
		t.Fatal("force refresh must regenerate")
	}
	if repoWikiStateMatches(state, nil, "tree", "", false, "write failed", false, now) {
		t.Fatal("a previous error must regenerate instead of sticking")
	}
	if !repoWikiStateMatches(state, nil, "", "full", false, "", false, now) {
		t.Fatal("matching content fingerprint should skip regeneration")
	}
	if repoWikiStateMatches(repoWikiDiskState{Fingerprint: "full"}, nil, "tree", "", false, "", false, now) {
		t.Fatal("an old state without a tree fingerprint must not skip the body read")
	}
	recent := now.Add(-time.Minute).UTC().Format(time.RFC3339)
	stale := now.Add(-repoWikiFallbackRetryAfter - time.Minute).UTC().Format(time.RFC3339)
	fallback := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree", Generator: repoWikiGeneratorFallback, UpdatedAt: recent}
	if !repoWikiStateMatches(fallback, nil, "tree", "", false, "", true, now) {
		t.Fatal("a fresh model failure should wait before calling the model again")
	}
	fallback.UpdatedAt = stale
	if repoWikiStateMatches(fallback, nil, "tree", "", false, "", true, now) {
		t.Fatal("a stale model failure should retry once a model is configured")
	}
	if !repoWikiStateMatches(fallback, nil, "tree", "", false, "", false, now) {
		t.Fatal("without a model the fallback pages are the final result")
	}
	model := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree", Generator: repoWikiGeneratorModel, UpdatedAt: stale}
	if !repoWikiStateMatches(model, nil, "tree", "", false, "", true, now) {
		t.Fatal("model pages should keep skipping while the tree matches")
	}
	structural := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree", Generator: repoWikiGeneratorStructural, UpdatedAt: recent}
	if !repoWikiStateMatches(structural, nil, "tree", "", false, "", true, now) {
		t.Fatal("a fresh structural page should wait before calling a newly configured model")
	}
	structural.UpdatedAt = stale
	if repoWikiStateMatches(structural, nil, "tree", "", false, "", true, now) {
		t.Fatal("stale structural pages should upgrade once a model is configured")
	}
	structural.UpdatedAt = recent
	if !repoWikiStateMatches(structural, nil, "tree", "", false, "", false, now) {
		t.Fatal("without a model the structural pages are the final result")
	}
	legacy := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree", UpdatedAt: stale}
	if !repoWikiStateMatches(legacy, nil, "tree", "", false, "", true, now) {
		t.Fatal("pages written before the generator field must not retry")
	}
}

func TestRepoWikiContentFingerprintTracksCoverage(t *testing.T) {
	base := repoWikiSnapshot{RootName: "sample", Files: []repoWikiSnapshotFile{{Path: "README.md", Size: 1, ModifiedAt: 2, Content: "a"}}}
	covered := base
	partial := base
	partial.Truncated = true
	if repoWikiSnapshotFingerprint(covered) == repoWikiSnapshotFingerprint(partial) {
		t.Fatal("a coverage change must not reuse pages written for a different sample")
	}
	if repoWikiTreeFingerprint(covered) == repoWikiTreeFingerprint(partial) {
		t.Fatal("tree fingerprint must change when coverage changes")
	}
	same := covered
	same.Files = []repoWikiSnapshotFile{{Path: "README.md", Size: 1, ModifiedAt: 2, Content: "a"}}
	if repoWikiSnapshotFingerprint(covered) != repoWikiSnapshotFingerprint(same) {
		t.Fatal("identical samples must keep the same fingerprint")
	}
}

func TestRepoWikiStampSeparatesCompletionsInTheSameSecond(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	first := repoWikiStamp(base)
	second := repoWikiStamp(base.Add(time.Millisecond))
	if first == second {
		t.Fatal("two completions in the same second must not share a snapshot stamp")
	}
	parsed, err := time.Parse(time.RFC3339, second)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Equal(base.Add(time.Millisecond)) {
		t.Fatalf("parsed=%s", parsed)
	}
	state := repoWikiDiskState{Fingerprint: "full", TreeFingerprint: "tree", Generator: repoWikiGeneratorFallback, UpdatedAt: repoWikiStamp(time.Now().Add(-time.Minute))}
	if !repoWikiStateMatches(state, nil, "tree", "", false, "", true, time.Now()) {
		t.Fatal("a fractional-second stamp must still honor the fallback cooldown")
	}
}

func TestRepoWikiRevisionIncreasesOnEachCommit(t *testing.T) {
	app := &App{}
	if got := app.bumpRepoWikiRevision(`C:\wiki`); got != 1 {
		t.Fatalf("first commit=%d", got)
	}
	if got := app.bumpRepoWikiRevision(`c:\wiki`); got != 2 {
		t.Fatalf("normalized path commit=%d", got)
	}
	if got := app.repoWikiRevision(`C:\wiki`); got != 2 {
		t.Fatalf("read=%d", got)
	}
	if got := app.repoWikiRevision(`D:\wiki`); got != 0 {
		t.Fatalf("other path=%d", got)
	}
	status := app.repoWikiStatus("")
	if status.Revision != 0 || status.Error == "" {
		t.Fatalf("empty path status=%+v", status)
	}
}

func TestRepoWikiEnableRollsBackADirectoryItCreated(t *testing.T) {
	root := t.TempDir()
	app := &App{}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	previous := repoWikiWritePlaceholder
	repoWikiWritePlaceholder = func(ws *repoWikiWorkspace, page RepoWikiPage) error {
		return fmt.Errorf("disk full")
	}
	t.Cleanup(func() { repoWikiWritePlaceholder = previous })

	status, startGeneration, err := app.prepareRepoWikiEnable(root, ws)
	if err == nil || !strings.Contains(err.Error(), "disk full") || startGeneration || status.Enabled {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	if _, statErr := os.Stat(filepath.Join(root, repoWikiDir)); !os.IsNotExist(statErr) {
		t.Fatalf("created directory remained: %v", statErr)
	}
	if got := app.repoWikiRevision(root); got != 0 {
		t.Fatalf("revision=%d", got)
	}
}

func TestRepoWikiEnableKeepsAnExistingDirectoryWhenAPlaceholderCannotBeWritten(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(wiki, "modules.md")
	if err := os.WriteFile(kept, []byte("# kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	previous := repoWikiWritePlaceholder
	repoWikiWritePlaceholder = func(ws *repoWikiWorkspace, page RepoWikiPage) error {
		return fmt.Errorf("disk full")
	}
	t.Cleanup(func() { repoWikiWritePlaceholder = previous })

	status, startGeneration, err := app.prepareRepoWikiEnable(root, ws)
	if err != nil || startGeneration {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	if !status.Enabled || status.Error != "disk full" || status.Revision == 0 {
		t.Fatalf("status=%+v", status)
	}
	data, err := os.ReadFile(kept)
	if err != nil || string(data) != "# kept\n" {
		t.Fatalf("existing page=%q err=%v", data, err)
	}
	if _, statErr := os.Stat(wiki); statErr != nil {
		t.Fatal(statErr)
	}
}

func TestRepoWikiEnableWritesMissingPlaceholdersWithoutStartingGeneration(t *testing.T) {
	root := t.TempDir()
	app := &App{}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	status, startGeneration, err := app.prepareRepoWikiEnable(root, ws)
	if err != nil || !startGeneration || !status.Enabled || status.Error != "" || status.Revision != 1 || len(status.Pages) != len(repoWikiRequiredPages) {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	if app.repoWikiRunActive(normalizeProjectSessionPath(root)) {
		t.Fatal("preparing the directory started generation")
	}
	index := filepath.Join(root, repoWikiDir, "index.md")
	if err := os.WriteFile(index, []byte("# custom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	again, startGeneration, err := app.prepareRepoWikiEnable(root, ws)
	if err != nil || !startGeneration || again.Revision != 2 {
		t.Fatalf("again=%+v start=%v err=%v", again, startGeneration, err)
	}
	data, err := os.ReadFile(index)
	if err != nil || string(data) != "# custom\n" {
		t.Fatalf("existing page=%q err=%v", data, err)
	}
}

func TestRepoWikiMissingPageDoesNotCountAsCurrent(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range repoWikiRequiredPages {
		if name == "modules.md" {
			continue
		}
		if err := os.WriteFile(filepath.Join(wiki, name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	state := repoWikiDiskState{TreeFingerprint: "tree", Fingerprint: "full"}
	now := time.Now()
	if repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, now) {
		t.Fatal("missing modules.md counted as current")
	}
	if err := os.WriteFile(filepath.Join(wiki, "modules.md"), []byte("# modules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, now) {
		t.Fatal("complete wiki was not current")
	}
	if repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", true, "", false, now) {
		t.Fatal("forced refresh counted as current")
	}
}

func TestRepoWikiEnableAdmissionDoesNotPublishTheRunError(t *testing.T) {
	root := t.TempDir()
	app := &App{}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	projectPath := normalizeProjectSessionPath(root)
	status, startGeneration, err := app.prepareRepoWikiEnable(projectPath, ws)
	if err != nil || !startGeneration || status.Error != "" || status.Revision == 0 {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	// Hold the only generation slot so the admitted run cannot finish, clear
	// the seeded error, or replace this snapshot before the assertion.
	gate := app.repoWikiGenerationGate()
	gate <- struct{}{}
	t.Cleanup(func() {
		app.cancelRepoWikiRun(projectPath)
		<-gate
	})
	const runError = "scan failed"
	app.setRepoWikiError(projectPath, runError)
	status.Error = runError

	admitted := app.admitRepoWikiEnable(projectPath, status)
	if admitted.Error != "" || !admitted.Enabled || !admitted.Generating || admitted.Revision != status.Revision {
		t.Fatalf("admitted=%+v", admitted)
	}
	live := app.repoWikiStatusFromWorkspace(projectPath, ws)
	if live.Error != runError || !live.Generating {
		t.Fatalf("live=%+v", live)
	}
	if got := app.repoWikiRevision(projectPath); got != status.Revision {
		t.Fatalf("revision=%d want %d", got, status.Revision)
	}
}

func TestRepoWikiPlaceholderPagesAreNavigable(t *testing.T) {
	pages := repoWikiPlaceholderPages()
	if len(pages) != len(repoWikiRequiredPages) {
		t.Fatalf("pages=%d", len(pages))
	}
	var index string
	for _, page := range pages {
		if page.Path == repoWikiDir+"/index.md" {
			index = page.Content
		}
		if strings.TrimSpace(page.Content) == "" {
			t.Fatalf("empty placeholder %s", page.Path)
		}
	}
	for _, link := range []string{"(architecture.md)", "(modules.md)", "(files.md)", "(api.md)"} {
		if !strings.Contains(index, link) {
			t.Fatalf("placeholder index missing %s", link)
		}
	}
}

func TestRepoWikiModelPayloadDropsLowValueBodies(t *testing.T) {
	files := make([]repoWikiSnapshotFile, 0, repoWikiPromptMaxFiles+5)
	files = append(files, repoWikiSnapshotFile{Path: "README.md", Size: 12, ModifiedAt: 1, Content: "# Keep\n"})
	for i := 0; i < repoWikiPromptMaxFiles+4; i++ {
		files = append(files, repoWikiSnapshotFile{Path: fmt.Sprintf("0pad/f%04d.txt", i), Size: 1, Content: "noise"})
	}
	raw, err := repoWikiModelPayload(repoWikiSnapshot{RootName: "sample", Files: files, Truncated: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "modified_at") {
		t.Fatalf("prompt still carries mtimes: %s", raw)
	}
	var payload struct {
		Truncated bool `json:"truncated"`
		Files     []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Truncated || len(payload.Files) != repoWikiPromptMaxFiles {
		t.Fatalf("payload files=%d truncated=%v", len(payload.Files), payload.Truncated)
	}
	if payload.Files[0].Path != "README.md" || payload.Files[0].Content != "# Keep\n" {
		t.Fatalf("readme was not kept first: %+v", payload.Files[0])
	}
	contentFiles := 0
	for _, file := range payload.Files {
		if file.Content != "" {
			contentFiles++
		}
	}
	if contentFiles != repoWikiPromptContentFiles {
		t.Fatalf("content files=%d", contentFiles)
	}
}

func TestRepoWikiScanDoesNotFollowLinkedDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("package secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeRepoWikiDirLink(t, outside, filepath.Join(root, "src"))
	if err := os.MkdirAll(filepath.Join(root, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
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

func TestRepoWikiScanKeepsHighValueFilesPastTheCap(t *testing.T) {
	root := t.TempDir()
	writeRepoWikiScanFixture(t, root)
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	assertRepoWikiSnapshotKeepsHighValue(t, snapshot)
}

func TestRepoWikiRemoteSnapshotKeepsHighValueFilesPastTheCap(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	writeRepoWikiScanFixture(t, root)
	output, err := exec.Command(python, "-c", repoWikiRemoteSnapshotScript, root).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v output=%s", err, output)
	}
	assertRepoWikiSnapshotKeepsHighValue(t, snapshot)
}

func writeRepoWikiScanFixture(t *testing.T, root string) {
	t.Helper()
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
	for i := 0; i < repoWikiMaxFiles; i++ {
		if err := os.WriteFile(filepath.Join(pad, fmt.Sprintf("f%04d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < repoWikiMaxDirs; i++ {
		if err := os.MkdirAll(filepath.Join(pad, fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func assertRepoWikiSnapshotKeepsHighValue(t *testing.T, snapshot repoWikiSnapshot) {
	t.Helper()
	if len(snapshot.Files) == 0 || len(snapshot.Files) > repoWikiMaxFiles || !snapshot.Truncated {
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
		t.Fatalf("high-value files dropped: readme=%v main=%v", sawReadme, sawMain)
	}
}

func makeRepoWikiDirLink(t *testing.T, target, link string) {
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
