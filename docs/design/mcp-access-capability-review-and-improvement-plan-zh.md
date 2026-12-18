# MaClaw MCP 接入能力评审与修复改进计划（v8）

日期：2026-12-19　仓库：`D:\workprj\aicoder`
范围：MaClaw 作为 MCP 客户端接入外部 MCP Server（本地 stdio / 远程 HTTP），以及 MaClaw 自身暴露的 MCP 服务端与多端管理面。
方法：静态代码审查 + 逐条行号复核；未修改源码。基线：`go test ./corelib/mcp/ -count=1` 通过（38.8s，v5 轮重跑）；`go test ./corelib/agentservice -run 'MCP|Readiness' -count=1` 通过（10.976s，v6 轮重跑）。

> **v8 修订说明（2026-12-19：Phase 0 止血实施 + 文档对齐；实施明细与剩余项见 §7）**
> 1. **已实施 WP0.1–0.5 主体**：新增共享策略 `corelib/mcp/policy.go`（远程端点 always-blocked 语法守卫、command 语法/不可信目录 denylist、argv 与 env 键黑名单、spawn 目标解析校验）；agentservice/guiapp/TUI 插件安装/botcapability 全部复用；GUI 远程栈改用 `mcp.NewPrivateHTTPClient(30s)`；GUI 导入与注册强制 `AutoStart=false`、导入不再调用 `SyncLocalMCPServers`；启动层 `autoStartLocalMCPServers` 只启动显式 AutoStart 项；`mcp.CallTool` 默认不重放（`MaClawSrv/desktop_capability.go` 改 `CallToolOnce`，新增 `CallToolReadOnlyReplay`）；市场安装拒绝客户端自带 metadata、校验本地条目、不再安装即启动；TUI 插件安装应用同策略且不硬写 `AutoStart:true`；休眠发现（.mcp.json / .mcp/servers.json / mDNS）加显式 `MACLAW_MCP_AUTO_DISCOVERY=on` 同意开关，默认不探测不注册。
> 2. **WP0.1 偏离说明**：注册/导入阶段用语法级 `mcp.ValidateRemoteEndpoint`（拒绝 `169.254.169.254`/`100.100.100.200`/`metadata.google.internal` 等 always-blocked host，不做 DNS）；`AssertDialAllowed` 由受守卫 HTTP client 在拨号与重定向时强制执行，避免离线/延迟解析域名在注册期被误拒。验收项“解析到链路本地的域名被拒”在拨号层满足（不会真正连上）。
> 3. **WP0.2 ④ 暂未执行删除或确认**：`import_mcp_servers` 仍在模型可见目录；其风险面已通过“导入只落库、强制 `AutoStart=false`、字段过策略、不 spawn”收敛，真实用户确认随 WP2.8 统一处理（避免破坏既有目录一致性测试与 legacy adapter 契约）。
> 4. **Phase 1–3**：本轮完成 Phase 0 主体与 Phase 3 文档对齐；Phase 1（内核统一）、Phase 2（OAuth/通知/能力声明等）及 WP0.4 ⑤ 账号级 `cap_install` 确认、WP1.8 门禁脚本等仍待实施，清单见 §7。

> **v7 修订说明（第六轮复核：P0-2 前端导入路径补齐 + 安全基线/市场设计文档与代码对齐）**
> 1. **P0-2 覆盖面更正（重要）**：桌面 MCP 面板的「导入 JSON」（本地页）并不走后端 `ImportMCPServersFromJSON`，而是前端逐条 `RegisterLocalMCPServer`（`guiapp/frontend/src/components/remote/MCPManagementPanel.tsx:395-423`）后调用 `reloadAndSync()`（`:252-266`）→ `SyncLocalMCPServers()`（`guiapp/app_nl_mcp.go:2091-2107` → `SyncFromConfigChecked`）→ `syncFromConfig` 启动全部非 disabled 本地项；`RegisterLocal`（`app_nl_mcp.go:1866-1891`）原样保存前端传来的 `auto_start`（`MCPManagementPanel.tsx:417`），无 argv/env/spawn 策略。`reloadAndSync` 还挂在新建/编辑（`:316`）、删除（`:328`）、切换禁用（`:339`）、重试同步（`:365`）之后 → **任何一次本地配置变更都会连带拉起全部 enabled 项**。v2–v6“前端零 `ImportMCPServersFromJSON` 调用”的事实不等于“UI 不走导入”，只修 `guiapp/mcp_import.go` 不能止血；WP0.2 补前端与 `reloadAndSync`。
> 2. **agentservice 导入路径已核对无缺陷（排除项）**：`MCPToolBridge.ImportMCPServers`（`corelib/agentservice/mcp_import.go:564-609`）逐条调 `CreateMCPServer`、失败回滚；`parseMCPServerCreateInputs` 解析出的 `AutoStart` 会被 `CreateMCPServer` 强制为 false，远端端点在解析（`mcp_import.go:279`）与创建（`mcp.go:213`）两处都过 `validateMCPRemoteEndpoint`。故同类的 market install（P1-10）是例外，不是通病。
> 3. **安全基线文档与代码不一致（新发现，文档修正）**：
>    - `docs/agent-security-pentest-2026-09-08.md:667` §10.3 把 P0-1 记为“✅ 部分修复：注册时不再 spawn … 启动前拒绝 temp / 世界可写目录”。该结论对 Create/Update 与手工 `StartMCPServer` 成立，但被 P1-10（市场安装仍安装即 spawn）与 P1-11（readiness 路径不做 temp 校验）证伪，需补一段 v7 状态更正。
>    - `docs/agent-security-mechanism.md:375` 对本地 MCP 的描述仍停留在加固前（“会拉起子进程，命令无白名单”），未写 Create/Update 的 argv/env 校验、`AutoStart` 强制 false 与注册不 spawn；应改为“命令无 allowlist（仅不可信目录 denylist）+ env 键黑名单 + 注册不 spawn、显式 Start 才 spawn”，并注明 P1-10/P1-11 残余缺口。
>    - `docs/capability-market-design-zh.md:133` 要求免费 MCP 直接安装前做配置校验、health check 与权限记录，`InstallMCPMarketCapability` 均未实现；`:476-483` 规定 secret 不进市场、配置只用 `${secret:name}`/`${user_secret:name}` 等占位符，但代码无任何占位符展开，`mcpMarketEndpointFromItem`（`corelib/agentservice/mcp_market.go:97-103`）反而从 metadata 读取字面 `auth_secret`/`api_key`。
> 4. **v6 措辞更正**：v6 把“hubcenter/企业 hub 解析路径”称作受信任来源；按 `docs/capability-market-design-zh.md:503-515`，HubCenter 本身允许社区上传与未验证 MCP，只有“字段解析背书”可信，**内容仍属第三方**，必须与客户端自带 metadata 一样过 `validateMCPCommandArgs`/`validateMCPEnv` 与 spawn 策略（WP0.4 ② 本就要求，P1-10 与风险节措辞已更正）。
> 5. **计划同步**：P0-2 增加 UI 导入与 `reloadAndSync`；P2-2 补交叉引用；WP0.2 扩为后端导入器 + 前端统一导入 + `reloadAndSync` 显式化（工作量 1–1.5d，Phase 0 合计 3.5–5 人日）；Phase 3 文档项补 3 份文档对齐（含 `${secret:...}` 占位符实现或标注未实现）。

> **v6 修订说明（第五轮复核：收尾 agentservice 市场安装与启动路径的“未完整追踪”开放项）**
> 1. **开放项收尾结论**：`InstallMCPMarketCapability` 本地分支（`corelib/agentservice/mcp_market.go:147-160`）按第三方 metadata 构造 `LocalMCPServerEntry{Command, Args, Env, AutoStart:true}` 落盘后调用 `StartMCPServer` 且**丢弃其错误**（`:157`）；`StartMCPServer`（`mcp.go:440-473`）只复验 `validateLocalMCPSpawnTarget(command)`（不可信目录 denylist），**不复验** `validateMCPCommandArgs`/`validateMCPEnv`；`runtime.startLocal` → `newLocalMCPClient` → `localMCPClient.Start`（`mcp.go:1167-1185,1427-1512`）无任何校验。故 Create/Update 把守的 argv 控制字符/长度、env 键黑名单（`PATH`/`NODE_OPTIONS`/`LD_PRELOAD`/`PYTHONPATH`/`PATHEXT` 等，`mcp.go:782-813`）与“注册不 spawn”（`mcp.go:275-278`）三项控制在市场安装路径全部不成立。
> 2. **新增 P1-10（市场安装的来源解析可被绕过并即时拉起未校验的本地项）**：`resolveMCPMarketCapability`（`mcp_market.go:185-217`）只在 `item.External || source==hubcenter` 时强制从 hubcenter 解析，以及 `source==""`/`enterprise_hub` 时要求 hub 解析；对 `source` 为其它任意非空值（如 `clawhub`/`github`/`local`）且 hub 拉取被跳过或失败时，直接接受**调用方自带的 `metadata_json`**（`:210-216`）。现有测试 `TestMCPMarketplaceSearchAndInstall`（`MaClawSrv/http_test.go:9108-9217`）只验证 `source` 为空时被拒（`:9142-9153`），未覆盖来源伪装与拉取失败回落。定级 P1：入口是已认证的 `POST /api/v1/mcp/market/install`（`MaClawSrv/http_mcp.go:35-46`，`withPrincipal`），用户在 MaClawSrv 上本就能经 Create+Start 运行 PATH 内任意命令，增量风险是绕过 env/args 策略与安装即 spawn，而非新的远端 RCE 原语。
> 3. **新增 P1-11（readiness 协调路径绕过 spawn 目标守卫）**：`MCPReadinessManager.EnsureReady` → `reconcileLocal`（`mcp_readiness.go:74-103,119-138`）直接 `runtime.startLocal(ctx, entry)`，未调用 `validateLocalMCPSpawnTarget`；`EnsureReady` 由 `MCPToolBridge.ListAvailableTools`/`DynamicMCPInventory`（`mcp_integration.go:169,234`）在常规目录列举时触发。市场安装即使安装点的 `StartMCPServer` 被拒（错误被丢弃），条目仍以 `AutoStart:true` 落盘，下次列举目录时即被 readiness 从不可信目录拉起；`mcp_integration.go:399-433` 的按需启动守卫因 client 已在运行而永远走不到。`StartMCPServer:454-461` 注释所称“start time double-check”只覆盖手工启动一条路径。
> 4. **更正 v1–v5 的“同类风险/未完整追踪”表述**：P0-2 的同类风险段已改为指向 P1-10/P1-11；定级维持不改 P0（GUI 桌面端的两项仍是唯二 P0）。
> 5. **计划同步**：WP0.4 扩为 ① `resolveMCPMarketCapability` 拒绝客户端自带 metadata 的直装（若产品确认支持 clawhub/github 直装，则直装项禁止携带 `command`/`env`/`AutoStart`）② 安装不再硬写 `AutoStart:true` 且不丢弃 `StartMCPServer` 错误 ③ spawn 目标 + argv/env 校验下移到 `localMCPClient.Start` 单点（readiness 路径随之覆盖）④ TUI/账号级入口同策略；Phase 0 合计调为 3–4.5 人日；WP0.4 验收补来源伪装与 readiness 场景。

> **v5 修订说明（第四轮复核：入站服务端实测与 v4 误标更正）**
> 1. **更正 v4 的误标**：`MaClawSrv/desktop_capability_stdio.go:270-630` 的 `desktopMCPStdioPy` 是 **MCP 客户端桥**，不是服务端。它由 MaClawSrv 每次调用在云桌面容器内一次性启动（`job` 带 command/args/env/method/params），对配置的 MCP Server 执行 `initialize`（按 `2025-06-18`→`2025-03-26`→`2024-11-05` 逐个尝试）→ `notifications/initialized` → 一次 `tools/list`（≤5 页分页）或 `tools/call`，能应答子进程发起的 `ping`/`roots/list`（其余 `-32601`），响应上限约 1.5MB，输出 >160KB 时显式附 `…truncated`。它属于**客户端路径 #8 的 stdio 实现**，不是服务端分发。
> 2. **更正 v2 沿用的服务端清单**：`MaClawSrv/http_mcp.go` 是 agentservice 的 **MCP CRUD REST API**（`handleListMCPServers`/`handleCreateMCPServer`/`handleUpdateMCPServer`/`handleStartMCPServer` 等），不是 MCP 协议端点；`hub/internal/httpapi/desktop_mcp.go` 与 `desktopd/mcp.go:234` 都只是挂载同一个 `corelib/desktop/desktopmcp/server.go`，不各自算一套实现。实测协议服务端只有 **2 处实现**：`guiapp/mcp_protocol.go` 与 `corelib/desktop/desktopmcp/server.go`；另有 3 处挂载/入口：Hub `/mcp`、desktopd `/mcp`、`cmd/maclaw-desktop-mcp`（stdio）。
> 3. **入站服务端实测补强 1.2 基线**：GUI `/mcp` 默认只绑 `127.0.0.1`（LAN 需显式 `mcp_host_lan_enabled`，开后仍强制 Bearer）；`mcpOriginAllowed`（`mcp_protocol.go:1048`）loopback origin 恒允、LAN 开启时只允私网 origin 拒公网 origin；`tokenMatches` 用常量时间比较且旋转期新旧 key 均可用；2MiB `MaxBytesReader` 超限返回显式错误；仅 POST（GET/DELETE 405）；`MaClaw.exe mcp`（`guiapp/mcp_stdio.go`）只是转发到 GUI 回环 HTTP 的 stdio 代理。`desktopmcp` 侧维持已知缺口（最高 2025-06-18、无 Origin/Host 校验、8MiB `LimitReader` 无截断标志、会话头原样回显的 stateless 模型）。
> 4. **计数同步**：客户端 6 条主路径 + 3 条专用路径；服务端 **2 处协议实现 + 3 处挂载**；导入/安装 4 套（+2 休眠）；SSE 解析仍 3 份（Python 桥按 Content-Length/行分帧，不是 SSE，也不计入）。
> 5. **新增一条进程模型观察**：Python 桥每次 `tools/call` 都重启容器内 MCP 子进程并重新 initialize（`desktop_capability_stdio.go:37-100,544-606`）——虽规避了会话竞态，但有状态服务每次丢会话且慢；统一到 `transport_stdio`（常驻进程 + generation）时一并解决（列于 P1-5）。
> 6. **计划同步**：迁移映射与 WP1.6 不再把 Python 桥当服务端改造，而是作为客户端实现纳入一致性矩阵；服务端抽 `corelib/mcp/server` 的范围收窄为 2 处实现 + 3 处挂载，`MaClawSrv/http_mcp.go` 保留业务 REST 语义（不改协议）。

