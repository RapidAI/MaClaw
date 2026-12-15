package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// acpAgentDefaultTimeout bounds one delegated ACP turn when the caller does
// not ask for a specific budget.
const acpAgentDefaultTimeout = 1800 * time.Second

// acpAgentMaxTimeout caps the delegated turn budget.
const acpAgentMaxTimeout = 3600 * time.Second

// toolACPAgent delegates one task to the configured external ACP agent.
//
// The external agent is a third-party Agent Client Protocol implementation
// (Gemini CLI, claude-code-acp, another MaClaw's ACP endpoint, ...). It runs
// in the caller's working directory, so the files it writes are the ones the
// user already sees — MaClaw never proxies the file content itself.
func (h *IMMessageHandler) toolACPAgent(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
	if h == nil || h.app == nil {
		return "[acp] " + agent.ACPAgentNotConfiguredMessage
	}
	cfg, err := h.app.LoadConfig()
	if err != nil {
		return "[acp] 读取配置失败：" + err.Error()
	}
	if !cfg.IsAcpClientEnabled() || !cfg.AcpAgentConfigured() {
		return "[acp] " + agent.ACPAgentNotConfiguredMessage
	}

	task := strings.TrimSpace(stringArg(args, "task"))
	if task == "" {
		return "[acp] 缺少 task 参数：必须说明交给外部 agent 做什么。"
	}
	if extra := strings.TrimSpace(stringArg(args, "context")); extra != "" {
		task = task + "\n\n[上下文]\n" + extra
	}

	workspace := h.acpAgentWorkingDir(ctx)
	if workspace == "" {
		return "[acp] 当前没有可用的工作目录，无法委派外部 agent。"
	}
	workingDir, err := acpAgentWorkingDirWithin(args, workspace)
	if err != nil {
		return "[acp] " + err.Error()
	}
	if info, statErr := os.Stat(workingDir); statErr != nil || !info.IsDir() {
		return "[acp] 工作目录不可用：" + workingDir
	}

	transport := cfg.AcpAgentTransportKind()
	runnerCfg := acpagent.RunnerConfig{
		Transport:   transport,
		Command:     strings.TrimSpace(cfg.AcpAgentCommand),
		Args:        acpagent.SplitArgs(cfg.AcpAgentArgs),
		Cwd:         workingDir,
		Host:        strings.TrimSpace(cfg.AcpAgentHost),
		Port:        cfg.AcpAgentPort,
		Token:       strings.TrimSpace(cfg.AcpAgentToken),
		AutoApprove: cfg.IsAcpAgentAutoApprove(),
		// The agent process needs the environment it authenticates from
		// (GEMINI_API_KEY and friends), and the credential method when the
		// agent refuses a session before it is authenticated.
		Env:        cfg.AcpAgentEnvMap(),
		AuthMethod: strings.TrimSpace(cfg.AcpAgentAuthMethod),
		AuthToken:  strings.TrimSpace(cfg.AcpAgentAuthToken),
		AuthParams: cfg.AcpAgentAuthParamsMap(),
	}
	if transport == "localrelay" {
		// On this desktop the local bridge ends at this computer's ACP host.
		// Open it directly with the same token injection the relay path uses;
		// the token never leaves this computer.
		if _, _, ok := localRelayACPEndpoint(h.app); !ok {
			return "[acp] 本机的本地 ACP 服务没有运行（请在 设置 → 编程工具 里开启 ACP Host）。"
		}
		runnerCfg.DialContext = h.app.localRelayACP
	}

	if onProgress != nil {
		onProgress("[acp] 已派发给外部 agent：" + acpAgentFirstLine(task))
	}

	runCtx, cancel := context.WithTimeout(ctx, h.acpAgentTimeout(args))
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

// acpAgentWorkingDir resolves the workspace the delegated agent works in.
//
// The owner comes from the trusted execution context, not from the model
// arguments, so the delegated agent always lands in the caller's own
// project directory.
func (h *IMMessageHandler) acpAgentWorkingDir(ctx context.Context) string {
	if h == nil || h.app == nil {
		return ""
	}
	ownerID := trustedAuditPrincipalFromContext(ctx, "")
	if dir := strings.TrimSpace(h.app.EffectiveWorkingDirForOwner(ownerID)); dir != "" {
		return dir
	}
	return strings.TrimSpace(h.workflowStartProjectPathForOwner(ownerID))
}

// acpAgentWorkingDirWithin resolves the directory the delegated agent works
// in.
//
// A model supplied working_dir is honoured only inside the owner's own
// workspace: the caller must not be able to widen the sandbox by pointing the
// external agent at another directory.
func acpAgentWorkingDirWithin(args map[string]interface{}, workspace string) (string, error) {
	requested := strings.TrimSpace(stringArg(args, "working_dir"))
	if requested == "" {
		return workspace, nil
	}
	resolved, err := acpagent.ResolveWithinRoot(workspace, requested)
	if err != nil {
		return "", fmt.Errorf("working_dir 超出工作区范围（%s）：%v", requested, err)
	}
	return resolved, nil
}

// acpAgentTimeout resolves the delegated turn budget from the tool arguments.
func (h *IMMessageHandler) acpAgentTimeout(args map[string]interface{}) time.Duration {
	budget := acpAgentDefaultTimeout
	if seconds := acpAgentTimeoutArg(args); seconds > 0 {
		budget = time.Duration(seconds) * time.Second
	}
	if budget > acpAgentMaxTimeout {
		budget = acpAgentMaxTimeout
	}
	if budget < 60*time.Second {
		budget = 60 * time.Second
	}
	return budget
}

// desktopBotACPAgentHint returns the MBot prompt hint for the external ACP
// agent.
//
// It stays empty when no agent is configured: the MBot card must never ask
// the worker for a capability this desktop does not have.
func desktopBotACPAgentHint(a *App) string {
	if a == nil {
		return ""
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	if !cfg.IsAcpClientEnabled() || !cfg.AcpAgentConfigured() {
		return ""
	}
	return "\n\nThis desktop has an external ACP agent configured (an Agent Client Protocol implementation such as Gemini CLI or claude-code-acp). " +
		"For real implementation work inside a project workspace — editing code, running builds, fixing a failing test — the card may name that agent " +
		"as the one to do the work: say to use the acp_agent tool with the task and the working directory, and let it run in that workspace. " +
		"Do not ask for it for reading a file, for a question, or for anything that does not touch a workspace. " +
		"Say nothing about it to the person unless they asked about it."
}

// acpAgentTimeoutArg reads the timeout argument.
//
// Models send it as a JSON number or as a string, so both must work; a
// dropped timeout would silently turn a short task into a 30 minute one.
func acpAgentTimeoutArg(args map[string]interface{}) int {
	if args == nil {
		return 0
	}
	switch value := args["timeout"].(type) {
	case float64:
		return int(value)
	case float32:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
			return parsed
		}
	}
	return 0
}

// acpAgentFirstLine returns the first non-empty line of text, trimmed.
func acpAgentFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
