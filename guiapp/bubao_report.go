package guiapp

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// 布宝的任务完成报告。
//
// 任务跑完只说一句「完成了」是不够的：用户要的是结果。这一层负责把
// 结果凑齐，再交给前端摆成一张卡片：
//
//   - 结论：布宝自己用模型写的一段话，说清楚这件事做成了什么；
//   - 完整回答：任务自己最后那一条回复，不截断；
//   - 产出物：任务这一轮交付的文件，用户点开就能用；
//   - 状态：跑完了、没成功、卡住了、在等人。
//
// 状态先走 bubao_watch.go 的那条同步事件（板面立刻翻状态），这份富
// 汇报随后补发：同一个任务、同一轮、同一个原因，前端据此把它并进已经
// 那一条，而不是再报一次。
//
// 摘要在轮询之外做。模型慢一点不能拖住别的任务，也不能拖住状态本身。

const (
	// bubaoReportTimeout bounds the conclusion call.
	bubaoReportTimeout = 20 * time.Second
	// bubaoReportConclusionMaxRunes bounds the conclusion.
	bubaoReportConclusionMaxRunes = 400
	// bubaoReportBodyMaxRunes bounds the complete answer carried along.
	bubaoReportBodyMaxRunes = 6000
	// bubaoReportMaxAttachments bounds how many delivered files the report
	// lists. A task that produced a hundred files still reads as a report.
	bubaoReportMaxAttachments = 12
	// bubaoReportGoalMaxRunes bounds the requirement text sent to the model.
	bubaoReportGoalMaxRunes = 800
)

// bubaoReportFence is the markdown code fence. It is spelled out so the
// guard below never has to carry a backtick.
const bubaoReportFence = "\x60\x60\x60"

// errBubaoReportEmpty says the model answered with nothing at all.
var errBubaoReportEmpty = errors.New("bubao report: empty response")

// bubaoReportHistoryFunc loads one task's transcript. Tests replace it: the
// real one walks the conversation memory, which a bare App cannot serve.
var bubaoReportHistoryFunc = func(a *App, path string) []ProjectConversationHistoryItem {
	if a == nil {
		return nil
	}
	return a.LoadProjectConversationHistory(path)
}

// bubaoReportFileName is the file name of a path, whatever separator it uses.
func bubaoReportFileName(path string) string {
	trimmed := strings.TrimSpace(path)
	trimmed = strings.TrimRight(trimmed, "/\\")
	if trimmed == "" {
		return ""
	}
	slash := strings.LastIndexAny(trimmed, "/\\")
	if slash < 0 {
		return trimmed
	}
	return trimmed[slash+1:]
}

// bubaoReportIdentity is the de-duplication key of one delivered file.
func bubaoReportIdentity(path string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"))
}

// bubaoReportBody is the task's own complete answer.
//
// The MCP view carries a short result; the transcript carries the whole
// thing. The transcript wins when it has one: the user asked for the
// result, not a teaser.
func bubaoReportBody(items []ProjectConversationHistoryItem, view mcpTaskView) string {
	for i := len(items) - 1; i >= 0; i-- {
		role := strings.ToLower(strings.TrimSpace(items[i].Role))
		if role != "assistant" {
			continue
		}
		if text := strings.TrimSpace(items[i].Content); text != "" {
			return clipBubaoRunes(text, bubaoReportBodyMaxRunes)
		}
	}
	if text := strings.TrimSpace(view.Text); text != "" {
		return clipBubaoRunes(text, bubaoReportBodyMaxRunes)
	}
	return ""
}

