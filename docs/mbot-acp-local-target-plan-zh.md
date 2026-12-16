# MBot 通过 ACP 操作本机编程工具改进计划（2026-12-16，第二轮评审修订版）

> 相对上一版的修订：
> 1. 修正事实：云 Bot 的 ACP client 配置在服务端用户 `config/app_config.json`（当前无任何 `acp_*` 键）；`corelib/acpagent` 在 localrelay 下已不声明 fs 能力、不发送 token、fs=nil（`runner.go:84-100,136-144`），本次只需把 localrelay 的 `AutoApprove` 强制关掉；
> 2. 修正错误：Windows 现有 `terminateProcess` 只 `cmd.Process.Kill()` 杀根进程（`client_kill_windows.go:8-13`），**不能**直接当进程树回收复用，计划里改为新增 Job Object / taskkill 树杀；
> 3. 明确预期：v1 的本机 Antigravity 目标是**无头 CLI 会话** `%LOCALAPPDATA%\agy\bin\agy.exe acp`（每次工具调用新开进程），不是驱动已经打开的 Antigravity IDE 窗口；IDE 控制（`agentapi.bat` / `language_server.exe agentapi`）协议未验证，单列为调研项；
> 4. 收紧范围：v1 只支持 `host`（Mode B）+ `stdio` 目标，`tcp` 目标与 Bot 级开关移到 P2 可选；P0 只开用户级 AppConfig 开关；
> 5. 补充权限门 JSON-RPC 细节（并行请求、去重、弹窗超时默认拒绝、optionId 映射）与 `working_dir`/工作区信任处理。

## 1. 目标与验收

**目标场景**：用户在 MBot 会话里说「通过 ACP 接口操作本机上的 Antigravity 进行编程」。MBot 应当：

1. 发现本机对云 Bot 开放的 ACP 目标（内置 `maclaw` Mode B；用户在本机设置里确认启用并勾选允许云 Bot 的 Antigravity 等外部 ACP agent）；
2. 通过本地中继向本机 MaClaw GUI 申请 `acp_grant`（带 target id），本机弹窗授权；
3. 拿到 ACP 流后直接驱动目标会话（`initialize` → `session/new` → `session/prompt` → `session/update`），结果回给用户；
4. 不再退化为 `local_task create_task`，也不再用 cloud desktop `bash` 盲探。

**验收标准**：

- MBot 工具表里有 `acp_agent` 且带 `target` 参数；Hub 日志出现 `srv.tool_start tool=acp_agent ... target=antigravity`。
- 本机 GUI 按注册表启动/连接目标；打开流时本机弹窗显示目标名；外部目标会话内 agent 的权限请求（执行命令/写文件等）**由本机弹窗决定**，云端 AutoApprove 不生效（除非本机对该目标显式开启 `auto_approve` 且 files=full）。
- 全链路不经过 `local_task`。
- 本机模型不可达（如 self-ds 192.168.1.201:8888 拒绝连接）时，Mode B ACP 请求 10 秒内返回明确原因，不悬挂。
- 旧版本机 GUI 正常：默认 target=`maclaw` 走原 Mode B；非默认 target 在旧 GUI 上被明确拒绝，绝不静默落到 Mode B。
- `acp_agent` 被禁用时，原因能到达用户/模型（不要求 disabled 工具必须出现在函数调用表里，见 3.4）。

## 2. 现状与缺口（已核对）

现有链路（设计上存在）：

```
云 Bot 模型
  └─ acp_agent 工具（corelib/agentservice/acp_agent_tool.go:27,49；schema 在 corelib/agent/tool_acp_agent.go）
       └─ desktopACPBridgeDial（MaClawSrv/desktop_acp_bridge.go:24）
            └─ Hub acp_grant（hub/internal/httpapi/local_relay_handler.go:435）
                 └─ 本机 GUI localRelayACP（guiapp/bot_local_relay_acp.go:48）
                      └─ 本机 Mode B ACP Host 127.0.0.1:18789（guiapp/acp_host.go:34，agent=maclaw-gui-ai-assistant）
```

