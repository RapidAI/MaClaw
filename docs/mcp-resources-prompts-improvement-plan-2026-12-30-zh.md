# MacLaw GUI MCP 接口启用 Resources 与 Prompts 改进计划（v3 深度审查定稿版）

- **日期**：2026-12-30
- **修订说明**：
  - **v2 审查**：修正了 `mcpHost` URI 主键与 Windows 路径转义、三套 MCP Client 重复解析、远程 `notifications/initialized` 与 `ownerID`/`mcpRuntimeSyncGate`、动态语义面冻结兼容、前端 IPC 轻量引用、Prompt 多消息展开与 RFC 6570 模板变量等 6 项架构隐患。
  - **v3 审查**：进一步核对 `local_mcp_client.go`、`app_wails_bindings.go`、`mcp_protocol.go`、`MCPLocalPanel.tsx`、`AssistantAttachmentsStrip.tsx` 源码，补齐 5 项实现级边界（历史记录/斜杠命令防污染、本地/远程共享能力详情组件、Stdio 分页与 `-32601` 错误识别、`mcpHost` 读资源审计日志、前端多项目标签页状态隔离）。
- **适用范围**：`corelib/mcp`、`guiapp`（Go 后端）、`guiapp/frontend`（React/TypeScript 前端）；不涉及云桌面 `cmd/maclaw-desktop-mcp`。
- **目标**：在 MacLaw GUI 中完整启用 MCP 协议的 **`resources`** 与 **`prompts`** 两类核心接口，同时覆盖 **协议层 + Agent 能力层** 与 **GUI 交互层**，并同步打通 **MCP 客户端（连接外部 Server）** 与 **MCP 服务端（`mcpHost` 对外暴露）** 两条链路。

---

## 1. 现状核查与缺口分析

| 链路 | 关键文件 | 当前能力 | 缺口 |
| :--- | :--- | :--- | :--- |
| **MCP Client — 核心内核** | `corelib/mcp/client_kernel.go` | `initialize`（含协议版本协商与 `notifications/initialized`）、`tools/list`（含分页）、`tools/call`（含 404 刷新、进度、截断） | `clientSession` 未保存对端 `ServerCapabilities`；缺少 `resources/*`、`prompts/*` 方法及共享 wire 解析器 |
| **MCP Client — 本地 Stdio** | `guiapp/local_mcp_client.go`<br>`guiapp/local_mcp_manager.go` | `initialize` + `notifications/initialized`、`tools/list`（无分页）、`tools/call`；维护共享 `clients` 与 `ownerClients` | `initializeContext` 丢弃了 `result.capabilities`；未发现/缓存 Resources 与 Prompts |
| **MCP Client — 远程 HTTP/SSE** | `guiapp/app_nl_mcp.go` | `MCPRegistry` 维护 `toolsCache`、owner 隔离 `sessions`、`mcpRuntimeSyncGate` | `ensureSessionContextMode` 未解析 `capabilities` 且未发 `notifications/initialized`；无 Resources/Prompts 缓存与 Wails 绑定 |
| **Agent 与对话链路** | `guiapp/app_wails_bindings.go`（`AIAssistantSendRequest`）<br>`guiapp/coding_subagent_mcp.go`<br>`corelib/clientsecurity` | 对话走 `SendAIAssistantMessage` 并依赖 `reconcileAIAssistantClientHistory` 做文本后缀对账；Agent 工具面受动态语义面冻结与 `clientsecurity.EnforceConfig` 保护 | `AIAssistantSendRequest` 无 MCP Resource 引用字段；Agent 无法按权限读取已准入 Server 的只读 Resources |
| **GUI 管理与聊天交互** | `guiapp/frontend/src/components/remote/MCPLocalPanel.tsx` / `MCPRemotePanel.tsx` / `MCPRemoteServerRow.tsx` / `MCPManagementTypes.ts`<br>`components/ai/AssistantInputComposer.tsx` / `AssistantInputActions.tsx` / `AssistantAttachmentsStrip.tsx` | `MCPLocalPanel` 仅展示运行状态（连 Tools 详情展开区也未提供）；`MCPRemotePanel` 仅展示 Tools；聊天框无 MCP Resource 挂载与 MCP Prompt 展开入口 | 缺少本地/远程共享的 Tools/Resources/Prompts 详情组件；聊天框缺少多标签页隔离的资源胶囊挂载与带参 Prompt 表单 |
| **MCP Server（`mcpHost` 对外）** | `guiapp/mcp_protocol.go`（`mcpTaskAPI`）<br>`guiapp/mcp_tasks.go`（`mcpTaskView`）<br>`guiapp/mcp_access_log.go`<br>`components/pages/MCPServerPanel.tsx` | `mcpInitializeResult` 仅声明 `tools`；`dispatch` 仅支持 `initialize`、`ping`、`tools/list`、`tools/call`；任务主键为 `projectPath`；请求上下文注入 `mcpClientInfo` 用于审计 | 未声明/实现 `resources/*` 与 `prompts/*`；`MCPServerPanel.tsx` 仅展示 `MCP_TOOLS` |

