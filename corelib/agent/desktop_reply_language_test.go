package agent

import (
	"strings"
	"testing"
)

func TestDesktopOutcomeAndDeliverablePromptsFollowMessageLanguage(t *testing.T) {
	for name, base := range map[string]string{
		"outcome":      desktopOutcomeJudgeSystem,
		"deliverables": desktopDeliverablesSystem,
		"reply":        desktopReplySystem,
	} {
		if strings.Contains(base, "中文") {
			t.Fatalf("%s prompt hardcodes Chinese: %s", name, base)
		}
	}
	for name, prompt := range map[string]string{
		"outcome":      desktopOutcomeJudgeSystemPrompt(),
		"deliverables": desktopDeliverablesSystemPrompt(),
		"reply":        desktopReplySystemPrompt(),
	} {
		if !strings.Contains(prompt, "## Reply language") ||
			!strings.Contains(prompt, "Never answer in Chinese unless the user writes in Chinese") {
			t.Fatalf("%s prompt missing neutral reply-language contract: %s", name, prompt)
		}
		if strings.Count(prompt, "## Reply language") != 1 {
			t.Fatalf("%s prompt duplicated the reply-language contract: %s", name, prompt)
		}
	}
}
