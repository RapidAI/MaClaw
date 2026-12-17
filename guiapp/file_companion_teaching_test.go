package guiapp

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileCompanionTeachingOutgoingKeepsVisibleTextAndDropsDraft(t *testing.T) {
	start := 3
	path := filepath.Join(t.TempDir(), "book.pdf")
	prompt, turn, selection, prefer := fileCompanionOutgoing(path, FileCompanionTurnRequest{
		Purpose:        fileCompanionPurposeQuizMidterm,
		Text:           "生成期中测试题\n范围：前半本（约前 50%）；题量：10 题；难度：标准",
		Selection:      "秘密选区",
		SelectionStart: &start,
	})
	if selection != "" || prefer != -1 {
		t.Fatalf("teaching selection = %q prefer = %d", selection, prefer)
	}
	if strings.Contains(turn, "秘密选区") {
		t.Fatal("teaching turn kept the selection")
	}
	if !strings.Contains(prompt, "已生成期中测试题") || !strings.Contains(prompt, "不要使用工具") {
		t.Fatalf("teaching prompt = %q", prompt)
	}
	if !strings.Contains(turn, fileCompanionQuizMidtermMarker) {
		t.Fatal("midterm marker missing")
	}
	if !strings.Contains(turn, "只覆盖前半本") || !strings.Contains(turn, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("midterm instruction missing:\n%s", turn)
	}
	visible := fileCompanionVisibleUserText(turn)
	if visible != "生成期中测试题\n范围：前半本（约前 50%）；题量：10 题；难度：标准" {
		t.Fatalf("visible = %q", visible)
	}
	if got := fileCompanionResultKindFromUserText(turn); got != "quiz-midterm" {
		t.Fatalf("kind = %q", got)
	}
}

func TestFileCompanionSplitQuizMarkdownSeparatesAnswers(t *testing.T) {
	markdown := "# 期中测试题\n\n## 一、选择题\n1. 题干\n\n" + fileCompanionQuizAnswerSeparator + "\n\n## 参考答案与解析\n1. A\n"
	student, full := fileCompanionSplitQuizMarkdown(markdown)
	if strings.Contains(student, "参考答案") || strings.Contains(student, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("student paper leaked answers: %q", student)
	}
	if !strings.Contains(full, "参考答案与解析") || strings.Contains(full, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("full paper = %q", full)
	}
	if !strings.Contains(full, "---") {
		t.Fatalf("full paper lost the visible answer divider: %q", full)
	}
	if !strings.Contains(student, "一、选择题") {
		t.Fatalf("student paper lost questions: %q", student)
	}
	noMarkerStudent, _ := fileCompanionSplitQuizMarkdown("# 章节测试题\n\n1. 题干\n\n## 参考答案与解析\n1. A\n")
	if strings.Contains(noMarkerStudent, "参考答案") {
		t.Fatalf("heading fallback leaked answers: %q", noMarkerStudent)
	}
}

func TestFileCompanionTeachingPDFsProduceStudentAndAnswerFiles(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	source := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	markdown := "# 期中测试题\n\n1. 第一题\n\n" + fileCompanionQuizAnswerSeparator + "\n\n## 参考答案与解析\n1. A\n"
	primary, extra, err := app.fileCompanionWriteTeachingPDFs(source, "sess-teaching", "req-teaching", "quiz-midterm", markdown)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(primary, "期中测试题-完整版.pdf") {
		t.Fatalf("primary = %q", primary)
	}
	if len(extra) != 1 || !strings.Contains(extra[0].Path, "期中测试题-学生卷.pdf") {
		t.Fatalf("extra = %+v", extra)
	}
	for _, path := range []string{primary, extra[0].Path} {
		raw, readErr := os.ReadFile(path)
		if readErr != nil || !strings.HasPrefix(string(raw), "%PDF") {
			t.Fatalf("not a pdf: %s err=%v", path, readErr)
		}
	}
	latest, err := os.ReadFile(filepath.Join(app.GetDataDir(), "file-companion", "results", "sess-teaching", "latest-quiz-midterm.txt"))
	if err != nil || strings.TrimSpace(string(latest)) != primary {
		t.Fatalf("latest = %q err=%v", latest, err)
	}
}

