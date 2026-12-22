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

func TestAppAccumulateAndGetTaskTokenUsageIncludesPending(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("MACLAW_DATA_DIR", tempHome)
	app := &App{testHomeDir: tempHome}
	if err := app.SaveConfig(corelib.AppConfig{}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	projectPath := `D:\proj\demo`
	app.AccumulateLLMTaskTokenUsageWithCache(projectPath, 12000, 1500, 8000, 500, 3)
	app.AccumulateLLMTaskTokenUsageWithCache(`d:\proj\demo\`, 3000, 500, 1000, 0, 2)

	got := app.GetTaskTokenUsage(projectPath)
	if !got.Exact {
		t.Fatalf("Exact = false, want true (%+v)", got)
	}
	if got.InputTokens != 15000 || got.OutputTokens != 2000 || got.TotalTokens != 17000 {
		t.Fatalf("totals = in:%d out:%d total:%d, want 15000/2000/17000", got.InputTokens, got.OutputTokens, got.TotalTokens)
	}
	if got.CachedInputTokens != 9000 || got.CacheWriteTokens != 500 || got.Requests != 5 {
		t.Fatalf("meta = cache_read:%d cache_write:%d req:%d, want 9000/500/5", got.CachedInputTokens, got.CacheWriteTokens, got.Requests)
	}
	// Task deltas must never leak into provider-level token queries.
	for _, pt := range app.GetLLMTokenUsageByDay() {
		if pt.Provider == pendingTaskTokenKey(projectPath) {
			t.Fatalf("task delta leaked into GetLLMTokenUsageByDay: %+v", pt)
		}
	}
	if stat := app.GetLLMTokenUsage(pendingTaskTokenKey(projectPath)); stat != nil && stat.TotalTokens != 0 {
		t.Fatalf("task delta leaked into GetLLMTokenUsage: %+v", stat)
	}
	// Resetting all providers must preserve unflushed task deltas.
	if err := app.ResetLLMTokenUsage(""); err != nil {
		t.Fatalf("ResetLLMTokenUsage: %v", err)
	}
	afterReset := app.GetTaskTokenUsage(projectPath)
	if !afterReset.Exact || afterReset.TotalTokens != 17000 {
		t.Fatalf("after ResetLLMTokenUsage(\"\"), got %+v, want exact total 17000", afterReset)
	}
	// Flushed task totals must survive a stale full-config save and provider reset.
	app.flushPendingTokenUsage()
	if err := app.SaveConfig(corelib.AppConfig{RemoteEmail: "owner@example.com"}); err != nil {
		t.Fatalf("stale SaveConfig: %v", err)
	}
	if err := app.ResetLLMTokenUsage(""); err != nil {
		t.Fatalf("ResetLLMTokenUsage after flush: %v", err)
	}
	persisted := app.GetTaskTokenUsage(projectPath)
	if !persisted.Exact || persisted.TotalTokens != 17000 || persisted.Requests != 5 {
		t.Fatalf("persisted after stale save + reset = %+v, want exact total 17000 req 5", persisted)
	}
}
