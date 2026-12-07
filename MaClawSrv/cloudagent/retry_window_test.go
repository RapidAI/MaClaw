package cloudagent

import (
	"strings"
	"testing"
)

// The cloud agentHost arms the retry window for custom models only. Official
// turns keep the generic budget, and an official failure terminal keeps its
// own text without the custom-endpoint note.
func TestAgentHostLLMRetryWindowFollowsLLMMode(t *testing.T) {
	host := &agentHost{inst: &instance{meta: Spec{LLMMode: llmCustom}}}
	if got := host.LLMRetryWindow(); got != cloudCustomLLMRetryWindow {
		t.Fatalf("custom window=%s, want %s", got, cloudCustomLLMRetryWindow)
	}
	host = &agentHost{inst: &instance{meta: Spec{LLMMode: llmOfficial}}}
	if got := host.LLMRetryWindow(); got != 0 {
		t.Fatalf("official window=%s, want 0", got)
	}
}

func TestCloudTerminalErrorTextAppendsCustomNote(t *testing.T) {
	failed := `LLM call failed: [http://192.168.1.202:8100/v1/chat/completions] Post "http://192.168.1.202:8100/v1/chat/completions": i/o timeout`
	custom := &instance{meta: Spec{LLMMode: llmCustom}}
	got := cloudTerminalErrorText(custom, failed)
	if !strings.HasPrefix(got, "LLM call failed:") || !strings.HasSuffix(got, cloudCustomLLMFailureNote) {
		t.Fatalf("note not appended: %q", got)
	}
	official := &instance{meta: Spec{LLMMode: llmOfficial}}
	if got := cloudTerminalErrorText(official, failed); got != failed {
		t.Fatalf("official text changed: %q", got)
	}
	if got := cloudTerminalErrorText(custom, "其他错误"); got != "其他错误" {
		t.Fatalf("non-LLM text changed: %q", got)
	}
}
