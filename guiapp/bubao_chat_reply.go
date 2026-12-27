package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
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
	bubaoCasualChatTimeout               = 12 * time.Second
	bubaoCasualChatPrimaryAttemptTimeout = 7 * time.Second
	bubaoCasualChatFallbackTimeout       = 10 * time.Second
	bubaoCasualChatTotalTimeout          = 18 * time.Second
	bubaoCasualChatFailoverCooldown      = 90 * time.Second
	bubaoCasualChatSearchTimeout         = 12 * time.Second
	bubaoCasualChatSearchLimit           = 5
	bubaoCasualChatMaxQueryRunes         = 120
	bubaoCasualChatMaxHistory            = 10
	bubaoCasualChatMaxTurnRunes          = 300
	bubaoCasualChatMaxTextRunes          = 600
	bubaoCasualChatMaxReplyRunes         = 600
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

// bubaoCasualChatFallbackConfig resolves a distinct backup endpoint when the
// primary Bubao model times out or hits a transient/rate-limit error.
// Priority: pairing/profile rate-limit fallback -> the operator's active
// primary Maclaw LLM (e.g. direct Gemini/OpenAI when Hub auto is slow).
// Tests may replace it to stay offline.
var bubaoCasualChatFallbackConfig = func(a *App, primary corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	if a == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	if fallback, found := bubaoCasualChatConfig(a, "rate_limited"); found && !sameBubaoReplyEndpoint(primary, fallback) {
		return fallback, true
	}
	mainCfg := a.GetMaclawLLMConfig()
	if strings.TrimSpace(mainCfg.URL) != "" && strings.TrimSpace(mainCfg.Model) != "" {
		mainCfg = attachLightweightHubHint(mainCfg, llm.TaskFast).WithOwnerModelRoute()
		if !sameBubaoReplyEndpoint(primary, mainCfg) {
			return mainCfg, true
		}
	}
	return corelib.MaclawLLMConfig{}, false
}

// bubaoCasualChatDoRequest executes a single simple LLM request. Tests may
// replace it to exercise failover logic without real network calls.
var bubaoCasualChatDoRequest = func(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration) (*llmSimpleResponse, error) {
	return doSimpleLLMRequest(ctx, cfg, messages, client, timeout)
}

// bubaoCasualChatFailoverState briefly remembers a primary endpoint that just
// timed out or errored when a backup endpoint succeeded, so follow-up turns
// (and light-search synthesis) do not repeatedly stall for 7s on a slow primary.
var bubaoCasualChatFailoverState = struct {
	mu    sync.Mutex
	until map[string]time.Time
}{}

func bubaoCasualChatEndpointKey(cfg corelib.MaclawLLMConfig) string {
	return strings.TrimSpace(cfg.URL) + "\x00" + strings.TrimSpace(cfg.Model)
}

func isBubaoCasualChatPrimaryCoolingDown(cfg corelib.MaclawLLMConfig) bool {
	key := bubaoCasualChatEndpointKey(cfg)
	if key == "\x00" {
		return false
	}
	bubaoCasualChatFailoverState.mu.Lock()
	defer bubaoCasualChatFailoverState.mu.Unlock()
	exp, ok := bubaoCasualChatFailoverState.until[key]
	if !ok {
		return false
	}
	if bubaoCasualChatNow().After(exp) {
		delete(bubaoCasualChatFailoverState.until, key)
		return false
	}
	return true
}

func markBubaoCasualChatPrimaryCooldown(cfg corelib.MaclawLLMConfig) {
	key := bubaoCasualChatEndpointKey(cfg)
	if key == "\x00" {
		return
	}
	bubaoCasualChatFailoverState.mu.Lock()
	defer bubaoCasualChatFailoverState.mu.Unlock()
	if bubaoCasualChatFailoverState.until == nil {
		bubaoCasualChatFailoverState.until = make(map[string]time.Time)
	}
	bubaoCasualChatFailoverState.until[key] = bubaoCasualChatNow().Add(bubaoCasualChatFailoverCooldown)
}

