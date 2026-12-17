package guiapp

import (
	"strings"
	"testing"
)

func TestDocumentStylePromptsFollowInterfaceReplyLanguage(t *testing.T) {
	builders := map[string]func(string, string) string{
		"pdf": pdfStyleLanguagePrompt,
		"ppt": pptStyleLanguagePrompt,
	}
	for name, build := range builders {
		en := build("base", "en")
		if !strings.Contains(en, "Interface language: English (en)") {
			t.Fatalf("%s en prompt missing interface language rule: %s", name, en)
		}
		if strings.Contains(en, "汉字") || strings.Contains(en, "中文词") {
			t.Fatalf("%s prompt still requires Chinese fields: %s", name, en)
		}
		zh := build("base", "zh-Hans")
		if !strings.Contains(zh, "界面语言：简体中文") {
			t.Fatalf("%s zh prompt missing interface language rule: %s", name, zh)
		}
		if again := build(en, "en"); again != en {
			t.Fatalf("%s language rule is not idempotent", name)
		}
	}
	if strings.Contains(pdfStyleSystemPrompt, "汉字") || strings.Contains(pdfStyleSystemPrompt, "中文词") {
		t.Fatalf("pdfStyleSystemPrompt still forces Chinese: %s", pdfStyleSystemPrompt)
	}
	if strings.Contains(pptStyleSystemPrompt, "汉字") || strings.Contains(pptStyleSystemPrompt, "中文词") {
		t.Fatalf("pptStyleSystemPrompt still forces Chinese: %s", pptStyleSystemPrompt)
	}
}