本次 run_d6d38692 实际发生的缺口：

| # | 缺口 | 证据 |
|---|------|------|
| G1 | `acp_agent` 未下发给云 Bot | `acpAgentEnabled()` 要求 `IsAcpClientEnabled() && AcpAgentConfigured()`，ACP client 默认关（`corelib/app_config_acp_test.go:5`）。云 Bot 用户配置在 `<MaClawDataRoot>/tenants/<tenant>/users/<user>/config/app_config.json`（`corelib/agentservice/service.go:785`），当前文件里没有任何 `acp_*` 键。Hub 日志 `srv.tool_start` 只有 local_computer/local_task/desktop/read_tool_result/ask_user |
| G2 | `local_computer` 无 ACP 动作，也没有目标发现入口 | `MaClawSrv/desktop_local_relay.go:156` 的 `localRelayActions` 无 ACP |
| G3 | 中继 `OpACP` 只能连本机 Mode B Host，不能指定本机其它 ACP 服务 | `corelib/localrelay/protocol.go` 的 `Request` 无 target 字段；`guiapp/bot_local_relay_acp.go:48` 只解析 `a.acpHost`/discovery 文件 |
| G4 | 本地目标健康/模型状态不可见，故障不快速失败 | 本机默认模型 self-ds `http://192.168.1.201:8888/v1` 端口拒绝连接；Mode B 后端用它，任务重试 5 次、状态条「大模型不可达」 |
| G5 | 模型不知道不该用 local_task 代替 ACP | `desktop_local_task.go` 工具描述鼓励 create_task 做编程任务；`acpAgentDisabledReason` 不会回给模型；Bot 探了 17 步 cloud-desktop bash 后自行建只读检查任务 |
| G6 | ACP 会话内权限会被云端自动批准 | `corelib/acpagent/runner.go:140-144`：`AutoApprove` 默认开（`IsAcpAgentAutoApprove()` 默认 true），`session/request_permission` 一律回 `allow_once`；接到本机外部 ACP agent 时等于绕过本机人员确认 |
| G7 | 进程清理能力不足 | `corelib/acpagent/client_kill_windows.go:8-13` 的 `terminateProcess` 只调用 `cmd.Process.Kill()`，不会杀子进程树；直接复用会在本机留下孤儿进程 |

**这轮核对确认的事实**：

- `corelib/acpagent/runner.go:84-100`：localrelay 模式下 `clientCaps` 不声明 `fs`、不发送 `Token`；`:136-144` localrelay 下 `fs=nil`。这部分**已经正确**，不需要改；缺的只是把 `AutoApprove` 在 localrelay 时强制为 false。
- `core_agent_executor.go:2536,2591-2609`：`acp_agent` 以 `coreToolSpec{Enabled: acpAgentEnabled(), DisabledReason: ...}` 进入 `toolCapabilities()`；禁用工具保留在 capability 列表里（是否渲染进模型函数调用表取决于各模型 adapter，不能只依赖它），因此禁用原因还需要系统提示/状态通道兜底。
- 本机 Antigravity ACP 入口：`%LOCALAPPDATA%\agy\bin\agy.exe acp`（stdio NDJSON，已用 `acp_new_session.py` 验证 initialize/session/new/session/set_model/prompt/update）。`~/.gemini/antigravity-cli/bin/agentapi.bat`（`agy.exe agentapi %*`）和 `~/.gemini/antigravity/bin/agentapi.bat`（`language_server.exe agentapi %*`）未验证；`~/.gemini/antigravity-cli/settings.json` 含 `trustedWorkspaces` / `allowNonWorkspaceAccess`，说明 Antigravity 自身有工作区信任门槛。

## 3. 方案设计

### 3.1 本机 ACP 目标注册表（guiapp，本机私有）