// A handout that embeds one of the document's own drawings must produce a PDF
// that actually carries the image, not a broken-image placeholder.
func TestFileCompanionHandoutEmbedsFigureInPDF(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	source := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 1x1 PNG.
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	figPath := filepath.Join(dir, "fig1.png")
	if err := os.WriteFile(figPath, png, 0o644); err != nil {
		t.Fatal(err)
	}
	markdown := "# 讲义\n\n## 逐节精讲\n\n![图1](" + filepath.ToSlash(figPath) + ")\n\n图1 展示了整体架构。\n"
	primary, _, err := app.fileCompanionWriteTeachingPDFs(source, "sess-figure", "req-figure", "handout", markdown)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(primary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "%PDF") {
		t.Fatalf("not a pdf: %q", primary)
	}
	if !bytes.Contains(raw, []byte("/Image")) && !bytes.Contains(raw, []byte("/XObject")) {
		t.Fatalf("pdf carries no image object: %q", primary)
	}
}

func TestFileCompanionExportSnippetWritesMarkdownAndRefusesSource(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	source := filepath.Join(dir, "a.md")
	if err := os.WriteFile(source, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(source); err != nil {
		t.Fatal(err)
	}
	prev := fileCompanionSaveSnippetDialog
	fileCompanionSaveSnippetDialog = func(_ *App, _, _, _, _ string) (string, error) {
		return filepath.Join(dir, "snippet"), nil
	}
	t.Cleanup(func() { fileCompanionSaveSnippetDialog = prev })
	dest, err := app.FileCompanionExportSnippet(source, "$$x^2$$", "md")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(dest) != ".md" {
		t.Fatalf("dest = %q", dest)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "$$x^2$$" {
		t.Fatalf("snippet = %q err=%v", raw, err)
	}
	if _, err := app.FileCompanionExportSnippet(source, "data", "tex"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionExportSnippet(source, "   ", "md"); err == nil {
		t.Fatal("empty snippet accepted")
	}
}

func TestFileCompanionExportPaperMarkdownAndTeX(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	source := filepath.Join(dir, "paper.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(source)
	if err != nil {
		t.Fatal(err)
	}
	grant, canonical, err := app.fileCompanionGrant(source)
	if err != nil {
		t.Fatal(err)
	}
	_ = grant
	pdf, err := app.fileCompanionWritePaperPDF(canonical, doc.SessionID, "req-paper", "## 方法原理\n正文 $x^2$")
	if err != nil {
		t.Fatal(err)
	}
	prevSnippet := fileCompanionSaveSnippetDialog
	prevTeX := fileCompanionSaveTeXDialog
	fileCompanionSaveSnippetDialog = func(_ *App, _, _, _, _ string) (string, error) {
		return filepath.Join(dir, "paper-md"), nil
	}
	fileCompanionSaveTeXDialog = func(_ *App, _ string) (string, error) {
		return filepath.Join(dir, "paper-tex"), nil
	}
	t.Cleanup(func() {
		fileCompanionSaveSnippetDialog = prevSnippet
		fileCompanionSaveTeXDialog = prevTeX
	})
	mdPath, err := app.FileCompanionExportPaper(pdf, "markdown")
	if err != nil {
		t.Fatal(err)
	}
	mdRaw, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(mdRaw), "方法原理") {
		t.Fatalf("md export = %q err=%v", mdRaw, err)
	}
	texPath, err := app.FileCompanionExportPaper(pdf, "latex")
	if err != nil {
		t.Fatal(err)
	}
	texRaw, err := os.ReadFile(texPath)
	if err != nil || !strings.Contains(string(texRaw), "\\documentclass{ctexart}") {
		t.Fatalf("tex export missing document head: %v", err)
	}
}
