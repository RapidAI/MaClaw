package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝删除目标判读（语言无关）：
//
// 不使用关键词/正则词表剥词，而是把任务清单（id + name + status）和用户原话
// 交给布宝自己的模型做一次轻量判断，再由宿主白名单校验每一个返回 id。
// 任意语言、语义归类（如「编程相关」「天气类」「保留最新那件」）都能自然处理；
// 模型不可用、超时或返回非法 JSON 时如实返回 used=false，绝不猜测或误删。

const (
	bubaoDeleteSelectTimeout    = 15 * time.Second
	bubaoDeleteSelectMaxRows    = 200
	bubaoDeleteSelectMaxRunes   = 80
	bubaoDeleteSelectMaxSummary = 60
)

// BubaoDeleteCandidate 是传给模型的单条候选任务（不含绝对父路径）。
type BubaoDeleteCandidate struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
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
	Used    bool     `json:"used"`
	Reason  string   `json:"reason,omitempty"`
}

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
	client := &http.Client{Timeout: bubaoDeleteSelectTimeout}
	return bubaoBoardIntentAskLLM(ctx, a, cfg, messages, client)
}

func truncateDeleteRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}

func buildBubaoDeleteSelectPrompts(req BubaoDeleteSelectRequest) (string, string) {
	systemPrompt := `You select which tasks from the provided list match the user's deletion request.
Rules:
1. Understand ANY language (Chinese, English, Japanese, Korean, mixed, colloquial, semantic categories, exclusions like "keep the latest").
2. ONLY return IDs that appear verbatim in the provided list. Never invent IDs.
3. If no task matches, return an empty ids array.
4. Reply with strict JSON only (no markdown fences, no commentary):
{"ids":["id1","id2"],"summary":"short label for what was matched in the user's language"}`

	var b strings.Builder
	b.WriteString("User request: ")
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
		status := strings.TrimSpace(c.Status)
		if status != "" {
			fmt.Fprintf(&b, "- id=%s | name=%s | status=%s\n", c.ID, name, status)
		} else {
			fmt.Fprintf(&b, "- id=%s | name=%s\n", c.ID, name)
		}
	}
	return systemPrompt, b.String()
}

func parseBubaoDeleteSelectJSON(raw string) ([]string, string, error) {
	cleaned := strings.TrimSpace(raw)
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			cleaned = cleaned[start : end+1]
		}
	}
	var parsed struct {
		IDs     []string `json:"ids"`
		Summary string   `json:"summary"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return nil, "", err
	}
	return parsed.IDs, truncateDeleteRunes(parsed.Summary, bubaoDeleteSelectMaxSummary), nil
}

// BubaoSelectDeleteTargets 用模型按任意语言语义挑选待删除任务，并经宿主白名单过滤。
func (a *App) BubaoSelectDeleteTargets(req BubaoDeleteSelectRequest) BubaoDeleteSelectResult {
	text := strings.TrimSpace(req.Text)
	if text == "" || len(req.Candidates) == 0 {
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "empty_input"}
	}
	cfg, ok := bubaoDeleteSelectConfig(a)
	if !ok {
		return BubaoDeleteSelectResult{IDs: []string{}, Used: false, Reason: "no_model"}
	}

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
	rawIDs, summary, err := parseBubaoDeleteSelectJSON(raw)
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
	log.Printf("[bubao] delete-select used=true candidates=%d matched=%d summary=%q", limit, len(matched), summary)
	return BubaoDeleteSelectResult{
		IDs:     matched,
		Summary: summary,
		Used:    true,
	}
}
