package agent

// tool_acp_agent.go exposes the external ACP agent delegation tool.
//
// The schema lives in core so every host (desktop GUI, MBot, MaClawSrv)
// advertises the same surface and risk boundary. Hosts inject the concrete
// runner through CoreToolDeps.ExtraHandlersCtx["acp_agent"]; without one the
// tool answers with a not-configured message instead of failing silently.

// ACPAgentToolName is the registered tool name of the ACP delegation tool.
const ACPAgentToolName = "acp_agent"

// ACPAgentNotConfiguredMessage is returned when the host has no ACP runner.
const ACPAgentNotConfiguredMessage = "ACP 外部 agent 未配置。请在 设置 → 编程工具 → ACP 中启用并填写 agent 命令（stdio 命令、tcp 端点或 localrelay 本地桥）。"

// ACPAgentToolDescription explains when to delegate to an external ACP agent.
func ACPAgentToolDescription() string {
	return "把一个编程任务委派给外部 Agent Client Protocol (ACP) agent（例如本机 Antigravity 的 agy.exe acp、Gemini CLI、claude-code-acp、另一个 MaClaw 的 ACP 端点）。" +
		"外部 agent 在给定的工作目录里干活，它写的文件直接落在磁盘上。" +
		"适合真正需要动手改代码、跑构建的活；只是问问题、读文件时不要用它。" +
		"用户要求通过 ACP 操作本机上的编程工具（例如「用 ACP 操作本机的 Antigravity 编程」）时必须用本工具：" +
		"先调用 local_computer action=status 读取本机返回的 acp_targets，把其中的 id 作为 target；" +
		"不要用 local_task 或 cloud desktop 的 bash 探查来替代 ACP。" +
		"编码任务需要本机上的项目目录作为 working_dir（绝对路径）；不知道项目目录就先问用户，不要默认拿用户主目录开工程。" +
		"目标未启用/未允许云 Bot/不可用时，把工具返回的原因原样告诉用户，不要反复重试。"
}

// ACPAgentToolProperties returns the parameter table of the ACP tool.
func ACPAgentToolProperties() map[string]interface{} {
	return map[string]interface{}{
		"task": map[string]string{
			"type":        "string",
			"description": "交给外部 ACP agent 执行的任务描述（要具体：改哪个文件、做什么、验收标准）",
		},
		"target": map[string]string{
			"type":        "string",
			"description": "本机 ACP 目标 id（可选；空 = 本机默认目标 maclaw）。可用目标见 local_computer action=status 返回的 acp_targets；只在 localrelay 本机中继传输下生效。",
		},
		"working_dir": map[string]string{
			"type":        "string",
			"description": "工作目录（可选，默认当前项目目录；localrelay 下是本机上的绝对目录，也是目标的状态/工作区目录）",
		},
		"context": map[string]string{
			"type":        "string",
			"description": "附加上下文（可选），会拼在任务描述后面",
		},
		"timeout": map[string]interface{}{
			"type":        "integer",
			"description": "超时秒数，默认 1800，范围 60-3600",
			"minimum":     60,
			"maximum":     3600,
		},
	}
}

// ACPAgentToolRequired lists the mandatory parameters of the ACP tool.
func ACPAgentToolRequired() []string {
	return []string{"task"}
}