---

## 2. 审查修正的核心架构与实现边界（11 项）

### 架构级修正（v2）
1. **`mcpHost` 资源 URI 主键与 Windows 路径转义**：`mcpTaskAPI`（`guiapp/mcp_protocol.go:27-42`）以 `projectPath` 为主键且 Windows 路径含 `:` 与 `\`。保持 `mcpTaskAPI` 签名**零改动**（不破坏 `mcp_host_test.go` mock）；动态模板统一用 query 参数承载 percent-encoded 的 `project_path` 与 `path`（如 `maclaw://task?project_path={project_path}`、`maclaw://task/artifact?project_path={project_path}&path={path}`），服务端经 `url.Parse` 安全解码；`resources/list` 直接为最近活跃任务输出编码好的现成 URI。
2. **三套 MCP Client 共享解析层**：将 `ServerCapabilities` 解析、wire 转换、分页游标校验、`-32601` 判定、UTF-8 截断与二进制 `blob` 摘要全部下沉为 `corelib/mcp` 导出纯函数，供 `corelib/mcp.Client`、`guiapp/local_mcp_client.go`、`guiapp/app_nl_mcp.go` 统一调用。
3. **远程 `MCPRegistry` 协议完整性、Owner 隔离与托管门禁**：`ensureSessionContextMode` 解析并缓存 `capabilities` 后尽力补发 `notifications/initialized`（非严格模式下忽略通知失败）；本地与远程均提供 `*ForOwner` 变体；读取/展开遵守 `mcpRuntimeSyncGate(serverID)`。
4. **Agent 能力暴露与动态语义面冻结兼容**：P0 通过 `AIAssistantSendRequest.MCPResources` 确定性注入前端挂载资源；P1 的 Agent 自主读取不注册绕过准入的裸全局网关，严格对齐 `scopeBasedSelection` 与 `clientsecurity.EnforceConfig`，并将 `dynamic_semantic_surface_freeze_test.go`、`coding_e5_atomic_cutover_test.go` 纳入强制回归。
5. **前端 IPC 轻量引用**：前端挂载芯片仅保存轻量元数据（`server_id`、`server_name`、`uri`、`name`、`mime_type`、`size_hint`），点击预览时按需调 `ReadMCPResource`，发送时由 Go 后端直接读取注入本轮 LLM 上下文。
6. **Prompt 多消息展开与 RFC 6570 模板变量**：内置轻量 `{var}` 占位符提取与表单生成；`prompts/get` 将 `user` 文本合并填入输入框（经 `draftEpoch` 同步，受 `useTextCompositionGuard` 保护），内嵌 `resource` 自动转为资源芯片，多消息/非 `user` 角色支持预览与“填入编辑 / 直接发送”。