> **v4 修订说明（第三轮复核：服务端/管理端/多端/全仓协议字面量盘点）**
> 1. **清单补漏 3 处（v3 未收录）**：① 新增客户端路径——`hub/internal/httpapi/marketplace_handlers.go:5994-6100` `AdminMCPTestConnectionHandler`（`POST /api/admin/capability-market/mcp/test`，`hub/internal/httpapi/router.go:1725` `requireTenantAdmin`）：`http.DefaultClient` 手写 initialize（固定 2025-03-26）+tools/list，无 SSRF 守卫、不解析 SSE，解码失败仍返回 `success:true`（新增 P1-9）；② 服务端分发补入 `MaClawSrv/desktop_capability_stdio.go:270-620` 的内嵌 Python MCP 服务端 `desktopMCPStdioPy`（容器内 stdio 桥，自己实现 initialize/tools/list/tools/call/notifications/initialized/分页）——**v5 更正：它其实是客户端桥、不是服务端，服务端清单见 v5 修订说明 1/2**；③ 导入/安装解析补入第 4 套：`tui/commands/plugin_marketplace.go:686-840`（`parseMCPServersField`/`parseMCPServersJSON`/`installMCPSpecs`，支持 `.mcp.json`/`.codex-plugin/mcp.json` 回退与 `${CLAUDE_PLUGIN_ROOT}` 等占位符展开，本地项直写 `AutoStart:true`，安装前只做 `clientsecurity.EnforceConfig` 预检）。计数同步更正为：**6 条客户端主路径 + 3 条专用路径、4 套导入/安装解析（+2 休眠）、4 处服务端主实现（+1 段内嵌 Python）**（服务端计数 v5 再更正为 **2 处协议实现 + 3 处挂载**）。
> 2. **新增 P1-9（Hub 管理端 "测试连接" 无守卫）** 与 **P2-5（账号级机器人 MCP 链路未与共享策略对齐：`ImportDesktopBotMCP` / `cap_install` / `cap_mcp`）**；后者已核实 HTTP 走 `mcp.CallTool`/`mcp.ListTools`、`botcapability.cleanServer`（`corelib/botcapability/doc.go:464-515`）已调 `mcp.IsAlwaysBlockedMCPHost`、Hub `UpdateOwnerCapabilities` 走同一 `botcapability.Apply`（`hub/internal/botmgmt/capabilities.go:25-43`）、stdio 在云桌面容器内经 `desktopBashConfined` 执行——**风险低于 GUI 本地 spawn**；真正缺口是 env 无键黑名单、未共用 `validateMCPCommandArgs/validateMCPEnv`、`ImportDesktopBotMCP` 绕开 GUI 导入预检、`cap_install` 是模型可直接调用的账户级写入且无确认。
> 3. **补 1.2 加固基线**：`corelib/botcapability/doc.go:464-515` + `hub/internal/botmgmt/capabilities.go:25-43`（账户级 MCP 归一化与元数据地址拦截）。
> 4. **门禁脚本按实测审计精确化**：本轮全仓 `"jsonrpc"` 非测试 Go 文件实测 22 个（14 个 MCP 待收敛 + 8 个非 MCP 白名单：ACP 5、CUA 2、third_party 1），3.2 改为按此分类书写验收，并明确服务端文件迁移后不再命中字面量。
> 5. **前端核对结论**：`MCPPage.tsx` 只是 `MCPManagementPanel` 包装；`MCPServerPanel.tsx` 是入站 `mcpHost` 控制台（`GetMCPHostStatus`/`GenerateMCPHostAPIKey`/`PatchConfigFields`），不是第二套客户端管理面板；前端源码对 `ImportMCPServersFromJSON` 的调用为 0（grep 无命中），v2 论断确认。
> 6. **WP 与迁移映射更新**：Phase 0.4 范围扩到 TUI 插件安装与账号级入口；Phase 1.6 纳入 `AdminMCPTestConnectionHandler` 与 Python 桥一致性；Phase 1.7 纳入 TUI 插件解析（保留占位符展开能力）；新增 Phase 2.8 统一"模型可写 MCP 安装面"的确认策略。

> **v3 修订说明（第二轮代码+文档复核，对 v2 的更正与补强）**
> 1. **更正 P0-2 的成因与测试行号**：`parseMCPImportConfig`（`guiapp/mcp_import.go:46-138`）对 `auto_start` 是**按 JSON 透传（缺省 false）**，不是强制 true；导入后子进程被拉起，是因为 `ImportMCPServersFromJSON` 无条件调用 `SyncLocalMCPServers()` → `syncFromConfig`（`local_mcp_manager.go:144-150`）启动全部非 disabled 项，与 AutoStart 无关。v2 举的 `app_nl_mcp_test.go:952-976` 行号不准，实际是 `TestParseMCPImportConfigAutoLocalAndRemote`（`:837-873`，断言 `:856`）与 `TestToolImportMCPServersRegistersLocalConfig`（`:949-965`，断言 `:960`）。同时补上**重启路径**：`autoStartLocalMCPServers`（`app.go:2452-2465`，启动时 `:3394` 调用）只要存在任一 `!Disabled && AutoStart && runtime gate ok` 的服务就触发 `SyncFromConfig`，后者仍启动全部非 disabled 项 → 导入项即使 `auto_start=false`，下次启动只要还有别的 AutoStart 服务也会被拉起（新增 P1-8）。
> 2. **新增 P1-8（AutoStart 语义与注释/设置说明不一致）**：`corelib/types.go:302` 注释与 `SetLocalMCPAutoStart`（`app_nl_mcp.go:2137`）说明称 `auto_start=false` 下次启动不会自动启动，但 `autoStartLocalMCPServers` + `syncFromConfig` 的组合会把它拉起；`SyncFromConfig` 注释与 `TestLocalMCPManagerSyncFromConfigStartsEnabledServersWithoutAutoStart`（`local_mcp_manager_test.go:16`）又表明 manager 层"同步即启动全部 enabled"是有意契约 → 需产品确认后在**启动层**按逐项 AutoStart 过滤，不改 manager 语义。
> 3. **WP0.1 精确化**：默认 `PublicNetworkOnly=false` 时 `NewPrivateHTTPClient` 允许 loopback/RFC1918（`corelib/mcp/ssrf_guard_test.go:62`），因此守卫不能一刀切拒绝 `127.0.0.1`，否则大量以 httptest 作上游的 guiapp 测试会失败；always-blocked 是元数据/链路本地/CGNAT/IPv6 ULA（`corelib/mcp/client.go:760-830`）；`IsAlwaysBlockedMCPHost` 纯语法（不做 DNS）、`AssertDialAllowed` 做 DNS；导入后的异步预热 `warmImportedRemoteMCPServers`（`mcp_import.go:304-319`）也走同一 client。
> 4. **目标架构补"现有文件 → 目标处置"映射**：v2 列出的 `schema.go`/`result.go` 与现有 `validate.go`/`response.go` 撞车，会重演重复实现；改为保留 `validate.go`/`response.go` 文件名与导出名，只新增确实不存在的 `protocol.go`/`transport*.go`/`policy.go`/`server/`；并明确 `validate.go`（fail-open `ValidateArgs`）与 `schema_gate.go`（fail-closed `RejectSchema`）哲学不同，不得合并。
> 5. **文档复核更正**：`${env:...}` 全仓仅 `docs/desktop-mcp.md:70` 一处，是 Cursor 客户端配置示例（由 Cursor 展开），不是 MaClaw 的承诺；缺口的正确表述是"MaClaw 共享导入器不展开 `${env:VAR}`"，修共享导入器与 MaClaw 导入文档，**不改该 Cursor 示例**。另补 `corelib/mcp/doc.go:1` 包注释失实（称含自动发现与本地客户端管理）；`.kiro/specs/mcp-service-enhancement` 仍以旧 `gui/app_nl_mcp.go` 和 `call_mcp_tool`/`list_mcp_tools` 为模型入口，与现行封禁矛盾，应标注 superseded。
> 6. **与在案安装方案交叉对齐**：`docs/design/mcp-install-runnable-plan-zh.md` 已撤销"默认 AutoStart=true"（R10）、已实施 P0-1a/2/2b/2c，未实施 P0-3（`mcpOpenLookupReady` TTL）/P0-4/P1-1/P1-2/P2。本计划 Phase 2.5 的写确认改为复用既有 `require_confirmation` 路由约束（不再造新机制）；Phase 2.4 撤销"清理旧 `invoke_mcp_*`"——它是 agentservice legacy 适配命名，被 `corelib/tool/tool_category.go:9,40` 与多处测试依赖，淘汰另立迁移。

> **v2 修订说明（对 v1 的更正与强化，保留对照）**
> 1. **更正 P0-3**：v1 称项目 `.mcp.json` 自动发现"启动时扫描并 watch"；本次复核发现 `ensureMCPAutoDiscovery()`（`guiapp/app.go:1950`）、`ProjectScanner.ScanProject`（`guiapp/project_scanner.go:37`）、`MDNSScanner.Start`（`guiapp/mdns_scanner.go:47`）在生产路径**均无调用方**（仅测试与初始化赋值）。三者是休眠代码，不是当前可利用路径；已降为 P2 并移出 P0 触发链，处置要求改为"接线前必须先加策略，或直接删除"。
> 2. **收紧 P0-2 的可达性表述**：`import_mcp_servers` 不在 GUI 主 `buildToolDefinitions()` 列表（`im_tool_definitions_core_test.go:22` 列为 registryOnly），但仍在 ToolRegistry（`tool_registry_builtin.go:175-181`），`getTools()` 走 `DynamicToolBuilder.BuildAll()`（`tool_builder.go:27-30`，只滤 `call_mcp_tool`），且它在 legacy adapter 目录中有 live provision（`legacy_adapter_catalog.go:338`，EffectSensitive，DeleteAfter 2026-12-31），因此会进入 unmanaged/legacy 宿主候选目录（`legacy_adapter_catalog_surface.go:37-49`）。同时 agentservice 共享面（`shared_tool_surface.go:131`）与 core agent 注册表（`tool_register_core.go:940`）也暴露它，但那些路径经已加固的 `Service.CreateMCPServer`/`MCPToolBridge.ImportMCPServers`，不构成该缺陷。**缺陷集中在 GUI 的 `toolImportMCPServers`/`App.ImportMCPServersFromJSON` 路径。** 是否在运行时被路由选中未做端到端实测，已在文中标注。
> 3. **修正计划中的函数名**：`mcp.ValidateEndpoint` 并不存在。当前可直接复用的是已导出的 `mcp.NewPrivateHTTPClient`、`mcp.IsAlwaysBlockedMCPHost`、`mcp.AssertDialAllowed`（`corelib/mcp/client.go:911-928`）；`validateMCPRemoteEndpoint` 仍是 `corelib/agentservice/mcp.go:726` 的未导出函数，需在统一策略时迁出。
> 4. **补充复核到的新证据**：GUI 入站 `/mcp` 已校验 Origin（`guiapp/mcp_protocol.go:146,1048`）并接受 2025-11-25；`corelib/desktop/desktopmcp/server.go` 最高只到 2025-06-18（`:28`）且无 Origin/Host 校验（`:151`）。`corelib/mcp.Validator` 在 HubCenter 管理端 validate/import 接口真实可达（`hubcenter/internal/httpapi/capability_market_handlers.go:815,1077`），其健康探测会真的 `tools/call`，优先级上调。
> 5. **强化计划可执行性**：每项工作包补齐文件、依赖、工作量、验收命令/测试，并标出会被有意改动的既有测试（原举 `app_nl_mcp_test.go:952-976` 有误，准确位置见 v3 更正 1）。

---

## 0. 结论摘要

**接入面已经很宽，且已经存在一条加固正确的参考实现（agentservice `Service` + `corelib/mcp` HTTP 传输），但 GUI/本地/导入/探测等主路径没有复用它，而是各自另写了一到多套协议与策略实现，导致安全闸门遗漏、协议行为漂移、修复无法一次生效。**

| 维度 | 评价 | 说明 |
|---|---|---|
| 接入广度 | B+ | stdio / Streamable HTTP / 导入 / 市场 / 插件 / 自暴露 / 多端管理齐全 |
| 协议完备性 | C | 无 OAuth 2.1、GET SSE 通知流、DELETE 会话、tools/list_changed、resources/prompts、取消/进度；分页仅 1 处 |
| 核心共用度 | D | 多栈并立：6 条客户端主路径 + 3 条专用路径，3 份 SSE 解析，2 处服务端协议实现（+3 处挂载），4 套导入/安装解析（+2 休眠） |
| 安全一致性 | D | GUI 远程主执行路径无 SSRF 守卫；Hub 管理端测试连接亦无守卫；GUI 本地/导入无 spawn 策略；agentservice 市场安装与 readiness 绕过本地条目策略（P1-10/P1-11）；密钥明文回显 |
| 可靠性与可观测 | C | 会话/重试/子进程生命周期有竞态与吞错；stderr 丢弃；截断无提示 |

---

## 1. 现状盘点

### 1.1 已具备能力

- 本地 stdio：CRUD、按需启动、AutoStart、健康状态、失败退避/needs_review（仅市场受管）、owner 隔离。
- 远程 HTTP：Bearer / X-API-Key / 自定义 Header、会话复用、401 重试、健康检查、工具缓存、市场 MCP。
- 导入：粘贴 JSON（GUI 前后端各一套、agentservice 一套）、市场安装、插件市场 manifest。
- 模型侧暴露：动态语义目录（每工具函数名、schema 投影、参数规范化校验、效果分类/receipt）；旧 `invoke_mcp_*` 适配仍在。
- 对外暴露：GUI `/mcp`（`mcpHost`+`mcp_protocol.go`）、Hub `/mcp`（`desktopmcp`）、desktopd `/mcp`、MaClawSrv 能力 stdio、`MaClaw.exe mcp` 本地代理。
- 多端：GUI、TUI、Hub Mobile、插件、MaClawSrv。

### 1.2 已有加固基线（应复用，而不是重写）

