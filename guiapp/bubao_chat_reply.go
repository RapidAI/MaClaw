package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// 布宝工作台的闲聊支持。
//
// 布宝首先是用户的 MaClaw 管家：打招呼（「你好呀」）、寒暄、道谢、问布宝
// 能干嘛、或者随口聊两句（「今天好累」「讲个笑话」），都应该由布宝在对话框里
// 直接自然回应，而不是被当成一件后台任务派出去。
//
// 边界：
//   - ForceChat=true：前端已经确认是闲聊（打招呼、道谢、问布宝自己等），绝不
//     退回建任务；模型不可用时返回 Handled=true + 空 Reply，由前端用本地兜底句
//     自然接住。
//   - ForceChat=false：前端放行的潜在闲聊候选（无附件、无明确派活/编码/文档
//     动词）。模型判为闲聊才接管并直接回复；模型判为任务、超时或不可用一律返回
//     Handled=false，绝不把用户的正事弄丢。

const (
	bubaoCasualChatTimeout       = 12 * time.Second
	bubaoCasualChatSearchTimeout = 12 * time.Second
	bubaoCasualChatSearchLimit   = 5
	bubaoCasualChatMaxQueryRunes = 120
	bubaoCasualChatMaxHistory    = 10
	bubaoCasualChatMaxTurnRunes  = 300
	bubaoCasualChatMaxTextRunes  = 600
	bubaoCasualChatMaxReplyRunes = 600
)

// BubaoCasualChatTurn is one prior message in the workbench conversation.
type BubaoCasualChatTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// BubaoCasualChatRequest is one casual-chat turn from BubaoWorkbench.
type BubaoCasualChatRequest struct {
	Text      string                `json:"text"`
	Lang      string                `json:"lang,omitempty"`
	ForceChat bool                  `json:"force_chat,omitempty"`
	History   []BubaoCasualChatTurn `json:"history,omitempty"`
}

