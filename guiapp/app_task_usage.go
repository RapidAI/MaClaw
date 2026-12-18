package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// TaskTokenUsage is the sidebar task-properties dialog's consumption figure.
// No per-task token counter is persisted (LLM usage is accumulated per
// provider/profile), so the number is an ESTIMATE computed from the task's
// durable transcript with the shared CJK-aware corelib.EstimateTextTokens —
// the same heuristic the context-window meter uses. Tool payloads are not
// part of the visible transcript, so coding tasks undercount; the UI labels
// the figure 估算 accordingly.
type TaskTokenUsage struct {
	ProjectPath     string `json:"project_path"`
	EstimatedTokens int64  `json:"estimated_tokens"`
}

// GetTaskTokenUsage estimates the tokens one task's conversation consumed.
// It reuses the transcript-loading chain behind LoadProjectConversationHistory
// (live project memory → expert task key → persisted tab snapshot → cloud
// restore snapshots) instead of a second loader, so the estimate always
// matches the transcript the task actually shows.
func (a *App) GetTaskTokenUsage(projectPath string) TaskTokenUsage {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return TaskTokenUsage{}
	}
	return taskTokenUsageFromHistory(projectPath, a.LoadProjectConversationHistory(projectPath))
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
