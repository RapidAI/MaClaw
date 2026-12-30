# MacLaw GUI 代理全链路覆盖与界面重构计划（v6 · 终审定稿）

## 1. 背景与现状诊断

### 1.1 后端链路现状（Windows 为什么“开代理也不生效”）

目前 MacLaw GUI 的「代理设置」仅将配置下发到 3 处（见 `guiapp/app_proxy.go` 的 `applyConfiguredProxies`）：
1. `maclawLLMProxy`（勾选「MacClaw」）：仅覆盖使用 `llmOrEnvProxy` 的 HTTP 大模型对话/探测与 Skill 本地代理上游。
2. `oauth.ApplyProxyFromAppConfig`（勾选「MacClaw」）：覆盖 OAuth 登录与刷新。
3. `websearch.SetProxy`（勾选「智能体」）：覆盖 `web_search` 与普通 `web_fetch`。

在 Windows 上，Go 的 `http.ProxyFromEnvironment` 不会读取 Windows 系统代理，也不会读取 MacLaw 的 `default_proxy_*` 配置，导致以下链路**即使在 GUI 中启用了代理仍走直连**：

| 分类 | 未走 GUI 代理的链路 | 代码位置 | 根因 |
| :--- | :--- | :--- | :--- |
| **服务器连接** | Hub HTTP / Enrollment | `corelib/remote/tls.go` (`NewHubHTTPClient`)、`guiapp/hub_http_client.go` | 硬编码 `http.ProxyFromEnvironment` |
| **服务器连接** | Hub WebSocket 长连接 | `guiapp/remote_hub_client.go` (`newHubWebsocketDialer`) | 使用 `*websocket.DefaultDialer`，不读 GUI 代理且不支持 SOCKS5 |
| **服务器连接** | HubCenter（SkillMarket / Workflow / News / LaTeX / Gossip 等） | `guiapp/hubcenter_client_helper.go` 及各调用方 | 传入裸 `&http.Client{Timeout: ...}`，走 `http.DefaultTransport` |
| **服务器连接** | Bot Local Relay / EdgeLink / 通知 / 文件下载 / VE 文件中转 / **客户端自动更新** | `guiapp/bot_local_relay.go`、`corelib/edgelink/client.go`、`guiapp/bot_files_download.go`、`guiapp/notification_binding.go`、`guiapp/app_ve_attachment.go` (`veFileRelayHTTPClient`)、`guiapp/app.go` (`updateHTTPClient`) | 独立写死 `http.ProxyFromEnvironment`，`veFileRelayHTTPClient` 甚至未设 `Proxy`（连环境变量都不走） |
| **模型访问** | Responses WebSocket 流式对话 | `guiapp/llm_stream_responses_ws.go` (`openResponsesWSRequestChannel`) | `websocket.Dialer` 未设置 `Proxy` 和 `NetDialContext` |
| **模型访问** | 共享 LLM Transport、视觉探测与辅助模型请求 | `corelib/llm/shared_transport.go`、`guiapp/computer_use_caption.go` (`computerUseCaptionHTTP`)、`guiapp/app_maclaw_llm.go`（视觉探测/模型列表裸 Client）、`app_embedding.go`、`app_vision_ocr.go`、`app_voice_command.go` | 初始化时 `Clone()` 了 `http.DefaultTransport` 或直接使用裸 `&http.Client{}` / `http.DefaultClient` |
| **工具调用** | Agent 命令执行（`bash` / 后台任务 / Skill 子进程） | `guiapp/im_tools_local.go` (`toolBash`)、`corelib/tool/local_background.go` (`LocalBackgroundTaskManager`) | `coretool.AugmentCommandEnv` 未注入代理环境变量 |
| **工具调用** | 公网远程 HTTP/SSE MCP | `corelib/mcp/transport_http.go` (`newMCPPrivateClient`) | 写死 `Proxy: nil`，连带屏蔽了用户显式配置的 GUI 代理 |
| **编程工具** | Claude / Codex / OpenCode 等 | `guiapp/app.go`、`guiapp/app_proxy.go`、`ProxyScopeSettings.tsx` | 字段 `DefaultProxyScopeCodingTools` 已存在，但未接入 `PatchConfigFields` 与前端 UI；且 `resolveProjectProxyURL` 拼接用户名/密码未做 URL 转义 |

