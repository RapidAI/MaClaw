package guiapp

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/audioconv"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// readToolResultToolDescription is the model-facing text for read_tool_result.
// It must not tell the model to pass limit: a small limit is raised to one
// page, and the old wording kept models on limit=1, offset=0.
const readToolResultToolDescription = "回读被截断的工具落盘输出，id 来自 [tool_result_handle]。已知关键词、路径或报错时加 query，直接返回有限匹配片段。不要传 limit，一次返回一整页。结果里 truncated 为 false 时用这一页；为 true 时把 offset 设成 next_offset 那一行的整数，不要重复同一个 id 和 offset。web_fetch 的溢出页只保存第一次抓取的窗口：页脚 has_more 为 true 时，本工具翻不到窗口之后的网页内容，要用 web_fetch 本身续读（同一个 url + offset=页脚 next_offset）。"

// registerBuiltinTools registers all built-in tools into the ToolRegistry.
// Each tool's Handler delegates to the corresponding IMMessageHandler method.
// This replaces the hardcoded buildToolDefinitions() + executeTool() switch-case.
func registerBuiltinTools(registry *ToolRegistry, h *IMMessageHandler) {
	// Helper to build InputSchema from simple property maps.
	props := func(m map[string]interface{}) map[string]interface{} {
		if m == nil {
			return map[string]interface{}{}
		}
		return m
	}

	reg := func(name, desc string, cat ToolCategory, tags []string, schema map[string]interface{}, required []string, handler ToolHandler) {
		if isDisabledExternalCodingSessionTool(name) {
			return
		}
		registry.Register(RegisteredTool{
			Name:              name,
			Description:       desc,
			Category:          cat,
			Tags:              tags,
			Priority:          0,
			Status:            RegToolAvailable,
			InputSchema:       props(schema),
			Required:          required,
			Source:            "builtin",
			ExecutionContract: defaultExplicitExecutionContractMetadata(name),
			// Owner-scoped tools must receive the current runtime owner rather than
			// consulting a shared last-loop fallback. session_search uses it both
			// for transcript ownership and task-identity isolation.
			RuntimePolicyOwnerArg: name == "discover_tool" || name == "session_search",
			// Keep platform-aware IM tools on the originating channel. This must
			// live in registry metadata as well as the legacy fallback allowlist:
			// registry lookups otherwise suppress runtime-platform injection.
			RuntimePlatformArg: name == "manage_schedule" || name == "im_message",
			Handler:            handler,
		})
	}

	regP := func(name, desc string, cat ToolCategory, tags []string, schema map[string]interface{}, required []string, handler ToolHandlerWithProgress) {
		if isDisabledExternalCodingSessionTool(name) {
			return
		}
		registry.Register(RegisteredTool{
			Name:              name,
			Description:       desc,
			Category:          cat,
			Tags:              tags,
			Priority:          0,
			Status:            RegToolAvailable,
			InputSchema:       props(schema),
			Required:          required,
			Source:            "builtin",
			ExecutionContract: defaultExplicitExecutionContractMetadata(name),
			HandlerProg:       handler,
		})
	}

	regCtxP := func(name, desc string, cat ToolCategory, tags []string, schema map[string]interface{}, required []string, handler ToolHandlerWithContext) {
		if isDisabledExternalCodingSessionTool(name) {
			return
		}
		registry.Register(RegisteredTool{
			Name:                  name,
			Description:           desc,
			Category:              cat,
			Tags:                  tags,
			Priority:              0,
			Status:                RegToolAvailable,
			InputSchema:           props(schema),
			Required:              required,
			Source:                "builtin",
			ExecutionContract:     defaultExplicitExecutionContractMetadata(name),
			RuntimePolicyOwnerArg: name == "database" || name == "database_query",
			HandlerCtx:            handler,
		})
	}

	registerCurrentDateTimeTool(registry, ToolCategoryBuiltin, "builtin")
	registerArchiveBuiltinTool(registry, h)

	// --- Session management tools ---
	reg("project_manage", "项目管理（创建/列出/删除/切换项目）",
		ToolCategoryBuiltin, []string{"project", "list", "create", "delete", "switch"},
		map[string]interface{}{
			"action": map[string]string{"type": "string", "description": "操作: create/list/delete/switch"},
			"name":   map[string]string{"type": "string", "description": "项目名称（create 必填）"},
			"path":   map[string]string{"type": "string", "description": "项目路径（create 必填）"},
			"target": map[string]string{"type": "string", "description": "项目名称或 ID（delete/switch 必填）"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolProjectManage(args) })

	reg("get_session_output", "Get recent output and status for a remote coding session.",
		ToolCategoryBuiltin, []string{"session", "output", "status"},
		map[string]interface{}{
			"session_id": map[string]string{"type": "string", "description": "Session ID."},
			"lines":      map[string]string{"type": "integer", "description": "Number of recent output lines to return."},
		}, []string{"session_id"},
		func(args map[string]interface{}) string { return h.toolGetSessionOutput(args) })

	reg("get_session_events", "Get important events for a remote coding session.",
		ToolCategoryBuiltin, []string{"session", "events"},
		map[string]interface{}{
			"session_id": map[string]string{"type": "string", "description": "Session ID."},
		}, []string{"session_id"},
		func(args map[string]interface{}) string { return h.toolGetSessionEvents(args) })

	reg("interrupt_session", "Interrupt a remote coding session with Ctrl+C.",
		ToolCategoryBuiltin, []string{"session", "interrupt", "cancel"},
		map[string]interface{}{
			"session_id": map[string]string{"type": "string", "description": "Session ID."},
		}, []string{"session_id"},
		func(args map[string]interface{}) string { return h.toolInterruptSession(args) })

	reg("kill_session", "终止指定会话",
		ToolCategoryBuiltin, []string{"session", "kill", "stop"},
		map[string]interface{}{
			"session_id": map[string]string{"type": "string", "description": "Session ID."},
		}, []string{"session_id"},
		func(args map[string]interface{}) string { return h.toolKillSession(args) })
	// The coding-session administration entries share one outcome contract.
	// They operate on host-owned session/project state and the host observes
	// the outcome synchronously, so the sensitive family crosses the builtin
	// local mutation receipt boundary. These entries stay annotated for
	// unmanaged/legacy turns. The managed catalog unpublished this soup in
	// favor of semantic_inspect_trusted_session.
	for _, name := range []string{"project_manage"} {
		annotateSemanticTool(registry, name, []tool.CapabilityProvision{{
			Capability: tool.CapabilitySessionManageCoding, Quality: 1,
		}}, []tool.EffectClass{tool.EffectSensitive})
	}

	screenshotSchema, screenshotRequired := overlayCoreToolSchema("screenshot", map[string]interface{}{
		"session_id": map[string]string{"type": "string", "description": "Session ID."},
	})
	reg("screenshot", "Capture a screenshot and send it to the user.",
		ToolCategoryBuiltin, []string{"session", "screenshot", "capture"},
		screenshotSchema, screenshotRequired,
		func(args map[string]interface{}) string { return h.toolScreenshot(args) })
	annotateSemanticTool(registry, "screenshot", []tool.CapabilityProvision{{
		Capability: "visual.capture.desktop", Qualifiers: map[string]string{"display": "primary"}, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})
	annotateSemanticArtifacts(registry, "screenshot", nil, []tool.ArtifactContract{{Kind: "image", MIMEType: "image/png", Required: true}})

	// --- MCP tools ---
	listMCPSchema, listMCPRequired := overlayCoreToolSchema("list_mcp_tools", nil)
	reg("list_mcp_tools", "列出已注册的 MCP Server 及其工具",
		ToolCategoryBuiltin, []string{"mcp", "list", "tools"},
		listMCPSchema, listMCPRequired,
		func(args map[string]interface{}) string { return h.toolListMCPTools(args) })

	importMCPSchema, importMCPRequired := overlayCoreToolSchema("import_mcp_servers", map[string]interface{}{
		"json_config": map[string]string{"type": "string", "description": "MCP JSON 配置文本，例如 {\"mcpServers\":{\"playwright\":{\"command\":\"npx\",\"args\":[\"-y\",\"@playwright/mcp\"]}}}；也可传 mcpServers: {...} 这类缺外层大括号片段。"},
	})
	reg("import_mcp_servers", "通过 JSON 配置导入 MCP Server。支持标准 {\"mcpServers\": {\"name\": {...}}}，也兼容 mcpServers/mcp_servers/mcpservers 缺外层大括号的片段；本地 stdio 使用 command/args/env，远程 HTTP 使用 url 或 endpoint_url/headers。",
		ToolCategoryBuiltin, []string{"mcp", "import", "json", "server"},
		importMCPSchema, importMCPRequired,
		func(args map[string]interface{}) string { return h.toolImportMCPServers(args) })

	reg("call_mcp_tool", "Call an external tool on a registered MCP server.",
		ToolCategoryBuiltin, []string{"mcp", "call", "execute"},
		map[string]interface{}{
			"server_id": map[string]string{"type": "string", "description": "MCP Server ID 或 Name"},
			"tool_name": map[string]string{"type": "string", "description": "工具名称"},
			"arguments": map[string]string{"type": "object", "description": "Tool arguments as a JSON object."},
		}, []string{"server_id", "tool_name"},
		func(args map[string]interface{}) string { return h.toolCallMCPTool(args) })
	markSemanticControlPlane(registry, "call_mcp_tool")

	regCtxP("manage_mcp", mcputil.ManageMCPDescription(),
		ToolCategoryBuiltin, []string{"mcp", "server", "install", "add", "remove", "enable", "disable", "stdio", "config"},
		map[string]interface{}{
			"action":      map[string]string{"type": "string", "description": "list/add/remove/enable/disable/set_autostart/health_check/tools 之一"},
			"name":        map[string]string{"type": "string", "description": "Server 显示名（add 必填；enable/disable 也接受 name）"},
			"server_id":   map[string]string{"type": "string", "description": "MCP Server 的 ID 或 Name（remove/enable/disable/set_autostart/health_check/tools 必填）"},
			"url":         map[string]string{"type": "string", "description": "远端 HTTP Server 的 endpoint（add 二选一）"},
			"command":     map[string]string{"type": "string", "description": "本地 stdio Server 的启动命令（add 二选一，如 npx）"},
			"args":        map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "command 的参数数组（add 本地可选）"},
			"env":         map[string]interface{}{"type": "object", "description": "子进程环境变量（add 本地可选）"},
			"working_dir": map[string]string{"type": "string", "description": "子进程工作目录（add 本地可选）"},
			"auth_type":   map[string]string{"type": "string", "description": "none/api_key/bearer（add 远端可选，默认 none）"},
			"auth_secret": map[string]string{"type": "string", "description": "密钥（add 远端可选；不会回显）"},
			"headers":     map[string]interface{}{"type": "object", "description": "附加 HTTP 头（add 远端可选）"},
			"enabled":     map[string]string{"type": "boolean", "description": "set_autostart 用：是否随应用自启"},
		}, []string{"action"},
		h.toolManageMCP)

	reg("passthrough_task", "管理直通任务注册表。用于帮用户创建、修改、删除、查看可通过 /run 从 AI 助手或 IM 通道直接执行的应急脚本任务；此工具只管理注册表，不执行脚本。保存成功后会返回 /run 运行示例和可发到 IM 的 /runctl save 注册命令。",
		ToolCategoryBuiltin, []string{"passthrough", "run", "emergency", "recovery", "script"},
		map[string]interface{}{
			"action":           map[string]string{"type": "string", "description": "操作: list/status/show/export/preview/save/delete/set_enabled/audit。export 只返回可发到 IM 的 /runctl save 注册命令；preview 只预览最终 argv，不执行脚本；save 会返回 /run 与 /runctl save 示例。"},
			"name":             map[string]string{"type": "string", "description": "任务名，示例 repair-env。允许字母、数字、点、下划线、短横线。"},
			"title":            map[string]string{"type": "string", "description": "显示名称，可选。"},
			"description":      map[string]string{"type": "string", "description": "任务说明，可选。"},
			"command":          map[string]string{"type": "string", "description": "完整命令模板，save 时可替代 script_path + template_args；第一段为脚本/可执行程序，其余段可写固定参数和 ${param} 占位符。"},
			"script_path":      map[string]string{"type": "string", "description": "脚本或可执行文件路径；command 为空时必填。"},
			"template_args":    map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "命令模板参数，不经过 shell。可写固定参数和 ${param} 占位符；留空时按 --param value 传入所有形参。"},
			"runtime":          map[string]string{"type": "string", "description": "运行时: auto/powershell/pwsh/cmd/bash/python/node/direct。默认 auto。"},
			"cwd":              map[string]string{"type": "string", "description": "工作目录，可选；留空时使用脚本所在目录。"},
			"timeout_seconds":  map[string]string{"type": "integer", "description": "超时秒数，默认 120。"},
			"confirm_required": map[string]string{"type": "boolean", "description": "是否要求远程执行时带 --confirm，默认 true。"},
			"enabled":          map[string]string{"type": "boolean", "description": "是否启用任务，默认 true；set_enabled 时用于启用/禁用。"},
			"params": map[string]interface{}{
				"type":        "array",
				"description": "参数定义数组。脚本会收到 argv 形式的 --name value。",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"name":     map[string]string{"type": "string", "description": "参数名。"},
						"type":     map[string]string{"type": "string", "description": "text/number/boolean/path。"},
						"required": map[string]string{"type": "boolean", "description": "是否必填。"},
						"default":  map[string]string{"type": "string", "description": "默认值。"},
						"example":  map[string]string{"type": "string", "description": "用于生成 /run 示例的值。"},
					},
				},
			},
			"params_text": map[string]string{"type": "string", "description": "参数定义的简写格式，每行 name:type:required:default:example；可代替 params。"},
			"params_json": map[string]string{"type": "string", "description": "参数定义 JSON 数组字符串，可代替 params。适合生成可发到 IM 的 /runctl save --params-json 内容；Windows 路径需按 JSON 转义为 D:\\\\workprj\\\\aicoder。"},
			"values":      map[string]string{"type": "object", "description": "preview 时使用的参数值，例如 {\"target\":\"D:\\\\workprj\\\\aicoder\"}。未传时使用形参 example/default 或安全样例。"},
			"limit":       map[string]string{"type": "integer", "description": "audit 返回条数，默认 10，最多 50。"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolPassthroughTask(args) })
	// passthrough_task mutates the host-local passthrough registry (it never
	// executes the scripts itself), so it shares the local shell family and its
	// builtin local mutation receipt boundary.
	annotateSemanticTool(registry, "passthrough_task", []tool.CapabilityProvision{{
		Capability: tool.CapabilityShellExecuteLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Merged skill management tool (progress-aware for run action) ---
	manageSkillSchema, manageSkillRequired := overlayCoreToolSchema("manage_skill", map[string]interface{}{
		"auto_run":                  map[string]string{"type": "boolean", "description": "安装成功后是否立即执行（install 时可选，默认 true）"},
		"env":                       map[string]string{"type": "object", "description": "注入到 skill 子进程的环境变量（run 时可选），例如 {\"LIBTV_ACCESS_KEY\": \"xxx\"}"},
		"wait_seconds":              map[string]string{"type": "number", "description": "Seconds to wait for a status snapshot."},
		"zip_path":                  map[string]string{"type": "string", "description": "本地 Skill zip 包路径（install 时传它可走本地安装：解压→安全扫描→事务提交，无需 hub_url/skill_id）"},
		"dir_path":                  map[string]string{"type": "string", "description": "本地 Skill 目录路径（install 时传它可注册为外部扫描目录，无需 hub_url/skill_id）"},
		"approved_draft_ids":        map[string]string{"type": "array", "description": "Reviewed skill governance draft ids to execute. Real runs require confirm=true and either approved_draft_ids or approved_actions."},
		"approved_review_trace_ids": map[string]string{"type": "array", "description": "Completed skill_draft_review trace ids whose stored draft_id should be executed through approved_draft_ids."},
	})
	regCtxP("manage_skill", skill.ManageSkillDescription(),
		ToolCategoryBuiltin, append([]string{"skill"}, skill.ManageSkillActionNames()...),
		manageSkillSchema, manageSkillRequired,
		func(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolManageSkill(ctx, args, onProgress)
		})
	markSemanticControlPlane(registry, "manage_skill")

	// --- External ACP agent delegation ---
	// The schema comes from core so the desktop assistant, MBot and the cloud
	// host expose the same acp_agent surface. This host binds the runner to
	// the desktop ACP configuration (设置 → 编程工具 → ACP).
	acpAgentSchema, acpAgentRequired := overlayCoreToolSchema(agent.ACPAgentToolName, nil)
	regCtxP(agent.ACPAgentToolName, agent.ACPAgentToolDescription(),
		ToolCategoryBuiltin, []string{"acp", "agent", "delegate", "external"},
		acpAgentSchema, acpAgentRequired,
		func(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolACPAgent(ctx, args, onProgress)
		})

	// Legacy backward-compat aliases (handler only, no definition generation)
	reg("list_skills", "", ToolCategoryBuiltin, nil, nil, nil,
		func(args map[string]interface{}) string { return h.toolListSkills() })
	reg("search_skill_hub", "", ToolCategoryBuiltin, nil, nil, nil,
		func(args map[string]interface{}) string { return h.toolSearchSkillHub(args) })
	reg("install_skill_hub", "", ToolCategoryBuiltin, nil, nil, nil,
		func(args map[string]interface{}) string { return h.toolInstallSkillHub(args) })
	regCtxP("run_skill", "", ToolCategoryBuiltin, nil, nil, nil,
		func(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolRunSkill(ctx, args, onProgress)
		})
	reg("get_skill_run", "", ToolCategoryBuiltin, nil, nil, nil,
		func(args map[string]interface{}) string { return h.toolGetSkillRun(args) })

	// --- Orchestration tools ---
	reg("parallel_execute", "按 SubAgent 并发数分批执行多个编程任务（最多5个任务，并发上限4），每个任务在独立会话中运行",
		ToolCategoryBuiltin, []string{"orchestrate", "queue", "multi"},
		map[string]interface{}{
			"tasks": map[string]interface{}{
				"type":        "array",
				"description": "任务列表；按数组顺序和 SubAgent 并发数执行，每个任务包含 tool（工具名）、description（任务描述）、project_path（项目路径）",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"tool":         map[string]string{"type": "string", "description": "工具名称"},
						"description":  map[string]string{"type": "string", "description": "任务描述"},
						"project_path": map[string]string{"type": "string", "description": "项目路径"},
					},
				},
			},
		}, []string{"tasks"},
		func(args map[string]interface{}) string { return h.toolParallelExecute(args) })
	// Sub-agent delegation creates and drives host-owned sub-agent sessions
	// whose outcome the host observes directly, so the sensitive family uses
	// the builtin local mutation receipt boundary.
	annotateSemanticTool(registry, "parallel_execute", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAgentDelegateSubtask, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	reg("discover_tool", "发现更多可用工具。当你需要以下能力但找不到对应工具时调用：配置管理、定时任务、会话模板、MCP 扩展工具、Skill 市场搜索安装、审计日志查询。传入你需要的能力描述，返回匹配的工具定义。",
		ToolCategoryBuiltin, []string{"discover", "find", "search", "tool", "config", "schedule", "template", "mcp", "audit"},
		map[string]interface{}{
			"need": map[string]string{"type": "string", "description": "描述你需要的能力（如'修改配置'、'定时执行'、'搜索知识网络'、'查询审计日志'）"},
		}, []string{"need"},
		func(args map[string]interface{}) string { return h.toolDiscoverTool(args) })

	// --- Structured question tool ---
	askUserSchema, askUserRequired := overlayCoreToolSchema("ask_user", nil)
	reg("ask_user", "向用户提出结构化问题并等待回答。答案集合有限时必须带 options（2-4 个具体选项）：界面会把它渲染成按钮，用户点一下就是回答；只有真正开放的输入（姓名、验证码、路径、密钥）才用不带选项的提问。编码工作流的阶段确认不要使用此工具。",
		ToolCategoryBuiltin, []string{"ask", "question", "confirm", "clarify", "input"},
		askUserSchema, askUserRequired,
		func(args map[string]interface{}) string { return h.toolAskUser(args) })
	// ask_user is catalog-registered only. No user utterance reliably signals
	// "the agent should ask me a question" — clarification is a model-decided
	// interaction move, not an intent — so no UIC label or rule maps to this
	// read-only capability and it can never be materialized by managed routing.
	annotateSemanticTool(registry, "ask_user", []tool.CapabilityProvision{{
		Capability: tool.CapabilityInteractionAskUser, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	// --- Long-form interactive recording (meeting / discussion capture) ---
	recordAudioSchema, recordAudioRequired := overlayCoreToolSchema("record_audio", nil)
	reg("record_audio", "【仅桌面】打开交互式长时录音界面（波形+暂停/停止）并等待用户结束录音。IM 通道不支持会议/长时录音（平台语音过短）。用户当前消息已明确要求开始录音/会议录音时立即调用，不要二次确认、不要搜已有音频文件。仅当意图含糊时再澄清。用户停止后，下一条消息会带上音频路径与时长等摘要，再继续转写/纪要或投递音频文件。若生成会议纪要，必须同时 send_file 投递原始音频（可点击路径，便于用户备份）。",
		ToolCategoryBuiltin, []string{"record", "audio", "meeting", "minutes", "voice", "录音", "会议"},
		recordAudioSchema, recordAudioRequired,
		func(args map[string]interface{}) string { return h.toolRecordAudio(args) })
	// Microphone capture is a host-local sensitive action whose completion the
	// host observes directly (interactive recorder UI), so it uses the builtin
	// local mutation receipt boundary rather than an external-effect receipt.
	annotateSemanticTool(registry, "record_audio", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAudioCaptureMicrophone, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Task management tool ---
	taskSchema, taskRequired := overlayCoreToolSchema("task", nil)
	reg("task", "管理任务（action: create/update/complete/fail/list/delegate/delete）。用于跟踪复杂任务的进度、依赖关系和子任务分配。",
		ToolCategoryBuiltin, []string{"task", "todo", "plan", "track", "progress"},
		taskSchema, taskRequired,
		func(args map[string]interface{}) string { return h.toolTask(args) })
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_task.
	annotateSemanticTool(registry, "task", []tool.CapabilityProvision{{
		Capability: tool.CapabilityTaskTrackLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Goal management tool (persistent long-running objectives) ---
	goalSchema, goalRequired := overlayCoreToolSchema("goal", map[string]interface{}{
		"project_path": map[string]string{"type": "string", "description": "项目工作目录（可选）"},
	})
	reg("goal", "管理持久化长时间运行目标（action: create/plan/step/complete/fail/get）。创建后先分解任务，再按步执行，直到完成或失败。plan 也可修订执行中的目标：某条验收标准按字面结构性无法满足时，整份重投计划（其余标准与步骤原样保留），把该条改写成可执行的等价形式（意图不变），不要把已完成的交付物直接标成失败。只在用户明确要求时创建目标，不要从普通任务中推断。",
		ToolCategoryBuiltin, []string{"goal", "objective", "autonomous", "long-running"},
		goalSchema, goalRequired,
		func(args map[string]interface{}) string { return h.toolGoal(args) })
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_goal.
	annotateSemanticTool(registry, "goal", []tool.CapabilityProvision{{
		Capability: tool.CapabilityGoalManageLongRunning, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Sub-agent delegation tool ---
	delegateTaskSchema, delegateTaskRequired := overlayCoreToolSchema("delegate_task", map[string]interface{}{
		"agent": map[string]string{"type": "string", "description": "子 Agent 名称: coding_workflow / help"},
	})
	reg("delegate_task", "将任务委派给专业子 Agent 处理。coding_workflow 会同步运行内部 CodingSubAgent 完成编码任务，不返回占位激活文本；help 用于使用帮助。",
		ToolCategoryBuiltin, []string{"delegate", "subagent", "workflow", "help"},
		delegateTaskSchema, delegateTaskRequired,
		func(args map[string]interface{}) string { return h.toolDelegateTask(args) })
	// delegate_task shares the sub-agent delegation outcome contract.
	// spawn_coding_agent stays unannotated: it is a coding-workbench internal
	// tool, not a delegatable outcome. group_discussion belongs to the same
	// family but is registered in tools_group_discussion.go outside this
	// slice's file scope; its one-line annotation is a reported follow-up.
	annotateSemanticTool(registry, "delegate_task", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAgentDelegateSubtask, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Craft tool (needs progress callback) ---
	regCtxP("craft_tool", "当现有工具、Skill 或会话式编程都不合适时，生成并执行单脚本来完成一次性自动化任务。仅适用于本机数据处理、复杂 API 批处理、read_document 不支持的格式解析和小型系统自动化；严禁用于生成、拆解、修补 .pptx/.potx 演示文稿（一律使用 office write_pptx），也不应用于单次简单文件下载或探测。",
		ToolCategoryBuiltin, []string{"craft", "script", "generate", "code"},
		map[string]interface{}{
			"task":               map[string]string{"type": "string", "description": "需要完成的任务描述（越详细越好）"},
			"language":           map[string]string{"type": "string", "description": "脚本语言: python/bash/powershell/node（可选，优先按运行时自动选择）"},
			"working_dir":        map[string]string{"type": "string", "description": "脚本执行工作目录（可选）"},
			"expected_artifacts": map[string]interface{}{"type": "array", "description": "期望生成的文件路径列表（可选，用于验收）", "items": map[string]string{"type": "string"}},
			"verification_mode":  map[string]string{"type": "string", "description": "验收模式（可选，如 artifact_required）"},
			"register_policy":    map[string]string{"type": "string", "description": "注册策略（可选，auto/manual）"},
			"max_attempts":       map[string]string{"type": "integer", "description": "最大自动修复尝试次数（默认 2，最大 3）"},
			"save_as_skill":      map[string]string{"type": "boolean", "description": "执行成功后是否尝试注册为 Skill（默认 true，但一次性任务会更保守）"},
			"skill_name":         map[string]string{"type": "string", "description": "Skill 名称（可选，自动生成）"},
			"timeout":            map[string]string{"type": "integer", "description": "执行超时秒数（默认 90，最大 300）"},
		}, []string{"task"},
		func(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolCraftToolWithContext(ctx, args, onProgress)
		})

	// --- Local machine tools ---
	bashSchema, bashRequired := overlayCoreToolSchema("bash", map[string]interface{}{
		"command":    map[string]interface{}{"type": "string", "description": "要执行的 shell 命令", "maxLength": maxAgentLoopInlineBashCommandRunes},
		"background": map[string]string{"type": "boolean", "description": "后台执行（可选，默认 false）。设为 true 时命令在后台运行，立即返回 task_id，用 async_wait 查询进度。"},
	})
	regCtxP("bash", "在本机直接执行 shell 命令（如创建目录、移动文件、运行脚本等）。不要用它连接数据库或把密码写进命令，数据库请用 database 工具。命令在 MaClaw 所在设备上执行，不需要会话。",
		ToolCategoryBuiltin, []string{"shell", "bash", "command", "execute"},
		bashSchema, bashRequired,
		func(ctx context.Context, args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolBash(ctx, args, onProgress)
		})
	// Legacy soup kept for non-UIC shortcuts. Managed shell turns unpublish
	// this entry and use semantic_execute_trusted_shell.
	annotateSemanticTool(registry, "bash", []tool.CapabilityProvision{{
		Capability: tool.CapabilityShellExecuteLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	readFileSchema, readFileRequired := overlayCoreToolSchema("read_file", nil)
	reg("read_file", "读取本机文件内容（小文件自动全量返回；大文件自动返回结构摘要+预览，可用 start_line 精准读取特定段落）",
		ToolCategoryBuiltin, []string{"file", "read"},
		readFileSchema, readFileRequired,
		func(args map[string]interface{}) string { return h.toolReadFile(args) })
	// read_file / list_directory / read_tool_result stay annotated for
	// unmanaged/legacy turns. The managed catalog unpublished this soup in
	// favor of semantic_read_trusted_file.
	annotateSemanticTool(registry, "read_file", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSReadLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	readToolResultSchema, readToolResultRequired := overlayCoreToolSchema("read_tool_result", nil)
	reg("read_tool_result", readToolResultToolDescription,
		ToolCategoryBuiltin, []string{"file", "read", "tool_result", "handle"},
		readToolResultSchema, readToolResultRequired,
		func(args map[string]interface{}) string { return h.toolReadToolResult(args) })
	annotateSemanticTool(registry, "read_tool_result", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSReadLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	writeFileSchema, writeFileRequired := overlayCoreToolSchema("write_file", map[string]interface{}{
		"phase_id": map[string]string{"type": "string", "description": workflowDocPhaseIDSchemaDescription()},
		"doc_type": map[string]string{"type": "string", "description": workflowDocTypeSchemaDescription()},
	})
	reg("write_file", "写入内容到本机文件（UTF-8 编码，支持覆盖或追加，允许空内容，会创建不存在的目录。内容无长度限制，超长内容系统会自动处理。超过约6000字符时建议分块写入：先 overwrite 第一部分，再 append 后续部分。安全规则：绝不把凭据（密码、私钥、token）写入任何文件或知识库——用户提供的凭据只用于即时连接、用完即弃；如用户要求保存服务器信息，密码字段写已脱敏占位符）",
		ToolCategoryBuiltin, []string{"file", "write"},
		writeFileSchema, writeFileRequired,
		func(args map[string]interface{}) string { return h.toolWriteFile(args) })
	// write_file / edit_file stay annotated for unmanaged/legacy turns. The
	// managed catalog unpublished this soup in favor of semantic_write_trusted_file.
	annotateSemanticTool(registry, "write_file", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSWriteLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	editFileSchema, editFileRequired := overlayCoreToolSchema("edit_file", nil)
	reg("edit_file", "修改已有文件的首选工具（搜索替换模式，token 开销极小）。old_string 必须精确匹配文件原文（含缩进）。换行符是文件的存储约定：CR、LF、CRLF 视为同一处换行，写回时保持文件原有约定，不必在参数里写 \\r。建议包含修改点前后 1-2 行确保唯一匹配。修改已有文件时优先用此工具，不要用 write_file 重写整个文件。",
		ToolCategoryBuiltin, []string{"file", "edit", "replace"},
		editFileSchema, editFileRequired,
		func(args map[string]interface{}) string { return h.toolEditFile(args) })
	annotateSemanticTool(registry, "edit_file", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSWriteLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	editLinesSchema, editLinesRequired := overlayCoreToolSchema("edit_lines", map[string]interface{}{
		"operation":  map[string]string{"type": "string", "description": "操作类型: replace（替换行）、insert（插入行）、delete（删除行）"},
		"start_line": map[string]string{"type": "integer", "description": "起始行号（1-indexed）。insert 时 0 表示插入到文件开头"},
	})
	reg("edit_lines", "按行号精确编辑文件（替换/插入/删除指定行）。比 edit_file 更精确——用行号定位，不怕重复内容。先用 read_file 查看行号，再用此工具编辑。",
		ToolCategoryBuiltin, []string{"file", "edit", "line", "patch"},
		editLinesSchema, editLinesRequired,
		func(args map[string]interface{}) string { return h.toolEditLines(args) })
	annotateSemanticTool(registry, "edit_lines", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSWriteLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	listDirectorySchema, listDirectoryRequired := overlayCoreToolSchema("list_directory", map[string]interface{}{
		"path": map[string]string{"type": "string", "description": "目录路径（可选；省略或相对路径时基于当前 Project directory / 工作目录，不要默认用户主目录）"},
	})
	reg("list_directory", "列出本机目录内容",
		ToolCategoryBuiltin, []string{"file", "directory", "list"},
		listDirectorySchema, listDirectoryRequired,
		func(args map[string]interface{}) string { return h.toolListDirectory(args) })
	annotateSemanticTool(registry, "list_directory", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSReadLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	globSchema, globRequired := overlayCoreToolSchema("Glob", nil)
	regCtxP("Glob", "按 glob 通配符查找本机文件路径，支持 ** 递归和 {html,md} 花括号。先发现相关文件，再用 read_file 查看内容。",
		ToolCategoryBuiltin, []string{"file", "glob", "search"},
		globSchema, globRequired,
		func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolGlobFiles(ctx, args)
		})
	annotateSemanticTool(registry, "Glob", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSReadLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	ripgrepSchema, ripgrepRequired := overlayCoreToolSchema("ripgrep", nil)
	regCtxP("ripgrep", "在本机文件中递归搜索文本或正则表达式，返回 file:line:content。适合查找函数、变量、配置项、错误信息；先用 ripgrep 定位候选行，再用 read_file 查看上下文。",
		ToolCategoryBuiltin, []string{"file", "ripgrep", "search"},
		ripgrepSchema, ripgrepRequired,
		func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolRipgrepFiles(ctx, args)
		})
	annotateSemanticTool(registry, "ripgrep", []tool.CapabilityProvision{{
		Capability: tool.CapabilityFSReadLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	sendFileSchema, sendFileRequired := overlayCoreToolSchema("send_file", map[string]interface{}{
		"phase_id": map[string]string{"type": "string", "description": workflowDocDeliveryPhaseIDSchemaDescription()},
		"doc_type": map[string]string{"type": "string", "description": workflowDocDeliveryTypeSchemaDescription()},
	})
	reg("send_file", "读取本机文件并交付：桌面端默认展示在当前对话；已在微信/飞书通道中则发回本对话即等于发到该通道",
		ToolCategoryBuiltin, []string{"file", "send", "share"},
		sendFileSchema, sendFileRequired,
		func(args map[string]interface{}) string { return h.toolSendFile(args) })
	// send_file also sends a local file into an IM conversation, which is an
	// external effect without a trusted receipt boundary in this slice: it is
	// catalog-registered under message.send.im and stays unmanaged. The
	// managed current-channel delivery outcome remains owned by the
	// receipt-aware channel delivery adapter.
	annotateSemanticTool(registry, "send_file", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageSendIM, Qualifiers: map[string]string{"format": "file"}, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})

	sendToIMSchema, sendToIMRequired := overlayCoreToolSchema("send_to_im", map[string]interface{}{
		"phase_id": map[string]string{"type": "string", "description": workflowDocDeliveryPhaseIDSchemaDescription()},
		"doc_type": map[string]string{"type": "string", "description": workflowDocDeliveryTypeSchemaDescription()},
	})
	reg("send_to_im", "桌面端把文件发到绑定 IM；已在微信/飞书通道中时用 send_file 发回本对话即可，勿报发送器未配置",
		ToolCategoryBuiltin, []string{"file", "send", "share", "wechat", "im", "feishu"},
		sendToIMSchema, sendToIMRequired,
		func(args map[string]interface{}) string { return h.toolSendToIM(args) })
	// send_to_im keeps its S2a current-channel delivery provision and
	// additionally provides message.send.im: one tool may carry several
	// capability provisions in a single annotation (the web_search
	// dual-qualifier precedent). Both families are external effects with no
	// trusted receipt boundary here, so the tool stays catalog-only.
	annotateSemanticTool(registry, "send_to_im", []tool.CapabilityProvision{
		{Capability: "artifact.deliver.current_channel", Qualifiers: map[string]string{"format": "file"}, Quality: 1},
		{Capability: tool.CapabilityMessageSendIM, Qualifiers: map[string]string{"format": "file"}, Quality: 1},
	}, []tool.EffectClass{tool.EffectExternalEffect})

	openSchema, openRequired := overlayCoreToolSchema("open", nil)
	reg("open", "用操作系统默认程序打开文件或网址。例如：打开 PDF 用默认阅读器、打开 .xlsx 用 Excel、打开 URL 用默认浏览器、打开文件夹用资源管理器。也支持 mailto: 链接。",
		ToolCategoryBuiltin, []string{"open", "launch", "browse"},
		openSchema, openRequired,
		func(args map[string]interface{}) string { return h.toolOpen(args) })
	// Launching via the OS handler is a host-local sensitive action the host
	// observes synchronously, so it crosses the builtin local mutation
	// receipt boundary.
	annotateSemanticTool(registry, "open", []tool.CapabilityProvision{{
		Capability: tool.CapabilitySystemLaunchLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- 后台任务管理工具 ---
	regP("async_wait", "管理本机后台任务（与 bash(background=true) 配合使用）",
		ToolCategoryBuiltin, []string{"wait", "async", "background", "task", "check"},
		map[string]interface{}{
			"action":     map[string]string{"type": "string", "description": "操作: check/wait/kill/list"},
			"task_id":    map[string]string{"type": "string", "description": "任务 ID"},
			"timeout":    map[string]string{"type": "integer", "description": "等待超时秒数（仅 wait）"},
			"tail_lines": map[string]string{"type": "integer", "description": "日志尾部行数"},
		}, nil,
		func(args map[string]interface{}, onProgress tool.ProgressCallback) string {
			return h.toolAsyncWait(args, onProgress)
		})

	// --- TTS voice synthesis ---
	ttsSchema, ttsRequired := overlayCoreToolSchema("tts", nil)
	reg("tts", "将文本转换为语音消息发送给用户。IM 通道以语音气泡形式发送，桌面面板播放语音。",
		ToolCategoryBuiltin, []string{"tts", "voice", "speech", "语音"},
		ttsSchema, ttsRequired,
		func(args map[string]interface{}) string { return h.toolTTS(args) })
	// Catalog registration only: speech synthesis hands audio to the channel
	// playback path, an external effect with no trusted receipt boundary, so
	// no intent rule maps to this capability in this slice.
	annotateSemanticTool(registry, "tts", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAudioSynthesizeSpeech, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})

	// Local playback only. The managed surface selects this adapter on
	// desktop/tui; IM voice send stays on the unmapped tts tool until a
	// trusted voice receipt exists. Schema is text-only: no channel or destination.
	reg("tts_local", "将文本合成为语音并在本机桌面或终端播放。不能发送语音气泡，也不能指定通道或投递目标。",
		ToolCategoryBuiltin, []string{"tts", "speech", "朗读", "本机语音"},
		map[string]interface{}{
			"text": map[string]string{"type": "string", "description": "要在本机朗读的文本"},
		}, []string{"text"},
		func(args map[string]interface{}) string { return h.toolTTSLocal(args) })
	annotateSemanticTool(registry, "tts_local", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAudioSynthesizeLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectLocalMutation})

	// Render-only speech artifact. Managed voice delivery consumes this
	// ArtifactRef; the handler never returns voice_base64 or channel targets.
	ttsRenderSchema, ttsRenderRequired := overlayCoreToolSchema("tts_render", nil)
	reg("tts_render", "将文本合成为语音产物。不播放、不发送，也不能指定通道或投递目标。",
		ToolCategoryBuiltin, []string{"tts", "speech", "语音产物"},
		ttsRenderSchema, ttsRenderRequired,
		func(args map[string]interface{}) string { return h.toolTTSRender(args) })
	annotateSemanticTool(registry, "tts_render", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAudioRenderSpeech, Quality: 1,
	}}, []tool.EffectClass{tool.EffectLocalMutation})
	annotateSemanticArtifacts(registry, "tts_render", nil, []tool.ArtifactContract{{Kind: "audio", MIMEType: "audio/wav", Required: true}})

	// --- ASR speech recognition (local SenseVoice) ---
	asrSchema, asrRequired := overlayCoreToolSchema("asr", map[string]interface{}{
		"known_speakers": map[string]string{"type": "integer", "description": "已知/用户确认的说话人数量（1-15）。0 或省略=自动估计。用户确认人数后应传入"},
		"speakers":       map[string]string{"type": "integer", "description": "known_speakers 的别名"},
	})
	reg("asr", audioconv.ASRToolDescription(),
		ToolCategoryBuiltin, []string{"asr", "transcribe", "transcription", "speech", "audio", "voice", "语音", "转写", "转录", "语音识别", "录音"},
		asrSchema, asrRequired,
		func(args map[string]interface{}) string { return h.toolASR(args) })
	annotateSemanticTool(registry, "asr", []tool.CapabilityProvision{{
		Capability: tool.CapabilityAudioTranscribeSpeech, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	// --- Long-term memory (unified) ---
	memorySchema, memoryRequired := overlayCoreToolSchema("memory", nil)
	memoryTool := corememory.ToolDefinitionSchema()
	reg("memory", memoryTool.Description,
		ToolCategoryBuiltin, memoryTool.Tags,
		memorySchema, memoryRequired,
		func(args map[string]interface{}) string { return h.toolMemory(args) })
	// The memory store is host-local state whose mutation the host observes
	// directly, so the family crosses the builtin local mutation receipt
	// boundary.
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_memory.
	annotateSemanticTool(registry, "memory", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMemoryManageAgent, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Experience learning governance ---
	reg("experience_learning", "Inspect and record experience-learning governance without executing changes. Actions include snapshot pointing to governance_summary, governance_summary.memory carrying the memory maintenance, governance_summary.routing_self_evolution carrying the routing_signals and tool_recovery_governance, tool_recovery provider/model/wire_api filters, governance_summary.a2a_discussion carrying read-only A2A trace inspection handoffs, next_actions, queues, follow_up_actions, routing_signals, tool_recovery/inspect_tool_recovery_governance/recovery_governance/tool_recovery_governance handoffs, memory_candidates, trace_details exposing read-only non_executing_boundary, build_*_draft helpers, build_blocked_skill_draft repair/evidence draft, record_followup, record_review, record_draft_review, and record_blocked_skill_draft_review. Responses expose recommended_focus_context, recommended_tool_call, governance_focus_context, and non_executing=true boundaries. This tool must never approve reviews, rewrite memory, change routing, retry execution, change credentials, write files, execute tools, notify users, or install skills by itself.",
		ToolCategoryBuiltin, []string{"experience", "learning", "governance", "memory", "routing", "review", "recovery"},
		map[string]interface{}{
			"action":                  map[string]string{"type": "string", "description": "Action: snapshot/governance_summary/next_actions/queues/follow_up_actions/routing_signals/tool_recovery/recovery_governance/tool_recovery_governance/inspect_tool_recovery_governance/build_routing_adjustment_draft/memory_candidates/build_memory_maintenance_draft/trace_details/build_followup/build_skill_draft/build_blocked_skill_draft/build_rollback_draft/build_escalation_brief/build_conflict_draft/record_followup/record_review/record_draft_review/record_blocked_skill_draft_review"},
			"query":                   map[string]string{"type": "string", "description": "Search or filter query for governance queues, memory candidates, routing signals, or trace details."},
			"q":                       map[string]string{"type": "string", "description": "Alias for query."},
			"trace_id":                map[string]string{"type": "string", "description": "Trace id for exact trace_details filtering, review, or draft-review attachment."},
			"source_trace_id":         map[string]string{"type": "string", "description": "Source trace id that a generated draft or follow-up action is based on."},
			"draft_kind":              map[string]string{"type": "string", "description": "Draft kind: skill_draft, rollback_workflow_draft, escalation_brief, conflict_reconciliation_draft, routing_adjustment_draft, memory_maintenance_draft."},
			"draft_id":                map[string]string{"type": "string", "description": "Exact governance draft id being reviewed, such as skill_draft:mark_needs_review:broken:."},
			"resolution":              map[string]string{"type": "string", "description": "For record_blocked_skill_draft_review: reopen or close."},
			"replacement_draft_id":    map[string]string{"type": "string", "description": "For record_blocked_skill_draft_review resolution=reopen: replacement governance draft id to preview."},
			"draft_markdown":          map[string]string{"type": "string", "description": "Markdown body for a non-executing draft review record."},
			"non_executing_boundary":  map[string]string{"type": "string", "description": "Caller-supplied boundary text confirming the record is audit-only and non-executing."},
			"status":                  map[string]string{"type": "string", "description": "Review or draft review status, such as approved/rejected/recorded/blocked."},
			"note":                    map[string]string{"type": "string", "description": "Reviewer note or audit note."},
			"actor":                   map[string]string{"type": "string", "description": "Human or system actor recording the review evidence."},
			"follow_up_action_kind":   map[string]string{"type": "string", "description": "Filter or record follow-up actions by kind, such as routing_adjustment_draft, skill_draft, rollback_workflow_draft, escalation_brief, conflict_reconciliation_draft, or memory_maintenance_draft."},
			"triggered_rollback_only": map[string]string{"type": "boolean", "description": "When true, only include follow-up actions that triggered rollback-only handling."},
			"tool":                    map[string]string{"type": "string", "description": "Tool name filter for routing_signals or tool_recovery governance."},
			"category":                map[string]string{"type": "string", "description": "Failure category filter for tool_recovery governance."},
			"provider":                map[string]string{"type": "string", "description": "Provider filter for tool_recovery governance."},
			"model":                   map[string]string{"type": "string", "description": "Model filter for tool_recovery governance."},
			"wire_api":                map[string]string{"type": "string", "description": "Wire API filter for tool_recovery governance."},
			"review_only":             map[string]string{"type": "boolean", "description": "When true, only return tool recovery summaries that require review."},
			"limit":                   map[string]string{"type": "integer", "description": "Maximum number of rows or summaries to return."},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolExperienceLearning(args) })
	// experience_learning is intentionally NOT a semantic provider in this
	// slice: its legacy `tool` filter parameter collides with the reserved
	// invocation-field vocabulary, so the closed canonical schema rejects it
	// (parameter_schema_invalid), exactly like query_audit_log's `tool_name`.
	// governance.inspect.experience gains a catalog provider once that
	// parameter is renamed through a governed contract change.

	// --- Active context compression (inspired by GenericAgent's working checkpoint) ---
	reg("compress_context", "主动压缩当前对话上下文。完成子任务后调用，将详细工具调用历史替换为摘要，释放 context 空间。",
		ToolCategoryBuiltin, []string{"context", "compress", "checkpoint", "summary"},
		map[string]interface{}{
			"summary":       map[string]string{"type": "string", "description": "当前工作状态摘要（已完成的工作、文件列表、关键决策、下一步计划）"},
			"preserve_last": map[string]string{"type": "integer", "description": "保留最近 N 条对话条目不压缩（可选，默认 4）"},
		}, []string{"summary"},
		func(args map[string]interface{}) string { return h.toolCompressContext(args) })

	// --- Merged tool: manage_template (create/list/launch) ---
	reg("manage_template", "会话模板管理（action: create/list/launch）。create 创建模板，list 列出所有模板，launch 使用模板启动会话。",
		ToolCategoryBuiltin, []string{"template", "create", "list", "launch"},
		map[string]interface{}{
			"action":       map[string]string{"type": "string", "description": "操作: create/list/launch"},
			"name":         map[string]string{"type": "string", "description": "模板名称（create/launch 时必填）"},
			"coding_tool":  map[string]string{"type": "string", "description": "工具名称（create 时必填）"},
			"project_path": map[string]string{"type": "string", "description": "项目路径（create 时可选）"},
			"model_config": map[string]string{"type": "string", "description": "模型配置（create 时可选）"},
			"yolo_mode":    map[string]string{"type": "boolean", "description": "是否开启 Yolo 模式（create 时可选）"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolManageTemplate(args) })
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_template.
	annotateSemanticTool(registry, "manage_template", []tool.CapabilityProvision{{
		Capability: tool.CapabilityTemplateManageSession, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Merged tool: manage_config (get/set/batch/schema/export/import) ---
	reg("manage_config", "配置管理（action: get/set/batch/schema/export/import）。get 获取配置，set 修改单项，batch 批量修改，schema 列出可配置项，export 导出，import 导入。MCP 服务器的安装/管理/配置用 manage_mcp，Skill 的安装/管理/运行用 manage_skill；不要直接读写 config.db 或 ~/.maclaw 下的文件来改配置。",
		ToolCategoryBuiltin, []string{"config", "get", "set", "settings", "batch", "schema", "export", "import"},
		map[string]interface{}{
			"action":    map[string]string{"type": "string", "description": "操作: get/set/batch/schema/export/import"},
			"section":   map[string]string{"type": "string", "description": "配置区域（get/set 时使用）"},
			"key":       map[string]string{"type": "string", "description": "配置项名称（set 时必填）"},
			"value":     map[string]string{"type": "string", "description": "新值（set 时必填）"},
			"changes":   map[string]string{"type": "string", "description": "JSON 数组（batch 时必填），每项含 section/key/value"},
			"json_data": map[string]string{"type": "string", "description": "配置 JSON 字符串（import 时必填）"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolManageConfig(args) })

	// --- LLM provider switch ---
	reg("switch_llm_provider", "换脑子：查看或切换 MaClaw 自身使用的 LLM 服务商。当用户说'换智谱'、'换minimax'、'用智谱想一下'、'换个模型'时切换；当用户问'现在用的什么模型'、'当前脑子是啥'、'你现在用的哪个服务商'时查询。不传 provider 返回当前服务商和可选列表；传入名称则立即切换。",
		ToolCategoryBuiltin, []string{"llm", "provider", "switch", "model", "brain"},
		map[string]interface{}{
			"llm_vendor": map[string]string{"type": "string", "description": "服务商名称，如 智谱、MiniMax、Custom1。支持模糊匹配，不区分大小写。不传则列出所有可用服务商。"},
		}, nil,
		func(args map[string]interface{}) string { return h.toolSwitchLLMProvider(args) })

	reg("set_nickname", "设置本机在 Hub 群聊中的昵称。当用户给你起名字（如'你叫安妮'、'以后叫你小明'）时，调用此工具上报新昵称，这样在群聊中 /call 和 @昵称 就能用新名字找到你。",
		ToolCategoryBuiltin, []string{"nickname", "name", "identity", "alias"},
		map[string]interface{}{
			"nickname": map[string]string{"type": "string", "description": "新昵称（如 安妮、小明）"},
		}, []string{"nickname"},
		func(args map[string]interface{}) string { return h.toolSetNickname(args) })
	// Catalog registration only: updating the Hub profile is an external
	// effect without a trusted receipt boundary in this slice, so no intent
	// rule maps to message.send.im and the tool stays unmanaged.
	annotateSemanticTool(registry, "set_nickname", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageSendIM, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})

	// --- Agent self-management ---
	reg("set_max_iterations", fmt.Sprintf("调整最大推理轮数。设置后会持久化保存，后续对话也会生效。当你判断任务复杂需要更多轮次时调用此工具扩展上限，任务简单时可缩减。范围 %d-%d。", config.MinAgentIterations, config.MaxAgentIterationsCap),
		ToolCategoryBuiltin, []string{"agent", "iterations", "limit"},
		map[string]interface{}{
			"max_iterations": map[string]string{"type": "integer", "description": fmt.Sprintf("新的最大轮数（%d-%d）", config.MinAgentIterations, config.MaxAgentIterationsCap)},
			"reason":         map[string]string{"type": "string", "description": "调整原因（用于日志记录）"},
		}, []string{"max_iterations"},
		func(args map[string]interface{}) string { return h.toolSetMaxIterations(args) })

	// --- Merged tool: manage_schedule (create/list/run/pause/resume/delete/update/list_targets) ---
	manageScheduleSchema, manageScheduleRequired := overlayCoreToolSchema("manage_schedule", map[string]interface{}{
		"action": map[string]string{"type": "string", "description": "操作: create/list/run/pause/resume/delete/update/list_targets"},
	})
	reg("manage_schedule", "定时任务管理（所有本地 IM 通道可用）。action: create/list/run/pause/resume/delete/update/list_targets。run 会立即在后台执行指定任务；pause/resume 暂停或恢复任务。list_targets 的 channel：lansenger（群/人）、weixin/telegram/qq/slack（self=最近会话）、device（码卡龙设备，仅 self）。create/update 可配 delivery 推送；蓝信 group_name 可解析为 group_id。即时发消息请用 im_message，不要用定时任务硬绕。",
		ToolCategoryBuiltin, []string{"schedule", "task", "cron", "timer", "interval", "create", "list", "run", "execute", "trigger", "pause", "resume", "delete", "update", "delivery", "im"},
		manageScheduleSchema, manageScheduleRequired,
		func(args map[string]interface{}) string { return h.toolManageSchedule(args) })
	// Legacy merged entry: still annotated as schedule.manage.local /
	// external_effect for unmanaged turns. The managed surface selects
	// schedule_administer instead and never calls this handler.
	annotateSemanticTool(registry, "manage_schedule", []tool.CapabilityProvision{{
		Capability: tool.CapabilityScheduleManageLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})

	reg("schedule_administer", "管理本机定时任务（仅 list/create/update/delete/pause/resume）。不能绑定渠道投递，也不能 list_targets 或立即外发。到点发给当前群/人由独立的 schedule.dispatch 选择登记，不写进本工具参数。",
		ToolCategoryBuiltin, []string{"schedule", "task", "cron", "timer", "list", "create", "delete", "update", "pause", "resume"},
		map[string]interface{}{
			"action":           map[string]string{"type": "string", "description": "操作: list/create/update/delete/pause/resume"},
			"id":               map[string]string{"type": "string", "description": "任务 ID（update/delete/pause/resume 时必填）"},
			"name":             map[string]string{"type": "string", "description": "任务名称（create 时必填）"},
			"task_action":      map[string]string{"type": "string", "description": "到时要在本机执行的操作（create/update）"},
			"hour":             map[string]string{"type": "integer", "description": "执行时间-小时（0-23）"},
			"minute":           map[string]string{"type": "integer", "description": "执行时间-分钟（0-59，默认0）"},
			"day_of_week":      map[string]string{"type": "integer", "description": "星期几（-1=每天, 0=周日...6=周六）"},
			"day_of_month":     map[string]string{"type": "integer", "description": "每月几号（-1=不限, 1-31）"},
			"interval_minutes": map[string]string{"type": "integer", "description": "重复间隔分钟数（>0 启用间隔模式）"},
			"start_date":       map[string]string{"type": "string", "description": "生效开始日期（格式 2006-01-02）"},
			"end_date":         map[string]string{"type": "string", "description": "生效结束日期（格式 2006-01-02）"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolAdministerScheduledTask(args) })
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_schedule.
	annotateSemanticTool(registry, "schedule_administer", []tool.CapabilityProvision{{
		Capability: tool.CapabilityScheduleAdministerLocal, Quality: 1,
	}}, []tool.EffectClass{tool.EffectLocalMutation})

	// --- Immediate IM message (proactive push, independent of schedule) ---
	imMessageSchema, imMessageRequired := overlayCoreToolSchema("im_message", nil)
	reg("im_message", "即时向 IM 通道发文本或文件（蓝信群/人、微信/Telegram/QQ/Slack 最近会话、码卡龙设备）。action: list_targets|send|send_file（可省略：有 text 则 send，有 path 则 send_file，有 query/群名则 list）。用户说「给蓝信某群发…」「推送到微信」「发到 Slack」时用本工具，不要用 manage_schedule 绕路。send 需 text + group_name/group_id/user_id（device 通道仅支持 user_id=self，Slack 可用 user_id=self 表示最近会话）。send_file 上传本机文件（目前仅蓝信 lansenger 支持），需 path + group_name/group_id/user_id，可带 text 作为说明文字。",
		ToolCategoryBuiltin, []string{"im", "message", "lansenger", "weixin", "telegram", "qq", "slack", "device", "hardware", "码卡龙", "push", "notify", "group"},
		imMessageSchema, imMessageRequired,
		func(args map[string]interface{}) string { return h.toolIMMessage(args) })
	// Catalog registration only: pushing a message/file to an IM channel is
	// an external effect without a trusted receipt boundary in this slice, so
	// no intent rule maps to message.send.im and the tool stays unmanaged.
	annotateSemanticTool(registry, "im_message", []tool.CapabilityProvision{
		{Capability: tool.CapabilityMessageSendIM, Qualifiers: map[string]string{"format": "text"}, Quality: 1},
		{Capability: tool.CapabilityMessageSendIM, Qualifiers: map[string]string{"format": "file"}, Quality: 1},
	}, []tool.EffectClass{tool.EffectExternalEffect})

	// --- Audit log query tool (Phase 2 upgrade) ---
	reg("query_audit_log", "查询安全审计日志，可按时间范围、工具名、风险等级筛选",
		ToolCategoryBuiltin, []string{"audit", "security", "log", "query"},
		map[string]interface{}{
			"since":      map[string]string{"type": "string", "description": "开始时间（RFC3339 格式，如 2024-01-01T00:00:00Z）"},
			"until":      map[string]string{"type": "string", "description": "结束时间（RFC3339 格式）"},
			"tool_name":  map[string]string{"type": "string", "description": "按工具名筛选"},
			"risk_level": map[string]string{"type": "string", "description": "按风险等级筛选（low/medium/high/critical）"},
			"limit":      map[string]string{"type": "integer", "description": "最多返回条数（默认 20）"},
		}, nil,
		func(args map[string]interface{}) string { return h.toolQueryAuditLog(args) })
	// query_audit_log is intentionally NOT a semantic provider: its legacy
	// `tool_name` filter parameter collides with the reserved invocation-field
	// vocabulary. Managed security.audit.read is the host-owned
	// semantic_read_trusted_audit adapter. session_search stays annotated for
	// unmanaged/legacy turns and is unpublished from the managed catalog.

	// --- Session search tool (cross-session FTS5 full-text search) ---
	reg("session_search", "搜索历史对话记录。在所有已保存的会话中进行全文搜索，返回匹配的会话片段、时间戳、主题和平台信息。",
		ToolCategoryBuiltin, []string{"session", "search", "history", "recall", "conversation"},
		map[string]interface{}{
			"query":       map[string]string{"type": "string", "description": "搜索关键词"},
			"max_results": map[string]string{"type": "integer", "description": "最大结果数（默认 10）"},
		}, []string{"query"},
		func(args map[string]interface{}) string { return h.toolSessionSearch(args) })
	annotateSemanticTool(registry, "session_search", []tool.CapabilityProvision{{
		Capability: tool.CapabilitySecurityAuditRead, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	// --- User model management tool (dialectic user modeling) ---
	reg("manage_user_model", "管理用户画像。查看、修正、重置，或删掉某一维里的某一条取值。",
		ToolCategoryBuiltin, []string{"user", "profile", "preference", "model"},
		map[string]interface{}{
			"action":    map[string]string{"type": "string", "description": "操作类型: view（查看画像）、correct（修正维度）、reset（清空整条维度）、remove（删掉维度里的某一条取值）"},
			"dimension": map[string]string{"type": "string", "description": "维度名称（correct/reset/remove 时必填）: communication_style, work_patterns, delivery_preferences, domain_expertise, technical_level, preferred_languages, tool_preferences, current_goals, taboos, collaboration_rhythm"},
			"value":     map[string]string{"type": "string", "description": "取值（correct 时是新值；remove 时是要删掉的那一条，如 taboos 里的 PDF）"},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolManageUserModel(args) })
	// These entries stay annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_administer_trusted_config.
	for _, name := range []string{"manage_config", "switch_llm_provider", "set_max_iterations"} {
		annotateSemanticTool(registry, name, []tool.CapabilityProvision{{
			Capability: tool.CapabilityConfigManageSelf, Quality: 1,
		}}, []tool.EffectClass{tool.EffectSensitive})
	}
	// manage_user_model stays annotated for unmanaged/legacy turns. The managed
	// catalog unpublishes it in favor of semantic_manage_user_profile.
	annotateSemanticTool(registry, "manage_user_model", []tool.CapabilityProvision{{
		Capability: tool.CapabilityProfileManageUser, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Web search & fetch tools ---
	// web_search stays annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_search_trusted_web.
	webSearchSchema, webSearchRequired := overlayCoreToolSchema("web_search", nil)
	reg("web_search", "搜索互联网内容，查询天气、新闻、汇率、股价等实时信息。返回搜索结果列表（标题、URL、摘要）。适用于查找资料、技术文档、最新信息等。搜索 API 失效、超时、被拦，或结果不含查询中的目标站点（如 OpenReview）时，自动继续用真实浏览器兜底搜索 Google/Bing。",
		ToolCategoryBuiltin, []string{"web", "search", "internet", "google", "query", "network"},
		webSearchSchema, webSearchRequired,
		func(args map[string]interface{}) string { return h.toolWebSearch(args) })
	annotateSemanticTool(registry, "web_search", []tool.CapabilityProvision{
		{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "reference"}, Quality: 1},
		{Capability: "information.search.web", Qualifiers: map[string]string{"freshness": "current"}, Quality: 1},
	}, []tool.EffectClass{tool.EffectReadOnly})

	webFetchSchema, webFetchRequired := overlayCoreToolSchema("web_fetch", nil)
	reg("web_fetch", "抓取指定 URL 的网页内容并提取正文文本。支持自动编码检测（GBK/UTF-8 等）、HTML 正文提取。可选 JS 渲染（需本机安装 Chrome）。下载文件时务必传 save_path（相对路径落在当前工作目录）。通用 HTTP/PDF 下载优先用 download_file 或本工具+save_path，不要安装 ClawHub 的 wget/curl skill。抓取与下载都内置反爬升级：遇 Cloudflare/403 拦截自动逐级升级（浏览器请求头 → 模拟 Chrome TLS 指纹 → 复用浏览器会话 cookie，后者需先用 browser 工具打开过该网站）。下载过程日志见 ~/.maclaw/logs/download.log。长页面支持续读：当返回 has_more=true 时，请使用 offset=next_offset 继续读取后续内容。",
		ToolCategoryBuiltin, []string{"web", "fetch", "download", "url", "browse", "network"},
		webFetchSchema, webFetchRequired,
		func(args map[string]interface{}) string { return h.toolWebFetch(args) })
	// web_fetch stays annotated for unmanaged/legacy turns. The managed
	// catalog unpublished this soup in favor of semantic_fetch_trusted_web.
	annotateSemanticTool(registry, "web_fetch", []tool.CapabilityProvision{{
		Capability: tool.CapabilityInformationFetchWeb, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	downloadFileSchema, downloadFileRequired := overlayCoreToolSchema("download_file", nil)
	reg("download_file", "将 HTTP/HTTPS URL 下载到当前工作目录（顶栏 working_directory / 项目工作区）。通用文件与 PDF 下载的首选工具；返回绝对路径。不要为简单下载去 Hub 安装 wget/curl/Paper Fetch。内置反爬升级链：被 Cloudflare/403 拦截时自动逐级升级（浏览器请求头 → 模拟 Chrome TLS 指纹 → 复用浏览器会话 cookie）；网络错误与 429/5xx 自动退避重试。终极手段：via_browser=true 让浏览器亲自下载（真实内核 cookie/指纹/JS 环境，可过强反爬与内联 PDF）。下载过程日志见 ~/.maclaw/logs/download.log。",
		ToolCategoryBuiltin, []string{"download", "file", "http", "https", "pdf", "url", "wget", "curl", "fetch"},
		downloadFileSchema, downloadFileRequired,
		func(args map[string]interface{}) string { return h.toolDownloadFile(args) })
	// Downloading writes a local artifact: a host-local sensitive mutation
	// whose outcome the host observes directly, so it crosses the builtin
	// local mutation receipt boundary.
	annotateSemanticTool(registry, "download_file", []tool.CapabilityProvision{{
		Capability: tool.CapabilityArtifactAcquireRemote, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// --- Unified office document tool ---
	regCtxP("database", database.ToolDescription(),
		ToolCategoryBuiltin, []string{"database", "mysql", "postgres", "postgresql", "sqlserver", "access", "excel", "query", "data", "库", "schema", "表", "表结构", "查看"},
		database.ToolProperties(), []string{"action"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolDatabaseWithContext(ctx, args)
		})
	annotateSemanticTool(registry, "database", []tool.CapabilityProvision{{
		Capability: tool.CapabilityBusinessDataDatabase, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// Read-only projection of the same handler. Restricted workflow states
	// deny business.data.database, so a lookup must not have to be granted the
	// mutating capability. semanticManagedInvocationRefusal holds this
	// adapter to inspect/query/read_table.
	regCtxP("database_query", database.ToolDescriptionReadOnly(),
		ToolCategoryBuiltin, []string{"database", "sql", "query", "inspect", "readonly", "库", "schema", "表", "表结构", "查看"},
		database.ToolProperties(), []string{"action"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			if msg, refused := database.RefuseWriteForReadOnlyTool(args); refused {
				return msg
			}
			return h.toolDatabaseWithContext(ctx, args)
		})
	annotateSemanticTool(registry, "database_query", []tool.CapabilityProvision{{
		Capability: tool.CapabilityBusinessDataRead, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	regCtxP("mailbox_query", mailbox.ToolDescriptionQuery(),
		ToolCategoryBuiltin, []string{"mailbox", "email", "imap", "inbox", "邮箱", "邮件"},
		mailbox.QueryProperties(), []string{"action"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolMailboxQuery(ctx, args)
		})
	annotateSemanticTool(registry, "mailbox_query", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageReadMailbox, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})
	regCtxP("mailbox_send", mailbox.ToolDescriptionSend(),
		ToolCategoryBuiltin, []string{"mailbox", "email", "smtp", "send", "邮箱", "发信"},
		mailbox.SendProperties(), []string{"action"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolMailboxSend(ctx, args)
		})
	annotateSemanticTool(registry, "mailbox_send", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageSendMailbox, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})
	regCtxP("mailbox_configure", mailbox.ToolDescriptionConfigure(),
		ToolCategoryBuiltin, []string{"mailbox", "email", "imap", "smtp", "邮箱", "配置邮箱"},
		mailbox.ConfigureProperties(), []string{"action", "email", "name"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolMailboxConfigure(ctx, args)
		})
	annotateSemanticTool(registry, "mailbox_configure", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageConfigureMailbox, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})
	regCtxP("mailbox_delete", mailbox.ToolDescriptionDelete(),
		ToolCategoryBuiltin, []string{"mailbox", "email", "imap", "delete", "邮箱", "删除邮件"},
		mailbox.DeleteProperties(), []string{"action"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolMailboxDelete(ctx, args)
		})
	annotateSemanticTool(registry, "mailbox_delete", []tool.CapabilityProvision{{
		Capability: tool.CapabilityMessageDeleteMailbox, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})
	regCtxP("mailbox_organize", mailbox.ToolDescriptionOrganize(),
		ToolCategoryBuiltin, []string{"mailbox", "email", "imap", "move", "label", "flag", "邮箱", "整理邮件", "标签"},
		mailbox.OrganizeProperties(), []string{"action", "uids"}, func(ctx context.Context, args map[string]interface{}, _ tool.ProgressCallback) string {
			return h.toolMailboxOrganize(ctx, args)
		})

	officeSchema, officeRequired := overlayCoreToolSchema("office", map[string]interface{}{
		"phase_id": map[string]string{"type": "string", "description": workflowDocGeneratePDFPhaseIDSchemaDescription()},
		"doc_type": map[string]string{"type": "string", "description": "文档类型（generate_pdf 时可选）: requirements/design/task_plan。影响文件名前缀，不传则使用通用前缀。"},
	})
	reg("office", "Office/PDF/文本数据文档工具（内置原生解析，无需 Python/Word）。action：read_document（推荐，自动识别 .pdf/.doc/.docx/.xls/.xlsx/.csv/.ppt/.pptx，以及 .txt/.md/.json/.xml/.yaml/.yml/.log）、read_doc/read_docx/read_pdf、read_excel、write_excel、read_pptx、write_pptx、write_docx、preview_pptx、import_ppt_template、generate_pdf。import_ppt_template（别名 register_ppt_template）将本地 .pptx（含成品 PPT）解析并注册为可复用的导入模板，传入 file_path（可选先用 preview_pptx 看代表页；若已在 data 中提供 {label,summary,keywords,slots} 则直接校验注册并跳过内部模型分析），返回 {id,label,summary,keywords,usage}，后续直接在 write_pptx 的 data.theme 中填该 id 即可套版。write_docx（别名 generate_docx/write_word）原生生成 Word 文档 .docx（无需 Python/Word/安装 skill）：data 为 {\"title\":\"大标题\",\"byline\":\"题目下方的署名行，如 学院　学号　姓名\",\"blocks\":[{\"type\":\"heading1|heading2|heading3|para|bullet\",\"text\":\"…\"}]}，可选 style 覆盖 {\"body_font\",\"body_size_pt\",\"title_font\",\"title_size_pt\",\"heading_font\",\"line_spacing\",\"no_first_indent\"}。默认即中文作业排版：标题黑体加粗居中（四号14pt）、署名宋体居中、二级标题黑体加粗小四、正文宋体小四、行距1.25倍、首行缩进两字；用户指定了字体/字号/行距时用 style 传入。生成 Word 文档一律用 write_docx，不要用 write_excel 或 generate_pdf 代替。preview_pptx 将 .pptx 每页渲染为 PNG/JPEG 图片（可选 width/output_dir/format/slide_offset/max_slides 参数），默认输出到 <文件名>_preview 目录。生成 PPT 后按附带的预览图检查文字溢出、重叠、版式与配色，有问题则调整 data 重新写入。write_pptx（别名 generate_pptx）原生生成专业版式 .pptx，并原生支持已导入的企业/自定义 PPT 模板一键套版（theme 直接填风格或导入模板 id 即可，无需搜索本地模板文件或用 Python 后处理）：封面、强调色条、卡片、时间线、对比栏、指标卡、页脚页码，每套风格有独立的版式语言，不是白底标题加项目符号。data 大纲为 {\"title\",\"subtitle\",\"purpose\",\"theme\":\"auto|<内置风格id>|<自定义或导入模板id>\",\"slides\":[{\"title\",\"kicker\",\"layout\":\"auto|bullets|cards|timeline|comparison|section|agenda|kpi|quote|closing\",\"bullets\",\"notes\",\"images\":[{\"path\":\"...\"}],\"charts\":[{\"chart_type\":\"bar\",\"title\":\"...\",\"categories\":[],\"series\":[{\"name\":\"...\",\"values\":[]}]}],\"tables\":[{\"headers\":[],\"rows\":[[\"\"]]}]}]}。theme 填用户选定的风格/导入模板 id（兼容旧别名 business/academic/warm/launch/tech/education/ceremony/minimal/modern），或 auto 并写 purpose，由用途自动选风格（生日→handmade，答辩→research，发布会/品牌→magazine，课件→course，年会/个人介绍→eink，经营汇报→clean，技术分享→sketch，数据看板→dashboard，复古故事→retro，研讨白板→whiteboard，战略咨询→mckinsey，党建汇报→official，年报/财报→finance，深色科技→aurora，营销方案→marketing，医疗讲座→medical，高层汇报→boardroom，ESG/可持续→emerald，冲刺动员→summit，品牌焕新→violet，愿景创新→nova，高级灰→graphite）。2–6 条要点用 cards，阶段步骤用 timeline，双栏对比用 comparison，目录用 agenda，分节用 section，指标写成「数值 | 标签」并设 layout=kpi，结尾用 closing。charts 写入可编辑的 PowerPoint 图表对象，tables 写入原生表格，images 嵌入图片——以上元素在内置风格和导入模板上均受支持。输出到 file_path，无需 Python/pip。read_excel 仅接受 .xls/.xlsx/.csv，read_pptx 仅接受 .pptx；需读取其他 Office 格式文本时用 read_document。read_excel 默认最多返回 1000 行（max_rows 最大 5000），read_pptx 默认最多返回 100 页（max_slides 最大 500）；truncated=true 时可用 next_offset 作为 slide_offset 分段读取。读文档优先 read_document，禁止对二进制文件用 read_file。仅当失败不属于 error_class=encrypted、error_class=malformed、error_class=source_changed、error_class=input_too_large、error_class=output_too_large 时，才可用 craft_tool 处理不支持格式；这些安全、版本或资源拒绝必须按工具提示处理，不得用其他解析器绕过。",
		ToolCategoryBuiltin, []string{"office", "pdf", "doc", "docx", "excel", "xlsx", "xls", "csv", "pptx", "ppt", "document", "spreadsheet", "presentation", "word", "write_docx", "生成word", "word文档"},
		officeSchema, officeRequired,
		func(args map[string]interface{}) string { return h.toolOffice(args) })
	// Legacy office soup. Managed spreadsheet writes unpublish this entry
	// and use semantic_write_trusted_office. The same handler natively writes
	// Word documents (write_docx), so format=word is a real provision of this
	// capability instead of a keyword that routes Word requests to a
	// spreadsheet-only writer (2026-12-21 production: a Word essay request
	// was served an improvised xlsx "备份" because word had no producer).
	annotateSemanticTool(registry, "office", []tool.CapabilityProvision{
		{Capability: tool.CapabilityDocumentWriteOffice, Qualifiers: map[string]string{"format": "spreadsheet"}, Quality: 1},
		{Capability: tool.CapabilityDocumentWriteOffice, Qualifiers: map[string]string{"format": "word"}, Quality: 1},
	}, []tool.EffectClass{tool.EffectSensitive})

	// --- MIS structured data and AgentView transaction workspace ---
	reg("mis_data", "Structured MIS data tool for semantic business intents, business actions, and local AgentView transaction workspace.",
		ToolCategoryBuiltin, []string{"mis", "data", "business", "agent_view", "transaction", "structured"},
		map[string]interface{}{
			"action":              map[string]string{"type": "string", "description": "Action name. Use list_business_objects and resolve_object_role for MaClaw App object-role binding; use list_agent_transactions to open the local right-side transaction workspace without requiring the MIS service."},
			"query":               map[string]string{"type": "string", "description": "Natural-language business intent query for resolve_intent."},
			"domain":              map[string]string{"type": "string", "description": "Optional MIS domain filter."},
			"business_action_id":  map[string]string{"type": "string", "description": "Business action id for get_business_action, execute_business_action, or transaction filtering."},
			"dataset_id":          map[string]string{"type": "string", "description": "Dataset/business object id for data actions or transaction filtering."},
			"object_role":         map[string]string{"type": "string", "description": "Semantic MaClaw App object role, such as expense_report or employee. Record and approval actions resolve it to dataset_id when dataset_id is omitted."},
			"app_id":              map[string]string{"type": "string", "description": "MaClaw App id used when resolving object_role bindings."},
			"blueprint_id":        map[string]string{"type": "string", "description": "MaClaw App blueprint id used when resolving object_role bindings."},
			"require_initialized": map[string]string{"type": "boolean", "description": "For resolve_object_role, require that the mapped dataset has already been installed/initialized."},
			"record_id":           map[string]string{"type": "string", "description": "Record id for record-level operations."},
			"data":                map[string]string{"type": "object", "description": "Structured payload for writes, validation, imports, queries, or action execution."},
			"limit":               map[string]string{"type": "integer", "description": "Optional result limit."},
			"dry_run":             map[string]string{"type": "boolean", "description": "Validate business action execution without committing."},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolMISData(args) })
	annotateSemanticTool(registry, "mis_data", []tool.CapabilityProvision{{
		Capability: tool.CapabilityBusinessDataMIS, Quality: 1,
	}}, []tool.EffectClass{tool.EffectSensitive})

	// The query half of the same integration. It reaches the same backend, so
	// this is a narrower projection rather than a second implementation: the
	// open `data` payload and dry_run are gone because neither means anything
	// to a read, and semanticManagedInvocationRefusal holds this adapter to
	// the read action list.
	//
	// It exists as its own capability so that a lookup does not have to be
	// granted the ability to mutate, and so the restricted workflow states
	// that deny business-data mutation still allow the lookup.
	reg("mis_query", "Read-only structured MIS queries: discovery, records, views, dashboards, reports and approval inspection. Cannot change business data.",
		ToolCategoryBuiltin, []string{"mis", "data", "business", "query", "structured", "read"},
		map[string]interface{}{
			"action":              map[string]string{"type": "string", "description": "Read action name, such as query_records, get_record, list_datasets, run_report or resolve_intent."},
			"query":               map[string]string{"type": "string", "description": "Natural-language business intent query for resolve_intent."},
			"domain":              map[string]string{"type": "string", "description": "Optional MIS domain filter."},
			"business_action_id":  map[string]string{"type": "string", "description": "Business action id for get_business_action or transaction filtering."},
			"dataset_id":          map[string]string{"type": "string", "description": "Dataset/business object id for data actions or transaction filtering."},
			"object_role":         map[string]string{"type": "string", "description": "Semantic MaClaw App object role, such as expense_report or employee. Record actions resolve it to dataset_id when dataset_id is omitted."},
			"app_id":              map[string]string{"type": "string", "description": "MaClaw App id used when resolving object_role bindings."},
			"blueprint_id":        map[string]string{"type": "string", "description": "MaClaw App blueprint id used when resolving object_role bindings."},
			"require_initialized": map[string]string{"type": "boolean", "description": "For resolve_object_role, require that the mapped dataset has already been installed/initialized."},
			"record_id":           map[string]string{"type": "string", "description": "Record id for record-level reads."},
			"limit":               map[string]string{"type": "integer", "description": "Optional result limit."},
		}, []string{"action"},
		func(args map[string]interface{}) string { return h.toolMISData(args) })
	annotateSemanticTool(registry, "mis_query", []tool.CapabilityProvision{{
		Capability: tool.CapabilityBusinessDataRead, Quality: 1,
	}}, []tool.EffectClass{tool.EffectReadOnly})

	// --- PDF generation tool - backward-compatible alias ---
	generatePDFSchema, generatePDFRequired := overlayCoreToolSchema("generate_pdf", map[string]interface{}{
		"phase_id": map[string]string{"type": "string", "description": workflowDocGeneratePDFPhaseIDSchemaDescription()},
		"doc_type": map[string]string{"type": "string", "description": "文档类型（可选）: requirements/design/task_plan。影响文件名前缀，不传则使用通用前缀。"},
	})
	reg("generate_pdf", "生成 PDF 文档并发送给用户。将正文渲染为专业排版的 PDF 文件。参数 title 用作 PDF 封面标题，doc_type 可选用于文件名前缀分类。",
		ToolCategoryBuiltin, []string{"pdf", "document", "generate"},
		generatePDFSchema, generatePDFRequired,
		func(args map[string]interface{}) string {
			args["action"] = "generate_pdf"
			return h.toolOffice(args)
		})
	annotateSemanticTool(registry, "generate_pdf", []tool.CapabilityProvision{{
		Capability: "document.generate.file", Qualifiers: map[string]string{"format": "pdf"}, Quality: 1,
	}}, []tool.EffectClass{tool.EffectLocalMutation})
	annotateSemanticArtifacts(registry, "generate_pdf", nil, []tool.ArtifactContract{{Kind: "document", MIMEType: "application/pdf", Required: true}})

	// --- SSH remote server tools ---
	sshSchema, sshRequired := overlayCoreToolSchema("ssh", map[string]interface{}{
		"command": map[string]interface{}{"type": "string", "description": "Command to execute (required for exec/exec_background). For long scripts, write/upload a script file first, then execute that file.", "maxLength": maxAgentLoopInlineSSHCommandRunes},
	})
	reg("ssh", "SSH 远程服务器管理（connect/exec/exec_background/check_task/wait_task/list_tasks/kill_task/upload/download/list/close）。长命令自动转后台模式，支持 SFTP 文件传输。",
		ToolCategoryBuiltin, []string{"ssh", "remote", "server", "connect", "exec", "background", "upload", "download", "sftp"},
		sshSchema, sshRequired,
		func(args map[string]interface{}) string { return h.toolSSH(args) })
	// Soup ssh is unpublished only while trusted bound-session SSH is published.
	annotateSemanticTool(registry, "ssh", []tool.CapabilityProvision{{
		Capability: tool.CapabilityShellExecuteRemoteHost, Quality: 1,
	}}, []tool.EffectClass{tool.EffectExternalEffect})

	// --- Backward compatibility aliases for merged tools ---
	// These allow old tool names to still work if the LLM uses them.
	alias := func(oldName string, handler ToolHandler) {
		registry.Register(RegisteredTool{
			Name:    oldName,
			Status:  RegToolAvailable,
			Source:  "builtin-alias",
			Handler: handler,
		})
	}
	// Config aliases
	alias("get_config", func(args map[string]interface{}) string { return h.toolGetConfig(args) })
	alias("update_config", func(args map[string]interface{}) string { return h.toolUpdateConfig(args) })
	alias("batch_update_config", func(args map[string]interface{}) string { return h.toolBatchUpdateConfig(args) })
	alias("list_config_schema", func(args map[string]interface{}) string { return h.toolListConfigSchema() })
	alias("export_config", func(args map[string]interface{}) string { return h.toolExportConfig() })
	alias("import_config", func(args map[string]interface{}) string { return h.toolImportConfig(args) })
	// Template aliases
	alias("create_template", func(args map[string]interface{}) string { return h.toolCreateTemplate(args) })
	alias("list_templates", func(args map[string]interface{}) string { return h.toolListTemplates() })
	alias("launch_template", func(args map[string]interface{}) string { return h.toolLaunchTemplate(args) })
	// Schedule aliases
	alias("create_scheduled_task", func(args map[string]interface{}) string { return h.toolCreateScheduledTask(args) })
	alias("list_scheduled_tasks", func(args map[string]interface{}) string { return h.toolListScheduledTasks() })
	alias("delete_scheduled_task", func(args map[string]interface{}) string { return h.toolDeleteScheduledTask(args) })
	alias("update_scheduled_task", func(args map[string]interface{}) string { return h.toolUpdateScheduledTask(args) })

	// The backward-compat aliases mirror the merged entries they delegate to.
	// Config/template aliases share the managed sensitive families; schedule
	// aliases stay catalog-only external like manage_schedule.
	for _, name := range []string{
		"get_config", "update_config", "batch_update_config",
		"list_config_schema", "export_config", "import_config",
	} {
		annotateSemanticTool(registry, name, []tool.CapabilityProvision{{
			Capability: tool.CapabilityConfigManageSelf, Quality: 1,
		}}, []tool.EffectClass{tool.EffectSensitive})
	}
	for _, name := range []string{"create_template", "list_templates", "launch_template"} {
		annotateSemanticTool(registry, name, []tool.CapabilityProvision{{
			Capability: tool.CapabilityTemplateManageSession, Quality: 1,
		}}, []tool.EffectClass{tool.EffectSensitive})
	}
	for _, name := range []string{
		"create_scheduled_task", "list_scheduled_tasks",
		"delete_scheduled_task", "update_scheduled_task",
	} {
		annotateSemanticTool(registry, name, []tool.CapabilityProvision{{
			Capability: tool.CapabilityScheduleManageLocal, Quality: 1,
		}}, []tool.EffectClass{tool.EffectExternalEffect})
	}
	if h != nil && h.app != nil {
		registerSharedPageTools(registry, h.app)
		registerMultiBotTools(registry, h.app.multiBot())
	}
}

// annotateSemanticTool attaches a governed capability provision at the same
// registration boundary as the handler/schema. It deliberately does not make
// any decision about when the implementation is exposed.
func annotateSemanticTool(registry *ToolRegistry, name string, provisions []tool.CapabilityProvision, effects []tool.EffectClass) {
	if registry == nil {
		return
	}
	registered, ok := registry.Get(name)
	if !ok {
		return
	}
	registered.CapabilityProvisions = provisions
	registered.SemanticEffects = effects
	_ = registry.Register(*registered)
	if tool.IsLegacyModelDynamicGateway(name) {
		return
	}
	if _, ok := tool.LegacyAdapterProvisionForTool(name, time.Now().UTC()); !ok {
		log.Printf("[legacy-adapter] registered %q without a reviewed provision; unmanaged turns will drop it", name)
	}
}

// annotateSemanticArtifacts keeps tool implementation and ArtifactRef contracts
// at the same registration boundary as capability/effect declarations.
func annotateSemanticArtifacts(registry *ToolRegistry, name string, consumes, produces []tool.ArtifactContract) {
	if registry == nil {
		return
	}
	registered, ok := registry.Get(name)
	if !ok {
		return
	}
	registered.SemanticConsumes = consumes
	registered.SemanticProduces = produces
	_ = registry.Register(*registered)
}

// markSemanticControlPlane documents compatibility gateways that must never
// become semantic task providers. They remain callable only through their
// dedicated management/execution adapters while migration removes them from
// ordinary agent surfaces.
func markSemanticControlPlane(registry *ToolRegistry, name string) {
	if registry == nil {
		return
	}
	registered, ok := registry.Get(name)
	if !ok {
		return
	}
	registered.SemanticCatalogState = SemanticCatalogFixedControlPlane
	_ = registry.Register(*registered)
}