| 基线 | 位置 | 内容 |
|---|---|---|
| 共享 HTTP 传输与 SSRF 守卫 | `corelib/mcp/client.go`（导出于 `:911-928`） | `NewPrivateHTTPClient`（无代理、DNS 钉扎、IP 级拦截、重定向复核）、`IsAlwaysBlockedMCPHost`（纯语法）、`AssertDialAllowed`（DNS）；默认 `PublicNetworkOnly=false` 允许 loopback/RFC1918，always-blocked 仅元数据/链路本地/CGNAT/IPv6 ULA（`:760-830`）；2025-06-18→03-26→2024-11-05 协商；分页 `ListToolEntries`（≤5 页）；`CallToolOnce` 不重放 |
| 本地/远程服务层加固 | `corelib/agentservice/mcp.go:193-290` | `CreateMCPServer`：远程走 `validateMCPRemoteEndpoint`（`:726`）；本地走 `validateMCPCommandArgs`（`:762`）、`validateMCPEnv`（`:815`）；强制 `AutoStart=false` 且创建时不 spawn |
| 导入事务 | `corelib/agentservice/mcp_import.go:564`、`guiapp/mcp_import.go:205-253` | 冲突校验 + 回滚 |
| 入站 `/mcp` 基础防护 | `guiapp/mcp_host.go:23-32`、`guiapp/mcp_protocol.go:104-190,358-378,1048` | GUI 默认只绑 `127.0.0.1`（LAN 需显式 `mcp_host_lan_enabled`，开后仍强制 Bearer）；`mcpOriginAllowed`（loopback origin 恒允，LAN 下只允私网 origin）；`secureTokenEqual` 常量时间比较、旋转期新旧 key 均有效；2MiB `MaxBytesReader`（超限显式报错）；仅 POST（GET/DELETE 405）；协议版本 2024-11-05..2025-11-25；`MaClaw.exe mcp`（`guiapp/mcp_stdio.go`）为回环 HTTP 的 stdio 转发代理 |
| 账户级机器人 MCP 归一化 | `corelib/botcapability/doc.go:464-515`、`hub/internal/botmgmt/capabilities.go:25-43` | `cleanServer`：HTTP 仅 http/https + `mcp.IsAlwaysBlockedMCPHost`；stdio 限长/限参数/限 env 条目；Hub `UpdateOwnerCapabilities` 走同一 `botcapability.Apply`；stdio 在云桌面容器内经 `desktopBashConfined` 执行、HTTP 走 `mcp.CallTool`/`mcp.ListTools`（受守卫传输） |

现状的问题不是"没有正确实现"，而是**正确实现只在 agentservice 一条路径上，GUI 主路径与其它端没有共用**。

### 1.3 重复实现精确清单

**客户端路径（6 条主路径 + 3 条专用）**

| # | 位置 | 传输/版本 | 现状 |
|---|---|---|---|
| 1 | `corelib/mcp/client.go` | HTTP，协商 2025-06-18→2024-11-05 | 唯一有完整守卫+分页；但 2 分钟全局会话缓存、缺 OAuth/通知流 |
| 2 | `guiapp/app_nl_mcp.go` `MCPRegistry`（`:228`） | HTTP，硬编码 2025-03-26 | **裸 `&http.Client`**，全 guiapp 无守卫引用；不发 initialized/协议头；无分页 |
| 3 | `guiapp/local_mcp_client.go` | stdio，硬编码 2024-11-05 | 直接 exec；继承全部父环境；无 spawn 策略；无分页 |
| 4 | `corelib/agentservice/mcp.go` `localMCPClient` + `doRemoteMCPRoundTrip` + `ensureRemoteSession` | stdio+HTTP；2024-11-05 / 2025-03-26 | 初始化失败 `return nil`（`:1320-1323`）；无 initialized 通知/协议头；串行读 |
| 5 | `tui/commands/mcp.go`（`discoverLocalMCPTools:1002` 等） | stdio+HTTP，2024-11-05 | 第三/四套实现；远程健康检查不 initialize |
| 6 | `corelib/plugin/adapter_local_mcp.go` + `adapter_mcp.go` | stdio 自有实现；远程为空壳（`adapter_mcp.go:25-48`） | 远程插件看起来 healthy 但不能工作 |
| 7 | `guiapp/codegraph_mcp.go` | stdio JSON-RPC（`:1141` 通知） | 专用客户端 |
| 8 | `MaClawSrv/desktop_capability_stdio.go:37-100,270-630`、`MaClawSrv/desktop_capability.go:133` | 容器内一次性 Python stdio 桥（协商 2025-06-18→03-26→2024-11-05、发 initialized、tools/list ≤5 页分页、应答 ping/roots/list、输出 >160KB 显式 `…truncated`）；HTTP 用 `mcp.CallTool`/`ListTools` | 每次调用重启子进程并重新 initialize（有状态服务丢会话、延迟高）；后者默认允许 404 重放副作用 |
| 9 | `hub/internal/httpapi/marketplace_handlers.go:5994-6100` `AdminMCPTestConnectionHandler` | HTTP，固定 2025-03-26 | 管理端"测试连接"（`POST /api/admin/capability-market/mcp/test`，`router.go:1725` `requireTenantAdmin`）：`http.DefaultClient`（走环境代理）、无 SSRF 守卫/重定向复核、不解析 SSE、无 initialized/协议头、只取一页；SSE 响应解码失败仍返回 `success:true` |

**SSE 解析（3 份，且都不校验收到的响应 id）**：`corelib/mcp/client.go` `mcpJSONBody`；`corelib/mcp_sse.go` `ParseSSEMessageData`（`:67` 默认 64 KiB scanner 且忽略 `scanner.Err()`，`:29` `LimitReader` 无截断标志）；`guiapp/mcp_stdio.go` `mcpStdioSSEData`（只取首个 data 行）。

**服务端协议实现（2 处实现 + 3 处挂载/入口）**：`guiapp/mcp_protocol.go`（GUI `/mcp` HTTP，2024-11-05..2025-11-25、Origin 校验、常量时间 token 比较、2MiB 上限）；`corelib/desktop/desktopmcp/server.go`（最高 2025-06-18、无 Origin/Host 校验、8MiB `LimitReader` 无截断标志、会话头原样回显的 stateless 模型）；挂载/入口：Hub `hub/internal/httpapi/desktop_mcp.go`、desktopd `desktopd/mcp.go:234`、`cmd/maclaw-desktop-mcp`（stdio）。**非协议服务端**：`MaClawSrv/http_mcp.go` 是 agentservice 的 MCP CRUD REST API（`handleCreateMCPServer`/`handleListMCPServers` 等）；`guiapp/mcp_stdio.go` 是转发到 GUI 回环 HTTP 的 stdio 代理（`MaClaw.exe mcp`）。

**导入/安装解析（4 套实现 + 2 份休眠）**：`guiapp/mcp_import.go`（严格 JSON）；前端 `MCPJsonImportParser.ts` + `MCPManagementPanel.tsx:313,419,979,1131`（JSON5/片段，逐条注册无回滚，不调用后端导入绑定）；`corelib/agentservice/mcp_import.go`（支持 `servers`/`type`/`environment` 等）；`tui/commands/plugin_marketplace.go:686-840`（`parseMCPServersField`/`parseMCPServersJSON` 支持 `mcpServers` 或裸 map、`.mcp.json`/`.codex-plugin/mcp.json` 回退、`${CLAUDE_PLUGIN_ROOT}` 等占位符展开；`installMCPSpecs` 直写 `AppConfig`，本地项固定 `AutoStart:true`；安装前仅做 `clientsecurity.EnforceConfig` 的 web_fetch/bash 预检，无共享 spawn/端点策略）。另有账号级入口 `guiapp/desktop_bot_capabilities.go:119-246`（`ImportDesktopBotMCP` 复用 `parseMCPImportConfig`，经 `PUT /api/v1/bots/capabilities` 交 Hub `botcapability.Apply` 归一化）——复用解析器但绕开 workflow/hub 预检。休眠：`guiapp/mcp_auto_discovery.go`（`.mcp.json`）、`guiapp/project_scanner.go`（`.mcp/servers.json`）。

**校验/投影（4 套规则，同一包内已有两种哲学）**：`corelib/mcp/validate.go`（`ValidateArgs`，fail-open）+ `corelib/mcp/schema_gate.go`（`RejectSchema`，fail-closed 准入，注释明确 annotations 不参与）；`corelib/mcp/validator.go`；`corelib/agentservice/mcp_integration.go:694-786`；`corelib/tool/semantic_dynamic_provider.go`+`semantic_parameters.go`（严格但丢 enum/description 且保留字整工具拒绝）。

**本地启动安全策略**：仅 `corelib/agentservice/mcp.go:762-955`；GUI/TUI/插件/市场路径均未共用。

---

## 2. 问题清单（复核后的确认状态）

### P0 — 立即处理（已确认、活跃）

**P0-1 GUI 远程 MCP 栈无 SSRF/端点守卫，且它就是模型执行路径（已确认）**
- `NewMCPRegistry`：`guiapp/app_nl_mcp.go:228` `client: &http.Client{Timeout: 30 * time.Second}`；全 `guiapp` 对 `NewPrivateHTTPClient/AssertDialAllowed/IsAlwaysBlockedMCPHost/validateMCPRemoteEndpoint` 引用为 0。`App` 初始化只在 `app.go:1150` 调 `NewMCPRegistry(a)`，无替换 client。
- 导入/注册/更新/健康检查/工具调用全部经此 client（`RegisterMCPServer:1454`、`UpdateMCPServer:1476`、`CallToolForOwner:836`、`healthCheckContextMode` 等），仅做 `enforceHubSecurityAppPolicy("web_fetch", url)`，不检查私网/元数据/重定向/代理。
- 影响：`169.254.169.254`、`100.100.100.200`、RFC1918、307 跳转、`HTTP(S)_PROXY` 均可达；语义执行 `guiSemanticMCPBridge.CallBoundTool` → `CallToolForOwner` 也走此栈。

**P0-2 GUI 导入路径无 spawn 策略且导入即拉起本地进程（缺陷已确认；模型端到端可达性条件成立、已核到候选目录层）**
- 注册：`guiapp/tool_registry_builtin.go:175-181`；处理：`guiapp/mcp_import.go:451-470` → `App.ImportMCPServersFromJSON`（`mcp_import.go:205-253`）→ `RegisterLocalMCPServer`（`app_nl_mcp.go:2041` 仅 workflow/hub 策略）→ 无条件 `SyncLocalMCPServers()`（`mcp_import.go:247-249`）→ `syncFromConfig` 拉起所有非 disabled 本地项（`local_mcp_manager.go:144-150, 220-229`），`auto_start` 不是必要条件。导入解析 `parseMCPImportConfig`（`mcp_import.go:46-138`）对 `auto_start` 是**透传**（缺省 false），因此是否启动与 JSON 写不写 `auto_start` 无关；`ImportMCPServersFromJSON` 末尾的 `warmImportedRemoteMCPServers`（`mcp_import.go:304-319`）还会对远程项立即发起后台请求。
- 启动：`LocalMCPClient.tryStart`（`local_mcp_client.go:173-181`）直接 `exec.CommandContext`，无 `validateMCPCommandArgs/validateMCPEnv/untrustedLocalMCPSpawnDirs`。
- 桌面 UI 导入路径（v7 补充，独立于 `ImportMCPServersFromJSON`）：面板「导入 JSON」（本地页）`guiapp/frontend/src/components/remote/MCPManagementPanel.tsx:395-423` 对每条逐条 `RegisterLocalMCPServer`（Wails 绑定 `app_nl_mcp.go:2041-2052` → `mcpRegistry.RegisterLocal` `app_nl_mcp.go:1866-1891`，原样落盘前端传来的 `auto_start: cfg.auto_start === true`，无 argv/env/spawn 策略），随后 `reloadAndSync()`（`:252-266`）调用 `SyncLocalMCPServers()`（`app_nl_mcp.go:2091-2107` → `SyncFromConfigChecked`）→ `syncFromConfig` 启动全部非 disabled 本地项。`reloadAndSync` 还在新建/编辑（`:316`）、删除（`:328`）、切换禁用（`:339`）、重试运行时同步（`:365`）后被调用 → **任何一次本地配置变更都会连带拉起全部 enabled 项**（与 P1-8 同源）。只修 `guiapp/mcp_import.go` 不会消除 UI 导入即启动；前端本地 JSON 导入也未过滤 `auto_start:true`。
- 重启路径：`autoStartLocalMCPServers`（`app.go:2452-2465`，启动时 `:3394` 调用）只要任一服务满足 `!Disabled && AutoStart && mcpRuntimeSyncAllowsAutomaticStart` 就触发 `SyncFromConfig`，而 `syncFromConfig` 启动全部非 disabled 项（不看 AutoStart）→ 导入项即便 `auto_start=false`，下次启动只要有别的 AutoStart 服务也会被拉起（与 `corelib/types.go:302` 注释、`SetLocalMCPAutoStart` 说明不一致，见 P1-8）。
- 可达性：`import_mcp_servers` 不在 `buildToolDefinitions()`，但 `getTools()` 经 `DynamicToolBuilder.BuildAll()`（`tool_builder.go:27-30`，只滤 `call_mcp_tool`）包含全部注册工具；`legacy_adapter_catalog.go:338` 为其保留 live provision（EffectSensitive，DeleteAfter 2026-12-31），因此 `unmanagedLegacyHostDefinitions`（`legacy_adapter_catalog_surface.go:37-49`）会把它放进 legacy/unmanaged 宿主候选目录；Wails 绑定 `ImportMCPServersFromJSON` 也直接暴露该路径。未验证路由排序是否实际选中、以及 legacy 路径对 EffectSensitive 是否有确认（`legacy_adapter_plan.go` 未见按效果拦截分支）——应在 Phase 0 前用一条提示注入样例做端到端确认；若确认被选中即为 P0。
- 对照：agentservice 暴露同名工具（`shared_tool_surface.go:131`、`tool_register_core.go:940`），但落点是 `Service.CreateMCPServer`（校验 argv/env、强制 AutoStart=false、不 spawn），**不构成该缺陷**。修复方向是 GUI 复用同一服务/策略层。
- 同类风险（v6 已完整追踪，见 P1-10/P1-11）：agentservice 市场安装本地分支（`corelib/agentservice/mcp_market.go:147-160`）按第三方 metadata 写 `Command/Args/Env, AutoStart:true` 后调用 `StartMCPServer` 并丢弃错误；`StartMCPServer`（`mcp.go:450-467`）只复验 `validateLocalMCPSpawnTarget(command)`、不复验 args/env；readiness 的 `reconcileLocal`（`mcp_readiness.go:133`）更是直接 `startLocal` 不校验。已认证用户可按 `source=clawhub` 等自带 metadata 触发安装并在 MaClawSrv 主机 spawn；因同用户本可经 Create+Start 运行 PATH 内命令，定级 P1 而非 P0，但策略绕过与安装即启动必须与 GUI 导入一并修（WP0.4）。