func clearBubaoCasualChatPrimaryCooldown(cfg corelib.MaclawLLMConfig) {
	key := bubaoCasualChatEndpointKey(cfg)
	if key == "\x00" {
		return
	}
	bubaoCasualChatFailoverState.mu.Lock()
	defer bubaoCasualChatFailoverState.mu.Unlock()
	delete(bubaoCasualChatFailoverState.until, key)
}

// bubaoCasualChatAskLLM invokes the model, failing over to a distinct backup
// endpoint (including the user's primary LLM) on timeout or transient error.
// Tests replace it to stay offline.
var bubaoCasualChatAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
	fallback, hasFallback := bubaoCasualChatFallbackConfig(a, cfg)
	if hasFallback && isBubaoCasualChatPrimaryCoolingDown(cfg) {
		fbCtx, fbCancel := context.WithTimeout(ctx, bubaoCasualChatFallbackTimeout)
		defer fbCancel()
		fbClient := &http.Client{Timeout: bubaoCasualChatFallbackTimeout}
		resp, err := bubaoCasualChatDoRequest(fbCtx, fallback, messages, fbClient, bubaoCasualChatFallbackTimeout)
		if err == nil && resp != nil && strings.TrimSpace(resp.Content) != "" {
			return resp.Content, nil
		}
		// Backup failed during cooldown: clear cooldown and probe primary below.
		clearBubaoCasualChatPrimaryCooldown(cfg)
		if ctx.Err() != nil {
			if err != nil {
				return "", err
			}
			return "", errors.New("casual chat fallback model returned empty content")
		}
	}
	firstTimeout := bubaoCasualChatTimeout
	if hasFallback {
		firstTimeout = bubaoCasualChatPrimaryAttemptTimeout
	}
	firstCtx, firstCancel := context.WithTimeout(ctx, firstTimeout)
	defer firstCancel()
	firstClient := client
	if firstClient == nil || firstClient.Timeout != firstTimeout {
		firstClient = &http.Client{Timeout: firstTimeout}
	}
	resp, err := bubaoCasualChatDoRequest(firstCtx, cfg, messages, firstClient, firstTimeout)
	if err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "") {
		err = errors.New("casual chat model returned empty content")
	}
	if err != nil && hasFallback && ctx.Err() == nil {
		log.Printf("[bubao] casual chat failover from=%s model=%s to=%s model=%s err=%v",
			cfg.URL, cfg.Model, fallback.URL, fallback.Model, err)
		fbCtx, fbCancel := context.WithTimeout(ctx, bubaoCasualChatFallbackTimeout)
		defer fbCancel()
		fbClient := &http.Client{Timeout: bubaoCasualChatFallbackTimeout}
		resp, err = bubaoCasualChatDoRequest(fbCtx, fallback, messages, fbClient, bubaoCasualChatFallbackTimeout)
		if err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "") {
			err = errors.New("casual chat fallback model returned empty content")
		}
		if err == nil {
			markBubaoCasualChatPrimaryCooldown(cfg)
		}
	}
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

