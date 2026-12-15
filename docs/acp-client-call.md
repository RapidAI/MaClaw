# MaClaw 调用外部 ACP Agent（客户端方向）

MaClaw 之前只有 ACP **服务端**角色：GUI 把自己暴露成 ACP Agent（Mode B），
让 VS Code 等客户端来调用它（见 [acp-bridge.md](acp-bridge.md)）。

这一条是反过来的：**MaClaw 当 ACP 客户端**，去调用外部的 Agent Client
Protocol agent（Gemini CLI 的 `--experimental-acp`、claude-code-acp、另一台
MaClaw 的 ACP 端点……），把编程任务真正委派出去。

> 命名消歧：本文件只讲 **工业 ACP**（[agentclientprotocol.com](https://agentclientprotocol.com/)），
> 不涉及 iFlow 私有 ACP WebSocket。

---

## 角色

```text
GUI 桌面助手 / MBot / 云端 MaClawSrv
    │  corelib/agent 工具调用 acp_agent
    ▼
corelib/acpagent.Runner
    │  ACP（JSON-RPC 2.0 / NDJSON）
    ├─ stdio：      spawn 外部 agent 进程
    ├─ tcp：        连已运行的 ACP host（可带 token）
    └─ localrelay： 云端 bot 经本地桥连用户电脑上的本地 ACP host
                    （Hub Broker 授权流 → 用户 MaClaw 出站链路 →
                     用户电脑上的 ACP Mode B；本机 token 只在用户电脑注入）
    ▼
外部 ACP agent（它自己改文件、跑命令）
```

### 本地桥 transport（云端 bot 操作本地 ACP）

云端 bot（MaClawSrv 的 `CoreAgentExecutor`）本身不装 agy，也不直连用户电脑。
把 `acp_agent_transport` 设为 `localrelay` 后：

1. 云端 `acp_agent` 工具向托管它的 MaClawSrv 的 `ACPBridge` 要一条到本地 ACP
   host 的连接；
2. MaClawSrv 以桌面凭据向 Hub 发 `acp_grant`（带 `tenant_id/user_id/instance_id/
   run_id` 和本轮来源电脑 `bot_sender_machine`）；
3. Hub 先在用户电脑上做一次 `check_acp`（需要时在 GUI 弹一次「使用本地 ACP」
   审批，按调用方 files 三态与 `<bot>|acp` 记住），成功后铸造 `KindACP` 授权；
4. MaClawSrv 用授权 token 连 Hub 的 `/connect` 升级出原始流，作为
   `RunnerConfig.DialContext` 交给 `acpagent.RunTask`；
5. 用户 GUI 的本地桥收到 `OpACP`，连接本机 ACP host（Mode B），并在转发第一条
   `initialize` 请求时把本机 ACP token 注入 `params.authToken`；
6. 之后 initialize / session/new / session/prompt 与流式更新都在这一条流上往返。

本地 ACP token 只存在于用户电脑，从不下发云端；`working_dir` 对 localrelay 是
用户电脑上的路径（空则由本地 ACP host 用默认目录），不受云端工作区边界限制。

外部 agent 在**调用方自己的工作目录**里干活，它写的文件直接落在磁盘上，
MaClaw 不转发文件内容。

---

## 落地位置

| 层 | 文件 | 职责 |
|----|------|------|
| 协议 | `corelib/acpagent/client.go` | 传输无关的 ACP 客户端：initialize / session/new / session/prompt / session/cancel / session/steer，通知分发与反向请求转发 |
| 协议 | `corelib/acpagent/client_side.go` | 客户端侧反向请求：`session/request_permission`、`fs/read_text_file`、`fs/write_text_file`（工作区边界内） |
| 协议 | `corelib/acpagent/client_spawn.go` | 外部 agent 子进程启动（stdio NDJSON，Windows 隐藏窗口 + stderr 捕获） |
| 协议 | `corelib/acpagent/runner.go` | 一次委派任务的执行器：连接 → 握手 → 建会话 → 发任务 → 收集答复与工具调用 |
| 协议 | `corelib/acpagent/modeb_client.go` | Mode B 客户端改为复用同一套 Client（不再有第二份协议实现） |
| 工具 | `corelib/agent/tool_acp_agent.go` + `tool_register_core.go` | 共享工具 `acp_agent` 的 schema（GUI / MBot / 云端同一份） |
| 桌面 | `guiapp/acp_agent_tool.go` | 桌面 handler：读桌面配置 → 跑任务 → 回给助手 |
| 桌面 | `guiapp/tool_registry_builtin.go` | 把 `acp_agent` 注册进内置工具目录 |
| 桌面 | `guiapp/desktop_bot_understand.go` | MBot 前台理解提示：配置了外部 agent 时才允许它点名委派 |
| 云端 | `corelib/agentservice/acp_agent_tool.go` | 云端 handler + 目录项（按实例配置启用） |
| 云端 | `corelib/agentservice/acp_bridge.go` | 云端本地桥拨号接口（`ACPBridgeRequest` / `ACPBridge`），由 MaClawSrv 注入 |
| 云端 | `MaClawSrv/desktop_acp_bridge.go` | MaClawSrv 侧实现：`acp_grant` 铸造授权 + `ConnDialer` 打开流 |
| 本地桥 | `corelib/localrelay/{protocol,agent,broker}.go` | `OpCheckACP`/`OpACP` 协议、GUI 审批与透传、`KindACP` 授权流 |
| 本地桥 | `hub/internal/httpapi/local_relay_handler.go` | Hub `acp_grant`：先 `check_acp` 审批再铸造授权 |
| 桌面 | `guiapp/bot_local_relay_acp.go` | GUI 本地桥 `ACP` 回调：连本机 ACP host 并注入 `authToken` |

### 为什么是「工具」而不是「编程工具项」

工作区当前版本把**外部 coding CLI 子系统整体移除**了（Claude / Codex /
OpenCode / CodeBuddy / iFlow / Kilo 的 ProviderAdapter、SDK/PTY 执行策略都已
下线，`guiapp/external_tool_disabled.go` 明确写着「Coding runs in the built-in
assistant instead」）。所以 ACP 没有做成又一个外部 CLI 工具项，而是做成
**内置助手可以调用的工具**：

- 助手（GUI 桌面助手 / MBot / 云端实例）自己决定什么时候把活交给外部 agent；
- 配置、权限、工作目录都走助手现有的那套，不用再造一套会话生命周期；
- GUI 与云端的工具目录对等测试（`SharedCoreCapabilityNames`）要求共享工具
  两端一致，`acp_agent` 落在 core 注册表里，两端同一份 schema。

---

## 配置

设置 → 编程工具 → **外部 ACP Agent**（键在 `AppConfig`）：

| 字段 | 默认 | 含义 |
|------|------|------|
| `acp_client_enabled` | false | 是否允许调用外部 ACP agent（默认关，是一次显式的操作者选择） |
| `acp_agent_transport` | stdio | `stdio`（拉起外部进程）、`tcp`（连已运行的 ACP host）或 `localrelay`（经本地桥连用户电脑上的本地 ACP host；别名 `local-relay`/`relay`/`bridge`） |
| `acp_agent_command` | 空 | stdio：外部 agent 可执行文件，例如 `gemini --experimental-acp` |
| `acp_agent_args` | 空 | stdio：附加参数 |
| `acp_agent_host` | 127.0.0.1 | tcp：ACP host 地址 |
| `acp_agent_port` | 0 | tcp：ACP host 端口 |
| `acp_agent_token` | 空 | tcp：认证 token（MaClaw Mode B 用这个） |
| `acp_agent_env` | 空 | stdio：外部 agent 进程的额外环境变量，每行一个 `KEY=VALUE`，也接受 JSON 对象（例如 `GEMINI_API_KEY=...`） |
| `acp_agent_auth_method` | 空 | ACP `authenticate` 方法 id（例如 `gemini-api-key`）；留空表示不主动认证 |
| `acp_agent_auth_token` | 空 | 认证凭据，未在 `acp_agent_auth_params` 里指定 `apiKey` 时作为该键发送 |
| `acp_agent_auth_params` | 空 | JSON 对象，覆盖 `authenticate` 请求参数；缺 `methodId`/`apiKey` 时自动补齐 |
| `acp_agent_auto_approve` | true | 是否自动通过 agent 的权限请求 |

写入路径：`guiapp/app.go` 的 `PatchConfigFields` 有对应 case，
`guiapp/config_settings_tab.go` 的 `programmingTools` 白名单已放行，
设置面板在 `ProgrammingToolsSettingsPanel.tsx`（Wails 生成模型
`guiapp/frontend/wailsjs/go/models.ts` 的 `AppConfig` 也包含这些字段，
否则保存重建配置时会丢值）。

---

## 权限与边界

- **工作区边界**：agent 的 `fs/*` 请求由 `acpagent.LocalFileSystem` 提供，
  只在调用方的工作目录内生效，路径逃逸一律拒绝。`fs/read_text_file` 的
  `line`（1 基）与 `limit`（最大行数）按 ACP 规范生效。
- **权限请求**：`session/request_permission` 由宿主决定。默认放行
  （委派本身就是一次显式授权），宿主可以换成自己的策略：
  `ACPExecutionHandle.SetPermissionDecider` / 云端的 `acpAgentEnabled`。
- **超时**：一次委派默认 1800 秒，下限 60 秒，上限 3600 秒；桌面与云端
  handler 使用同一套 `timeout` 参数解析与边界。
- **本地桥审批**：`localrelay` 调用复用调用方的 files 权限（denied 直接拒、ask 在
  用户电脑弹窗、full 免问），审批类别固定为 `acp`（一次「始终允许」记住
  `<bot>|acp`）；本机 ACP host 未运行时返回明确的 disabled 原因。
- **凭据**：`acp_agent_token`、`acp_agent_auth_token`、`acp_agent_auth_params`
  与 `acp_agent_env` 的值在错误信息里会被替换成 `[redacted]`，即使外部 agent
  在报错里回显了凭据；`errors.As` 仍可拿到 `*acpagent.RPCError`。

---

## 用法

1. 设置 → 编程工具 → 外部 ACP Agent：打开开关，填 agent 命令
   （或切到 TCP 填端点）。
2. 对助手说「用外部 ACP agent 把 X 改好」——助手会调用 `acp_agent`，
   外部 agent 在当前项目目录里动手，改完的文件就是磁盘上的文件。
3. MBot 同理：MBot 与桌面助手共用同一份工具目录，`acp_agent` 对它同样可用。
   MBot 的前台理解提示只在**本机确实配置了外部 agent** 时才追加一段委派说明
   （`desktopBotACPAgentHint`），没配置时提示里不会出现这个能力，避免让
   机器人去要求一个这台机器没有的能力。

---

## 测试

- `corelib/acpagent/client_test.go`：握手、会话、通知流、权限反向请求、
  fs 反向请求、越界拒绝、协议版本不匹配。
- `corelib/acpagent/auth_test.go`：认证握手、认证重试次数上限、凭据从
  错误信息脱敏、advertised 方法提示、caller params 不被修改。
- `corelib/acpagent/runner_test.go`：**真实子进程**端到端（测试二进制自身
  充当假 agent，走 spawn → initialize → session/new → session/prompt）。
- `corelib/agentservice/acp_agent_tool_test.go`：云端 `timeout` 参数边界与
  超时上下文；`acp_agent_tool_localrelay_test.go`：localrelay 经 `ACPBridge`
  拨号、working_dir 透传与缺少本地桥的拒绝。
- `corelib/acpagent/runner_localrelay_test.go`：localrelay transport 走
  `DialContext`，且本地 token 不会随 `initialize` 发往云端客户端。
- `corelib/localrelay/acp_test.go`：`OpACP`/`OpCheckACP` 审批与流式透传、
  denied/拒绝不打开本地 host、`KindACP` 授权可复用。
- `hub/internal/httpapi/local_relay_acp_test.go`：Hub `acp_grant` → 授权流
  端到端透传。
- `guiapp/bot_local_relay_acp_test.go`：`initialize` token 注入、拆包写入与
  进程内 ACP host 令牌注入（不下发云端）。
- `corelib/app_config_acp_test.go` / `guiapp/acp_agent_config_test.go`：
  ACP 配置字段解析与写入白名单。
- `guiapp/frontend/src/components/settings/__tests__/ProgrammingToolsSettingsPanel.test.tsx`：
  外部 ACP agent 设置项与配置回显。
- `corelib/agentservice/gui_srv_catalog_parity_test.go`：云端目录与 GUI
  目录对等（共享工具两端一致）。
- `guiapp/srv_catalog_parity_test.go`：GUI 目录含全部共享核心能力。
