package guiapp

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// 布宝 says what it will do. The workbench owns the facts; this binding only
// rewrites them into a sentence a person would say. It never decides what
// happens — the host plan stays the truth, and a reply that drops a fact is
// thrown away in favour of the host's own wording.
//
// The turns that wait for a confirmation keep the host's wording: the
// operator has to read that question carefully, and a key can travel in the
// operator's own words.

const (
	// bubaoReplyTimeout bounds the reply model. The host sentence is already
	// on screen, so a slow model costs a call and nothing else.
	bubaoReplyTimeout = 10 * time.Second
	// bubaoReplyMaxRunes keeps the composed line readable in a chat bubble.
	bubaoReplyMaxRunes = 240
	// bubaoReplyGoalMaxRunes bounds the request text sent to the model.
	bubaoReplyGoalMaxRunes = 800
)

// BubaoComposeReplyRequest is the host's fact sheet for one reply.
type BubaoComposeReplyRequest struct {
	// UserText is what the operator typed. It is the task goal as well.
	UserText string `json:"user_text"`
	// Lang is the workbench language: en, zh-Hans, zh-Hant.
	Lang string `json:"lang"`
	// Intent is the steward kind (create_task, schedule, pause, ...).
	Intent string `json:"intent"`
	// TaskName is the board row name for the work being arranged.
	TaskName string `json:"task_name"`
	// Goal is what the task will actually do.
	Goal string `json:"goal"`
	// Files are the attachment names handed to the task.
	Files []string `json:"files"`
	// Schedule is the parsed clock, e.g. 8:30.
	Schedule string `json:"schedule"`
	// Resume lists the open tasks being continued.
	Resume []string `json:"resume"`
	// Place is where the task will run: local, cloud, remote, or mbot.
	Place string `json:"place,omitempty"`
	// Target names the chosen machine, cloud agent, or MBot.
	Target string `json:"target,omitempty"`
	// Required are the fact strings the composed reply must carry verbatim.
	Required []string `json:"required"`
	// Confirm marks a turn that waits for the operator's confirmation.
	Confirm bool `json:"confirm"`
}

// BubaoComposeReplyResult carries the composed sentence. An empty Reply means
// the model did not answer, or its answer did not survive the fact guard, and
// the caller keeps the host's own wording.
type BubaoComposeReplyResult struct {
	Reply  string `json:"reply"`
	Source string `json:"source"`
}

// BubaoComposeReply rewrites one 布宝 reply in 布宝's own voice.
//
// It never fails the turn: any problem returns an empty reply, and the
// workbench keeps the sentence the host wrote.
func (a *App) BubaoComposeReply(req BubaoComposeReplyRequest) BubaoComposeReplyResult {
	if a == nil {
		return BubaoComposeReplyResult{}
	}
	// A confirmation is the operator's to read. It stays exact, and the
	// operator's words may carry a key.
	if req.Confirm {
		return BubaoComposeReplyResult{}
	}
	goal := strings.TrimSpace(req.Goal)
	if goal == "" {
		goal = strings.TrimSpace(req.UserText)
	}
	if goal == "" {
		return BubaoComposeReplyResult{}
	}
	primary, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return BubaoComposeReplyResult{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoReplyTimeout)
	defer cancel()
	reply, err := a.bubaoReplyAsk(ctx, primary, req, goal)
	if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		// The pinned model is throttled or down. The settings promise a fall
		// back to MaClaw official auto, so try that once before giving up.
		if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(primary, fallback) {
			log.Printf("[bubao] reply compose falls back to official auto: %v", err)
			reply, err = a.bubaoReplyAsk(ctx, fallback, req, goal)
		}
	}
	if err != nil {
		log.Printf("[bubao] reply compose failed intent=%s err=%v", req.Intent, err)
		return BubaoComposeReplyResult{}
	}
	clean := sanitizeBubaoReply(reply, req.Lang, req.Required)
	if clean == "" {
		log.Printf("[bubao] reply compose rejected intent=%s", req.Intent)
		return BubaoComposeReplyResult{}
	}
	log.Printf("[bubao] reply composed intent=%s runes=%d", req.Intent, utf8.RuneCountInString(clean))
	return BubaoComposeReplyResult{Reply: clean, Source: "model"}
}