### 1.2 前端设置界面现状痛点

结合当前界面截图与 `App.css`（`27338-27656`）：
- **碎卡片套娃**：协议、主机、端口、用户名、密码、绕过地址、使用范围各自套边框卡片，视觉碎裂、主次不清。
- **使用范围不完整**：只有 2 个复选框，缺少「服务器连接（Hub / HubCenter）」和「编程工具」，且开启总开关时仅默认勾选 1 项。
- **操作繁琐**：原生 `<select>` 协议框在 Windows 下观感割裂；不支持粘贴完整代理地址自动拆分；无法一键读取 Windows 系统代理；密码无显隐切换；不常用的认证与绕过地址常驻主屏。
- **状态与按钮层级弱**：「保存」按钮缺少主题主色高亮；顶部缺少生效摘要；勾选 0 个范围时无防呆提示。

---

## 2. 使用范围与配置模型设计

将「使用范围」配齐为 **4 个明确范围**，并保证**首次开启「启用代理」总开关（从关→开且当前 4 项均未选）时默认全选 4 项**，做到“开启即全部生效”，同时允许用户按需单独取消某一项。

| UI 卡片名称 | 配置字段（`AppConfig` / API） | 覆盖流量 |
| :--- | :--- | :--- |
| **大模型 API** | `default_proxy_scope_maclaw` / `scope_maclaw` | HTTP/SSE 对话、Responses WebSocket 流式对话、OAuth 登录刷新、Embedding / OCR / 语音指令、`corelib/llm` 共享 Transport、Skill 本地转发上游 |
| **智能体与工具** | `default_proxy_scope_agent` / `scope_agent` | `web_search`、`web_fetch`（常规抓取）、**公网远程 MCP（HTTP/SSE）**、`toolBash` 与后台命令/Skill 子进程（注入 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` / `NO_PROXY`） |
| **服务器连接** | `default_proxy_scope_server` / `scope_server` *(新增)* | Hub HTTP / Enrollment、Hub WebSocket 长连接、HubCenter（SkillMarket / Workflow / News / LaTeX / Gossip）、`web_fetch` HubDownload 中转、Bot Local Relay、EdgeLink、Bot 文件下载、通知推送 |
| **编程工具** | `default_proxy_scope_coding_tools` / `scope_coding_tools` *(补齐 UI 与后端接线)* | 启动 Claude / Codex / OpenCode 等本地与远程编程工具时自动注入 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` / `NO_PROXY` |

> **向后兼容**：老用户 `config.json` 缺少 `default_proxy_scope_server` 时默认反序列化为 `false`，不悄悄改变原有内网 Hub 直连行为；在 UI 打开总开关或点「全选」即可一键启用。

---

## 3. 深度代码 Review 发现并修正的 9 个关键设计点

对照真实源码逐条核验后，提前修正以下 9 个高价值细节：

1. **子进程环境变量单点收口（`corelib/tool.AugmentCommandEnv`）**：
   - 核查发现 `guiapp/im_tools_local.go`（`toolBash`）和 `corelib/tool/local_background.go`（`LocalBackgroundTaskManager`）**共同调用 `coretool.AugmentCommandEnv(...)`**。
   - **优化**：在 `corelib/tool` 增加 `SetProxyConfig(cfg proxyutil.Config)`，由 `AugmentCommandEnv` 统一注入代理环境变量，一次覆盖同步 bash、后台 bash 和所有走 `AugmentCommandEnv` 的子进程，杜绝遗漏点。
