package main

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopFoldLongReportToFileLeavesShortReportInline(t *testing.T) {
	msg := &agentservice.Message{
		Content:  "简短报告：准确率 95.3%，已达标。",
		Metadata: map[string]string{"send_to_user": "简短报告：准确率 95.3%，已达标。"},
	}
	if desktopFoldLongReportToFile(msg) {
		t.Fatalf("short report should not be folded to file")
	}
	if len(msg.Attachments) != 0 {
		t.Fatalf("expected no attachments for short report, got %d", len(msg.Attachments))
	}
}

func TestDesktopFoldLongReportToFileAttachesFullMarkdownAndCleanSummary(t *testing.T) {
	var b strings.Builder
	b.WriteString("# 有害信息分类优化方案\n\n")
	b.WriteString("## 一、现状诊断\n\n")
	b.WriteString(strings.Repeat("这是一段详细的实验分析与数据分布说明，用于验证长报告不会在聊天框中被硬截断。", 90))
	b.WriteString("\n\n## 二、方案对比\n\n")
	b.WriteString("| 优先级 | 方案 | 预期收益 |\n|---|---|---|\n")
	for i := 0; i < 40; i++ {
		b.WriteString("| P1 | 换中文大底座并调整上下文长度与训练超参数 | +1.5pp |\n")
	}
	b.WriteString("\n## 三、结论\n\n**决定：继续，先做 P0 再做 P1。**\n")
	full := strings.TrimSpace(b.String())

	msg := &agentservice.Message{
		Content:  full,
		Metadata: map[string]string{"send_to_user": full, "send_to_user_kind": "report"},
	}
	if !desktopFoldLongReportToFile(msg) {
		t.Fatalf("expected long report (%d runes) to be folded to file", len([]rune(full)))
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("expected 1 attachment, got %d", len(msg.Attachments))
	}
	att := msg.Attachments[0]
	if att.FileName != "有害信息分类优化方案.md" {
		t.Fatalf("unexpected filename: %q", att.FileName)
	}
	decoded, err := base64.StdEncoding.DecodeString(att.Data)
	if err != nil {
		t.Fatalf("decode attachment: %v", err)
	}
	if string(decoded) != full {
		t.Fatalf("attachment content mismatch: got %d bytes, want %d bytes", len(decoded), len(full))
	}
	if len([]rune(msg.Content)) > 2600 {
		t.Fatalf("summary too long: %d runes", len([]rune(msg.Content)))
	}
	if !strings.Contains(msg.Content, "有害信息分类优化方案.md") {
		t.Fatalf("summary does not mention attachment filename: %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != msg.Content {
		t.Fatalf("send_to_user does not match summary")
	}

	// Idempotent on second call.
	if desktopFoldLongReportToFile(msg) {
		t.Fatalf("second call should be a no-op")
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("second call duplicated attachment: %d", len(msg.Attachments))
	}
	if att.Delivery != "" {
		t.Fatalf("auto-folded attachment must not set Delivery=%q", att.Delivery)
	}
}

func TestDesktopFoldLongReportToFileEdgeCases(t *testing.T) {
	// 1. ask_user messages are never folded into attachments.
	askMsg := &agentservice.Message{
		Content:  strings.Repeat("这是一个需要确认的选项说明。", 400),
		Metadata: map[string]string{"response_source": "ask_user"},
	}
	if desktopFoldLongReportToFile(askMsg) {
		t.Fatalf("ask_user message should not be folded to file")
	}

	// 2. Single giant line still yields a non-empty summary clipped cleanly.
	singleLine := strings.Repeat("这是一句完整的长报告内容。", 400)
	summary := desktopBuildLongReportSummary(singleLine, "完整报告.md", len([]rune(singleLine)))
	if strings.HasPrefix(summary, ">") {
		t.Fatalf("summary body must not be empty for single-line input: %q", summary)
	}
	if !strings.Contains(summary, "…。") && !strings.Contains(summary, "…") {
		t.Fatalf("expected ellipsis on clipped single line: %q", summary[:min(120, len(summary))])
	}

	// 3. Heading filename ignores comments inside fenced code blocks.
	withCodeFirst := "```python\n# not a title\nprint(1)\n```\n\n# 真实报告标题\n" + strings.Repeat("正文", 2500)
	if name := desktopReportAttachmentName(withCodeFirst); name != "真实报告标题.md" {
		t.Fatalf("expected heading outside fence, got %q", name)
	}

	// 4. Partial table header (<3 lines) is dropped from the summary.
	kept := desktopDropPartialTable([]string{"前言", "| 列1 | 列2 |", "|---|---|"})
	if len(kept) != 1 || kept[0] != "前言" {
		t.Fatalf("expected partial table header to be dropped, got %#v", kept)
	}
	keptFull := desktopDropPartialTable([]string{"前言", "| 列1 | 列2 |", "|---|---|", "| a | b |"})
	if len(keptFull) != 4 {
		t.Fatalf("expected complete table (>=3 lines) to be kept, got %#v", keptFull)
	}

	// 5. Hashtags without a trailing space are not treated as Markdown headings.
	withHashtag := "#NLP\n#真实标题\n## 真正的章节\n" + strings.Repeat("正文", 2500)
	if name := desktopReportAttachmentName(withHashtag); name != "真正的章节.md" {
		t.Fatalf("expected ATX heading filename, got %q", name)
	}
}