### P1 — 高优先级（已确认）

**P1-1 协议规范缺口与入站不一致**
- 版本：stdio 固定 2024-11-05；GUI/agentservice 远程固定 2025-03-26；`corelib/mcp` 协商到 2025-06-18 但接受任意返回版本；GUI 入站接受 2025-11-25（`mcp_protocol.go:21,358-378`）；`desktopmcp` 最高 2025-06-18（`desktopmcp/server.go:28`）；`MCP-Protocol-Version` 仅在 corelib 发送。
- 缺：OAuth 2.1（401/403 即终态）、GET SSE 通知流与 `Last-Event-ID`、DELETE 会话、`tools/list_changed` 刷新（stdio 读循环丢弃通知）、resources/prompts/cancellation/progress/sampling/elicitation/roots；initialize `capabilities` 全为空 `{}`。
- 入站：GUI `/mcp` 有 Origin 校验（`mcp_protocol.go:146,1048`）；`desktopmcp` 无 Origin/Host 校验（`desktopmcp/server.go:151`），`/mcp` 仅 POST、GET/DELETE 405、无会话。
- 分页：仅 `corelib/mcp.ListToolEntries` 分页；GUI 健康/取工具（`app_nl_mcp.go:994-1000,1319-1325`）、GUI 本地（`local_mcp_client.go:430-448`）、agentservice、TUI、validator 只读第一页。

**P1-2 会话与重试语义**
- `corelib/mcp/client.go`：process 级 `sync.Map`、2 分钟滑动 TTL、无 singleflight（并发 miss 多开会话）、无 `Mcp-Session-Id` 的无状态服务每次重跑 initialize、过期不清理不 DELETE。
- `CallTool` 默认 `replayStale=true`（`:480-502`）；`MaClawSrv/desktop_capability.go:133` 对任意桌面工具使用它 → 404 会话失效可重复执行副作用。全仓生产调用方仅此一处；`CallToolOnce` 已存在（`:486`，有 `call_once_test.go`），改动面小，改默认语义时须同步改 `CallTool` 的 doc 注释。
- agentservice：`ensureRemoteSession` 初始化失败 `return nil`（`mcp.go:1320-1323`）；不发 initialized、无协议头；`callRemoteTool` 不重建会话。
- GUI：失败响应也写 session（`app_nl_mcp.go:696-700`）；strict 探测每次先删会话；30 分钟 TTL 不滑动；`ensureSession` 非严格模式吞 initialize 失败（`:795-801`）。

**P1-3 结果与错误处理**
- 远程 256 KiB `LimitReader` 无截断标志（`app_nl_mcp.go:705` → `corelib/mcp_sse.go:29`），截断 JSON 会被 `ToolCallContent` 当成功正文；`ParseSSEMessageData` 64 KiB scanner 静默截断（`mcp_sse.go:67`）。
- `CallToolForOwner` 不检查 JSON-RPC `error`，HTTP 200 的 `{"error":...}` 仍 `recordSuccess` 并 `markMCPRuntimeSyncReady`（`app_nl_mcp.go:900-935`）；`NormalizeResponse` 只看 `result.isError`。
- `ToolCallContent` 丢 `structuredContent`、有文本时丢 image/audio、resource blob 丢字节；`slimMCPValue` 大 data 置空无说明；`truncateMCPBody` 按字节切片可能切坏 UTF-8。

**P1-4 模型侧工具暴露**
- 非 ASCII server/tool 名清洗为空时，稳定函数名退化为每轮轮换 grant token（`corelib/tool/semantic_model_name.go:128-149,243-253` + `semantic_dynamic_provider.go:80-81`）；同名冲突使整轮 render 失败（`semantic_renderer.go:42-106`），无消解。
- 动态 schema 投影：标量只留 `type`（`semantic_dynamic_provider.go:179-190` 注释明确丢弃 descriptions/defaults/enums）；`token/location/confirmation/plan_id` 等保留字参数使**整工具**被拒（`admitDynamicInvocationProperty` `:875-912`）；多类型 union/oneOf/map 型 additionalProperties 亦整工具拒绝。语义校验器不校验 enum/const/bounds。
- 旧适配路径生成随机 `invoke_mcp_<16>` 名称与固定描述、不解根 `$ref`（`agentservice/mcp_integration.go:569-786`）。

**P1-5 本地进程模型**
- 子进程继承完整父环境（`local_mcp_client.go:173`；`agentservice/mcp.go:1472`）→ 第三方 MCP 可读取全部 API key/token。
- stderr 未接管、cwd 继承；GUI 启动重试 3 次（30s 超时 ×3）；`LocalMCPManager` 的 `SyncFromConfig`（`syncMu`）与 `startSharedClient`（独立锁）竞争写 `m.clients`；`DiscoverTools` 用 `context.Background()`；`StopAll` 后仍可能插回运行 client；`LocalMCPClient.tryStart` 旧 goroutine 不按代际隔离。
- agentservice `startLocal`（`mcp.go:1167-1185`）并发非幂等、失败可能误删他人 client。
- MaClawSrv 的 Python 桥（`desktop_capability_stdio.go:37-100,544-606`）每次 `tools/call` 在容器内重启 MCP 子进程并重新 initialize（一次性 job）→ 有状态服务丢会话、延迟高；统一 `transport_stdio` 时改为容器内常驻进程 + generation。

**P1-6 信任/确认/密钥**
- 已安装服务器写操作不逐次确认：`mcpServerWriteGateForSelection` 恒 `false`（`mcp_server_write_confirm.go:447-463`），`semantic_discovered_mcp.go:37-74` 剥离 `require_confirmation`；注释明确是"安装即授权"的设计取舍 → 必须在 UI/文档明示或提供开关。
- 不可信服务端 `annotations.readOnlyHint==true` 直接 `EffectReadOnly` 走静默读路径（`reviewed_dynamic_bindings.go:107-120`）。
- 密钥明文存 `AppConfig`，Wails 视图回显：`ListServers` 返回 `AuthSecret`（`app_nl_mcp.go:496`）、本地视图返回 `Env`（`:2012`）；仅观测日志脱敏。
- `${env:...}`：全仓仅 `docs/desktop-mcp.md:70` 一处，是 Cursor 客户端配置示例（由 Cursor 展开），不是 MaClaw 的功能承诺；但 MaClaw 的三个导入器都不展开它，导入 Cursor/Claude 风格配置时 header/url 里的 `${env:VAR}` 会按字面量发送——属导入兼容缺口（修共享导入器，不改 Cursor 示例）。

**P1-7 健康探测会执行工具调用（生产可达）**
- `corelib/mcp.Validator.Validate` 第 4 步 `CheckRuntimeHealth` 会真的 `tools/call`（`validator.go:215-237`），`selectSafeHealthCheckTool` 不按 `ReadOnly` 过滤（`:294-320`）；HubCenter 管理端"验证 MCP"与"导入并验证"直接调用它（`hubcenter/internal/httpapi/capability_market_handlers.go:815,1077`），可对第三方端点触发无参破坏性工具。
- Validator 自身用 `sendMCPRequest` 直发 `initialize/tools/list`（`validator.go:120-165`），不带 session/协议头/initialized 通知 → 对严格的有状态 Streamable HTTP 服务误报失败。
- agentservice `EnsureReady` 串行探测且失败 60s 冷却（`mcp_readiness.go:76-169`）；GUI 健康循环 60s、`ProbeAllUnknownAsync` 无界 goroutine；`GetServerTools` 缓存无 TTL。
- 调用面与测试：生产调用方仅 `hubcenter/internal/httpapi/capability_market_handlers.go:815,1077` 两处；`validator_health_test.go`（`TestSelectSafeHealthCheckTool_*` `:14-200`、`TestCheckRuntimeHealth_*` `:204-500`）、`validator_test.go:175` 起、`validator_idempotency_test.go`、`validator_integration_test.go`、`validator_tool_availability_test.go` 固化了当前含 `tools/call` 的探测行为，WP1.7 改为仅 initialize+tools/list 时需有意更新这些测试（不删契约，改为断言不调用 `tools/call`）。

**P1-8 AutoStart 语义与注释/设置说明不一致（代码已确认，需产品确认后再改）**
- `corelib/types.go:302` 注释称 `AutoStart` "only start on app launch when true"，`SetLocalMCPAutoStart`（`app_nl_mcp.go:2137` 起）也承诺 `enabled=false` 下次启动不自动启动；但 `autoStartLocalMCPServers`（`app.go:2452-2465`）只要任一服务 `AutoStart=true` 就调用 `SyncFromConfig`，而 `syncFromConfig`（`local_mcp_manager.go:144-150`）的 desired 集合包含全部 `!Disabled` 项，于是同配置里其它 `AutoStart=false` 的服务也会被启动。
- `SyncFromConfig` 注释与 `TestLocalMCPManagerSyncFromConfigStartsEnabledServersWithoutAutoStart`（`local_mcp_manager_test.go:16`）表明 manager 层"同步即启动全部 enabled"是有意契约；修复应放在 app 启动层（按逐项 AutoStart 过滤），不改 manager 语义。
- 影响：直接决定 WP0.2 "导入不自动启动" 能否在重启后成立；修复前 WP0.2 验收必须包含"存在另一 `AutoStart=true` 服务时重启"的场景。

**P1-9 Hub 管理端 MCP "测试连接" 无 SSRF 守卫且协议不完整（已确认）**
- `AdminMCPTestConnectionHandler`（`hub/internal/httpapi/marketplace_handlers.go:5994-6100`，路由 `hub/internal/httpapi/router.go:1725` `POST /api/admin/capability-market/mcp/test`，`requireTenantAdmin`）用 `http.DefaultClient` 直接发 `initialize`（固定 2025-03-26）+ `tools/list`：无 `mcp.IsAlwaysBlockedMCPHost`/`AssertDialAllowed`/重定向复核、走环境代理、无 `notifications/initialized` 与 `MCP-Protocol-Version`、不解析 SSE、只取第一页；响应为 `text/event-stream` 时 JSON 解码失败却返回 `success:true`（"connected but could not parse tool list"）。
- 影响：租户管理员可让 Hub 服务器向任意内网/云元数据地址发请求（Hub 进程所在网络的 SSRF，Hub 常带云凭据）；非 MCP 的 SSE 服务被误报为可用。定级 P1（需 tenant admin，非全网可触达）。
- 修复：改用共享 `mcp.Client`/`ListToolEntries`（守卫/SSE/协议头/分页自动获得）或至少加 always-blocked + 重定向复核；纳入 WP1.6 与 `check-mcp-core` 门禁（该文件当前命中 `"jsonrpc"`）。

**P1-10 agentservice 市场安装绕过本地条目策略，来源解析接受客户端自带 metadata（已确认）**
- 安装：`InstallMCPMarketCapability` 本地分支（`corelib/agentservice/mcp_market.go:147-160`）由市场 metadata 直接构造 `LocalMCPServerEntry{Command, Args, Env, AutoStart:true}`，`upsertLocalMCP` 落盘后仅在 `AutoStart && !Disabled` 时调用 `StartMCPServer` 且**丢弃错误**（`:156-158`）；安装点未调用 `validateMCPCommandArgs`/`validateMCPEnv`/`validateLocalMCPSpawnTarget`。
- 启动：`StartMCPServer`（`mcp.go:440-473`）对本地项只做 `validateLocalMCPSpawnTarget(localEntry.Command)`（`:459`），不复验 args/env；`runtime.startLocal`（`:1167-1185`）→ `localMCPClient.Start`（`:1459-1512`）无校验。对比 `CreateMCPServer`（`:236-280`）：校验 argv/env、强制 `AutoStart=false`、不 spawn；`UpdateMCPServer`（`:286-440`）：校验 args/env 并强制 `AutoStart=false`。市场路径把这三项控制全部绕过：`PATH`/`NODE_OPTIONS`/`LD_PRELOAD`/`PYTHONPATH`/`PATHEXT` 等黑名单键（`:791-813`）可由第三方 metadata 注入，args 可带控制字符/超长，安装即 spawn。
- 来源解析：`resolveMCPMarketCapability`（`mcp_market.go:185-217`）对 `External || source==hubcenter` 走 hubcenter 并拒绝未找到；对已配置 hub 且 `ID` 非空者先尝试 hub 拉取（成功即忽略客户端字段）；但 `source` 为其它任意非空值且 hub 拉取被跳过或失败时直接返回客户端 `MCPCapabilitySummary`（含自带的 `MetadataJSON`，`:210-216`）——`source:"clawhub"`/`"github"`/`"local"` 等即可携带任意 `command/args/env/endpoint_url` 进入安装分支。`source==""`/`enterprise_hub` 被拒由 `TestMCPMarketplaceSearchAndInstall` 覆盖（`MaClawSrv/http_test.go:9142-9153`），来源伪装与 hub 拉取失败回落无测试。
- 入口与定级：`POST /api/v1/mcp/market/install`（`MaClawSrv/http_routes_user.go:61`，`handleInstallMCPMarket` `MaClawSrv/http_mcp.go:35-46`）仅要求已认证 principal。同用户在 MaClawSrv 上本就能经 `CreateMCPServer`+`StartMCPServer` 运行 PATH 内任意命令（`validateLocalMCPSpawnTarget` 是 denylist 不是 allowlist），所以增量风险是 env/args 策略被绕过、服务端解析背书被绕过、安装即 spawn，而非新的远端 RCE 原语 → 定 P1，并入 WP0.4。
- 现有契约测试：`TestMCPMarketplaceSearchAndInstall` 包含从 hubcenter 安装本地 `npx`（`:9193-9207`）与换传输重装，修复后必须保持通过（hubcenter/企业 hub 解析路径保留为通过契约；v7 更正：仅字段解析背书可信，HubCenter 内容仍属第三方，必须过本地条目策略）。