- 新本地文件 `<data>/local_acp_targets.json`（**不随 AppConfig 同步到 Hub/云实例**；参照 `bot_local_access_hostkeys.json` 的本地文件先例，原子写 + 互斥锁）。通过新增 Wails 绑定（如 `GetLocalACPTargets` / `SaveLocalACPTargets` / `ProbeLocalACPTarget`）给设置页，不走 AppConfig PatchConfigFields。结构：

```json
{
  "version": 1,
  "targets": [
    { "id": "maclaw", "name": "MaClaw AI 助手", "kind": "host", "builtin": true, "enabled": true },
    { "id": "antigravity", "name": "Antigravity", "kind": "stdio",
      "command": "C:/Users/ma139/AppData/Local/agy/bin/agy.exe", "args": ["acp"],
      "cwd": "", "env": {}, "enabled": true, "allow_cloud_bots": true,
      "auto_approve": false, "allowed_roots": [] }
  ]
}
```

- `kind`：v1 只支持 `host`（现有 Mode B，内置 `maclaw`，行为不变）与 `stdio`（本机进程 + stdin/stdout NDJSON）。`tcp` 目标列为 P2 可选，不进 v1。
- `allow_cloud_bots` 默认 **false**：未显式勾选的目标不向云 Bot 暴露、不接受中继请求（返回 `CodeDisabled`）。
- `auto_approve` 默认 **false**：外部目标会话内的权限请求必须转发本机弹窗（见 3.5）；只有本机显式开启且 files=full 时才由 GUI 本地自动批准；云端配置的 `AutoApprove` 对本机中继目标**强制置 false**。
- 设置页（设置 → 编程工具）新增「本地 ACP 目标」区块：增删改、启用、`allow_cloud_bots`、`auto_approve`、发现候选、握手测试。
- 发现器（`guiapp/acp_local_targets.go`）：
  - 扫描阶段只做文件存在性检查与 PATH 查找（候选：`%LOCALAPPDATA%\agy\bin\agy.exe`、两个 agentapi.bat、`gemini`），**不执行任何候选程序**；
  - 握手测试只在用户点「测试」时执行（spawn + `initialize`，60s 超时，结束即关闭/杀进程），结果只作建议展示，必须人工「添加并启用」才进注册表；
  - `command` 必须是绝对路径且直接 CreateProcess（不经 shell）；PATH 解析只在用户点击发现时做并落成绝对路径；.bat 候选如需支持，显式用 `cmd.exe /c` 固定参数并在审批弹窗完整展示。

### 3.2 本地中继协议扩展（corelib/localrelay）

- `Request` 增加 `ACPTarget string`（json tag `acp_target,omitempty`）。空值 = 默认 `maclaw`（旧语义）。
- `Summary` 增加 `ACPTargets []ACPTarget`（`{id,name,kind,available,detail}`）：仅 files 权限非 denied 且 FilesEnabled 时返回；只列出本机启用且 `allow_cloud_bots` 的目标；`detail` 为脱敏原因（不含命令行/env/路径）。
- `Settings` 增加 `ACPTargets []ACPTarget`，由 guiapp 注入；Agent 不读本机文件。
- `Agent.acp()`（`corelib/localrelay/agent.go:621`）：
  - 解析 target（空 → `maclaw`）；未知 → `CodeNotFound`；未启用/不允许云 Bot → `CodeDisabled`；健康检查失败 → `CodeFailed` + 文本。
  - 审批 class：默认 `maclaw` 继续用旧 class `acp`（保住已有 Approved 记忆）；外部目标用 `acp:<target>` 独立授权，不共享。
  - **权限分层**：调用方 files=denied 一律拒绝；`allow_cloud_bots=false` 的 stdio 目标即使 files=full 也拒绝（files=full 不等价于允许云 Bot 启动本机任意程序）。
- 兼容：Hub 对非默认 target 先 `OpPing` 读 Summary 校验（OpPing 不触发审批）；旧 GUI 没有 `acp_targets` 字段时返回明确错误「本机 MaClaw 需要升级以支持 ACP 目标」，避免旧 GUI 忽略未知 JSON 字段而静默连到 Mode B。