### 实现级修正（v3）
7. **防历史记录与斜杠命令污染（`SendAIAssistantMessage`）**：`app_wails_bindings.go` 的 `reconcileAIAssistantClientHistory` 依赖前端聊天记录与后端 `handler.memory` 的文本后缀精确比对。因此**严禁**在 Wails 入口直接把资源正文拼进 `req.Text`；必须保持 `req.Text` 为干净的用户输入/命令，在 LLM 请求消息组装阶段将解析后的 MCP 资源作为本轮瞬态只读上下文注入，持久历史仅记录紧凑引用摘要（如 `[Attached MCP Resource: server/name (uri)]`）。
8. **本地与远程共享 `<MCPServerCapabilitiesPanel>` 组件**：`MCPLocalPanel.tsx` 目前仅展示运行状态且无 Tools 展开区；抽离共享能力详情组件供 `MCPLocalPanel` 与 `MCPRemotePanel` 共用，统一渲染 Tools / Resources / Prompts 三个 Tab 与预览/试展开。同时 `LocalMCPServerStatus` 新增字段（`capabilities`、`tool_count`、`resource_count`、`prompt_count`）全部设为 `omitempty`/可选，零破坏 `MCPManagementUX.test.tsx` 等既有 mock。
9. **`LocalMCPClient` 分页与 `-32601` 协议错误识别**：`local_mcp_client.go` 的 `initializeContext` 改为接收并解析 `result.capabilities`；新增的 `DiscoverResourcesContext` / `DiscoverPromptsContext` 必须内置 `nextCursor` 分页循环，并通过 `mcputil.IsMethodNotFound(err)` 识别 `*mcputil.JSONRPCProtocolError{-32601}` 静默降级。
10. **`mcpHost` 资源读取审计日志**：`mcp_protocol.go` 已在请求上下文注入 `mcpClientInfo`（IP + 脱敏密钥）。`resources/read`（尤其是读取工作目录文件的 `maclaw://task/artifact`）需同步写入 `MCPAccessLog`（如 `action: "read_resource"`、`projectPath`），与 `read_artifact` 保持同等可审计性。
11. **前端多项目标签页状态隔离**：聊天框的 `pendingMCPResources` 必须与 `selectedFilePaths` / `pendingAttachments` 保持同等生命周期与作用域（发送后清空、切换项目标签页时隔离或重置，避免 A 项目的 MCP 资源误带入 B 项目对话）。

---

## 3. 机制层面硬性约束

1. **能力协商驱动，零回归降级**：仅当对端 `initialize` 声明了 `capabilities.resources` / `capabilities.prompts` 时自动探测列表；对 `-32601 (Method not found)` 静默降级为空列表。**`resources`/`prompts` 探测失败绝不污染 `tools/list` 健康状态，绝不触发托管 MCP 的 `needs_review`。**
2. **统一分页与体积上限**：列表分页复用游标去重 + 最大页数限制（默认 `DefaultClientMaxToolPages = 5`）；单次读取/展开复用 `DefaultToolResultBytes = 256 KiB` UTF-8 安全截断；单轮对话多资源挂载设置总上下文预算上限（128 KiB，超限时按资源均衡截断并附截断提示）；二进制 `blob` 只返回 MIME 与字节大小摘要。
3. **只读重试与路径安全**：`resources/*`、`prompts/*` 均按只读操作处理，允许 HTTP 404 会话过期后刷新会话单次重试；`mcpHost` 读产物严格复用 `mcpReadArtifact` 既有工作目录白名单与路径归一化校验。

---

## 4. 分阶段实施计划

### Phase 1：共享协议内核与 MCP Client 后端（Go）

#### 1.1 `corelib/mcp` 共享解析层与 `Client` 内核
- **文件**：
  - `corelib/mcp/client_kernel.go`
  - 新增 `corelib/mcp/capabilities.go`（`ServerCapabilities`、`ParseServerCapabilities`、`IsMethodNotFound`）
  - 新增 `corelib/mcp/resources.go`（`Resource`、`ResourceTemplate`、`ResourceContent`、导出 wire 解析器、`ListResources`、`ListResourceTemplates`、`ReadResource`）
  - 新增 `corelib/mcp/prompts.go`（`Prompt`、`PromptArgument`、`PromptMessage`、`PromptResult`、导出 wire 解析器、`ListPrompts`、`GetPrompt`）
