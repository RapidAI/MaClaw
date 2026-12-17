package im

import (
	"strings"
	"testing"
)

func TestHubIMPromptsFollowUserMessageLanguage(t *testing.T) {
	prompts := map[string]string{
		"conductor": conductorLanguageBoundSystemPrompt(),
		"direct":    hubDirectAnswerSystemPrompt("直接回答。", "\n上下文"),
	}
	for name, prompt := range prompts {
		if !strings.Contains(prompt, "## Reply language") ||
			!strings.Contains(prompt, "Never answer in Chinese unless the user writes in Chinese") {
			t.Fatalf("%s prompt missing neutral reply-language contract: %s", name, prompt)
		}
		if strings.Count(prompt, "## Reply language") != 1 {
			t.Fatalf("%s prompt duplicated the reply-language contract: %s", name, prompt)
		}
	}
}