// bubaoReplyAsk sends one reply request and returns the raw model text.
func (a *App) bubaoReplyAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, req BubaoComposeReplyRequest, goal string) (string, error) {
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoReplySystemPrompt(req)},
		map[string]string{"role": "user", "content": bubaoReplyFactSheet(req, goal)},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-reply"})
	client := &http.Client{Timeout: bubaoReplyTimeout}
	resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoReplyTimeout)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("bubao reply: empty response")
	}
	return resp.Content, nil
}

// sameBubaoReplyEndpoint tells two configs apart: a fall back that lands on
// the same endpoint is not a retry.
func sameBubaoReplyEndpoint(a, b corelib.MaclawLLMConfig) bool {
	return strings.TrimSpace(a.URL) == strings.TrimSpace(b.URL) &&
		strings.TrimSpace(a.Model) == strings.TrimSpace(b.Model)
}

// bubaoReplyLLMConfig resolves the model 布宝 is bound to. A nil profile stays
// on MaClaw official auto. A provider row that is gone means there is no
// model to call, and the host wording stands.
func (a *App) bubaoReplyLLMConfig(availability string) (corelib.MaclawLLMConfig, bool) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	var profile *corelib.MaclawLLMProfile
	if cfg.MaclawLLMProfiles != nil {
		profile = cfg.MaclawLLMProfiles.Bubao
	}
	choice := ResolveBubaoAssistantModel(profile, cfg.MaclawLLMProviders, availability)
	provider, ok := resolveMaclawLLMProviderByID(cfg.MaclawLLMProviders, choice.ProviderID)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	resolved := a.materializeMaclawLLMSelection(maclawLLMProfileAssistant, provider, choice.Model)
	if strings.TrimSpace(resolved.URL) == "" || strings.TrimSpace(resolved.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return attachLightweightHubHint(resolved, llm.TaskFast), true
}

// bubaoReplySystemPrompt tells the model who it is and what it may not do.
func bubaoReplySystemPrompt(req BubaoComposeReplyRequest) string {
	language := bubaoReplyLanguage(req.Lang)
	required := "（无）"
	if lines := bubaoRequiredLines(req.Required); len(lines) > 0 {
		required = strings.Join(lines, "\n")
	}
	return "你是布宝，MaClaw 的管家助手。用户把一件事交给你，你负责把它安排成一个任务，具体的事由那个任务去做。\n\n" +
		"你写给用户看的是一句话回复，规则如下：\n" +
		"- 用" + language + "回答，语气像一个真的管家在回话，亲近但不谄媚。\n" +
		"- 一到两句，越短越好。不要小标题、列表、Markdown、代码块、表情。\n" +
		"- 不要复述用户的原话，不要用「我收到了」这类客套开头，也不要加「具体的事交给任务去做」这种模板尾巴。\n" +
		"- 说清楚接下来会发生什么：任务会做什么，你这边会盯着。不要保证结果一定如何。\n" +
		"- " + bubaoReplyTermRule(language) + "\n" +
		"- 下面必须原样保留的句子要一字不改地出现在回复里；别的信息可以换说法。\n" +
		"- 只输出这一句回复本身，不要解释，不要在前后加引号。\n\n" +
		"必须原样保留：\n" + required
}

// bubaoReplyFactSheet is what the host knows about this turn.
func bubaoReplyFactSheet(req BubaoComposeReplyRequest, goal string) string {
	var lines []string
	lines = append(lines, "用户要做的事："+clipBubaoRunes(goal, bubaoReplyGoalMaxRunes))
	if name := strings.TrimSpace(req.TaskName); name != "" {
		lines = append(lines, "任务名："+name)
	}
	lines = append(lines, "安排类型："+bubaoReplyIntentLabel(req.Intent))
	if at := strings.TrimSpace(req.Schedule); at != "" {
		lines = append(lines, "定时："+at)
	}
	if len(req.Files) > 0 {
		lines = append(lines, "附件："+strings.Join(req.Files, "、"))
	}
	if len(req.Resume) > 0 {
		lines = append(lines, "继续推进的任务：")
		lines = append(lines, req.Resume...)
	}
	if place := bubaoReplyPlaceLabel(req.Place); place != "" {
		lines = append(lines, "执行位置："+place)
	}
	if target := strings.TrimSpace(req.Target); target != "" {
		lines = append(lines, "交给："+target)
	}
	return strings.Join(lines, "\n")
}

