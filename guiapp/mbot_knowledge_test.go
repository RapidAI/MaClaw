package guiapp

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectMBotKnowledgeTreeKeepsDocumentsAndPictures(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "note.md"), "# 说明\n")
	mustWrite(t, filepath.Join(root, "nested", "sheet.csv"), "a,b\n")
	mustWrite(t, filepath.Join(root, "photo.png"), "png")
	mustWrite(t, filepath.Join(root, "node_modules", "lib", "readme.md"), "skip")
	mustWrite(t, filepath.Join(root, ".git", "config"), "skip")
	mustWrite(t, filepath.Join(root, "draft.md.tmp"), "skip")
	mustWrite(t, filepath.Join(root, "empty.txt"), "")

	docs, images, notes, err := collectMBotKnowledgeTree(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(docs, ",") != strings.Join([]string{filepath.Join("nested", "sheet.csv"), "note.md"}, ",") && !sameSet(docs, []string{"note.md", filepath.Join("nested", "sheet.csv")}) {
		t.Fatalf("docs = %#v", docs)
	}
	if !sameSet(images, []string{"photo.png"}) {
		t.Fatalf("images = %#v notes = %#v", images, notes)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "empty.txt") {
		t.Fatalf("empty file should be named in notes, got %q", joined)
	}
	for _, path := range append(append([]string{}, docs...), images...) {
		if strings.Contains(path, "node_modules") || strings.Contains(path, ".git") || strings.HasSuffix(path, ".tmp") {
			t.Fatalf("skipped path leaked into the import set: %s", path)
		}
	}
}

func TestZipMBotKnowledgeStaysInsideTheFolder(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "docs", "a.md"), "hello")
	packed, err := zipMBotKnowledge(root, []string{filepath.Join("docs", "a.md")})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
	if err != nil {
		t.Fatal(err)
	}
	if len(reader.File) != 1 || reader.File[0].Name != "docs/a.md" {
		t.Fatalf("zip entries = %#v", reader.File[0].Name)
	}
	if _, err := zipMBotKnowledge(root, []string{filepath.Join("..", "outside.md")}); err == nil {
		t.Fatal("a path outside the folder was packed")
	}
}

func TestBatchMBotKnowledgeSplitsOnCountAndSize(t *testing.T) {
	root := t.TempDir()
	var rels []string
	for i := 0; i < 3; i++ {
		name := string(rune('a'+i)) + ".txt"
		mustWrite(t, filepath.Join(root, name), strings.Repeat("x", 30))
		rels = append(rels, name)
	}
	oldFiles, oldBytes := mbotKnowledgeBatchFiles, mbotKnowledgeBatchBytes
	mbotKnowledgeBatchFiles = 2
	mbotKnowledgeBatchBytes = 50
	t.Cleanup(func() {
		mbotKnowledgeBatchFiles = oldFiles
		mbotKnowledgeBatchBytes = oldBytes
	})
	batches := batchMBotKnowledge(root, rels)
	if len(batches) < 2 {
		t.Fatalf("expected a split, got %#v", batches)
	}
	total := 0
	for _, batch := range batches {
		if len(batch) > 2 {
			t.Fatalf("batch longer than the cap: %#v", batch)
		}
		total += len(batch)
	}
	if total != 3 {
		t.Fatalf("lost a file: %#v", batches)
	}
}

func TestClassifyMBotKnowledgePathsSeparatesPictures(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "paper.pdf")
	img := filepath.Join(dir, "shot.jpg")
	mustWrite(t, doc, "%PDF")
	mustWrite(t, img, "jpg")
	docs, images, notes := classifyMBotKnowledgePaths([]string{doc, img, filepath.Join(dir, "nope.exe")})
	if len(docs) != 1 || docs[0] != doc {
		t.Fatalf("docs = %#v", docs)
	}
	if len(images) != 1 || images[0] != img {
		t.Fatalf("images = %#v", images)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "nope.exe") {
		t.Fatalf("notes = %#v", notes)
	}
}

func TestDecodeMBotKnowledgeLibraryReadsTheEnvelope(t *testing.T) {
	body := []byte(`{"sources":[{"id":"s1","title":"周报","kind":"text","status":"ready","updated_at":"2026-12-11T01:02:03Z"}],"truncated":true,"total":4}`)
	lib, err := decodeMBotKnowledgeLibrary(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.Sources) != 1 || lib.Sources[0].ID != "s1" || lib.Sources[0].Title != "周报" || lib.Sources[0].Kind != "text" {
		t.Fatalf("sources = %#v", lib.Sources)
	}
	if !lib.Truncated || lib.Total != 4 {
		t.Fatalf("truncated=%v total=%d", lib.Truncated, lib.Total)
	}
	if lib.Sources[0].UpdatedAt != "2026-12-11T01:02:03Z" {
		t.Fatalf("updated = %q", lib.Sources[0].UpdatedAt)
	}
	// A response that omits total still reports how many rows came back.
	omitted, err := decodeMBotKnowledgeLibrary([]byte(`{"sources":[{"id":"s2","title":"纪要","updated_at":"2026-12-11T01:02:03Z"}]}`))
	if err != nil || omitted.Total != 1 || len(omitted.Sources) != 1 {
		t.Fatalf("omitted total: %+v (%v)", omitted, err)
	}
	// Hub returns an object. A bare array must not decode as an empty library.
	if _, err := decodeMBotKnowledgeLibrary([]byte(`[{"id":"s1","title":"周报"}]`)); err == nil {
		t.Fatal("a bare array is not the library envelope")
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]int{}
	for _, item := range got {
		seen[item]++
	}
	for _, item := range want {
		seen[item]--
		if seen[item] < 0 {
			return false
		}
	}
	return true
}