### 3.3 Hub 透传与授权（hub/internal/httpapi/local_relay_handler.go）

- `acp_grant` 读取 body 的 `target`；非空且非 `maclaw` 时按 3.2 校验 Summary；target 透传到 `OpCheckACP` 与后续 `OpACP` 流（Broker 分发时按 Grant 回填 `req.ACPTarget`）。
- `Grant` 增加 `ACPTarget`（`corelib/localrelay/broker.go`），日志/列表/撤销可审计；返回值带 `target`。
- 现有空闲/范围语义不变（Idle 30m、per-bot 授权范围、`RevokeForBot`）。

### 3.4 云 Bot 侧：配置、工具与提示

- **开启 ACP 客户端（写入点已核实）**：云 Bot 的 AppConfig 来自 `corelib/agentservice/service.go:785` 的 `<userRoot>/config/app_config.json`。通过正规配置写入路径（Hub 用户资料/管理端同步或 srv 用户配置接口，禁止手改线上文件）加入 `"acp_client_enabled": true`、`"acp_agent_transport": "localrelay"`。**P0 只做用户级开关**；Bot 级开关（MBot 设置里按 bot 控制）列为 P2 可选。
- 工具 schema/描述在 `corelib/agent/tool_acp_agent.go`（`ACPAgentToolDescription` / `ACPAgentToolProperties`）与 `corelib/agent/tool_register_core.go:723`：
  - 新增参数 `target`（string，可选；空 = 本机默认 ACP 目标）；
  - 描述补：先看 `local_computer action=status` 返回的 `acp_targets` 选择 target；用户要求操作本机 ACP 编程工具时用本工具，不要用 `local_task` 做替代探查；编码任务要工作目录（`working_dir`），不知道就先问用户，不要默认拿用户主目录开工程；
  - 错误信息列出可用 target id。
- `corelib/agentservice/acp_agent_tool.go`：
  - 读取 `target`；localrelay 模式下组合进 `DialContext` 的 BridgeRequest；非 localrelay 模式说明只有本机中继支持 target；
  - **localrelay 时强制 `runnerCfg.AutoApprove = false`**（其余 localrelay 隔离沿用 `runner.go` 现有实现：不声明 fs 能力、不传 token、fs=nil）；
  - 失败原因（disabledReason / 目标不存在 / 本机拒绝 / 升级提示）直接作为工具结果文本返回。
- `corelib/agentservice/acp_bridge.go`：`ACPBridgeRequest` 增加 `Target`；`acpBridgeRequest()` 带上工具参数。
- `MaClawSrv/desktop_acp_bridge.go`：`acp_grant` body 增加 `"target"`；错误区分「未配置 ACP 客户端 / 本机未启用 allow_cloud_bots 的目标 / 目标不存在 / 本机拒绝 / 本机 ACP 需要升级」。
- `MaClawSrv/desktop_local_relay.go` / `desktop_local_task.go`：工具描述各加边界说明；日志 `srv.tool_start/tool_done` 记录 `target` 与结果摘要。
- **禁用原因触达**：`acp_agent` 的 `DisabledReason` 已进 `toolCapabilities()`（`core_agent_executor.go:2591-2609`）；再在系统提示（或 `local_computer status` 的 `acp` 字段）带一句当前不可用原因，保证模型不盲目尝试。

### 3.5 本机 GUI：目标适配 + 权限门 + 生命周期（guiapp）

- `localRelayACP(target)` 按 target 解析：
  - `host`（maclaw）：现状不变（127.0.0.1:18789；**只有该路径**使用 `acpTokenConn` 注入 authToken）。
  - `stdio`：直接 `exec.Command` 启动绝对路径 exe，stdin/stdout 包成 `net.Conn`；`OpCheckACP` 启动后立即关闭回收；流建立后双向透传 NDJSON。**外部目标不得套 `acpTokenConn`**。
  - `working_dir`：编码任务经 bridge 传到本机作为 `session/new.cwd`；目标配置了 `allowed_roots` 时必须落在其中；会话/握手失败（如 Antigravity 工作区信任拒绝）把目标原始报错摘要回传。