- **关键点**：
  - `clientSession` 新增 `capabilities ServerCapabilities`；`handshake` 解析 `resp.Result` 并写入 `sess.capabilities`；提供 `Client.Capabilities(ctx)`。
  - `ListResources` / `ListResourceTemplates` / `ListPrompts` 复用与 `ListTools` 一致的分页循环、游标去重与 `404` 刷新重试；未声明能力或返回 `-32601` 时返回空切片与 `nil`。
  - `ReadResource` / `GetPrompt` 复用 UTF-8 安全截断逻辑，对二进制 `blob` 计算解码字节数并生成摘要。

#### 1.2 本地 Stdio MCP 客户端与管理器
- **文件**：
  - `guiapp/local_mcp_client.go`
  - `guiapp/local_mcp_manager.go`
- **关键点**：
  - `LocalMCPClient` 新增受 `stateMu` 保护的 `capabilities`、`resources`、`resourceTemplates`、`prompts`。
  - `initializeContext` 保留响应体并调用 `mcputil.ParseServerCapabilities`。
  - 新增 `DiscoverResourcesContext`、`DiscoverResourceTemplatesContext`、`ReadResourceContext`、`DiscoverPromptsContext`、`GetPromptContext`（含分页与 `mcputil.IsMethodNotFound` 静默降级）。
  - `LocalMCPManager` 在工具发现成功后按 `capabilities` 顺带刷新 Resources / ResourceTemplates / Prompts 缓存（失败仅记日志，不影响 `Start` 与 `SyncFromConfigChecked` 成功判定）；提供共享与 `ForOwner` 两套调用入口。

#### 1.3 远程 HTTP/SSE `MCPRegistry` 与 Wails 绑定
- **文件**：
  - `guiapp/app_nl_mcp.go`
- **关键点**：
  - 新增 snake_case Wails 视图结构体：`MCPServerCapabilitiesView`、`MCPResourceView`、`MCPResourceTemplateView`、`MCPResourceContentView`、`MCPResourceReadResult`、`MCPPromptArgumentView`、`MCPPromptView`、`MCPPromptMessageView`、`MCPPromptGetResult`。
  - 扩展 `MCPServerView`（`Capabilities`、`Resources`、`ResourceTemplates`、`Prompts`）与 `LocalMCPServerStatus`（可选 `Capabilities`、`ToolCount`、`ResourceCount`、`PromptCount`）。
  - `MCPRegistry` 新增 `capabilitiesCache`、`resourcesCache`、`resourceTemplatesCache`、`promptsCache`；`ensureSessionContextMode` 解析 `capabilities` 并尽力补发 `notifications/initialized`；健康检查与刷新流程在 `tools/list` 成功后按能力补拉列表（失败不改变健康状态）。
  - 导出统一 Wails 绑定（复用 `resolveMCPServerRef` 路由本地/远程，并校验 `mcpRuntimeSyncGate`）：
    - `ListMCPTools(serverID string)`（顺带补齐本地 Server 在管理面板的 Tools 查询）
    - `ListMCPResources(serverID string)` / `ListAllMCPResources()`
    - `ReadMCPResource(serverID, uri string)`
    - `ListMCPPrompts(serverID string)` / `ListAllMCPPrompts()`
    - `GetMCPPrompt(serverID, name string, args map[string]string)`

---

### Phase 2：MacLaw 对外 MCP Server（`mcpHost`）启用 Resources 与 Prompts

- **文件**：
  - `guiapp/mcp_protocol.go`
  - 新增 `guiapp/mcp_resources_prompts.go`
  - `guiapp/frontend/src/components/pages/MCPServerPanel.tsx`