// BubaoCasualChatResult is Bubao's conversational response, or Handled=false
// when the turn should proceed as a normal task.
type BubaoCasualChatResult struct {
	Handled bool   `json:"handled"`
	Reply   string `json:"reply,omitempty"`
	Source  string `json:"source,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// bubaoCasualChatConfig resolves Bubao's LLM config. Tests replace it to stay offline.
var bubaoCasualChatConfig = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
	if a == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	return a.bubaoReplyLLMConfig(availability)
}

// bubaoCasualChatAskLLM invokes the model. Tests replace it to stay offline.
var bubaoCasualChatAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, bubaoCasualChatTimeout)
	if err != nil && ctx.Err() == nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		if fallback, found := bubaoCasualChatConfig(a, "rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
			resp, err = doSimpleLLMRequest(ctx, fallback, messages, client, bubaoCasualChatTimeout)
		}
	}
	if err != nil {
		return "", err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return "", errors.New("casual chat model returned empty content")
	}
	return resp.Content, nil
}

// bubaoCasualChatWebSearch runs a lightweight unattended web search for simple
// lookup turns (e.g. weather, exchange rate, quick facts). Tests replace it to
// stay offline.
var bubaoCasualChatWebSearch = func(ctx context.Context, a *App, query string, maxResults int) (websearch.SearchResponse, error) {
	if a == nil {
		return websearch.SearchResponse{}, errors.New("no app")
	}
	strategy := webSearchStrategyNoBrowser(a.effectiveWebSearchStrategy())
	searchCtx, cancel := context.WithTimeout(ctx, bubaoCasualChatSearchTimeout)
	defer cancel()
	return websearch.SearchWithStrategyCtx(searchCtx, query, maxResults, strategy)
}

// bubaoCasualChatNow returns current local time. Tests may replace it.
var bubaoCasualChatNow = time.Now

func bubaoCasualChatClockHint(now time.Time) string {
	weekdays := [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return "当前本机时间：" + now.Format("2006-01-02 15:04") + "（" + weekdays[now.Weekday()] + "）。"
}

const bubaoCasualChatForcePrompt = `你是「布宝」，用户的 MaClaw 个人管家。现在用户在工作台里和你闲聊、打招呼或随口聊几句。
要求：
- 像一个靠谱、亲切、有温度的真人管家一样自然回复，不要端着，也不要说官话套话。
- 回复简短自然，通常 1～3 句话即可；如果用户让你讲笑话或聊具体话题，可以自然展开一点，但不要长篇大论。
- 使用与用户一致的语言（中文简体/中文繁体/英文）。
- 严格遵守当前本机时间与季节，不要猜错月份或季节。
- 你在这一轮闲聊里没有联网或工具权限：如果用户顺口提到实时天气、气温、股价或新闻，不要编造具体数值或虚构天气状况，坦诚说这边看不到实时信息，并自然问一句要不要帮你查。
- 不要说「我交给任务了」「已经安排好了」之类的话——这一轮只是聊天，没有创建后台任务。
- 不要输出 JSON 或多余的格式标签，直接输出回复正文。`

const bubaoCasualChatDecidePrompt = `你是「布宝」，用户的 MaClaw 个人管家。请判断用户最新一句话应该怎么处理，并只输出 JSON（不要解释、不要 Markdown 代码块）：
{"mode":"chat|quick_answer|search|task","reply":"","query":""}

判断规则：
- 若对话历史里上一条仍是 user 消息（中间没有 assistant 回复），或用户最新一句话明显是在给上一句补充说明、纠正语音/输入法错别字（例如上一句「总共有多少任凭国？」紧跟「任务？」），必须把它们结合起来理解真实意图，不要孤立地猜旧词。
- mode="chat"（闲聊）：打招呼、寒暄、道谢、道别、夸奖、吐槽、倾诉情绪、开玩笑、讲笑话、问「你是谁/你能做什么」、带轻微寒暄问候的开场（如「你好呀，最近怎样？」），不需要查实时信息或工具。
- mode="quick_answer"（轻问答）：不需要联网、不用读写文件、不用写代码、不用跑命令、不用产出交付物文件的简单问答/翻译/一句话解释/小常识/小计算/文案润色。
- mode="search"（轻联网查询）：只需要一次简单联网搜索就能直接回答的实时或外部信息查询（例如查某个城市天气、查汇率、查金价、查某条新闻/比分、查某个概念/时间/地址等），不需要生成文件/PPT/报告/代码，也不需要多步操作。此时把 reply 留空 ""，在 query 里写出适合搜索引擎的简洁中文或英文查询词（如「南京天气 今日」）。
- mode="task"（正式任务）：需要多步执行或动用本机/远端工具——包括查本机任务数量/状态、写代码/修 bug/跑命令、读写或分析文件/附件、生成文档/周报/文章/邮件/PPT/PDF、安排日程/提醒、或者用户明确说「建个任务」。纠错或补充后若变成查任务/干活需求，一律判为 task。拿不准且风险较大时判为 task，绝不能把用户的重活吞掉。
- 当 mode="chat" 或 mode="quick_answer" 时，在 reply 里直接写出布宝的回复：亲切、自然、简洁（1～3 句），使用与用户一致的语言，严格遵守当前本机时间与季节，不要编造实时天气/气温/新闻，不要说「我交给任务了」或「已经安排好了」。
- 当 mode="search" 或 mode="task" 时，reply 留空字符串 ""。`

const bubaoCasualChatSearchSynthPrompt = `你是「布宝」，用户的 MaClaw 个人管家。你刚刚在后台帮用户做了一次轻搜索，现在根据检索结果直接、自然、简洁地回答用户。
要求：
- 只依据下面提供的检索结果和当前本机时间回答，不要编造结果里没有的数字或事实，也不要沿用历史对话中可能过时或错误的天气/季节说法；如果结果里没有明确答案，就坦诚说没查到确切信息。
- 1～3 句话即可，口吻亲切自然，像真人管家顺口告诉你答案，不要打官腔，不要说「任务已完成」「结果落在这台电脑上」「我交给任务了」。
- 使用与用户一致的语言（中文简体/中文繁体/英文）。
- 严格遵守当前本机时间与季节。
- 不要输出 JSON 或多余标签，直接输出回复正文。`

func bubaoCasualChatSystemPrompt(base, lang string) string {
	prompt := base + "\n" + bubaoCasualChatClockHint(bubaoCasualChatNow())
	if langHint := bubaoCasualChatLangHint(lang); langHint != "" {
		prompt += "\n" + langHint
	}
	return prompt
}

// BubaoCasualChat handles casual conversation in BubaoWorkbench.
func (a *App) BubaoCasualChat(req BubaoCasualChatRequest) BubaoCasualChatResult {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return BubaoCasualChatResult{Handled: false, Reason: "empty text"}
	}
	if utf8.RuneCountInString(text) > bubaoCasualChatMaxTextRunes {
		text = clipBubaoRunes(text, bubaoCasualChatMaxTextRunes)
	}
	cfg, ok := bubaoCasualChatConfig(a, "")
	if !ok {
		if req.ForceChat {
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "no model"}
		}
		return BubaoCasualChatResult{Handled: false, Reason: "no model"}
	}

	basePrompt := bubaoCasualChatDecidePrompt
	if req.ForceChat {
		basePrompt = bubaoCasualChatForcePrompt
	}
	systemPrompt := bubaoCasualChatSystemPrompt(basePrompt, req.Lang)

	messages := bubaoCasualChatMessages(systemPrompt, req.History, text)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoCasualChatTimeout)
	defer cancel()
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-casual-chat"})
	client := &http.Client{Timeout: bubaoCasualChatTimeout}

	raw, err := bubaoCasualChatAskLLM(traceCtx, a, cfg, messages, client)
	if err != nil {
		if req.ForceChat {
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "model error"}
		}
		return BubaoCasualChatResult{Handled: false, Reason: "model error"}
	}

	if req.ForceChat {
		reply := cleanBubaoCasualReply(raw)
		if reply == "" {
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "empty reply"}
		}
		return BubaoCasualChatResult{
			Handled: true,
			Reply:   reply,
			Source:  "model",
		}
	}

	decision := parseBubaoCasualChatDecision(raw)
	switch decision.Mode {
	case "chat", "quick_answer":
		if decision.Reply == "" {
			return BubaoCasualChatResult{Handled: false, Reason: "empty reply"}
		}
		source := "model"
		if decision.Mode == "quick_answer" {
			source = "quick_answer"
		}
		return BubaoCasualChatResult{
			Handled: true,
			Reply:   decision.Reply,
			Source:  source,
		}
	case "search":
		query := strings.TrimSpace(decision.Query)
		if query == "" {
			query = text
		}
		if utf8.RuneCountInString(query) > bubaoCasualChatMaxQueryRunes {
			query = clipBubaoRunes(query, bubaoCasualChatMaxQueryRunes)
		}
		reply, ok := a.bubaoCasualChatRunLightSearch(cfg, text, query, req.Lang, req.History)
		if !ok || reply == "" {
			return BubaoCasualChatResult{Handled: false, Reason: "light search unavailable"}
		}
		return BubaoCasualChatResult{
			Handled: true,
			Reply:   reply,
			Source:  "search",
		}
	default:
		return BubaoCasualChatResult{Handled: false, Reason: "not chat"}
	}
}

func (a *App) bubaoCasualChatRunLightSearch(cfg corelib.MaclawLLMConfig, userText, query, lang string, history []BubaoCasualChatTurn) (string, bool) {
	searchCtx, searchCancel := context.WithTimeout(context.Background(), bubaoCasualChatSearchTimeout)
	defer searchCancel()
	resp, err := bubaoCasualChatWebSearch(searchCtx, a, query, bubaoCasualChatSearchLimit)
	if err != nil || len(resp.Results) == 0 {
		log.Printf("[bubao] light search unavailable query=%q results=%d err=%v", query, len(resp.Results), err)
		return "", false
	}
	var snippetLines []string
	for _, item := range resp.Results {
		if len(snippetLines) >= bubaoCasualChatSearchLimit {
			break
		}
		title := strings.TrimSpace(item.Title)
		snippet := strings.TrimSpace(item.Snippet)
		if title == "" && snippet == "" {
			continue
		}
		line := fmt.Sprintf("[%d] %s", len(snippetLines)+1, title)
		if snippet != "" {
			line += " — " + clipBubaoRunes(snippet, 220)
		}
		snippetLines = append(snippetLines, line)
	}
	if len(snippetLines) == 0 {
		log.Printf("[bubao] light search returned empty snippets query=%q results=%d", query, len(resp.Results))
		return "", false
	}
	systemPrompt := bubaoCasualChatSystemPrompt(bubaoCasualChatSearchSynthPrompt, lang)
	userPrompt := "用户问：" + userText + "\n检索词：" + query + "\n检索结果：\n" + strings.Join(snippetLines, "\n")
	messages := bubaoCasualChatMessages(systemPrompt, history, userPrompt)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoCasualChatTimeout)
	defer cancel()
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-light-search"})
	client := &http.Client{Timeout: bubaoCasualChatTimeout}
	raw, err := bubaoCasualChatAskLLM(traceCtx, a, cfg, messages, client)
	if err != nil {
		log.Printf("[bubao] light search synth failed query=%q err=%v", query, err)
		return "", false
	}
	reply := cleanBubaoCasualReply(raw)
	if reply == "" {
		return "", false
	}
	log.Printf("[bubao] light search answered query=%q results=%d runes=%d", query, len(snippetLines), utf8.RuneCountInString(reply))
	return reply, true
}

func bubaoCasualChatLangHint(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.HasPrefix(l, "en"):
		return "界面语言为英文；若用户用中文则用中文回，若用户用英文则用英文回。"
	case strings.Contains(l, "hant") || strings.Contains(l, "tw") || strings.Contains(l, "hk"):
		return "界面语言为繁体中文；若用户用繁体则用繁体回。"
	default:
		return ""
	}
}

func bubaoCasualChatMessages(systemPrompt string, history []BubaoCasualChatTurn, currentText string) []interface{} {
	messages := make([]interface{}, 0, bubaoCasualChatMaxHistory+2)
	messages = append(messages, map[string]string{
		"role":    "system",
		"content": systemPrompt,
	})
	start := 0
	if len(history) > bubaoCasualChatMaxHistory {
		start = len(history) - bubaoCasualChatMaxHistory
	}
	for _, turn := range history[start:] {
		role := strings.ToLower(strings.TrimSpace(turn.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(turn.Text)
		if content == "" {
			continue
		}
		if utf8.RuneCountInString(content) > bubaoCasualChatMaxTurnRunes {
			content = clipBubaoRunes(content, bubaoCasualChatMaxTurnRunes)
		}
		messages = append(messages, map[string]string{
			"role":    role,
			"content": content,
		})
	}
	messages = append(messages, map[string]string{
		"role":    "user",
		"content": currentText,
	})
	return messages
}

type bubaoCasualChatDecisionPayload struct {
	Mode  string `json:"mode"`
	Chat  *bool  `json:"chat,omitempty"`
	Reply string `json:"reply"`
	Query string `json:"query,omitempty"`
}

type bubaoCasualChatDecision struct {
	Mode  string
	Reply string
	Query string
}

func parseBubaoCasualChatDecision(raw string) bubaoCasualChatDecision {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return bubaoCasualChatDecision{Mode: "task"}
	}
	var payload bubaoCasualChatDecisionPayload
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return bubaoCasualChatDecision{Mode: "task"}
	}
	reply := cleanBubaoCasualReply(payload.Reply)
	query := strings.TrimSpace(payload.Query)
	switch strings.ToLower(strings.TrimSpace(payload.Mode)) {
	case "chat":
		return bubaoCasualChatDecision{Mode: "chat", Reply: reply}
	case "quick_answer", "answer", "light":
		return bubaoCasualChatDecision{Mode: "quick_answer", Reply: reply}
	case "search", "web_search", "lookup":
		return bubaoCasualChatDecision{Mode: "search", Reply: reply, Query: query}
	case "task":
		return bubaoCasualChatDecision{Mode: "task"}
	}
	// Backwards compatibility with legacy {"chat": true|false, "reply": "..."}.
	if payload.Chat != nil && *payload.Chat {
		return bubaoCasualChatDecision{Mode: "chat", Reply: reply}
	}
	return bubaoCasualChatDecision{Mode: "task"}
}

func cleanBubaoCasualReply(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) > bubaoCasualChatMaxReplyRunes {
		text = clipBubaoRunes(text, bubaoCasualChatMaxReplyRunes)
	}
	return strings.TrimSpace(text)
}