- **权限门（核心安全件，外部目标强制）**：guiapp 在 agent→cloud 方向按行拦截 NDJSON（参考现有 `injectACPAuthToken` 的按行处理）：
  - 仅拦截带 id 的 JSON-RPC 请求 `session/request_permission`：解析 `toolName`、`options`（`optionId`/`kind` 如 allow_once/allow_always/reject_once/reject_always）、路径/命令摘要，弹本机审批框（显示目标名、摘要、按 options 给出允许/拒绝按钮），把人工选择以 `{outcome:{outcome:"selected", optionId:<id>}}` 写回 agent 作为该 id 的响应；不把该请求转发给云端。
  - 多请求并行按 JSON-RPC id 跟踪、同 `(sessionId, toolCallId)` 去重；不支持/未知选项拒绝；弹窗超时（默认 120s）或关闭一律按拒绝（`cancelled` / rejected option）回答。
  - 非权限消息（请求/通知/响应）**按原字节转发**，处理跨 TCP 包半行与 `MaxLine` 上限；解析失败默认拒绝该权限请求并按策略结束会话，不放行未知消息。
  - `auto_approve=true` 且 files=full 时按 agent 给出的第一个 allow option 本地代答，否则永不代答。
  - 审计记录（目标、toolName、决定、run/bot）。
- **快速失败**：`host` 目标先检查本机 LLM 健康（不发起真实会话）：当前 provider 不可达时返回 `CodeFailed` +「本机大模型不可达（<provider> <url>）」；stdio 目标由目标自身报告，不由 GUI 猜测。
- **进程生命周期**：每个 OpACP 流一个独立进程（会话隔离）；流关闭/工具超时/取消/空闲时必须**杀进程树**——Windows 新增 Job Object（或 `taskkill /T /F` 兜底；现有 acpagent `terminateProcess` 只杀根进程，不能直接用）；每目标并发上限默认 1（第二个请求返回忙）；防止孤儿进程堆积。
- 审计与脱敏：打开流事件、权限决定写入本机审计；日志不打印 env/token/完整命令行（只显示 exe 名）。

### 3.6 与 local_task 的边界与预期

- ACP 走 `acp_agent`，local_task 保持原用途；二者不互相替代。
- `acp_agent` 不可用时直接告知用户开启/配置入口，不再多步探查后建任务。
- v1 的 Antigravity 目标是 `agy.exe acp` 无头 CLI 会话（每次工具调用新进程、新会话），不操作已打开的 Antigravity IDE；如后续需要驱动 IDE 本身，单列为对 `agentapi`/`language_server agentapi` 协议的调研项。

## 4. 任务拆分

### P0 — 用现有 Mode B 链路端到端打通并止血（不改架构）

| 任务 | 内容 | 涉及文件 | 验收/测试 |
|------|------|----------|-----------|
| T1 | 经正规配置写入路径为 Hub 云 Bot 用户 AppConfig 加 `acp_client_enabled=true` / `acp_agent_transport=localrelay`（用户级开关） | `corelib/agentservice/service.go` 周边配置写入、Hub 管理/同步接口 | 单测：开启后 `acpAgentEnabled()==true`；落盘字段正确；未开启时有 disabledReason |
| T2 | 禁用原因/边界引导：`acp_agent` 描述加不要用 local_task 替代 ACP；local_task 描述加边界；capability DisabledReason + 系统提示兜底 | `corelib/agent/tool_acp_agent.go`、`corelib/agent/tool_register_core.go`、描述测试、`MaClawSrv/desktop_local_task.go` | 描述/提示词快照测试、disabled 原因测试 |
| T3 | Mode B 快速失败 + Summary 雏形（仅 maclaw，available/detail 反映本地模型健康） | `corelib/localrelay/protocol.go`/`agent.go`、`guiapp/bot_local_relay_acp.go`、`guiapp/bot_local_relay.go` | `TestSummaryAdvertisesACPTargets`、`TestLocalRelayACPFastFailsWhenLocalLLMUnreachable` |
| T3b（运维） | 恢复/切换本机 MaClaw 模型端点（self-ds 8888 或切回可用 provider），否则 Mode B 通了也没法干活 | 本机配置/模型服务 | 本机 agent loop 不再 connection refused |