**P1-11 agentservice readiness 协调路径绕过 spawn 目标守卫（已确认）**
- `MCPReadinessManager.EnsureReady`（`mcp_readiness.go:74-103`）对所有 `!Disabled && AutoStart` 本地项调用 `reconcileLocal`（`:119-138`），后者直接 `runtime.startLocal(ctx, entry)`，未调用 `validateLocalMCPSpawnTarget`；`EnsureReady` 在 `MCPToolBridge.ListAvailableTools`（`mcp_integration.go:234`）与 `DynamicMCPInventory`（`:169`）每次目录列举时执行。
- `localMCPClient.Start`（`mcp.go:1459-1512`）自身不做任何目标/env/args 校验；`startLocal`（`:1167-1185`）也没有。
- 后果：`StartMCPServer:454-461` 的“启动时复检”与 `mcp_integration.go:408-414` 按需启动的复检都不覆盖 readiness 路径；`AutoStart:true` 条目（如 P1-10 安装被拒后仍落盘的条目，或手工改配置写入的条目）只要落在 `%TEMP%`/`~/Downloads` 等 denylist 目录，下次列出 MCP 工具时即被 spawn，且此时按需路径因 client 已运行不再进入校验。
- 修复：把目标与 argv/env 校验下移到 `localMCPClient.Start`（或 `corelib/mcp/transport_stdio` 的统一 spawn 入口）单点，readiness/手工/按需三条路径共用；保留 `MACLAW_MCP_SPAWN_TRUST_DIRS` 测试钩子与 `GO_WANT_HELPER_PROCESS` 自举（`mcp.go:936-967,1441-1457`）。

### P2 — 中优先级

- **P2-1 休眠的自动发现代码（未接线）**：`ensureMCPAutoDiscovery`（`app.go:1950`）、`ProjectScanner.ScanProject`（`project_scanner.go:37`，`.mcp/servers.json`）、`MDNSScanner.Start`（`mdns_scanner.go:47`）无生产调用方（`ensureMDNSScanner` 亦无调用方）。一旦接线，它们会无校验/无同意地落盘并探测外部端点（`mcp_auto_discovery.go:83-121`、`project_scanner.go:37-75`）→ 治理或删除，禁止原样接线。
- **P2-2 导入与管理分裂**：前端自行解析并逐条 `RegisterLocalMCPServer/RegisterMCPServer`（`MCPManagementPanel.tsx:313,419,979,1131`），不用后端 `ImportMCPServersFromJSON`；**因此桌面 UI 的本地 JSON 导入后 `reloadAndSync() → SyncLocalMCPServers()` 会拉起全部 enabled 项（v7 补，见 P0-2 与 WP0.2）**；三套解析器语法不一致（JSON5/片段、`servers` 仅 agentservice 支持、混合配置不可导入、后端 auto 在 command+url 并存时选 local 丢 URL）；无配置文件路径选择器。
- **P2-3 多端缺口**：Hub Mobile `PUT /api/mobile/agent/mcp` 全量覆盖且 GET 不返回 `auth_secret/headers` → 读写回环清空密钥（`mobile_mcp_handlers.go:59-82,156-168`）；Mobile 健康只读快照；TUI 无编辑/启停/导入/env/header，本地只报 configured；插件远程 MCP 空壳、本地插件失败仍标 healthy。
- **P2-4 错误分类/UX/注释**：GUI/TUI/Mobile 各用一套错误字符串；`ClassifyError` 靠字符串匹配；`ValidationReport` 未上屏；`corelib/mcp/client.go:72-81` 注释称守卫在 `PublicNetworkOnly` true 或 unset 时生效，而实际默认 false（`:109`）；`corelib/mcp/doc.go:1` 包注释称"包含 MCP 自动发现与本地客户端管理"（实际不含，且自动发现是休眠代码）；`.kiro/specs/mcp-service-enhancement`（`requirements.md`/`design.md`/`tasks.md`）仍以旧路径 `gui/app_nl_mcp.go` 与 `call_mcp_tool`/`list_mcp_tools` 为模型入口，与现行封禁矛盾，应标注 superseded。
- **P2-5 账号级机器人 MCP 链路未与共享策略对齐**：`ImportDesktopBotMCP`/`InstallDesktopBotMCPServers`（`guiapp/desktop_bot_capabilities.go:95-246`）与 `cap_install`/`cap_mcp`（`MaClawSrv/desktop_capability_install.go:239-350`、`desktop_capability.go:115-175`、`desktop_capability_market.go:177-260`）把 `botcapability.Server` 写入账户文档并由该账号所有 bot 使用。已核实：HTTP 走受守卫的 `mcp.CallTool`/`mcp.ListTools`；`botcapability.cleanServer`（`corelib/botcapability/doc.go:464-515`）校验 http/https 方案并调用 `mcp.IsAlwaysBlockedMCPHost`；Hub `UpdateOwnerCapabilities` 走同一 `botcapability.Apply`（`hub/internal/botmgmt/capabilities.go:25-43`）；stdio 在云桌面容器内经 `desktopBashConfined` 执行（`MaClawSrv/desktop_capability_stdio.go:37-100`）——**风险低于 GUI 本地 spawn**。缺口：① env 无键黑名单（`PATH`/`NODE_OPTIONS` 等可设）且未共用 `validateMCPCommandArgs/validateMCPEnv`；② `ImportDesktopBotMCP` 不走 GUI 导入的 workflow/hub 预检（直接 `PUT`，仅 `botcapability.Apply` 归一化）；③ `cap_install` 是**模型可直接调用的账户级写入**（无用户确认，影响该账号所有 bot，并在同一回合可立即使用）。

---

## 3. 目标架构：一套 `corelib/mcp` 内核 + 各端薄适配

原则：**协议、传输、会话、schema/结果归一化、安全策略、导入解析只存在一份**；宿主只保留 UI/持久化/权限/审批/健康状态机等业务语义。

下图中 `protocol.go`、`transport.go`、`transport_http.go`、`transport_stdio.go`、`policy.go`、`server/`、`mcptest/` 是**新增**文件（当前不存在）；其余是对现有文件（`client.go`/`validate.go`/`response.go`/`validator.go` 等）的演进，文件名与导出符号尽量保留——不要新建 `schema.go`/`result.go` 与现有 `validate.go`/`response.go` 撞车。

```
corelib/mcp/
  protocol.go          // JSON-RPC 2.0 编解码、id 关联、错误类型（收编 JSONRPCProtocolError）
  transport.go         // Transport 接口：RoundTrip / Notify / Close
  transport_http.go    // Streamable HTTP：SSE 解析、Mcp-Session-Id、MCP-Protocol-Version、
                       // 2025-11-25..2024-11-05 协商、GET 通知流、DELETE、OAuth 接入点、
                       // NewPrivateHTTPClient/IsAlwaysBlockedMCPHost/AssertDialAllowed 守卫
  transport_stdio.go   // 子进程：命令解析、最小环境 ChildEnv、stderr 环形缓冲、进程树终止、
                       // 代际(generation)、pending map、优雅关闭、可配置超时
  client.go            // Client：初始化 singleflight、会话生命周期、分页 tools/list、
                       // CallTool(name,args,CallOptions{Replay: Never|ReadOnly})、通知订阅
  validate.go          // 【现有，演进】ValidateArgs（fail-open，保留导出名）+ ProjectSchema；不新建 schema.go；
                       // schema_gate.go 的 RejectSchema（fail-closed 准入）保持独立不得合并
  response.go          // 【现有，演进】ToolCallContent / NormalizeResponse：text/resource/structuredContent/
                       // 二进制摘要、显式截断标记与统一上限；不新建 result.go
  policy.go            // ValidateRemoteEndpoint（从 agentservice.validateMCPRemoteEndpoint 迁出；当前不存在该名）、
                       // ValidateLocalSpawn（command/args/env/spawn dir）、ChildEnv、ImportPolicy
  server/              // 共享服务端 codec：initialize/ping/tools/list/tools/call/通知、
                       // Origin/Host/Accept/Content-Type/MCP-Protocol-Version 校验、可选会话
  mcptest/             // 一致性夹具：无状态/有状态/分页/SSE/大响应/401 挑战/通知
```

**现有 `corelib/mcp` 文件 → 目标处置（已存在，保留文件名与导出符号）**

| 现有文件 | 现状职责 | 目标处置 |
|---|---|---|
| `client.go` | HTTP 往返、SSE 内联解析（`mcpJSONBody`）、会话缓存、`CallTool`/`CallToolOnce`/`ListToolEntries`、三个守卫导出 | 演进为 `Client` + 拆出 `transport_http.go`；保留 `NewPrivateHTTPClient`/`IsAlwaysBlockedMCPHost`/`AssertDialAllowed` 与 `CallToolOnce` 语义；`CallTool` 默认不再重放非只读（WP0.3）并改 doc 注释 |
| `validate.go` | `ValidateArgs` + `ValidationError`（fail-open，带 recover） | 保留；增补 `ProjectSchema`，作为语义目录投影/校验唯一实现（不新建 `schema.go`） |
| `schema_gate.go` | `RejectSchema`（fail-closed 准入，忽略 annotations） | 保留；准入层继续 fail-closed；**不与 `ValidateArgs` 合并** |
| `validator.go` | 连通性/工具可用性/schema/运行时健康（`CheckRuntimeHealth` 会 `tools/call`） | 保留 `Validate` 报告结构；`CheckRuntimeHealth` 改为只做 initialize+tools/list，并走共享 `Client`（WP1.7） |
| `response.go` | `StandardResponse`/`StandardError`/`NormalizeResponse`/`ToolCallContent` | 演进为统一结果归一化（不新建 `result.go`；旧导出保留兼容期） |
| `format.go` / `filter.go` | `FormatToolParameters`/`FormatListedTools`、`FilterTools` | 保留（展示/过滤共享工具函数） |
| `classify.go` | `ClassifyError`（字符串匹配）+ `Err*` 常量 | 保留常量；新增 typed error 后 `ClassifyError` 仅作兼容包装 |
| `validation_report.go` | `ValidationReport` 结构 | 保留；随 `validator.go` 改造，报告字段不变 |
| `types.go` | `ToolEntry`（含 `ReadOnly *bool`） | 保留；新类型（`CallOptions`/`ServerSpec`）放 `policy.go` 或新文件 |
| `doc.go` | 包注释称"包含 MCP 自动发现与本地客户端管理" | 修正为"共享 MCP 协议/传输/策略内核"（Phase 3） |
| `corelib/mcp_sse.go` | `ParseSSEMessageData`（`:67` 64KiB scanner 静默截断、`:29` `LimitReader` 256KiB 无标记） | 归并进 `transport_http.go` 的统一 SSE 事件解析（校验响应 id、去 64KiB 截断），旧导出保留为薄包装或标 Deprecated |

核心接口：

```go
type Transport interface {
    RoundTrip(ctx context.Context, req Request) (Response, error)
    Notify(ctx context.Context, note Notification) error
    Close() error
}
type CallOptions struct{ Replay ReplayPolicy } // ReplayNever（写/未知）| ReplayReadOnly
func Dial(ctx context.Context, cfg ServerConfig) (*Client, error)
func (c *Client) ListTools(ctx context.Context) ([]Tool, error)        // 自动游标分页 + 上限
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any, opt CallOptions) (ToolResult, error)
```

安全策略唯一入口：

```go
type ServerSpec struct {
    Endpoint string; Transport string; Headers map[string]string; Auth AuthSpec
    Command string; Args []string; Env map[string]string; Dir string
}
type Policy interface {
    ValidateServer(spec ServerSpec, origin Origin) error  // 注册/更新/导入/发现/探测统一前置
    ValidateSpawn(spec ServerSpec) error                  // argv/env key/spawn dir 黑名单
    ChildEnv(parent []string, overlay map[string]string) []string // 白名单 + 显式透传
}
```

### 3.1 迁移映射（旧 → 新）

| 现有实现 | 处置 | 保留的业务层 |
|---|---|---|
| `corelib/mcp/client.go` | 演进为 `Client` + `transport_http.go`；补守卫统一入口、通知、重放策略 | —— |
| `guiapp/app_nl_mcp.go` 的 HTTP 往返/会话/SSE | **删除**，改调 `mcp.Client` | `MCPRegistry` 健康状态、runtime sync 持久化、owner 隔离、工具缓存展示 |
| `guiapp/local_mcp_client.go` 的 JSON-RPC/读循环 | **删除**，改调 `transport_stdio`（代际管理进程） | `LocalMCPManager` 按需启动/失败记录/owner 分桶 |
| `corelib/agentservice/mcp.go` `localMCPClient`、`doRemoteMCPRoundTrip`、`ensureRemoteSession` | **删除**，复用 `corelib/mcp` | Principal/审批/多租户运行时表 |
| `tui/commands/mcp.go` 的 HTTP/stdio 代码、`discoverLocalMCPTools` | **删除**，改调 `corelib/mcp` | 命令参数与输出格式 |
| `corelib/plugin/adapter_mcp.go`（空壳）、`adapter_local_mcp.go` | 用 `corelib/mcp.Client` 实现；健康度来自真实连接/进程 watcher | 插件清单/生命周期接口 |
| `guiapp/codegraph_mcp.go`、`MaClawSrv/desktop_capability_stdio.go`（含 `desktopMCPStdioPy`）、`MaClawSrv/mcp_follow.go:256` | `codegraph` 改用 `transport_stdio`（若本质非 MCP 则改名去混淆）；Python 桥是**客户端**：保留容器内一次性执行或改常驻，但版本/分页/截断/错误语义须与 `corelib/mcp` 客户端一致并纳入 `mcptest` 一致性矩阵；`mcp_follow.go` 复用共享 client | 云桌面容器任务执行 |
| `hub/internal/httpapi/marketplace_handlers.go` `AdminMCPTestConnectionHandler` | 改用共享 `mcp.Client`/`ListToolEntries`（守卫/SSE/协议头/分页自动获得） | 管理端"测试连接"响应结构 |
| `guiapp/desktop_bot_capabilities.go`、`MaClawSrv/desktop_capability_install.go`/`desktop_capability.go`/`desktop_capability_market.go`、`corelib/botcapability/doc.go:464-515` | `cleanServer` 改调共享 `policy.ValidateRemoteEndpoint/ValidateLocalSpawn`（含 env 键黑名单）；`cap_install` 写账户级 MCP 走确认策略（见 WP2.8）；HTTP/stdio 执行保留受守卫 `mcp` 与 `desktopBashConfined` | 账户能力文档语义与 Hub 推送 |
| `tui/commands/plugin_marketplace.go:686-840` | 解析归共享 importer（保留插件根占位符展开与 `.codex-plugin/mcp.json` 回退）；安装写配置走共享 policy/服务，取消硬写 `AutoStart:true` | 插件清单/安装记录 |
| `guiapp/mcp_protocol.go`、`corelib/desktop/desktopmcp/server.go`（+ Hub `hub/internal/httpapi/desktop_mcp.go`、desktopd `desktopd/mcp.go:234`、`cmd/maclaw-desktop-mcp` 挂载） | 信封/鉴权/协议头/错误码/Origin/Host 校验抽到 `corelib/mcp/server`；两处实现与三处挂载只注册工具与调用实现；`desktopmcp` 补 Origin/Host 校验、8MiB `LimitReader` 改为可检测截断；保留 GUI 现有 loopback/LAN 绑定与 Origin 语义 | 各端工具语义与权限 |
| `MaClawSrv/http_mcp.go` | **不迁移**：是 agentservice 的 MCP CRUD REST API（不是 MCP 协议端点），继续走已加固的 `Service.CreateMCPServer` 等 | 管理 API 语义 |
| `guiapp/mcp_import.go`、前端解析器、`agentservice/mcp_import.go` | 解析器合并进 `corelib/mcp`（或 `corelib/mcp/import`）；前端只调后端 `ImportMCPServersFromJSON`；GUI 本地/远程创建复用 `agentservice.Service` 或新共享 manager | 市场 metadata 映射 |
| `corelib/mcp/validate.go`、`schema_gate.go`、`validator.go`、`response.go`/`classify.go`、`corelib/mcp_sse.go`、`mcp_integration.go:694-786`、`semantic_dynamic_provider.go`/`semantic_parameters.go` | 归并到 `validate.go`（投影+校验，保留 `ValidateArgs`）与 `response.go`（结果/错误归一）；`RejectSchema` 准入保持 fail-closed 独立；`validator.go` 探测只做 initialize+tools/list；`mcp_sse.go` 归并进 `transport_http.go`；保留白名单/保留字作为显式配置 | 语义目录字段准入策略 |

