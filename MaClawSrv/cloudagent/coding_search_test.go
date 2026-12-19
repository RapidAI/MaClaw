package cloudagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

func cloudSearchWrite(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCloudGrepSearchReturnsPathLineRows(t *testing.T) {
	root := t.TempDir()
	cloudSearchWrite(t, root, "a.txt", "alpha\nneedle here\nbeta\nneedle again\n")
	cloudSearchWrite(t, root, "sub/b.go", "package b // needle\n")

	rt := &Runtime{}
	out, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\"}")
	if failed {
		t.Fatalf("search failed: %s", out)
	}
	want := "a.txt:2: needle here\na.txt:4: needle again\nsub/b.go:1: package b // needle"
	if !strings.Contains(out, want) {
		t.Fatalf("unexpected rows:\n%s", out)
	}
	if empty, failed := rt.execGrepSearch(root, "{\"pattern\":\"absent-token\"}"); failed || empty != "没有匹配结果" {
		t.Fatalf("empty search = %q failed=%v", empty, failed)
	}
}

func TestCloudGrepSearchOptionsAndErrors(t *testing.T) {
	root := t.TempDir()
	cloudSearchWrite(t, root, "cfg.txt", "API_KEY=a.b\napi_key=A.B\n")

	rt := &Runtime{}
	lit, failed := rt.execGrepSearch(root, "{\"pattern\":\"a.b\",\"literal\":true}")
	if failed {
		t.Fatalf("literal search failed: %s", lit)
	}
	if !strings.Contains(lit, "cfg.txt:1: API_KEY=a.b") || strings.Contains(lit, "cfg.txt:2:") {
		t.Fatalf("literal rows wrong:\n%s", lit)
	}
	ci, failed := rt.execGrepSearch(root, "{\"pattern\":\"api_key\",\"ignore_case\":true}")
	if failed {
		t.Fatalf("ignore_case search failed: %s", ci)
	}
	if !strings.Contains(ci, "cfg.txt:1:") || !strings.Contains(ci, "cfg.txt:2:") {
		t.Fatalf("ignore_case rows wrong:\n%s", ci)
	}
	if out, failed := rt.execGrepSearch(root, "{\"pattern\":\"(\"}"); !failed || !strings.Contains(out, "不是合法的正则表达式") {
		t.Fatalf("invalid regex = %q failed=%v", out, failed)
	}
	if out, failed := rt.execGrepSearch(root, "{}"); !failed || !strings.Contains(out, "缺少 pattern") {
		t.Fatalf("missing pattern = %q failed=%v", out, failed)
	}
	if out, failed := rt.execGrepSearch(root, "{\"pattern\":\"a.b\",\"glob\":\"[\"}"); !failed || !strings.Contains(out, "glob 通配符不合法") {
		t.Fatalf("invalid glob = %q failed=%v", out, failed)
	}
	if out, failed := rt.execGrepSearch(root, "not json"); !failed || !strings.Contains(out, "参数无效") {
		t.Fatalf("bad args = %q failed=%v", out, failed)
	}
}

func TestCloudGrepSearchStaysInsideJailAndSkipsNoise(t *testing.T) {
	root := t.TempDir()
	cloudSearchWrite(t, root, "sub/real.txt", "needle real\n")
	cloudSearchWrite(t, root, "top.txt", "needle top\n")
	cloudSearchWrite(t, root, ".git/config", "needle git\n")
	cloudSearchWrite(t, root, "node_modules/pkg/index.js", "needle dep\n")
	cloudSearchWrite(t, root, ".venv/lib/x.py", "needle env\n")
	cloudSearchWrite(t, root, "bin.dat", "needle\x00binary\n")

	rt := &Runtime{}
	scoped, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"path\":\"sub\"}")
	if failed || !strings.Contains(scoped, "sub/real.txt:1: needle real") {
		t.Fatalf("scoped search = %q failed=%v", scoped, failed)
	}
	if strings.Contains(scoped, "top.txt") {
		t.Fatalf("path scope leaked:\n%s", scoped)
	}
	all, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\"}")
	if failed {
		t.Fatalf("root search failed: %s", all)
	}
	for _, want := range []string{"top.txt:1: needle top", "sub/real.txt:1: needle real"} {
		if !strings.Contains(all, want) {
			t.Fatalf("root search missing %q:\n%s", want, all)
		}
	}
	for _, denied := range []string{"git/config", "node_modules", ".venv", "bin.dat"} {
		if strings.Contains(all, denied) {
			t.Fatalf("root search must skip %q:\n%s", denied, all)
		}
	}
	if out, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"path\":\"../outside\"}"); !failed {
		t.Fatalf("escape path must fail, got %q", out)
	}
	if out, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"path\":\".git\"}"); !failed {
		t.Fatalf(".git path must fail, got %q", out)
	}
	if out, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"path\":\"missing.txt\"}"); !failed {
		t.Fatalf("missing path must fail, got %q", out)
	}
	if dotted, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"path\":\"./\"}"); failed || !strings.Contains(dotted, "top.txt:1: needle top") {
		t.Fatalf("dot-slash root path = %q failed=%v", dotted, failed)
	}
}

