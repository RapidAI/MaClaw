package guiapp

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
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
//   - 结论：布宝自己用模型写的一段话，说清楚这一轮到底怎么样；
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
	// bubaoReportModelInputMaxRunes bounds what the model reads. Two or
	// three sentences of conclusion do not need the whole transcript, and
	// a shorter prompt is a cheaper and faster one.
	bubaoReportModelInputMaxRunes = 1500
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

// bubaoReportClipRunes bounds a string by rune count and marks the cut: a
// report that ends mid-sentence has to say so.
//
// It trims and adds the ellipsis, which clipBubaoRunes does not: the
// report's words go straight to the user, and a half sentence with no
// mark reads as broken.
func bubaoReportClipRunes(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}

// bubaoReportBody is what the task said about this round.
//
// The MCP view carries a short result; the transcript carries the whole
// thing. Which one counts as "the answer" depends on how the round ended:
// a round that broke is described by its error, a round that finished is
// described by its last reply.
func bubaoReportBody(items []ProjectConversationHistoryItem, view mcpTaskView, reason string) string {
	transcript := func() string {
		for i := len(items) - 1; i >= 0; i-- {
			role := strings.ToLower(strings.TrimSpace(items[i].Role))
			if role != "assistant" {
				continue
			}
			// A planning echo only repeats the reasoning of a tool turn.
			// It is not the task's answer to the user.
			if items[i].planningEcho {
				continue
			}
			if text := strings.TrimSpace(items[i].Content); text != "" {
				return bubaoReportClipRunes(text, bubaoReportBodyMaxRunes)
			}
		}
		return ""
	}
	switch reason {
	case bubaoReasonFailed, bubaoReasonStalled, bubaoReasonTakeover:
		// The error is what the user has to act on.
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoReportClipRunes(detail, bubaoReportBodyMaxRunes)
		}
		if text := transcript(); text != "" {
			return text
		}
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoReportClipRunes(text, bubaoReportBodyMaxRunes)
		}
		return ""
	default:
		if text := transcript(); text != "" {
			return text
		}
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoReportClipRunes(text, bubaoReportBodyMaxRunes)
		}
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoReportClipRunes(detail, bubaoReportBodyMaxRunes)
		}
		return ""
	}
}

// bubaoReportMainArtifactExts are the suffixes of a finished deliverable:
// the file the task was asked to produce (a PPT, a document, a video), not
// the intermediate renders it passed along the way. Suffixes are the whole
// signal, so the set stays conservative: .md is as often a working note as
// a deliverable, and ranking it up would push an actual poster.png down —
// an md-only deliverable keeps its natural order instead.
var bubaoReportMainArtifactExts = map[string]bool{
	"pptx": true, "ppt": true, "key": true,
	"docx": true, "doc": true, "wps": true,
	"xlsx": true, "xls": true,
	"pdf":  true,
	"html": true, "htm": true,
	"zip":  true, "epub": true,
	"mp4": true, "mov": true, "mp3": true, "wav": true,
}

// bubaoReportArtifactExt is the lowercased suffix of one path, whatever
// separator it uses.
func bubaoReportArtifactExt(path string) string {
	name := bubaoReportFileName(path)
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

// bubaoReportArtifactRank puts a finished deliverable (0) ahead of the
// intermediate files that produced it (1). Everything past the main
// deliverables keeps the order the transcript wrote it in.
func bubaoReportArtifactRank(path string) int {
	if bubaoReportMainArtifactExts[bubaoReportArtifactExt(path)] {
		return 0
	}
	return 1
}

// bubaoReportAttachments lists the files this task delivered.
//
// The files come from the transcript's assistant rows, the same source the
// task interface's 产出物 card reads. A remote task's files live on the
// other machine: they are listed, but marked so the UI does not offer to
// open them here.
//
// It also returns how many files there were in all. The list is capped, the
// count is not: a report that quietly drops files reads as "these are all
// of them", and that is a lie.
func bubaoReportAttachments(items []ProjectConversationHistoryItem, remote bool) ([]map[string]any, int) {
	var out []map[string]any
	seen := map[string]bool{}
	total := 0
	for _, item := range bubaoReportRoundItems(items) {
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
			total++
			entry := map[string]any{
				"name": bubaoReportFileName(trimmed),
				"path": trimmed,
			}
			if remote {
				entry["remote"] = true
			}
			out = append(out, entry)
		}
	}
	// 主产物排第一：任务先写过程文件（PPT 的每页配图），最后才把成品
	// 组装出来；照对话顺序列，成品落在最后，件数一多还会整个被上限截
	// 掉。先按「是不是成品」稳定排序（同一档保持对话顺序），再套上限
	// —— 成品不会因为列得晚而丢掉。
	sort.SliceStable(out, func(left, right int) bool {
		leftPath, _ := out[left]["path"].(string)
		rightPath, _ := out[right]["path"].(string)
		return bubaoReportArtifactRank(leftPath) < bubaoReportArtifactRank(rightPath)
	})
	// 超过上限的文件不列，但要记进总数：卡片上得说清楚还有几个没列出
	// 来，不能让人以为就这些。
	if len(out) > bubaoReportMaxAttachments {
		out = out[:bubaoReportMaxAttachments]
	}
	return out, total
}

