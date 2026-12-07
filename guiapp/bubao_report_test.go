package guiapp

import (
	"strings"
	"testing"
)

// 布宝的任务完成报告：结论、完整回答、产出物。
//
// 这几件事各自有边界，测试把它们钉住：完整回答必须是任务最后那一条
// 自己的回复（不是视图里的短摘要），产出物必须来自这一轮真正交付的
// 文件，结论必须是一段人话而不是 Markdown。

func TestBubaoReportBodyTakesTheCompleteAnswer(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "把周报整理出来"},
		{Role: "assistant", Content: "我先看看数据目录。"},
		{Role: "assistant", Content: "周报已经写好，放在 D:\\out\\report.docx。"},
	}
	view := mcpTaskView{Text: "短摘要"}
	body := bubaoReportBody(items, view)
	if body != "周报已经写好，放在 D:\\out\\report.docx。" {
		t.Fatalf("body = %q, want the last assistant answer", body)
	}
}

func TestBubaoReportBodyFallsBackToTheView(t *testing.T) {
	view := mcpTaskView{Text: "任务视图里的结果"}
	if body := bubaoReportBody(nil, view); body != "任务视图里的结果" {
		t.Fatalf("body = %q, want the view text", body)
	}
}

func TestBubaoReportBodySkipsTheUserRows(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "用户说的话不是任务的结果"},
	}
	if body := bubaoReportBody(items, mcpTaskView{}); body != "" {
		t.Fatalf("body = %q, want empty", body)
	}
}

func TestBubaoReportAttachmentsListsDeliveredFiles(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/report.pdf", "D:/out/report.pdf"}},
		{Role: "assistant", LocalFilePaths: []string{"D:\\out\\notes.md"}},
		{Role: "user", LocalFilePaths: []string{"D:/out/not-delivered.txt"}},
	}
	got := bubaoReportAttachments(items, false)
	if len(got) != 2 {
		t.Fatalf("attachments = %#v, want two files", got)
	}
	if got[0]["name"] != "report.pdf" {
		t.Fatalf("first name = %v, want report.pdf", got[0]["name"])
	}
	if got[1]["name"] != "notes.md" {
		t.Fatalf("second name = %v, want notes.md", got[1]["name"])
	}
	if _, marked := got[0]["remote"]; marked {
		t.Fatalf("a local file must not be marked remote: %#v", got[0])
	}
}

func TestBubaoReportAttachmentsMarksRemoteFiles(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/report.pdf"}},
	}
	got := bubaoReportAttachments(items, true)
	if len(got) != 1 {
		t.Fatalf("attachments = %#v, want one file", got)
	}
	if got[0]["remote"] != true {
		t.Fatalf("a remote file must be marked: %#v", got[0])
	}
}

func TestSanitizeBubaoReportConclusionKeepsTheWords(t *testing.T) {
	got := sanitizeBubaoReportConclusion("布宝：周报已经写好，放在 D:\\out\\report.docx。")
	if got != "周报已经写好，放在 D:\\out\\report.docx。" {
		t.Fatalf("conclusion = %q", got)
	}
}

func TestSanitizeBubaoReportConclusionRejectsMarkdown(t *testing.T) {
	if got := sanitizeBubaoReportConclusion("# 周报\n\n正文"); got != "" {
		t.Fatalf("conclusion = %q, want empty for a heading", got)
	}
	if got := sanitizeBubaoReportConclusion("正文\n\x60\x60\x60\n代码\n\x60\x60\x60"); got != "" {
		t.Fatalf("conclusion = %q, want empty for a code fence", got)
	}
}

func TestSanitizeBubaoReportConclusionFixesTheRetiredWord(t *testing.T) {
	got := sanitizeBubaoReportConclusion("这个事项已经处理完了。")
	if strings.Contains(got, "事项") {
		t.Fatalf("conclusion = %q, must not say 事项", got)
	}
	if !strings.Contains(got, "任务") {
		t.Fatalf("conclusion = %q, want 任务", got)
	}
}

func TestBubaoReportLanguageReadsTheTaskWords(t *testing.T) {
	if got := bubaoReportLanguage("帮我把周报整理出来", "en"); got != "zh-Hans" {
		t.Fatalf("language = %q, want zh-Hans", got)
	}
	if got := bubaoReportLanguage("幫我把週報整理出來", "en"); got != "zh-Hant" {
		t.Fatalf("language = %q, want zh-Hant", got)
	}
	if got := bubaoReportLanguage("write the weekly report", "en"); got != "en" {
		t.Fatalf("language = %q, want en", got)
	}
	if got := bubaoReportLanguage("write the weekly report", "zh"); got != "zh-Hans" {
		t.Fatalf("language = %q, want zh-Hans from the app setting", got)
	}
}