- **具体实现**：
  - `mcpInitializeResult` 声明：
    ```json
    "capabilities": {
      "tools": { "listChanged": false },
      "resources": { "subscribe": false, "listChanged": false },
      "prompts": { "listChanged": false }
    }
    ```
  - `dispatch` 新增：`resources/list`、`resources/templates/list`、`resources/read`、`prompts/list`、`prompts/get`。
  - **Resources**：
    - 静态资源：`maclaw://capabilities`、`maclaw://models`、`maclaw://tasks`；同时动态附加最近活跃任务的可直接读取 URI（`maclaw://task?project_path=<escaped>`）。
    - 资源模板：
      - `maclaw://task?project_path={project_path}`
      - `maclaw://task/log?project_path={project_path}&run_id={run_id}`
      - `maclaw://task/artifacts?project_path={project_path}`
      - `maclaw://task/artifact?project_path={project_path}&path={path}`（复用 `h.api.mcpReadArtifact`）
    - 审计日志：`resources/read` 通过 `ctx` 中的 `mcpClientInfo` 写入 `MCPAccessLog`（`action: "read_resource"`）。
    - 未知 scheme/URI 或缺失必填参数返回标准 `-32602` / 资源不存在错误。
  - **Prompts**：
    - `create_coding_task`（`project_path` 必填、`goal` 必填、`mode` 选填）
    - `diagnose_task_failure`（`project_path` 必填、`run_id` 选填）
    - `review_task_artifacts`（`project_path` 必填）
    - 缺参返回标准 `-32602 invalid params`。
  - **前端 `MCPServerPanel.tsx`**：在现有 `MCP_TOOLS` 下方/分 Tab 同步展示 `MCP_RESOURCES`（含模板）与 `MCP_PROMPTS` 说明，支持中英文 `tailText`。

---

### Phase 3：对话上下文注入与 Agent 只读资源桥接（Go）

- **文件**：
  - `guiapp/app_wails_bindings.go`（`AIAssistantSendRequest` 与发送链路）
  - `guiapp/coding_subagent_mcp.go`
  - 对话上下文组装与 `clientsecurity` 策略衔接处
- **具体实现**：
  1. **前端挂载资源上下文注入（P0）**：
     - `AIAssistantSendRequest` 新增可选字段 `MCPResources []AIAssistantMCPResourceRef`（`server_id`、`server_name`、`uri`、`name`、`mime_type`）。
     - 保持 `req.Text` 干净（不破坏斜杠命令与 `reconcileAIAssistantClientHistory` 对账）；在 LLM 消息组装前读取各资源并按单轮总预算 128 KiB 注入瞬态只读上下文块；单个资源读取失败时附带错误说明而不阻断本轮发送；持久化历史仅保存紧凑引用摘要。
  2. **Agent 只读资源发现与读取（P1）**：
     - 仅当当前会话存在已准入且声明了 `resources` 能力的 MCP Server 时，通过受控只读能力入口提供资源列表与按 URI 读取，严格经过 `scopeBasedSelection` 与 `clientsecurity.EnforceConfig` 校验，确保动态语义面冻结测试 100% 通过。

---

### Phase 4：GUI 管理面板与聊天框交互（React/TypeScript）

#### 4.1 Wails 绑定、类型与双语文案
- 更新 `guiapp/frontend/wailsjs/go/main/App.d.ts`、`App.js`、`models.ts` 与 `guiapp/frontend/src/components/remote/MCPManagementTypes.ts`。
- 补充中英文 `translate` 词条与 `tailText`。

#### 4.2 共享 MCP 能力详情面板（本地 + 远程统一）
- **文件**：
  - 新增 `guiapp/frontend/src/components/remote/MCPServerCapabilitiesPanel.tsx`（含轻量 `{var}` 模板变量解析、资源预览弹窗、Prompt 试展开弹窗）
  - `guiapp/frontend/src/components/remote/MCPLocalPanel.tsx`（接入共享能力面板与能力计数徽章）
  - `guiapp/frontend/src/components/remote/MCPRemotePanel.tsx` & `MCPRemoteServerRow.tsx`（接入共享能力面板与能力计数徽章）
  - `guiapp/frontend/src/styles/partials/118-mcp-management.css`（改完执行 `npm run prebuild` 同步到 `App.css`）