### 3.2 防复发共用门禁（新增 `scripts/check-mcp-core.mjs`，接入 prebuild/CI）

- 除 `corelib/mcp/`（含 `corelib/mcp/server/`）外，禁止新增 `"tools/list"`/`"tools/call"`/`"notifications/initialized"` 字面量或自写 SSE 解析。
- 除 `transport_stdio.go` 外，禁止 MCP 代码直接 `exec.Command` 拉起用户配置命令；除 `transport_http.go` 外禁止在 MCP 代码中构造裸 `&http.Client`（含 `http.DefaultClient` 直连 MCP 端点）。
- **实测审计基线（本轮）**：全仓非测试 Go 文件中含 `"jsonrpc"` 的共 22 个文件——MCP 待迁移/收敛 14 个（`corelib/mcp/client.go`、`corelib/mcp_sse.go`、`corelib/agentservice/{mcp,mcp_integration}.go`、`guiapp/{app_nl_mcp,local_mcp_client,mcp_stdio,mcp_protocol,codegraph_mcp}.go`、`corelib/plugin/adapter_local_mcp.go`、`tui/commands/mcp.go`、`corelib/desktop/desktopmcp/server.go`、`MaClawSrv/desktop_capability_stdio.go`、`hub/internal/httpapi/marketplace_handlers.go`）；非 MCP 白名单 8 个：ACP 5（`corelib/acpagent/{jsonrpc,client,transport}.go`、`guiapp/acp_local_targets.go`、`guiapp/local_relay_acp_permission.go`）、CUA 2（`corelib/cua/{runtime,dispatch}.go`）、third_party 1（`third_party/wails3/pkg/application/mcp_protocol_enabled.go`，脚本按目录排除）。
- 完成后标准：`git grep -n '"jsonrpc"' -- '*.go' ':!*_test.go'` 仅剩 `corelib/mcp/**` 与 ACP/CUA 白名单；服务端文件（`guiapp/mcp_protocol.go`、`desktopmcp/server.go`、`MaClawSrv` 的 Python 串、Hub 管理端 handler）迁移后应不再命中字面量（调用共享 codec/常量）。
- 脚本排除 `third_party/`、`*_test.go`、`node_modules/`、`vendor/`、dot 目录（与 `write_path_policy_test.go` 同规则），并给违规行打印文件:行号与修复建议。

---

## 4. 改进后的实施计划（工作包）

基线测试命令（每个 WP 完成都要跑）：
`go test ./corelib/mcp/ -count=1`；`go test ./corelib/agentservice/ -run MCP -count=1`；`go test ./guiapp/ -run 'MCP|Mcp' -count=1 -timeout 20m`。

### Phase 0 — P0 止血（约 3.5–5 人日，可独立上线）

| WP | 工作 | 修改文件 | 依赖 | 工作量 | 验收 |
|---|---|---|---|---|---|
| 0.1 | GUI 远程栈接入现有导出守卫：`NewMCPRegistry` 用 `mcp.NewPrivateHTTPClient(30s)`（默认 `PublicNetworkOnly=false` 下仍允许 loopback/RFC1918，**不得一刀切拒绝 `127.0.0.1`**，否则现有 httptest 上游测试全挂）；`RegisterMCPServer/UpdateMCPServer/ImportMCPServersFromJSON/importRemoteMCPServer` 前置 `mcp.IsAlwaysBlockedMCPHost`（纯语法）+ `mcp.AssertDialAllowed`（DNS）；导入后的 `warmImportedRemoteMCPServers`（`mcp_import.go:304-319`）经同一 client 自动受保护。**不新增不存在的 `mcp.ValidateEndpoint` 名** | `guiapp/app_nl_mcp.go:228,291-400,1454-1490`、`guiapp/mcp_import.go:255-345` | 无 | 0.5–1d | 新测试：`169.254.169.254`/`100.100.100.200`/`metadata.google.internal` 与解析到链路本地的域名被拒且不落盘；返回 307→metadata 的 stub 被拒；`http://127.0.0.1:<httptest>` 远程导入仍成功（`TestImportMCPServersStartsRemoteToolSyncInBackground` 保持通过）；`go test ./guiapp -run MCP` 通过 |
| 0.2 | GUI 导入/本地注册统一策略（v7 扩面）：① 后端导入**不调用 `SyncLocalMCPServers()`**，且不信任 JSON 的 `auto_start`（落库强制 `AutoStart=false`；是否在解析器里直接丢弃需定夺——若丢弃则两条 parse 测试都要改）；② 启动层修复（P1-8，需产品确认）：`autoStartLocalMCPServers` 只启动 `AutoStart=true` 项，否则别的 AutoStart 服务会连带把导入项拉起；③ `RegisterLocalMCPServer/UpdateLocalMCPServer/RegisterLocal/UpdateLocal` 改调从 agentservice 迁出的共享校验（`validateMCPCommandArgs/validateMCPEnv/untrustedLocalMCPSpawnDirs`，先置入 `corelib/mcp/policy.go` 并让 agentservice 也改调它），`RegisterLocal` 落库强制 `AutoStart=false`；④ `import_mcp_servers` 从模型可见目录移除，或增加显式用户确认；⑤ **前端本地「导入 JSON」改调后端统一导入器**（或逐条走后端导入绑定），导入后不得调用 `reloadAndSync()`；`reloadAndSync` 中隐式的 `SyncLocalMCPServers()` 改为显式“重试/应用运行时”动作，或只 reconcile 被操作项，避免新建/编辑/删除/禁用切换（`MCPManagementPanel.tsx:316,328,339,365`）连带启动其它 enabled 项 | `guiapp/mcp_import.go:46-138,205-280,451-470`、`guiapp/app_nl_mcp.go:1866-1908,2041-2065,2091-2107,2137`、`guiapp/frontend/src/components/remote/MCPManagementPanel.tsx:252-266,313-319,326-341,362-366,395-423`、`guiapp/app.go:2452-2465,3394`、`guiapp/local_mcp_manager.go:144-150`、`corelib/types.go:302`、`corelib/agentservice/mcp.go:762-955` → `corelib/mcp/policy.go`、`guiapp/tool_registry_builtin.go:175-181`、`corelib/tool/legacy_adapter_catalog.go:338` | 0.1 | 1–1.5d | 提示注入样例（`command:"cmd"`、设 `PATH/NODE_OPTIONS`、`auto_start:true`）经 **Wails 导入绑定与 UI 面板两条入口**导入后均不产生子进程；通过 UI 面板导入 JSON 后本地状态无新增 running 项（`GetLocalMCPServerStatuses`）；新建一条本地服务器不连带启动其它 enabled 项；**存在另一 `AutoStart=true` 服务时重启亦不拉起导入项**；导入后可手工启动；需有意更新 `app_nl_mcp_test.go` 的 `TestParseMCPImportConfigAutoLocalAndRemote`（`:837-873`，断言 `:856`）与 `TestToolImportMCPServersRegistersLocalConfig`（`:949-965`，断言 `:960`）；新增前端用例 `MCPManagementPanel*.test.tsx` 断言本地 JSON 导入不调用 `SyncLocalMCPServers`；`TestLocalMCPManagerSyncFromConfigStartsEnabledServersWithoutAutoStart`（`local_mcp_manager_test.go:16`）保留（manager 契约不变） |
| 0.3 | 副作用重放止血：`MaClawSrv/desktop_capability.go:133` 改 `mcp.CallToolOnce`；`corelib/mcp.CallTool` 默认不再重放非只读工具（新增 `CallToolReadOnlyReplay` 或选项），并改 `CallTool` 的 doc 注释（现注释明写 stale 会重放） | `MaClawSrv/desktop_capability.go`、`corelib/mcp/client.go:480-502`（全仓生产仅此一处调用 `mcp.CallTool`；`CallToolOnce` 已存在 `:486`，有 `call_once_test.go`） | 无 | 0.5d | 404 会话失效模拟下写工具只发送一次并返回"结果未知"；`go test ./corelib/mcp -run CallTool -count=1` 与 `call_once_test.go` 通过 |
| 0.4 | 同类安装/启动入口统一走共享策略：① `resolveMCPMarketCapability`（`mcp_market.go:185-217`）不再接受客户端自带 metadata 的直装：非 `hubcenter`/企业 hub 来源必须经可信市场解析；若产品确认支持 clawhub/github 直装，则直装项禁止携带 `command`/`env`/`AutoStart`；② 市场 stdio 安装调用 `validateMCPCommandArgs`/`validateMCPEnv`/`validateLocalMCPSpawnTarget`（与 Create/Update 同源），不再硬写 `AutoStart:true`，`StartMCPServer` 失败不得丢弃（要么拒绝落盘，要么回滚条目并返回错误）；③ 把 spawn 目标 + argv/env 校验收口到 `localMCPClient.Start` 单点，使 readiness `reconcileLocal`（`mcp_readiness.go:133`）、`StartMCPServer`（`mcp.go:459`）、按需 `mcp_integration.go:412` 共用，readiness 路径不得绕过；④ TUI 插件市场 `installMCPSpecs`（`tui/commands/plugin_marketplace.go:770-840`）本地项同策略、不再硬写 `AutoStart:true`，远程项补端点守卫；⑤ 账号级 `ImportDesktopBotMCP`（`guiapp/desktop_bot_capabilities.go:119-135`）与 `botcapability.cleanServer`（`corelib/botcapability/doc.go:464-515`）补 env 键黑名单并共用 `corelib/mcp/policy.go`（`cleanServer` 已用 `mcp.IsAlwaysBlockedMCPHost`，不重复造） | `corelib/agentservice/mcp_market.go:147-160,185-217`、`mcp.go:440-473,782-855,1167-1185,1459-1512`、`mcp_readiness.go:119-138`、`mcp_integration.go:395-433`、`tui/commands/plugin_marketplace.go:770-840,1060-1085`、`guiapp/desktop_bot_capabilities.go:119-135`、`corelib/botcapability/doc.go:464-515` | 0.2 的 policy.go | 1–1.5d | 新增测试：`source:"clawhub"` + 自带 `command/env(NODE_OPTIONS)` 的 install 被拒；`AutoStart:true` 且 command 指向 Temp 的条目不因 `EnsureReady` 被 spawn；`TestMCPMarketplaceSearchAndInstall`（hubcenter 本地 `npx` 安装与换传输重装）保持通过；`go test ./corelib/agentservice -run 'MCP|Readiness' -count=1`、`go test ./tui/... -run MCP`、`go test ./corelib/botcapability/` 通过 |
| 0.5 | 休眠发现代码处置：删除或加开关+策略+用户同意，禁止原样接线（`.mcp.json`/`.mcp/servers.json`/mDNS） | `guiapp/mcp_auto_discovery.go`、`project_scanner.go`、`mdns_scanner.go`、`app.go:1950,1983,1991` | 0.1/0.2 | 0.5d | 决定写入 ADR/注释；若保留则加单测证明未同意前不注册不探测 |

Phase 0 合计约 3.5–5 人日。**注意**：0.2 会改变"导入即启动"的既有行为（含 UI 面板导入与 `reloadAndSync` 隐式同步），0.4 会改变市场安装"安装即启动"的既有行为，均需同步更新 UI 提示与上面列出的测试。

### Phase 1 — 内核统一（主线，约 9–13 人日）