func TestCloudGrepSearchCapsResultsAndFiltersGlob(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString("needle line\n")
	}
	cloudSearchWrite(t, root, "many.txt", b.String())
	cloudSearchWrite(t, root, "only.go", "package p // needle\n")
	cloudSearchWrite(t, root, "skip.md", "needle\n")

	rt := &Runtime{}
	capped, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"max_results\":3}")
	if failed {
		t.Fatalf("capped search failed: %s", capped)
	}
	if got := strings.Count(capped, "many.txt:"); got != 3 {
		t.Fatalf("capped rows = %d:\n%s", got, capped)
	}
	if !strings.Contains(capped, "结果已截断") {
		t.Fatalf("cap must say truncated:\n%s", capped)
	}
	globbed, failed := rt.execGrepSearch(root, "{\"pattern\":\"needle\",\"glob\":\"*.go\"}")
	if failed {
		t.Fatalf("glob search failed: %s", globbed)
	}
	if !strings.Contains(globbed, "only.go:1:") || strings.Contains(globbed, "many.txt") || strings.Contains(globbed, "skip.md") {
		t.Fatalf("glob filter wrong:\n%s", globbed)
	}
}

func TestCloudSearchFilesFindsNamesByGlob(t *testing.T) {
	root := t.TempDir()
	cloudSearchWrite(t, root, "a.go", "package a\n")
	cloudSearchWrite(t, root, "sub/b.go", "package b\n")
	cloudSearchWrite(t, root, "docs/readme.md", "# readme\n")
	cloudSearchWrite(t, root, "node_modules/pkg/x.go", "package x\n")
	cloudSearchWrite(t, root, ".git/foo.go", "package foo\n")

	rt := &Runtime{}
	all, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.go\"}")
	if failed {
		t.Fatalf("name search failed: %s", all)
	}
	if all != "a.go\nsub/b.go" {
		t.Fatalf("name rows = %q", all)
	}
	if empty, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.rs\"}"); failed || empty != "没有匹配结果" {
		t.Fatalf("empty name search = %q failed=%v", empty, failed)
	}
	scoped, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.go\",\"path\":\"sub\"}")
	if failed || scoped != "sub/b.go" {
		t.Fatalf("scoped name search = %q failed=%v", scoped, failed)
	}
	capped, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.go\",\"max_results\":1}")
	if failed || capped != "a.go\n…（结果已截断，仅显示前 1 个文件）" {
		t.Fatalf("capped name search = %q failed=%v", capped, failed)
	}
	if out, failed := rt.execSearchFiles(root, "{}"); !failed || !strings.Contains(out, "缺少 pattern") {
		t.Fatalf("missing name pattern = %q failed=%v", out, failed)
	}
	if out, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.go\",\"path\":\"../outside\"}"); !failed {
		t.Fatalf("escape path must fail, got %q", out)
	}
	if out, failed := rt.execSearchFiles(root, "{\"pattern\":\"*.go\",\"path\":\".git\"}"); !failed {
		t.Fatalf(".git path must fail, got %q", out)
	}
	if out, failed := rt.execSearchFiles(root, "{\"pattern\":\"[\"}"); !failed || !strings.Contains(out, "不是合法的通配符") {
		t.Fatalf("invalid name pattern = %q failed=%v", out, failed)
	}
}

func TestCloudSearchToolsAreReadOnlyChildSurface(t *testing.T) {
	explorer, err := cloudChildRolePolicy(codingagent.RoleExplorer)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"grep_search", "search_files"} {
		if !explorer.Allows(name) {
			t.Fatalf("explorer must be able to use %s", name)
		}
	}
	reviewer, err := cloudChildRolePolicy(codingagent.RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"grep_search", "search_files"} {
		if !reviewer.Allows(name) {
			t.Fatalf("reviewer must be able to use %s", name)
		}
	}
	host := &agentHost{coding: true, policy: explorer}
	names := map[string]bool{}
	for _, tool := range host.BuildTools("") {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	for _, want := range []string{"grep_search", "search_files"} {
		if !names[want] {
			t.Fatalf("a child must see %s", want)
		}
	}
	for _, denied := range []string{"write_file", "bash"} {
		if names[denied] {
			t.Fatalf("explorer must not see %s", denied)
		}
	}
	root := t.TempDir()
	cloudSearchWrite(t, root, "x.txt", "needle here\n")
	run := &agentHost{rt: &Runtime{}, root: root, coding: true, policy: explorer}
	if out, failed := run.runTool("grep_search", "{\"pattern\":\"needle\"}"); failed || !strings.Contains(out, "x.txt:1: needle here") {
		t.Fatalf("runTool grep_search = %q failed=%v", out, failed)
	}
	if out, failed := run.runTool("search_files", "{\"pattern\":\"*.txt\"}"); failed || out != "x.txt" {
		t.Fatalf("runTool search_files = %q failed=%v", out, failed)
	}
	for _, name := range []string{"grep_search", "search_files"} {
		if _, denied := run.denyChildTool(name, "{\"pattern\":\"x\"}"); denied {
			t.Fatalf("%s must pass the read-only execution gate", name)
		}
	}
}