// bubaoReportAttachments lists the files this task delivered.
//
// The files come from the transcript's assistant rows, the same source the
// task interface's 产出物 card reads. A remote task's files live on the
// other machine: they are listed, but marked so the UI does not offer to
// open them here.
func bubaoReportAttachments(items []ProjectConversationHistoryItem, remote bool) []map[string]any {
	var out []map[string]any
	seen := map[string]bool{}
	for _, item := range items {
		// Only the task's own turns deliver files. A user turn carries the
		// file the user handed in — the user already knows that one, and
		// this list is what the task produced.
		if strings.ToLower(strings.TrimSpace(item.Role)) != "assistant" {
			continue
		}
		for _, file := range item.LocalFilePaths {
			trimmed := strings.TrimSpace(file)
			if trimmed == "" {
				continue
			}
			key := bubaoReportIdentity(trimmed)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			entry := map[string]any{
				"name": bubaoReportFileName(trimmed),
				"path": trimmed,
			}
			if remote {
				entry["remote"] = true
			}
			out = append(out, entry)
			if len(out) >= bubaoReportMaxAttachments {
				return out
			}
		}
	}
	return out
}

// emitBubaoTaskReport sends the rich report: the conclusion, the complete
// answer and the delivered files.
//
// It runs off the poll. The status already went out; a slow model must not
// hold up the other tasks, and the user should not wait for a paragraph
// before the board flips.
func (a *App) emitBubaoTaskReport(view mcpTaskView, reason string) {
	if a == nil {
		return
	}
	path := normalizeProjectSessionPath(view.ProjectPath)
	if path == "" {
		return
	}
	if reason == bubaoReasonCancelled {
		// A cancelled task has no result to summarize.
		return
	}
	name := strings.TrimSpace(view.Name)
	if name == "" {
		name = bubaoReportFileName(path)
	}
	go func() {
		items := bubaoReportHistoryFunc(a, path)
		body := bubaoReportBody(items, view)
		remote := strings.TrimSpace(view.RemoteHost) != ""
		attachments := bubaoReportAttachments(items, remote)
		goal := bubaoWatchGoalFor(path)
		lang := bubaoReportLanguage(goal+"\n"+body, a.bubaoReportAppLanguage())
		ctx, cancel := context.WithTimeout(context.Background(), bubaoReportTimeout)
		defer cancel()
		conclusion := a.bubaoReportConclusion(ctx, lang, name, goal, body)
		payload := map[string]any{
			"project_path": path,
			"name":         name,
			"reason":       reason,
			"mcp_status":   strings.TrimSpace(view.Status),
			"text":         bubaoWatchReportText(view, reason),
			"run_id":       strings.TrimSpace(view.RunID),
			"finished_at":  strings.TrimSpace(view.FinishedAt),
			"body":         body,
			"conclusion":   conclusion,
			"attachments":  attachments,
			"enriched":     true,
		}
		a.emitEvent(EventBubaoTaskStatus, payload)
	}()
}

// bubaoReportConclusion asks 布宝's own model what happened, in a few
// sentences.
//
// It never fails the report: a model that is throttled, down or careless
// leaves the report without a conclusion, and the task's own answer still
// stands in the card.
func (a *App) bubaoReportConclusion(ctx context.Context, lang, name, goal, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	cfg, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return ""
	}
	conclusion, err := a.bubaoReportAsk(ctx, cfg, lang, name, goal, body)
	if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		// The pinned model is throttled or down: the settings promise a
		// fall back to MaClaw official auto, so try that once.
		if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
			log.Printf("[bubao] report conclusion falls back to official auto: %v", err)
			conclusion, err = a.bubaoReportAsk(ctx, fallback, lang, name, goal, body)
		}
	}
	if err != nil {
		log.Printf("[bubao] report conclusion failed: %v", err)
		return ""
	}
	return sanitizeBubaoReportConclusion(conclusion)
}

// bubaoReportAsk sends one conclusion request and reads the raw model text.
func (a *App) bubaoReportAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, lang, name, goal, body string) (string, error) {
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoReportSystemPrompt(lang)},
		map[string]string{"role": "user", "content": bubaoReportFactSheet(name, goal, body)},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-report"})
	client := &http.Client{Timeout: bubaoReportTimeout}
	resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoReportTimeout)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errBubaoReportEmpty
	}
	return resp.Content, nil
}