| WP | 工作 | 涉及/验收 |
|---|---|---|
| 1.1 HTTP 传输内核 | 在 `corelib/mcp` 落 `Transport`+`transport_http.go`：统一 SSE 事件解析（校验收到的响应 id、按事件处理通知、无 64KiB 截断）、版本协商上限含 2025-11-25 且校验返回值、`MCP-Protocol-Version`、`notifications/initialized` 错误检查、GET 通知流/DELETE 占位、守卫内置；`NewPrivateHTTPClient` 保留为适配 | `corelib/mcp/client.go`、`corelib/mcp_sse.go`；验收：`go test ./corelib/mcp -count=1` + 新增 SSE 多事件/大响应/错 id 测试 |
| 1.2 stdio 传输与策略内核 | `transport_stdio.go`：generation 防串代、pending map+读循环、stderr 环形缓冲、`ChildEnv` 白名单（只透传 PATH/PATHEXT/SystemRoot/代理证书变量 + entry.Env）、可配置调用超时（长任务不共用 30s）、优雅关闭后超时再树杀、`WorkingDir` 字段（空则用数据目录下专属目录）；`policy.go` 收编 `validateMCPRemoteEndpoint/validateMCPCommandArgs/validateMCPEnv/untrustedLocalMCPSpawnDirs` | `corelib/mcp/transport_stdio.go`、`policy.go`、`corelib/types.go`（新增兼容字段）；验收：子进程 env 不含父进程 API key 测试；并发 start/stop/race 测试 |
| 1.3 客户端会话内核 | `Client`：per-key singleflight、滑动 TTL、无 session 服务不重复 initialize、仅 404 刷新且写工具不重放、自动分页 `ListTools`、结果/错误归一（JSON-RPC error→ToolCallError、不计健康成功；structuredContent/resource/二进制摘要、显式截断标记） | `corelib/mcp/client.go`、`response.go`（不新建 `result.go`）；验收：会话并发/404/无状态/分页/大响应/JSON-RPC error 测试 |
| 1.4 迁移 `corelib/agentservice` | 删除 `localMCPClient`、`doRemoteMCPRoundTrip`、`ensureRemoteSession` 及自建会话表；改调 `mcp.Dial`；`startLocal` 幂等（singleflight/锁内检查） | `corelib/agentservice/mcp.go`、`mcp_integration.go`；验收：`go test ./corelib/agentservice -run MCP`；既有 MCP 测试全绿 |
| 1.5 迁移 `guiapp` | `MCPRegistry`/`LocalMCPClient` 改持 `*mcp.Client`；删 `doMCPRoundTrip*/ensureSession*` 与本地 JSON-RPC；`LocalMCPManager` 用同一 per-server 锁协调 sync/按需启动，`DiscoverTools` 传 ctx，停止后不再插回；GUI 本地/远程创建改调共享 `agentservice.Service` 或新共享 manager（含 policy），删除重复校验 | `guiapp/app_nl_mcp.go`、`local_mcp_client.go`、`local_mcp_manager.go`；验收：`go test ./guiapp -run 'MCP|Mcp' -timeout 20m`；race 覆盖 manager |
| 1.6 迁移其余宿主 | TUI（删 `discoverLocalMCPTools` 与自建 HTTP 探测）、插件适配器（远程实现真实 `MCPPluginAdapter`、本地换内核、失败不标 healthy）、`codegraph_mcp.go`/`desktop_capability_stdio.go`、`hub/internal/httpapi/marketplace_handlers.go:5994-6100` 的 `AdminMCPTestConnectionHandler` 改用 `mcp.Client`（同时消除 P1-9）、服务端抽 `corelib/mcp/server`（仅 2 处实现：GUI `/mcp` 与 `desktopmcp`；Hub/desktopd/`cmd/maclaw-desktop-mcp` 为挂载，统一 Origin/Host/版本/错误码）、`MaClawSrv` 的 `desktopMCPStdioPy` 作为客户端桥纳入 `mcptest` 一致性矩阵（或改常驻进程）、`MaClawSrv/http_mcp.go` 保持 REST CRUD 不动 | 验收：各包单测 + desktopmcp 补 Origin/Host 校验与截断错误测试 + 版本表一致测试 + Hub 测试连接对 metadata/SSE 服务行为正确 + Python 桥一致性用例 |
| 1.7 导入与管理统一 | 单一解析器（`mcpServers/mcp_servers/mcpservers/servers/mcp`、JSON5 注释/尾逗号、片段、混合 command/url、disabled/enabled、`${env:VAR}` 展开且缺失变量报错）；前端删自有解析、只调后端导入；TUI 插件解析归并（保留 `${CLAUDE_PLUGIN_ROOT}` 等占位符展开与 `.codex-plugin/mcp.json` 回退）；账号级 `ImportDesktopBotMCP` 同用共享解析器+预检；健康探测只做 initialize+tools/list（`Validator` 永不调 `tools/call`，并补 session/协议头），并行探测+每服务超时，工具缓存 TTL（与安装方案 P0-3 的 `mcpOpenLookupReady` TTL 是两件事，勿混改） | `corelib/mcp/import`（或 `policy.go` 旁）、`guiapp/mcp_import.go`、`MCPManagementPanel.tsx`、`MCPJsonImportParser.ts`、`tui/commands/plugin_marketplace.go`、`guiapp/desktop_bot_capabilities.go`、`corelib/mcp/validator.go`、`hubcenter/internal/httpapi/capability_market_handlers.go:815,1077`；验收：四端（GUI/agentservice/TUI/账号级）导入同一 config 结果一致、事务回滚、`${env}` 测试、validator 无 `tools/call` 断言；有意更新 `validator_health_test.go`（`:14-500`）、`validator_test.go:175+`、`validator_idempotency_test.go`、`validator_integration_test.go`、`validator_tool_availability_test.go` 中依赖 `tools/call` 的用例 |
| 1.8 共用门禁 | `scripts/check-mcp-core.mjs` 接入 prebuild/CI；清理残留 JSON-RPC 字面量 | 验收：脚本在引入违规样例时失败、当前树通过 |

**迁移顺序建议**：1.1/1.2/1.3（内核，可并行拆）→ 1.4（agentservice，作为首个消费者验证接口）→ 1.5（guiapp，最大消费者）→ 1.6 → 1.7 → 1.8。每个迁移点保留旧测试，改为经内核执行，不删契约测试。

### Phase 2 — 协议完备性、安全策略与体验（约 8–10 人日）

| WP | 工作 | 验收 |
|---|---|---|
| 2.1 OAuth 2.1 | 解析 `WWW-Authenticate`→RFC 9728 受保护资源元数据→授权码+PKCE/动态客户端注册；token 入凭据库（非明文 AppConfig），401 刷新一次；视图/日志脱敏，仅回 `has_secret` | mock OAuth 服务测试；密钥不回显测试 |
| 2.2 通知与长连接 | GET SSE 通知流、`Last-Event-ID` 重连、`tools/list_changed` 刷新工具缓存/语义目录、`notifications/progress` 上报、`notifications/cancelled` 与 ctx 联动 | 夹具服务通知→刷新断言 |
| 2.3 能力声明与可选能力 | initialize 声明 `roots` 等实际能力；resources/prompts 作为可选 list/read；sampling/elicitation 未支持时按规范返回 method not found | 协议一致性测试 |
| 2.4 模型侧暴露修复 | 非 ASCII 名可逆/稳定 hash；全局函数名冲突消解不整轮失败；schema 投影保留 enum/default/description 并在预算内截断（截断告知模型）；保留字参数不再整工具隔离；**保留** `invoke_mcp_*` legacy 适配命名（`corelib/tool/tool_category.go:9,40` 与 `mcp_integration_test.go:213` 等多处测试依赖，`call_mcp_tool` 等未迁移路径仍在，淘汰另立迁移，不在本轮删） | 新增命名/冲突/投影/保留字回归测试 |
| 2.5 信任与确认 | `readOnlyHint` 默认不再免 receipt，仅用户显式信任后降级；提供"写工具逐次确认"可选开关（默认保持现状但 UI 明示），复用既有 `require_confirmation` 路由约束（见安装方案 P2，`semantic_planner.go:1727`，勿造新机制；该方案 P2 未实施，本项只加开关与明示）；导入/市场/发现统一策略 | 策略单测 + 设置面板测试 |
| 2.6 多端补齐 | Mobile PUT 保留服务端已有 secret/headers（或改 PATCH），健康走真实探测；TUI 增编辑/启停/导入/env/header；插件远程可用 | 各端单测 |
| 2.7 观测与诊断 | 本地 stderr 环形日志、最近错误分类、延迟、会话状态进 GUI 诊断/健康面板；统一 redactor | UI 快照/单测 |
| 2.8 模型可写 MCP 安装面统一确认 | 把三处模型可触达的"写 MCP 配置"统一到同一确认/权限策略：GUI `import_mcp_servers`（WP0.2 已移除或加确认）、MaClawSrv `cap_install`（`desktop_capability_install.go:239-350`，账户级、影响所有 bot、同回合可用）、TUI 插件安装（用户动作可保留，但需明示将写入的 MCP）；`cap_mcp` 只读/调用保留 | 提示注入样例单测：单轮内未经确认不能把 MCP 写入账户级文档并在同回合执行；已确认后行为与现状一致 |

### Phase 3 — 测试体系与收口（约 3–5 人日，可与 Phase 2 并行）

- `corelib/mcp/mcptest` 参考服务夹具（无状态/有状态/分页/SSE/大响应/401/通知/恶意 schema）。
- 一致性矩阵：同一用例分别跑 GUI 本地/远程、agentservice、TUI、插件、MaClawSrv，断言行为一致。
- Fuzz：SSE 解析、JSON-RPC 信封、schema 投影；`go test -race` 覆盖 `LocalMCPManager` 并发 sync/按需/StopAll。
- 安全回归：导入 RCE、重定向到 metadata、大响应截断、JSON-RPC error 计健康成功、readOnly 谎报、密钥回显、desktopmcp Origin/Host。
- 文档：修正 `corelib/mcp/client.go:72-81`（注释写 "true or unset"，实际 `:109` 默认 false）与 `corelib/mcp/doc.go:1` 包注释；`docs/desktop-mcp.md` 的 Cursor 示例不改（`${env}` 由客户端展开），改为在 MaClaw 导入 UI/文档注明共享导入器对 `${env:VAR}` 的支持范围；`.kiro/specs/mcp-service-enhancement` 标注 superseded（不按它恢复 `call_mcp_tool`/`list_mcp_tools` 模型入口）；补 MCP 接入安全模型页，并交叉引用 `docs/design/mcp-install-runnable-plan-zh.md` 的未实施项（P0-3/P0-4/P1-1/P1-2/P2）。；v7 增补：修正 `docs/agent-security-pentest-2026-09-08.md:667`（§10.3 P0-1 状态补注 P1-10/P1-11 残余缺口，不再声称“注册时不再 spawn/启动前拒绝 temp”已全覆盖）、`docs/agent-security-mechanism.md:375`（按 Create/Update 校验 + 注册不 spawn + 显式 Start + denylist 现状改写，并标注 P1-10/P1-11）、`docs/capability-market-design-zh.md:133,476-483`（安装前校验/health check 与 `${secret:name}` 占位符当前未实现：在 WP1.7 实现占位符展开，或在设计文档标注未实现与过渡方案）。

### 依赖关系

```
Phase 0（0.1/0.2/0.3/0.4/0.5，可独立发版）
Phase 1: 1.1+1.2+1.3 ──▶ 1.4 ──▶ 1.5 ──▶ 1.6 ──▶ 1.7 ──▶ 1.8
Phase 1 完成后 ──▶ Phase 2（2.1 可与 1.6 并行）──▶ Phase 3（安全回归/矩阵随各 WP 持续补齐）
```

---

## 5. 风险、兼容与回滚

- **行为变化**：导入不再自动启动本地进程、legacy 导出工具收敛、写调用默认不可重放——需发布说明与 UI 提示；相关既有测试有意更新（见 WP0.2）。
- **协议版本**：提升协商上限到 2025-11-25 时保留旧版回退；服务端返回未知版本必须报错而非当成功。
- **配置兼容**：不改 `AppConfig` 既有字段语义；新增字段（`WorkingDir`、`trusted_read_only`、OAuth token 引用）缺省安全值。
- **密钥迁移**：明文→凭据库需一次性迁移 + 回退读取，启动不能丢密钥；视图先做脱敏（只回 `has_secret`）再迁移存储。
- **最小环境**：本地子进程白名单需覆盖代理/证书常见变量，或允许显式配置，避免破坏已有 MCP。
- **AutoStart/重启**：只让导入不调 `SyncLocalMCPServers` 还不够；P1-8 的"任一 AutoStart 触发全部 enabled 启动"必须在启动层修掉，否则重启后被拉起；修启动层时保留 `local_mcp_manager.go` 的"同步即启动全部 enabled"契约和 `TestLocalMCPManagerSyncFromConfigStartsEnabledServersWithoutAutoStart`。
- **守卫兼容**：WP0.1 不得把 loopback/RFC1918 一刀切拒掉（默认 `PublicNetworkOnly=false` 是受支持部署），否则现有 guiapp httptest 测试失败；always-blocked 只覆盖元数据/链路本地/CGNAT/IPv6 ULA。
- **跨方案一致**：`docs/design/mcp-install-runnable-plan-zh.md` 的 R10（撤销默认 AutoStart=true）、已实施的 P0-1a/2 语义与未实施的 P0-3/P0-4/P1-1/P1-2/P2 是本计划的前置约束；本计划不重复实现它们，Phase 2.5 复用 `require_confirmation`，不删除仍被依赖的 `invoke_mcp_*`。
- **Hub 管理端 SSRF**：`AdminMCPTestConnectionHandler` 是 Hub 服务端网络位置（带云凭据），P1-9 的修复优先级不低于其他 P1；迁移到 `mcp.Client` 时保持管理端响应结构以兼容现有前端。
- **账号级链路定级**：P2-5 的执行端（容器 + 受守卫 HTTP）已比 GUI 本地 spawn 安全，不要按 P0 处理；但 `cap_install` 的模型可写 + 无确认必须在 WP2.8 收口，不能因"有容器隔离"跳过。
- **门禁误报与占位符**：`check-mcp-core` 白名单必须含 ACP/CUA 类别（本轮实测 8 个非 MCP 文件），否则 CI 必红；共享导入器必须保留 TUI 插件已有的 `${CLAUDE_PLUGIN_ROOT}` 等占位符展开，否则插件安装回归。
- **抽取范围别扩大**：服务端协议实现只有 GUI `/mcp` 与 `desktopmcp` 两处（3 处挂载）；`MaClawSrv/http_mcp.go` 是 REST CRUD，`MaClawSrv` 的 Python 脚本是客户端桥，不要把二者当服务端协议实现改造。
- **入站语义保持**：GUI `/mcp` 的 loopback 默认绑定、LAN opt-in、Origin 白名单与常量时间 token 比较已正确，抽 `corelib/mcp/server` 时不得改变这些安全语义；`desktopmcp` 缺的是 Origin/Host 校验与可检测截断。
- **市场安装修复保持合法来源可用，但别把来源当内容可信**：`resolveMCPMarketCapability` 收紧“客户端自带 metadata”时，`source=hubcenter`/企业 hub 的解析路径与 `TestMCPMarketplaceSearchAndInstall`（含 hubcenter 本地 `npx` 安装与换传输重装）必须保持通过；不要用“来源不在白名单即拒”一刀切（`clawhub`/`github` 是否支持直装需产品确认，见 WP0.4 ①）。但 `docs/capability-market-design-zh.md:503-515` 明确 HubCenter 允许社区上传与未验证 MCP：来源只保证“字段未被客户端篡改”，**命令/args/env 仍必须过本地条目策略**。
- **P0-2 修复别只改后端导入器**：桌面 UI 的「导入 JSON」由前端逐条 `RegisterLocalMCPServer` 后 `reloadAndSync() → SyncLocalMCPServers()` 拉起进程（`MCPManagementPanel.tsx:395-423,252-266,316,328,339,365`），不经过 `ImportMCPServersFromJSON`；`reloadAndSync` 还会在每次本地 CRUD 后触发全量 sync。只修 `guiapp/mcp_import.go` 不能止血（见 WP0.2 ⑤）。
- **守卫收口到单点**：spawn 目标与 argv/env 校验应落在统一 spawn 入口（`localMCPClient.Start` → 将来的 `transport_stdio`），而不是在 `StartMCPServer`/`reconcileLocal`/`mcp_integration` 各写一遍；但必须保留 `MACLAW_MCP_SPAWN_TRUST_DIRS` 测试钩子（`go test` 二进制位于 Temp）与 `GO_WANT_HELPER_PROCESS` 自举，否则 agentservice MCP 测试大面积失败。
- **不做的事项**：不恢复 `call_mcp_tool` 开放网关到模型面（`legacyDynamicGatewayNames` 封锁正确）；不翻转 `PublicNetworkOnly` 默认（私网 localhost MCP 是受支持部署）；不为迁移删契约测试；不移除仍被测试依赖的 `invoke_mcp_*` legacy 命名；不改 `docs/desktop-mcp.md` 的 Cursor 示例。

