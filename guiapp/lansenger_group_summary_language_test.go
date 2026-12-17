package guiapp

import (
	"strings"
	"testing"
)

func TestLansengerGroupSummaryPromptsFollowInterfaceLanguage(t *testing.T) {
	en := &lansengerGroupSummaryService{app: &App{CurrentLanguage: "en"}}
	prompts := map[string]string{
		"system": lansengerGroupSummarySystemPrompt,
		"map":    lansengerGroupSummaryMapPrompt,
		"reduce": lansengerGroupSummaryReducePrompt,
	}
	for name, base := range prompts {
		if strings.Contains(base, "中文") {
			t.Fatalf("%s prompt hardcodes Chinese: %s", name, base)
		}
		got := en.languageBoundSummaryPrompt(base)
		if !strings.Contains(got, "## Reply language (highest priority)") ||
			!strings.Contains(got, "Interface language: English (en)") {
			t.Fatalf("%s prompt missing English reply-language contract: %s", name, got)
		}
		if strings.Count(got, "## Reply language") != 1 {
			t.Fatalf("%s prompt duplicated the reply-language contract: %s", name, got)
		}
	}
	zh := &lansengerGroupSummaryService{app: &App{CurrentLanguage: "zh-Hans"}}
	if got := zh.languageBoundSummaryPrompt(lansengerGroupSummarySystemPrompt); !strings.Contains(got, "## 回复语言（最高优先级）") {
		t.Fatalf("zh-Hans prompt missing Chinese reply-language contract: %s", got)
	}
	var unset *lansengerGroupSummaryService
	if got := unset.languageBoundSummaryPrompt(lansengerGroupSummarySystemPrompt); !strings.Contains(got, "## Reply language") {
		t.Fatalf("nil service lost neutral reply-language contract: %s", got)
	}
}