2. **Hub 长连接热切换的并发安全实现（`guiapp/hub_reconnect.go` & `remote_hub_client.go`）**：
   - 核查发现 `Disconnect()` 会把 `c.allowReconnect` 置为 `false`（会终止重连），而 `ReconnectNow(reason)` 在 `c.IsConnected() == true` 时会直接 `return`。
   - **优化**：新增 `ReconnectForProxyChange()`，在 `c.mu` 锁内检查 `c.allowReconnect.Load()`：
     - 若 `c.conn != nil`：仅关闭 `c.conn`（不修改 `allowReconnect`），让现有 `readLoop` 自然走入经过充分验证的 `handleConnectionLoss` 清理与自动重连路径，零锁竞争、零重复清理；
     - 若 `c.conn == nil`：直接调 `ReconnectNow("proxy-changed")` 秒唤醒退避循环。
3. **公网 MCP 代理与 `DialContext` 交互的 SSRF 防线（`corelib/mcp/transport_http.go`）**：
   - 核查发现桌面端与 `agentservice` 的远程 MCP 均走 `newMCPPrivateClient(timeout)`，而群聊不受信任来源走 `websearch.NewPublicHTTPClient`（保持不走代理、不退化）。
   - 当 `newMCPPrivateClient` 启用显式 GUI 代理（`mcp.SetPublicProxy(cfg)`）时：
     - 未启用时 `transport.Proxy` 严格保持 `nil`（现有安全单测 `TestMCPPrivateClientIgnoresEnvironmentProxy`、`progress_test.go` 100% 兼容）；
     - 启用时 `transport.Proxy(req)` 负责目标准入：先拦截 `IsAlwaysBlockedMCPHost(host)`（云元数据等直接返回 error 拒绝），对 `localhost` / 回环 / RFC1918 私网 / link-local / CGNAT 及 `ShouldBypass(host)` 返回 `nil, nil`（强制直连），**仅对公网目标返回用户显式配置的 GUI 代理 URL**（绝不回退环境代理）；
     - 当 `transport.Proxy` 返回代理地址时，Go 会把代理地址传给 `DialContext`，因此 `DialContext` 识别到目标是已配置的显式代理 `host:port` 时直接拨号（避免企业代理位于私网/特定网段被误杀），其余直连地址继续执行完整 `resolveMCPDialAddrs` SSRF 校验；重定向继续逐跳执行 `CheckRedirect` 校验。
4. **Windows 注册表系统代理的 4 种格式兼容与 `<local>` 转换**：
   - Windows `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` 中 `ProxyServer` 存在 4 种格式：裸 `host:port`、带协议前缀、分号多协议映射（`http=...;https=...;socks=...`）、以及环境变量回退；解析优先级定为 `https` → `http` → `socks`（`socks` 统一映射为 `socks5`）。
   - `ProxyOverride` 中的 Windows 专用标记 `<local>` 自动转换为 `localhost;127.*;::1`，避免导入无效规则。
5. **密码特殊字符 URL 转义 Bug 修复**：
   - `guiapp/app.go` 的 `resolveProjectProxyURL` 原本用 `fmt.Sprintf` 拼接用户名/密码，含 `@`/`:`/`#`/`%` 会解析失败；统一改为复用 `proxyutil.Config.ProxyURL()`（内部使用 `url.UserPassword`）。
6. **子进程 `NO_PROXY` 本地回环防环路 & SOCKS5 协议兼容性**：
   - `proxyutil.Config.EnvVars()` 生成 `NO_PROXY` 时自动合并去重 `localhost,127.0.0.1,::1`；同时 Go 内部 `ShouldBypass` 保持仅按 `Bypass` 列表匹配，不破坏本地 `httptest.NewServer` 代理单测。
   - 子进程环境变量统一输出 `socks5`（Go / Node / curl / Python / Git 均兼容，避免部分 Node 工具不认 `socks5h`）。
