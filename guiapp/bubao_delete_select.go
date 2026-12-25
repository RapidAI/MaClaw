package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// 布宝删除目标判读（语言无关）：
//
// 不使用关键词/正则词表剥词，而是把任务清单（id + name + status + 聊天记录数 +
// 创建/更新时间 + 所属项目 + 置顶/产出/摘要等真实事实）和用户原话交给布宝自己的
// 模型做一次轻量判断，再由宿主白名单校验每一个返回 id。
// 任意语言、语义归类（如「编程相关」「天气类」「没有聊天记录的空任务」「一周前完成的」
// 「保留最新那件」）都能自然处理；模型不可用、超时或返回非法 JSON 时如实返回
// used=false，绝不猜测或误删。

const (
	bubaoDeleteSelectTimeout    = 15 * time.Second
	bubaoDeleteSelectMaxRows    = 200
	bubaoDeleteSelectMaxRunes   = 80
	bubaoDeleteSelectMaxPreview = 48
	bubaoDeleteSelectMaxSummary = 32
	bubaoDeleteSelectMaxNote    = 160
)

// BubaoDeleteCandidate 是传给模型的单条候选任务（绝对父路径仅用于宿主查事实，不传给模型）。
type BubaoDeleteCandidate struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Status       string   `json:"status,omitempty"`
	ProjectPath  string   `json:"project_path,omitempty"`
	MessageCount *int     `json:"message_count,omitempty"`
	HasChat      *bool    `json:"has_chat,omitempty"`
	CreatedAt    string   `json:"created_at,omitempty"`
	LastActivity string   `json:"last_activity,omitempty"`
	WorkingDir   string   `json:"working_dir,omitempty"`
	Pinned       bool     `json:"pinned,omitempty"`
	HasOutput    *bool    `json:"has_output,omitempty"`
	Preview      string   `json:"preview,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// BubaoDeleteSelectRequest 是删除目标判读请求。
type BubaoDeleteSelectRequest struct {
	Text       string                 `json:"text"`
	Lang       string                 `json:"lang,omitempty"`
	Candidates []BubaoDeleteCandidate `json:"candidates"`
}

// BubaoDeleteSelectResult 是宿主白名单校验后的判读结果。
type BubaoDeleteSelectResult struct {
	IDs     []string `json:"ids"`
	Summary string   `json:"summary,omitempty"`
	Note    string   `json:"note,omitempty"`
	Used    bool     `json:"used"`
	Reason  string   `json:"reason,omitempty"`
}

var bubaoDeleteSelectNow = time.Now

var bubaoDeleteSelectConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
	if a == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	return a.bubaoReplyLLMConfig("")
}

var bubaoDeleteSelectAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, systemPrompt, userPrompt string) (string, error) {
	messages := []interface{}{
		map[string]string{"role": "system", "content": systemPrompt},
		map[string]string{"role": "user", "content": userPrompt},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-delete-select"})
	client := &http.Client{Timeout: bubaoDeleteSelectTimeout}
	return bubaoBoardIntentAskLLM(traceCtx, a, cfg, messages, client)
}

var bubaoEnrichDeleteCandidatesFn = func(a *App, candidates []BubaoDeleteCandidate) []BubaoDeleteCandidate {
	if a == nil || len(candidates) == 0 {
		return candidates
	}
	return a.bubaoEnrichDeleteCandidates(candidates)
}

func truncateDeleteRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func conversationEntriesTurnCount(entries []agent.ConversationEntry) int {
	count := 0
	for _, entry := range entries {
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if stringifyProjectConversationContent(entry.Content) != "" || strings.TrimSpace(entry.ReasoningContent) != "" {
			count++
		}
	}
	return count
}

// bubaoTaskChatMessageCounts returns the best-known chat message count for each
// normalized project path without making network calls or decoding full JSON.
func (a *App) bubaoTaskChatMessageCounts(projectPaths []string) map[string]int {
	counts := make(map[string]int, len(projectPaths))
	if a == nil || len(projectPaths) == 0 {
		return counts
	}
	var persisted map[string]int
	if persist := a.ensureProjectTabSessionPersist(); persist != nil {
		if m, err := persist.ProjectMessageCounts(); err == nil {
			persisted = m
		}
	}
	var mem *agent.ConversationMemory
	if hub := a.hubClient(); hub != nil {
		if handler := hub.currentIMHandler(); handler != nil && handler.memory != nil {
			mem = handler.memory
		}
	}
	if mem == nil && a.imHandler != nil {
		mem = a.imHandler.memory
	}
	for _, raw := range projectPaths {
		key := normalizeProjectSessionPath(raw)
		if key == "" {
			continue
		}
		total := 0
		if persisted != nil {
			if n, ok := persisted[key]; ok && n > total {
				total = n
			}
		}
		if mem != nil {
			if n := conversationEntriesTurnCount(mem.Load(projectSessionOwnerID(key))); n > total {
				total = n
			}
			if expertID := a.expertIDForTaskPath(key); expertID != "" {
				if n := conversationEntriesTurnCount(mem.Load(expertTaskSessionUserID(expertID, key))); n > total {
					total = n
				}
			}
		}
		if pending := peekCloudWorkspacePendingSession(key); pending != nil {
			if n := len(projectConversationHistoryFromTabSession(pending.Conversation)); n > total {
				total = n
			}
		}
		counts[key] = total
	}
	return counts
}

func bubaoTaskStatusFromRow(a *App, path string, row ProjectSearchResult) string {
	if a != nil && path != "" {
		if view, known := a.mcpViewFromRegistry(path); known {
			if word := bubaoTaskStateWord(view.Status); word != "" {
				return word
			}
		}
	}
	if row.ActiveWorkflow != nil {
		ws := strings.ToLower(strings.TrimSpace(row.ActiveWorkflow.Status))
		switch ws {
		case "running", "in_progress", "active":
			return "进行中"
		case "paused":
			return "已暂停"
		case "failed", "error":
			return "需要处理"
		case "cancelled", "canceled":
			return "已取消"
		case "completed", "done":
			return "已完成"
		}
	}
	if row.HasOutput {
		return "已完成"
	}
	return "待处理"
}

func bubaoShortTimestamp(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Local().Format("2006-01-02 15:04")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("2006-01-02 15:04")
	}
	return truncateDeleteRunes(s, 19)
}

func bubaoWorkingDirLabel(workingDir string) string {
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return ""
	}
	cleaned := strings.TrimRight(strings.ReplaceAll(dir, "\\", "/"), "/")
	if cleaned == "" {
		return ""
	}
	base := filepath.Base(cleaned)
	if base == "." || base == "/" {
		return ""
	}
	return truncateDeleteRunes(base, 40)
}

func bubaoVisibleTaskTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		// 过滤内部路径或系统标签，只保留语义标签（如 cloud/remote/coding/manual）。
		if strings.ContainsAny(t, `/\`) || strings.HasPrefix(t, "working_dir:") || strings.HasPrefix(t, "recent_task") {
			continue
		}
		lower := strings.ToLower(t)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, truncateDeleteRunes(t, 24))
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func (a *App) bubaoEnrichDeleteCandidates(candidates []BubaoDeleteCandidate) []BubaoDeleteCandidate {
	limit := len(candidates)
	if limit > bubaoDeleteSelectMaxRows {
		limit = bubaoDeleteSelectMaxRows
	}
	paths := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		if p := normalizeProjectSessionPath(candidates[i].ProjectPath); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return candidates
	}
	msgCounts := a.bubaoTaskChatMessageCounts(paths)
	needsListLookup := false
	for i := 0; i < limit; i++ {
		if normalizeProjectSessionPath(candidates[i].ProjectPath) == "" {
			continue
		}
		if strings.TrimSpace(candidates[i].Status) == "" ||
			(strings.TrimSpace(candidates[i].CreatedAt) == "" && strings.TrimSpace(candidates[i].LastActivity) == "") {
			needsListLookup = true
			break
		}
	}
	var rowsByPath map[string]ProjectSearchResult
	if needsListLookup && a.memoryStore != nil {
		rowsByPath = make(map[string]ProjectSearchResult)
		for _, row := range a.ListTasks(500) {
			if key := normalizeProjectSessionPath(row.ProjectPath); key != "" {
				rowsByPath[key] = row
			}
		}
	}
	out := make([]BubaoDeleteCandidate, len(candidates))
	copy(out, candidates)
	for i := 0; i < limit; i++ {
		key := normalizeProjectSessionPath(out[i].ProjectPath)
		if key == "" {
			continue
		}
		if count, ok := msgCounts[key]; ok {
			if out[i].MessageCount == nil {
				c := count
				out[i].MessageCount = &c
			}
			if out[i].HasChat == nil {
				hc := count > 0
				out[i].HasChat = &hc
			}
		}
		if row, ok := rowsByPath[key]; ok {
			if strings.TrimSpace(out[i].Status) == "" {
				out[i].Status = bubaoTaskStatusFromRow(a, key, row)
			}
			if strings.TrimSpace(out[i].CreatedAt) == "" {
				out[i].CreatedAt = row.CreatedAt
			}
			if strings.TrimSpace(out[i].LastActivity) == "" {
				out[i].LastActivity = row.LastActivity
			}
			if strings.TrimSpace(out[i].WorkingDir) == "" {
				out[i].WorkingDir = row.WorkingDir
			}
			if !out[i].Pinned && row.Pinned {
				out[i].Pinned = true
			}
			if out[i].HasOutput == nil {
				ho := row.HasOutput
				out[i].HasOutput = &ho
			}
			if strings.TrimSpace(out[i].Preview) == "" {
				out[i].Preview = row.Preview
			}
			if len(out[i].Tags) == 0 && len(row.Tags) > 0 {
				out[i].Tags = row.Tags
			}
		} else if strings.TrimSpace(out[i].Status) == "" {
			if view, known := a.mcpViewFromRegistry(key); known {
				out[i].Status = bubaoTaskStateWord(view.Status)
			}
		}
	}
	return out
}

func buildBubaoDeleteSelectPrompts(req BubaoDeleteSelectRequest) (string, string) {
	systemPrompt := `You select which tasks from the provided list match the user's deletion request.
