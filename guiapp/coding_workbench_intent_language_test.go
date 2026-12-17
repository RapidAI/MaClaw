package guiapp

import (
	"strings"
	"testing"
)

func TestCodingHostFallbackUsesEnglish(t *testing.T) {
	ocrOnly := "--- image_ocr: begin ---\n识别文本\n--- image_ocr: end ---"
	cases := []struct {
		name, userText, uiLang string
		want                   bool
	}{
		{"english request on chinese ui", "fix the login bug", "zh-Hans", true},
		{"chinese request on english ui", "修复登录问题", "en", false},
		{"english request with chinese path", "fix the login bug\n[用户选择的本地文件路径]\n- C:\\项目\\a.txt", "zh-Hans", true},
		{"image only on english ui", ocrOnly, "en", true},
		{"image only on chinese ui", ocrOnly, "zh-Hans", false},
		{"image only with empty ui language", ocrOnly, "", false},
	}
	for _, tc := range cases {
		if got := codingHostFallbackUsesEnglish(tc.userText, tc.uiLang); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestCodingEnglishFallbackRestatementUsesEnglishTwoBeats(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{ProjectPath: "D:/demo", SessionPlan: "Local Tetris game"}
	cases := []struct {
		name     string
		userText string
		mem      stickyCodingWorkbenchMemory
		decision codingRequestDecision
	}{
		{"new plan", "write a C++ tetris game for windows", mem, codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: true}},
		{"follow up", "add a test for empty names", mem, codingRequestDecision{Kind: codingRequestImplementation}},
		{"continue", "continue", mem, codingRequestDecision{Kind: codingRequestImplementation}},
		{"inquiry", "what does this project do?", mem, codingRequestDecision{Kind: codingRequestInquiry}},
		{"operational", "run the current app", mem, codingRequestDecision{Kind: codingRequestOperational}},
		{"attachment only", "--- image_ocr: begin ---\nsome text\n--- image_ocr: end ---", stickyCodingWorkbenchMemory{}, codingRequestDecision{Kind: codingRequestImplementation}},
	}
	for _, tc := range cases {
		got := codingEnglishFallbackRestatement(tc.userText, tc.mem, tc.decision)
		if codingTextHasHan(got) {
			t.Fatalf("%s: English fallback contains Han text: %q", tc.name, got)
		}
		if !strings.HasPrefix(got, "You want ") {
			t.Fatalf("%s: English fallback must use the two-beat voice: %q", tc.name, got)
		}
		if !codingEnglishUnderstandingVoice(got) {
			t.Fatalf("%s: English fallback rejected by the understanding voice filter: %q", tc.name, got)
		}
		if strings.Contains(got, "处理附上") {
			t.Fatalf("%s: English fallback reused the Chinese attachment label: %q", tc.name, got)
		}
	}
}

func TestCodingHostFallbackRestatementFollowsRequestAndInterfaceLanguage(t *testing.T) {
	h := &IMMessageHandler{app: &App{CurrentLanguage: "en"}}
	decision := codingRequestDecision{Kind: codingRequestImplementation}
	en := h.codingHostFallbackRestatement("add a settings toggle", stickyCodingWorkbenchMemory{}, decision)
	if !strings.HasPrefix(en, "You want ") || codingTextHasHan(en) {
		t.Fatalf("English request on English UI must use the English host fallback: %q", en)
	}
	zh := h.codingHostFallbackRestatement("加一个设置开关", stickyCodingWorkbenchMemory{}, decision)
	if !strings.Contains(zh, "你想要") {
		t.Fatalf("Chinese request must keep the Chinese host fallback: %q", zh)
	}
}