7. **避免污染全局 `http.DefaultTransport`**：
   - 采用独立的 `serverSharedTransport` / `maclawLLMProxy` / `hubProxy` 动态分发，既完整覆盖业务请求，又避免本地测试转发死循环。
8. **WebSocket + SOCKS5 兼容**：
   - `gorilla/websocket` 的 `Dialer.Proxy` 不支持 SOCKS5，统一通过 `DynamicProxy.WebSocketProxyConfig()` 在 SOCKS5 时切换到 `NetDialContext` 拨号，HTTP/HTTPS 时走 `Dialer.Proxy` CONNECT。
9. **双目标代理连通性测试（HubCenter + 公网）与前端防呆**：
   - 核查 HubCenter 实际路由为 **`/api/health`** 与 **`/api/client/quality`**（而非 `/health`），因此并发双目标探测采用：**HubCenter 可达性**（按已配置/默认 HubCenter 候选依次探测 `/api/health`，404 时回退 `/api/client/quality`，且**不写入** `remote.RecordProbeResult` 避免测试错误代理污染正常节点评分）+ **公网连通性与出口 IP**；测试时临时清空 `Bypass` 确保真实经代理发包。
   - 保持 `enabled=false` 时校验报错（兼容 `app_proxy_test.go` 现有单测），并使顶层 `ok = hubcenter.ok || internet.ok`，确保仅通 HubCenter 的企业代理也能给出明确可用的分层反馈。
   - 若用户启用代理但手动取消了全部 4 个范围，表单展示清晰的轻量警告提示（“请至少选择一个使用范围”）。
10. **全量保存路径（`SaveConfig`）与 IPv6 代理主机兼容**：
   - 核查发现 `guiapp/app.go` 中只有启动流程（`3545` 行，位于 Hub 自动建连之前，时序正确）和 `PatchConfigFields` 会调用 `applyConfiguredProxies`，全量 `SaveConfig`（如策略同步或配置导入）**未触发**代理热更新；补充在 `SaveConfig` 对比前后代理字段，有变更即调用 `applyConfiguredProxies(config)`。
   - 核查发现 `proxyutil.Config.ProxyURL()` 直接用 `fmt.Sprintf` 拼接 `c.Host` 与 `c.Port`，遇到 IPv6 代理主机（如 `::1` 或 `[::1]`）会拼出非法 URL；改为在 `Normalized()` 去除外层方括号并用 `net.JoinHostPort(c.Host, c.Port)` 规范构造。

---

## 4. 后端分阶段改造方案