// bubaoReportRoundItems returns the messages belonging to the latest
// assistant round (starting at the last user turn that precedes the last
// assistant turn). Earlier rounds already have their own report cards, so
// their deliverables are not re-listed on a retry round.
func bubaoReportRoundItems(items []ProjectConversationHistoryItem) []ProjectConversationHistoryItem {
	lastAssistant := -1
	for i := len(items) - 1; i >= 0; i-- {
		if strings.ToLower(strings.TrimSpace(items[i].Role)) == "assistant" {
			lastAssistant = i
			break
		}
	}
	if lastAssistant < 0 {
		return nil
	}
	start := 0
	for i := lastAssistant - 1; i >= 0; i-- {
		if strings.ToLower(strings.TrimSpace(items[i].Role)) == "user" {
			start = i
			break
		}
	}
	return items[start:]
}

// bubaoReportNeedsConclusion reports whether the report should ask the model
// for a conclusion paragraph. An improving report whose status sentence already
// renders gap or next_step skips the call to avoid repeating the same text.
func bubaoReportNeedsConclusion(reason string, extra map[string]any) bool {
	if reason == bubaoReasonImproving &&
		(bubaoReportExtraText(extra, "gap") != "" || bubaoReportExtraText(extra, "next_step") != "") {
		return false
	}
	return true
}

// emitBubaoTaskReport sends the rich report: the conclusion, the complete
// answer and the delivered files.
//
// It runs off the poll. The status already went out; a slow model must not
// hold up the other tasks, and the user should not wait for a paragraph
// before the board flips.
func (a *App) emitBubaoTaskReport(view mcpTaskView, reason string, extra map[string]any) {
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
	// 脱管，但要**记着**：它读的是替身（包级变量），测试换回替身之前要能等它。
	bubaoBackgroundWg.Add(1)
	go func() {
		defer bubaoBackgroundWg.Done()
		items := bubaoReportHistoryFunc(a, path)
		body := bubaoReportBody(items, view, reason)
		remote := strings.TrimSpace(view.RemoteHost) != ""
		attachments, attachmentsTotal := bubaoReportAttachments(items, remote)
		// 任务挂着工作线时，交付的文件登记进该工作线的资料索引。
		a.bubaoLineRecordTaskMaterials(view.ProjectPath, attachments)
		goal := bubaoWatchGoalFor(path)
		lang := bubaoReportLanguage(goal+"\n"+body, a.bubaoReportAppLanguage())
		conclusion := ""
		if bubaoReportNeedsConclusion(reason, extra) {
			ctx, cancel := context.WithTimeout(context.Background(), bubaoReportTimeout)
			conclusion = a.bubaoReportConclusion(ctx, lang, name, goal, body, reason, extra)
			cancel()
		}
		a.emitEvent(EventBubaoTaskStatus, bubaoReportPayload(view, reason, name, path, body, conclusion, attachments, attachmentsTotal, extra))
	}()
}

// bubaoReportPayload is the enriched report the frontend folds into the
// bubble it already showed.
//
// The dedup key is built from the task, the run and the reason, so this
// payload must carry exactly the same run and reason as the status that
// went out first. A different run id here would open a second bubble and
// say the same thing twice.
func bubaoReportPayload(view mcpTaskView, reason, name, path, body, conclusion string, attachments []map[string]any, attachmentsTotal int, extra map[string]any) map[string]any {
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
		// 一共交付了多少个：列出来的只是前面这些，剩下还有几个也要说清楚。
		"attachments_total":     attachmentsTotal,
		"attachments_truncated": attachmentsTotal > len(attachments),
		"enriched":              true,
	}
	// 改进循环的细节跟着走：结论模型要拿它们说话，前端合并时也要留着。
	for key, value := range extra {
		payload[key] = value
	}
	return payload
}

// bubaoReportConclusion asks 布宝's own model what happened, in a few
// sentences.
//
// It never fails the report: a model that is throttled, down or careless
// leaves the report without a conclusion, and the task's own answer still
// stands in the card.
func (a *App) bubaoReportConclusion(ctx context.Context, lang, name, goal, body, reason string, extra map[string]any) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	cfg, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return ""
	}
	conclusion, err := a.bubaoReportAsk(ctx, cfg, lang, name, goal, body, reason, extra)
	if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		// The pinned model is throttled or down: the settings promise a
		// fall back to MaClaw official auto, so try that once.
		if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
			log.Printf("[bubao] report conclusion falls back to official auto: %v", err)
			conclusion, err = a.bubaoReportAsk(ctx, fallback, lang, name, goal, body, reason, extra)
		}
	}
	if err != nil {
		log.Printf("[bubao] report conclusion failed: %v", err)
		return ""
	}
	return sanitizeBubaoReportConclusion(conclusion)
}

