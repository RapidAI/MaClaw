package guiapp

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloudAgentPreviewCacheNameFollowsContent(t *testing.T) {
	first := cloudAgentPreviewCacheName("docs/report.pdf", "report.pdf", []byte("%PDF-1"))
	second := cloudAgentPreviewCacheName("docs/report.pdf", "report.pdf", []byte("%PDF-2"))
	same := cloudAgentPreviewCacheName("docs/report.pdf", "report.pdf", []byte("%PDF-1"))
	other := cloudAgentPreviewCacheName("other/report.pdf", "report.pdf", []byte("%PDF-1"))
	if first == second {
		t.Fatalf("changed bytes reused %s", first)
	}
	if first != same {
		t.Fatalf("identical bytes changed name: %s vs %s", first, same)
	}
	if first == other {
		t.Fatalf("different paths collided: %s", first)
	}
	if strings.ContainsAny(first, `/\`) {
		t.Fatalf("name has a separator: %s", first)
	}
}

func TestCloudAgentWorkspaceArchiveStem(t *testing.T) {
	if got := cloudAgentWorkspaceArchiveStem("workspace", ""); got != "workspace" {
		t.Fatalf("blank = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", "  "); got != "workspace" {
		t.Fatalf("space = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", "俄罗斯方块"); got != "俄罗斯方块" {
		t.Fatalf("title = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", "notes.tar.gz"); got != "notes" {
		t.Fatalf("suffix = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", "Notes.TAR.GZ"); got != "Notes" {
		t.Fatalf("case = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", "a.tar.gz.tar.gz"); got != "a" {
		t.Fatalf("double = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", ".tar.gz"); got != "workspace" {
		t.Fatalf("only suffix = %q", got)
	}
	if got := cloudAgentWorkspaceArchiveStem("workspace", `bad/name:.tar.gz`); got != "bad_name_" {
		t.Fatalf("sanitized = %q", got)
	}
}

func TestReplaceCloudAgentDownloadFile(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, "download.tmp")
	dest := filepath.Join(dir, "archive.tar.gz")
	if err := os.WriteFile(temp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceCloudAgentDownloadFile(temp, dest); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "new" {
		t.Fatalf("replaced=%q err=%v", raw, err)
	}
}

func TestReplaceCloudAgentDownloadFilePreservesDirectory(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, "download.tmp")
	dest := filepath.Join(dir, "target")
	if err := os.WriteFile(temp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := replaceCloudAgentDownloadFile(temp, dest); err == nil {
		t.Fatal("replacing a directory unexpectedly succeeded")
	}
	info, err := os.Stat(dest)
	if err != nil || !info.IsDir() {
		t.Fatalf("destination directory was removed: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(temp); err != nil {
		t.Fatalf("temporary download was removed: %v", err)
	}
}

func TestWriteCloudAgentDownloadFileCleansTempOnFailure(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "target")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCloudAgentDownloadFile(dest, []byte("new")); err == nil {
		t.Fatal("writing over a directory unexpectedly succeeded")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "target" || !entries[0].IsDir() {
		t.Fatalf("temporary download was not cleaned: %v", entries)
	}
}

func TestMaterializeCloudAgentPreviewFileRejectsSourceFiles(t *testing.T) {
	app := &App{}
	id := "cag_" + strings.Repeat("a", 32)
	if _, err := app.MaterializeCloudAgentPreviewFile("cloud-agent:"+id, "main.cpp"); err == nil || !strings.Contains(err.Error(), "binary files cannot be previewed") {
		t.Fatalf("source file: %v", err)
	}
	if _, err := app.MaterializeCloudAgentPreviewFile("cloud-agent:"+id, "notes.doc"); err == nil || !strings.Contains(err.Error(), "binary files cannot be previewed") {
		t.Fatalf("legacy doc: %v", err)
	}
	if _, err := app.MaterializeCloudAgentPreviewFile(`D:\proj`, "a.pdf"); err == nil || !strings.Contains(err.Error(), "project path is required") {
		t.Fatalf("non-cloud: %v", err)
	}
	if _, err := app.MaterializeCloudAgentPreviewFile("cloud-agent:inst-1", "a.pdf"); err == nil || !strings.Contains(err.Error(), "project path is required") {
		t.Fatalf("short id: %v", err)
	}
}

func TestFetchCloudAgentVisualPreview(t *testing.T) {
	const tiny = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	rawPNG, err := base64.StdEncoding.DecodeString(tiny)
	if err != nil || !cloudAgentVisualPreviewPNG(rawPNG) {
		t.Fatalf("tiny png: %v", err)
	}
	instance := "cag_" + strings.Repeat("b", 32)
	const previewID = "0123456789abcdef"
	calls := 0
	cloudAgentOpOverride = func(_ *App, instanceID, op string, body map[string]any) (string, error) {
		calls++
		if instanceID != instance || op != "cloud_visual_preview" || body["preview_id"] != previewID {
			t.Fatalf("call %s %s %#v", instanceID, op, body)
		}
		return `{"mime":"image/png","data_base64":"` + tiny + `"}`, nil
	}
	t.Cleanup(func() { cloudAgentOpOverride = nil })
	app := &App{}
	path, err := app.FetchCloudAgentVisualPreview("cloud-agent:"+instance, previewID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(rawPNG) {
		t.Fatalf("saved=%d err=%v path=%s", len(got), err, path)
	}
	if !strings.Contains(path, "visual-"+previewID+".png") {
		t.Fatalf("path = %s", path)
	}
	before := calls
	if _, err := app.FetchCloudAgentVisualPreview("cloud-agent:"+instance, "not-an-id"); err == nil || calls != before {
		t.Fatalf("bad id err=%v calls=%d", err, calls)
	}
	if _, err := app.FetchCloudAgentVisualPreview("cloud-agent:inst-1", previewID); err == nil || calls != before {
		t.Fatalf("short instance err=%v calls=%d", err, calls)
	}
}