### 阶段 1：统一动态代理基础设施（`corelib/proxyutil`）
- **文件**：`corelib/proxyutil/proxyutil.go`、`corelib/proxyutil/proxyutil_test.go`
- **内容**：
  1. `Config.SOCKS5DialContext()`：构造带超时的 SOCKS5 `DialContext`，自动遵守 `ShouldBypass(addr)`。
  2. `Config.EnvVars()` 与 `ApplyEnv(base []string, c Config) []string`：生成 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY`（含小写）及合并 `localhost,127.0.0.1,::1` 后的 `NO_PROXY` / `no_proxy`。
  3. 线程安全 `DynamicProxy`（`Set` / `Get` / `ProxyFunc` / `WebSocketProxyConfig`）。

### 阶段 2：模型请求全链路接入（`scope_maclaw`）
- **文件**：`guiapp/app_proxy.go`、`guiapp/llm_stream_responses_ws.go`、`corelib/llm/shared_transport.go`、`guiapp/computer_use_caption.go`、`guiapp/app_maclaw_llm.go`、`guiapp/app_embedding.go`、`guiapp/app_vision_ocr.go`、`guiapp/app_voice_command.go`
- **内容**：
  1. `openResponsesWSRequestChannel` 接入 `maclawWebSocketProxyConfig()`。
  2. `corelib/llm` 新增 `SetProxy(cfg)`，绑定 `sharedLLMTransport.Proxy` 并在变更时 `CloseIdleConnections()`。
  3. `computerUseCaptionHTTP`（`computer_use_caption.go`）、`app_maclaw_llm.go` 中的视觉探测与模型列表裸 Client、以及 Embedding / OCR / 语音指令请求统一接入 `llmOrEnvProxy` 的共享 Transport。
  4. 代理变更时主动关闭 `skillProxyUpstreamTransport`、`maclawLLMPingClient`、`computerUseCaptionHTTP`、`sharedLLMTransport` 空闲连接。

### 阶段 3：工具调用、公网 MCP 与编程工具全链路接入（`scope_agent` & `scope_coding_tools`）
- **文件**：`guiapp/app_proxy.go`、`guiapp/app.go`、`corelib/tool/command_env.go`、`corelib/mcp/transport_http.go`
- **内容**：
  1. `web_search` / `web_fetch` 继续由 `websearch.SetProxy(agentPC)` 控制（保留 `PublicNetworkOnly` 隔离直连）。
  2. **公网远程 MCP**：`corelib/mcp` 新增 `SetPublicProxy(cfg proxyutil.Config)`，按第 3 节 Review 第 3 点实现安全边界（公网走显式代理、私网/回环直连、禁用环境代理、保留重定向与云元数据防护）。
  3. **命令与后台子进程**：`corelib/tool/command_env.go` 新增 `SetProxyConfig(cfg proxyutil.Config)`，在 `AugmentCommandEnv` 内统一应用 `proxyutil.ApplyEnv`，一次性覆盖 `toolBash`、`LocalBackgroundTaskManager` 及 Skill 子进程。
  4. **编程工具**：`injectProxyEnv` 在 `useProxy || (config.DefaultProxyEnabled && config.DefaultProxyScopeCodingTools)` 时注入代理环境变量；`resolveProjectProxyURL` 复用 `proxyutil.Config.ProxyURL()`。

### 阶段 4：服务器连接全链路接入（`scope_server`）
- **文件**：`corelib/remote/tls.go`、`guiapp/hub_http_client.go`、`guiapp/remote_hub_client.go`、`guiapp/hub_reconnect.go`、`guiapp/hubcenter_client_helper.go`、`guiapp/bot_local_relay.go`、`guiapp/bot_files_download.go`、`guiapp/notification_binding.go`、`guiapp/app_ve_attachment.go`、`guiapp/app.go`（`updateHTTPClient` & `SaveConfig`）、`corelib/edgelink/client.go`、`guiapp/app_maclaw_app_hub.go`、`guiapp/app_knowledge.go`、`guiapp/app_group_discussion.go`、`guiapp/app_workflow_directory.go`
- **内容**：
  1. `corelib/remote` 新增 `SetHubProxy(cfg)`，`NewHubHTTPClient()` 动态走 `hubProxy.ProxyFunc`，变更时清理 `hubHTTPClient` 空闲连接。
  2. `newHubWebsocketDialer`、`bot_local_relay`、`corelib/edgelink` 接入 `server` 动态 WebSocket 代理（HTTP CONNECT + SOCKS5）。
  3. `serverPC` 实际变更时调用 Hub 客户端 `ReconnectForProxyChange()`（保持 `allowReconnect=true`，已连时关闭旧 WS 复用 `handleConnectionLoss` 重连，未连时秒唤醒退避）。
  4. `getHubCenterJSONFromCandidates` 通过 `wrapServerHTTPClient(client)` 为未自定义 Transport 的客户端统一挂接 `serverSharedTransport`，一次性覆盖所有 HubCenter 请求；同步为 `updateHTTPClient`（自动更新下载）、`veFileRelayHTTPClient`（此前 `Proxy` 为 `nil`）、文件下载、通知、AppHub、知识库、群聊客户端接入 `serverOrEnvProxy` 并在变更时清理空闲连接。
  5. `SaveConfig` 补齐代理变更检测并调用 `applyConfiguredProxies(config)`，确保所有配置写入路径均热生效。

### 阶段 5：系统代理检测 & 双目标连通性测试接口
- **文件**：`guiapp/app_proxy.go`、`guiapp/app_proxy_sysproxy_windows.go`、`guiapp/app_proxy_sysproxy_other.go`
- **内容**：
  1. 新增 `DetectSystemProxy() map[string]interface{}` Wails 方法：
     - **Windows**：读取注册表 `Internet Settings`（兼容 4 种 `ProxyServer` 格式 + `<local>` 转换），未启用时回退环境变量；
     - **macOS / Linux**：读取环境变量 `HTTPS_PROXY` / `HTTP_PROXY` / `ALL_PROXY` / `NO_PROXY`。
  2. 升级 `TestProxyConfig(data)` 为**双目标并发连通性测试**（直接走当前表单填写的代理，无需先保存，忽略 `Bypass` 防止直连假阳性，且不污染 `remote.RecordProbeResult` 节点失败记忆）：
     - **HubCenter 探测（`hubcenter`）**：按已配置/默认 HubCenter 候选地址探测 `/api/health`（404 时回退 `/api/client/quality`），返回 `{ok, target, status, latency_ms, message}`；
     - **公网探测（`internet`）**：请求公网探针与出口 IP，返回 `{ok, target, status, latency_ms, egress_ip, message}`（保留顶层 `ok` / `status` / `latency_ms` / `egress_ip` 字段向后兼容，并针对 407 认证失败、连接被拒、超时、TLS 劫持输出可读错误）。

---

## 5. 代理设置界面 UI / UX 现代重构方案

### 5.1 布局结构（从 6 个碎卡片收拢为 3 组清晰卡片 + 底部操作栏）

```text
┌──────────────────────────────────────────────────────────────────────┐
│  [图标] 网络代理   [● 已启用 · HTTP 127.0.0.1:7890 · 4/4]     (O===) │  ← 顶部状态主卡
├──────────────────────────────────────────────────────────────────────┤
│  代理服务器                                 [读取系统代理] [7890] ... │  ← 分组 1：服务器配置
│  协议：[ HTTP | HTTPS | SOCKS5 ]  （Segmented Control 分段按钮）      │
│  主机地址 [ 127.0.0.1 或粘贴完整代理地址          ]  端口 [ 7890 ]   │
├──────────────────────────────────────────────────────────────────────┤
│  使用范围                                              [全选 / 清空] │  ← 分组 2：2×2 现代卡片
│  ┌─────────────────────────────┐  ┌─────────────────────────────┐   │
│  │ ✓ 大模型 API                 │  │ ✓ 智能体与工具               │   │
│  │   对话、Responses WS、OAuth  │  │   搜索、抓取、公网 MCP、bash │   │
│  └─────────────────────────────┘  └─────────────────────────────┘   │
│  ┌─────────────────────────────┐  ┌─────────────────────────────┐   │
│  │ ✓ 服务器连接                 │  │ ✓ 编程工具                   │   │
│  │   Hub / HubCenter / 文件同步 │  │   Claude / Codex / OpenCode │   │
│  └─────────────────────────────┘  └─────────────────────────────┘   │
├──────────────────────────────────────────────────────────────────────┤
│  ▸ 高级设置（身份认证与绕过地址）                 [已配置绕过规则]    │  ← 分组 3：可折叠抽屉
│    (展开后显示：用户名 / 密码[带显隐切换] + 绕过地址[一键填内网])     │
├──────────────────────────────────────────────────────────────────────┤
│  ✓ HubCenter 可达 85ms · ✓ 公网可达 42ms (IP ...)  [测试代理] [保存] │  ← 底部统一操作栏
└──────────────────────────────────────────────────────────────────────┘
```

### 5.2 核心交互与体验升级
1. **智能粘贴解析**：在「代理主机」框粘贴完整代理字符串（`协议://[用户:密码@]主机:端口`），自动拆分回填协议、主机、端口、用户名、密码（含认证时自动展开高级设置区）。
2. **一键读取系统代理 & 常用端口快捷填**：「读取系统代理」一键导入 Windows 系统代理；旁置 `127.0.0.1:7890` / `10808` / `1080` 轻量快捷填充。
3. **Segmented Control 协议切换**：三段式胶囊切换按钮（`HTTP` / `HTTPS` / `SOCKS5`），支持键盘无障碍操作。
4. **2×2 可点击范围卡片**：整卡可点击切换，带主题高亮边框、图标与范围副标题，右上角「全选 / 清空」；首次打开总开关默认全选 4 项；启用状态勾选 0 项时给出明确内联提示。
5. **高级设置折叠抽屉**：用户名、密码（显隐切换）与绕过地址（一键「填入常用内网」）默认收起，有配置值时自动展开并显示状态小徽章。
6. **「测试代理」双目标实时诊断 & 未保存感知**：
   - 底部操作栏固定保留清晰的**「测试代理」**按钮（填写主机与端口即可测试，无需先保存）与主题高亮**「保存」**按钮；
   - 点击「测试代理」后并发检测 **HubCenter 可达性** 与 **公网可达性**，以两枚清晰的状态胶囊分别展示各自结果（状态图标 + 延迟 `ms` + 出口 IP / 具体失败原因）；
   - 存在未保存改动时在底部栏给出柔和提示。
