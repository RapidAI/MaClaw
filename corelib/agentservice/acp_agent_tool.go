package agentservice

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
)

const (
	// acpAgentDefaultTimeout bounds one delegated cloud ACP turn when the
	// caller sets no budget; it matches the desktop handler.
	acpAgentDefaultTimeout = 1800 * time.Second
	// acpAgentMaxTimeout caps the delegated cloud turn budget.
	acpAgentMaxTimeout = 3600 * time.Second
	// acpAgentMinTimeout is the floor for an explicit timeout argument.
	acpAgentMinTimeout = 60 * time.Second
)

// acpAgentEnabled reports whether this cloud instance may call an external
// ACP agent. The agent is configured through the instance config, so the
// cloud side needs no extra wiring beyond the synced AppConfig.
func (c *coreAgentCallbacks) acpAgentEnabled() bool {
	if c == nil {
		return false
	}
	return c.appCfg.IsAcpClientEnabled() && c.appCfg.AcpAgentConfigured()
}

// acpAgentDisabledReason explains why the ACP tool is unavailable here.
// The text is returned to the model as the tool result and quoted in the
// system prompt, so it names the concrete switch to turn on.
func (c *coreAgentCallbacks) acpAgentDisabledReason() string {
	if c == nil {
		return "cloud instance is not initialized"
	}
	if !c.appCfg.IsAcpClientEnabled() {
		return "ACP 外部 agent 调用未开启（acp_client_enabled=false）：请在服务端用户配置中开启 acp_client_enabled=true，并把 acp_agent_transport 设为 localrelay"
	}
	return "没有可用的 ACP 外部 agent 配置：stdio 需要 acp_agent_command；tcp 需要 acp_agent_port；本机中继需要 acp_agent_transport=localrelay"
}

// executeACPAgent delegates one task to the configured external ACP agent.
//
// The delegated agent works inside the cloud workspace, so the files it
// writes are the ones the instance already serves.
func (c *coreAgentCallbacks) executeACPAgent(args map[string]interface{}) string {
	if !c.acpAgentEnabled() {
		return c.acpAgentDisabledReason()
	}
	task := strings.TrimSpace(stringArg(args, "task"))
	if task == "" {
		return "缺少 task 参数：必须说明交给外部 agent 做什么。"
	}
	if extra := strings.TrimSpace(stringArg(args, "context")); extra != "" {
		task = task + "\n\n[上下文]\n" + extra
	}
	target := strings.TrimSpace(stringArg(args, "target"))
	transport := c.appCfg.AcpAgentTransportKind()
	if transport != "localrelay" && target != "" && !strings.EqualFold(target, "maclaw") {
		return "target 参数只支持 localrelay 本机中继传输；当前 ACP 传输是 " + transport + "，不能指定本机目标 " + target + "。"
	}
	workingDir := ""
	if transport == "localrelay" {
		// The local ACP host runs on the person's computer. working_dir is a
		// path there (empty lets the host use its own default), never a path
		// inside this instance's cloud workspace.
		workingDir = strings.TrimSpace(stringArg(args, "working_dir"))
	} else {
		workspace := strings.TrimSpace(c.workspace)
		if workspace == "" {
			return "本实例没有配置工作区，无法委派外部 agent。"
		}
		workingDir = workspace
		if requested := strings.TrimSpace(stringArg(args, "working_dir")); requested != "" {
			// A caller supplied directory must stay inside the instance workspace.
			resolved, err := acpagent.ResolveWithinRoot(workspace, requested)
			if err != nil {
				return "working_dir 超出工作区范围（" + requested + "）：" + err.Error()
			}
			workingDir = resolved
		}
	}

	runnerCfg := acpagent.RunnerConfig{
		Transport:   transport,
		Command:     strings.TrimSpace(c.appCfg.AcpAgentCommand),
		Args:        acpagent.SplitArgs(c.appCfg.AcpAgentArgs),
		Cwd:         workingDir,
		Host:        strings.TrimSpace(c.appCfg.AcpAgentHost),
		Port:        c.appCfg.AcpAgentPort,
		Token:       strings.TrimSpace(c.appCfg.AcpAgentToken),
		AutoApprove: c.appCfg.IsAcpAgentAutoApprove(),
		// The agent process needs the environment it authenticates from
		// (GEMINI_API_KEY and friends), and the credential method when the
		// agent refuses a session before it is authenticated.
		Env:        c.appCfg.AcpAgentEnvMap(),
		AuthMethod: strings.TrimSpace(c.appCfg.AcpAgentAuthMethod),
		AuthToken:  strings.TrimSpace(c.appCfg.AcpAgentAuthToken),
		AuthParams: c.appCfg.AcpAgentAuthParamsMap(),
	}
	if transport == "localrelay" {
		if c.acpBridge == nil {
			return "[acp] 本地桥不可用：这个部署没有接入本地桥，无法调用用户电脑上的本地 ACP。"
		}
		// The local target runs on the person's computer. Permission
		// requests inside that session are decided by the local GUI; the
		// cloud AutoApprove switch must never apply to a relayed target.
		runnerCfg.AutoApprove = false
		bridgeReq := c.acpBridgeRequest(target)
		bridge := c.acpBridge
		runnerCfg.DialContext = func(ctx context.Context) (net.Conn, error) {
			return bridge(ctx, bridgeReq)
		}
	}

	runCtx, cancel := acpAgentContext(c.ctx, args)
	defer cancel()

	result, err := acpagent.RunTask(runCtx, runnerCfg, task)
	if err != nil {
		msg := "[acp] 外部 agent 调用失败：" + err.Error()
		if runCtx.Err() == context.DeadlineExceeded {
			msg += fmt.Sprintf("（本次委派达到 %d 秒超时上限，任务可能尚未完成；可以让 agent 分段处理，或调整 timeout 后重试）", int(acpAgentTimeout(args).Seconds()))
		}
		logACPAgentResult(c, target, err, msg)
		return msg
	}
	var b strings.Builder
	if text := strings.TrimSpace(result.Text); text != "" {
		b.WriteString(text)
	}
	if len(result.ToolCalls) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("[acp 工具调用] " + strings.Join(result.ToolCalls, "、"))
	}
	if b.Len() == 0 {
		b.WriteString(fmt.Sprintf("[acp] 外部 agent 没有返回文本（stop reason: %s）。", result.StopReason))
	}
	out := b.String()
	logACPAgentResult(c, target, nil, out)
	return out
}

