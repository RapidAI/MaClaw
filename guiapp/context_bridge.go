package guiapp

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// FileChangeRecord tracks a file change event.
type FileChangeRecord struct {
	File      string    `json:"file"`
	Action    string    `json:"action"` // "create", "modify", "delete"
	Timestamp time.Time `json:"timestamp"`
	SessionID string    `json:"session_id"`
}

// DecisionRecord tracks a key decision made during a session.
type DecisionRecord struct {
	Description string    `json:"description"`
	Timestamp   time.Time `json:"timestamp"`
	SessionID   string    `json:"session_id"`
}

// ProjectContext holds shared context for a project across sessions.
type ProjectContext struct {
	ProjectPath string             `json:"project_path"`
	FileChanges []FileChangeRecord `json:"file_changes"`
	Decisions   []DecisionRecord   `json:"decisions"`
	Notes       []string           `json:"notes"`
	LastUpdated time.Time          `json:"last_updated"`
}

const maxContextRecords = 100

// maxProjectContexts bounds how many project contexts stay in memory. The
// bridge lives for the process lifetime and every distinct project path is a
// new key; keeping the least-recently-written projects bounded prevents an
// unbounded map while retaining recent project history.
const maxProjectContexts = 128

// ContextBridge manages cross-session context sharing for projects.
type ContextBridge struct {
	contexts map[string]*ProjectContext
	order    []string // project paths in least-recently-written order
	mu       sync.RWMutex
}

// NewContextBridge creates a new context bridge.
func NewContextBridge() *ContextBridge {
	return &ContextBridge{
		contexts: make(map[string]*ProjectContext),
	}
}

// touchLocked marks projectPath as the most recently written context and
// drops the oldest projects once the cap is reached. Caller holds b.mu.
func (b *ContextBridge) touchLocked(projectPath string) {
	for i, existing := range b.order {
		if existing != projectPath {
			continue
		}
		b.order = append(b.order[:i], b.order[i+1:]...)
		break
	}
	b.order = append(b.order, projectPath)
	for len(b.order) > maxProjectContexts {
		oldest := b.order[0]
		b.order = b.order[1:]
		if oldest != projectPath {
			delete(b.contexts, oldest)
		}
	}
}

// getOrCreate returns the context for a project, creating if needed.
func (b *ContextBridge) getOrCreate(projectPath string) *ProjectContext {
	b.touchLocked(projectPath)
	ctx, ok := b.contexts[projectPath]
	if !ok {
		ctx = &ProjectContext{ProjectPath: projectPath}
		b.contexts[projectPath] = ctx
	}
	return ctx
}

// ExtractFromEvents processes ImportantEvent entries and extracts context.
func (b *ContextBridge) ExtractFromEvents(projectPath string, events []ImportantEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ctx := b.getOrCreate(projectPath)
	for _, e := range events {
		eventType := normalizeSummaryEventType(e.Type)
		switch {
		case eventType.IsFileMutationEvent():
			action := fileChangeActionForEventType(eventType).String()
			ts := time.Unix(e.CreatedAt, 0)
			ctx.FileChanges = append(ctx.FileChanges, FileChangeRecord{
				File:      e.Summary,
				Action:    action,
				Timestamp: ts,
				SessionID: e.SessionID,
			})
		case eventType.IsCommandStarted() || isLegacyCommandExecuteEvent(e.Type):
			ts := time.Unix(e.CreatedAt, 0)
			if isSignificantCommand(e.Summary) {
				ctx.Decisions = append(ctx.Decisions, DecisionRecord{
					Description: e.Summary,
					Timestamp:   ts,
					SessionID:   e.SessionID,
				})
			}
		}
	}

	// Trim to max records.
	if len(ctx.FileChanges) > maxContextRecords {
		ctx.FileChanges = ctx.FileChanges[len(ctx.FileChanges)-maxContextRecords:]
	}
	if len(ctx.Decisions) > maxContextRecords {
		ctx.Decisions = ctx.Decisions[len(ctx.Decisions)-maxContextRecords:]
	}
	ctx.LastUpdated = time.Now()
}

func isLegacyCommandExecuteEvent(eventType string) bool {
	return normalizeContextEventKind(eventType) == contextEventCommandExecute
}

func isSignificantCommand(cmd string) bool {
	significant := []string{"git commit", "git merge", "npm install", "pip install",
		"go mod", "make", "deploy", "build", "test", "migrate"}
	lower := strings.ToLower(cmd)
	for _, s := range significant {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// BuildContextPrompt generates a concise context summary for injection
// into a new session's system prompt. Targets ~2000 tokens.
func (b *ContextBridge) BuildContextPrompt(projectPath string) string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	ctx, ok := b.contexts[projectPath]
	if !ok || ctx == nil {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## 项目上下文\n\n")

	// Recent file changes (last 20).
	if len(ctx.FileChanges) > 0 {
		sb.WriteString("### 最近文件变更\n")
		start := 0
		if len(ctx.FileChanges) > 20 {
			start = len(ctx.FileChanges) - 20
		}
		for _, fc := range ctx.FileChanges[start:] {
			sb.WriteString(fmt.Sprintf("- [%s] %s: %s\n", fc.Action, fc.Timestamp.Format("01-02 15:04"), fc.File))
		}
		sb.WriteString("\n")
	}

	// Key decisions (last 10).
	if len(ctx.Decisions) > 0 {
		sb.WriteString("### 关键决策\n")
		start := 0
		if len(ctx.Decisions) > 10 {
			start = len(ctx.Decisions) - 10
		}
		for _, d := range ctx.Decisions[start:] {
			sb.WriteString(fmt.Sprintf("- %s (%s)\n", d.Description, d.Timestamp.Format("01-02 15:04")))
		}
		sb.WriteString("\n")
	}

	// User notes.
	if len(ctx.Notes) > 0 {
		sb.WriteString("### 用户备注\n")
		for _, n := range ctx.Notes {
			sb.WriteString(fmt.Sprintf("- %s\n", n))
		}
		sb.WriteString("\n")
	}

	result := sb.String()
	// Rough token limit (~4 chars per token, target 2000 tokens = 8000 chars).
	if len(result) > 8000 {
		result = result[:8000] + "\n...(已截断)"
	}
	return result
}

// AddNote adds a user note to a project's context.
func (b *ContextBridge) AddNote(projectPath, note string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx := b.getOrCreate(projectPath)
	ctx.Notes = append(ctx.Notes, note)
	if len(ctx.Notes) > 50 {
		ctx.Notes = ctx.Notes[len(ctx.Notes)-50:]
	}
	ctx.LastUpdated = time.Now()
}

// GetContext returns a snapshot of the project context.
// The returned value is a copy; callers may read it without holding locks.
func (b *ContextBridge) GetContext(projectPath string) *ProjectContext {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ctx, ok := b.contexts[projectPath]
	if !ok || ctx == nil {
		return nil
	}
	// Return a shallow copy so callers don't race with writers.
	cp := *ctx
	cp.FileChanges = append([]FileChangeRecord(nil), ctx.FileChanges...)
	cp.Decisions = append([]DecisionRecord(nil), ctx.Decisions...)
	cp.Notes = append([]string(nil), ctx.Notes...)
	return &cp
}
