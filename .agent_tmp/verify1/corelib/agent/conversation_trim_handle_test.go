package agent

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

func TestTruncateToolContentPreservingHandleKeepsFooter(t *testing.T) {
	footer := toolresult.HandleFooterMarker + "\nid: 20260101T000000_read_document_0123456789abcdef\ntool: read_document\noriginal_bytes: 99999\npreview_bytes: 4096\nhint: 完整结果已落盘。需要细节时用 read_tool_result(id=..., offset, limit) 分段读取；勿要求模型复述全文。\n"
	body := strings.Repeat("文档正文。", 400) // 2000 runes, exceeds 400+200 window
	content := body + "\n\n" + footer

	got := TruncateToolContentPreservingHandle(content, 400, 200)
	if !strings.HasSuffix(got, footer) {
		t.Fatalf("handle footer was cut; truncated content ends with: %q", got[len(got)-80:])
	}
	if !strings.Contains(got, "id: 20260101T000000_read_document_0123456789abcdef") {
		t.Fatal("handle id line lost — spilled result would be orphaned")
	}
	if !strings.HasPrefix(got, body[:100]) {
		t.Fatal("head of the body was not preserved")
	}
}

func TestTruncateToolContentPreservingHandleWithoutFooter(t *testing.T) {
	content := strings.Repeat("x", 2000)
	got := TruncateToolContentPreservingHandle(content, 400, 200)
	if !strings.Contains(got, "…(截断)…") {
		t.Fatal("expected head/tail truncation separator")
	}
	if want := 400 + len([]rune("\n…(截断)…\n")) + 200; len([]rune(got)) != want {
		t.Fatalf("truncated length = %d runes, want %d", len([]rune(got)), want)
	}
}

func TestTruncateToolContentPreservingHandleKeepsEveryFooter(t *testing.T) {
	resultFooter := toolresult.HandleFooterMarker + "\nid: result-id\ntool: ripgrep\n"
	argumentFooter := toolresult.HandleFooterMarker + "\nid: args-id\ntool: tool_call_arguments\n"
	content := strings.Repeat("结果。", 500) + "\n\n" + resultFooter + "\n" + argumentFooter

	got := TruncateToolContentPreservingHandle(content, 400, 200)
	if !strings.Contains(got, "id: result-id") || !strings.Contains(got, "id: args-id") {
		t.Fatalf("a spill footer was cut: %s", got)
	}
}

func TestTruncateToolContentPreservingHandleKeepsBodyTail(t *testing.T) {
	body := strings.Repeat("结果。", 500) + "TAIL_MARKER"
	resultFooter := toolresult.HandleFooterMarker + "\nid: result-id\ntool: ripgrep\n"
	argumentFooter := toolresult.HandleFooterMarker + "\nid: args-id\ntool: tool_call_arguments\n"
	content := body + "\n\n" + resultFooter + "\n" + argumentFooter

	got := TruncateToolContentPreservingHandle(content, 400, 200)
	if !strings.Contains(got, "TAIL_MARKER") {
		t.Fatalf("body tail was dropped: %s", got)
	}
	if !strings.Contains(got, "id: result-id") || !strings.Contains(got, "id: args-id") {
		t.Fatalf("a spill footer was cut: %s", got)
	}
}

func TestTruncateToolContentPreservingHandleKeepsBodyAroundQuotedFooter(t *testing.T) {
	quoted := toolresult.HandleFooterMarker + "\nid: quoted-id\ntool: ripgrep\n"
	prefix := strings.Repeat("结果。", 300)
	middle := "HIT_AFTER_QUOTE\n" + strings.Repeat("中。", 300)
	body := prefix + quoted + middle + "TAIL_HIT"
	resultFooter := toolresult.HandleFooterMarker + "\nid: real-id\ntool: ripgrep\n"
	argumentFooter := toolresult.HandleFooterMarker + "\nid: args-id\ntool: tool_call_arguments\n"
	got := TruncateToolContentPreservingHandle(body+"\n"+resultFooter+"\n"+argumentFooter, 400, 200)
	if !strings.Contains(got, "TAIL_HIT") {
		t.Fatalf("tail after a quoted footer was dropped: %s", got)
	}
	if !strings.Contains(got, "id: real-id") || !strings.Contains(got, "id: args-id") {
		t.Fatalf("trailing footer lost: %s", got)
	}
	if strings.Contains(got, "quoted-id") {
		t.Fatal("an in-band footer was kept as a host pointer")
	}
}

func TestTruncateToolContentPreservingHandleIgnoresMarkerMention(t *testing.T) {
	body := "intro " + toolresult.HandleFooterMarker + "\nIMPORTANT_TAIL\n" + strings.Repeat("结果。", 500)
	footer := toolresult.HandleFooterMarker + "\nid: real-id\ntool: ripgrep\n"
	got := TruncateToolContentPreservingHandle(body+"\n"+footer, 400, 200)
	if !strings.Contains(got, "IMPORTANT_TAIL") {
		t.Fatalf("a marker mention ate the result body: %s", got)
	}
	if !strings.Contains(got, "id: real-id") {
		t.Fatalf("real footer lost: %s", got)
	}
}

func TestTruncateToolContentPreservingHandleShortContentUnchanged(t *testing.T) {
	content := strings.Repeat("y", 500)
	if got := TruncateToolContentPreservingHandle(content, 400, 200); got != content {
		t.Fatal("content within the window must be returned unchanged")
	}
}
