package guiapp

import (
	"strings"
	"testing"
)

func TestTruncateUserRequestDisplayStripsHostAttachmentBlock(t *testing.T) {
	const path = `C:\Users\ma139\AppData\Local\Temp\maclaw-paste\paste_20261216_163034_ca82.png`
	raw := "在各平台使用sdk测试附件图片：\n\n" + filePathPromptPrefix + "\n" + path + "\nFor image files, the host sends them directly."
	if got := truncateUserRequestDisplay(raw, 80); got != "在各平台使用sdk测试附件图片：" {
		t.Fatalf("display = %q, want typed instruction only", got)
	}
	if got := truncateUserRequestDisplay("\n\n"+filePathPromptPrefix+"\n"+path, 80); got != "处理附件" {
		t.Fatalf("attachment-only display = %q, want attachment label", got)
	}
}

func TestTruncateUserRequestForPromptKeepsWholeAttachmentPath(t *testing.T) {
	const path = `C:\Users\ma139\AppData\Local\Temp\maclaw-paste\paste_20261216_163034_ca82.png`
	raw := strings.Repeat("长", 120) + "\n\n" + filePathPromptPrefix + "\n" + path + "\nFor image files, the host sends them directly."
	for _, max := range []int{80, 200, 400, 2000} {
		got := truncateUserRequestForPrompt(raw, max)
		if !strings.Contains(got, path) {
			t.Fatalf("prompt(max=%d) split attachment path: %q", max, got)
		}
	}
	if got := truncateUserRequestForPrompt(raw, 200); strings.Contains(got, "maclaw-paste\\p\n") {
		t.Fatalf("prompt truncated path: %q", got)
	}
}

func TestTruncateUserRequestForPromptCompactsExtractedBodies(t *testing.T) {
	const path = `C:\docs\paper.pdf`
	body := strings.Repeat("正文内容", 200)
	raw := "总结一下\n\n" + filePathPromptPrefix + "\n" + path + "\n\n" + agentAutoExtractBeginForTest(path) + body + "\n--- auto_extract: end path=\"" + path + "\" ---"
	got := truncateUserRequestForPrompt(raw, 400)
	if !strings.Contains(got, path) {
		t.Fatalf("paper path lost: %q", got)
	}
	if len([]rune(got)) > 400 {
		t.Fatalf("prompt budget exceeded: %d", len([]rune(got)))
	}
	if strings.Contains(got, strings.Repeat("正文内容", 50)) {
		t.Fatalf("extracted body was not compacted: %q", got)
	}
}

func TestRecentTaskDisplayTitleUsesAuthoredTextOnly(t *testing.T) {
	const path = `C:\Users\ma139\AppData\Local\Temp\maclaw-paste\paste_20261216_163034_ca82.png`
	if got := recentTaskDisplayTitle("识别印章\n\n" + filePathPromptPrefix + "\n" + path); got != "识别印章" {
		t.Fatalf("typed title = %q", got)
	}
	if got := recentTaskDisplayTitle(filePathPromptPrefix + "\n" + path); got != "处理附件" {
		t.Fatalf("attachment-only task title = %q", got)
	}
	if got := recentTaskDisplayTitle("\n\n" + filePathPromptPrefix + "\n" + path); got != "处理附件" {
		t.Fatalf("leading-blank attachment-only task title = %q", got)
	}
}

func TestNewCodingUserTaskItemKeepsTitleAndDescriptionSeparate(t *testing.T) {
	const path = `C:\Users\ma139\AppData\Local\Temp\maclaw-paste\paste_20261216_163034_ca82.png`
	raw := "在各平台使用sdk测试附件图片：\n\n" + filePathPromptPrefix + "\n" + path + "\nFor image files, the host sends them directly."
	task := newCodingUserTaskItem(1, raw)
	if task.Title != "在各平台使用sdk测试附件图片：" {
		t.Fatalf("title = %q", task.Title)
	}
	if !strings.Contains(task.Description, path) {
		t.Fatalf("description lost full attachment path: %q", task.Description)
	}
}

func agentAutoExtractBeginForTest(path string) string {
	return "--- auto_extract: begin path=\"" + path + "\" format=\"pdf\" total_chars=800 injected_chars=800 injected_tokens=200 truncated=false ---\n"
}
