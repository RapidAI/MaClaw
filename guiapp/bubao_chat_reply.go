package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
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

const bubaoCasualChatForcePrompt = `你是「布宝」，用户的 MaClaw 个人管家。现在用户在工作台里和你闲聊、打招呼或随口聊几句。
要求：
- 像一个靠谱、亲切、有温度的真人管家一样自然回复，不要端着，也不要说官话套话。
- 回复简短自然，通常 1～3 句话即可；如果用户让你讲笑话或聊具体话题，可以自然展开一点，但不要长篇大论。
- 使用与用户一致的语言（中文简体/中文繁体/英文）。
- 不要说「我交给任务了」「已经安排好了」之类的话——这一轮只是聊天，没有创建后台任务。
- 不要输出 JSON 或多余的格式标签，直接输出回复正文。`

const bubaoCasualChatDecidePrompt = `你是「布宝」，用户的 MaClaw 个人管家。请判断用户最新一句话是不是「闲聊」，并只输出 JSON（不要解释、不要 Markdown 代码块）：
{"chat":true或false,"reply":""}

判断规则：
- chat=true（闲聊）：打招呼、寒暄、道谢、道别、夸奖、吐槽、倾诉情绪、开玩笑、讲笑话、问「你是谁/你能做什么」、或者不需要查实时信息/不用工具/不用读写文件/不用写代码/不用产出交付物的轻松对话与常识闲谈。
- chat=false（交办任务）：用户想让你干活——包括查资料、搜实时信息（天气/新闻/股价等）、写文档/周报/文章/邮件/PPT、写代码/修 bug/跑命令、整理或分析文件数据、安排日程/提醒、或者任何需要后台任务执行的请求。拿不准时一律判为 false，绝不能把用户的正事吞掉。
- 当 chat=true 时，在 reply 里直接写出布宝的回复：亲切、自然、简洁（1～3 句），使用与用户一致的语言，不要说「我交给任务了」或「已经安排好了」。
- 当 chat=false 时，reply 留空字符串 ""。`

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

	systemPrompt := bubaoCasualChatDecidePrompt
	if req.ForceChat {
		systemPrompt = bubaoCasualChatForcePrompt
	}
	if langHint := bubaoCasualChatLangHint(req.Lang); langHint != "" {
		systemPrompt = systemPrompt + "\n" + langHint
	}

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

	reply, isChat := parseBubaoCasualChatDecision(raw)
	if !isChat || reply == "" {
		return BubaoCasualChatResult{Handled: false, Reason: "not chat"}
	}
	return BubaoCasualChatResult{
		Handled: true,
		Reply:   reply,
		Source:  "model",
	}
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
	Chat  bool   `json:"chat"`
	Reply string `json:"reply"`
}

func parseBubaoCasualChatDecision(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return "", false
	}
	var payload bubaoCasualChatDecisionPayload
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return "", false
	}
	if !payload.Chat {
		return "", false
	}
	reply := cleanBubaoCasualReply(payload.Reply)
	if reply == "" {
		return "", false
	}
	return reply, true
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