// bubaoReportSystemPrompt tells the model who it is and what it may not do.
//
// A conclusion is a summary of what happened, not a second copy of the
// task's answer and not a promise about the future.
func bubaoReportSystemPrompt(lang string) string {
	language := bubaoReplyLanguage(lang)
	return "你是布宝，MaClaw 的管家助手。你交待出去的任务刚跑完，你要向用户汇报结果。\n\n" +
		"规则如下：\n" +
		"- 用" + language + "写 2 到 3 句话：说清楚这件事做完了什么、结果是什么、用户接下来能拿到什么。\n" +
		"- 不要复述用户当初的要求，不要用「任务完成了」这种空话开头，直接讲结果。\n" +
		"- 不要 Markdown、不要标题、不要列表、不要代码块、不要表情。\n" +
		"- " + bubaoReplyTermRule(language) + "\n" +
		"- 只输出这几句话本身，不要解释，不要在前后加引号。"
}

// bubaoReportFactSheet is what the model gets to look at.
func bubaoReportFactSheet(name, goal, body string) string {
	var lines []string
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		lines = append(lines, "任务名："+trimmed)
	}
	if trimmed := strings.TrimSpace(goal); trimmed != "" {
		lines = append(lines, "用户的要求："+clipBubaoRunes(trimmed, bubaoReportGoalMaxRunes))
	}
	lines = append(lines, "任务的结果："+clipBubaoRunes(strings.TrimSpace(body), bubaoReportBodyMaxRunes))
	return strings.Join(lines, "\n")
}

// sanitizeBubaoReportConclusion is the guard on the conclusion.
//
// A conclusion that turns into markdown, or that says 事项 (the word the
// product retired), is not worth showing. The product word is fixed rather
// than rejected: a conclusion is a summary, not a fact sheet, so a stray
// wording slip should not cost the user their report.
func sanitizeBubaoReportConclusion(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.Contains(text, bubaoReportFence) || strings.HasPrefix(text, "#") {
		return ""
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"布宝：", "布寶：", "Bubao:", "Bubao："} {
		text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
	}
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "事項", "任務")
	text = strings.ReplaceAll(text, "事项", "任务")
	if len([]rune(text)) > bubaoReportConclusionMaxRunes {
		text = string([]rune(text)[:bubaoReportConclusionMaxRunes]) + "…"
	}
	return text
}

// bubaoReportLanguage guesses the language the conclusion is written in.
//
// The watcher has no UI language to ask for, so it reads the task's own
// words: Chinese characters mean the user works in Chinese. A task with no
// Chinese at all falls back to the app's language setting.
func bubaoReportLanguage(text, fallback string) string {
	if bubaoReportHasHant(text) {
		return "zh-Hant"
	}
	if bubaoReportHasHan(text) {
		return "zh-Hans"
	}
	normalized := strings.ToLower(strings.TrimSpace(fallback))
	switch {
	case strings.Contains(normalized, "hant"), strings.Contains(normalized, "tw"), strings.Contains(normalized, "hk"):
		return "zh-Hant"
	case strings.HasPrefix(normalized, "zh"):
		return "zh-Hans"
	case strings.HasPrefix(normalized, "en"):
		return "en"
	}
	return "en"
}

// bubaoReportHasHan says the text holds a Chinese ideograph.
func bubaoReportHasHan(text string) bool {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// bubaoReportHasHant says the text holds a traditional-only character. The
// ones picked here never appear in simplified writing.
func bubaoReportHasHant(text string) bool {
	for _, r := range text {
		switch r {
		case '務', '產', '檔', '報', '個', '說', '過', '開', '關', '設', '與', '從', '們', '時', '會', '來', '對', '現', '點', '無', '實', '體', '麼', '讓', '還', '經', '樣', '這':
			return true
		}
	}
	return false
}

// bubaoReportAppLanguage reads the app's own language setting. A config that
// cannot be read is not a reason to fail the report.
func (a *App) bubaoReportAppLanguage() string {
	if a == nil {
		return ""
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.Language)
}
