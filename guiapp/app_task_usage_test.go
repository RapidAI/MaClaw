package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestTaskTokenUsageFromHistorySumsContentAndReasoning(t *testing.T) {
	// corelib.EstimateTextTokens: CJK ceil(n*2/3), ASCII ceil(n/4).
	cjk := corelib.EstimateTextTokens("你好世界")       // 4 CJK → (4*2+2)/3 = 3
	ascii := corelib.EstimateTextTokens("abcdefgh") // 8 ASCII → 2
	got := taskTokenUsageFromHistory("D:\\proj\\demo", []ProjectConversationHistoryItem{
		{Role: "user", Content: "你好世界"},
		{Role: "assistant", Content: "abcdefgh", ReasoningContent: "你好世界"},
		// Invisible rows are skipped entirely.
		{Role: "assistant", Content: "", ReasoningContent: ""},
	})
	if got.EstimatedTokens != int64(2*cjk+ascii) {
		t.Fatalf("EstimatedTokens = %d, want %d", got.EstimatedTokens, 2*cjk+ascii)
	}
	if got.ProjectPath != `D:\proj\demo` {
		t.Fatalf("ProjectPath = %q", got.ProjectPath)
	}
}

func TestTaskTokenUsageFromHistoryEmpty(t *testing.T) {
	got := taskTokenUsageFromHistory("", nil)
	if got.EstimatedTokens != 0 || got.ProjectPath != "" {
		t.Fatalf("empty history = %+v, want zeros", got)
	}
}