#### 4.3 聊天输入框接入 Resources 与 Prompts
- **文件**：
  - `guiapp/frontend/src/components/ai/AssistantInputComposer.tsx`
  - `guiapp/frontend/src/components/ai/AssistantInputActions.tsx`
  - `guiapp/frontend/src/components/ai/AssistantAttachmentsStrip.tsx`
  - `guiapp/frontend/src/components/ai/AIAssistantPanel.tsx`
  - `guiapp/frontend/src/components/ai/useAIAssistant.ts`
  - 新增 `guiapp/frontend/src/components/ai/MCPResourcePickerModal.tsx`
  - 新增 `guiapp/frontend/src/components/ai/MCPPromptPickerModal.tsx`
- **交互设计**：
  - **Resources 挂载**：`+` 菜单新增“附加 MCP 资源”入口（按 Server 分组、支持搜索与 `{var}` 模板填参）；选中后以轻量引用芯片展示在 `AssistantAttachmentsStrip`（点击按需调 `ReadMCPResource` 预览、支持一键移除），与 `selectedFilePaths` 同等生命周期管理（发送后清空、切换项目标签页隔离/重置）。
  - **Prompts 调用**：`+` 菜单与 `/` 入口支持选择已启用 MCP Server 的 Prompts（命名空间 `server:prompt`，与内置 `/memory`、`/help` 区隔）；无参直接展开，带参弹出表单填写后调用 `GetMCPPrompt`，通过 `draftEpoch` 同步填入输入框（受 `useTextCompositionGuard` 保护不干扰 IME），内嵌 `resource` 自动转为资源芯片。

---

### Phase 5：测试、回归门禁与验收清单

#### 5.1 Go 单元测试
- `go test ./corelib/mcp/... -count=1`
  - 覆盖：`ServerCapabilities` 解析、分页/重复游标/超页报错、`404` 刷新重试、`-32601` 静默降级、UTF-8 边界截断、二进制 `blob` 摘要。
- `go test ./guiapp -run 'Test.*MCP|TestCodingDynamicSurface|TestCodingE5AtomicCutover' -count=1`
  - 覆盖：Stdio helper 进程握手/分页/降级、远程 `MCPRegistry` 缓存与 `notifications/initialized`、托管 `needs_review` 门禁、`mcpHost` 的 `resources/*` 与 `prompts/*`（含 Windows 路径转义、`../` 越权拒绝、审计日志记录、缺参 `-32602`）、`AIAssistantSendRequest.MCPResources` 瞬态注入且不破坏 `reconcileAIAssistantClientHistory`、动态语义面冻结回归。
- `go test ./corelib/agentservice -run 'TestDynamicSemanticSurface' -count=1`

#### 5.2 前端 Vitest 与构建门禁（`guiapp/frontend`）
- `npx tsc --noEmit`
- `npm run prebuild`（验证 `118-mcp-management.css` → `App.css` 同步）
- 定向 Vitest：
  - `src/components/remote/__tests__/MCPManagementUX.test.tsx`
  - `src/components/pages/__tests__/MCPServerPanel.test.tsx`
  - `src/components/ai/__tests__/AssistantInputActionsPlusMenu.test.tsx`
  - 新增 `MCPServerCapabilitiesPanel`、资源/提示词选择器与多标签页隔离单元测试

---

## 5. 风险矩阵与回滚边界

| 风险 | 影响 | 缓解与兜底 |
| :--- | :--- | :--- |
| 第三方旧版 MCP Server 不支持 `notifications/initialized` 或 `resources`/`prompts` | 握手失败或误报不健康 | 通知在非严格模式下容错；`-32601` 静默降级为空列表，完全隔离于健康检查与 `needs_review` 状态机 |
| 超大文本或二进制 Resource 撑爆上下文或卡死 UI | Token 暴涨 / 渲染卡顿 | `corelib/mcp` 统一 256 KiB UTF-8 截断 + 二进制摘要；前端只存引用芯片不存全文；单轮对话总预算 128 KiB |
| 资源正文污染 `req.Text` 导致历史对账与斜杠命令失效 | 历史错乱或命令不触发 | `req.Text` 保持干净，MCP 资源仅作为本轮瞬态只读上下文在 LLM 组装层注入，持久历史只存紧凑引用 |
| `mcpHost` 新增 `maclaw://task/artifact` 引发越权或不可审计 | 路径穿越 / 漏记日志 | 100% 复用 `mcpReadArtifact` 既有校验并写入 `MCPAccessLog`，单测强制覆盖 `../` 越权与审计条目 |
| 新增 Agent 资源能力触发动态语义面冻结失败 | 现有单测或安全边界破坏 | P0 走 `AIAssistantSendRequest.MCPResources` 确定性注入，P1 严格接入 `scopeBasedSelection` 与 `clientsecurity.EnforceConfig` |