Rules:
1. Understand ANY language (Chinese, English, Japanese, Korean, mixed, colloquial, semantic categories, time ranges, status, project/folder, pinned state, chat message count, exclusions like "keep the latest" or "keep pinned").
2. Use the provided task metadata fields:
   - messages / empty_chat: "空任务" / "没有聊天记录的任务" / "empty tasks" means messages=0 (empty_chat=true).
   - created / updated: compare against Current time for relative time filters ("今天", "昨天", "一周前", "older than 7 days", "latest 3").
   - status: task state (进行中, 已完成, 待处理, 已暂停, 需要处理, 已取消).
   - project: working directory folder name.
   - pinned: whether the task is pinned.
   - preview / tags: content snippet and task tags (e.g. cloud, remote, coding).
3. ONLY return IDs that appear verbatim in the provided list. Never invent IDs.
4. If no task matches, return an empty ids array.
5. "summary" MUST be a SHORT noun phrase (2-12 chars in the user's language, e.g. "空任务", "天气相关", "一周前的任务"). NEVER put a sentence or error explanation in "summary".
6. Only fill "note" if the user's criterion truly cannot be determined from the available fields or needs a brief 1-sentence reminder; otherwise omit "note" or leave it empty.
7. Reply with strict JSON only (no markdown fences, no commentary):
{"ids":["id1","id2"],"summary":"short noun label","note":""}`

	var b strings.Builder
	b.WriteString("Current time: ")
	b.WriteString(bubaoDeleteSelectNow().Local().Format("2006-01-02 15:04"))
	b.WriteString("\nUser request: ")
	b.WriteString(strings.TrimSpace(req.Text))
	if lang := strings.TrimSpace(req.Lang); lang != "" {
		b.WriteString("\nUI language: ")
		b.WriteString(lang)
	}
	b.WriteString("\n\nTasks:\n")
	limit := len(req.Candidates)
	if limit > bubaoDeleteSelectMaxRows {
		limit = bubaoDeleteSelectMaxRows
	}
	for i := 0; i < limit; i++ {
		c := req.Candidates[i]
		name := truncateDeleteRunes(c.Name, bubaoDeleteSelectMaxRunes)
		fmt.Fprintf(&b, "- id=%s | name=%s", c.ID, name)
		if status := strings.TrimSpace(c.Status); status != "" {
			fmt.Fprintf(&b, " | status=%s", status)
		}
		if c.MessageCount != nil {
			fmt.Fprintf(&b, " | messages=%d | empty_chat=%t", *c.MessageCount, *c.MessageCount == 0)
		} else if c.HasChat != nil {
			fmt.Fprintf(&b, " | empty_chat=%t", !*c.HasChat)
		}
		if created := bubaoShortTimestamp(c.CreatedAt); created != "" {
			fmt.Fprintf(&b, " | created=%s", created)
		}
		if updated := bubaoShortTimestamp(c.LastActivity); updated != "" {
			fmt.Fprintf(&b, " | updated=%s", updated)
		}
		if proj := bubaoWorkingDirLabel(c.WorkingDir); proj != "" {
			fmt.Fprintf(&b, " | project=%s", proj)
		}
		if c.Pinned {
			b.WriteString(" | pinned=true")
		}
		if tags := bubaoVisibleTaskTags(c.Tags); len(tags) > 0 {
			fmt.Fprintf(&b, " | tags=%s", strings.Join(tags, ","))
		}
		if preview := truncateDeleteRunes(strings.ReplaceAll(strings.ReplaceAll(c.Preview, "\n", " "), "\r", " "), bubaoDeleteSelectMaxPreview); preview != "" && preview != name {
			fmt.Fprintf(&b, " | preview=%s", preview)
		}
		b.WriteByte('\n')
	}
	return systemPrompt, b.String()
}

func deleteSummaryLooksLikeExplanation(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"无法", "不能", "因为", "缺少", "没有提供", "cannot", "unable", "because", "missing", "not provided"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	runes := []rune(trimmed)
	if len(runes) > 20 && strings.ContainsAny(trimmed, "，。；：,.;:") {
		return true
	}
	return false
}

func parseBubaoDeleteSelectJSON(raw string) ([]string, string, string, error) {
	cleaned := strings.TrimSpace(raw)
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			cleaned = cleaned[start : end+1]
		}
	}
	var parsed struct {
		IDs     []string `json:"ids"`
		Summary string   `json:"summary"`
		Note    string   `json:"note"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return nil, "", "", err
	}
	summary := strings.TrimSpace(parsed.Summary)
	note := truncateDeleteRunes(parsed.Note, bubaoDeleteSelectMaxNote)
	// 防御：如果模型仍把长句解释塞进了 summary，把它挪到 note，绝不拼进「没有找到和「...」相关的任务」。
	if len(parsed.IDs) == 0 && deleteSummaryLooksLikeExplanation(summary) {
		if note == "" {
			note = truncateDeleteRunes(summary, bubaoDeleteSelectMaxNote)
		}
		summary = ""
	}
	return parsed.IDs, truncateDeleteRunes(summary, bubaoDeleteSelectMaxSummary), note, nil
}

