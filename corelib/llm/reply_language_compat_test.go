package llm

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestConservativeCompatCompactPromptDoesNotDefaultToChinese(t *testing.T) {
	if strings.Contains(strings.ToLower(conservativeOpenAICompatCompactSystemPrompt), "chinese") {
		t.Fatalf("compact system prompt still defaults to Chinese: %q", conservativeOpenAICompatCompactSystemPrompt)
	}
	if !strings.Contains(conservativeOpenAICompatCompactSystemPrompt, "same language as the user's message") {
		t.Fatalf("compact system prompt must follow the user's language: %q", conservativeOpenAICompatCompactSystemPrompt)
	}
}

func TestOpenAICompatContextCompactionPreservesReplyLanguage(t *testing.T) {
	replyRule := "## Reply language (highest priority)\nInterface language: English (en). Write every user-facing sentence in English. Never answer in Chinese unless the user writes in Chinese."
	cases := []struct {
		name   string
		system string
	}{
		{
			name:   "oversized system",
			system: "## Persona\n" + strings.Repeat("noise\n", 4000) + "\n" + replyRule + "\n\n## Other\nmore noise\n",
		},
		{
			name:   "chinese heading",
			system: "## 身份\n" + strings.Repeat("内容\n", 4000) + "\n## 回复语言（最高优先级）\n界面语言：English (en)。Never answer in Chinese unless the user writes in Chinese.\n\n## 其他\n更多内容",
		},
	}
	for _, tc := range cases {
		got := compactOversizedOpenAICompatSystemContext(tc.system)
		if !strings.Contains(got, "English (en)") {
			t.Fatalf("%s: reply-language section dropped by compaction: %q", tc.name, got)
		}
		if len(got) > conservativeOpenAICompatRuntimeContextLimit {
			t.Fatalf("%s: compacted context too large: %d", tc.name, len(got))
		}
	}
}

func TestOpenAICompatRetryKeepsReplyLanguageInSystemMessage(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "qax-codegen/Auto", ProviderName: "CodeGen"}
	system := "## Persona\n" + strings.Repeat("runtime instruction and context\n", 700) +
		"\n## Reply language (highest priority)\nInterface language: English (en). Never answer in Chinese unless the user writes in Chinese.\n" +
		"\n## Other\n" + strings.Repeat("noise\n", 700)
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": system},
		map[string]interface{}{"role": "user", "content": "query the weather info of the caption"},
	}
	for _, retry := range [][]interface{}{
		compactOpenAICompatMessagesForRetry(cfg, messages, true),
		compactOpenAICompatMessagesForRetry(cfg, messages, false),
	} {
		if len(retry) == 0 {
			t.Fatal("compat retry returned no messages")
		}
		content, _ := retry[0].(map[string]interface{})["content"].(string)
		if !strings.Contains(content, "English (en)") {
			t.Fatalf("compat retry lost reply language: %q", content)
		}
	}
}