// logACPAgentResult writes one trace line per ACP delegation with the target
// and a bounded result summary (never the full transcript).
func logACPAgentResult(c *coreAgentCallbacks, target string, err error, text string) {
	if c == nil || strings.TrimSpace(c.botID) == "" {
		return
	}
	if strings.TrimSpace(target) == "" {
		target = "maclaw"
	}
	target = strings.ToLower(strings.TrimSpace(target))
	summary := strings.Join(strings.Fields(text), " ")
	if runes := []rune(summary); len(runes) > 160 {
		summary = string(runes[:160]) + "…"
	}
	botlog.Write(c.botID, "srv.acp_result", err, "target", target, "run", c.runID, "summary", summary)
}

// acpBridgeRequest collects the Hub identity of this turn for the local
// bridge. A Hub bot instance carries its person and tenant in metadata; the
// computer the person's turn came from rides the message metadata.
func (c *coreAgentCallbacks) acpBridgeRequest(target string) ACPBridgeRequest {
	meta := c.instance.Metadata
	return ACPBridgeRequest{
		TenantID:   strings.TrimSpace(meta["hub_tenant_id"]),
		UserID:     strings.TrimSpace(meta["hub_user_id"]),
		InstanceID: strings.TrimSpace(c.instance.ID),
		RunID:      strings.TrimSpace(c.runID),
		Machine:    strings.TrimSpace(c.messageMetadata["bot_sender_machine"]),
		Target:     strings.ToLower(strings.TrimSpace(target)),
	}
}

// acpAgentTimeout resolves the delegated turn budget from the tool arguments,
// matching the desktop handler: 1800s default, 60s floor, 3600s ceiling.
func acpAgentTimeout(args map[string]interface{}) time.Duration {
	budget := acpAgentDefaultTimeout
	if seconds := intArg(args, "timeout", 0); seconds > 0 {
		budget = time.Duration(seconds) * time.Second
	}
	if budget > acpAgentMaxTimeout {
		budget = acpAgentMaxTimeout
	}
	if budget < acpAgentMinTimeout {
		budget = acpAgentMinTimeout
	}
	return budget
}

// acpAgentContext derives the bounded run context for one delegated turn. A
// nil parent falls back to context.Background so a callback built outside a
// turn does not panic and the turn is still bounded.
func acpAgentContext(parent context.Context, args map[string]interface{}) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, acpAgentTimeout(args))
}

// acpAgentToolDescription mirrors the shared core description.
func acpAgentToolDescription() string {
	return agent.ACPAgentToolDescription()
}
