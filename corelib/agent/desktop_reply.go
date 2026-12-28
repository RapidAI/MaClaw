package agent

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// The person-facing sentence of a scheduled round is the model's own words.
//
// A timer's result used to reach the person as a machine receipt: a fixed
// sentence in front of it ("this one cannot be confirmed finished") and the
// task title around it ("「check the hard-negative retrain on macmini: ssh
// -o StrictHostKeyChecking=no ...」"). The model had already written a plain
// sentence underneath both, and it was the only part that read like a person
// (2026-12-06, 小模型训练).
//
// ComposeDesktopReply asks the model to write that sentence once more. The
// draft, the measured outcome and the previous round go in; one human
// sentence comes out. The host adds nothing to it: no status line, no
// evidence clause, no title.

const desktopReplySystem = "你要决定这次定时检查的结果值不值得打扰用户，如果值得，就把它写成一条给用户的消息。" +
	"第一步先判断：如果草稿只是例行复查、没有新进展、没有新消息或新结果、还在等同一件事、核实不到变化且没有新问题、或者只是泛泛的「这一步连续几次没走通/没成功/卡住了、麻烦看下当前页面」而没有说明具体哪件事和用户能做什么、或者不需要用户做任何事，就只输出 NO_UPDATE，不要加任何解释、标点、安抚或「没打扰你」之类的话。" +
	"只有确实有新结果、实质性进展、新出现的阻塞需要关注、或者需要用户拍板/操作时，才写一到两句像平时跟人说话那样的消息：先说发生了什么新变化，再说现在是什么情况。" +
	"不要写成工作日志，不要列步骤，不要加标题、前缀、标签、引号或者别的说明，只输出这条消息本身或 NO_UPDATE。" +
	"消息里不许出现命令、命令行、脚本、代码、参数、路径、密钥、主机名、端口、账号、工作目录和终端输出，用大白话说你做了什么事。" +
	"没有核实的事情不要说成已经完成；但绝对不要把宿主的内部核验说法搬进消息里（例如「系统确认执行步骤已经成功结束，但最终结果还没有逐项核对」「跟上一轮不同的是这次…」之类的话）。" +
	"草稿里的数字和结论要照实保留，不要自己补充、改写或删掉它们；只是换个自然说法。" +
	"只输出这条消息本身或 NO_UPDATE，不要复述上面的草稿、上一轮内容或核实说明。"

// desktopReplySystemPrompt binds the person-facing scheduled-check message to
// the user's message language instead of letting the Chinese prompt win.
func desktopReplySystemPrompt() string {
	return AppendResponseLanguageRules(desktopReplySystem, "")
}

// DesktopReplyInput is what the model needs to write the sentence.
type DesktopReplyInput struct {
	// Previous is what the person was told last time. It is empty on the
	// first round.
	Previous string
	// Draft is the sentence the run wrote for itself.
	Draft string
	// Outcome is the measured state of the task (done, partial, ...).
	Outcome string
	// OutcomeText is that state in words a person can read.
	OutcomeText string
}

// CompleteDesktopReply is the model call ComposeDesktopReply uses. Tests
// replace it with a canned response.
var CompleteDesktopReply = desktopReplyComplete

// ComposeDesktopReply writes the person-facing sentence of one round. An
// error or an empty sentence leaves the caller with its own draft: the
// person's message is never lost because the model was unavailable.
func ComposeDesktopReply(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, in DesktopReplyInput) (string, error) {
	draft := strings.TrimSpace(in.Draft)
	if draft == "" {
		return "", fmt.Errorf("desktop reply has no draft")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	user := desktopReplyUserText(in)
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": desktopReplySystemPrompt()},
		map[string]interface{}{"role": "user", "content": user},
	}
	resp, err := CompleteDesktopReply(ctx, cfg, httpClient, messages)
	if err != nil {
		return "", err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return "", fmt.Errorf("desktop reply returned nothing")
	}
	text := strings.TrimSpace(resp.Choices[0].Message.Content)
	if text == "" {
		return "", fmt.Errorf("desktop reply was empty")
	}
	return text, nil
}

// desktopReplyUserText is the round's own material: what the person was told
// last time, what this round found, and what the host measured.
func desktopReplyUserText(in DesktopReplyInput) string {
	var b strings.Builder
	if previous := strings.TrimSpace(in.Previous); previous != "" {
		b.WriteString("上一轮告诉这个人的内容：\n")
		b.WriteString(clipDesktopOutcome(previous, 1200))
		b.WriteString("\n\n")
	}
	b.WriteString("这一轮的结果：\n")
	b.WriteString(clipDesktopOutcome(strings.TrimSpace(in.Draft), 2000))
	b.WriteString("\n\n")
	if outcome := strings.TrimSpace(in.OutcomeText); outcome != "" {
		// The measured state is material for the model, not a sentence the
		// person reads. The 2026-12-06 round copied the label itself into
		// the reply ("这一轮实际核到的状态是，这件事已经做完了。").
		b.WriteString("宿主核到的状态（只是参考，不要抄进消息里）：")
		b.WriteString(outcome)
		b.WriteString("。\n")
	}
	b.WriteString("请写成一条给用户的消息。")
	return b.String()
}

func desktopReplyComplete(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, messages []interface{}) (*llm.Response, error) {
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return doLLMRequestWithTools(ctx, cfg, messages, nil, ToolSurfaceInvocationPolicy{}, httpClient)
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return llm.DoAnthropicRequest(ctx, cfg, messages, nil, httpClient)
	}
	return llm.DoOpenAIRequestWithOptions(ctx, cfg, messages, nil, httpClient, llm.OpenAIChatRequestOptions{})
}
