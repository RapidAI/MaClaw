package guiapp

import (
	"strings"
	"testing"
)

func TestConversationSummaryPromptFollowsConversationLanguage(t *testing.T) {
	prompt := conversationSummaryPrompt("[user]: add a settings toggle\n")
	if strings.Contains(prompt, "Chinese") {
		t.Fatalf("archival summary prompt still requires Chinese: %s", prompt)
	}
	if !strings.Contains(prompt, "same language as the conversation") {
		t.Fatalf("archival summary prompt must follow the conversation language: %s", prompt)
	}
	if !strings.Contains(prompt, "NONE") {
		t.Fatalf("archival summary prompt lost the NONE contract: %s", prompt)
	}
}