---

## 6. 附录：本次复核范围与验证方式

- 复核文件：`corelib/mcp/*`、`corelib/mcp_sse.go`、`corelib/agentservice/mcp.go`/`mcp_integration.go`/`mcp_import.go`/`mcp_market.go`/`mcp_readiness.go`/`shared_tool_surface.go`、`corelib/tool/legacy_adapter_catalog.go`/`legacy_adapter_plan.go`/`semantic_dynamic_provider.go`/`semantic_model_name.go`/`semantic_renderer.go`、`corelib/agent/tool_register_core.go`、`corelib/plugin/*mcp*.go`、`corelib/desktop/desktopmcp/server.go`、`guiapp/app_nl_mcp.go`/`local_mcp_manager.go`/`local_mcp_client.go`/`mcp_import.go`/`mcp_auto_discovery.go`/`project_scanner.go`/`mdns_scanner.go`/`mcp_protocol.go`/`mcp_host.go`/`mcp_stdio.go`/`mcp_server_write_confirm.go`/`tool_builder.go`/`tool_registry_builtin.go`/`legacy_adapter_catalog_surface.go`/`im_tool_definitions.go`/`im_agent_loop_tools.go`、`tui/commands/mcp.go`、`MaClawSrv/desktop_capability*.go`/`http_mcp.go`/`mcp_follow.go`、`hub/internal/httpapi/mobile_mcp*.go`/`desktop_mcp.go`、`hubcenter/internal/httpapi/capability_market_handlers.go`、`docs/desktop-mcp.md`、`.kiro/specs/mcp-*`。
- 第二轮复核新增：`guiapp/app.go:2452-2465,3394`、`guiapp/local_mcp_manager.go:55-260`、`guiapp/mcp_import.go:33-345`、`guiapp/app_nl_mcp.go:225-365,2038-2148`、`guiapp/app_nl_mcp_test.go:810-1070`、`guiapp/local_mcp_manager_test.go:16-70,455-540`、`guiapp/mcp_health_observation_test.go:205-275`、`corelib/types.go:264-306`、`corelib/tool/tool_category.go`、`corelib/mcp/client.go:1-160,360-520,760-960`、`corelib/mcp/{validate,schema_gate,response,format,filter,classify,validation_report,doc}.go`、`docs/desktop-mcp.md`、`docs/design/mcp-install-runnable-plan-zh.md`、`.kiro/specs/mcp-service-enhancement/*`、`.kiro/specs/mcp-marketplace-tab/*`。
- 第三轮复核新增：`hub/internal/httpapi/marketplace_handlers.go:5985-6100`、`hub/internal/httpapi/router.go:1725`、`hub/internal/httpapi/desktop_capability_handler.go`、`hub/internal/botmgmt/capabilities.go:25-43`、`tui/commands/plugin_marketplace.go:686-840,1025-1090`、`corelib/botcapability/doc.go:440-560`、`guiapp/desktop_bot_capabilities.go:1-260`、`MaClawSrv/desktop_capability_install.go:177-360`、`MaClawSrv/desktop_capability.go:85-180`、`MaClawSrv/desktop_capability_market.go:170-260`、`MaClawSrv/desktop_capability_stdio.go:1-110,270-630`、`MaClawSrv/mcp_follow.go:250-320`、`guiapp/frontend/src/components/pages/{MCPPage,MCPServerPanel}.tsx`、`corelib/cua/{runtime,dispatch}.go`、`corelib/acpagent/*`、全仓 `"jsonrpc"` 非测试 Go 文件审计（22 个）；第四轮：`guiapp/mcp_host.go`、`guiapp/mcp_protocol.go:1-190,1044-1090`、`guiapp/mcp_stdio.go`、`desktopd/mcp.go`、`hub/internal/httpapi/desktop_mcp.go`、`corelib/desktop/desktopmcp/server.go:1-200`、`cmd/maclaw-desktop-mcp/main.go`、`MaClawSrv/desktop_capability_stdio.go:460-630`、`MaClawSrv/http_mcp.go`。
- 第五轮复核新增（v6）：`corelib/agentservice/mcp.go:193-300,440-473,749-855,902-946,1167-1185,1427-1519`、`corelib/agentservice/mcp_market.go:81-217`、`corelib/agentservice/mcp_readiness.go:74-176`、`corelib/agentservice/mcp_integration.go:135-235,395-440`、`corelib/capability_market.go:10-14,126-139`、`MaClawSrv/http_mcp.go:35-46`、`MaClawSrv/http_test.go:9108-9217`。
- 第六轮复核新增（v7）：`guiapp/frontend/src/components/remote/MCPManagementPanel.tsx:232-276,313-366,395-429,1085-1141`、`guiapp/frontend/src/components/remote/MCPManagementTypes.ts`、`guiapp/app_nl_mcp.go:1454-1510,1866-1911,2041-2107`、`corelib/agentservice/mcp_import.go:1-614`、`docs/agent-security-pentest-2026-09-08.md:592-700`、`docs/agent-security-mechanism.md:373-376`、`docs/capability-market-design-zh.md:120-150,397-460,470-560`、`docs/mbot-local-access-review-plan-zh.md:43-49,106-117`。
- 运行基线：`go test ./corelib/mcp/ -count=1` 通过（38.8s，v5 轮重跑）；`go test ./corelib/agentservice -run 'MCP|Readiness' -count=1` 通过（10.976s，v6 轮重跑）。未执行端到端模型触发实验（WP0.2 前建议补一次提示注入样例验证）。
- v7 及以前为只读评审与文档修订；仓库内既有的前端未提交改动与本评审无关，未触碰。v8 起（2026-12-19）按本计划开始实施，实施记录见 §7。
---

## 7. v8 实施记录（2026-12-19）

### 7.1 已完成并落到代码的工作包

| WP | 实施结果 | 主要文件 |
|---|---|---|
| 0.1 | GUI 远程栈统一受守卫：`NewMCPRegistry` 使用 `mcp.NewPrivateHTTPClient(30s)`（默认 `PublicNetworkOnly=false`，loopback/RFC1918 仍允许）；`register/Update/importRemoteMCPServer/RegisterAutoDiscovered` 前置 `mcp.ValidateRemoteEndpoint`（语法级 + always-blocked host），注册/导入被拒时不落盘；导入后的后台 warm 走同一 client。**偏离**：注册期不做 DNS `AssertDialAllowed`，由拨号/重定向层强制 | `corelib/mcp/policy.go`、`guiapp/app_nl_mcp.go`、`guiapp/mcp_import.go`、`corelib/mcp/client.go`（`NewPrivateHTTPClient`） |
| 0.2 | ① 后端导入删除 `SyncLocalMCPServers()`，`parseMCPImportConfig` 忽略 JSON `auto_start` 并固定 false；② `autoStartLocalMCPServers` 改为逐项只启动 `AutoStart=true` 且未禁用/未被 durable 门拦截的条目（`startSharedClient`），保留 `LocalMCPManager.SyncFromConfig` “同步即启动全部 enabled”契约与对应测试；③ `RegisterLocal/UpdateLocal/RegisterLocalMCPServer/UpdateLocalMCPServer` 复用共享策略，`RegisterLocal` 强制 `AutoStart=false`；禁用切换只停止该进程、启用切换只启动该进程（不触发全量 sync）；④ **未执行**（见 v8 说明 3）；⑤ 前端本地 JSON 导入改 `auto_start:false` 并只重载状态，移除 `reloadAndSync` 中隐式 `SyncLocalMCPServers`；删除表单新建时不再暴露无效的 AutoStart 勾选 | `guiapp/mcp_import.go`、`guiapp/app_nl_mcp.go`、`guiapp/app.go`、`guiapp/local_mcp_client.go`、`guiapp/frontend/src/components/remote/MCPManagementPanel.tsx` |
| 0.3 | `mcp.CallTool` 默认不重放（stale 会话返回 outcome unknown），新增 `CallToolReadOnlyReplay`；`MaClawSrv/desktop_capability.go` HTTP 调用改 `CallToolOnce`；修正 `client.go` 的 `PublicNetworkOnly` 过时注释 | `corelib/mcp/client.go`、`MaClawSrv/desktop_capability.go` |
| 0.4 | ① `resolveMCPMarketCapability` 拒绝客户端自带 metadata：非 HubCenter 项只有经配置的 Hub 重新取回才接受，否则报 “must be resolved from … trusted market”；② `InstallMCPMarketCapability` 本地分支过 `ValidateCommandSyntax/Args/Env`，`AutoStart:false`，删除安装即 `StartMCPServer`（不再丢弃错误）；`mcpMarketEndpointFromItem` 本地分支同校验；③ spawn 目标 + argv/env 复验收口到 agentservice `localMCPClient.Start` 与 guiapp `LocalMCPClient.tryStart`（单点，覆盖 readiness reconcile/按需/手工启动；策略拒绝不进入重试等待）；④ TUI `installMCPSpecs` / 预检统一策略（远程端点+本地 command/args/env），不再硬写 `AutoStart:true`；⑤ `botcapability.cleanServer/cleanEnv` 复用策略（含 `ImportDesktopBotMCP` 的 `cleanMCPServers` 链路） | `corelib/agentservice/mcp_market.go`、`corelib/agentservice/mcp.go`、`tui/commands/plugin_marketplace.go`、`corelib/botcapability/doc.go`、`guiapp/desktop_bot_capabilities.go`（经 cleanMCPServers） |
| 0.5 | 休眠发现代码保留但加显式同意开关：默认 `MACLAW_MCP_AUTO_DISCOVERY` 未开启时 `ensureMCPAutoDiscovery/ensureMDNSScanner` 不运行、`MCPAutoDiscovery.registerServer` 不注册、`MDNSScanner.scanAndReport` 不发 mDNS 探测；`ProjectScanner`/`RegisterAutoDiscovered` 增加端点策略校验；新增“未同意不注册”单测 | `guiapp/app.go`、`guiapp/mcp_auto_discovery.go`、`guiapp/mdns_scanner.go`、`guiapp/project_scanner.go`、`guiapp/app_nl_mcp.go` |
| Phase 3 文档 | 修正 `docs/agent-security-pentest-2026-09-08.md` P0-1 状态补注、`docs/agent-security-mechanism.md` §6.4 MCP 现状与残余、`docs/capability-market-design-zh.md` 安装校验/`${secret:name}` 未实现标注/HubCenter 社区 MCP 内容不可信标注；更新 `corelib/mcp/doc.go` 包注释 | 对应文档与 `corelib/mcp/doc.go` |

### 7.2 新增测试

- `corelib/mcp/policy_test.go`：端点 always-blocked/协议校验、env 黑名单与非法键、command 临时目录/控制字符、运行中测试二进制豁免。
- `corelib/mcp/call_once_test.go`：`CallTool` 默认不重放且不重新 initialize；`CallToolReadOnlyReplay` 最多重放一次。
- `corelib/agentservice/mcp_market_policy_test.go`：客户端自带 clawhub metadata 被拒且不落盘；HubCenter 安装校验 env/临时目录、`AutoStart=false`、不 spawn。
- `guiapp/mcp_import_policy_test.go`：导入忽略 `auto_start` 且不创建 manager/spawn；本地注册拒绝 NODE_OPTIONS/临时目录/换行参数并强制 AutoStart=false；远程注册/导入拒绝 metadata 端点且保留 loopback；启动层只启动显式 AutoStart（不连带 non-AutoStart 项）；未同意时休眠发现不注册。
- `guiapp/frontend/src/components/remote/__tests__/MCPManagementPanelMarketplace.test.tsx`：本地 JSON 导入提交 `auto_start:false` 且不调用 `SyncLocalMCPServers`（本文件 15 项通过）。

### 7.3 验证结果（本轮）

- `go test ./corelib/mcp/ -count=1` 通过（39.3s）；新增 policy/CallTool 用例通过。
- `go test ./corelib/botcapability/ -count=1` 通过。
- `go test ./corelib/agentservice -run 'MCP|Readiness' -count=1` 通过；新增市场策略测试通过。
- `go test ./MaClawSrv -run 'TestMCPMarketplaceSearchAndInstall' -count=1` 通过；`go build ./tui/... ./MaClawSrv/` 通过。
- `guiapp/frontend` 中 `MCPManagementPanelMarketplace.test.tsx` 15 项通过。
- `go test ./guiapp` 相关用例在最终复跑时被并行会话正在编辑的 `hub/internal/store/sqlite` 编译错误（`p.batch undefined`）阻断，待该并行改动收敛后复跑；`corelib/pptx` 的同类瞬时阻断在复跑时已恢复。

### 7.4 尚未实施（后续批次）

1. **Phase 1（内核统一）**：`corelib/mcp` 的 `Transport`/`transport_http.go`/`transport_stdio.go`、`Client` 会话内核重构、agentservice/guiapp/TUI/插件/Hub 管理端/服务端 server 包迁移、共享导入器（含 `${env:VAR}`、`${secret:...}`）、`Validator` 去掉 `tools/call`、`scripts/check-mcp-core.mjs` 门禁（WP1.1–1.8）。
2. **Phase 2**：OAuth 2.1（WP2.1）、GET SSE 通知流/重连/进度/取消（WP2.2）、能力声明与可选能力（WP2.3）、模型侧暴露修复（WP2.4）、`readOnlyHint` 默认不免 receipt 与写工具逐次确认开关（WP2.5）、多端补齐（WP2.6）、观测诊断（WP2.7）。
3. **WP2.8 / WP0.2 ④**：模型可写 MCP 安装面（GUI `import_mcp_servers`、MaClawSrv `cap_install`）统一真实用户确认；当前 `import_mcp_servers` 只落库不拉起。
4. **Phase 3 剩余**：`corelib/mcp/mcptest` 夹具、一致性矩阵、fuzz/race 回归、`.kiro/specs/mcp-service-enhancement` superseded 标注与 MCP 接入安全模型页。

