package guiapp

import (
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
