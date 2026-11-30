package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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

func TestRepoWikiPagesStartWithHomeAndPreviousNavigation(t *testing.T) {
	modelPages := make([]RepoWikiPage, 0, len(repoWikiRequiredPages))
	for _, name := range repoWikiRequiredPages {
		modelPages = append(modelPages, RepoWikiPage{Path: repoWikiDir + "/" + name, Content: "# " + name + "\n"})
	}
	groups := map[string][]RepoWikiPage{
		"model":       mergeRepoWikiPages(nil, modelPages),
		"fallback":    fallbackRepoWikiPages(repoWikiSnapshot{RootName: "sample"}),
		"placeholder": repoWikiPlaceholderPages(),
	}
	for group, pages := range groups {
		for i, page := range pages {
			want := ""
			if i > 0 {
				want = fmt.Sprintf("[返回首页](index.md) | [上一页](%s)\n\n", repoWikiRequiredPages[i-1])
			}
			if !strings.HasPrefix(page.Content, want) {
				t.Fatalf("%s page %s does not start with %q: %q", group, page.Path, want, page.Content)
			}
			if i == 0 && strings.Contains(page.Content, "[返回首页]") {
				t.Fatalf("%s index must not have navigation: %q", group, page.Content)
			}
		}
	}
}

func TestRepoWikiPageNavigationNormalizesExistingPrefixes(t *testing.T) {
	pagePath := repoWikiDir + "/modules.md"
	navigation := repoWikiPageNavigation(pagePath)
	navigationLine := strings.SplitN(navigation, "\n", 2)[0]
	body := "# 模块介绍\r\n\r\n正文\r\n"
	for name, content := range map[string]string{
		"lf":              navigation + body,
		"crlf":            strings.ReplaceAll(navigation, "\n", "\r\n") + body,
		"bom":             "\uFEFF" + navigation + body,
		"trailing spaces": navigationLine + " \t\r\n\r\n" + body,
		"no navigation":   "\uFEFF" + body,
	} {
		t.Run(name, func(t *testing.T) {
			if got := repoWikiWithPageNavigation(pagePath, content); got != navigation+body {
				t.Fatalf("navigation=%q", got)
			}
		})
	}
	navigationOnly := "\uFEFF" + strings.ReplaceAll(navigation, "\n", "\r\n")
	if got := repoWikiWithPageNavigation(pagePath, navigationOnly); got != navigation {
		t.Fatalf("navigation-only page was duplicated: %q", got)
	}
}

func TestRepoWikiStackReportsMixedFrontendFrameworks(t *testing.T) {
	snapshot := repoWikiSnapshot{Files: []repoWikiSnapshotFile{
		{Path: "web/src/App.vue"},
		{Path: "admin/src/App.tsx"},
	}}
	stack := strings.Join(repoWikiStack(snapshot), "\n")
	if !strings.Contains(stack, "React 前端") || !strings.Contains(stack, "Vue 前端") {
		t.Fatalf("mixed frontend stack incomplete: %q", stack)
	}
}

func TestRepoWikiGeneratedNavigationKeepsPageSizeCap(t *testing.T) {
	pagePath := repoWikiDir + "/architecture.md"
	navigation := repoWikiPageNavigation(pagePath)
	for _, body := range []string{
		strings.Repeat("a", repoWikiMaxGeneratedPageBytes),
		strings.Repeat("a", repoWikiMaxGeneratedPageBytes-1) + "中",
	} {
		content := repoWikiWithPageNavigation(pagePath, body)
		if len(content) > repoWikiMaxGeneratedPageBytes || !utf8.ValidString(content) || !strings.HasPrefix(content, navigation) {
			t.Fatalf("invalid generated page: len=%d valid=%v", len(content), utf8.ValidString(content))
		}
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

func TestRepoWikiDisabledProjectDoesNotEnterGenerationGate(t *testing.T) {
	root := t.TempDir()
	gate := make(chan struct{}, 1)
	app := &App{repoWikiGate: gate}
	if err := app.runRepoWikiGeneration(context.Background(), root, false); err != nil {
		t.Fatal(err)
	}
	if len(gate) != 0 {
		t.Fatal("disabled project occupied the global generation gate")
	}
}

func TestRepoWikiWorkspaceOperationsHonorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, kind := range []string{"remote", "cloud"} {
		t.Run(kind, func(t *testing.T) {
			ws := &repoWikiWorkspace{ctx: ctx, kind: kind, projectPath: "project"}
			if _, err := ws.dirExists(); !errors.Is(err, context.Canceled) {
				t.Fatalf("dirExists err=%v", err)
			}
			if _, err := ws.listPages(); !errors.Is(err, context.Canceled) {
				t.Fatalf("listPages err=%v", err)
			}
			if _, err := ws.readFile(repoWikiDir+"/index.md", 1024); !errors.Is(err, context.Canceled) {
				t.Fatalf("readFile err=%v", err)
			}
			if err := ws.writeFile(repoWikiDir+"/index.md", nil); !errors.Is(err, context.Canceled) {
				t.Fatalf("writeFile err=%v", err)
			}
			if _, err := ws.mkdirDir(); !errors.Is(err, context.Canceled) {
				t.Fatalf("mkdirDir err=%v", err)
			}
			if err := ws.removeDir(); !errors.Is(err, context.Canceled) {
				t.Fatalf("removeDir err=%v", err)
			}
		})
	}
}

func TestRepoWikiRechecksForegroundIdleAfterGenerationGate(t *testing.T) {
	previousWait := repoWikiWaitForForegroundIdle
	previousBusy := repoWikiForegroundBusy
	t.Cleanup(func() {
		repoWikiWaitForForegroundIdle = previousWait
		repoWikiForegroundBusy = previousBusy
	})
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, repoWikiDir), 0o755); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	app := &App{repoWikiGate: gate}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstWait := make(chan struct{})
	calls := 0
	gateHeldDuringWait := false
	repoWikiForegroundBusy = func(*App) bool { return true }
	repoWikiWaitForForegroundIdle = func(_ *App, _ context.Context, _, _ string) bool {
		calls++
		if calls == 1 {
			close(firstWait)
			return true
		}
		select {
		case gate <- struct{}{}:
			<-gate
		default:
			gateHeldDuringWait = true
		}
		cancel()
		return false
	}
	done := make(chan error, 1)
	go func() { done <- app.runRepoWikiGeneration(ctx, root, false) }()
	<-firstWait
	<-gate
	if err := <-done; err != context.Canceled {
		t.Fatalf("run error = %v, want context.Canceled", err)
	}
	if calls != 2 {
		t.Fatalf("foreground idle checks = %d, want 2", calls)
	}
	if gateHeldDuringWait {
		t.Fatal("generation gate stayed held while waiting for the foreground agent")
	}
}

