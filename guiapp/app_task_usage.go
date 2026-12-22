package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// TaskTokenUsage is the sidebar task-properties dialog's consumption figure.
// When provider-reported LLM usage has been accumulated for this task
// (AppConfig.LLMTaskTokenUsage plus unflushed in-memory deltas), Exact is true
// and TotalTokens = InputTokens + OutputTokens across every round and subagent
// run belonging to the task. Legacy tasks that predate per-task accounting fall
// back to EstimatedTokens computed from the visible transcript so the dialog
// can still label them 估算 instead of showing a misleading zero.
type TaskTokenUsage struct {
	ProjectPath       string `json:"project_path"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	TotalTokens       int64  `json:"total_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int64  `json:"cache_write_tokens,omitempty"`
	Requests          int64  `json:"requests,omitempty"`
	Exact             bool   `json:"exact"`
	EstimatedTokens   int64  `json:"estimated_tokens"`
}

// GetTaskTokenUsage returns the lifetime LLM token consumption for one task.
func (a *App) GetTaskTokenUsage(projectPath string) TaskTokenUsage {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return TaskTokenUsage{}
	}
	if usage, ok := a.recordedTaskTokenUsage(projectPath); ok {
		return usage
	}
	return taskTokenUsageFromHistory(projectPath, a.LoadProjectConversationHistory(projectPath))
}

// recordedTaskTokenUsage combines the persisted per-task counter with any
// unflushed in-memory delta so an open task properties dialog stays current.
func (a *App) recordedTaskTokenUsage(projectPath string) (TaskTokenUsage, bool) {
	if a == nil {
		return TaskTokenUsage{}, false
	}
	taskKey := normalizeProjectSessionPath(projectPath)
	if taskKey == "" {
		return TaskTokenUsage{}, false
	}
	var stat corelib.TokenUsageStat
	hasRecord := false
	if cfg, err := a.peekOrLoadConfig(); err == nil && cfg != nil && cfg.LLMTaskTokenUsage != nil {
		if existing, ok := cfg.LLMTaskTokenUsage[taskKey]; ok && existing != nil {
			stat = *existing
			hasRecord = true
		}
	}
	a.tokenUsageMu.Lock()
	if delta := a.tokenUsagePending[pendingTaskTokenKey(taskKey)]; delta != nil {
		stat.InputTokens += delta.InputTokens
		stat.OutputTokens += delta.OutputTokens
		stat.CachedInputTokens += delta.CachedInputTokens
		stat.CacheWriteTokens += delta.CacheWriteTokens
		stat.Requests += delta.Requests
		hasRecord = true
	}
	a.tokenUsageMu.Unlock()
	if !hasRecord {
		return TaskTokenUsage{}, false
	}
	stat.TotalTokens = stat.InputTokens + stat.OutputTokens
	if stat.TotalTokens <= 0 && stat.Requests <= 0 && stat.CachedInputTokens <= 0 && stat.CacheWriteTokens <= 0 {
		return TaskTokenUsage{}, false
	}
	return TaskTokenUsage{
		ProjectPath:       taskKey,
		InputTokens:       stat.InputTokens,
		OutputTokens:      stat.OutputTokens,
		TotalTokens:       stat.TotalTokens,
		CachedInputTokens: stat.CachedInputTokens,
		CacheWriteTokens:  stat.CacheWriteTokens,
		Requests:          stat.Requests,
		Exact:             true,
	}, true
}

// taskTokenUsageFromHistory sums the estimator over visible history items.
// Kept pure so tests can pin the arithmetic without an App or a memory store.
func taskTokenUsageFromHistory(projectPath string, items []ProjectConversationHistoryItem) TaskTokenUsage {
	usage := TaskTokenUsage{ProjectPath: projectPath}
	for _, item := range items {
		content := strings.TrimSpace(item.Content)
		reasoning := strings.TrimSpace(item.ReasoningContent)
		if content == "" && reasoning == "" {
			continue
		}
		usage.EstimatedTokens += int64(corelib.EstimateTextTokens(content) + corelib.EstimateTextTokens(reasoning))
	}
	return usage
}