### P1 — 本机多 ACP 目标 + Antigravity 打通 + 权限门

| 任务 | 内容 | 涉及文件 | 验收/测试 |
|------|------|----------|-----------|
| T4 | `local_acp_targets.json` 注册表、Wails 绑定、设置页区块、候选发现（只查存在性）、显式握手测试、`allow_cloud_bots`/`auto_approve`/`allowed_roots` | 新 `guiapp/acp_local_targets.go`、`guiapp/app_wails_bindings.go`、`ProgrammingToolsSettingsPanel.tsx` | Go 单测（解析/校验/候选发现不执行进程）、前端测试、`check-main-ui-guards` |
| T5 | localrelay 协议扩展：`Request.ACPTarget`、`Summary.ACPTargets`、`Settings.ACPTargets`、per-target 审批 class、`allow_cloud_bots` 门、files=full 不放行规则 | `corelib/localrelay/protocol.go`、`agent.go`、测试 | 未知目标、禁用/未 allow_cloud_bots、files=full 被拒、旧 class 兼容、denied 调用方看不到 targets |
| T6 | Hub `acp_grant` 透传 target、Grant 记录、旧 GUI 非默认 target 拒绝（先读 Summary）、OpACP 回填 target | `hub/internal/httpapi/local_relay_handler.go`、`corelib/localrelay/broker.go`、测试 | target 透传、旧 GUI 拒绝（不静默连 Mode B）、审计字段 |
| T7 | guiapp stdio 适配：绝对路径 spawn、net.Conn 包装、不套 acpTokenConn、cwd 校验、每目标并发 1、**新增进程树杀（Job Object 或 taskkill /T /F）** | `guiapp/bot_local_relay_acp.go`、新 `guiapp/local_relay_acp_targets.go`、进程回收工具 | 假 ACP helper 进程测试（spawn/透传/关闭回收）、**子进程树回收测试**、未知 target、cwd 越界、并发忙 |
| T7b | 本机 ACP 权限门：拦截 `session/request_permission`、本机弹窗、写回 optionId 响应、并行/去重、超时默认拒绝、非权限字节原样透传、`auto_approve` 条件 | 新 `guiapp/local_relay_acp_permission.go`、前端弹窗组件/托盘事件 | 假 ACP agent 发 permission 请求集成测试（allow/deny/timeout/并行）、字节透传测试、审计断言 |
| T8 | `acp_agent` target 参数贯穿；localrelay 强制 `AutoApprove=false`；`local_computer status` 返回 targets；错误文案区分 | `corelib/agent/tool_acp_agent.go`、`corelib/agent/tool_register_core.go`、`corelib/agentservice/acp_agent_tool.go`、`acp_bridge.go`、`MaClawSrv/desktop_acp_bridge.go`、`desktop_local_relay.go` | BridgeRequest 带 target；断言 localrelay 时 AutoApprove=false；status 带 targets；schema 测试 |

### P2 — 体验、观测、可选增强

| 任务 | 内容 | 验收/测试 |
|------|------|-----------|
| T9 | MBot 面板/日志区分 ACP 会话与 local_task；本机审批弹窗/托盘显示目标名；审计记录 bot/run/target/权限决定 | 前端测试 + srv/hub/本机审计日志断言 |
| T10 | 端到端验证：假 ACP agent 集成测试 + 真机 Antigravity 手测（含权限弹窗/工作区信任错误） | 见第 5 节 |
| T11（可选） | 同目标会话/进程复用保活（降低 `agy acp` 冷启动；空闲 TTL 回收）；或把 ACP 进度（`session/update`）转发为 Bot 进度 | 进程复用/回收或进度测试 |
| T12（可选） | `tcp` 类型目标（仅回环）、Bot 级「允许本机 ACP」开关、驱动已打开 Antigravity IDE（`agentapi` 调研） | 各自单测/调研结论 |

