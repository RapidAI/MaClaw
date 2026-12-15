package agentservice

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/agent"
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
func (c *coreAgentCallbacks) acpAgentDisabledReason() string {
	if c == nil {
		return "cloud instance is not initialized"
	}
	if !c.appCfg.IsAcpClientEnabled() {
		return "external ACP agent calls are disabled for this MaClawSrv deployment"
	}
	return "no external ACP agent is configured (acp_agent_command, acp_agent_host + acp_agent_port, or transport localrelay)"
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
	transport := c.appCfg.AcpAgentTransportKind()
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
		bridgeReq := c.acpBridgeRequest()
		bridge := c.acpBridge
		runnerCfg.DialContext = func(ctx context.Context) (net.Conn, error) {
			return bridge(ctx, bridgeReq)
		}
	}

	runCtx, cancel := acpAgentContext(c.ctx, args)
	defer cancel()

	result, err := acpagent.RunTask(runCtx, runnerCfg, task)
	if err != nil {
		return "[acp] 外部 agent 调用失败：" + err.Error()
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
	return b.String()
}

// acpBridgeRequest collects the Hub identity of this turn for the local
// bridge. A Hub bot instance carries its person and tenant in metadata; the
// computer the person's turn came from rides the message metadata.
func (c *coreAgentCallbacks) acpBridgeRequest() ACPBridgeRequest {
	meta := c.instance.Metadata
	return ACPBridgeRequest{
		TenantID:   strings.TrimSpace(meta["hub_tenant_id"]),
		UserID:     strings.TrimSpace(meta["hub_user_id"]),
		InstanceID: strings.TrimSpace(c.instance.ID),
		RunID:      strings.TrimSpace(c.runID),
		Machine:    strings.TrimSpace(c.messageMetadata["bot_sender_machine"]),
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