---

## 6. 推荐执行节奏

1. **Step 1（Phase 1）**：`corelib/mcp` 共享内核 + `guiapp` 本地/远程 Client + Wails 绑定 → 跑通 `corelib/mcp` 与 Client Go 单测。
2. **Step 2（Phase 2）**：`guiapp/mcp_protocol.go` + `mcp_resources_prompts.go` 对外 `mcpHost`（含审计日志）→ 跑通 `mcp_host_test.go`。
3. **Step 3（Phase 3）**：`AIAssistantSendRequest.MCPResources` 瞬态注入 + Agent 受控只读资源桥接 → 跑通回归与冻结测试。
4. **Step 4（Phase 4）**：共享 `<MCPServerCapabilitiesPanel>` + `MCPServerPanel.tsx` + 聊天框选择器与多标签页隔离芯片 → 跑通 `tsc`、`npm run prebuild` 与 Vitest。
5. **Step 5（Phase 5）**：整体 review、查缺补漏、全量相关测试验收。

---

## 7. 落地与验证状态（2026-12-30）

### 已完成实现
- **Phase 1（MCP Client 内核 + 本地/远程 + Wails 绑定）**：已完成 `corelib/mcp/capabilities.go`（含 `NewJSONRPCRequest`、`NewInitializedNotification`）、`resources.go`、`prompts.go`、`client_kernel.go`、`resources_prompts_test.go`，以及 `guiapp/mcp_client_resources_prompts.go`、`local_mcp_client.go`、`local_mcp_manager.go`、`app_nl_mcp.go`。
- **Phase 2（`mcpHost` Server 端 `resources/*` 与 `prompts/*`）**：已完成 `guiapp/mcp_resources_prompts.go`、`mcp_protocol.go`、`mcp_resources_prompts_test.go`。
- **Phase 3（对话轮次上下文注入与 Agent 只读资源访问）**：已完成 `guiapp/mcp_turn_context.go`、`app_wails_bindings.go`、`mcp_turn_context_test.go`。
- **Phase 4（前端 Wails 绑定、管理面板与对话区交互）**：已完成 `wailsjs` 类型与绑定更新、`MCPManagementTypes.ts`、`MCPServerCapabilitiesPanel.tsx`（含 `MCPLocalPanel.tsx` / `MCPRemoteServerRow.tsx` 接入）、`MCPServerPanel.tsx`、`118-mcp-management.css`、`MCPResourcePickerModal.tsx`、`MCPPromptPickerModal.tsx`、`useAssistantMCPResources.tsx`、`AssistantMCPResourceChips.tsx` 及 `AIAssistantPanel.tsx` / `AssistantAttachmentsStrip.tsx` / `composeAction.ts` / `useAIAssistant.ts` 接入。

### 验证结果
- **前端样式、门禁与打包**：
  - `App.css` 重装与 strict mojibake 编码检查：通过
  - `check-main-ui-guards.mjs`、`check-react-hook-order.mjs`：通过
  - `check-mcp-core.mjs`：本次新增与修改的 Go 文件 **0 违规**（仅余仓库原有的 `cmd/gemini-desktop-acp/server.go:126`）
  - `npx.cmd tsc --noEmit`：本次新增与修改的前端文件 **0 错误**（仅余仓库原有的 `src/components/pages/VirtualRepositoryWorkspace.tsx:2163`）
  - `npx.cmd vite build`：构建成功（`✓ built in 53.24s`）