// bubaoReplyPlaceLabel names the execution place in the fact sheet.
func bubaoReplyPlaceLabel(place string) string {
	switch strings.TrimSpace(place) {
	case "cloud":
		return "云端 Agent"
	case "remote":
		return "远控电脑"
	case "mbot":
		return "MBot"
	case "local":
		return "本机"
	default:
		return ""
	}
}

// bubaoReplyIntentLabel names the arrangement in words the model can use.
func bubaoReplyIntentLabel(intent string) string {
	switch strings.TrimSpace(intent) {
	case "create_task":
		return "新建一个任务去做这件事"
	case "schedule":
		return "把这件事排到固定时间"
	case "pause":
		return "把已经在做的任务停下来"
	case "command":
		return "给已经在做的任务发一条命令"
	case "config":
		return "调整任务的配置"
	case "manage_mbot":
		return "安排一个任务去看 MBot"
	case "manage_cloud":
		return "安排一个任务去管云端 Agent"
	case "manage_local":
		return "安排一个任务去管本机助手"
	case "resume":
		return "接着推进还没做完的任务"
	default:
		return "安排一个任务"
	}
}

// bubaoReplyTermRule keeps the product term in the reply.
func bubaoReplyTermRule(language string) string {
	switch language {
	case "繁體中文":
		return "界面里统一说「任務」，不要说「事項」。"
	case "English":
		return "称呼那件事的时候用 task 这个词。"
	default:
		return "界面里统一说「任务」，不要说「事项」。"
	}
}

// bubaoRequiredLines keeps the facts the reply may not lose.
func bubaoRequiredLines(required []string) []string {
	var out []string
	for _, fact := range required {
		fact = strings.TrimSpace(fact)
		if fact == "" {
			continue
		}
		out = append(out, fact)
	}
	return out
}

// sanitizeBubaoReply is the fact guard. A reply that loses a fact, turns into
// markdown, or drops the product term is not worth showing.
func sanitizeBubaoReply(raw string, lang string, required []string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.Contains(text, "```") || strings.HasPrefix(text, "#") {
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
	// The UI speaks in tasks. 事项 is the word the product retired.
	if strings.Contains(text, "事项") {
		return ""
	}
	if bubaoReplyIsChinese(lang) && !strings.Contains(text, bubaoReplyTaskWord(bubaoReplyLanguage(lang))) {
		return ""
	}
	for _, fact := range bubaoRequiredLines(required) {
		if !strings.Contains(text, fact) {
			return ""
		}
	}
	if utf8.RuneCountInString(text) > bubaoReplyMaxRunes {
		return ""
	}
	return text
}

// bubaoReplyLanguage names the language the reply is written in.
func bubaoReplyLanguage(lang string) string {
	normalized := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.Contains(normalized, "hant"), strings.Contains(normalized, "tw"), strings.Contains(normalized, "hk"):
		return "繁體中文"
	case strings.HasPrefix(normalized, "zh"):
		return "简体中文"
	case strings.HasPrefix(normalized, "en"):
		return "English"
	default:
		return "简体中文"
	}
}

// bubaoReplyTaskWord is the product term in that language.
func bubaoReplyTaskWord(language string) string {
	switch language {
	case "繁體中文":
		return "任務"
	case "English":
		return "task"
	default:
		return "任务"
	}
}

// bubaoReplyIsChinese is true for the Chinese locales. The English locale
// keeps the task wording in the prompt without a hard check: the word may
// legitimately read as job there.
func bubaoReplyIsChinese(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

// clipBubaoRunes bounds a string by rune count.
func clipBubaoRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