// bubaoReportAsk sends one conclusion request and reads the raw model text.
func (a *App) bubaoReportAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, lang, name, goal, body, reason string, extra map[string]any) (string, error) {
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoReportSystemPrompt(lang, reason)},
		map[string]string{"role": "user", "content": bubaoReportFactSheet(name, goal, body, reason, extra)},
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
func bubaoReportSystemPrompt(lang, reason string) string {
	language := bubaoReplyLanguage(lang)
	return "你是布宝，MaClaw 的管家助手。你交待出去的任务这一轮结束了，你要向用户汇报。\n\n" +
		"规则如下：\n" +
		"- 用" + language + "写 2 到 3 句话：" + bubaoReportConclusionBrief(reason) + "\n" +
		"- 不要复述用户当初的要求，不要用「任务完成了」这种空话开头，直接讲结果。\n" +
		"- 不要 Markdown、不要标题、不要列表、不要代码块、不要表情。\n" +
		"- " + bubaoReplyTermRule(language) + "\n" +
		"- 只输出这几句话本身，不要解释，不要在前后加引号。"
}

// bubaoReportConclusionBrief says what this round's conclusion must talk
// about.
//
// A failure is not a success: telling the user what "got done" about a
// round that broke would be a lie, so each ending gets its own brief.
func bubaoReportConclusionBrief(reason string) string {
	switch reason {
	case bubaoReasonFailed:
		return "说清楚这件事为什么没成、错在哪里、用户接下来该做什么。"
	case bubaoReasonStalled:
		return "说清楚这件事卡在了哪里、为什么没有进展、用户接下来该做什么。"
	case bubaoReasonAttention:
		return "说清楚这件事进行到哪一步、现在在等用户做什么。"
	case bubaoReasonUnimprovable:
		return "说清楚试过之后仍然差在哪里、为什么改不动、用户接下来该做什么。"
	case bubaoReasonImproved:
		return "说清楚改了什么、这一遍做成了什么、结果是什么。"
	case bubaoReasonImproving:
		return "说清楚这一版的结果差在哪、缺什么，以及布宝接下来要让任务做什么。"
	case bubaoReasonTakeover:
		return "说清楚重试了几次仍然卡在哪里、为什么布宝改不动、用户接下来该亲自做什么来接管这件事。"
	default:
		return "说清楚这件事做完了什么、结果是什么、用户接下来能拿到什么。"
	}
}

// bubaoReportFactSheet is what the model gets to look at.
//
// The label of the body follows the ending: calling a failure "任务的结果"
// invites the model to write a success story about it.
//
// The improvement details come along too: what is missing, what 布宝 is about
// to make the task do, and what was changed. Without them the model is asked
// to talk about 「差在哪」while being given no idea what is missing — and it
// makes one up.
func bubaoReportFactSheet(name, goal, body, reason string, extra map[string]any) string {
	var lines []string
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		lines = append(lines, "任务名："+trimmed)
	}
	if trimmed := strings.TrimSpace(goal); trimmed != "" {
		lines = append(lines, "用户的要求："+bubaoReportClipRunes(trimmed, bubaoReportGoalMaxRunes))
	}
	lines = append(lines, bubaoReportBodyLabel(reason)+"："+bubaoReportClipRunes(body, bubaoReportModelInputMaxRunes))
	if gap := bubaoReportExtraText(extra, "gap"); gap != "" {
		lines = append(lines, "差在哪："+gap)
	}
	if next := bubaoReportExtraText(extra, "next_step"); next != "" {
		lines = append(lines, "布宝接下来让任务做什么："+next)
	}
	if summary := bubaoReportExtraText(extra, "summary"); summary != "" {
		label := "改了什么"
		if reason == bubaoReasonUnimprovable {
			label = "为什么改不动"
		}
		lines = append(lines, label+"："+summary)
	}
	return strings.Join(lines, "\n")
}

// bubaoReportExtraText reads one text field out of a report's extras.
func bubaoReportExtraText(extra map[string]any, key string) string {
	if extra == nil {
		return ""
	}
	text, _ := extra[key].(string)
	return strings.TrimSpace(text)
}

// bubaoReportBodyLabel names what the model is looking at.
func bubaoReportBodyLabel(reason string) string {
	switch reason {
	case bubaoReasonFailed:
		return "失败的原因"
	case bubaoReasonStalled:
		return "卡住的地方"
	case bubaoReasonAttention:
		return "当前的进展"
	case bubaoReasonUnimprovable:
		return "试过之后的结果"
	case bubaoReasonImproved:
		return "这一遍的结果"
	case bubaoReasonImproving:
		return "这一版的结果"
	case bubaoReasonTakeover:
		return "重试之后仍然失败的原因"
	default:
		return "任务的结果"
	}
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