7. **样式隔离与主题兼容**：不改动 `BubaoSettingsPanel` / `LLMCacheSettingsPanel` 复用的 `.proxy-settings-switch` 与 `.proxy-settings-enable` 基础样式，所有新样式限定在 `.proxy-settings-panel` 内并全部复用 `--theme-*` / `--office-*` 变量，适配浅色/深色主题与窄屏。

### 5.3 涉及前端文件
- `guiapp/frontend/wailsjs/go/models.ts`、`guiapp/frontend/wailsjs/go/main/App.d.ts`、`App.js`
- `guiapp/frontend/src/components/settings/ProxySettingsPanel.tsx`
- `guiapp/frontend/src/components/settings/ProxySettingsFields.tsx`
- `guiapp/frontend/src/components/settings/ProxyScopeSettings.tsx`
- `guiapp/frontend/src/components/settings/proxySettingsHelpers.ts`
- `guiapp/frontend/src/App.css`
- `guiapp/frontend/src/i18n/appTranslations.ts`、`guiapp/frontend/src/i18n/mnCatalog.ts`

---

## 6. 验证与测试计划

1. **后端单元测试**
   - `corelib/proxyutil`：`DynamicProxy`、HTTP/HTTPS/SOCKS5、`WebSocketProxyConfig`、`ShouldBypass`、`EnvVars`（含回环合并与特殊字符转义）/`ApplyEnv`。
   - `corelib/tool`：`AugmentCommandEnv` 注入/关闭代理环境变量单测。
   - `corelib/mcp`：公网远程 MCP 走显式代理；本地/私网/云元数据地址不走代理；现有安全单测全通过。
   - `guiapp/app_proxy_test.go`：四大范围（`maclaw`、`agent`、`server`、`coding_tools`）端到端 mock 代理测试 + Windows 系统代理字符串解析（4 种格式 + `<local>` 转换）+ 热切换连接池清理与 Hub 重连触发。
2. **前端单元测试**
   - `guiapp/frontend/src/components/settings/__tests__/ProxySettingsPanel.test.tsx`：开启总开关默认全选 4 项、智能粘贴 URL 拆分、全选/清空、填入常用内网、读取系统代理、0 范围提示、测试/保存/错误态。
3. **Windows 实机冒烟验证**
   - 分别用 HTTP 代理与 SOCKS5 代理验证：大模型请求（HTTP + WS）、`web_fetch` / 公网 MCP / `bash curl`、Hub WebSocket（含运行中热切换重连）与 HubCenter 请求均经代理出站；验证「读取系统代理」与「绕过地址」生效。