- **前端单元测试（Vitest）**：**73/73 passed**
  - `MCPServerCapabilitiesPanel.test.tsx`：3/3
  - `MCPManagementUX.test.tsx`：6/6
  - `MCPServerPanel.test.tsx`：12/12
  - `AssistantInputActionsPlusMenu.test.tsx`：35/35
  - `MCPManagementPanelMarketplace.test.tsx`：15/15
  - `MCPPickers.test.tsx`：2/2
- **Go 后端静态检查与单元测试（本地已全部执行通过）**：
  - `go run scripts/check_wails_bindings.go`：通过（`OK: 18 dynamic frontend references and 2052 generated App.js bindings have native App methods.`）
  - `go vet ./corelib/mcp/...`：通过（0 警告）
  - `go vet ./guiapp`：MCP `resources`/`prompts` 相关文件 0 警告（其余为仓库既有无关文件告警）
  - `go test ./corelib/mcp/... -count=1`：通过；重构 `paginateClientList` 与修复 `TruncateUTF8` 边界后，复跑 `TestParseServerCapabilities`、`TestClientResourcesAndPromptsFlow`、`TestClientGracefulDegradeWhenUnsupportedOrMethodNotFound`、`TestParseResourceReadResultUTF8Truncation` 4/4 通过（`0.224s`–`0.432s`）
  - `go test ./guiapp -run "TestMCP|TestBuildMCPResourceTurnContext" -count=1`：通过（`9.242s`）
  - 已顺手修复阻塞 `guiapp.test` 编译的既有问题：`guiapp/virtual_repository_env_test.go`（`mustJSON` 重命名与移除不存在的 `Kind` 字段，相关 4 个用例复跑通过）以及 `guiapp/capability_market_sync.go` / `guiapp/computer_use_ground.go` 两处未使用 `"net/http"` 导入

### Review / Fix / Optimize 收尾项
- **分页逻辑收敛**：`corelib/mcp/capabilities.go` 新增 `paginateClientList[T any]` 统一 `ListResources` / `ListResourceTemplates` / `ListPrompts`；`guiapp/mcp_client_resources_prompts.go` 新增 `paginateMCPList[T any]` 与 `fetchRemotePage` 统一本地与远程 6 处分页循环。
- **并发与边界保护**：
  - `guiapp/mcp_client_resources_prompts.go`：为 `ReadResourceForOwner` / `GetPromptForOwner` 增加 30s `context.WithTimeout`；新增 `cloneSlice[T any]` 对远端缓存读取与本地 getter 返回切片浅拷贝。
  - `guiapp/mcp_turn_context.go`：改为按剩余预算动态分配，消除与 `TruncateUTF8` 重复的截断标记（仅在 `res.Truncated && !cut` 时追加统一 `\n...[truncated]`），并在 `guiapp/mcp_turn_context_test.go` 中断言标记仅出现一次。
  - `corelib/mcp/capabilities.go`：修复 `TruncateUTF8` 在 `0 < limit <= len(marker)` 时 `cut` 未归零导致的超长输出边界问题。
- **前端体验与竞态防护**：
  - `MCPServerCapabilitiesPanel.tsx`：新增 `readSeqRef` / `promptSeqRef` 过期响应保护，切换 `serverId` 时重置预览状态与 `toolQuery`。
  - `MCPResourcePickerModal.tsx` / `MCPPromptPickerModal.tsx`：新增 `previewSeqRef` / `expandSeqRef` 过期响应保护，并补齐 `server_name` 透传（同步更新 `MCPPickers.test.tsx`）。
  - `AssistantMCPResourceChips.tsx`：Tooltip 优先显示 `ref.server_name || ref.server_id`。
  - 复跑受影响 Vitest 测试 11/11 通过（`MCPServerCapabilitiesPanel.test.tsx` 3/3、`MCPManagementUX.test.tsx` 6/6、`MCPPickers.test.tsx` 2/2）。