func TestRepoWikiLocalWriteDoesNotRecreateDeletedDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, repoWikiDir, "index.md")
	if err := writeRepoWikiLocalFile(root, repoWikiDir+"/index.md", []byte("# Wiki\n")); err == nil {
		t.Fatal("write unexpectedly recreated .repowiki")
	}
	if _, err := os.Stat(filepath.Join(root, repoWikiDir)); !os.IsNotExist(err) {
		t.Fatalf(".repowiki was recreated: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, repoWikiDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRepoWikiLocalFile(root, repoWikiDir+"/index.md", []byte("# Wiki\n")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "# Wiki\n" {
		t.Fatalf("read=%q err=%v", data, err)
	}
}

func TestRepoWikiLocalWriteRejectsRedirectedDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	makeRepoWikiDirLink(t, outside, filepath.Join(root, repoWikiDir))
	if err := writeRepoWikiLocalFile(root, repoWikiDir+"/index.md", []byte("overwritten")); err == nil {
		t.Fatal("write followed a redirected .repowiki directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside directory changed: entries=%v err=%v", entries, err)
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
	if _, err := ws.mkdirDir(); err == nil {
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

func TestRepoWikiLocalJunctionStaysUntouched(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("directory junctions are Windows-specific")
	}
	root := t.TempDir()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, repoWikiDir)
	output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput()
	if err != nil {
		t.Skipf("junctions unavailable in this test environment: %s", strings.TrimSpace(string(output)))
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular == 0 {
		t.Fatalf("expected a directory junction, mode=%v", info.Mode())
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	if exists, err := ws.dirExists(); err != nil || exists {
		t.Fatalf("junction must stay disabled: exists=%v err=%v", exists, err)
	}
	if _, err := ws.mkdirDir(); err == nil {
		t.Fatal("local mkdir accepted a directory junction")
	}
	if err := ws.removeDir(); err == nil {
		t.Fatal("local remove accepted a directory junction")
	}
	app := &App{}
	status, startGeneration, err := app.prepareRepoWikiEnable(root, ws)
	if err == nil || startGeneration || status.Enabled {
		t.Fatalf("enable accepted a junction: status=%+v start=%v err=%v", status, startGeneration, err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("junction was removed: %v", err)
	}
	data, err := os.ReadFile(secretPath)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: data=%q err=%v", data, err)
	}
}

func TestRepoWikiPageReadTruncatesOnARuneBoundary(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	// The body cap falls on the first byte of 中. The following page keeps
	// a complete 中 and still has to report truncation.
	cut := strings.Repeat("a", repoWikiMaxPageBytes-1) + "中" + "tail"
	navigation := repoWikiPageNavigation(repoWikiDir + "/architecture.md")
	bodyLimit := repoWikiMaxPageBytes - len(navigation)
	kept := strings.Repeat("a", bodyLimit-1) + "中" + "more"
	if err := os.WriteFile(filepath.Join(wiki, "index.md"), []byte(cut), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wiki, "architecture.md"), []byte(kept), 0o644); err != nil {
		t.Fatal(err)
	}
	short := "# 标题\n中文结尾"
	if err := os.WriteFile(filepath.Join(wiki, "modules.md"), []byte(short), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}

	page, err := readRepoWikiPage(ws, repoWikiDir+"/index.md")
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated || !utf8.ValidString(page.Content) || page.Content != strings.Repeat("a", repoWikiMaxPageBytes-1) {
		t.Fatalf("page cut a rune: truncated=%v len=%d valid=%v", page.Truncated, len(page.Content), utf8.ValidString(page.Content))
	}

	page, err = readRepoWikiPage(ws, repoWikiDir+"/architecture.md")
	if err != nil {
		t.Fatal(err)
	}
	wantKept := navigation + strings.Repeat("a", bodyLimit-1)
	if !page.Truncated || page.Content != wantKept || !utf8.ValidString(page.Content) || len(page.Content) > repoWikiMaxPageBytes {
		t.Fatalf("complete rune was damaged: truncated=%v len=%d valid=%v", page.Truncated, len(page.Content), utf8.ValidString(page.Content))
	}

	page, err = readRepoWikiPage(ws, repoWikiDir+"/modules.md")
	if err != nil {
		t.Fatal(err)
	}
	if page.Truncated || page.Content != repoWikiPageNavigation(repoWikiDir+"/modules.md")+short {
		t.Fatalf("short page navigation missing: truncated=%v content=%q", page.Truncated, page.Content)
	}

	apiPath := repoWikiDir + "/api.md"
	apiBody := "# API\r\n"
	apiContent := "\uFEFF" + strings.ReplaceAll(repoWikiPageNavigation(apiPath), "\n", "\r\n") + apiBody
	if err := os.WriteFile(filepath.Join(wiki, "api.md"), []byte(apiContent), 0o644); err != nil {
		t.Fatal(err)
	}
	page, err = readRepoWikiPage(ws, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	if page.Content != repoWikiPageNavigation(apiPath)+apiBody || strings.Count(page.Content, "[返回首页]") != 1 {
		t.Fatalf("existing navigation was duplicated: content=%q", page.Content)
	}
}

func TestRepoWikiPageReadCountsNavigationPrefixOutsideBodyCap(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	pagePath := repoWikiDir + "/architecture.md"
	navigation := repoWikiPageNavigation(pagePath)
	prefix := "\uFEFF" + strings.ReplaceAll(navigation, "\n", "\r\n")
	prefix = strings.Replace(prefix, "\r\n", strings.Repeat(" \t", repoWikiNavigationPrefixSlack/2)+"\r\n", 1)
	body := strings.Repeat("b", repoWikiMaxPageBytes-len(navigation)+1)
	if err := os.WriteFile(filepath.Join(wiki, "architecture.md"), []byte(prefix+body), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	page, err := readRepoWikiPage(ws, pagePath)
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated || len(page.Content) > repoWikiMaxPageBytes || !strings.HasPrefix(page.Content, navigation) || strings.Count(page.Content, "[返回首页]") != 1 {
		t.Fatalf("prefixed page cap misreported: truncated=%v len=%d", page.Truncated, len(page.Content))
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

func TestRepoWikiUTF8TruncationStopsAtInvalidInput(t *testing.T) {
	raw := "keep\xff" + strings.Repeat("x", 128*1024)
	if got := repoWikiTruncateUTF8(raw, len(raw)-1); got != "keep" {
		t.Fatalf("invalid input tail=%q", got)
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
	output, err := run(repoWikiRemoteReadScript, "index.md", "1024")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data string `json:"data_base64"`
	}
	if err := json.Unmarshal(output, &page); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(page.Data)
	if err != nil || string(decoded) != "# Wiki\n" {
		t.Fatalf("remote read=%q err=%v", decoded, err)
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

	output, err = run(repoWikiRemoteExistsScript)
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

func TestRepoWikiCaseAliasSatisfiesRequiredPage(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range repoWikiRequiredPages {
		fileName := name
		if name == "index.md" {
			fileName = "Index.md"
		}
		if err := os.WriteFile(filepath.Join(wiki, fileName), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, aliasErr := os.Lstat(filepath.Join(wiki, "index.md"))
	folds := aliasErr == nil
	ws := &repoWikiWorkspace{kind: "local", root: root}
	pages, err := ws.listPages()
	if err != nil {
		t.Fatal(err)
	}
	sawExact, sawAlias := false, false
	for _, page := range pages {
		switch filepath.Base(page.Path) {
		case "index.md":
			sawExact = true
		case "Index.md":
			sawAlias = true
		}
	}
	ready := repoWikiPagesReady(ws)
	if folds {
		if !sawExact || sawAlias || !ready {
			t.Fatalf("case alias exact=%v alias=%v ready=%v pages=%d", sawExact, sawAlias, ready, len(pages))
		}
		return
	}
	if sawExact || !sawAlias || ready {
		t.Fatalf("distinct case exact=%v alias=%v ready=%v", sawExact, sawAlias, ready)
	}
}

func TestRepoWikiCappedListingKeepsRequiredPages(t *testing.T) {
	previous := repoWikiPageListLimit
	repoWikiPageListLimit = 1
	t.Cleanup(func() { repoWikiPageListLimit = previous })

	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range repoWikiRequiredPages {
		if err := os.WriteFile(filepath.Join(wiki, name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	listed, truncated, err := ws.listWikiPages()
	if err != nil || !truncated || len(listed) != 1 {
		t.Fatalf("window pages=%d truncated=%v err=%v", len(listed), truncated, err)
	}
	pages, err := ws.listPages()
	if err != nil || len(pages) != len(repoWikiRequiredPages) {
		t.Fatalf("pages=%d err=%v", len(pages), err)
	}
	state := repoWikiDiskState{TreeFingerprint: "tree", Fingerprint: "full"}
	now := time.Now()
	if !repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, now) {
		t.Fatal("required page outside the listing window forced regeneration")
	}

	api := filepath.Join(wiki, "api.md")
	if err := os.Remove(api); err != nil {
		t.Fatal(err)
	}
	if repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, now) {
		t.Fatal("deleted required page stayed current because the listing was capped")
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# private\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, api); err != nil {
		return
	}
	t.Cleanup(func() { _ = os.Remove(api) })
	if repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, now) {
		t.Fatal("symlinked required page outside the window counted as current")
	}
}

func TestRepoWikiLocalPageListingIsBounded(t *testing.T) {
	root := t.TempDir()
	wikiDir := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < repoWikiMaxEntriesPerDir+5; i++ {
		if err := os.WriteFile(filepath.Join(wikiDir, fmt.Sprintf("page-%04d.md", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	pages, err := ws.listPages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != repoWikiMaxEntriesPerDir {
		t.Fatalf("pages=%d, want bounded listing of %d", len(pages), repoWikiMaxEntriesPerDir)
	}
}

func TestRepoWikiLocalReadRejectsRedirectedDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "index.md"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeRepoWikiDirLink(t, outside, filepath.Join(root, repoWikiDir))
	if data, err := readRepoWikiLocalFile(root, repoWikiDir+"/index.md", 1024); err == nil {
		t.Fatalf("read followed a redirected .repowiki directory: %q", data)
	}
}

func TestRepoWikiRemotePageIORejectsSymlinkedPage(t *testing.T) {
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
	if err := os.Mkdir(filepath.Join(root, repoWikiDir), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, repoWikiDir, "linked.md")
	if err := os.Symlink(secretPath, link); err != nil {
		t.Skipf("file symlinks unavailable: %v", err)
	}
	run := func(script string, args ...string) error {
		commandArgs := append([]string{"-c", script, root}, args...)
		output, runErr := exec.Command(python, commandArgs...).CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("%w: %s", runErr, strings.TrimSpace(string(output)))
		}
		return nil
	}
	if err := run(repoWikiRemoteReadScript, "linked.md", "1024"); err == nil {
		t.Fatal("remote read followed a symlinked page")
	}
	_ = run(repoWikiRemoteWriteScript, "linked.md", repoWikiRemotePayload([]byte("overwritten")))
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

func TestRepoWikiMaintenanceCoalescesBurstsAndMergesDuringGeneration(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 2)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	project := t.TempDir()
	app := &App{repoWikiRuns: map[string]*repoWikiRun{normalizeProjectSessionPath(project): {done: make(chan struct{})}}}
	app.ScheduleRepoWikiMaintenance(project)
	app.ScheduleRepoWikiMaintenance(project)
	app.ScheduleRepoWikiMaintenance(project)
	callback := <-callbacks
	select {
	case <-callbacks:
		t.Fatal("burst created more than one maintenance waiter")
	case <-time.After(20 * time.Millisecond):
	}
	callback()
	if _, ok := app.repoWikiPending[normalizeProjectSessionPath(project)]; !ok {
		t.Fatal("debounced change did not merge into the active run")
	}
	app.startRepoWikiRun(project, true)
	if !app.repoWikiPending[normalizeProjectSessionPath(project)].force {
		t.Fatal("forced refresh was not preserved behind the active run")
	}
}

func TestRepoWikiDisableInvalidatesQueuedMaintenance(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 2)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	project := t.TempDir()
	app := &App{}
	app.ScheduleRepoWikiMaintenance(project)
	app.ScheduleRepoWikiMaintenance(project)
	callback := <-callbacks
	app.cancelRepoWikiRun(project)
	callback()
	if app.repoWikiRunActive(project) {
		t.Fatal("queued maintenance restarted after disable")
	}
}

func TestRepoWikiCancelledWaiterCannotConsumeItsReplacement(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 2)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	project := t.TempDir()
	key := normalizeProjectSessionPath(project)
	app := &App{}
	app.ScheduleRepoWikiMaintenance(project)
	cancelled := <-callbacks
	app.cancelRepoWikiRun(project)
	app.ScheduleRepoWikiMaintenance(project)
	<-callbacks
	cancelled()
	app.repoWikiMu.Lock()
	waiting := app.repoWikiMaintenanceSleeping[key]
	app.repoWikiMu.Unlock()
	if waiting == nil {
		t.Fatal("cancelled waiter consumed its replacement")
	}
}

func TestCodeFileEventsScheduleOnlySourceChanges(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 2)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	app := &App{ctx: context.Background()}
	emitter := NewCodeEventEmitter(app)
	project := t.TempDir()
	wikiFile := filepath.Join(project, repoWikiDir, "index.md")
	for _, event := range []CodeFileEvent{
		{ProjectPath: "/repo", FilePath: "src/main.go", OpType: "modify"},
		{ProjectPath: "/repo", FilePath: "src/new.go", OpType: "create"},
		{ProjectPath: "/repo", FilePath: "src/old.go", OpType: "delete"},
		{ProjectPath: "/repo", FilePath: "src/main.go", OpType: "read"},
		{ProjectPath: "/repo", FilePath: ".repowiki/index.md", OpType: "modify"},
		{ProjectPath: project, FilePath: wikiFile, AbsPath: wikiFile, OpType: "modify"},
		{ProjectPath: "", FilePath: "src/main.go", OpType: "modify"},
	} {
		emitter.EmitCodeFileEvent(event)
	}
	<-callbacks
	select {
	case <-callbacks:
		t.Fatal("source changes created more than one maintenance waiter")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestRepoWikiDirectoryReadIsBounded(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "c.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	handle, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	entries, truncated, err := readRepoWikiDirEntries(handle, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || !truncated {
		t.Fatalf("entries=%d truncated=%v, want bounded truncated read", len(entries), truncated)
	}
}

func TestRepoWikiSnapshotBodyReadRejectsReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("safe"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiMetadata(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "main.go"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "src"), filepath.Join(root, "src-old")); err != nil {
		t.Fatal(err)
	}
	makeRepoWikiDirLink(t, outside, filepath.Join(root, "src"))
	if err := readLocalRepoWikiBodies(context.Background(), root, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 1 || snapshot.Files[0].Content != "" {
		t.Fatalf("replaced directory content leaked: %+v", snapshot.Files)
	}
}

func TestRepoWikiDeleteEventSchedulesMaintenance(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 1)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	app := &App{ctx: context.Background()}
	NewCodeEventEmitter(app).EmitCodeFileEvent(CodeFileEvent{
		ProjectPath: "/repo",
		FilePath:    "src/removed.go",
		OpType:      "delete",
	})
	select {
	case <-callbacks:
	case <-time.After(time.Second):
		t.Fatal("delete event did not schedule maintenance")
	}
}

func TestRepoWikiMissingRemoteDeleteSchedulesMaintenance(t *testing.T) {
	previous := repoWikiMaintenanceAfterWait
	t.Cleanup(func() { repoWikiMaintenanceAfterWait = previous })
	callbacks := make(chan func(), 1)
	repoWikiMaintenanceAfterWait = func(_ time.Duration, callback func()) {
		callbacks <- callback
	}
	app := &App{ctx: context.Background()}
	app.codeEventEmitter = NewCodeEventEmitter(app)
	manager := &RemoteSessionManager{app: app}
	manager.emitCodeFileEvents(&RemoteSession{ProjectPath: "/repo"}, []ImportantEvent{{
		Type:        "file.delete",
		RelatedFile: "src/removed.go",
	}})
	select {
	case <-callbacks:
	case <-time.After(time.Second):
		t.Fatal("missing deleted file did not schedule maintenance")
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

func TestRepoWikiEnableDoesNotDeleteADirectoryItDidNotCreate(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(wiki, "modules.md")
	if err := os.WriteFile(kept, []byte("# kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	created, err := ws.mkdirDir()
	if err != nil || created {
		t.Fatalf("existing directory created=%v err=%v", created, err)
	}
	fresh := t.TempDir()
	freshWiki := &repoWikiWorkspace{kind: "local", root: fresh}
	created, err = freshWiki.mkdirDir()
	if err != nil || !created {
		t.Fatalf("new directory created=%v err=%v", created, err)
	}
	existed, err := repoWikiMkdirCreated("existed")
	if err != nil || existed {
		t.Fatalf("existed report created=%v err=%v", existed, err)
	}
	reported, err := repoWikiMkdirCreated(`{"ok":true,"created":false}`)
	if err != nil || reported {
		t.Fatalf("cloud report created=%v err=%v", reported, err)
	}

	previousExists := repoWikiDirectoryExists
	previousWrite := repoWikiWritePlaceholder
	repoWikiDirectoryExists = func(*repoWikiWorkspace) (bool, error) { return false, nil }
	repoWikiWritePlaceholder = func(*repoWikiWorkspace, RepoWikiPage) error {
		return fmt.Errorf("disk full")
	}
	t.Cleanup(func() {
		repoWikiDirectoryExists = previousExists
		repoWikiWritePlaceholder = previousWrite
	})
	status, startGeneration, err := (&App{}).prepareRepoWikiEnable(root, ws)
	if err != nil || startGeneration || !status.Enabled || status.Error != "disk full" {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	data, readErr := os.ReadFile(kept)
	if readErr != nil || string(data) != "# kept\n" {
		t.Fatalf("existing page=%q err=%v", data, readErr)
	}
	if _, statErr := os.Stat(wiki); statErr != nil {
		t.Fatalf("directory this call did not create was removed: %v", statErr)
	}
}

func TestRepoWikiRemoteMkdirReportsWhetherItCreatedTheDirectory(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	run := func() string {
		t.Helper()
		output, runErr := exec.Command(python, "-c", repoWikiRemoteMkdirScript, root).CombinedOutput()
		if runErr != nil {
			t.Fatalf("%v: %s", runErr, strings.TrimSpace(string(output)))
		}
		return strings.TrimSpace(string(output))
	}
	got := run()
	if created, _, err := repoWikiMkdirResult(got); err != nil || !created {
		t.Fatalf("first mkdir=%q created=%v err=%v", got, created, err)
	}
	got = run()
	if created, _, err := repoWikiMkdirResult(got); err != nil || created {
		t.Fatalf("second mkdir=%q created=%v err=%v", got, created, err)
	}
}

func TestRepoWikiStatusConflictDoesNotClaimTheNewestRevision(t *testing.T) {
	app := &App{}
	previous := cloudAgentOpOverride
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		switch op {
		case "cloud_stat":
			return `{"is_dir":true}`, nil
		case "cloud_list_dir":
			app.bumpRepoWikiRevision("cloud-agent:test")
			return `{"entries":[{"name":"index.md","is_regular":true}]}`, nil
		default:
			return "", fmt.Errorf("unexpected op %s", op)
		}
	}
	t.Cleanup(func() { cloudAgentOpOverride = previous })
	ws := &repoWikiWorkspace{kind: "cloud", app: app, instanceID: "test"}
	status := app.repoWikiStatusFromWorkspace("cloud-agent:test", ws)
	if status.Revision != 0 || !strings.Contains(status.Error, "请重试") {
		t.Fatalf("status=%+v", status)
	}
}

func TestRepoWikiCloudRemoveUsesRootedPageDelete(t *testing.T) {
	previous := cloudAgentOpOverride
	calls := 0
	cloudAgentOpOverride = func(_ *App, _, op string, body map[string]any) (string, error) {
		if op != "cloud_repo_wiki_delete" || body["path"] != repoWikiDir+"/index.md" {
			t.Fatalf("op=%s body=%v", op, body)
		}
		calls++
		return `{"ok":true}`, nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = previous })
	ws := &repoWikiWorkspace{kind: "cloud", app: &App{}, instanceID: "test"}
	if err := ws.removeFile(repoWikiDir + "/index.md"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("delete calls=%d", calls)
	}
}

func TestRepoWikiRollbackPreservesAReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	app := &App{}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	previous := repoWikiWritePlaceholder
	repoWikiWritePlaceholder = func(*repoWikiWorkspace, RepoWikiPage) error {
		if err := os.RemoveAll(wiki); err != nil {
			return err
		}
		if err := os.Mkdir(wiki, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(wiki, "replacement.txt"), []byte("keep"), 0o644)
	}
	t.Cleanup(func() { repoWikiWritePlaceholder = previous })
	status, _, err := app.prepareRepoWikiEnable(root, ws)
	if err != nil || !status.Enabled {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	data, readErr := os.ReadFile(filepath.Join(wiki, "replacement.txt"))
	if readErr != nil || string(data) != "keep" {
		t.Fatalf("replacement was deleted: data=%q err=%v", data, readErr)
	}
}

func TestRepoWikiCloudMkdirDoesNotRetryAnAmbiguousCreate(t *testing.T) {
	calls := 0
	previous := cloudAgentOpOverride
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		if op != "cloud_mkdir" {
			t.Fatalf("unexpected op %s", op)
		}
		calls++
		return "", fmt.Errorf("response lost")
	}
	t.Cleanup(func() { cloudAgentOpOverride = previous })
	app := &App{}
	ws := &repoWikiWorkspace{kind: "cloud", app: app, instanceID: "test"}
	if created, err := ws.mkdirDir(); err == nil || created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if calls != 1 {
		t.Fatalf("mkdir calls=%d want 1", calls)
	}
}

func TestRepoWikiEnableRecoversFromALostCloudMkdirResponse(t *testing.T) {
	mkdirCalls := 0
	previous := cloudAgentOpOverride
	cloudAgentOpOverride = func(_ *App, _, op string, _ map[string]any) (string, error) {
		switch op {
		case "cloud_stat":
			return fmt.Sprintf(`{"is_dir":%t}`, mkdirCalls > 0), nil
		case "cloud_mkdir":
			mkdirCalls++
			return "", fmt.Errorf("response lost")
		case "cloud_read_file":
			return "", os.ErrNotExist
		case "cloud_repo_wiki_write":
			return `{}`, nil
		case "cloud_list_dir":
			return `{"entries":[{"name":"index.md","is_regular":true},{"name":"architecture.md","is_regular":true},{"name":"modules.md","is_regular":true},{"name":"files.md","is_regular":true},{"name":"api.md","is_regular":true}]}`, nil
		default:
			return "", fmt.Errorf("unexpected op %s", op)
		}
	}
	t.Cleanup(func() { cloudAgentOpOverride = previous })
	app := &App{}
	ws := &repoWikiWorkspace{kind: "cloud", app: app, instanceID: "test"}
	status, startGeneration, err := app.prepareRepoWikiEnable("cloud-agent:test", ws)
	if err != nil || !startGeneration || !status.Enabled || status.Error != "" {
		t.Fatalf("status=%+v start=%v err=%v", status, startGeneration, err)
	}
	if mkdirCalls != 1 {
		t.Fatalf("mkdir calls=%d want 1", mkdirCalls)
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

func TestRepoWikiRemoteListingUsesBoundWorkspace(t *testing.T) {
	ws := &repoWikiWorkspace{kind: "remote", root: t.TempDir(), sessionID: "bound-session"}
	if _, err := ws.listPages(); err == nil || !strings.Contains(err.Error(), "AI assistant not initialized") {
		t.Fatalf("listing must use the bound session without resolving project metadata: %v", err)
	}
}

func TestRepoWikiRemoteEntriesExcludeSymlinkedRequiredPage(t *testing.T) {
	entries := []CodingWorkbenchDirectoryEntry{
		{Name: "index.md", IsRegular: false, RegularKnown: true},
		{Name: "architecture.md", IsRegular: true, RegularKnown: true},
		{Name: "modules.md", IsRegular: true, RegularKnown: true},
		{Name: "files.md", IsRegular: true, RegularKnown: true},
		{Name: "api.md", IsRegular: true, RegularKnown: true},
	}
	pages := repoWikiPagesFromEntries(entries)
	if len(pages) != len(repoWikiRequiredPages)-1 {
		t.Fatalf("pages=%+v", pages)
	}
	for _, page := range pages {
		if page.Path == repoWikiDir+"/index.md" {
			t.Fatal("symlinked remote page was listed")
		}
	}
}

func TestRepoWikiRemoteEntriesAllowOlderServerWithoutFileType(t *testing.T) {
	pages := repoWikiPagesFromEntries([]CodingWorkbenchDirectoryEntry{{Name: "index.md"}})
	if len(pages) != 1 || pages[0].Path != repoWikiDir+"/index.md" {
		t.Fatalf("older server pages=%+v", pages)
	}
}

func TestRepoWikiLocalSymlinkedPageIsNotReadableOrReady(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range repoWikiRequiredPages {
		if err := os.WriteFile(filepath.Join(wiki, name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# private\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(wiki, "index.md")
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	makeRepoWikiDirLink(t, outside, index)
	ws := &repoWikiWorkspace{kind: "local", root: root}
	if _, err := ws.readFile(repoWikiDir+"/index.md", repoWikiMaxPageBytes); err == nil {
		t.Fatal("symlinked page was readable")
	}
	pages, err := ws.listPages()
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		if page.Path == repoWikiDir+"/index.md" {
			t.Fatal("symlinked page was listed as a Wiki page")
		}
	}
	state := repoWikiDiskState{TreeFingerprint: "tree", Fingerprint: "full"}
	if repoWikiSnapshotIsCurrent(ws, state, nil, "tree", "", false, "", false, time.Now()) {
		t.Fatal("symlinked required page counted as current")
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

func TestRepoWikiRankedDirectoryKeepsHighRankPastRawOrder(t *testing.T) {
	previousKeep := repoWikiSnapshotDirKeepLimit
	previousScan := repoWikiSnapshotDirScanLimit
	repoWikiSnapshotDirKeepLimit = 1
	repoWikiSnapshotDirScanLimit = 8
	t.Cleanup(func() {
		repoWikiSnapshotDirKeepLimit = previousKeep
		repoWikiSnapshotDirScanLimit = previousScan
	})
	root := t.TempDir()
	writeRepoWikiRankedDirFixture(t, root)
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	assertRepoWikiRankedDirKeptSrc(t, snapshot)
}

func TestRepoWikiDirectoryCapKeepsSiblingFiles(t *testing.T) {
	previousKeep := repoWikiSnapshotDirKeepLimit
	previousScan := repoWikiSnapshotDirScanLimit
	repoWikiSnapshotDirKeepLimit = 1
	repoWikiSnapshotDirScanLimit = 8
	t.Cleanup(func() {
		repoWikiSnapshotDirKeepLimit = previousKeep
		repoWikiSnapshotDirScanLimit = previousScan
	})
	root := t.TempDir()
	writeRepoWikiRankedDirFixture(t, root)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	assertRepoWikiDirectoryCapKeptSiblingFile(t, snapshot)
	for _, file := range snapshot.Files {
		if file.Path == "README.md" && !strings.Contains(file.Content, "Keep") {
			t.Fatalf("sibling file lost its body: %+v", file)
		}
	}
}

func TestRepoWikiFileWindowKeepsHighScorePastNameOrder(t *testing.T) {
	previousKeep := repoWikiSnapshotDirKeepLimit
	previousScan := repoWikiSnapshotDirScanLimit
	repoWikiSnapshotDirKeepLimit = 1
	repoWikiSnapshotDirScanLimit = 8
	t.Cleanup(func() {
		repoWikiSnapshotDirKeepLimit = previousKeep
		repoWikiSnapshotDirScanLimit = previousScan
	})
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "aaa.txt"), []byte("pad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	assertRepoWikiFileWindowKeptHighScore(t, snapshot)
}

func TestRepoWikiRemoteFileWindowKeepsHighScorePastNameOrder(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "aaa.txt"), []byte("pad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(repoWikiRemoteSnapshotScript, "max_entries_per_dir = 1000", "max_entries_per_dir = 1", 1)
	script = strings.Replace(script, "max_dir_scan = 20000", "max_dir_scan = 8", 1)
	if !strings.Contains(script, "max_entries_per_dir = 1") || !strings.Contains(script, "max_dir_scan = 8") {
		t.Fatal("remote snapshot script did not expose the directory scan limits")
	}
	output, err := exec.Command(python, "-c", script, root, "0").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v output=%s", err, output)
	}
	assertRepoWikiFileWindowKeptHighScore(t, snapshot)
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

func TestRepoWikiBodyReadRefreshesSnapshotMetadata(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "README.md")
	if err := os.WriteFile(filePath, []byte("# Old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot, err := scanLocalRepoWikiMetadata(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("# New repository introduction\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := readLocalRepoWikiBodies(context.Background(), root, &snapshot); err != nil {
		t.Fatal(err)
	}
	fresh, err := scanLocalRepoWikiMetadata(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 1 || len(fresh.Files) != 1 {
		t.Fatalf("snapshot files=%d fresh=%d", len(snapshot.Files), len(fresh.Files))
	}
	if snapshot.Files[0].Size != fresh.Files[0].Size || snapshot.Files[0].ModifiedAt != fresh.Files[0].ModifiedAt {
		t.Fatalf("body snapshot kept stale metadata: got=%+v fresh=%+v", snapshot.Files[0], fresh.Files[0])
	}
	if repoWikiTreeFingerprint(snapshot) != repoWikiTreeFingerprint(fresh) {
		t.Fatal("body snapshot fingerprint does not describe the final tree")
	}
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

func TestRepoWikiRemoteRankedDirectoryKeepsHighRankPastRawOrder(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	writeRepoWikiRankedDirFixture(t, root)
	script := strings.Replace(repoWikiRemoteSnapshotScript, "max_entries_per_dir = 1000", "max_entries_per_dir = 1", 1)
	script = strings.Replace(script, "max_dir_scan = 20000", "max_dir_scan = 8", 1)
	if !strings.Contains(script, "max_entries_per_dir = 1") || !strings.Contains(script, "max_dir_scan = 8") {
		t.Fatal("remote snapshot script did not expose the directory scan limits")
	}
	output, err := exec.Command(python, "-c", script, root, "0").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v output=%s", err, output)
	}
	assertRepoWikiRankedDirKeptSrc(t, snapshot)
}

func TestRepoWikiRemoteDirectoryCapKeepsSiblingFiles(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	writeRepoWikiRankedDirFixture(t, root)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(repoWikiRemoteSnapshotScript, "max_entries_per_dir = 1000", "max_entries_per_dir = 1", 1)
	script = strings.Replace(script, "max_dir_scan = 20000", "max_dir_scan = 8", 1)
	if !strings.Contains(script, "max_entries_per_dir = 1") || !strings.Contains(script, "max_dir_scan = 8") {
		t.Fatal("remote snapshot script did not expose the directory scan limits")
	}
	output, err := exec.Command(python, "-c", script, root, "0").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v output=%s", err, output)
	}
	assertRepoWikiDirectoryCapKeptSiblingFile(t, snapshot)
}

func TestRepoWikiRemoteSnapshotBoundsEscapedOutput(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	body := strings.Repeat("\x01", repoWikiReadFileBytes)
	for i := 0; i < repoWikiReadFiles; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%02d.md", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	output, err := exec.Command(python, "-c", repoWikiRemoteSnapshotScript, root, "1").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if len(output) > 768*1024+1 {
		t.Fatalf("remote snapshot exceeded SSH output cap: %d bytes", len(output))
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v output=%s", err, output)
	}
	if snapshot.Truncated || len(snapshot.Files) != repoWikiReadFiles {
		t.Fatalf("body trim changed coverage: files=%d truncated=%v", len(snapshot.Files), snapshot.Truncated)
	}
	if snapshot.Files[0].Content == "" || snapshot.Files[len(snapshot.Files)-1].Content != "" {
		t.Fatal("body trim did not keep the highest-ranked excerpts")
	}
	metaOut, err := exec.Command(python, "-c", repoWikiRemoteSnapshotScript, root, "0").CombinedOutput()
	if err != nil {
		t.Fatalf("metadata: %v: %s", err, metaOut)
	}
	var meta repoWikiSnapshot
	if err := json.Unmarshal(metaOut, &meta); err != nil {
		t.Fatal(err)
	}
	if repoWikiTreeFingerprint(meta) != repoWikiTreeFingerprint(snapshot) {
		t.Fatalf("body transport trim changed the tree fingerprint: meta truncated=%v files=%d body truncated=%v files=%d", meta.Truncated, len(meta.Files), snapshot.Truncated, len(snapshot.Files))
	}
}

func TestRepoWikiRemoteSnapshotTrimsOutputInBatches(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	body := strings.Repeat("x", repoWikiReadFileBytes)
	for i := 0; i < repoWikiReadFiles; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%02d.md", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.Replace(repoWikiRemoteSnapshotScript, "max_output_bytes = 768 * 1024", "max_output_bytes = 4096", 1)
	instrumented := `
import json as _repo_wiki_json
_repo_wiki_dumps = _repo_wiki_json.dumps
_repo_wiki_dump_calls = 0
def _repo_wiki_counted_dumps(*args, **kwargs):
    global _repo_wiki_dump_calls
    _repo_wiki_dump_calls += 1
    return _repo_wiki_dumps(*args, **kwargs)
_repo_wiki_json.dumps = _repo_wiki_counted_dumps
` + script + `
sys.stderr.write(str(_repo_wiki_dump_calls))
`
	command := exec.Command(python, "-c", instrumented, root, "1")
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	calls, err := strconv.Atoi(strings.TrimSpace(stderr.String()))
	if err != nil {
		t.Fatalf("serialization count=%q: %v", stderr.String(), err)
	}
	if calls > 10 {
		t.Fatalf("output trimming serialized the snapshot %d times", calls)
	}
	if len(output) > 4096 {
		t.Fatalf("bounded output=%d bytes", len(output))
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatalf("snapshot json: %v", err)
	}
	if snapshot.Truncated || len(snapshot.Files) != repoWikiReadFiles {
		t.Fatalf("body trim changed coverage: files=%d truncated=%v", len(snapshot.Files), snapshot.Truncated)
	}
}

func TestRepoWikiRemoteSnapshotMetadataOmitsBodies(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(python, "-c", repoWikiRemoteSnapshotScript, root, "0").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var snapshot repoWikiSnapshot
	if err := json.Unmarshal(output, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 1 || snapshot.Files[0].Content != "" {
		t.Fatalf("metadata scan transferred bodies: %+v", snapshot.Files)
	}
}

type repoWikiCancelAfterChecks struct {
	context.Context
	cancel   context.CancelFunc
	checks   int
	cancelAt int
}

func (c *repoWikiCancelAfterChecks) Err() error {
	c.checks++
	if c.checks >= c.cancelAt {
		c.cancel()
	}
	return c.Context.Err()
}

func TestReplaceRepoWikiFilesPreflightsEveryTarget(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(wiki, "index.md")
	if err := os.WriteFile(index, []byte("old index"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wiki, "architecture.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := &repoWikiWorkspace{kind: "local", root: root}
	err := replaceRepoWikiFiles(context.Background(), ws, []RepoWikiPage{
		{Path: repoWikiDir + "/index.md", Content: "new index"},
		{Path: repoWikiDir + "/architecture.md", Content: "new architecture"},
	})
	if err == nil {
		t.Fatal("directory target should fail before any page is replaced")
	}
	data, readErr := os.ReadFile(index)
	if readErr != nil || string(data) != "old index" {
		t.Fatalf("preflight failure mixed generations: index=%q err=%v", data, readErr)
	}
}

func TestReplaceRepoWikiFilesRollsBackAfterCancellation(t *testing.T) {
	root := t.TempDir()
	wiki := filepath.Join(root, repoWikiDir)
	if err := os.Mkdir(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"index.md": "old index", ".state.json": "old state"} {
		if err := os.WriteFile(filepath.Join(wiki, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base, cancel := context.WithCancel(context.Background())
	ctx := &repoWikiCancelAfterChecks{Context: base, cancel: cancel, cancelAt: 6}
	ws := &repoWikiWorkspace{kind: "local", root: root, ctx: ctx}
	err := replaceRepoWikiFiles(ctx, ws, []RepoWikiPage{
		{Path: repoWikiDir + "/index.md", Content: "new index"},
		{Path: repoWikiStateFile, Content: "new state"},
	})
	if err == nil {
		t.Fatal("cancelled replacement should fail")
	}
	for name, want := range map[string]string{"index.md": "old index", ".state.json": "old state"} {
		data, readErr := os.ReadFile(filepath.Join(wiki, name))
		if readErr != nil || string(data) != want {
			t.Fatalf("rollback did not restore %s: content=%q err=%v", name, data, readErr)
		}
	}
}

func writeRepoWikiRankedDirFixture(t *testing.T, root string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(root, "aaa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "aaa", "note.txt"), []byte("pad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertRepoWikiFileWindowKeptHighScore(t *testing.T, snapshot repoWikiSnapshot) {
	t.Helper()
	if !snapshot.Truncated {
		t.Fatal("dropped low-score file did not mark the snapshot truncated")
	}
	var sawMain, sawPad bool
	for _, file := range snapshot.Files {
		switch file.Path {
		case "main.go":
			sawMain = true
		case "aaa.txt":
			sawPad = true
		}
	}
	if !sawMain || sawPad {
		names := make([]string, 0, len(snapshot.Files))
		for _, file := range snapshot.Files {
			names = append(names, file.Path)
		}
		t.Fatalf("file window main=%v pad=%v files=%s", sawMain, sawPad, strings.Join(names, ","))
	}
}

func assertRepoWikiDirectoryCapKeptSiblingFile(t *testing.T, snapshot repoWikiSnapshot) {
	t.Helper()
	if !snapshot.Truncated {
		t.Fatal("dropped directory did not mark the snapshot truncated")
	}
	var sawReadme, sawMain, sawPad bool
	for _, file := range snapshot.Files {
		switch file.Path {
		case "README.md":
			sawReadme = true
		case "src/main.go":
			sawMain = true
		case "aaa/note.txt":
			sawPad = true
		}
	}
	if !sawReadme || !sawMain || sawPad {
		names := make([]string, 0, len(snapshot.Files))
		for _, file := range snapshot.Files {
			names = append(names, file.Path)
		}
		t.Fatalf("sibling file main=%v readme=%v pad=%v files=%s", sawMain, sawReadme, sawPad, strings.Join(names, ","))
	}
}

func assertRepoWikiRankedDirKeptSrc(t *testing.T, snapshot repoWikiSnapshot) {
	t.Helper()
	if !snapshot.Truncated {
		t.Fatal("lower-ranked directory was kept inside the walk window")
	}
	var sawMain, sawPad bool
	for _, file := range snapshot.Files {
		switch file.Path {
		case "src/main.go":
			sawMain = true
		case "aaa/note.txt":
			sawPad = true
		}
	}
	if !sawMain || sawPad {
		names := make([]string, 0, len(snapshot.Files))
		for _, file := range snapshot.Files {
			names = append(names, file.Path)
		}
		t.Fatalf("ranked window main=%v pad=%v files=%s", sawMain, sawPad, strings.Join(names, ","))
	}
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
	for i := 0; i < repoWikiMaxEntriesPerDir+5; i++ {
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
