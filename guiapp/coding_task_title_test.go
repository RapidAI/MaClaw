package guiapp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCodingTaskItemTitleNeverCutsAttachmentPath(t *testing.T) {
	const path = `C:\Users\ma139\AppData\Local\Temp\maclaw-paste\paste_20261216_163034_ca82.png`
	raw := "在各平台使用sdk测试附件图片：\n\n" + filePathPromptPrefix + "\n" + path + "\nFor image files, the host sends them directly to a vision-capable model when available. Analyze attached images first; do not re-capture them or use read_file on image bytes."
	got := codingTaskItemTitle(raw)
	if got != "在各平台使用sdk测试附件图片：" {
		t.Fatalf("title = %q, want the typed instruction only", got)
	}
	if strings.Contains(got, "maclaw-paste") || strings.Contains(got, filePathPromptPrefix) {
		t.Fatalf("attachment path leaked into title: %q", got)
	}
}

func TestCodingTaskItemTitleAttachmentOnlyNamesTheKind(t *testing.T) {
	image := filePathPromptPrefix + "\nC:\\docs\\stamp.png\nFor image files, the host sends them directly."
	if got := codingTaskItemTitle(image); got != "处理附上的图片" {
		t.Fatalf("image-only title = %q", got)
	}
	doc := filePathPromptPrefix + "\nC:\\docs\\paper.pdf\n"
	if got := codingTaskItemTitle(doc); got != "处理附上的文件" {
		t.Fatalf("file-only title = %q", got)
	}
	if got := codingTaskItemTitle("   "); got != "执行编程任务" {
		t.Fatalf("empty title = %q", got)
	}
}

func TestCodingTaskItemTitleLongTypedTextStillTruncates(t *testing.T) {
	raw := strings.Repeat("长", 100) + "\n\n" + filePathPromptPrefix + "\nC:\\docs\\stamp.png\nFor image files, the host sends them directly."
	got := codingTaskItemTitle(raw)
	if utf8.RuneCountInString(got) != 80 {
		t.Fatalf("long title runes = %d, want 80", utf8.RuneCountInString(got))
	}
	if strings.Contains(got, "stamp.png") || strings.Contains(got, filePathPromptPrefix) {
		t.Fatalf("attachment path leaked into long title: %q", got)
	}
}
