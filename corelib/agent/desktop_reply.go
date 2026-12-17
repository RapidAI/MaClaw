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

const desktopReplySystem = "你要把一次定时检查的结果写成一条给用户的消息，就像平时跟人说话那样：先说你看了什么，再说现在是什么情况，只说和上一轮不一样的地方。" +
	"一到三句话就够，不要写成工作日志，不要列步骤，不要加标题、前缀、标签、引号或者别的说明，只输出这条消息本身。" +
	"消息里不许出现命令、命令行、脚本、代码、参数、路径、密钥、主机名、端口、账号、工作目录和终端输出，用大白话说你做了什么事。" +
	"没有核实的事情不要说成已经完成；还在跑、结果还没出来、或者需要这个人做决定，就照实说还在等什么。" +
	"草稿里的数字和结论要照实保留，不要自己补充、改写或删掉它们；只是换个说法。" +
	"只输出这条消息本身，不要复述上面的草稿、上一轮内容或核实说明。" +
	"不要说「无变化」「没有变化」「no change」。"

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