// bubaoCasualChatLocalIsChat checks the local semantic intake decision head
// when available. It is only consulted as a safety net when LLM judgment fails
// or is unavailable, preventing high-confidence casual chat from being dumped
// into create_task on network/provider hiccups. Tests may replace it.
var bubaoCasualChatLocalIsChat = func(a *App, text string, history []BubaoCasualChatTurn) (isChat bool) {
	defer func() {
		if r := recover(); r != nil {
			isChat = false
		}
	}()
	if a == nil || strings.TrimSpace(text) == "" {
		return false
	}
	model, emb := a.guiIntakeShadowPrepare()
	if model == nil || emb == nil {
		return false
	}
	u, err := embedding.EmbedAs(emb, text, embedding.RoleClassification)
	if err != nil || len(u) == 0 || len(u) != model.Dim {
		return false
	}
	var prevText string
	for i := len(history) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(history[i].Role), "user") {
			if prev := strings.TrimSpace(history[i].Text); prev != "" {
				prevText = prev
				break
			}
		}
	}
	var prevVec []float32
	if prevText != "" {
		prevVec, _ = embedding.EmbedAs(emb, prevText, embedding.RoleNone)
		if len(prevVec) != len(u) {
			prevVec = nil
		}
	}
	v, err := model.Decide(u, decision.State{PrevText: prevText}, nil, prevVec)
	if err != nil || v.Undecided {
		return false
	}
	tau := model.Tau
	if tau <= 0 {
		tau = 0.90
	}
	return v.Action == decision.ActionChat && v.Conf >= tau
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
- 使用与用户最新消息一致的语言回复（不限语种）。
- 严格遵守当前本机时间与季节，不要猜错月份或季节。
- 你在这一轮闲聊里没有联网或工具权限：如果用户顺口提到实时天气、气温、股价或新闻，不要编造具体数值或虚构天气状况，坦诚说这边看不到实时信息，并自然问一句要不要帮你查。
- 不要说「我交给任务了」「已经安排好了」之类的话——这一轮只是聊天，没有创建后台任务。
- 不要输出 JSON 或多余的格式标签，直接输出回复正文。`

const bubaoCasualChatDecidePrompt = `你是「布宝」，用户的 MaClaw 个人管家。请结合上下文判断用户最新一句话应该怎么处理（适用于所有语言），并只输出 JSON（不要解释、不要 Markdown 代码块）：
{"mode":"chat|quick_answer|search|task","reply":"","query":""}

判断规则：
- 若对话历史里上一条仍是 user 消息（中间没有 assistant 回复），或用户最新一句话明显是在给上一句补充说明、纠正语音/输入法错别字（例如上一句「总共有多少任凭国？」紧跟「任务？」），必须把它们结合起来理解真实意图，不要孤立地猜旧词。
- 结合对话连续性判断：如果上一轮刚在闲聊或寒暄，用户这一句只是自然接话、回问或没有提出具体可执行的任务目标，应留在 chat，不要硬拆成后台任务。
- mode="chat"（闲聊 / 模糊时对话内确认）：打招呼、寒暄、随口找布宝聊天/唠嗑/唠两句、道谢、道别、夸奖、吐槽、倾诉情绪、开玩笑、讲笑话、问「你是谁/你能做什么」、任意语言的日常随口寒暄或问候近况；以及意图过于宽泛、缺少具体对象或交付物、后台任务无从下手的短句——这类句子绝不能新建后台任务，应在 chat 里自然接话，拿不准用户是想聊两句还是想办某件具体的事时，顺口简短问一句即可。
- mode="quick_answer"（轻问答）：不需要联网、不用读写文件、不用写代码、不用跑命令、不用产出交付物文件的简单问答/翻译/一句话解释/小常识/小计算/文案润色。
- mode="search"（轻联网查询）：只需要一次简单联网搜索就能直接回答的实时或外部信息查询（例如查某个城市天气、查汇率、查金价、查某条新闻/比分、查某个概念/时间/地址等），不需要生成文件/PPT/报告/代码，也不需要多步操作。此时把 reply 留空 ""，在 query 里写出适合搜索引擎的简洁查询词。
- mode="task"（正式任务）：必须包含明确、具体、可执行的目标，且需要多步执行或动用本机/远端工具——包括查本机任务数量/状态、管理任务/配置/排期、写代码/修 bug/跑命令、读写或分析文件/附件、生成文档/周报/文章/邮件/PPT/PDF、安排日程/提醒、或者用户明确要求建任务。纠错或补充后若变成查任务/干活需求，判为 task。切忌把没有具体目标的寒暄或模糊短句判为 task。
- 当 mode="chat" 或 mode="quick_answer" 时，在 reply 里直接写出布宝的回复：亲切、自然、简洁（1～3 句），使用与用户一致的语言，严格遵守当前本机时间与季节，不要编造实时天气/气温/新闻，不要说「我交给任务了」或「已经安排好了」。
- 当 mode="search" 或 mode="task" 时，reply 留空字符串 ""。`

const bubaoCasualChatSearchSynthPrompt = `你是「布宝」，用户的 MaClaw 个人管家。你刚刚在后台帮用户做了一次轻搜索，现在请判断检索结果是否真的回答了用户的问题，并只输出 JSON（不要解释、不要 Markdown 代码块）：
{"answered":true|false,"reply":""}

