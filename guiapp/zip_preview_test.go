package guiapp

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeZipPreviewTestArchive(t *testing.T, entries map[string]string) string {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "sample.zip")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := io.WriteString(entry, content); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}
	return archivePath
}

func zipPreviewEntryNames(entries []CodingWorkbenchDirectoryEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name
		if entry.IsDir {
			name += "/"
		}
		names = append(names, name)
	}
	return names
}

func TestGetZipPreviewDirectoryListsImplicitDirectories(t *testing.T) {
	archivePath := writeZipPreviewTestArchive(t, map[string]string{
		"docs/sub/a.txt":      "a",
		"docs/readme.txt":     "readme",
		"root.txt":            "root",
		"empty/":              "",
		"../escape.txt":       "bad",
		"/absolute.txt":       "bad",
		"C:/windows/path.txt": "bad",
	})
	app := &App{}
	root, err := app.GetZipPreviewDirectory(archivePath, "")
	if err != nil {
		t.Fatalf("list zip root: %v", err)
	}
	if got, want := strings.Join(zipPreviewEntryNames(root.Entries), ","), "docs/,empty/,root.txt"; got != want {
		t.Fatalf("root entries = %q, want %q", got, want)
	}
	if root.Path != "" || root.Truncated {
		t.Fatalf("root response = %+v", root)
	}

	docs, err := app.GetZipPreviewDirectory(archivePath, "docs")
	if err != nil {
		t.Fatalf("list docs: %v", err)
	}
	if got, want := strings.Join(zipPreviewEntryNames(docs.Entries), ","), "sub/,readme.txt"; got != want {
		t.Fatalf("docs entries = %q, want %q", got, want)
	}
	if docs.Entries[1].Path != "docs/readme.txt" {
		t.Fatalf("nested path = %q", docs.Entries[1].Path)
	}

	sub, err := app.GetZipPreviewDirectory(archivePath, "docs/sub")
	if err != nil {
		t.Fatalf("list docs/sub: %v", err)
	}
	if got, want := strings.Join(zipPreviewEntryNames(sub.Entries), ","), "a.txt"; got != want {
		t.Fatalf("docs/sub entries = %q, want %q", got, want)
	}

	empty, err := app.GetZipPreviewDirectory(archivePath, "empty")
	if err != nil {
		t.Fatalf("list empty dir: %v", err)
	}
	if len(empty.Entries) != 0 {
		t.Fatalf("empty dir entries = %+v", empty.Entries)
	}
}

func TestGetZipPreviewDirectoryRejectsUnsafeAndMissingPaths(t *testing.T) {
	archivePath := writeZipPreviewTestArchive(t, map[string]string{
		"docs/readme.txt": "readme",
	})
	app := &App{}
	for _, inner := range []string{"../outside", "/absolute", "C:/drive", "docs/../../outside"} {
		if _, err := app.GetZipPreviewDirectory(archivePath, inner); err == nil || !strings.Contains(err.Error(), "ZIP 内路径无效") {
			t.Fatalf("inner path %q error = %v, want invalid path", inner, err)
		}
	}
	if _, err := app.GetZipPreviewDirectory(archivePath, "missing"); err == nil || !strings.Contains(err.Error(), "ZIP 目录不存在") {
		t.Fatalf("missing directory error = %v", err)
	}
	if _, err := app.GetZipPreviewDirectory(archivePath, "docs/readme.txt"); err == nil || !strings.Contains(err.Error(), "ZIP 目录不存在") {
		t.Fatalf("file as directory error = %v", err)
	}
	if _, err := app.GetZipPreviewDirectory(filepath.Join(t.TempDir(), "missing.zip"), ""); err == nil || !strings.Contains(err.Error(), "文件不存在") {
		t.Fatalf("missing archive error = %v", err)
	}
	notZip := filepath.Join(t.TempDir(), "not.zip")
	if err := os.WriteFile(notZip, []byte("not a zip"), 0o600); err != nil {
		t.Fatalf("write invalid archive: %v", err)
	}
	if _, err := app.GetZipPreviewDirectory(notZip, ""); err == nil || !strings.Contains(err.Error(), "不是有效的 ZIP 文件") {
		t.Fatalf("invalid archive error = %v", err)
	}
	if _, err := app.GetZipPreviewDirectory(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "不是文件") {
		t.Fatalf("directory archive error = %v", err)
	}
}

func TestGetZipPreviewDirectoryTruncatesLargeFolders(t *testing.T) {
	entries := make(map[string]string, codingWorkbenchBrowserMaxEntries+1)
	for index := 0; index <= codingWorkbenchBrowserMaxEntries; index++ {
		entries[fmt.Sprintf("many/file-%04d.txt", index)] = ""
	}
	archivePath := writeZipPreviewTestArchive(t, entries)
	listed, err := (&App{}).GetZipPreviewDirectory(archivePath, "many")
	if err != nil {
		t.Fatalf("list truncated folder: %v", err)
	}
	if len(listed.Entries) != codingWorkbenchBrowserMaxEntries || !listed.Truncated {
		t.Fatalf("entries=%d truncated=%v, want %d and true", len(listed.Entries), listed.Truncated, codingWorkbenchBrowserMaxEntries)
	}
}

func TestCleanZipPreviewEntryPath(t *testing.T) {
	cases := map[string]string{
		"docs//readme.txt": "docs/readme.txt",
		"./a.txt":          "a.txt",
		"a/./b.txt":        "a/b.txt",
		"dir/":             "dir",
		"docs\\sub\\a.txt": "docs/sub/a.txt",
	}
	for raw, want := range cases {
		got, ok := cleanZipPreviewEntryPath(raw)
		if !ok || got != want {
			t.Fatalf("cleanZipPreviewEntryPath(%q) = %q, %v; want %q, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", ".", "..", "../x", "a/../b", "/abs", "C:/drive", "a:b.txt"} {
		if got, ok := cleanZipPreviewEntryPath(raw); ok {
			t.Fatalf("cleanZipPreviewEntryPath(%q) = %q, true; want false", raw, got)
		}
	}
}

func TestDecodeZipPreviewEntryNameGBK(t *testing.T) {
	file := &zip.File{FileHeader: zip.FileHeader{Name: string([]byte{0xD6, 0xD0, 0xCE, 0xC4})}}
	if got := decodeZipPreviewEntryName(file); got != "中文" {
		t.Fatalf("decoded GBK name = %q, want 中文", got)
	}
	if got := decodeZipPreviewEntryName(&zip.File{FileHeader: zip.FileHeader{Name: "笔记.txt"}}); got != "笔记.txt" {
		t.Fatalf("UTF-8 name = %q", got)
	}
}

func TestPreviewTaskResultFileRecognizesZip(t *testing.T) {
	archivePath := writeZipPreviewTestArchive(t, map[string]string{"a.txt": "a"})
	preview, err := (*App)(nil).PreviewTaskResultFile(archivePath)
	if err != nil {
		t.Fatalf("preview zip: %v", err)
	}
	if preview.Kind != "zip" || preview.Language != "zip" {
		t.Fatalf("preview = %+v, want zip kind/language", preview)
	}
}