## 5. 测试与验证清单

- **Go 单测/集成**：
  - `corelib/localrelay`：target 默认兼容、per-target 审批 class、未知/禁用/未 allow_cloud_bots 拒绝、files=full 不放行 stdio 启动、Summary targets（含 denied 隐藏）。
  - `corelib/agentservice`：acp_agent enabled/disabled reason、target 透传、localrelay 时 AutoApprove 强制 false（且保留不声明 fs/不传 token）。
  - `hub/internal/httpapi`：acp_grant target 透传、旧 GUI 非默认 target 明确报错、Grant 审计字段。
  - `guiapp`：注册表校验、候选发现不执行进程、stdio spawn/net.Conn/**子进程树回收**、权限门 allow/deny/timeout/并行 + 字节透传、Mode B 快速失败、cwd 越界拒绝。
  - `MaClawSrv`：desktop_acp_bridge 带 target、status 输出 targets、local_task/ACP 描述断言。
- **本地开发自检**：相关包 `go vet`/`go test`；前端相关 vitest 与 `scripts/check-main-ui-guards.mjs`。
- **真机手测**（注意 Antigravity 为无头 CLI 会话，不是 IDE 窗口）：
  1. 本机模型端点恢复（或切换 provider），`local_computer status` 的 `acp_targets` 中 maclaw 为 available。
  2. 设置 → 编程工具 → 本地 ACP 目标：勾选允许云 Bot，添加 Antigravity（`%LOCALAPPDATA%\agy\bin\agy.exe`，参数 `acp`），点「测试」完成 `initialize`。
  3. MBot 4 发原话并给出一个可用项目目录：srv 日志出现 `tool=acp_agent target=antigravity`；本机弹窗显示「本地 ACP：Antigravity」；会话中 Antigravity 请求执行命令时本机出现权限弹窗并生效；最终回复正常，全程无 `local_task`。
  4. 负例：acp_client 关闭 → 直接说明未启用；target 未注册/未 allow_cloud_bots → 明确拒绝；本机拒绝权限 → agent 收到拒绝/会话停止；旧版本机 GUI → 提示升级；本机 MaClaw 离线 → 明确离线；不可信工作目录 → 回传 Antigravity 原始错误摘要。

## 6. 风险与回滚

- **权限安全（最高优先）**：外部目标会话内权限必须由本机决定；云端 `AutoApprove` 对本机目标强制关；`allow_cloud_bots` 默认关；files=full 不能替代目标授权；权限解析失败默认拒绝并关流。
- **旧 GUI 静默错连**：非默认 target 必须经 Summary 校验，旧 GUI 无 `acp_targets` 时拒绝，绝不落到 Mode B。
- **进程/路径安全**：配置 exe 必须绝对路径且不走 shell；未验证 .bat 不默认启用；流结束/超时杀**进程树**（现有 terminateProcess 只杀根）；并发上限防堆积；日志脱敏。
- **Antigravity 协议差异**：只默认 `agy.exe acp`（已实测）；`agentapi.bat` 仅候选；stderr/非 JSON 行容错并在握手失败给可读原因；工作区信任拒绝原样回传摘要。
- **预期边界**：v1 是无头 CLI 会话，不操作已打开的 Antigravity IDE；每次调用冷启动新进程，慢但隔离（复用优化在 T11）。
- **长任务与中继空闲**：`acp_agent` 默认 1800s、grant 空闲 30m；接近上限应有明确超时提示；环境允许时保持心跳或提示分段。
- **回滚开关**：`acp_client_enabled=false`（用户级）立即退回现状；target 留空退回 Mode B；新协议字段全部 omitempty，不影响旧 peer；本机注册表可整体停用/备份。
- **与 local_task 关系**：不改 local_task 行为，仅加描述引导；即使模型仍错误调用 local_task，也不影响 ACP 新路径与安全门。