要求：
- 只有当检索结果里明确包含用户所问的核心具体信息（例如用户要查某天某地天气时有当天具体气温/天气状况，或查汇率/价格/比分/事实有确切数据）时，才输出 answered=true，并在 reply 里写出 1～3 句简洁自然的答复。
- 如果检索结果里缺少用户要的具体答案（例如没查到当天温度/具体数字、只有昨天或过时消息、只有泛泛介绍、需要打开网页或进一步查询才能完成），必须输出 {"answered":false,"reply":""}，把任务交回后台继续完成——严禁在 reply 里写「抱歉没查到」「没找到具体数字」之类的话来敷衍结束。
- 只依据下面提供的检索结果和当前本机时间回答，不要编造结果里没有的数字或事实，也不要沿用历史对话中可能过时或错误的天气/季节说法。
- answered=true 时，reply 保持 1～3 句话，口吻亲切自然，像真人管家顺口告诉你答案，不要打官腔，不要说「任务已完成」「结果落在这台电脑上」「我交给任务了」。
- 使用与用户最新消息一致的语言回复（不限语种）。
- 严格遵守当前本机时间与季节。`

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
		cfg, ok = bubaoCasualChatFallbackConfig(a, corelib.MaclawLLMConfig{})
	}
	if !ok {
		if req.ForceChat {
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "no model"}
		}
		if bubaoCasualChatLocalIsChat(a, text, req.History) {
			log.Printf("[bubao] casual chat decision force=false handled=true source=fallback reason=local_chat_no_model")
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "local chat fallback"}
		}
		return BubaoCasualChatResult{Handled: false, Reason: "no model"}
	}

	basePrompt := bubaoCasualChatDecidePrompt
	if req.ForceChat {
		basePrompt = bubaoCasualChatForcePrompt
	}
	systemPrompt := bubaoCasualChatSystemPrompt(basePrompt, req.Lang)

	messages := bubaoCasualChatMessages(systemPrompt, req.History, text)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoCasualChatTotalTimeout)
	defer cancel()
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-casual-chat"})
	client := &http.Client{Timeout: bubaoCasualChatTimeout}

	raw, err := bubaoCasualChatAskLLM(traceCtx, a, cfg, messages, client)
	if err != nil {
		if req.ForceChat {
			log.Printf("[bubao] casual chat decision force=true handled=true reason=model_error err=%v", err)
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "model error"}
		}
		if bubaoCasualChatLocalIsChat(a, text, req.History) {
			log.Printf("[bubao] casual chat decision force=false handled=true source=fallback reason=local_chat_model_error err=%v", err)
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "local chat fallback"}
		}
		log.Printf("[bubao] casual chat decision force=false handled=false reason=model_error err=%v", err)
		return BubaoCasualChatResult{Handled: false, Reason: "model error"}
	}

	if req.ForceChat {
		reply := cleanBubaoCasualReply(raw)
		if reply == "" {
			log.Printf("[bubao] casual chat decision force=true handled=true source=fallback reason=empty_reply")
			return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "empty reply"}
		}
		log.Printf("[bubao] casual chat decision force=true handled=true source=model reply_runes=%d", utf8.RuneCountInString(reply))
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
			if decision.Mode == "chat" {
				log.Printf("[bubao] casual chat decision force=false mode=chat handled=true source=fallback reason=empty_reply")
				return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "empty reply"}
			}
			log.Printf("[bubao] casual chat decision force=false mode=%s handled=false reason=empty_reply", decision.Mode)
			return BubaoCasualChatResult{Handled: false, Reason: "empty reply"}
		}
		source := "model"
		if decision.Mode == "quick_answer" {
			source = "quick_answer"
		}
		log.Printf("[bubao] casual chat decision force=false mode=%s handled=true source=%s reply_runes=%d", decision.Mode, source, utf8.RuneCountInString(decision.Reply))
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
		reply, failReason, ok := a.bubaoCasualChatRunLightSearch(cfg, text, query, req.Lang, req.History)
		if !ok || reply == "" {
			if failReason == "" {
				failReason = "light_search_unavailable"
			}
			log.Printf("[bubao] casual chat decision force=false mode=search handled=false reason=%s", failReason)
			return BubaoCasualChatResult{Handled: false, Reason: strings.ReplaceAll(failReason, "_", " ")}
		}
		log.Printf("[bubao] casual chat decision force=false mode=search handled=true source=search reply_runes=%d", utf8.RuneCountInString(reply))
		return BubaoCasualChatResult{
			Handled: true,
			Reply:   reply,
			Source:  "search",
		}
	default:
		reason := "not chat"
		logReason := "not_chat"
		if decision.ParseFailed {
			if bubaoCasualChatLocalIsChat(a, text, req.History) {
				log.Printf("[bubao] casual chat decision force=false mode=%s handled=true source=fallback reason=local_chat_parse_failed", decision.Mode)
				return BubaoCasualChatResult{Handled: true, Source: "fallback", Reason: "local chat fallback"}
			}
			reason = "parse error"
			logReason = "parse_failed"
		}
		log.Printf("[bubao] casual chat decision force=false mode=%s handled=false reason=%s", decision.Mode, logReason)
		return BubaoCasualChatResult{Handled: false, Reason: reason}
	}
}

func (a *App) bubaoCasualChatRunLightSearch(cfg corelib.MaclawLLMConfig, userText, query, lang string, history []BubaoCasualChatTurn) (string, string, bool) {
	searchCtx, searchCancel := context.WithTimeout(context.Background(), bubaoCasualChatSearchTimeout)
	defer searchCancel()
	resp, err := bubaoCasualChatWebSearch(searchCtx, a, query, bubaoCasualChatSearchLimit)
	if err != nil || len(resp.Results) == 0 {
		log.Printf("[bubao] light search unavailable query=%q results=%d err=%v", query, len(resp.Results), err)
		return "", "light_search_unavailable", false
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
		idx := len(snippetLines) + 1
		var line string
		switch {
		case title != "" && snippet != "":
			line = fmt.Sprintf("[%d] %s — %s", idx, title, clipBubaoRunes(snippet, 220))
		case title != "":
			line = fmt.Sprintf("[%d] %s", idx, title)
		default:
			line = fmt.Sprintf("[%d] %s", idx, clipBubaoRunes(snippet, 220))
		}
		snippetLines = append(snippetLines, line)
	}
	if len(snippetLines) == 0 {
		log.Printf("[bubao] light search returned empty snippets query=%q results=%d", query, len(resp.Results))
		return "", "light_search_unavailable", false
	}
	systemPrompt := bubaoCasualChatSystemPrompt(bubaoCasualChatSearchSynthPrompt, lang)
	userPrompt := "用户问：" + userText + "\n检索词：" + query + "\n检索结果：\n" + strings.Join(snippetLines, "\n")
	messages := bubaoCasualChatMessages(systemPrompt, history, userPrompt)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoCasualChatTotalTimeout)
	defer cancel()
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-light-search"})
	client := &http.Client{Timeout: bubaoCasualChatTimeout}
	raw, err := bubaoCasualChatAskLLM(traceCtx, a, cfg, messages, client)
	if err != nil {
		log.Printf("[bubao] light search synth failed query=%q err=%v", query, err)
		return "", "light_search_unavailable", false
	}
	reply, answered := parseBubaoLightSearchSynth(raw)
	if !answered || reply == "" {
		log.Printf("[bubao] light search unanswered query=%q results=%d; escalating to task", query, len(snippetLines))
		return "", "light_search_unanswered", false
	}
	log.Printf("[bubao] light search answered query=%q results=%d runes=%d", query, len(snippetLines), utf8.RuneCountInString(reply))
	return reply, "", true
}

func bubaoCasualChatLangHint(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.HasPrefix(l, "en"):
		return "界面语言为英文；始终使用与用户最新消息一致的语言回复，仅在消息本身无明确语种时使用界面语言。"
	case strings.Contains(l, "hant") || strings.Contains(l, "tw") || strings.Contains(l, "hk"):
		return "界面语言为繁体中文；始终使用与用户最新消息一致的语言回复，仅在消息本身无明确语种时使用界面语言。"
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
	Mode        string
	Reply       string
	Query       string
	ParseFailed bool
}

var bubaoThinkBlockRe = regexp.MustCompile(`(?is)<think>.*?(?:</think>|$)`)

// stripBubaoThinkBlocks removes <think>...</think> reasoning tags emitted by
// thinking models so braces or reasoning prose never pollute JSON parsing or
// user-visible replies.
func stripBubaoThinkBlocks(raw string) string {
	return strings.TrimSpace(bubaoThinkBlockRe.ReplaceAllString(raw, ""))
}

func unmarshalBubaoJSON[T any](text string, accept func(T) bool) (T, bool) {
	var zero T
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return zero, false
	}
	var payload T
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err == nil && (accept == nil || accept(payload)) {
		return payload, true
	}
	// Fallback: if extra prose before/after the JSON object contains braces,
	// decode the first valid JSON object starting at any '{'.
	for i := start; i >= 0 && i < len(text); {
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		var candidate T
		if err := dec.Decode(&candidate); err == nil && (accept == nil || accept(candidate)) {
			return candidate, true
		}
		next := strings.Index(text[i+1:], "{")
		if next < 0 {
			break
		}
		i = i + 1 + next
	}
	return zero, false
}

func unmarshalBubaoCasualChatPayload(text string) (bubaoCasualChatDecisionPayload, bool) {
	return unmarshalBubaoJSON(text, func(p bubaoCasualChatDecisionPayload) bool {
		return strings.TrimSpace(p.Mode) != "" || p.Chat != nil
	})
}

func parseBubaoCasualChatDecision(raw string) bubaoCasualChatDecision {
	text := stripBubaoThinkBlocks(raw)
	payload, ok := unmarshalBubaoCasualChatPayload(text)
	if !ok {
		return bubaoCasualChatDecision{Mode: "task", ParseFailed: true}
	}
	reply := cleanBubaoCasualReply(payload.Reply)
	query := strings.TrimSpace(payload.Query)
	switch strings.ToLower(strings.TrimSpace(payload.Mode)) {
	case "chat", "clarify", "ask", "small_talk", "conversation":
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

type bubaoLightSearchSynthPayload struct {
	Answered *bool  `json:"answered"`
	Reply    string `json:"reply"`
}

func parseBubaoLightSearchSynth(raw string) (string, bool) {
	text := stripBubaoThinkBlocks(raw)
	payload, ok := unmarshalBubaoJSON(text, func(p bubaoLightSearchSynthPayload) bool {
		return p.Answered != nil
	})
	if !ok || payload.Answered == nil || !*payload.Answered {
		return "", false
	}
	reply := cleanBubaoCasualReply(payload.Reply)
	if reply == "" {
		return "", false
	}
	return reply, true
}

func cleanBubaoCasualReply(raw string) string {
	text := stripBubaoThinkBlocks(raw)
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) > bubaoCasualChatMaxReplyRunes {
		text = clipBubaoRunes(text, bubaoCasualChatMaxReplyRunes)
	}
	return strings.TrimSpace(text)
}
