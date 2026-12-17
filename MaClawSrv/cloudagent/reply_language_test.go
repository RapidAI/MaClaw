package cloudagent

import (
	"strings"
	"testing"
)

func TestCloudAgentPromptsFollowUserMessageLanguage(t *testing.T) {
	prompts := map[string]string{
		"system": cloudAgentSystemPrompt("你是这个云端会话实例。"),
		"plan":   cloudPlanSystemPrompt(),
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
	if got := cloudAgentSystemPrompt(cloudAgentSystemPrompt("base")); strings.Count(got, "## Reply language") != 1 {
		t.Fatalf("wrapper duplicated the reply-language contract: %s", got)
	}
}