// BubaoSelectDeleteTargets 用模型按任意语言语义与任务元数据挑选待删除任务，并经宿主白名单过滤。
func (a *App) BubaoSelectDeleteTargets(req BubaoDeleteSelectRequest) BubaoDeleteSelectResult {
	text := strings.TrimSpace(req.Text)
	if text == "" || len(req.Candidates) == 0 {
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "empty_input"}
	}
	cfg, ok := bubaoDeleteSelectConfig(a)
	if !ok {
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "no_model"}
	}

	req.Candidates = bubaoEnrichDeleteCandidatesFn(a, req.Candidates)

	limit := len(req.Candidates)
	if limit > bubaoDeleteSelectMaxRows {
		limit = bubaoDeleteSelectMaxRows
	}
	allow := make(map[string]struct{}, limit)
	for i := 0; i < limit; i++ {
		if id := strings.TrimSpace(req.Candidates[i].ID); id != "" {
			allow[id] = struct{}{}
		}
	}

	sysPrompt, userPrompt := buildBubaoDeleteSelectPrompts(req)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoDeleteSelectTimeout)
	defer cancel()

	raw, err := bubaoDeleteSelectAskLLM(ctx, a, cfg, sysPrompt, userPrompt)
	if err != nil {
		log.Printf("[bubao] delete-select fallback reason=model_error err=%v candidates=%d", err, limit)
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "model_error"}
	}
	rawIDs, summary, note, err := parseBubaoDeleteSelectJSON(raw)
	if err != nil {
		log.Printf("[bubao] delete-select fallback reason=invalid_json candidates=%d", limit)
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "invalid_json"}
	}

	// 宿主白名单硬校验：只保留清单里真实存在的 id，去重保序。
	seen := make(map[string]bool, len(rawIDs))
	matched := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if _, exists := allow[id]; !exists {
			continue
		}
		seen[id] = true
		matched = append(matched, id)
	}
	log.Printf("[bubao] delete-select used=true candidates=%d matched=%d summary=%q note=%q", limit, len(matched), summary, note)
	return BubaoDeleteSelectResult{
		IDs:     matched,
		Summary: summary,
		Note:    note,
		Used:    true,
	}
}
