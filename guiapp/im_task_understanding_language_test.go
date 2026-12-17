package guiapp

import (
	"strings"
	"testing"
)

func TestTaskUnderstandingPromptFollowsInterfaceLanguage(t *testing.T) {
	en := taskUnderstandingSystemPrompt("en")
	if !strings.Contains(en, "Interface language: English (en)") {
		t.Fatalf("en prompt missing reply-language rule: %s", en)
	}
	if !strings.Contains(en, "Never answer in Chinese unless the user writes in Chinese") {
		t.Fatalf("en prompt missing Chinese drift guard: %s", en)
	}
	if again := taskUnderstandingSystemPrompt("en"); again != en {
		t.Fatal("reply-language rule is not idempotent")
	}
	zh := taskUnderstandingSystemPrompt("zh-Hans")
	if !strings.Contains(zh, "界面语言：简体中文") {
		t.Fatalf("zh prompt missing reply-language rule: %s", zh)
	}
	if len(taskUnderstandingSimplifiedPrompt) > 200 {
		t.Fatalf("simplified prompt grew past its length budget: %d", len(taskUnderstandingSimplifiedPrompt))
	}
}

func TestFormatTaskUnderstandingSummaryForLang(t *testing.T) {
	result := &taskUnderstandingResult{
		TaskType:      "coding",
		Summary:       "Fix the login flow.",
		Goals:         []string{"repair authentication"},
		Constraints:   []string{"do not drop sessions"},
		ExecutionPlan: []string{"locate the defect", "patch and verify"},
	}
	en := formatTaskUnderstandingSummaryForLang(result, "D:/demo", "en")
	for _, want := range []string{"Task type: coding", "Task understanding: Fix the login flow.", "Goals:", "Constraints/requirements:", "Execution plan:", "Default working directory: D:/demo"} {
		if !strings.Contains(en, want) {
			t.Fatalf("English summary missing %q: %s", want, en)
		}
	}
	for _, unexpected := range []string{"任务类型", "任务理解", "执行计划", "默认工作目录"} {
		if strings.Contains(en, unexpected) {
			t.Fatalf("English summary still contains Chinese label %q: %s", unexpected, en)
		}
	}
	zh := formatTaskUnderstandingSummaryForLang(result, "D:/demo", "zh-Hans")
	if !strings.Contains(zh, "任务类型：coding") || !strings.Contains(zh, "执行计划：") {
		t.Fatalf("Chinese summary labels changed: %s", zh)
	}
	if legacy := formatTaskUnderstandingSummary(result, "D:/demo"); legacy != zh {
		t.Fatalf("legacy formatter must keep Chinese defaults:\nlegacy=%s\nzh=%s", legacy, zh)
	}
}
