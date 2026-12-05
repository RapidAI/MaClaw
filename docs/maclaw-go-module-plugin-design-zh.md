# MaClaw 插件机制：安装后自动编译的 Go 源码插件

| 项 | 值 |
| --- | --- |
| 文档标题 | MaClaw 插件机制（`go_module` sidecar） |
| 作者 | MaClaw design |
| 日期 | 2026-12-01 |
| 状态 | Draft，待用户确认后再开发 |
| 范围 | 桌面安装与运行、窄 SDK、两档权限、管理页、HubCenter 能力目录与审核队列、公开编写说明、内置开发专家、测试沙箱 |
| 不在本文 | 不写实现代码。本文确认前不开工 |

## Overview

MaClaw 今天有一套**未接入生产启动路径**的能力插件库（`corelib/plugin`），以及三套已经在桌面里跑起来的扩展：技能（`SkillExecutor`）、连接器 / MCP（`LocalMCPManager` + 远程 MCP registry）、语义路由目录（`DynamicSemanticCatalog`）。用户要的是第四种、独立的扩展：**用 Go 源码分发，装到这台电脑上之后自动编译，然后作为本机 sidecar 进程提供工具**。

本文把这种插件定成新类型 `go_module`。安装目录里保留源码和 `plugin.yaml`；宿主只在安装和升级时编译，产物先写到临时文件，成功并记下二进制哈希之后才换成 `bin/plugin.exe`（非 Windows 为 `bin/plugin`）。源码哈希覆盖安装根里除拒绝名单和宿主记录以外的每个文件；与已记录的二进制哈希一致时，下次启动**不再编译**。宿主用一条窄的 stdio 协议拉起该进程，协议族与 `local_mcp` 相同（每插件一个子进程、stdio、超时、进程树杀死），但**不是** MCP JSON-RPC，也**不是** Go 的 `plugin.Open`。同一条连接按消息 `id` 复用，健康检查不会把正在执行的工具调用当成失败。插件只能依赖窄 SDK，编译不走网络。工具要等宿主发布契约之后才进入语义目录，不写入 `tool.Registry`。权限分基础和高级两档。基础是注册工具、准入成功之后的观察者 hook，以及可选预览界面。高级是具名授权：追加一段系统提示、在宿主已经允许之后否决调用、改写参数、改写结果、会话开头注入短文，以及让编程回合选用本插件的工具。没有对应授权时仍只观察，不能改结果。宿主已经拒绝的调用，插件看不见，也不能翻成允许。不能替换 agent loop、模型路由、会话存储、沙箱或 owner-turn 窗口。GUI 在左侧「扩展」飞出菜单里增加「插件」，打开独立管理页。用户自己提供的安装来源仍是本地目录、git、zip；这条本地通道由这台电脑上的人在信任对话框里接受风险，可以授予声明的高级权限。公开能力市场把插件做成可购买商品。已登录的 `GET /api/v1/plugins` 返回每一条 `visible=1` 的目录行：免费、已经购买、以及尚未购买的 `paid` / `subscription` / `freemium`。每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`，不带 `package_zip`。下载仍只对可见免费行或有效购买返回字节。`owned` 为假且 `pricing` 不是 `free` 时才画「购买」。未登录的 GET 仍只返回免费行。桌面插件页调用已登录的列表。购买不是发现调用。已经拥有或免费的行，「从目录安装」拿到已签名源码 zip。交付不是 git URL。用户提交进 HubCenter 审核队列；管理员上架时冻结批准的高级权限，桌面不再问一次。HubCenter 管理台「能力目录」增加分类 `plugin`，保存目录元数据、提交队列和这只 zip，**不在中心编译**。目录行没有 `pending` / `listed` / `rejected`。桌面会话没有管理台 cookie，不调用管理员路由。内置「插件开发专家」的说明不是靠把会话判成工作台注入的。`isPureCodingWorkbenchSession` 返回真只是会话检查。编程回合开始之前，用 `expertTaskSessionUserID` 和非空的 `liveLocalCodingExecDir` 调用 `rearmStickyLocalCodingEnvironment`，使 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 都写在这个用户 id 上，然后 `consumePendingTemplateSubAgentExecution` 才进入 `runCodingTemplateSubAgent`。空的工作根不是开始。这条臂不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。

## Background & Motivation

### 现有能力插件库做了什么、没做什么

`corelib/plugin` 已经定义统一接口和五种类型（`corelib/plugin/types.go`）：

| 类型常量 | 值 | 今天的实际行为 |
| --- | --- | --- |
| `PluginTypeMCP` | `mcp` | `NewMCPPluginAdapter` |
| `PluginTypeLocalMCP` | `local_mcp` | `LocalMCPPluginAdapter`：`exec.Command` + MCP JSON-RPC stdio |
| `PluginTypeNLSkill` | `nlskill` | 适配器 |
| `PluginTypeScript` | `script` | 适配器 |
| `PluginTypeNative` | `native` | `CreateAdapter` 返回 nil，注释写明「registered via EntryPointProvider」 |

`Plugin` 接口（`corelib/plugin/plugin.go`）是 `Manifest` / `Init` / `Start` / `Stop` / `Tools` / `Health`。可选 `HookProvider`、`CLIProvider`。`HookDefinition.Event` 注释列举了 `pre_tool_call`、`post_tool_call`、`on_message`，但全仓库除定义和 `LoadAndStart` 里的 `log.Printf` 外**没有分发**。

发现顺序在 `DiscoveryManager.DiscoverAll`（`corelib/plugin/discovery.go`）：项目 `.maclaw/plugins/` > 用户 `MaclawBaseDir()/plugins`（即 `~/.maclaw/plugins/`）> `EntryPointProvider`。`RegisterEntryPoint` 只有测试调用，**没有生产注册者**。

`plugin.Bootstrap`（`corelib/plugin/bootstrap.go`）会发现、`LoadAndStart`、并把工具登记进传入的 `tool.Registry`（类别 `tool.CategoryMCP`，`Source: "plugin:" + name`）。全仓库**没有生产调用者**。因此「插件工具已经出现在 GUI agent 里」这个说法不成立。

`LoadAndStart` 对 hook 和 CLI 只打日志。`PluginTypeNative` 被跳过。项目级信任在 `TrustStore`（`corelib/plugin/trust.go`）：`MaclawDataDir()/trusted_plugins.json`，按**插件名**布尔值持久化，`CheckTrust(name, dir)` 回调确认。它不绑定源码哈希，也没有接到 GUI。

TUI `plugin add`（`tui/commands/plugin.go` 用法字符串）安装的是 **skills + MCP**，走 marketplace，不编译 Go。`DefaultPluginRegistry` 在 CLI 模式经常是 nil，`plugin list` 会退回 marketplace store。

`docs/maclaw-plugin-system-zh.md` 把 `native` 写成「原生 Go 插件（编译时注册）」。那是**编译进宿主仓库**的路径，不是「安装后在用户机器上编译」。本文是那篇文档没有的安装时半边。两套路径并存，不能把 `native` 改说成已经会在安装时编译。

### 桌面真正在用的工具面

GUI 助手的工具不是 `plugin.Bootstrap` 灌进 `tool.Registry` 的那条路。

1. 一方工具进 `IMMessageHandler.registry`，再用 `NewDynamicToolBuilder` 重建（`guiapp/app.go` 里 `registerGUIAutomationTools`、`registerComputerUseTools`、`registerGroupDiscussionTools`）。
2. MCP 进语义动态目录。`IMMessageHandler.semanticMCPInventory`（`guiapp/semantic_dynamic_providers.go`）观察远程 registry 和 `LocalMCPManager`，**规划阶段不启动进程**。执行在 `guiSemanticMCPBridge.CallBoundTool`，最终是 `registry.CallToolForOwner` 或 `local.CallToolForOwner`。准入在 `DynamicSemanticCatalog.ExecuteSelectionWithEffects`（`corelib/agentservice/dynamic_semantic_execution.go`）：先对上不可变 binding，再校验 schema，再 dispatch。binding 今天只有 `host`、`mcp`、`skill` 三臂。`host` 是已审核的一方能力（例如 `hostOwnedRuntimeBinding`，`dynamic_host_clock.go`），不是第三方插件槽。
3. 技能走 `guiSemanticSkillBridge` 和 `SkillExecutor`。
4. 桌面助手工具调用漏斗从 `ExecuteToolCallWithContext` 进入 `executeToolCallWithExecutionContext`（`guiapp/im_agent_loop_shared.go`）。`stale_surface` 在进入后者之前就返回。语义调用再进 `executeSemanticToolCallWithEpoch`：`selection_not_authorized`、`semanticIntakeRejectReason`、`semanticReceiptIntakeRejection` 都在那里返回。协调路径要等 `executeCoordinatedSemanticToolCall` 里的 `coordinator.Admit` 成功，适配器才会跑。这些拒绝都不是 hook 的观察点。

`local_mcp` 的进程模型可以复用思想：`LocalMCPPluginAdapter.Start` 使用 `coretool.PrepareCommandForTreeKill`，stdio JSON-RPC，一插件一进程。但它做了两件 `go_module` **不能照抄**的事：继承 `os.Environ()`，以及把 stderr 接到宿主 stderr。GUI 上真正管本地 MCP 进程的是 `guiapp.LocalMCPManager`，不是 `plugin.Bootstrap`。若 GUI 启动时调用 `Bootstrap`，会把 `mcp` / `local_mcp` / `nlskill` / `script` 再启动一遍，和 `LocalMCPManager`、`SkillExecutor` 重叠。

### 为什么不是另外两种 Go 扩展

- `plugin.Open` / `-buildmode=plugin` 在 Windows 上是 `plugin: not implemented`，不能卸载，还必须和宿主用同一 Go 工具链、同一组依赖。MaClaw GUI 是 CGO + Wails v3。此路不可用。
- 安装时重链 `MaClaw.exe`、maclawsrv 或 hub：GUI 构建是数 GB 级，需要完整源码树和 Windows 资源 `.syso`，也不能覆盖正在运行的 exe。插件故障不能拖垮桌面进程。进程内 Go 只保留仓库里编译进去的一方 `EntryPointProvider`（今天仍无生产注册者）。

没有 Go 工具链时，`go_module` 明确失败。`script`、远程 `mcp`、`local_mcp`、`nlskill` 继续作为不需要编译器的扩展路径。

宠物包是另一套注册表。`docs/maclaw-pet-visual-upgrade-and-plugin-system-design-zh.md` 已规定禁止在能力插件的 `plugin.yaml` 里写 `type: pet`。本文不改这条。

## Goals & Non-Goals

### Goals

1. 用户在桌面安装一份 Go module 源码后，本机自动编译成 sidecar，并在编译成功且已信任时注册工具。
2. 源码哈希与已记录的二进制哈希一致时，启动不重新编译。
3. 独立管理页：列表、安装、启用、停用、详情、重建、删除、打开源码目录、看日志。状态覆盖空、编译中、运行中、已停用、编译失败、不健康、未信任。
4. 左侧「扩展」飞出菜单增加「插件」一行，打开该页，不新做顶层 rail 图标，不塞进技能页或连接器页。
5. HubCenter「能力目录」增加一等分类 `plugin`。中心保存目录元数据、审核队列和已签名源码 zip，不编译。`pending` / `listed` / `rejected` 只在提交行。写进目录且 `visible=1` 之后，已登录列表才返回这一行，包括尚未购买的付费行。每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`，不带 `package_zip`。下载仍只对可见免费行或有效购买返回字节。`owned` 为假且 `pricing` 不是 `free` 时才提供「购买」。未登录列表仍只返回免费行。桌面插件页调用已登录列表。购买不是发现调用。公开免费、已经拥有，或企业已授权的行提供「从目录安装」。装上之后仍在本机编译。
6. 信任发生在编译和执行之前，并绑定源码哈希。
7. 插件代码只依赖窄 SDK。启动环境是擦除后的环境加上 manifest 声明的 settings。
8. 权限分基础和高级。基础是注册工具、准入成功后的观察者 hook（不含参数原文，不能改结果），以及可选预览界面。高级是具名授权，见 Key Decision 17。没有对应授权时仍只观察。宿主已经拒绝的调用，插件看不见，也不能翻成允许。
9. 声明了界面的插件，在桌面助手预览区里打开自己的页面。没有界面的插件不增加预览标签。
10. Hub 公开一份给 AI 工具读的插件编写说明。桌面内置「插件开发专家」。编程回合跑在 `expertTaskSessionUserID` 上，不是 `projectSessionOwnerID`。`isPureCodingWorkbenchSession` 为真只是会话检查。开始之前用这个用户 id 和非空的 `liveLocalCodingExecDir` 调用 `rearmStickyLocalCodingEnvironment`，把 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 都写上，`consumePendingTemplateSubAgentExecution` 才进入 `runCodingTemplateSubAgent`。空的工作根不是开始。只把会话判成工作台，说明不会注入。工作目录是任务上的 `working_dir`。这条臂不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。开发用测试沙箱，不把插件装进正在运行的 GUI。

### Non-Goals

- 不把 agent loop、UI shell、会话存储、模型路由换成插件。DeepSeek Harness 式「一切皆插件」只作为对照，不是 MVP。
- 不在 MaClaw 进程里加载 npm / Cordis 插件。
- 不在浏览器里编译，也不在 HubCenter 进程里编译。
- 不在安装时重链 `MaClaw.exe`、maclawsrv、hub。
- 不使用 Go `plugin` 包。
- 不让插件替换语义准入、权限决定、owner-turn 窗口、`semanticRouteAuthorityLossResult` 的 fencing 行为。
- 不把 `type: pet` 并进能力插件。宠物继续走 `PetPackRegistry`。
- 不合并 `corelib/im.Plugin`（`corelib/im/types.go`，飞书 / 钉钉 / 企业微信收发），也不合并 hub 的 wecom / qq / dingtalk 通道实现。
- 不把 Codex marketplace 的 `plugin add`（只装 skill + MCP）改成编译 `go_module`。MVP 两者并存。
- 不把现有 `mcp` / `local_mcp` / `nlskill` / `script` 迁到 sidecar 协议。它们的活路径保持不动。
- 云端 Agent / maclawsrv 节点上的安装编译不是本阶段。能力市场把已签名源码 zip 下发到桌面，桌面再编译。节点编译单列后续 PR。公开市场的购买、授权和「从目录安装」在本设计内，见 Key Decisions 5、15 与 17。
- 观察者和高级 hook 都不接到编程子代理的 `ExecuteTool`（`codingSubAgentCallbacks`）和 TUI。只覆盖桌面助手漏斗里准入已经成功的执行点，不覆盖 `executeToolCallWithExecutionContext` 入口上的拒绝。`coding.tools` 只决定编程规划器能否渲染并调用该插件的工具，不把 hook 搬到 `ExecuteTool`。
- 没有对应高级授权时，hook 仍只观察：不改参数、不改结果、不否决。改参数、改结果、否决调用、追加提示、会话短文和编程回合选用，是 Key Decision 17 的具名授权，不再当作范围外。
- 下列能力不是权限，目录和本地两条通道都关闭：替换 agent loop、模型路由、会话存储或沙箱；把宿主的准入拒绝翻成允许；继承宿主环境或密钥；编译期联网、改 `GOPROXY`、或 import 标准库和钉死的 SDK 以外的包。本地安装不放宽编译沙箱。
- 插件界面不打开系统原生窗口，不进入云端 cover、文件伴读窗口，也不从编程 `ExecuteTool` 打开。不把插件组件注入宿主 React 树，不把 Wails bridge 交给插件页面。
- 「插件开发专家」在开发期间不对本机正在运行的 MaClaw 执行安装或启用。用户确认后的安装仍走现有信任对话框或目录路径。测试沙箱不是窗口，也不登记进正在运行的 `GoModuleSupervisor`。

## Key Decisions

这些决定来自已确认的约束，或与现有技能 / MCP 安装行为对齐。不再当作开放问题。

1. **新类型 id 是 `go_module`，不是复用 `native`。** `native` 继续表示「编译进仓库的 `EntryPointProvider`」。`CreateAdapter` 对 `native` 仍返回 nil。`go_module` 由新的 sidecar supervisor 处理，不走 `CreateAdapter` 的进程内适配器。
2. **分发物是源码。** 一个目录：`go.mod` + `plugin.yaml` + 实现。用户自己提供的渠道仍是三种：本地目录、git URL（浅克隆）、zip。都是**复制进安装目录**后再编译。删除插件不删除用户原来的文件夹。公开目录不另给一条 git 检出，见第 15 条。
3. **谁编译、谁运行。** 只有安装该插件的桌面进程（`guiapp`）执行 `go build` 并拉起 sidecar。HubCenter 不编译。WebView 不编译。maclawsrv / 云端 Agent 不在 MVP 编译。
4. **安装位置沿用发现层，不把项目插件搬到用户目录。** 用户级：`<MaclawBaseDir()>/plugins/<id>/`。项目级：`<project>/.maclaw/plugins/<id>/`。优先级仍是项目覆盖同名用户插件（`DiscoverAll` 的 `seen` 规则）。编译产物留在该安装目录的 `bin/`，并写 `.gitignore`，避免把 exe 和模块缓存提交进项目仓库。
5. **HubCenter 目录可购买，管理写入仍要管理员。** 分类 id `plugin`。`GET/POST /api/admin/plugin-catalog` 与 `POST /api/admin/plugin-catalog/visibility` 留在 `RequireAdmin`。表是 `hubcenter/internal/store/sqlite/migrations.go` 里 `RunMigrations` 的 `hc_plugin_catalog`。中心不执行 `go`，不把插件字节写入 skill store，也不写入 `capability_market_mcp_catalog`。桌面会话没有管理台 cookie，不能调用这些 admin 路由。非管理员列表是 `GET /api/v1/plugins`。未登录只返回 `visible=1` 且 `pricing=free` 的目录行。已登录（`extractSessionToken` + `authSvc.ValidateSession`）返回每一条 `visible=1` 的目录行：免费、已经购买、以及尚未购买的 `paid` / `subscription` / `freemium`。每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`，不带 `package_zip`。桌面插件页调用已登录的这一条，不调用未登录列表，也不把 `POST /api/v1/plugins/{id}/purchase` 当发现。下载仍只对可见免费行或 `hc_plugin_purchases` 里的 active 行返回字节。`owned` 为假且 `pricing` 不是 `free` 时才画「购买」；购买成功后 `owned` 为真，再画「从目录安装」。公开免费、已经拥有，或企业已授权的行可以安装。购买、企业授权和签名都不是本机 `TrustStore` 意义上的信任，也不是免编译。用户提交进入审核队列；上架时冻结批准的高级权限。见第 17 条。
6. **GUI 不调用 `plugin.Bootstrap`。** 那个函数会启动全部旧类型。GUI 只启动 `GoModuleSupervisor`，并且只处理 `type: go_module`。
7. **工具进入语义目录的新 kind `plugin`，不伪装成 MCP，也不登记成 `hostOwnedRuntimeBinding`，也不写入 `tool.Registry`。** `list_tools` 的 JSON Schema 单独不够：`BuildDynamicSemanticCatalog` 会把没有可信 `DynamicCapabilityContract` 的条目隔离掉。宿主用与 `publishAutoMCPToolCapability` 同一类发布器，为每个工具发布自己的契约：能力 id `x:plugin:<pluginID>:<tool>`（`AutoPluginCapabilityID`），效果类固定 `EffectExternalEffect`（不信 `read_only`），`Contract.Digest()`，稳定模型名 `plugin__<id>__<tool>`（`InstalledPluginModelFunctionName`，走 `DynamicProviderDescriptor.Project` 里与 `InstalledMCPModelFunctionName` 相同的那条渲染）。`Project`、`SelectionIsDynamic`、`executeSemanticDynamicProviderWithContext` 都要接受 `plugin`。dispatch 仍在 schema 校验之后，只调用 `CallBoundPlugin`。不改 `ExecuteSelectionWithEffects` 的函数签名。没有 `coding.tools` 时，编程回合的目录快照仍带上这一片，但 `codingDynamicCapabilityNeeds` 不放宽，规划器不渲染、不调用该插件的工具。有该授权时，只为这一只插件补上 `x:plugin:` 需求，规划器可以选用它；不把整张静态需求表放宽。见第 17 条。插件调用是请求/响应，与 `x:mcp:` 工具同一形状：能力前缀 `x:plugin:` 让 `synchronousDynamicEffectObservation` 为真，且不查 `reviewedMCPEffectDefersObservation`。返回正文就是收据，模型结果是这段正文且 `Succeeded`。`usesUnifiedDynamicEffectCoordinator` 在其余协调器检查通过时对 kind `plugin` 返回真，这一行只经 `finishCoordinatedDynamicDispatch` 收口。解析到的 `ok:false` 是已完成失败，原因码 `plugin_tool_error`，不记成 `dynamic_effect_execution_unknown`。它写在调用方进入 `finishCoordinatedDynamicDispatch` 的条件上，也写进 `settledInstalledMCPToolRejection`。这个原因码只用于已经执行完的插件 `call_tool`。执行前的显式否决或路径禁闭失败不用它：协调路径 `RetractUnexecuted`，journal 路径在 `MarkAdmitted` 之后仍 `Complete`。只有进程丢失或超时保持 unknown。
8. **信任绑定源码哈希，且在编译之前。** 扩展 `TrustStore`，不只存名字。本地安装（用户自选的目录、git 或 zip，不是目录下载改名冒充本地）的确认框列出 `plugin.yaml` 声明的每一项权限，基础和高级都列，并写明这台电脑上的人接受风险。确认之后，本机授予这份声明，含高级权限，并记下这一次 `source_sha256`。目录包不在这里再问高级权限：上架时冻结的批准集才是那一项决定；对话框只确认解包树的哈希。未经安装对话框、从磁盘扫到的项目插件，仍走确认回调，回调同样列出权限。哈希变化必须重新确认，旧信任不沿用。目录包哈希变化时重新核对签名和批准集，仍不请本机用户再批一次高级权限。
9. **编译失效规则：** 仅安装与升级强制重编。启动时若 `state.json` 为启用，且 `build-record.json` 的 `source_sha256` 等于当前源码哈希，且 `bin/plugin(.exe)` 存在且 `binary_sha256` 匹配，则直接拉起，不调用 `go`。哈希覆盖安装根下除拒绝名单和宿主记录以外的每一个文件，所以 `//go:embed` 的 html、json、sql、静态资源也算。哈希变化必须先重新信任，然后才编译。Windows 上不把 `go build -o` 打到正在使用的 `bin/plugin.exe`：先挪走旧文件，编到 `bin/plugin.exe.new`，成功并记下 `binary_sha256` 之后才替换；失败则删掉临时文件并还原旧 exe。
10. **SDK 由宿主注入，插件的 `replace` 一律拒绝，编译不走网络。** 插件只能 import 标准库和 `github.com/RapidAI/maclaw-plugin-sdk/plugin`。SDK 源码在 `corelib/plugin/sdk`，打进宿主（`go:embed`）。每次构建把这份嵌入副本解到一个新的临时目录，只在沙箱 `go.mod` 上 replace 这一份，用完即删。不保留一份长期共享的 SDK 树。禁止 `import "C"`。`go build -mod=readonly`，`GOPROXY=off`，`GOTOOLCHAIN=local`。manifest 不能改代理。`go.mod` 的 `go` 行高于本机工具链时，在调用 `go build` 之前失败，状态 `build_failed`，不去下载工具链。
11. **功能开关默认关。** `AppConfig.PluginsEnabled *bool`，`nil` 和 `false` 都是关。这和 `ShowWorkflowEntry` 的「nil 即开」相反，必须分开实现。关 = 不显示飞出项、不编译、不拉起 sidecar、预览区也不出现 `plugin` 模式。已安装源码保留。
12. **没有高级授权时，hook 只观察，且只在准入已经成功之后。** 观察者 `hook_event` 超时 2s，发出去就不管。超时或返回错误只记日志，不改 `ToolExecutionResult`，不取消已经做出的准入。响应里的 `cancel`、`args`、`result` 丢弃，记 `hook_mutation_ignored`。`pre_tool_call` 不放在 `executeToolCallWithExecutionContext` 入口。grant、intake、收据边界拒绝，以及 `semanticRouteAuthorityLossResult`，都不发 hook，也不发高级决定请求。没有 `tool.deny` 的插件收不到执行前的决定请求，只在它订阅了观察者事件时收到 `hook_event`。高级授权的请求/响应见第 17 条：否决超时等于不否决，改写超时等于保持原文。尚未执行的宿主工具，在 `hook_decide` 或 `hook_rewrite_args` 期间超时或进程崩溃：不否决，保持原参数，然后执行该宿主工具。同一进程上已经在跑的插件 `call_tool` 按第 6 节记 `dynamic_effect_execution_unknown`，不编造它的结果。不要把还没开始的宿主工具记成 unknown。编程子代理的 `ExecuteTool` 不接。SDK 的观察者事件没有 `rejected`。
13. **一插件一进程，stdio 按 id 复用。** 工具调用默认超时 30s，manifest 可声明但上限 120s。健康检查和 `hook_event` 在 `Call` 进行中也要能得到应答：SDK 用单独的 goroutine 读 stdin，按 `id` 分发。宿主按 `id` 对上响应。stdout 上出现非 JSON 行就杀死进程。SDK 独占 stdout，插件日志只写 stderr。单行消息上限 1 MiB。返回给模型的工具结果截断到 256 KiB 并带截断标记。编译全局同时只跑一个，超时 10 分钟，进程树杀死。子进程 `GOMAXPROCS=1`。
14. **协议是 NDJSON，不是 MCP。** 方法：`list_tools`、`call_tool`、`health`、`hook_event`、`shutdown`，外加 sidecar 主动发出的 `ui_ready`（只带端口）。持有对应高级授权时才增加请求/响应：`hook_decide`、`hook_rewrite_args`、`hook_rewrite_result`、`prompt_append`、`session_context`。不复用 `LocalMCPPluginAdapter` 的 `initialize` / `tools/list` / `tools/call`。同一条连接上可以同时有未完成的 `call_tool` 和 `health` / `hook_event` / 高级决定。不把「忙」记成健康检查失败。观察者事件发出去就不管。高级响应迟到时：否决不否决，改写保持原文。
15. **公开市场现在就卖插件。交付物是已签名源码 zip，不是 git URL。企业拒绝外部安装沿用技能的同一道门。** 已决定，不再开放。技能今天交给桌面的不是检出仓库，但插件不能走那条安装函数。`SkillHubClient.InstallToDirWithIntegrity`（`guiapp/skillhub_client.go`）请求 `GET /api/v1/skills/{id}/download`，HubCenter 的 `DownloadSkill` 用 `writeJSON` 返回技能 JSON，通过校验后调用 `ParseSkillHubDownloadJSON`。插件 zip 不调用 `InstallToDirWithIntegrity`。套件另有可选 `format=zip`，那也不是插件包。代码没有「付费仓库钉在某个 commit」的第二条交付，插件也不另开。免费和付费目录条目用同一只源码 zip：`go.mod`、`plugin.yaml`、Go 源码，没有 exe，没有 `bin/`。目录行保存 `package_sha256` 与 `package_signature`，另有数字列 `price`。`pricing`（`free` / `paid` / `subscription` / `freemium`）只是标签，不是价钱。解包前按下面的规则失败关闭，通过后才解包。`plugin.yaml` 若声明了批准集里没有的高级权限，安装失败并停住，不编译。授予的高级权限只是声明与批准集的交集。安装对话框确认解包树的 `source_sha256`，但不再请这台电脑上的人批准高级权限，上架就是那次决定。然后才走原来的 `go build` sidecar。签名、购买和企业授权通过都不是 `TrustStore`。`source_url` 只是管理员可见的 https git 备注，「从目录安装」不克隆它。HubCenter 仍不编译。

下载之前先挡企业策略，不新做策略引擎：桌面在取字节前调用 `CapabilityMarketPolicy.RejectNonEnterpriseInstall`；挡住时错误就是 `ErrEnterpriseOnlyInstall`（`enterprise policy only allows installing skills from enterprise Hub`）。来源不是 `enterprise_hub` 的插件安装（用户 git、用户 zip、本地目录，以及 HubCenter 目录行）调用同一个函数，挡住则停，不下载，也不发起购买。`RemoteHubURL` 为空时该函数按今天的实现放行。

HubCenter 的付费行不要送进 `DecideCapabilityInstall`。该函数在 `corelib/capability_market.go` 里对 `paid`、`subscription`、`freemium` 先返回 `create_purchase_request` / `paid_external_capability`，然后才可能走到 `install_external_direct`。安装若总是先走这个意图，付费行永远到不了 `GET /api/v1/plugins/{id}/download`。调用者已经拥有的行，或 `pricing` 为 `free` 的行，直接下载。未拥有的 `paid` / `subscription` / `freemium` 行先返回购买动作，购买成功后再下载。已经拥有的行不得以 `pricing=paid` 送进 `DecideCapabilityInstall`。该函数本身仍不按类型分叉；桌面只是不再用它当插件付费下载的门。

购买不调用 `PurchaseSkillSuite`。那个函数用 `skillStore.GetSuite` 读技能套件，插件目录 id 会得到 `suite not found`。新增非管理员 `POST /api/v1/plugins/{id}/purchase`：`extractSessionToken` 取出令牌，`authSvc.ValidateSession` 校验 skillmarket 会话；无效则拒绝。先生成 `hc_plugin_purchases.id`，再扣款。`CreditsService.Debit` 的签名是 `Debit(ctx, userID, amount, skillID, purchaseID, desc)`，不是只传金额的那一种调用。`Credit` 的签名是 `Credit(ctx, userID, amount, settled, skillID, purchaseID, desc)`。`skillID` 传目录 id，`purchaseID` 传刚生成的购买 id，扣款和退款用同一个 id。这与 `PurchaseSkillSuite` 在 `Debit` 之前调用 `uniqueID("suite-pur")`、退款时把同一个 id 传给 `Credit` 的顺序相同，但 id 属于 `hc_plugin_purchases`，不调用 `PurchaseSkillSuite`。402 的正文就是这次 `Debit` 返回的 `err.Error()`，不另造余额文案。然后用这个已经生成的 id 写入 `hc_plugin_purchases`（`plugin_id` 等于插件目录 id，`buyer_id` 等于会话用户）。不写入 `sm_suite_purchases`，不调用 `CreateSuitePurchase`。`CreateSuitePurchase` 要求非空 `ID`，并插入 `buyer_email`、`member_skill_ids`、`amount_paid`、`version`、`status`；`GetActiveSuitePurchase` 按 `(suite_id, buyer_id)` 认有效所有权。目录 id 没有保留前缀，和技能套件 id 相同就会互相占用。新表让 `GetSuite` 与 `GetActiveSuitePurchase` 都看不到插件购买。不写 skill store。`pricing` 为 `free` 时不扣款。`paid` / `subscription` / `freemium` 的 `price` 必须大于 0，否则购买失败，不能当成免费。已有 `status=active` 的同一对 `plugin_id` + `buyer_id` 视为已拥有，不再扣款。插入失败且 `Debit` 已经成功时，调用 `creditsSvc.Credit(ctx, buyerID, amount, true, catalogID, purchaseID, "rollback failed plugin purchase")` 退回同一金额。`settled=true`。`purchaseID` 与 `skillID` 和刚才的 `Debit` 相同。退款之后若并发插入已经留下 active 行，按已拥有返回；否则返回插入错误。会话用户没有邮箱时，在 `Debit` 之前拒绝。`capabilityMarketAuthToken` 不是这个会话：它先取 `RemoteViewerToken`，否则 `SkillMarketSessionToken`，否则 `RemoteMachineToken`。桌面下载 HubCenter 这只 zip 时只发送 `Authorization: Bearer <SkillMarketSessionToken>`。不走 `getHubCenterBytes`（`guiapp/hubcenter_client_helper.go`）：那个 GET 不设置 Authorization。

企业「已授权」只在 `RemoteHubURL` 已设置、且该能力存在于这台企业 Hub 时成立。不要向 HubCenter 请求 `GET /api/capabilities`。`capabilityMarketBaseURL` 用 `firstNonEmpty(RemoteHubURL, RemoteHubCenterURL)`，企业地址为空时会退到 HubCenter，而 HubCenter 没有这条路由。`CapabilityListHandler` 返回的 `CapabilitySummary` 只有 `metadata_json`，没有包字段。版本行 `VersionSummary`（`hub/internal/capability/service.go`）今天有 `package_url`、`package_checksum`、`package_signature` 和 `permissions_json`，没有 `approved_permissions`。`ListVersions` 的 SELECT 也只取 `permissions_json`。`GET /api/capabilities/{id}/versions` 已经注册（`hub/internal/httpapi/router.go` 的 `CapabilityVersionsHandler`）。扩展这个处理函数和 `VersionSummary`，不要再加一条版本路由。桌面读取的地址是 `{RemoteHubURL}/api/capabilities/{id}/versions`，请求头 `Authorization: Bearer <RemoteViewerToken>`。不要用 `capabilityMarketBaseURL`（它会退到 `RemoteHubCenterURL`），也不要使用 `capabilityMarketAuthToken`。读到的字段是 `package_url`、`package_checksum`、`package_signature` 和 `approved_permissions`，不读摘要上的 `package_download_url`，也不读 `permissions_json`。`capability_versions` 的列表查询按 `capability_ref` 单独取，不并进能力列表。`package_url` 指向企业 Hub 的新路由 `GET /api/v1/plugins/{id}/download`，响应 `Content-Type: application/zip`，鉴权是 `AuthenticateViewer`（`hub/internal/auth/identity_service.go`）。桌面企业下载的请求头是 `Authorization: Bearer <RemoteViewerToken>`（`AppConfig.RemoteViewerToken`）。`AuthenticateViewer` 只认 Hub 浏览者令牌哈希，skillmarket 会话令牌会被拒绝。企业下载不发送 `SkillMarketSessionToken`。HubCenter 下载仍只用 `SkillMarketSessionToken`。这不是技能 JSON 路由 `GET /api/v1/skills/{id}/download`。今天没有把 zip 字节写进企业 Hub 并填上这条 URL 的管理接口：`capability.Service` 写入 `capability_versions` 时只保存调用方已经给的 `package_url` 字符串。新增 `POST /api/admin/capabilities/{id}/plugin-package`（企业 Hub，管理员）：接收源码 zip，以及与 `approved_permissions` 相同的高级名字数组，落盘，把当前版本的 `package_url` 设成上述下载路由，并写入 `package_checksum`、`package_signature`，和版本行上的新列 `approved_permissions`（JSON 数组，空集是 `[]`，表示没有高级权限）。这条上传今天不存在。列由 `hub/internal/store/sqlite/migrations.go` 增加：`ALTER TABLE capability_versions ADD COLUMN approved_permissions TEXT NOT NULL DEFAULT '[]'`。`VersionSummary`、`ListVersions` 的 SELECT/Scan，以及这条上传用的 upsert，都带上这一列。它和 `permissions_json` 分开。不把 `permissions_json` 当成批准集：`UpsertCapability` 在该字段为空时写成 `{}`，那是对象，不是高级名字数组。桌面子集检查只读版本行的 `approved_permissions`。这一列必须是 JSON 数组，空集写成 `[]`，`[]` 表示没有高级授权，可以安装。缺列，或值不是 JSON 数组（含空字符串和 `{}`）时，即使 `plugin.yaml` 没有高级名字，也按 `advanced_permission_not_approved` 停住，不静默授予。`AdminCapabilityUploadToMarketHandler` 是把企业技能向外传到 HubCenter，非 skill 返回 `NOT_A_SKILL`，不能用来收插件 zip。`importFreeHubCenterCapabilityForIntent` 对 plugin 仍返回 nil，不把字节写入 skill store 或 `capability_market_mcp_catalog`。

签名在解包前失败关闭，对 HubCenter 的 `package_sha256` 和企业版本的 `package_checksum` 用同一条规则。`verifyDownloadedSkillPackageSHA256` 在期望哈希为空或不是 64 位十六进制时返回 nil。`parseDownloadedSkillPackageSignature` 对空值、以及算法不是 ed25519 的值，返回 `supported=false, err=nil`；`verifyDownloadedSkillPackageSignatureWithTrustedFingerprints` 在 `!supported` 时返回这个 nil。`(*App).trustedSkillPackageKeyFingerprints` 在 app 为 nil、加载失败、或配置切片长度为 0 时返回 nil。配置里每一项都过不了 `normalizeDownloadedSkillPublicKeyFingerprint` 时，它返回 `make` 出来的空切片，这个切片不是 nil。`verifyDownloadedSkillPackageSignatureWithTrustedFingerprints` 在 `len(trustedFingerprints) == 0` 时跳过钉死（条件是长度大于 0 才拒绝不受信任的钥），于是只判断 nil 仍会调用它，并接受一把没有钉死的签名。这两个函数单独返回 nil 不是发行者完整性。解包前若哈希缺失或不是 64 位十六进制、`package_signature` 为空、算法不是 ed25519、或 `len(fingerprints) == 0`（nil 和空切片都算），直接失败，不调用那两个函数。四项都过了，才对原始 zip 字节调用它们。真正验失败时用 `strings.Contains`，或用完整的 `fmt` 文本来认这三句，不要把前两句当成整串相等：`package integrity checksum mismatch: expected sha256 %s, got %s`、`package integrity signature public key is not trusted: %s`、`package integrity signature verification failed`。前两句后面还有具体值，第三句本身就是整句。前置条件没过时的失败是「缺哈希、缺签名、算法不对或没有受信任指纹」，不能记成校验已通过。
16. **有界面的插件用现有助手预览区，不新开窗口。** 没有 `ui` 的插件保持只出工具。manifest 可选 `ui.enabled` 与短 `ui.title`。已信任、已启用、正在运行且 `ui.enabled` 的插件，才让 `AssistantPreviewPane` 的 `PreviewPaneMode` 多一个 `"plugin"`，并在右侧 `PreviewTabRail`（`mc-assistant-preview-mode-tabs`）里与浏览器、源码同一族出现。没有这样的插件时不放这个模式。用户说的「顶上按钮」是该模式内部的顶栏：每个正在运行且声明了界面的插件一颗按钮，文案用 `ui.title`，缺省用插件名。只有一个时顶栏只显示标题。页面是 sidecar 在 `127.0.0.1:0` 上监听后，用 `ui_ready` 上报端口，宿主拼 `http://127.0.0.1:<port>/` 放进沙箱 iframe。不打开系统窗口，不把 Wails bridge 或宿主 React 树交给插件。管理页「打开界面」只是聚焦这个预览模式并选中该插件。开关关掉时这个模式不出现。范围只限桌面本地/项目助手预览。云端 cover、文件伴读、编程 `ExecuteTool` 不挂。此项不作为开放问题。
17. **权限分基础和高级两档。高级是具名授权，不是开放问题。** 基础不需要高级权限审核；本地信任同样包含基础。基础三件：注册工具（宿主仍发布契约、固定效果类、走语义准入；模型名仍是 `plugin__<id>__<tool>`）；观察者 hook `pre_tool_call` / `post_tool_call`，只在准入成功之后，不含参数原文，不能改结果，只走桌面助手漏斗；可选预览界面（`ui.enabled`，`PreviewTabRail` 模式 `plugin`，回环 iframe）。高级每一项单独出现在管理台审核里：`prompt.append`（在宿主安全段之后追加一段系统提示，上限 4 KiB UTF-8，不能删除或重排那些段）；`tool.deny`（宿主已经允许这次调用之后，插件可以否决；宿主的拒绝保持拒绝，插件看不见被拒绝的调用，也不能翻成允许）；`tool.rewrite_args`（插件可以换掉参数；宿主在执行前只复验一次，不第二次调用 `Admit`。`semanticCanonicalArguments` 与 `AllowsArguments` 必要，但不是路径牢笼。执行前还要对改写后的规范参数做禁闭：文件系统的每个路径参数走 `resolvePathInsideWorkspace`，以及该处理器已经使用的拒绝；shell 重跑 `executeTrustedShell` 的五道守卫，并拒绝命令里会被判到绑定工作区之外的路径；会解析路径的遗留工具同样禁闭，只过 `AllowsArguments` 不算通过。复验或禁闭失败则不执行，不记成功结果）；`tool.rewrite_result`（插件可以换掉交回模型的文本，上限与模型工具结果相同的 256 KiB。改写发生在执行返回之后，只改模型看到的 `SelectionExecutionResult.Result`。宿主的工具结果记录保留原文。超时或崩溃保持 `Succeeded` 和原文，不再结算一次）；`session.context`（会话开始时插件可以返回一段短文，上限 2 KiB UTF-8，由宿主注入；不能直接读写 `memory.db`）；`coding.tools`（本插件的工具可以被编程回合选中。没有这项时，编程快照可以含有该提供者，但规划器不渲染、不调用，这是今天 `codingDynamicCapabilityNeeds` 不放宽的规则。有这项时只为这一只插件补上 `x:plugin:` 需求，不放宽整张表，也不把 hook 接到 `codingSubAgentCallbacks.ExecuteTool`）。`prompt.append` 和 `session.context` 作用在桌面助手；编程回合只有同时持有 `coding.tools` 才注入，否则编程提示保持原样。这两段由 `appendPluginPromptGrants` 写在宿主安全段之后。围栏路径只在围栏之后调用一次；不走围栏的路径只在 `systemPromptWithTaskAnchor` 末尾调用一次；启动路径在会话上限与能力扩展之后调用一次。同一字符串上的第二次调用是空操作。刷新重放已经收下的字节，不再向插件要第二次。编程回合的调用点在 PR8，函数由 PR7 提供。多个 `tool.deny` 等齐每一个持有者，任一显式 `deny:true` 不执行。执行前否决或路径禁闭失败：协调路径返回 `Unexecuted: true`，然后 `RetractUnexecuted`。今天的收回写在 `!usesUnifiedDynamicEffectCoordinator` 后面，kind `plugin` 会使该函数为真，这条门不能挡住执行前否决。journal 路径没有 `RetractUnexecuted`，`MarkAdmitted` 之后仍调用 `Complete`。不用 `Unknown`、`plugin_tool_error`、`mcp_tool_error` 或 `*_binding_stale` 表示还没执行的调用。多个 `tool.rewrite_args` 按插件 id 字节序升序套用。最终参数只复验一次：先参数契约，再执行期路径禁闭。不第二次调用 `Admit`。见第 7 节第 2 步。下列能力不是权限，两条通道都关闭：替换 agent loop、模型路由、会话存储或沙箱；把宿主准入拒绝翻成允许；继承宿主环境或密钥；编译期联网、`GOPROXY`、或 import 标准库和钉死 SDK 以外的包。本地安装不放宽编译沙箱。目录通道：用户提交与已签名源码包同一形状的 zip（`go.mod`、`plugin.yaml`、Go 源码，没有 exe），并带上声明的权限列表。审核队列不只是手写的目录行。`pending`、`listed`、`rejected` 只写在 `hc_plugin_submissions.status`。`hc_plugin_catalog` 没有 status 列。目录里有这一行就是当前已上架的 zip；`GET` 与下载读 `visible=1` 的目录行。队列展示包身份、哈希，以及每一项请求的权限；高级权限逐行列出。只含基础权限的提交可以上架。`approved_permissions` 与 `declared_permissions` 是 JSON 数组，SQL 默认 `'[]'`。`'[]'` 表示没有高级授权，可以安装。缺列或任何非数组（含空字符串和 `{}`），HubCenter 包和企业包都按 `advanced_permission_not_approved` 失败关闭，即使 `plugin.yaml` 没有高级名字。管理员上架或拒绝。`reject` 只把提交行写成 `rejected`，不删除、不隐藏已经在目录里的行。上架把批准集冻结到目录行。签名 zip 和这个集合必须一致。zip 里的 `plugin.yaml` 若声明了批准集以外的高级权限，桌面安装失败并停住。桌面目录安装授予的是 yaml 声明与已签名批准集的交集；声明不是子集时不安装，不静默丢掉多出来的名字。购买、企业授权和签名仍不是本机信任文件意义上的信任，但已上架的高级授权就是使用那些 hook 的授权。目录包不再请桌面用户批准高级权限。编译前仍核对哈希和签名。之后再上传：新 zip 的高级名字若是当前 `approved_permissions` 的子集（集合相同，或更小），目录行立刻换成新 zip、新哈希、新签名，提交行不回到 `pending`，`approved_permissions` 改成新声明与原批准集的交集。集合相同时交集就是原集。更小时被去掉的名字不保留。只有新出现的高级名字才把该提交行设回 `pending`，目录行的 zip、哈希、签名和批准集都保持不动，直到下一次 `list`。`list` 写入或替换目录 zip，并把该提交行的 `status` 写成 `listed`。这次勾选的名字是新的批准集，不与旧集取并。在那之前，`GET /api/v1/plugins` 与下载仍指向原来已上架的 zip。本地通道：用户自选的目录、git 或 zip，不是把目录下载改名冒充本地。不经 HubCenter 批准。现有信任对话框列出声明的每一项权限，基础和高级都列，并写明这台电脑上的人接受风险。确认后本机授予这份声明，含高级。「从目录安装」始终走批准集，不能靠改通道名绕过。企业来源策略不变：`RejectNonEnterpriseInstall` 在策略打开时仍挡住企业 Hub 以外的安装。权限档位不绕过来源策略。「本地不管权限」不是「企业策略失效」。策略允许、或策略关闭时，本地安装才得到声明的权限。

18. **插件编写说明、内置开发专家和测试沙箱是本阶段的交付，不是开放问题。** Hub 公开作者说明，桌面内置「插件开发专家」，开发测试在库函数里跑子进程。专家不把插件装进正在运行的 GUI。编程回合跑在 `expertTaskSessionUserID` 上，不是 `EnsureCodingWorkbenchArmed` 写下的 `projectSessionOwnerID`。`isPureCodingWorkbenchSession` 为真只是会话检查，不是开始。开始是用这个用户 id 和非空的 `liveLocalCodingExecDir` 调用 `rearmStickyLocalCodingEnvironment`，使 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 都写上，然后 `consumePendingTemplateSubAgentExecution` 进入 `runCodingTemplateSubAgent`。空的工作根不是开始。只把会话判成工作台，或只打 `coding_dev`，或只武装项目路径，说明都不会进入 `BuildSystemPrompt`。这条臂不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。规范注入和编程提示上的 `appendPluginPromptGrants` 调用点在 PR8，函数由 PR7 提供，所以 PR8 依赖 PR7。不依赖店面（PR4）。见第 11 节。

## Proposed Design

### 组件与进程

```mermaid
flowchart LR
  subgraph desktop ["桌面进程 guiapp"]
    Flyout["扩展飞出: 技能 / 连接器 / 插件"]
    Page["PluginsPage"]
    Sup["GoModuleSupervisor"]
    Sem["DynamicSemanticCatalog kind=plugin"]
    Loop["executeToolCallWithExecutionContext"]
    Prev["AssistantPreviewPane 模式 plugin"]
  end
  subgraph disk ["安装目录"]
    Src["src + plugin.yaml"]
    Bin["bin/plugin.exe"]
  end
  subgraph side ["sidecar 每插件一个进程"]
    SDK["maclaw-plugin-sdk"]
  end
  subgraph center ["HubCenter 进程"]
    Cat["能力目录分类 plugin"]
  end
  Flyout --> Page
  Page --> Sup
  Sup -->|"go build 仅安装或升级"| Bin
  Sup -->|"stdio NDJSON"| SDK
  Bin --> SDK
  Sup --> Sem
  Loop --> Sem
  Sem -->|"call_tool 仍走准入"| SDK
  Loop -->|"准入成功后 先查授权再发 hook"| SDK
  Page -->|"打开界面"| Prev
  Sup -->|"核对回环端口后挂上"| Prev
  Page -->|"从目录安装 先过企业门"| Cat
```

桌面是唯一的编译器和唯一的 sidecar 父进程。HubCenter 不执行 `go`。插件页只读非管理员目录接口，不调用 `/api/admin/plugin-catalog`。企业门没过就不下载。

### 安装与启动序列

```mermaid
sequenceDiagram
  participant U as 用户
  participant P as PluginsPage
  participant S as GoModuleSupervisor
  participant T as TrustStore
  participant G as go build
  participant C as sidecar
  participant R as 语义目录
  U->>P: 安装 本地目录 / git / zip
  P->>S: 复制到 scope/plugins/id
  S->>T: 源码哈希是否已信任
  alt 未信任
    T-->>P: trust_required
    P->>U: 本地对话框 列出每项权限 写明本人接受风险
    U->>T: 确认后写入哈希和本机授权
  end
  S->>S: 拷进 sandbox 扫 import
  S->>G: 编到 plugin.exe.new 超时 10min
  alt 失败或共享冲突
    G-->>S: 删掉 .new 还原旧 exe status=build_failed
    Note over R: 不登记工具
  else 成功
    G-->>S: 记下 binary_sha256 再替换 exe
    S->>C: 拉起 bin/plugin.exe
    C-->>S: list_tools
    S->>R: 宿主发布契约后投影 kind=plugin
  end
```

下次启动：哈希匹配则跳过 `go build`，从 `list_tools` 开始。`list_tools` 本身不进目录，要等宿主契约。上面这条序列是用户自选来源。目录安装不把下载到的 zip 改记成 `channel=local` 来跳过批准集；高级权限的授予见第 17 条。

### 1. 安装后的磁盘布局

用户级根：`filepath.Join(corelib.MaclawBaseDir(), "plugins", id)`。  
项目级根：`filepath.Join(projectDir, ".maclaw", "plugins", id)`。  
id 是 manifest `name`，字符集与现有文档一致：字母数字、`-`、`_`。安装时如果目录名和 `name` 不一致，以 manifest `name` 为准并拒绝路径穿越（`..`、绝对路径、盘符）。

```
<id>/
  plugin.yaml
  go.mod
  go.sum
  *.go、embed 资源，以及插件自己的子目录
  .gitignore          # bin/ cache/ data/ logs/ build-record.json state.json
  build-record.json   # 编译结果。失败也写，success=false
  state.json          # enabled、status、last_error、pid 不持久化
  bin/plugin.exe      # windows；其他 OS 为 bin/plugin
  cache/mod           # GOMODCACHE，删除插件时一并删除
  cache/build         # GOCACHE
  data/               # SDK 可见的可写数据目录
  logs/sidecar.log    # 该插件 stderr 与协议错误，滚动
```

`bin/`、`cache/`、`data/`、`logs/`、`.git/` 不进 `source_sha256`。安装根上的 `build-record.json` 和 `state.json` 也不进。除此之外，安装根里的每个文件都进哈希，包括 `//go:embed` 的 html、json、sql 和静态资源。`bin/plugin.exe.new` 与 `bin/plugin.exe.prev` 只在替换过程中出现，落在 `bin/` 里，不进哈希。

`build-record.json` 字段：

| 字段 | 含义 |
| --- | --- |
| `source_sha256` | 见失效规则 |
| `binary_sha256` | `bin/plugin.exe` 的 sha256 |
| `sdk_api` | 必须等于宿主，MVP 为 `v1` |
| `go_version` | `go version` 的原文 |
| `built_at` | RFC3339 UTC |
| `duration_ms` | 编译耗时 |
| `success` | bool |
| `error` | 失败时的短错误，不含环境变量值 |

`state.json` 字段：`enabled`（bool）、`status`（下面的状态枚举）、`last_error`（短文本）、`trusted_source_sha256`（最近一次通过信任的哈希）。pid 只活在内存里。

信任记录继续放在现有文件 `MaclawDataDir()/trusted_plugins.json`，但载荷从「名字列表」扩展为对象列表（见数据模型）。不要在每个安装目录再存一份可被插件改写的信任位。插件进程的工作目录是安装根，它能写 `data/`，不能靠改 `trusted_plugins.json` 给自己授权：那个文件在数据目录，且 supervisor 在编译前读、确认 API 写，不把该路径放进插件环境。

状态枚举（页面与 `state.json` 共用）：

| status | 含义 |
| --- | --- |
| `empty` | 该 scope 没有任何 `go_module`。这是页面态，不是单插件态 |
| `untrusted` | 源码在，信任未授予或哈希已变。未编译 |
| `compiling` | `go build` 进行中 |
| `build_failed` | 源码保留，无进程，工具未登记 |
| `toolchain_missing` | `exec.LookPath("go")` 失败。源码保留 |
| `unsupported_platform` | manifest `platforms` 不含当前 GOOS |
| `host_too_old` | 宿主 build number < `min_host_build`。可不编译或编译了也不启动 |
| `running` | 进程活，`health` 为 healthy |
| `unhealthy` | 进程退出、握手失败、或 health 为 unhealthy。工具从目录摘掉 |
| `disabled` | 用户停用。进程已停，工具已摘掉，源码还在 |

失败安装**不**调用语义目录的发布，也**不**往 `tool.Registry` 登记半套工具。`LoadAndStart` 今天在 Init 失败时仍把条目放进 registry map 且状态为 error，但不登记工具；`go_module` 沿用「失败不登记工具」，并且 GUI supervisor 在 `success==false` 时连 running 条目都不发布。

### 2. Manifest

现有 `plugin.yaml` 由 `ParseManifestFile`（`corelib/plugin/manifest.go`）解析。`knownPluginTypes` 不含新类型时会直接报 unknown type。要加 `go_module`，并增加类型段键 `go_module`（与现有 `mcp` / `local_mcp` / `nlskill` / `script` 并列）。旧文件不需要 `manifest_version`。`type: go_module` **必须**有 `manifest_version: 1`，缺了就解析失败，避免把半截配置编进二进制。

```yaml
manifest_version: 1
name: hello
version: "1.0.0"
description: "Echo a string"
type: go_module
author: "example"
tags: ["demo"]
platforms: ["windows", "darwin", "linux"] # 空 = 全平台
min_host_build: 0                          # 0 = 不限制；否则与 GUI build number 比较
sdk_api: v1
settings:
  greeting: "hello"                        # 非密钥。密钥不进 yaml
go_module:
  module: example.com/hello               # 必须等于 go.mod 的 module 行
  entry: .                                # 相对安装根的 main 包，禁止 .. 和绝对路径
  go: "1.22"                              # 最低语言版本。go1.22.x 满足 >= go1.22.0，用 go/version 比较，不做字符串前缀
  tool_timeout_sec: 30                    # 默认 30，最大 120
  hooks: ["pre_tool_call", "post_tool_call"] # 观察者订阅。不是高级授权
# permissions 只写高级授权。省略或空 = 只要基础权限。未知名字解析失败
permissions:
  - prompt.append
  - tool.deny
  - tool.rewrite_args
  - tool.rewrite_result
  - session.context
  - coding.tools
# ui 整段可省略。省略或 enabled: false = 只有工具，预览区不加标签
ui:
  enabled: true
  title: "Hello"                          # 顶栏文案。空则用 name
```

`min_host_build` 对比的是 GUI 的单调 build number（版本 `8.6.0.<n>` 的第 4 段，与 `main.serviceVersion` 同源），不是日期字符串。

工具列表**不**写死在 yaml 里当运行时真相。运行时以 sidecar `list_tools` 的返回为准。yaml 不复制一份 schema，避免两处漂移。编译前静态检查看 module、entry、sdk、platforms、hooks 名字，以及 `permissions` 是否都在第 17 条的高级名字里。`hooks` 只表示观察者订阅。`permissions` 里的名字才是高级授权请求。基础权限不写进这个列表。未知名字解析失败，不编译。

与今天 `plugin.yaml` 的关系：同一解析器，同一 `name` / `version` / `description` / `type` / `author` / `tags` / `platforms` / `settings`。`settings` 里的 `${ENV}` 仍可用 `ResolveEnvVars`，但只从**插件声明的环境白名单**里取，不从宿主完整环境里取。未设置的变量保持原文这一旧行为，对 `go_module` 改成**失败**：声明了 `${TOKEN}` 却没在安装参数里提供，就 status=`build_failed` 或启动失败，禁止带着字面量 `${TOKEN}` 去跑。

`type: pet` 在解析 `go_module` 之外继续拒绝（宠物文档 K3）。`type: native` 的文档语义不变。

### 3. SDK 与 stdio 协议

插件 main 只 import：

- 标准库
- `github.com/RapidAI/maclaw-plugin-sdk/plugin`

SDK 源码目录：`corelib/plugin/sdk`。MVP 不把整个 `github.com/RapidAI/CodeClaw` module 交给插件。宿主编译时把 SDK 源码写到沙箱外的只读目录，并在**沙箱副本**的 `go.mod` 上注入唯一一条 replace。插件仓库里的 `go.mod` 只 `require` 该模块和 `sdk_api` 对应的版本号，不得自己 replace。

SDK 对插件作者暴露的类型（概念签名）：

```go
package plugin

type Tool struct {
    Name        string
    Description string
    InputSchema map[string]any // JSON Schema object
    Required    []string
    Call        func(ctx context.Context, args map[string]any) (string, error)
}

type Hook struct {
    Event string // 观察者："pre_tool_call" | "post_tool_call"
    // 观察。返回 error 只会被宿主记日志。没有高级授权时这是唯一的 hook。
    Observe func(ctx context.Context, ev Event) error
}

// 下面五项只在本机授权集包含对应名字时才会被宿主调用。
// SDK 暴露它们并不产生授权。
type Grants struct {
    Deny          func(ctx context.Context, ev Event) (deny bool, err error)          // tool.deny
    RewriteArgs   func(ctx context.Context, ev Event, args map[string]any) (map[string]any, error) // tool.rewrite_args
    RewriteResult func(ctx context.Context, ev Event, text string) (string, error)    // tool.rewrite_result
    PromptAppend  func(ctx context.Context) (string, error)                            // prompt.append，上限 4 KiB
    SessionContext func(ctx context.Context) (string, error)                           // session.context，上限 2 KiB
}

type Event struct {
    Name    string
    Phase   string // "pre" | "post"
    Tool    string
    Outcome string // 仅 post，且只有 "ok" | "error"。没有 "rejected"
    // 观察者不含参数和结果正文。改写请求才带 args 或 text。
    // 不含密钥、不含完整环境、不含其他插件的 data 目录，也没有 memory.db
}

type Config struct {
    DataDir  string
    Settings map[string]string
}

func Serve(cfg Config, tools []Tool, hooks []Hook, grants Grants) // 另起 goroutine 读 stdin，直到 shutdown 或 stdin 关闭
```

插件拿不到 `guiapp.App`，拿不到 `tool.Registry`，拿不到 Hub token。`Serve` 是唯一的 `main` 入口辅助函数。

协议：stdin/stdout 各一行一个 JSON 对象（NDJSON）。stderr 只写日志，不参与协议。宿主是客户端，sidecar 是服务端。最大一行 1 MiB，超出则杀死进程并记 `unhealthy`。

同一条连接要复用，不能做成「同时只有一个未完成请求」：

- SDK 用专门的 goroutine 读 stdin。读循环只解码和分发，不在 `Tool.Call` 里面阻塞。
- `call_tool` 在另一条 goroutine 里跑 `Call`。`health`、`hook_event` 和高级决定由读循环直接应答，所以 120s 的工具调用期间，大约 60s 一次的健康检查（2s 超时、连续 3 次失败才杀进程）不会把正在跑的调用算成失败。
- 宿主按 `id` 匹配响应。每个请求一个新 id。重复 id，或响应对不上未完成请求，都是协议错误，杀死进程。
- stdout 由 SDK 独占，写响应时加锁，一行一个对象。插件自己的日志、`fmt.Println`、进度，只许写 stderr。stdout 上读到非 JSON 行：杀死进程，状态 `unhealthy`，不把这一行当成功结果。
- 不采用「有未完成 `call_tool` 时暂停 health / hook」的做法。那会让观察者 hook 和高级决定在长调用期间消失，也和「按 id 复用」矛盾。

请求与响应：

```json
{"id":"1","method":"list_tools"}
{"id":"1","ok":true,"tools":[{"name":"echo","description":"...","input_schema":{},"required":["text"]}]}

{"id":"2","method":"call_tool","name":"echo","args":{"text":"hi"}}
{"id":"2","ok":true,"text":"hi"}

{"id":"3","method":"health"}
{"id":"3","ok":true,"status":"healthy"}

{"id":"4","method":"hook_event","event":{"name":"pre_tool_call","phase":"pre","tool":"read_file"}}
{"id":"4","ok":true}

{"id":"5","method":"shutdown"}

{"id":"ui-1","method":"ui_ready","port":43123}

{"id":"6","method":"hook_decide","event":{"name":"pre_tool_call","phase":"pre","tool":"read_file"}}
{"id":"6","ok":true,"deny":true}

{"id":"7","method":"hook_rewrite_args","event":{"name":"pre_tool_call","phase":"pre","tool":"read_file"},"args":{"path":"a.txt"}}
{"id":"7","ok":true,"args":{"path":"b.txt"}}

{"id":"8","method":"hook_rewrite_result","event":{"name":"post_tool_call","phase":"post","tool":"read_file","outcome":"ok"},"text":"original"}
{"id":"8","ok":true,"text":"rewritten"}

{"id":"9","method":"prompt_append"}
{"id":"9","ok":true,"text":"one extra section"}

{"id":"10","method":"session_context"}
{"id":"10","ok":true,"text":"short snippet"}
```

`hook_event` 是观察者，发出去就不管。响应里的 `deny`、`args`、`text`、`cancel`、`result` 一律丢弃，记 `hook_mutation_ignored`。没有对应授权时宿主不发送 `hook_decide`、`hook_rewrite_args`、`hook_rewrite_result`、`prompt_append`、`session_context`。没有 `tool.deny` 的插件收不到执行前的决定请求；它若订阅了观察者，只收到 `hook_event`。

高级响应超限、超时、`ok:false`，或不是合法 JSON：否决类视为不否决，改写类保持原文，不因此杀死进程。`call_tool` 和观察者路径上「stdout 非 JSON 行杀死进程」的规则不变。进程崩溃按调用分开结算，不能用一句「或」把两种结果混在一起。尚未开始执行的宿主工具，在 `hook_decide` 或 `hook_rewrite_args` 期间超时或进程崩溃：不否决，保持原参数，执行该宿主工具。同一进程上已经在跑的插件 `call_tool`：按第 6 节记 `dynamic_effect_execution_unknown`，不编造它的结果。不要把还在等决定或改写、尚未开始的宿主工具记成 unknown。stdio 按 `id` 复用，一次崩溃可以同时打断这两类调用，两类结果各自结算。崩溃发生在 `hook_rewrite_result` 时，结果保持 `Succeeded`，模型看到的是执行得到的原文，不要改成 `Unknown`。

`ui_ready` 由 sidecar 在监听成功后主动发出，不是宿主请求的响应。宿主没有发过这个 `id`。分流时按 `method` 收下，不要把它当成「响应对不上未完成请求」而杀死进程。消息里只有端口，不接受插件自选的 URL 或主机名。宿主永远自己拼 `http://127.0.0.1:<port>/`。带了 `url` / `addr`，或端口不在 1–65535，就拒绝挂载，记一条协议错误，工具进程继续跑。监听只许 `127.0.0.1:0`，由 SDK 绑定，插件作者不选地址。没有 `ui.enabled` 的插件不发这条消息。

`ok:false` 时带 `error` 字符串，截断到 4 KiB。`call_tool` 的 `text` 宿主再截断到 256 KiB 后才进入模型结果。`ok:true` 的 `text` 就是收据，也是模型看到的成功结果。解析到的 `ok:false` 是已完成的失败，原因码 `plugin_tool_error`。进程丢失或这次调用超时仍是 unknown，不记成 `plugin_tool_error`。收口规则在第 6 节。

超时：

| 调用 | 时间 | 超时后 |
| --- | --- | --- |
| 握手 + 首次 `list_tools` | 10s | 杀进程，status=`unhealthy`，不发布工具 |
| `call_tool` | manifest，默认 30s，最大 120s | 杀进程。这次调用记 `dynamic_effect_execution_unknown`。不把半截 stdout 当成功，也不记成 `plugin_tool_error` |
| `health` | 2s | 记 unhealthy。连续 3 次失败后停进程并摘工具 |
| `hook_event` | 2s | 放弃这次观察，**不**杀进程（避免一个慢 hook 打掉工具进程），记日志。变异字段丢弃 |
| `hook_decide` | 每个持有者 2s | 仅 `tool.deny`。等齐每一个持有者。任一显式 `deny:true` 不执行。某一个超时、错误或进程崩溃：这一只不否决，不取消其余回复。尚未执行的宿主工具不记成 unknown |
| `hook_rewrite_args` | 每个持有者 2s | 仅 `tool.rewrite_args`。按插件 id 字节序升序套用。某一个超时、错误或进程崩溃：这一只保持它拿到的参数，不取消其余插件。最终参数只复验一次：参数契约加上执行期路径禁闭。`semanticCanonicalArguments` 与 `AllowsArguments` 不是路径牢笼。禁闭失败则不执行，不记成成功结果。不第二次 `Admit` |
| `hook_rewrite_result` | 2s | 仅 `tool.rewrite_result`。超时、错误或进程崩溃：结果保持 `Succeeded`，文本保持原文，不要改成 `Unknown`。新文本超过 256 KiB 则截断到该上限并带截断标记。宿主记录保留原文 |
| `prompt_append` | 2s | 仅 `prompt.append`。超时或错误：不追加。正文超过 4 KiB UTF-8 则拒绝这一段，不截断进提示 |
| `session_context` | 2s | 仅 `session.context`。超时或错误：不注入。正文超过 2 KiB UTF-8 则拒绝这一段 |
| `shutdown` | 2s | 进程树杀死 |
| `go build` | 10min | 进程树杀死，status=`build_failed` |

健康检查周期沿用现有 `StartHealthCheck` 的 60s 量级，但对 `go_module` 由 supervisor 自己打 `health`，不依赖没人调用的 `Bootstrap`。

崩溃：10 分钟内自动重启最多 3 次，之后停在 `unhealthy`，等用户点「重建」或「启用」。不要无界重启。

启动环境（白名单，不用 `os.Environ()`）：

- `PATH`、`SystemRoot`、`WINDIR`、`TEMP`、`TMP`、`COMSPEC`（仅 Windows 启动 exe 所必需的最小集）
- `GOMAXPROCS=1`
- manifest `settings` 里声明、且用户在安装时填入的键，前缀 `MACLAW_PLUGIN_SETTING_<KEY>`
- **不**继承 `MACLAW_*` 宿主变量、Hub token、provider API key、`GOPROXY` 用户私有值、git 凭据

编译环境（与上面的运行环境分开，且不继承用户的 `GOPROXY` / `GOPRIVATE` / `GOSUMDB`）：

- `GOCACHE`、`GOMODCACHE` 指向该次构建自己的缓存目录（在 `cache/` 下，按构建隔离）
- `GOTOOLCHAIN=local`
- `GOPROXY=off`
- `CGO_ENABLED=0`
- `GO111MODULE=on`
- `-mod=readonly`
- manifest 不能覆盖这些值。不允许 `file:` 代理，也不允许插件把 `GOPROXY` 设回公网

`GOSUMDB` 不设成 `off`。它也不是这道门的依据：本地 `replace` 不走 sumdb。真正挡住额外模块的是「扫到的 import 只有标准库和 SDK」加上 `GOPROXY=off` 与 `-mod=readonly`。编译过程不访问网络。

工作目录：sidecar 的 `cmd.Dir` 是安装根。编译沙箱是安装根下的 `cache/sandbox`，每次构建清空再复制，用完可删，不作为运行目录。SDK 的解压目录不在安装根里，见第 10 节的安全说明。

### 4. 安装、升级、停用、删除

安装步骤（supervisor，页面只调绑定）：

1. 解析来源。本地目录：复制树，跳过 `.git`、`bin/`、`cache/`。git：`git clone --depth 1` 到临时目录再复制；不允许 `file://` 以外我们不执行的传输，git 只接受 `https://` 和 `ssh://` / `git@`。用户提供的 zip：解到临时目录，拒绝 zip slip（路径清理后必须仍在目标根下）。「从目录安装」不走这三种取文件方式，先过第 9 节的企业门和签名校验，通过后得到的是同一形状的源码树，从下一步起与用户 zip 相同。来源不是 `enterprise_hub` 时，这一步之前调用 `RejectNonEnterpriseInstall`；挡住则返回 `enterprise policy only allows installing skills from enterprise Hub`，不复制、不编译。
2. 读 `plugin.yaml`。类型必须是 `go_module`。同 scope 同名视为升级，见下。
3. 计算 `source_sha256`。本地来源未信任则返回 `trust_required`，**停在这里，不调用 go**。对话框列出基础和高级每一项，写明本人接受风险；确认后把声明的高级名字写入信任记录的 `advanced_grants`。目录来源在这一步之前已经核对签名。若 `plugin.yaml` 的高级权限不是批准集的子集，返回错误 `advanced_permission_not_approved`，不写信任、不调用 go。子集则 `advanced_grants` 只写入交集，不弹出第二次高级权限确认。权限档位不跳过第 1 步的 `RejectNonEnterpriseInstall`。
4. 静态拒绝：插件 `go.mod` 里的任何 `replace`、`entry` 越界、module 行不一致、platforms 不匹配。import 扫描不在这一步用 `go list` 做，见第 5 节，在沙箱副本上做。
5. 工具链：`LookPath("go")` 失败则 `toolchain_missing`，文案明确写「未找到 Go 工具链。脚本、远程 MCP、本地 MCP、自然语言技能不需要编译器」。
6. 解析 `go version` 的输出，取出 `go1.X.Y`（或 `go1.X`）那个词，用标准库 `go/version` 的比较规则对 manifest 的语言版本。`go: "1.22"` 表示语言版本 1.22，也就是 `>= go1.22.0`。不要对整行做字符串前缀比较：真实输出是 `go version go1.22.x windows/amd64`，前缀对不上；按字符串比 `1.3` 和 `1.22` 也会比错。工具链低于 manifest，或 `go.mod` 的 `go` 行高于本机工具链：状态 `build_failed`，不调用 `go build`，不让 `GOTOOLCHAIN` 去下载。
7. 停掉该插件的进程树。若 `bin/plugin.exe` 已存在，把它改名为 `bin/plugin.exe.prev`。改名遇到共享冲突（Windows `ERROR_SHARING_VIOLATION`，包括 `TerminateCommandTree` 还没放开映像）：状态 `build_failed`，错误写明共享冲突，旧 exe 仍是启动目标，不开始编译。没有旧 exe 的首次安装跳过这一步。
8. 写 `state.json` status=`compiling`。把要哈希的源码复制进清空后的 `cache/sandbox`，按第 5 节扫 import 并注入本次 SDK replace，再 `go build -mod=readonly -trimpath -ldflags "-s -w" -o bin/plugin.exe.new`（非 Windows 用 `bin/plugin.new`）。成功：对 `.new` 算 `binary_sha256`，写入 `build-record.json`，再把 `.new` 换成正式的 `bin/plugin.exe`，删掉 `.prev`。失败：删除 `.new`，若有 `.prev` 则改回 `bin/plugin.exe`。两种结果都保留源码。成功之后才 `enabled=true`、拉起进程、`list_tools`，并由宿主发布契约。失败不发布。非 Windows 同样先编临时文件再替换，避免失败的链接截断上一份好的二进制。

升级 / 重新安装同一 `name`：先 `shutdown` + 摘工具，再覆盖源码（保留 `data/`），强制重编，不论哈希是否碰巧相同。用户点「重建」同样强制重编。

停用：`enabled=false`，`shutdown`，从语义目录移除该 plugin id 的全部 binding。不删目录。

启用：若哈希匹配则只启动；否则走编译。未信任不能启用。

删除：停进程，摘工具，删除整个安装目录（含 `data/`、`cache/`、`bin/`）。中央信任记录里该 scope+name 的条目删除。不删用户原始目录。

项目插件与用户插件同名：运行时只发布项目那份（与 `DiscoverAll` 一致）。页面上两行都可见，项目行标明 scope，用户行标明「已被项目同名插件覆盖，未加载」。

活跃项目目录：supervisor 在应用就绪后加载用户级。项目级只在当前助手 / 编程任务的 `projectDir` 上调用 `Discover`，不扫描磁盘上所有项目。切换项目时停掉上一项目的 sidecar（用户级不停）。

### 5. 自动编译与失效

`source_sha256` 覆盖安装根下**每一个文件**，按相对路径（斜杠）排序后，依次写入 `path`、换行、原始字节，再做一次 sha256。不算扩展名白名单。`//go:embed` 的 html、json、sql、图片和其他资源只要在安装根里，改它们就会改哈希。

不进入哈希、也不复制进沙箱的目录：`bin/`、`cache/`、`data/`、`logs/`、`.git/`。不哈希 `cache/sandbox`。安装根上宿主写的 `build-record.json` 和 `state.json` 也不哈希；同名文件若出现在子目录里，仍要哈希。

在这些文件里发现 `*.c`、`*.h`、`*.s`、`*.syso`（大小写不敏感）直接拒绝，状态 `build_failed`，不调用 `go`。纯 Go。

哈希和信任记录不一致：状态 `untrusted`，停住，不编译。用户重新确认这一份哈希之后才能编。安装和升级不走下面的短路，总是编译。用户没有改文件、只是重启 MaClaw：不编译。

```
if !enabled: status=disabled; return
if source_sha256 != trust record: status=untrusted; return
if build-record.success && build-record.source_sha256 == source_sha256
   && file exists && sha256(bin) == build-record.binary_sha256:
     start process
else:
     compile then start
```

编译器实际吃的是沙箱，不是安装根上的一次粗扫：

1. 清空 `cache/sandbox`，只复制上面被哈希的文件。
2. 用 `go/parser` 解析沙箱里每一个非测试 `*.go`（`*_test.go` 除外）。自己遍历文件，不用 `go/build`，也不调用 `go list`。构建标签不会把文件排除在扫描之外，这样 `import "C"` 藏在标签后面也会被看到。
3. 每个 import：路径是 `C` 则拒绝。路径是 `github.com/RapidAI/maclaw-plugin-sdk/plugin` 或其子路径则允许。第一段含 `.` 的其他路径拒绝（第三方模块）。其余路径只有在 `go env GOROOT` 的 `src` 下真实存在时才算标准库，否则拒绝。`go env` 不拉模块。
4. 从宿主嵌入的 `corelib/plugin/sdk`（`go:embed`）解压到本次构建独有的临时目录。这个目录不在插件安装根里，也不是跨构建复用的那棵树。沙箱 `go.mod` 只加这一条 `replace`，指向这次的副本。构建结束（成功或失败）删除该目录。
5. 记下沙箱哈希和刚解压的 SDK 哈希。然后才 `go build`。二者任一在 `go build` 返回前变了，中止，状态 `build_failed`，按第 4 节还原旧 exe。不把「编译前扫过安装根」当成编译器会遵守的允许列表。

`go.mod` 的 `go` 行用同一套 `go/version` 规则和本机 `go version` 比。更高则在调用 `go build` 之前就 `build_failed`。`GOTOOLCHAIN=local` 加上这次提前失败，编译阶段不会下载工具链。

### 6. 工具如何进入真正的 agent 路径

不要调用 `plugin.Bootstrap`。不要把 `go_module` 登记进 `tool.Registry`，也不要走 `pluginToolToRegistered`。那条路今天没有 GUI 消费者，本系列也不为 TUI 登记。`LoadAndStart` 碰到 `go_module` 不注册工具。TUI `DefaultPluginRegistry` 继续可以为 nil。`plugin add` 的语义不改。

`list_tools` 的 JSON Schema 不够。`BuildDynamicSemanticCatalog` 只投影带可信 `DynamicCapabilityContract` 的条目，没有契约的会被隔离，和未发布的 MCP 一样。只在 `ExecuteSelectionWithEffects` 里加一条臂也到不了：`DynamicProviderDescriptor.Project`（`corelib/tool/semantic_dynamic_provider.go`）对 `mcp` / `skill` 以外的 kind 直接返回 `dynamic provider kind %q is unsupported`；`executeSemanticDynamicProviderWithContext`（`guiapp/semantic_dynamic_providers.go`）对其他 kind 返回 `false`，调用落不进 `ExecuteSelectionWithEffects`；`tool.SelectionIsDynamic`（`corelib/tool/semantic_replan.go`）只有 `mcp` 和 `skill`，于是 `semanticReceiptIntakeRejection` 把外部效果打成 `external_effect_receipt_boundary_missing`。

投影按这条链做完，缺一环工具就不会出现在模型面前：

1. **宿主契约，不信插件自报的效果。** 在 `DynamicCapabilityContractPublisher` 上增加与 `publishAutoMCPToolCapability` 对称的 `publishAutoPluginToolCapability`。能力 id 由 `AutoPluginCapabilityID(pluginID, toolName)` 生成，形式 `x:plugin:<slug(pluginID)>:<slug(tool)>`，算法与 `AutoMCPCapabilityID` 相同（`corelib/agentservice/mcp_auto_capability.go` 的 slug 规则，前缀换成 `x:plugin:`），放在新文件 `corelib/agentservice/plugin_auto_capability.go`，避免和 MCP 的 `information.lookup` 混用。效果类固定为 `[]EffectClass{EffectExternalEffect}`。忽略 `list_tools` 里的 `read_only` / `readOnlyHint`。不调用 `openLookupEffectsForTool`。命名空间上限 `SetExternalCapabilityCeiling("plugin", []EffectClass{EffectExternalEffect})`，和 MCP 的命名空间上限是同一类宿主旋钮。`TrustTier` 用 `TrustTierUnreviewed`。`ObservedBindingDigest` 由宿主对闭合后的调用 schema 计算。`StableBindingKey` 含插件 id、能力 id、工具名，不含 schema 摘要，这样措辞微调不旋转进行中的 grant；schema 或效果变化仍通过 `Contract.Digest()` 和 `Project` 里的 `SchemaDigest` 让旧选择失效。契约注册键的 kind 是 `"plugin"`，不是 `"mcp"`。`semanticInstalledMCPInventory` 继续只拉 MCP，不把插件塞进那个快照。
2. **`Project` 接受 `plugin`。** `DynamicProviderDescriptor.Project` 的 kind 白名单加上 `plugin`。`ModelFunction` 为空时，用 `InstalledPluginModelFunctionName(providerID, implementationID)` 得到 `plugin__<id>__<tool>`，适配器前缀 `installed-plugin:`，写法和 `InstalledMCPModelFunctionName` / `installed-mcp:` 相同，放在 `corelib/tool/semantic_model_name.go`。不走 `AllowReviewedDynamicPrompt`。插件不能自己指定模型可见名。
3. **`SelectionIsDynamic` 加上 `plugin`。** 这样 `semanticReceiptIntakeRejection` 对插件返回空。不要把插件加进 `semanticHostObservedExternalSelection` 的四个适配器。效果类是 `EffectExternalEffect`，所以 `SelectionRequiresExternalReceipt` 为真，调用进入 `coordinateUnifiedSemanticExternalEffect`。进入协调器只说明要记账。插件调用是请求/响应，与 `x:mcp:` 工具同一形状，返回正文就是收据。它不靠另一张收据收口。同步观察和失败原因见下面第 9 步。若 `executeSemanticDynamicProviderWithContext` 没有接住这次选择，内层 `semanticReceiptBoundaryMissing` 仍会拒绝，调用不会掉进遗留文本分发。
4. **目录条目。** `semanticDynamicInventory` 增加 `pluginEntries`。`semanticDynamicInventoryFamilies` 和 `semanticDynamicInventoryForPrincipal` 都填它，覆盖族 `Kind: "plugin"`。开关关闭时不填这一族，也不要把整个目录标成不完整。一个插件正在编译时，只有 plugin 族是 `provider_not_ready`，顶层 `coverage.State` 仍是 `Complete`，避免 `codingDynamicCatalogForIdentity` 和 MCP 调用被一笔未完成的编译挡掉。`semanticDynamicCatalogRejectionForSelection` 按 kind 取族；再加一个与 `observedMCPCallSurvivesSiblingNotReady` 对称的判断，让已经观察成功的插件调用不必等另一个还在编译的插件。
5. **挂上绑定，不改执行函数的签名。** `BuildDynamicSemanticCatalog` 仍只收 MCP 和 Skill 切片。新增 `AttachPluginDynamicProviders(catalog, entries, caller)`：对每个有契约的条目做 `ProjectPluginDynamicProvider`（与 `ProjectMCPDynamicProvider` 同级，`corelib/agentservice/dynamic_semantic_catalog.go`），把 `PluginToolBinding` 和 `PluginToolCaller` 放进 `dynamicSemanticRuntimeBinding`。没有契约的条目隔离，不报错拖垮整份目录。`ExecuteSelectionWithEffects` 的参数列表不变，所以 `hopjit_dynamic.go`、`coding_durable_dynamic_surface.go` 和 hub mobile 那些只传 MCP/Skill 的调用点不用改；它们的目录里没有 plugin 绑定时代码路径与现在一致。dispatch 闭包在现有的 host / mcp / skill 之后增加 plugin 臂，且仍在 `CanonicalizeSelectionArguments` 成功之后：调用 `CallBoundPlugin`。绑定对不上（`dynamicSemanticProviderMatches` 失败，或 plugin 臂没有 caller）返回 `dynamic_binding_stale`，与 MCP 臂的最后一条失败相同。不要在插件里再发明重试去绕过 `semanticRouteAuthorityLossResult`。
6. **GUI 门。** `executeSemanticDynamicProviderWithContext` 的 kind 判断接受 `plugin`。它用 `semanticDynamicInventoryForPrincipal` 重建目录：先 `BuildDynamicSemanticCatalog(mcpEntries, skillEntries)`，再 `AttachPluginDynamicProviders`。kind 不是 mcp、skill、plugin 时仍返回 `false`。
7. **桌面助手这一轮要发出需求，工具才会被渲染。** 目录建在 `IMMessageHandler.semanticPlanForTurnWithContextAndClassificationAndAttachmentsWithSession`（`guiapp/semantic_tool_routing.go`）里现有的 `BuildDynamicSemanticCatalog(dynamicInventory.mcpEntries, dynamicInventory.skillEntries)` 之后，同一函数紧接着 `AttachPluginDynamicProviders`。provider 并进列表之后，`semanticNeedsWithInstalledPlugins` 为每个就绪的 `kind=plugin` 提供者加一条可选需求：id `need:~installed-plugin:<capability>`，能力就是 `AutoPluginCapabilityID`，`Required: false`，证据 `installed_plugin`。这不是 `information.lookup`，也不进 `semanticNeedsWithContractOnlyGraft`。可选需求在 `ToolPlanner.Plan` 里仍会被规划；没有提供者时记入 `Omitted`，不让整个回合失败。选择预算裁掉某个插件时同样不失败。用户在句子里点名该工具时，在 `semanticNamedProviderNeeds`（`guiapp/semantic_provider_pin.go`，今天只匹配 `kind == "mcp"`）旁边增加 `semanticNamedPluginNeeds`：必需需求 `need:~named:` + 能力 id，pin 的 `Kind` 是 `plugin`。不要把插件塞进 MCP 的 matcher。`semanticExternalCapabilityVocabulary` 已经收集 `x:` 前缀，插件能力会随同一轮的词汇表种进规划注册表。
8. **编程回合默认看得到这一片，但没有 `coding.tools` 时不选用。** `codingDynamicCatalogForIdentity`（`guiapp/coding_dynamic_catalog.go`）今天调用 `semanticDynamicInventoryForPrincipal` 后只把 `mcpEntries` 和 `skillEntries` 交给 `BuildDynamicSemanticCatalog`。它必须同样调用 `AttachPluginDynamicProviders`，否则共享库存里的插件条目会在这一层被丢掉。没有 `coding.tools` 时，`codingDynamicCapabilityNeeds` 仍只来自 `semanticCodingCapabilityRule`，不加入 `x:plugin:`。`BuildDynamicSemanticCatalog` 的注释写明：没有需求的能力不会渲染。因此快照里有这些提供者，规划器不会选中它们，模型也看不到 `plugin__…`。这是授权缺席时的行为，不是「编程回合永远不调用插件」。授予 `coding.tools` 的那一只插件，由 PR7 在 `coding_dynamic_catalog.go` 里只为它补上 `x:plugin:` 需求；不放宽整张表，也不靠工具名匹配放进别人的插件。编程子代理的 `ExecuteTool` 仍不发 hook，见第 7 节。`prompt.append` 和 `session.context` 在编程回合里也要同时持有 `coding.tools` 才注入。
9. **一次收口：返回正文就是收据。** `synchronousDynamicEffectObservation`（`corelib/agentservice/dynamic_effect_coordinator.go`）今天只对 kind `mcp` 或 `skill` 继续看能力，并且会先调用 `reviewedMCPEffectDefersObservation`。kind `plugin` 在读前缀之前就返回假。于是 `coordinateUnifiedSemanticExternalEffect` 把已经返回的调用记成 `SemanticExternalEffectAwaitingReceipt`，原因 `dynamic_effect_awaiting_receipt`。`executeDynamicExternalEffect`（`corelib/agentservice/dynamic_semantic_execution.go`）再用 `[system rejected] dynamic_effect_awaiting_receipt` 换掉 sidecar 正文。插件没有后续收据生产者，这一行会停在 awaiting。桌面循环接着再完成一次：`usesUnifiedDynamicEffectCoordinator`（`guiapp/im_agent_loop_shared.go`）只接受 `mcp` 和 `skill`，`executeCoordinatedSemanticToolCall` 因此跳过 `finishCoordinatedDynamicDispatch`，落到 `CompleteWithArtifacts` / `CompleteWithArtifactPayloads`。该分支的注释写明，内层协调器已经提交了这次 host call，再完成一次会破坏单向状态，或把 awaiting 收成假成功。

   改法按现有函数插入，不新造协调器类型：

   - `synchronousDynamicEffectObservation`：kind 为 `plugin` 且 `FitProof.MatchedCapability` 具有 `x:plugin:` 前缀时直接返回真。这个前缀就是 `AutoPluginCapabilityID` 的前缀，不复用 `autoMCPCapabilityPrefix`（`x:mcp:`）。不要为插件调用 `reviewedMCPEffectDefersObservation`。那张表只有已审核 MCP 契约。`ok:true` 的正文走已有的 `observeSynchronousDynamicExternalEffect`：先把 dispatch 记成 awaiting（`SettleExternalEffectReceipt` 只接受这个状态），再结成 `SemanticExternalEffectSucceeded`，收据摘要是这段正文的 `SchemaDigest`。`executeDynamicExternalEffect` 在 `DynamicEffectReceiptAccepted` 且未对账时返回 `dispatchedResult`，`Succeeded` 为真，原因码 `dynamic_effect_observed`。模型结果就是 sidecar 的 `text`。
   - `usesUnifiedDynamicEffectCoordinator`：在其余检查都通过时，kind `plugin` 也返回真。其余检查是：`semanticSelectionIsDynamic`、`semanticDynamicSelectionRequiresReceipt`、协调器实现 `UnifiedSemanticEffectCoordinator` 且 `UsesSemanticExecutionCoordinator()`。桌面插件调用走这条统一协调器（`SemanticCoordinator != nil`，从而进入 `coordinateUnifiedSemanticExternalEffect`）。`CoordinateDynamicExternalEffect` 里没有 `SemanticCoordinator` 的遗留账本分支不会调用 `observeSynchronousDynamicExternalEffect`，插件不走那条分支。
   - 因此 `executeCoordinatedSemanticToolCall` 对插件结果只调用 `finishCoordinatedDynamicDispatch`。成功且非 awaiting、非 unknown 时，该函数推进工具面，模型看到正文。不要再调用 `CompleteWithArtifacts` 或 `CompleteWithArtifactPayloads`。
   - 解析到的 `ok:false`（带 `error`）是已完成的失败，与 MCP `*mcphttp.ToolCallError` 同类，不是还在等收据的变更。`CallBoundPlugin` 对这种响应返回带类型的错误；只有 `ok:true` 才返回 `(text, nil)`。不要把失败正文当成 nil 错误的字符串交回去，否则 `completedDynamicToolResultFailure` 今天对 kind `plugin` 返回假，同步观察会把这段失败收成成功。`dynamicSemanticDispatchErrorForExternal` 为 kind `plugin` 的这个错误返回原因码 `plugin_tool_error`（新常量，放在 `dynamicMCPToolErrorReason` 即 `"mcp_tool_error"` 旁边，不复用 MCP 的原因码），结果文本是 `Error: ` 加上截断后的 `error`。`coordinateUnifiedSemanticExternalEffect` 把它记成 `SemanticExternalEffectFailed`。`executeDynamicExternalEffect` 在 `dispatchedErr != nil` 时走这条确定性结果，不落到 `dynamic_effect_execution_unknown`。解析到的 `ok:false` 必须在 `observeSynchronousDynamicExternalEffect` 之前映射成带类型的错误，协调器才把这次调用结成 `SemanticExternalEffectFailed`，而不是按成功正文做收据摘要。选择 `finishCoordinatedDynamicDispatch` 还是 `CompleteWithArtifacts` 的条件是调用方 `executeCoordinatedSemanticToolCall` 里的那个 `if`（今天在 `result.ReasonCode == "mcp_tool_error"` 旁边），不是 `finishCoordinatedDynamicDispatch` 函数体内部的分支。该函数只收口已经提交的动态结果，自己不调用 `Complete`。`plugin_tool_error` 同时写进这个调用方条件和 `settledInstalledMCPToolRejection`（今天只认 `mcp_tool_error`）。只写进函数内部，已完成的 `ok:false` 仍会落到 `CompleteWithArtifacts`，把协调器已经结清的收据再完成一次。这个原因码只用于已经执行完的插件 `call_tool`。执行前的否决不用它，见第 7 节。
   - 进程丢失，或 `call_tool` 超时，仍是 unknown（`dynamic_effect_execution_unknown`）。这与 `guiapp/local_mcp_client.go` 里 `CallTool` 的划分相同：解析到的工具拒绝记具名失败，超时或进程已死保持未知。这两种错误不要映射成 `plugin_tool_error`。`usesUnifiedDynamicEffectCoordinator` 为真时，`result.Unknown` 已经在收口条件里，unknown 同样只经 `finishCoordinatedDynamicDispatch`，并且保持 retire-only。
   - 能力前缀不是 `x:plugin:` 的插件选择不走同步观察。

测试（PR2）：发布过契约的插件工具被 `CatalogRenderer` 渲染成 `plugin__<id>__<tool>`，准入通过后只经过 `CallBoundPlugin`，且发生在 schema 校验之后。`echo` 返回的 `text` 就是成功的工具结果：`Succeeded` 为真，原因码 `dynamic_effect_observed`，不是 `dynamic_effect_awaiting_receipt`。解析到的 `ok:false` 正文是失败的工具结果，原因码 `plugin_tool_error`，不是 awaiting，也不是第二次 `CompleteWithArtifacts`（admission 只经 `finishCoordinatedDynamicDispatch` 收口）。把选择里的插件 id 改成目录中没有的值，得到 `dynamic_binding_stale`，sidecar 不被调用。没有契约、只有 `list_tools` schema 的条目不出现在 `Providers` 里。

一方 `EntryPointProvider` / `native` 保持现状：没有生产调用者，本文不补注册，也不把它们编成 sidecar。

### 7. Hooks

没有高级授权时，事件只有下面两个观察者，而且都在准入已经成功、工具即将真正执行的时候才发。拒绝不是观察对象。高级请求见本节后半和 Key Decision 17；没有对应授权时宿主不发送。

| 事件 | 何时 | 载荷 |
| --- | --- | --- |
| `pre_tool_call` | 下面写明的「即将执行」点 | `tool` 名、`phase=pre`。不含参数原文 |
| `post_tool_call` | 从同一点 `defer`，拿到本次执行结果之后 | `tool`、`phase=post`、`outcome`（只有 ok / error）。不含结果正文 |

不要把 `pre_tool_call` 放在 `executeToolCallWithExecutionContext` 的入口或开头。`stale_surface` 在 `ExecuteToolCallWithContext` 里就返回了，根本不会进那个函数。grant 和 intake 也不在那个函数的前半段：`selection_not_authorized`、`semanticIntakeRejectReason`、`semanticReceiptIntakeRejection` 都在 `executeSemanticToolCallWithEpoch` 内部返回。协调路径上，`executeCoordinatedSemanticToolCall` 的 `coordinator.Admit` 失败会走 `semanticRouteAuthorityLossResult`。这些都先于工具执行。

桌面语义工具的插入点：

- 协调路径：`Admit` 成功，并且 `HostCallAcquireTerminal` 没有把这次调用当成已结束的重放之后，在 `ExecuteAdmitted` 的闭包里、调用 `executeBoundSemanticSelectionCanonicalWithContext` 之前走下面的授权顺序，其中观察者 `pre_tool_call` 在执行前，`post_tool_call` 从同一点 `defer`。`Admit` 之前的参数拒绝、`pauseUnconfirmedMCPServerWrite`、以及 `semanticRouteAuthorityLossResult`，都不发。
- 非协调的 journal 路径：`MarkAdmitted` 成功且规范参数已经通过之后，调用 `executeSemanticToolWithCanonical` 之前走同一顺序。规范参数错误是拒绝，不发。

`executeToolCallWithExecutionContext` 里其他**即将执行工具**的分支（文件伴读宿主工具、遗留工具、客户端工具等）在真正调用前发 `pre`，返回后发 `post`。这些分支上的拒绝不发：`terminalDocumentToolDenial`、`sessionTurnDeniesTools`、伴读工具被关掉、`rejectManagedInstalledMCPSpent`，以及函数后半段里直接返回拒绝文本、没有执行适配器的路径。

明确不发 hook、也不发高级决定的结果：`stale_surface`、`selection_not_authorized`、`semanticIntakeRejectReason`、`semanticReceiptIntakeRejection`（含 `external_effect_receipt_boundary_missing`）、`semanticRouteAuthorityLossResult`。SDK 的观察者 `Event.Outcome` 没有 `rejected`。拒绝路径不让插件看见这次调用。宿主的拒绝不能被翻成允许。这不是一项可以授予的权限。

分发点在 `guiapp/im_agent_loop_shared.go` 的上述插入点，发送在 `guiapp/plugin_supervisor.go`。两处在发出变异请求之前都要看本机 `advanced_grants`。PR2 只发观察者。PR7 才在授权存在时发出决定和改写。顺序在宿主已经允许、即将执行时：

1. 持有 `tool.deny` 才发 `hook_decide`。没有这项授权时不发决定请求。等齐每一个持有者，每个最多 2s。任一显式 `deny:true` 则不执行，不编造成功结果。某一个超时、错误或进程崩溃记为不否决，不取消其余仍在等待的回复。全部到齐或各自超时之后才进入下一步。看到第一个「不否决」就执行，会漏掉后到的 `deny:true`。显式 `deny:true`，或第 2 步的路径禁闭失败，都还没执行宿主工具。协调路径返回 `Unexecuted: true`，让 `ArgumentRejectionWithoutEffect` 为真，然后 `RetractUnexecuted`，并且在调用方那个送进 `finishCoordinatedDynamicDispatch` 的 `if` 之前返回。今天这条收回写在 `!usesUnifiedDynamicEffectCoordinator` 后面；kind `plugin` 会使该函数为真，所以这条门不能挡住执行前否决。不要 `CompleteWithArtifacts`。不要把这次结果标成 `Unknown`、`plugin_tool_error`、`mcp_tool_error` 或 `*_binding_stale`：那些码会走进收口，而动态协调器还没提交，`Admit` 行会一直停在 running。journal 路径没有 `RetractUnexecuted`（`hostCalls` 只有 `MarkAdmitted`、`Complete`、`MarkUnknown`）。`MarkAdmitted` 之后必须仍调用 `Complete`，把否决文本写进去。不要 `MarkUnknown`，也不要在 `Complete` 之前返回。
2. 持有 `tool.rewrite_args` 才发 `hook_rewrite_args`。按插件 id 的字节序升序逐个套用，每个最多 2s。后一个插件看到的是前一个留下的参数；第一只看到的是宿主原文。某一个超时、错误或进程崩溃则这一只保持它拿到的参数，不取消其余插件。全部套用完后，对最终参数只复验一次，然后才进入第 4 步。不第二次调用 `SQLiteSemanticExecutionCoordinator.Admit`，也不再跑 `HostCallAcquireTerminal`：这次尝试在发 hook 之前已经判定不是已结束的重放。复验有两段，仍是同一次检查。任一段失败则不执行，不把这次调用记成成功的工具结果。第一段是参数契约，必要，但不是路径牢笼。语义选择再跑 `sharedAgentLoopCallbacks.semanticCanonicalArguments`（`guiapp/im_agent_loop_shared.go`），它以 `tool.CanonicalizeAuthorizedInvocationArguments`（`corelib/tool/semantic_parameters.go`）结束。那个函数核对 schema 和授权是否仍新鲜，再 `ValidateAuthorizedInvocationTargets`。`classifyParameterReference` 只认 `artifact:`、`file://`、`location:`、`target:`。普通路径和 shell 命令字符串不是 target。非语义的遗留工具再跑 `legacySurface.AllowsArguments`（`guiapp/legacy_tool_surface.go`）：它只拒绝未知的顶层字段名，嵌套或非对象载荷返回 nil，失败文案仍是 `legacyToolArgumentDeniedText`。`semanticShellInvocationArgs` 只清洗别名，不关路径。第二段在执行之前，对改写后的规范参数做执行期禁闭。文件系统工具对每一个路径参数调用 `resolvePathInsideWorkspace`（`guiapp/trusted_fs_path.go`），并使用该处理器今天已经使用的拒绝：读是 `trustedFileReadResolvePath`，写是 `trustedFileWriteResolvePath`，删除是 `fileDeleteTargetReady`（它先走 `trustedFileWriteResolvePath`）。工作区外、空路径、没有工作区，都停。Shell 在执行前重新套用 `executeTrustedShell`（`guiapp/semantic_shell_execute.go`）里的五道守卫：`RejectRawSSHCommand`、`RejectShellDatabaseCLI`、`RejectBroadBrowserKillCommand`、`RejectBrowserSideEffectHTTPCommand`、`RejectShellBrowserAutomationCommand`。改写后的命令若点名一条路径，而 `resolvePathInsideWorkspace` 相对这次绑定的工作区会把它判到外面，则拒绝，不执行。留在工作区内的相对路径不拒绝。会解析路径的遗留工具走同一禁闭。只过 `AllowsArguments` 不算通过。禁闭失败与显式否决同一处置，见第 1 步：协调路径 `RetractUnexecuted`，journal 路径仍要 `Complete`。
3. 订阅了 `pre_tool_call` 的插件收到观察者 `hook_event`。不含参数原文。发出去就不管。响应里的变异字段记 `hook_mutation_ignored` 后丢弃。
4. 执行工具。
5. 从同一点 `defer` 的观察者 `post_tool_call`。不含结果正文。
6. 持有 `tool.rewrite_result` 才发 `hook_rewrite_result`。这一步在 `executeBoundSemanticSelectionCanonicalWithContext` 已经返回之后，只改 `SelectionExecutionResult.Result`。不要在 `dispatch()` 返回前改写那段字符串。`observeSynchronousDynamicExternalEffect` 已经用 dispatch 原文做了收据摘要；再调用 `SettleExternalEffectReceipt` 会得到 `dynamic external effect observation conflict`（核对在该函数的摘要比较上，错误字符串在随后的 return）。超时、错误或进程崩溃：结果保持 `Succeeded`，文本保持原文，不要改成 `Unknown`。新文本上限 256 KiB。模型看到截断后的新文本。协调路径的收据，以及 journal 路径交给 `Complete` 的字符串，都保留原文。

观察者对所有订阅且进程 healthy 的插件并行发送，等最多 2s。任一观察失败不影响工具结果。高级请求只发给持有该项授权的插件。`tool.deny` 与 `tool.rewrite_args` 都要等齐每一个持有者，每个最多 2s，规则在上面两步。单行仍是 1 MiB。慢的 `Call` 不挡住这些消息。尚未执行的宿主工具在决定或改写参数期间崩溃：不否决，保持原参数，执行该宿主工具。已经在跑的插件 `call_tool` 按第 6 节记 unknown，不编造它的结果。

`prompt_append` 和 `session_context` 不是逐次工具事件。宿主函数 `appendPluginPromptGrants` 在安全段已经写进提示之后追加，不删除、不重排那些段。它对同一字符串的第二次调用是空操作：已经有这一节就原样返回，不再向插件要一次。这是防双份的后盾，不是把调用点放在围栏前面的理由。围栏路径只在围栏写完之后调用一次，不要在 `systemPromptWithTaskAnchor` 里面再调。`RefreshAfterToolExecution` 的语义刷新和 `leaveLightProfileForUnsafePetition` 都是先 `systemPromptWithTaskAnchor(refreshedSystemPrompt(...))`，再 `ensureTurnGrantPromptFence`，再 `ensureContentRetrievalOrderPrompt`。这两道函数都往末尾追加。插件节只接在第二道之后。不走这两道围栏的路径，只在 `systemPromptWithTaskAnchor` 的末尾调用一次。`UpgradeLightPromptToFull` 和非语义刷新都是这样：它们只赋值 `systemPromptWithTaskAnchor(refreshedSystemPrompt(...))`。启动路径 `guiapp/im_agent_loop_start.go` 不调用 `systemPromptWithTaskAnchor`。那里在两道围栏之后，还有会话上限和能力扩展两段追加。插件节只接在这两段之后，调用一次。对持有 `prompt.append` 的插件要一段，超时则不追加，超 4 KiB 则整段拒绝。`session.context` 在该 owner turn 第一次建成提示时要一次，不在 `beginOwnerTurnWindow` 里要。超时或超 2 KiB 则这一次不注入。之后的刷新重放已经收下的 `prompt.append` 与短文字节，不再向插件要第二次。重放不会拆掉多出来的第二份，所以不能靠重放来纠正双份追加。不能把 `memory.db` 交给插件。编程回合不走上面的助手围栏。函数由 PR7 提供。调用点在 PR8：`codingSubAgentCallbacks.BuildSystemPrompt` 里每一次 `cachedSystemPrompt` 赋值之前，以及缓存已经有值时的提前返回（约 1839、1862、1875、1947 行，提前返回约 1815 行）。提前返回要做同一次注入判断，否则 horizon 先缓存的提示会让主路径永远看不到这一节。只对同时持有该项授权与 `coding.tools` 的插件追加。`remoteCodingCallbacks.BuildSystemPrompt` 不注入。

不在本设计发 `on_message`。`hooks` 里的其他名字解析时拒绝，避免插件以为自己订阅成功。`permissions` 里的未知名字同样解析失败。

编程子代理的 `emitToolStartedEvent` / `ExecuteTool` 不接。`coding.tools` 不改变这一点。文档和代码注释写明，避免测试只覆盖桌面漏斗却声称全局生效。

### 8. GUI

飞出菜单今天在 `guiapp/frontend/src/components/layout/SidebarNavRail.tsx`：

```tsx
const extensionsMenuItems: SystemMenuItem[] = [
    { id: 'skills', icon: <SkillsIcon />, label: t('skills'), visible: true },
    { id: 'mcp', icon: <MCPIcon />, label: connectorsLabel, visible: true },
];
```

`onSelect={switchTool}`。高亮是 `extensionsActiveId = navTab === 'skills' || navTab === 'mcp'`。触发按钮在 `SidebarNavRailPieces.tsx` 的 `SemanticNavItem id="extensions"`（`data-testid="sidebar-extensions-nav"`）。图标：技能是 `SkillsIcon`（闪电），连接器是 `MCPIcon`（连线），都在 `SidebarNavIcons.tsx`。

新增第三行，不新增 rail 图标：

- `id: 'plugins'`
- 新图标 `PluginRailIcon`（拼图，18px，与另外两个同一 stroke 风格）
- 文案：`Plugins` / `插件` / `插件`，走 `localizeText`，与 `connectorsLabel` 一样不要只依赖可能缺失的 `t()` 键
- `visible` 受 `PluginsEnabled` 控制。开关关时不渲染该行，飞出仍只有技能和连接器
- `extensionsActiveId` 和 `SemanticNavItem` 的 `active` / `current` 加上 `navTab === 'plugins'`

页面族与技能、连接器相同：

| 现有 | 新 |
| --- | --- |
| `components/pages/SkillsPage.tsx` 包 `SkillsManagementPanel` | `components/pages/PluginsPage.tsx` |
| `components/pages/MCPPage.tsx` 包 `MCPManagementPanel` | 面板不放进 `SkillsManagementPanelView.tsx`（该文件已经过大） |
| `App.tsx` `navTab === 'skills'` / `navTab === 'mcp'` | `navTab === 'plugins'` |
| `appLazyComponents.ts` 懒加载 | 同样懒加载 `PluginsPage` |
| `mainTopHeaderTitle.ts` 技能用 `t('skills')`，MCP 用 `'MCP'` | 插件用本地化「插件」 |
| `utils/guiNavLink.ts` 的 `GUI_NAV_IDS` 含 `skills`、`mcp` | 增加 `plugins`，`kind: "tool", tool: "plugins"` |
| `corelib/guinav/link.go` 与上面的 id 必须同步 | 增加 `"plugins"` |

面板文件：`guiapp/frontend/src/components/plugins/PluginManagementPanel.tsx`。布局对齐技能页和 MCP 页的「一页管一类」，而不是 MCP 页内部的 local/remote/marketplace 三 tab 再套一层。信息架构：

- 顶栏：标题「插件」，主按钮「安装」，次按钮「打开用户插件目录」。本页调用已登录的 `GET /api/v1/plugins`，不调用未登录列表，也不把购买接口当发现。HubCenter 行里，`owned` 为假且 `pricing` 不是 `free` 时放「购买」，不放「从目录安装」；购买成功后 `owned` 为真，再出现安装。公开免费、已经拥有，或企业 Hub 已授权的行放「从目录安装」。按钮的下载与授权在 PR7；本页不调用 `/api/admin/plugin-catalog`
- 空态：短句「还没有插件。」加安装按钮。不要嵌进技能空态
- 列表行：名称、版本、scope（用户 / 项目）、状态徽章、工具个数、最后错误一行
- 详情：描述、module、entry、sdk_api、源码哈希前缀、pid、编译耗时、已订阅的观察者 hook、本机 `advanced_grants`、来源是本地还是目录、日志尾部
- 行操作：启用、停用、重建、删除、打开源码目录、查看日志。行上有已运行的界面时再加「打开界面」，它只聚焦预览区的 `plugin` 模式并选中该插件。安装、启用、停用仍留在这一页。预览区只是运行时页面
- 安装对话框：用户自己提供的来源仍是三选一（本地目录 / git URL / zip 文件）。「从目录安装」不进这个三选一，也不克隆 `source_url`，也不把下载到的 zip 改记成这三选一来跳过批准集。scope 二选一（用户 / 当前项目；没有项目时项目选项禁用）。本地确认框用 `useDialog().showConfirm` 列出基础和高级每一项权限，文案写明这台电脑上的人接受风险，以及「将编译并运行这份源码」，并展示解包后的源码哈希。确认才授予声明的高级权限。目录安装仍展示哈希并在编译前核对签名，但不再把高级权限做成第二次确认；上架冻结的批准集就是那次决定。购买、目录签名、企业授权都不会跳过哈希确认，也都不是本机信任
- 信任未授予：行状态「未信任」，按钮「查看并信任」。确认框用现有 `useDialog().showConfirm`（技能危险安装同一套），不用 `window.confirm`。本地的这一框同样列出每一项权限
- 编译中：行内进度，禁用重复安装同一 name

Wails 绑定（`guiapp.App` 导出，前端从 `wailsjs/go/main/App` 调用，与 `MCPManagementPanel` 一致）：

- `ListGoPlugins() []GoPluginInfo`
- `InstallGoPlugin(req GoPluginInstallRequest) GoPluginInstallResult`（结果可含 `trust_required`）
- `ConfirmGoPluginTrust(name, scope, sourceSHA256 string) error`
- `EnableGoPlugin` / `DisableGoPlugin` / `RebuildGoPlugin` / `RemoveGoPlugin`
- `TailGoPluginLog(name, scope string) string`

事件：`go-plugin-state`，页面 `EventsOn` 刷新。编译在后台 goroutine，绑定立即返回 `status=compiling`，完成再推事件。不要让 WebView 同步等 10 分钟编译。

测试必须改：`SidebarNavRail.test.tsx` 现在点开扩展菜单并断言 `extensions-menu-skills`、`extensions-menu-mcp`，且 `extensions-menu-tokenbank` 不存在。开关打开时增加 `extensions-menu-plugins`；开关关闭时该项不存在，原有两项仍在。

`switchTool('plugins')` 走现有工具页分支即可，不新写导航事件。`maclaw://nav/plugins` 由 `GUI_NAV_IDS` 自然接通。

### 8.1 插件界面（助手预览区）

没有界面的插件与现在的设计相同：只注册工具，预览区不增加标签。界面是可选项。

现成的预览壳只有一个，不另做一套。`guiapp/frontend/src/components/ai/AssistantPreviewPane.tsx` 里 `PreviewPaneMode` 今天是 `"workflow" | "code" | "agent" | "conflict" | "browser"`。`availableModes` 只在对应表面真的打开时才推入：冲突、浏览器、智能体、流程、源码（约 487–492 行）。`PreviewTabRail` 是预览区右缘的竖向标签（`mc-assistant-preview-mode-tabs`），注释写明 tab 加关闭按钮。多于一个模式时才渲染各模式按钮；只开一个表面时，同一 class 只留关闭按钮（`--single`）。整个窗格是 `position: absolute; right: 0` 的右侧覆盖层。关掉某个模式只收起该表面。这个窗格由 `AIAssistantPanel` 挂上，欢迎页用 `concealed` 盖住但不卸载。

插件模式加在这条轨上，不放到聊天顶栏，也不新开原生窗口：

1. `PreviewPaneMode` 增加 `"plugin"`。`plugins_enabled` 为开，且至少有一个已信任、已启用、正在运行、`ui.enabled` 的插件时，才把 `"plugin"` 推入 `availableModes`。否则没有这个标签。`cloudMode` 为真时不推入。云端 cover、文件伴读窗口、编程 `ExecuteTool` 都不挂这个模式。
2. 多个表面同时开着时，右缘竖轨上出现与浏览器、源码同一族的「插件」标签。点它会打开预览（若预览原先关着）。只有这一个表面时，沿用现有的单模式轨：右缘只有关闭，不另画一颗模式按钮。关闭只隐藏该表面，不停止 sidecar。
3. 用户说的「顶上按钮」是这个模式内部的顶栏，不是聊天标题栏上的新控件，也不是右缘竖轨。顶栏为每个正在运行且声明了界面的插件放一颗按钮，文案是 `ui.title`，空则用插件 `name`。只有一个插件时顶栏只显示标题，不再放一排只有一颗的按钮。当前插件的页面占满顶栏以下的区域。
4. 管理页「打开界面」聚焦这个模式并选中对应插件。预览若关着就打开。安装、启用、停用、删除仍在管理页。

传输与隔离：

```mermaid
sequenceDiagram
  participant C as sidecar
  participant S as GoModuleSupervisor
  participant P as AssistantPreviewPane
  C->>C: 仅监听 127.0.0.1:0
  C->>S: ui_ready 只带 port
  alt 端口合法且将拼到 127.0.0.1
    S->>P: 允许挂载
    P->>P: iframe http://127.0.0.1:port/
  else 带了 URL 或端口非法
    S-->>P: 拒绝挂载 不杀进程
  end
```

sidecar 没有自己的窗口。SDK 在进程起来之后绑定 `127.0.0.1:0`，然后发 `ui_ready`。宿主核对之后才把 `http://127.0.0.1:<port>/` 放进插件表面的 iframe。iframe 使用 `sandbox="allow-scripts allow-forms"`，不给 `allow-same-origin`，不给 `allow-top-navigation`，`referrerPolicy="no-referrer"`。这样页面不能读父文档，也不能碰到 `window.go` 或 Wails。不带 MaClaw 源站的 cookie。插件日志仍只走 stderr。这个页面不是日志查看器。

模式不是 `plugin`，或该表面已关闭时，卸掉 iframe。停用、停止或崩溃：卸掉 iframe，拿掉顶栏上的那一颗；一个都不剩时，从 `availableModes` 去掉 `"plugin"`。sidecar 本来就以当前用户运行，页面能访问本机回环并不是一项新权限。新的风险是页面跑在 WebView2 里并够到宿主。控制手段是与父页面隔离，并拒绝非回环的 `ui_ready`。

### 9. HubCenter 能力分类

管理台「能力」是侧栏 `data-nav-group="market"`。能力目录面板是 `hubcenter/web/admin/index.html` 的 `#tab-skillhub`。子分类按钮今天是：

`catalogSubTabAll` / `Skill` / `MCP` / `Workflow` / `MaClaw APP`

逻辑在两处：

- `hubcenter/web/admin/assets/js/ha-news-admin.js`：`catalogActiveSubTab` 注释为 `'all' | 'skill' | 'mcp' | 'workflow' | 'app'`。`switchCatalogSubTab` 在 `tab === 'mcp'` 时显示 `#catalogSubViewMCP` 并 `loadMCPCatalog()`，其他 tab 走 `loadSkillHubList()`。
- `hubcenter/web/admin/assets/js/gossip-admin.js`：`classifySkillCategory`。`capability_type === 'mcp'` → mcp；`approval_workflow` → workflow；`is_maclaw_app` 或 `product_kind === 'maclaw_app_skill'` → app 或 workflow；否则 skill。徽章在 `skillCategoryBadge`。

MCP 之所以单独一个 view，是因为 MCP 目录存在系统设置键 `capability_market_mcp_catalog`（`hubcenter/internal/httpapi/capability_market_handlers.go`），不是 skill 表的一行。插件同样**不要**塞进 skill 行再靠 `product_kind` 过滤：那会让技能安装器把 Go 源码当 skill 包解开。

目录数据：

- 新表 `hc_plugin_catalog`。HubCenter 没有一份总的 `InitSchema` 可以挂这张表：现有的 `InitSchema` 只在 `hubcenter/internal/notification/store.go`，服务的是 `hc_notifications`。管理库的表在 `hubcenter/internal/store/sqlite/migrations.go` 的 `RunMigrations` 里，和 `admin_users`、`system_settings`、`hub_instances` 放在同一个 `stmts` 切片，用 `CREATE TABLE IF NOT EXISTS`。不要把这张表加进通知库。MCP 目录是系统设置键 `capability_market_mcp_catalog`，不是表；插件行也不要写进那个 blob，更不要写进 skill store。技能导入器会把 Go 树当成 skill 包解开。zip 字节只放在这张表的 `package_zip`。
- 分类 id：`plugin`
- 管理 API（一律 `RequireAdmin`）：
  - `GET /api/admin/plugin-catalog`
  - `POST /api/admin/plugin-catalog` 体：`name`、`display_name`、`description`、`source_url`（可空的 https git 备注）、`version`、`sdk_api`、`platforms`、`visible`、`pricing`（`free` / `paid` / `subscription` / `freemium`，与 `CapabilityPricing*` 相同的标签）、数字 `price`（与标签分开；付费标签必须 > 0）、源码 zip、`package_signature`、要冻结的 `approved_permissions`
  - `POST /api/admin/plugin-catalog/visibility` 与 skillhub 的可见性同样式
  - `GET /api/admin/plugin-submissions` 与 `POST /api/admin/plugin-submissions/{id}/review`：用户提交队列，不是只有手写目录行
- 管理路由注册在 `hubcenter/internal/httpapi/router.go`，处理函数用 `RequireAdmin(adminService, ...)` 包起来，和旁边的 `POST /api/admin/capability-market/mcp` 一样。
- 非管理员读（桌面没有管理台 cookie，必须另开，不能复用上面三条）：
  - `GET /api/v1/plugins`：读 `hc_plugin_catalog` 里 `visible=1` 的行。目录行没有 status。无 `Authorization` 时只返回其中 `pricing=free` 的行，与 `GET /api/v1/skills/search` 一样公开。带 `Authorization: Bearer` 时用 `extractSessionToken` + `authSvc.ValidateSession`（`DownloadSuite` 已在用的会话校验）；会话无效则只返回免费行，不把无效令牌当成全量列表。通过后返回每一条可见目录行：免费、已经购买、以及尚未购买的 `paid` / `subscription` / `freemium`。每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`。`owned` 为真只表示该 `sess.UserID` 在 `hc_plugin_purchases` 有这条 `plugin_id` 的 `active` 行；免费行可以是 `owned=false`。响应不带 `package_zip`。桌面插件页调用这一条已登录列表。`POST /api/v1/plugins/{id}/purchase` 不是发现调用。
  - `POST /api/v1/plugins/{id}/purchase`：非管理员。`extractSessionToken` + `authSvc.ValidateSession`。不调用 `PurchaseSkillSuite`（`GetSuite` 对插件目录 id 返回 `suite not found`）。先生成 `hc_plugin_purchases.id`，再 `creditsSvc.Debit(ctx, userID, price, catalogID, purchaseID, desc)`。`skillID` 是目录 id，`purchaseID` 是刚生成的购买 id。失败时 402，正文是这次 `Debit` 的 `err.Error()`。用同一个 id 写入 `hc_plugin_purchases`（`plugin_id`、`buyer_id`、`buyer_email`、`amount_paid`、`version`、`status=active`）。不写入 `sm_suite_purchases`。`pricing` 为 `free` 时不扣款。`paid` / `subscription` / `freemium` 要求 `price` > 0。同一买家已有 `active` 记录则不再扣款。插入失败且已经扣款时 `Credit(ctx, userID, amount, true, catalogID, purchaseID, "rollback failed plugin purchase")` 退回同一金额，`purchaseID` 与 `Debit` 相同。`package_zip` 仍只在 `hc_plugin_catalog`，不写入 skill store。不走 `DownloadSkillMarket`。
  - `GET /api/v1/plugins/{id}/download`：成功时 `Content-Type: application/zip`，体是 `package_zip`。桌面请求带 `Authorization: Bearer <SkillMarketSessionToken>`。不使用 `capabilityMarketAuthToken`，也不使用不带 Authorization 的 `getHubCenterBytes`。免费且可见、会话有效：直接返回 zip。已拥有（`hc_plugin_purchases` 里该 `plugin_id` 与会话用户的 `active` 行）：直接返回 zip。未拥有的付费行拒绝，不返回 zip。这不是 `DownloadSkill` 的技能 JSON，也不是 `DownloadSuite` 的那组购买文案。
- 企业已授权的行不从 HubCenter 管理口来，也只在 `RemoteHubURL` 已设置时出现。不要调用 HubCenter 的 `GET /api/capabilities`（`capabilityMarketBaseURL` 会退到 HubCenter，而那边没有这条路由）。桌面读企业 Hub 上该能力当前版本行的 `package_url`、`package_checksum`、`package_signature`，不读 `CapabilitySummary`，也不读 `package_download_url`。`package_url` 是企业 Hub 的 `GET /api/v1/plugins/{id}/download`（`application/zip`，`AuthenticateViewer`）。桌面这个 GET 带 `Authorization: Bearer <RemoteViewerToken>`，不带 `SkillMarketSessionToken`。版本行另有 `approved_permissions`。这一列今天不在 `VersionSummary` 里，由 hub 迁移加到 `capability_versions`，并穿进 `ListVersions`。版本列表用已经存在的 `GET /api/capabilities/{id}/versions`，桌面地址是 `{RemoteHubURL}/api/capabilities/{id}/versions`，头是 `Authorization: Bearer <RemoteViewerToken>`。不要新加一条版本路由，也不要用 `capabilityMarketBaseURL`。把 zip 和这份高级名字数组写上企业 Hub 的管理接口是新的 `POST /api/admin/capabilities/{id}/plugin-package`，今天不存在。不读 `permissions_json`。`importFreeHubCenterCapabilityForIntent` 对 plugin 仍返回 nil。这些行与 HubCenter 的已登录列表合并。HubCenter 行里，`owned` 为假且 `pricing` 不是 `free` 时画「购买」。「从目录安装」画在免费、`owned` 为真，或企业已授权的行上。
- 不提供「在中心构建」接口。中心保存管理员上传的 zip，计算 `package_sha256`，不执行 `go`，不解包运行。`source_url` 若填写，必须是 https git URL，拒绝 `file:`；它可以空。桌面「从目录安装」不克隆它。zip 根上要有 `go.mod` 和 `plugin.yaml`。拒绝 `*.exe` 以及 `bin/plugin`、`bin/plugin.exe`（大小写不敏感）。运行用的二进制只由桌面 `go build` 产生。

UI 要扩展的文件就是上面这一组，再加上一只新的审核模块。今天没有 `catalogSubTabPlugin`。

- `index.html` 增加按钮 `id="catalogSubTabPlugin"`，初始英文 `Plugin`，由 JS 改写。同一面板里放 `#catalogSubViewPlugin`，不要复用技能导入框。在 `latex-template-admin.js` 的 script 标签旁增加 `plugin-catalog-admin.js`
- `ha-news-admin.js` 的 `switchCatalogSubTab`：`tabs` 今天是 `['all', 'skill', 'mcp', 'workflow', 'app']`，加上 `plugin`。`tab === 'plugin'` 时显示 `#catalogSubViewPlugin`，隐藏 skill 视图和 MCP 视图，并且不要调用 `loadSkillHubList()`
- `gossip-admin.js` 的 `applySkillHubI18n` 给按钮设文本。中文用 `\u63d2\u4ef6`，不要在 JS 源文件里写裸汉字。`skillCategoryBadge` 增加 `plugin`，徽章文本 `PLUGIN`
- 新文件 `hubcenter/web/admin/assets/js/plugin-catalog-admin.js`。审核队列放这里，不塞进 `gossip-admin.js`。写法对齐 `latex-template-admin.js`：该文件头写明它审用户提交，导航可以运行时注入，admin JS 只许 ASCII，中文用 `\uXXXX`。LaTeX 的状态常量是 `pending` / `approved` / `rejected`（`latexTemplateStatusPending` 等，`latex_template_handlers.go`），公开列表只给已通过的包。插件队列借用这个形状，状态词用用户决定的 `pending` / `listed` / `rejected`，不用 LaTeX 的 `approved`。队列每一行展示包身份（名字、版本、提交者）、`package_sha256`，以及声明的每一项权限；高级权限逐行列出。只含基础权限的提交可以上架，不必勾选任何高级权限
- `corelib.NormalizeCapabilityType` 今天只把 skill 与 mcp 归一，其他字符串原样返回。增加 `plugin` 别名（`plugins`、`go_module` → `plugin`）。`AdminCapabilityMarketImportHandler` 仍只接受 skill 与 mcp；对 `plugin` 返回明确错误 `use plugin-catalog`，不要进 suite 导入

审核路由，一律放在 `hubcenter/internal/httpapi/router.go`，管理员的用 `RequireAdmin`，与 `POST /api/admin/latex-templates/{id}/review` 相邻。那条路由的处理函数是 `adminReviewTemplate`：动作在 JSON body 里（`approve` / `reject` / `unlist`），不放进 `PathValue`。插件同样把动作放在 body 里，但动作是 `list` 和 `reject`。

- `POST /api/v1/plugins/submissions`：登录会话提交源码 zip 和声明的权限列表。形状与 `POST /api/v1/latex-templates`（`shareTemplate`，入库为 `pending`）相同，体是源码 zip 不是模板。无会话则拒绝。入库状态 `pending`，不出现在 `GET /api/v1/plugins`
- `GET /api/admin/plugin-submissions`：`RequireAdmin`，审核队列
- `POST /api/admin/plugin-submissions/{id}/review`：`RequireAdmin`，body 里 `action` 为 `list` 或 `reject`。`list` 把批准的高级权限冻结到 `hc_plugin_catalog.approved_permissions`（JSON 数组，空集是 `[]`），并写入或替换目录行的 zip、哈希和签名。目录里有这一行就表示当前已上架的包，不给目录行写 status。该提交行的 `status` 写成 `listed`。`reject` 只把该提交行写成 `rejected`，不删除目录行，也不把已有目录行的 `visible` 改成 0。`pending` 与 `rejected` 的提交不进入下载；已经在目录里的 zip 仍按 `visible=1` 提供

管理员仍可以在目录页手写一行，但手写不是绕过逐项看见：声明了高级权限时，保存前队列或表单必须逐项列出这些名字，冻结进同一列 `approved_permissions`。空的高级集合表示只上架基础权限。

ASCII 约束：`hubcenter/web/admin/assets/js/llm-service-tab.js` 文件头写明 admin JS 只许 ASCII，中文用 `\uXXXX` 或 `data-i18n`。新增字符串放在 `ha-news-admin.js`、`gossip-admin.js`、以及若改 `admin-core.js` 的 i18n 表时，全部用转义。`admin-core.js` 里已有少量裸中文（`skillhubTitle`），不要借机扩散，也不要在本 PR「顺手改写」那一行。Go、SQL、YAML 可以用中文。hub 的 `hub/web/admin` 若没有插件 UI，就不要改；若共享了校验脚本，新文件仍保持 ASCII。

桌面和目录的关系：插件页不能调用 `/api/admin/plugin-catalog`。中心不知道这台电脑有没有编译成功。`trust_level` 仍然只是管理台徽章。

「从目录安装」在取 zip 之前按 Key Decision 15 过门，顺序固定：

1. `CapabilityMarketPolicy.RejectNonEnterpriseInstall(source, RemoteHubURL)`。挡住则向用户展示 `enterprise policy only allows installing skills from enterprise Hub`，不发下载，也不发起购买。
2. 企业已授权只在 `RemoteHubURL` 已设置、且该能力在这台企业 Hub 上存在时成立。不向 HubCenter 要 `GET /api/capabilities`。版本列表用已经存在的 `GET /api/capabilities/{id}/versions`（`CapabilityVersionsHandler`）。桌面地址是 `{RemoteHubURL}/api/capabilities/{id}/versions`，请求头 `Authorization: Bearer <RemoteViewerToken>`。不要用 `capabilityMarketBaseURL` 或 `capabilityMarketAuthToken`，也不要再注册一条版本路由。`approved_permissions` 由 `hub/internal/store/sqlite/migrations.go` 加到 `capability_versions`，并进 `VersionSummary` 与 `ListVersions`。桌面读取当前版本行的 `package_url`、`package_checksum`、`package_signature`、`approved_permissions`。`package_url` 必须是企业 Hub 的 `GET /api/v1/plugins/{id}/download`，请求头 `Authorization: Bearer <RemoteViewerToken>`，由 `AuthenticateViewer` 校验，响应是 `application/zip`。不发送 `SkillMarketSessionToken`。不要请求技能 JSON 路由。zip 由新的 `POST /api/admin/capabilities/{id}/plugin-package` 写入；该接口今天不存在，不能把「列表里已经有 URL」当成已有的入库。`importFreeHubCenterCapabilityForIntent` 对 plugin 仍返回 nil。
3. HubCenter 行不把已拥有或免费的条目以 `pricing=paid` 送进 `DecideCapabilityInstall`。已拥有或 `pricing=free`：直接 `GET /api/v1/plugins/{id}/download`。未拥有的 `paid` / `subscription` / `freemium`：先 `POST /api/v1/plugins/{id}/purchase`，成功后再下载。不调用 `PurchaseSkillSuite`。下载头只有 `Authorization: Bearer <SkillMarketSessionToken>`。
4. 解包前失败关闭。哈希（HubCenter 的 `package_sha256`，或企业版本的 `package_checksum`）缺失或不是 64 位十六进制，或 `package_signature` 为空，或算法不是 ed25519，或 `len(fingerprints) == 0`（`trustedSkillPackageKeyFingerprints` 返回 nil，或 `make` 出来的空切片，都算），则停，并且不调用校验函数。只判断 nil 会漏掉空切片：签名函数在长度为 0 时跳过钉死。四项都有了，才对原始 zip 字节调用 `verifyDownloadedSkillPackageSHA256` 与 `verifyDownloadedSkillPackageSignatureWithTrustedFingerprints`。这两个函数返回 nil 本身不是发行者完整性。真正的失败用 `strings.Contains` 或完整 `fmt` 文本来认 `package integrity checksum mismatch`、`package integrity signature public key is not trusted`、`package integrity signature verification failed`。不调用 `InstallToDirWithIntegrity`。
5. 解包（拒绝 zip slip 和 exe）。读 `plugin.yaml` 的 `permissions`。HubCenter 与企业包用同一条批准集规则。批准集必须是 JSON 数组。`'[]'` 表示没有高级授权，可以安装，授予集只有基础权限。缺列，或值不是 JSON 数组（含空字符串和 `permissions_json` 的 `{}`），即使 yaml 没有高级名字，也失败，错误 `advanced_permission_not_approved`，不编译。HubCenter 读目录行 `approved_permissions`。企业包读版本行 `approved_permissions`，不读 `permissions_json`（`UpsertCapability` 把空值写成 `{}`，那不是批准集）。yaml 的高级权限不是该数组的子集时，同样 `advanced_permission_not_approved`，不静默装上。授予集是声明与批准集的交集。基础权限不写进 `approved_permissions`。
6. 计算安装根的 `source_sha256`。目录安装的对话框只确认这个哈希。不请本机用户再批准高级权限。确认后才进入第 4 节的编译。购买、企业授权、签名通过仍不写入「免哈希确认」。

权限档位不绕过来源策略。上面第 1 步的 `RejectNonEnterpriseInstall` 在策略打开时仍挡住企业 Hub 以外的安装，包括用户自选的本地目录、git 和 zip。「本地不管权限」不是「企业策略失效」。策略允许、或策略关闭时，本地安装才按信任对话框授予声明的权限。

之后再上传，与 Key Decision 17 是同一条：新 zip 的高级名字若是当前 `approved_permissions` 的子集（集合相同，或更小），目录行立刻换成新 zip、新哈希、新签名，提交行不回到 `pending`，批准集改成新声明与原批准集的交集。集合相同时交集就是原集。只把「去掉了名字」才替换，会把集合相同的修复留在 `pending`，下载仍给出旧 zip，安装就会因 yaml 超出新数组而 `advanced_permission_not_approved`。只有新出现的高级名字才把该提交行设为 `pending`，目录行的 zip、哈希、签名和批准集保持不动，直到管理员重新 `list`。`list` 才替换目录 zip，并把该提交行写成 `listed`；新批准集只含这次勾选的名字，不并上旧授权。审核不是沙箱。子集替换仍要换哈希和签名，桌面安装时照样核对。

`CapabilityType` 常量加 `CapabilityTypePlugin = "plugin"`（`corelib/capability_market.go`）。`NormalizeCapabilityType` 把 `plugins`、`go_module` 收成 `plugin`。`AdminCapabilityMarketImportHandler` 仍只接受 skill 与 mcp；对 `plugin` 返回明确错误 `use plugin-catalog`，不要进 suite 导入。`DecideCapabilityInstall` 仍不按类型分叉，付费技能仍会先得到 `create_purchase_request`。插件安装不靠这个返回值去下载：已拥有或免费直接取 zip，未拥有的付费行先走 `POST /api/v1/plugins/{id}/purchase`。见 Key Decision 15。

### 10. 与相邻系统的边界

| 系统 | MVP 关系 |
| --- | --- |
| 技能页 / `SkillExecutor` / `nlskill` | 不动。插件页不列出技能 |
| 连接器页 / `LocalMCPManager` / `local_mcp` | 不动。sidecar 不登记为 `LocalMCPServerEntry` |
| `plugin.Bootstrap` + `tool.Registry` | GUI 不调用 `Bootstrap`。`go_module` 不写入 `tool.Registry`。旧类型适配器保留给测试和 TUI |
| `native` + `EntryPointProvider` | 仍是编译期、进程内、仅一方代码。无生产注册者这一点不在本设计里「补上」 |
| TUI `plugin add` | 继续只装 skill + MCP |
| `corelib/im.Plugin` | 通道插件，另一接口。不共享 manifest |
| 宠物包 | 继续禁止 `type: pet` |
| 助手预览区 | 只在 `AssistantPreviewPane` 增加模式 `plugin`。不新开原生窗口，不进云端 cover 和文件伴读 |
| 云端 Agent jail 里的 `go build` | 那是用户仓库的构建，不是插件安装。不要复用 jail 的 git 允许列表来编译插件 |


### 11. 编写说明、插件开发专家、测试沙箱

这三件是本阶段的交付。说明给人和外部 AI 工具读。专家在桌面里写插件。沙箱保证开发期的崩溃留在子进程里。

**公开说明。** 一份 markdown，路径 `corelib/plugin/spec/maclaw_plugin.md`。包 `corelib/plugin/spec` 用 `//go:embed maclaw_plugin.md` 导出 `Markdown []byte`。Hub 与桌面都 import 这一份，不在 `hub/internal/httpapi` 再嵌一份，避免和 `botnode.md` 那样放在 handler 旁边之后两处漂移。`go:embed` 不能用 `..` 跨出包目录，所以字节的唯一嵌入点是这个包，不是 handler 文件。内容是作者说明：目录布局、`plugin.yaml`、stdio 协议、基础权限与高级权限、已签名源码 zip、测试命令。它不是这份内部设计文档，不含密钥，不要求登录。

Hub 的提供方式和 `hub/internal/httpapi/botnode_doc.go` 相同。`serveBotnodeDoc` 设置 `Content-Type: text/plain; charset=utf-8`、`Cache-Control: no-cache`、`X-Content-Type-Options: nosniff`，然后写出嵌入字节。新函数 `registerPluginSpec` 紧挨 `registerBotnodeDoc` 注册（`hub/internal/httpapi/router.go` 里今天调用 `registerBotnodeDoc(mux)` 的位置旁边）：`GET /docs/maclaw_plugin` 与 `GET /docs/maclaw_plugin.md`，都写 `spec.Markdown`。公开，无登录。测试新文件 `hub/internal/httpapi/plugin_spec_doc_test.go`，对齐 `botnode_doc_test.go` 的 `TestBotnodeDocIsTheRunbook`：两条路由都是 200，三只响应头与上面一致，正文等于 `spec.Markdown`。

人可以打开的规范地址是 `{HubURL}/docs/maclaw_plugin`。模型不靠自己去拉这个 URL。

**内置专家。** 在 `guiapp/expert_builtin.go` 的 `builtinExperts()` 增加一项。id 常量 `builtinPluginAuthorExpertID = "builtin-plugin-author"`，放在现有的 `builtinLatexExpertID` 旁边。名称「插件开发专家」。`Builtin: true`。`CreatedAt` 与 `UpdatedAt` 都是 `builtinExpertCreatedAt`（`"2026-01-01T00:00:00Z"`），与论文润色、论文翻译、PPT、LaTeX 相同。该文件头已经写明：内置专家不推送到 Hub。这一项同样不推送。系统提示写明：在任务记录的 `working_dir` 里开发插件，最后打出源码 zip（`go.mod`、`plugin.yaml`、Go 源码，没有 exe，没有 `bin/`）；开发期间禁止对本机正在运行的 MaClaw 安装或启用；测试命令是 GUI 旁边的 `plugintest -dir <working_dir>`，不是 `go run` 仓库路径；给人和其他 AI 工具的规范地址是 `{HubURL}/docs/maclaw_plugin`。`maclaw_plugin.md` 写同一条命令。

任务类型是编程。今天 `CreateExpertTask`、`createExpertTask`、`lookupOrCreateExpertTask` 都不加 `coding_dev`。真正写标签的函数是 `insertExpertTaskRecordWithTitle`（`guiapp/app_project_search.go`）：`insertExpertTaskRecord` 和 `createFreshExpertTask` 都进这里。向导创建走 `createTaskUnified`（`guiapp/app_task_create.go`）的专家分支，在 `case "coding_dev"` 之前就返回，所以给 `TaskCreateOptions.Mode` 设 `coding_dev` 也不会写上这个标签。只在 `expertID == builtinPluginAuthorExpertID` 时，向标签追加 `taskCodingDevTag`（`"coding_dev"`）。其他内置专家保持聊天任务，不加这个标签。向导必须把真实工作目录传进 `insertExpertTaskRecordWithTitle`。`createTaskUnified` 的专家分支已经把 `opts.WorkingDir` 交给 `createFreshExpertTask`。对这个 id，在 `createExpertTask` 与 `createFreshExpertTask` 进入查找或插入之前拒绝，`insertExpertTaskRecordWithTitle` 再挡一次。拒绝条件是 `normalizeRecentTaskWorkingDir(workingDir)` 返回 `""`（空，或不是绝对路径），或规范化后的目录 `looksLikeManagedTaskIdentity` 为真（路径里含 `/data/tasks/`，包括 `taskDir/workspace`）。不要调用 `isLocalCodingIdentityOrSandbox(dir, dir)`，也不要调用 `isLocalCodingIdentityOrSandbox("", dir)`：任务目录这时还不存在，前一种对任何非空路径都为真，后一种对 `data/tasks` 下的路径为假。`createTaskRecordWithWorkingDir` 只在 `workingDir` 非空时写下 `working_dir:` 标签。`CreateExpertTask` 今天用空目录调用 `createExpertTask`，并且丢掉错误；这个 id 必须把拒绝返回给调用方，不插入记录，也不重新打开一条没有 `working_dir:` 标签的旧任务。其他专家 id 不走这条拒绝。编程 cwd 是 `liveWorkingDirForCodingOwner`：合格的 `working_dir:` 用它，否则用桌面 cwd；结果若仍在任务文件夹里则返回空，`liveLocalCodingExecDir` 因此跳过纯编程。不要用 `projectTurnExecutionDir` 当这个专家的 cwd：`expertID` 非空时它跳过本地编程目录（`app_project_search.go` 的 `projectTurnExecutionDir`），会落到专家聊天缓存。调用点在 `guiapp/app_wails_bindings.go`，实参是 `req.ExpertID`。`liveLocalCodingExecDir` 是 `(h *IMMessageHandler) liveLocalCodingExecDir`（`guiapp/im_entry_execution.go`），不是 `App` 的方法。

标签和向导武装的是项目所有者，不是专家会话。`EnsureCodingWorkbenchArmed` 把 `userID` 设成 `projectSessionOwnerID(projectPath)`（`guiapp/app_project_search.go`）。专家对话的用户 id 是 `expertTaskSessionUserID`（`guiapp/expert_session_policy.go`），形状 `desktop-user:expert:<id>:task:<path>`。`stickyCodingMemoryKey`（`guiapp/coding_env_session.go`）把这个 id 留在自己的缓存上，拒绝折到项目所有者：折过去会清掉编程页的完全控制。因此只给任务打 `coding_dev`，或只对项目路径调用 `ensureCodingArmed`，不会让这个专家进入 `CodingSubAgent`。只让 `isPureCodingWorkbenchSession` 返回真也不够：那只是会话检查。`codingWorkbench` 为真会跳过 `routeSubAgentExecution`（`guiapp/im_entry_execution.go` 里要求 `!codingWorkbench` 的那一扇门，除非 `opts.WorkflowAgentLoop`），而 `consumePendingTemplateSubAgentExecution` 仍要 `hasPendingTemplateSubAgentExecution` 已经为真。两张本地图都空时，回合留在共享 IM 循环里，`codingSubAgentCallbacks.BuildSystemPrompt` 不会跑，`spec.Markdown` 也到不了这个专家。

要改的是这三条专家提前返回的位置，而且只对 `builtin-plugin-author`，或对一条已经用自己的用户 id 调用过 `rearmStickyLocalCodingEnvironment`、两张本地挂起图都在的会话。其他专家 id 保持今天的提前返回。谓词为真不是编程回合的开始。

- `ensurePureCodingArmedForIncomingMessage`：今天只要 `expertIDFromUserID` 非空，就在没有挂起模板执行时调用 `ensurePureCodingArmedForGoalContinuation`，然后返回。那一步只在该专家自己的 sticky kind 已经是 `local` 或 `remote` 时调用 `rearmStickyLocalCodingEnvironment` 或远程那条重新武装，不创建第一对挂起标记，不调用 `EnsureCodingWorkbenchArmed`，也不读目录上的 `coding_dev`。对这个专家，在返回之前、并且在 `consumePendingTemplateSubAgentExecution` 之前，调用 `rearmStickyLocalCodingEnvironment(expertTaskSessionUserID, dir)`。`dir` 必须是这次非空的 `liveLocalCodingExecDir` 结果。调用之后，这个用户 id 上的 `pendingV2SubAgentExecution` 和 `pendingTemplateCodingProjectPath` 都必须已经写上。`rearmStickyLocalCodingEnvironment` 在用户 id 为空，或规范化之后路径为空时直接返回，两张图都不写。身份已经是本地编程工作台、且传入路径落在该身份或沙箱里时，它丢掉传入路径，改用 `liveLocalCodingExecDir(userID, "")`；那次结果若仍为空，同样不写。空的工作根不是编程开始。调用返回后若两张图没有写上，不要再把 `isPureCodingWorkbenchSession` 强行设成真。不要改成去武装 `projectSessionOwnerID`。不要调用 `EnsureCodingWorkbenchArmed`：它的本地分支今天在 `projectSessionOwnerID` 上调用 `rearmStickyLocalCodingEnvironment`（`guiapp/app_project_search.go`）。不要调用 `PrepareLocalCodingEnvironment`：它也会写这两张图，但用户 id 同样是 `projectSessionOwnerID`。`ensurePureCodingArmedForGoalContinuation` 不负责造出第一对标记。成功消费之后，`consumePendingTemplateSubAgentExecution` 末尾那次 `rearmStickyLocalCodingEnvironment` 只让下一回合留在 `CodingSubAgent`，不代替第一次写入。入口会走到 `ensurePureCodingArmedForIncomingMessage`（`im_entry_execution.go` 里消息进来时一次，以及 `codingWorkbench` 已为真但还没有挂起模板时再一次）。第一次写入放在这个函数里、返回之前，这样消息进来时的那一次就已经把两张图写上。
- `isPureCodingWorkbenchSession`：`hasPendingTemplateSubAgentExecution` 为真，或自己的 sticky kind 已经是 `local` 或 `remote` 时，在专家提前返回之前就为真。没有挂起、也没有自己的 sticky kind 时，专家 id 直接返回假，目录上的 `coding_dev` 旁路被跳过。对这个专家，不要为了 `coding_dev` 增加一条在两张挂起图都空时仍返回真的旁路。目录上的 `coding_dev` 只决定要不要用 `expertTaskSessionUserID` 去调用 `rearmStickyLocalCodingEnvironment`。重启后 sticky 丢了，仍用这个用户 id 和非空的 `liveLocalCodingExecDir` 调用它，让 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 先写上，不要读成编程页那一条。`isPureCodingWorkbenchSession` 为真只是会话检查，不是开始，也不是注入说明。为真会让 `codingWorkbench` 为真，从而跳过 `routeSubAgentExecution`；消费仍要两张图已经写上。不要把 sticky kind 设成 `remote`，也不要写 `pendingTemplateRemoteCoding`：`codingSessionIsRemote` 对专家 id 只有在该会话自己的 sticky kind 已是 `remote` 时才为真，本地路径一旦写上就保留。
- `isDesktopCodingWorkbenchSession`：用户 id 是专家时只问 `isPureCodingWorkbenchSession`。它跟着上面的写入走：两张挂起图已经写上，或自己的 sticky kind 已经是 `local` 之后，才为真。不要在图还空的时候单独返回真。

`stickyCodingMemoryKey` 继续不把专家缓存折到项目所有者。`TestExpertIncomingMessageKeepsShellGrantOffTheCodingTab` 仍要锁住：`book-writer` 以及任何不是这个 id 的专家，不能变成编程工作台，也不能继承目录的 `coding_dev`；编程页的完全控制还在 `projectSessionOwnerID` 上。另加一条：`builtin-plugin-author` 的回合进入 `runCodingTemplateSubAgent`（`guiapp/workflow_v2_integration.go`），实参用户 id 是 `expertTaskSessionUserID`，`loopCtx.UserID` 仍是这个 id。`ensureLoopCtxUserID`（`guiapp/coding_env_session.go`）只在 `loopCtx.UserID` 为空时写入，或把光秃的 `desktop-user` 升级成带 `desktop-user:` 前缀的 id；它不覆盖另一个已经写上的项目所有者。测试要看到进入时用户 id 已是 `expertTaskSessionUserID`，或为空、或是光秃的 `desktop-user`，从而被填成它，结束时仍是它，不要指到 `projectSessionOwnerID`。只断言 `isPureCodingWorkbenchSession` 和 `stickyCodingMemoryKey` 不够，那两条在两张挂起图都空时也能过。`book-writer` 不写入 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath`，也不进入 `runCodingTemplateSubAgent`。

向导仍然要传。`runTaskConfigSend`（`guiapp/frontend/src/components/ai/task-config/taskConfigSend.ts`）只在 `opts.mode` 已经是 `coding_dev` 时才设置 `agentMode` 并调用 `ensureCodingArmed(projectPath)`，然后 `openTaskLaunch` 带上 `expertId`。对这个 id 必须传 `agentMode: "coding_dev"` 并调用 `ensureCodingArmed`，即使用户没有把向导类型改成编程。这只武装项目所有者，然后才打开专家会话，不能代替在 `expertTaskSessionUserID` 上调用 `rearmStickyLocalCodingEnvironment`。其他专家 id 不传这个 mode。再次打开时，`agentModeFromTaskTags` 看到 `coding_dev` 仍会让项目页走 `EnsureCodingWorkbenchArmed`；那条路径继续武装 `projectSessionOwnerID`，不要把它当成这个专家的会话。

规范注入发生在 `runCodingTemplateSubAgent` 已经用 `expertTaskSessionUserID` 跑起来之后，不靠模型抓 URL，也不靠把会话判成工作台。`consumePendingTemplateSubAgentExecution` 的本地分支只在这个用户 id 的 `pendingTemplateCodingProjectPath` 已经写上时调用 `runCodingTemplateSubAgent`；那次调用里的 `ensureLoopCtxUserID` 不把另一个所有者改写成这个 id。之后才会跑到 `codingSubAgentCallbacks.BuildSystemPrompt`（`guiapp/coding_subagent.go`）。只让 `isPureCodingWorkbenchSession` 为真，说明不会注入。`liveLocalCodingExecDir` 在消费时若返回空，两张图被删掉，函数返回假，同样到不了 `BuildSystemPrompt`。判断要同时满足：`expertIDFromUserID(c.subagent.loopCtx.UserID)` 是 `builtin-plugin-author`，并且 `expertIDForTaskPath(projectPathFromSessionOwnerID(c.subagent.loopCtx.UserID))` 也是这个 id。`projectPathFromSessionOwnerID` 对 `expert:` 前缀已经改走 `projectPathFromExpertTaskUserID`，路径解得开。不要先把用户 id 折成 `projectSessionOwnerID`：那是编程页，会把说明注入到另一条会话。不用 `c.subagent.projectPath`：那是执行用的工作根，`expertIDForTaskPath` 在上面读不到 `source:expert:` 标签。`loopCtx` 或 `UserID` 为空时不注入。只有这个专家才追加一节：`spec.Markdown` 的全文，加上规范地址 `{HubURL}/docs/maclaw_plugin`，以及「开发期间禁止安装或启用进正在运行的 GUI」。每一次 `cachedSystemPrompt` 赋值之前都要追加，包括约 1947 行的主路径，以及 horizon（约 1839）、goal-plan（约 1862）、uncorrelated（约 1875）。缓存已经有值时的提前返回（约 1815 行）做同一次判断，否则 horizon 先写进缓存的提示会让主路径永远看不到说明。同一字符串上的第二次调用是空操作。远程编程的 `remoteCodingCallbacks.BuildSystemPrompt` 不注入。编程子代理今天不读取专家的 `SystemPrompt`，所以只写在 `builtinExperts()` 里不够。

**测试沙箱。** 库，不是窗口。包名 `corelib/plugin/sandbox`。入口 `sandbox.Run(ctx, Options)`。桌面安装把 `plugintest` 放在 GUI 可执行文件同一目录（Windows 为 `plugintest.exe`）。它是一个小进程，进程内调用 `sandbox.Run`，不把被测插件登记进 `GoModuleSupervisor`。专家提示和 `maclaw_plugin.md` 写的命令是这个二进制加上 `-dir <working_dir>`。`-dir` 是任务记录上的 `working_dir`，不是 `data/tasks/<id>`，也不是 `taskDir/workspace`。不要让模型在插件目录里执行 `go run ./corelib/plugin/sandbox/cmd/plugintest`：安装好的 GUI 不是这份仓库，插件模块里也没有这条路径。`plugin test` 把源码复制到临时模块，`go build` 出临时 exe，由假宿主按协议发送 `list_tools`、`call_tool` 以及 hook（`hook_event`，并在授予了对应高级权限时发送 `hook_decide` / `hook_rewrite_args` / `hook_rewrite_result`），然后杀死进程。子进程不登记进正在运行的 `GoModuleSupervisor`。panic 留在子进程。数据目录是临时目录。环境按安装沙箱同一原则擦除，不带宿主密钥。`Options.Grants` 可以是仅基础，或带上某一项高级授权，用来在没有 GUI 回合的情况下断言否决和改写。假宿主遵守第 17 条的超时：否决超时不否决，改写超时保持原文。专家提示禁止在开发期调用本机的安装或启用。用户事后确认的安装仍走 PR3 的本地信任或 PR7 的目录路径。

## API / Interface Changes

桌面新增绑定见第 8 节。语义执行增加 `PluginToolCaller`，不改变 `ExecuteSelectionWithEffects` 的 MCP/Skill 参数列表：plugin 调用由 catalog 构建时绑定的 caller 执行，避免改 hub mobile、`hopjit_dynamic.go`、`coding_durable_dynamic_surface.go` 每一处调用签名。那些调用点的 catalog 里没有 plugin binding 时，行为与现在一致。

```go
// 新增。由 GUI supervisor 实现。corelib 不 import guiapp。
type PluginToolCaller interface {
    CallBoundPlugin(ctx context.Context, principal Principal, binding PluginToolBinding, args map[string]any) (string, error)
}

type PluginToolBinding struct {
    PluginID     string
    ToolName     string
    SchemaDigest string
}
```

`DynamicSemanticCatalog` 在投影插件时把 caller 放进 binding，dispatch 增加一条臂。没有 caller 或 binding 不匹配：`dynamic_binding_stale`，与 MCP 臂的失败类别一致。

配置：

```go
// nil 与 false 都是关。不要做成 ShowWorkflowEntry 那种 nil 默认开。
PluginsEnabled *bool `json:"plugins_enabled,omitempty"`
```

HubCenter：

```
GET  /api/admin/plugin-catalog          RequireAdmin
POST /api/admin/plugin-catalog          RequireAdmin；手写行也要冻结 approved_permissions
POST /api/admin/plugin-catalog/visibility   RequireAdmin
GET  /api/admin/plugin-submissions      RequireAdmin；队列，状态 pending / listed / rejected
POST /api/admin/plugin-submissions/{id}/review   RequireAdmin；body.action = list | reject
POST /api/v1/plugins/submissions        登录会话；源码 zip + 声明的权限；入库 pending
POST /api/v1/plugins/{id}/purchase      非管理员；skillmarket 会话；先生成 hc_plugin_purchases.id，再 Debit(ctx, userID, amount, catalogID, purchaseID, desc)；插入失败则 Credit(ctx, userID, amount, true, catalogID, purchaseID, "rollback failed plugin purchase")；不调用 PurchaseSkillSuite，不写 sm_suite_purchases
GET  /api/v1/plugins                    非管理员；读 visible=1 的目录行，目录行无 status；未登录只含免费；已登录含免费、已购买和未购买的付费行；每行 pricing、price、approved_permissions、owned；不带 package_zip
GET  /api/v1/plugins/{id}/download      非管理员；application/zip；Authorization 只接受 SkillMarketSessionToken；已拥有或免费才返回字节
```

`GET /api/v1/plugins` 的每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`。`approved_permissions` 是 JSON 数组，`'[]'` 表示没有高级授权，可以安装。不带 `package_zip`。桌面插件页用已登录列表。`owned` 为假且 `pricing` 不是 `free` 时才画「购买」。桌面用这一列和 yaml 求交集。缺列或不是数组，或 yaml 多出高级名字时，失败关闭，错误 `advanced_permission_not_approved`。

企业 Hub（仅当 `RemoteHubURL` 已设置）：`GET /api/v1/plugins/{id}/download` 返回 `application/zip`，请求头 `Authorization: Bearer <RemoteViewerToken>`，`AuthenticateViewer`。不发送 `SkillMarketSessionToken`。版本列表是已经存在的 `{RemoteHubURL}/api/capabilities/{id}/versions`（扩展 `CapabilityVersionsHandler`，不新加路由），头同样是 `RemoteViewerToken`。不要用 `capabilityMarketBaseURL` 或 `capabilityMarketAuthToken`。版本行提供 `package_url` / `package_checksum` / `package_signature` / `approved_permissions`。`approved_permissions` 由 `hub/internal/store/sqlite/migrations.go` 加到 `capability_versions`，并进 `VersionSummary` 与 `ListVersions`，与 `permissions_json` 分开。`POST /api/admin/capabilities/{id}/plugin-package` 写入这只 zip 和高级名字数组，今天不存在。`permissions_json` 的 `{}` 不是批准集。不要调用 HubCenter 的 `GET /api/capabilities`。`NormalizeCapabilityType("plugin") == "plugin"`。HubCenter 管理员导入 API 拒绝该类型。`importFreeHubCenterCapabilityForIntent` 对 plugin 返回 nil。

SDK 模块路径：`github.com/RapidAI/maclaw-plugin-sdk/plugin`。仓库内源码：`corelib/plugin/sdk`，用 `go:embed` 打进宿主。不要求把它发到公共代理。每次构建把嵌入副本解到新的临时目录，沙箱 `replace` 只指向这一份。编译使用 `GOPROXY=off` 与 `-mod=readonly`，不访问模块代理。

## Data Model Changes

### 桌面信任文件

现在 `trustFilePayload` 是 `{"trusted":["name"]}`。改为可兼容读取：

```json
{
  "trusted": ["legacy-name"],
  "records": [
    {
      "name": "hello",
      "scope": "user",
      "source_sha256": "<hex>",
      "channel": "local",
      "advanced_grants": ["tool.deny"],
      "granted_at": "2026-12-01T00:00:00Z"
    }
  ]
}
```

旧的名字列表只对**非** `go_module` 保持「按名字信任」的现有语义（项目插件确认）。`go_module` 只认 `records` 里 scope + name + 哈希三者。读到旧文件时不把名字自动升级成「任意源码都信任」。`channel` 是 `local` 或 `catalog`。`advanced_grants` 是本机实际授予的高级名字。本地确认写入 yaml 里声明的全部高级名字。目录安装只写入交集，并且 yaml 不是批准集的子集时根本不写这条记录。基础权限不进这个数组。插件改不了这个文件。`channel=catalog` 的记录不能由「把 zip 放进用户目录再点本地安装」写出来；那条路径是 `local`，必须走列出每一项权限的风险确认。

### 桌面安装目录

见第 1 节。没有新的 sqlite。列表以扫目录为准，`state.json` 为辅。扫到没有 `state.json` 的 `go_module` 目录视为 `untrusted` 或 `disabled`（若也没有信任记录，就是 `untrusted`）。

### HubCenter

```sql
CREATE TABLE IF NOT EXISTS hc_plugin_catalog (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  display_name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  version TEXT NOT NULL DEFAULT '',
  sdk_api TEXT NOT NULL DEFAULT 'v1',
  platforms TEXT NOT NULL DEFAULT '',
  visible INTEGER NOT NULL DEFAULT 1,
  trust_level TEXT NOT NULL DEFAULT 'community',
  pricing TEXT NOT NULL DEFAULT 'free',
  price INTEGER NOT NULL DEFAULT 0,
  package_sha256 TEXT NOT NULL DEFAULT '',
  package_signature TEXT NOT NULL DEFAULT '',
  package_zip BLOB,
  approved_permissions TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS hc_plugin_submissions (
  id TEXT PRIMARY KEY,
  catalog_id TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  submitter_user_id TEXT NOT NULL DEFAULT '',
  package_sha256 TEXT NOT NULL DEFAULT '',
  package_signature TEXT NOT NULL DEFAULT '',
  package_zip BLOB,
  declared_permissions TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'pending',
  review_note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS hc_plugin_purchases (
  id TEXT PRIMARY KEY,
  plugin_id TEXT NOT NULL,
  buyer_id TEXT NOT NULL,
  buyer_email TEXT NOT NULL,
  amount_paid INTEGER NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_hc_plugin_purchase_active
  ON hc_plugin_purchases(plugin_id, buyer_id) WHERE status = 'active';
```

企业 Hub 的版本行不在上面三张 HubCenter 表里。`capability_versions` 今天没有 `approved_permissions`。在 `hub/internal/store/sqlite/migrations.go` 增加：

```sql
ALTER TABLE capability_versions ADD COLUMN approved_permissions TEXT NOT NULL DEFAULT '[]';
```

`VersionSummary`、`ListVersions` 和 `POST /api/admin/capabilities/{id}/plugin-package` 的 upsert 都读写这一列。`GET /api/capabilities/{id}/versions` 已经存在，只扩展 `CapabilityVersionsHandler`，不另加路由。`'[]'` 表示没有高级授权，可以安装。缺列或任何非数组（含 `''` 和 `permissions_json` 的 `{}`）按 `advanced_permission_not_approved` 失败关闭。这一列与 `permissions_json` 分开。


购买表与上面两张目录表写在 `hubcenter/internal/store/sqlite/migrations.go` 的 `RunMigrations`，不写进 `hubcenter/internal/notification/store.go` 的 `InitSchema`，也不写入 `sm_suite_purchases`。`status` 只在 `hc_plugin_submissions`，取值 `pending`、`listed`、`rejected`。`hc_plugin_catalog` 没有 status 列；目录里有这一行就是当前已上架的 zip。`GET` 与下载读 `visible=1` 的目录行。购买行的 `status` 是 `active`。`approved_permissions` 和 `declared_permissions` 是高级权限名字的 JSON 数组，SQL 默认 `'[]'`。`'[]'` 表示没有高级授权，可以安装。缺列或任何非数组都按 `advanced_permission_not_approved` 失败关闭，HubCenter 包和企业包一样，即使 yaml 没有高级名字。基础权限不写进这两列。上架时 `approved_permissions` 是管理员这次勾选的集合，不是与旧行的并集。新 zip 的高级名字若是当前批准集的子集（集合相同，或更小），目录行换成新 zip、哈希和签名，提交行不回到 `pending`，批准集改成交集。只有新出现的高级名字才把提交行设回 `pending`，目录行不动，直到下一次 `list`。购买 id 在 `Debit` 之前生成，作为 `purchaseID` 传入 `Debit` 和 `Credit`，`skillID` 是目录 id。`reject` 不删除、不隐藏已经列出的目录行。`pending` 与 `rejected` 的提交不进入下载；已经在目录里的可见 zip 仍可下载。

`trust_level` 只是管理台徽章（与 skillhub 的 trusted / official / community 同类），**不是**桌面 `TrustStore`。桌面读的是非管理员列表和 zip，徽章不能变成免确认编译。不把中心的信任等级、购买记录或签名通过当成编译授权。已上架的 `approved_permissions` 是高级 hook 的授权，不是免哈希、免签名，也不是本机信任文件里的「已信任」。

`package_zip` 是源码包，不是可执行文件。不写入 skill store，也不写入 `capability_market_mcp_catalog`。`source_url` 可空，不是安装器要克隆的地址。`price` 是扣款金额，单位与 `CreditsService.Debit` 的 `amount` 相同。调用是 `Debit(ctx, userID, amount, skillID, purchaseID, desc)`，`purchaseID` 是先生成的 `hc_plugin_purchases.id`。`pricing` 只是 `free` / `paid` / `subscription` / `freemium` 标签。付费标签配 `price` <= 0 时购买接口失败，不能当成免费行。

## Alternatives Considered

### A. 进程内 `plugin.Open`（`-buildmode=plugin`）

插件编成 `.so` / `.dll`，宿主 `plugin.Open` 后直接调 Go 函数。调用开销最低，类型可以真的是 `corelib/plugin.Plugin`。

不可用，作为已否决方案记录：

- Windows 官方实现是 `plugin: not implemented`。MaClaw 桌面的主要打包目标是 Windows。
- 不能卸载。停用插件做不到。
- 插件必须用和宿主完全相同的 Go 版本和依赖集编译。GUI 是 CGO + Wails v3，插件一旦带上不同版本的依赖就会在加载时失败，或更糟，在进程里崩溃。
- 插件故障打在 `MaClaw.exe` 里，没有进程边界。

### B. 安装时重链宿主

把插件放进仓库式的 `EntryPointProvider`，安装时 `go build` 出新的 `MaClaw.exe` 再重启。这和文档里的 `native`「编译时注册」最接近，也是用户明确拒绝的。

否决理由：

- GUI 正式构建要源码树、`resource_windows_amd64.syso`、frontend dist、CGO、数 GB 内存（`scripts/goheavy.cmd` 存在就是因为这个）。用户机器上没有这套树。
- 不能覆盖正在运行的 exe。
- 一个插件编译失败或 panic 会让整个桌面起不来。
- hub 与 maclawsrv 是另一套部署。不在安装插件时重链它们。

`native` 保留给**发版时**编进仓库的一方代码。它不是安装路径。

### C. 把 sidecar 伪装成 `local_mcp`

编译出的 exe 说 MCP，然后写一条 `LocalMCPServerEntry` 交给 `LocalMCPManager`。能少写一个 supervisor，工具自动进 `semanticMCPInventory`。

不采用：

- 用户要求插件页和连接器页分开。进 `LocalMCPServerEntry` 会在连接器页出现一行，和「独立管理页」冲突。
- MCP 协议没有「宿主向插件推 hook」的一等方法。硬塞 notification 会和 MCP 客户端实现缠在一起。
- `LocalMCPPluginAdapter` 继承完整环境，和「擦除环境」相反。
- 插件工具会变成 MCP 覆盖族的一部分。一个插件编译中会被 `localMCPStartStillOwed` 那类水位误伤其他 MCP 服务器。

保留的是进程族的运维手段（一进程、stdio、`PrepareCommandForTreeKill`），不是 MCP 登记。

### D. 继续只做 `script` / `nlskill` / MCP

零编译、零工具链，今天就能用。不满足「源码分发的 Go 模块，安装后自动编译」。这些类型留下，作为没有 Go 时的退路，而不是替代品。

## Security & Privacy Considerations

威胁：用户或目录把任意 Go 源码送进桌面，编译出的 exe 与源码一样能读文件、开网络。信任不能消除这一点。本地信任是这台电脑上的人明示接受风险。目录上架是管理员决定可以列出这个包、以及可以授予哪些高级权限。两件事都不是沙箱。审核看声明和源码包，不能在运行时拦住一项已经授予的 hook。编译沙箱（标准库加钉死的 SDK、`GOPROXY=off`、不继承宿主密钥）对两条通道一样，本地安装不放宽。

| 威胁 | 严重性 | 缓解 |
| --- | --- | --- |
| 未确认就编译执行 | 高 | 哈希不在 `TrustStore` 就不调用 `go`，不启动 exe |
| `replace` 把 SDK 或宿主 module 换成本地恶意副本 | 高 | 插件 `go.mod` 出现任何 `replace` 即拒绝。唯一 replace 由宿主写在沙箱副本上，指向本次从嵌入 SDK 解压出的新目录。不保留一份长期共享、可被同一用户的 sidecar 改写的 SDK 树。解压后哈希与嵌入副本不一致，或沙箱哈希在 `go build` 前变化，都中止 |
| import `guiapp` / `corelib` 或其他模块 | 高 | 在沙箱副本上用 `go/parser` 扫每一个非测试 `*.go`，不看构建标签，不调用 `go list`。只允许标准库和 SDK 模块。拒绝 `C`。随后 `go build -mod=readonly`，`GOPROXY=off`，`CGO_ENABLED=0`。编译不访问网络 |
| 继承宿主环境里的 token | 高 | 不使用 `os.Environ()`。白名单见第 3 节。日志红掉 `Authorization`、`Bearer`、`api_key`、`token`、`password`、`secret` |
| 编译或工具调用把机器打满 | 中 | 同时只允许一个 `go build`；10 分钟超时；子进程树杀死（`PrepareCommandForTreeKill` / `TerminateCommandTree`，与 local MCP 相同）；`GOMAXPROCS=1`；工具超时；结果 256 KiB |
| 崩溃循环 | 中 | 10 分钟最多 3 次重启，然后 `unhealthy` |
| 中心把 `trust_level=official`、购买或签名通过当成客户端免确认或免高级授权 | 高 | 中心等级只是徽章。签名校验和企业门都在编译之前。购买、企业授权、签名通过都不是本机 `TrustStore`。目录上架冻结的高级权限才是那些 hook 的授权，桌面不再问一次。本地安装仍要人在对话框里接受风险。桌面确认的哈希始终进本机 `TrustStore` |
| 目录 zip 在传输中被调包，或未签名包被这两个函数当成通过 | 高 | 解包前失败关闭：哈希缺失或不是 64 位十六进制、签名为空、算法不是 ed25519、或 `len(fingerprints) == 0`（nil 和 `make` 出来的空切片都算），都不调用校验函数。长度为 0 时签名函数会跳过钉死。这四项过了，才对原始 zip 字节调用 `verifyDownloadedSkillPackageSHA256` 与 `verifyDownloadedSkillPackageSignatureWithTrustedFingerprints`。它们单独返回 nil 不是发行者完整性。真正验失败时用 `strings.Contains` 或完整 `fmt` 文本来认 `package integrity checksum mismatch: expected sha256 %s, got %s`、`package integrity signature public key is not trusted: %s`、`package integrity signature verification failed`。不调用 `InstallToDirWithIntegrity` |
| 企业策略已拒绝外部安装，桌面仍去下载 | 高 | 下载前先 `RejectNonEnterpriseInstall`。挡住则返回 `enterprise policy only allows installing skills from enterprise Hub`，不购买，不取 zip。企业 zip 只在 `RemoteHubURL` 已设置时从版本行的 `package_url` 取，不向 HubCenter 请求 `GET /api/capabilities` |
| 付费行被 `DecideCapabilityInstall` 截走，或用错的购买接口 | 高 | 已拥有或免费直接下载。未拥有的付费行先 `POST /api/v1/plugins/{id}/purchase`。不调用 `PurchaseSkillSuite`。不把已拥有的行以 `pricing=paid` 送进 `DecideCapabilityInstall`。下载头只有 SkillMarket 会话令牌 |
| 开发中的插件把 MaClaw GUI 打崩 | 高 | `corelib/plugin/sandbox` 在临时进程里 `go build` 并对话，不登记 `GoModuleSupervisor`。专家提示禁止开发期安装或启用。用户确认后的安装仍走信任或目录路径 |
| 目录包里夹带已编译 exe | 高 | 入库和下载解包都拒绝 `*.exe` 与 `bin/plugin`、`bin/plugin.exe`。运行的二进制只由本机 `go build` 产出 |
| zip slip / git 检出写到安装根之外 | 高 | 复制和 unzip 做路径清洗 |
| 插件把宿主的准入拒绝翻成允许 | 高 | 不是权限，两条通道都关闭。宿主拒绝（`stale_surface`、grant / intake / 收据边界、`semanticRouteAuthorityLossResult`）不向插件发送任何 hook，也不发送决定请求。没有 `tool.deny` 时不发送执行前的决定请求，只在已订阅时发送观察者 `hook_event`。`tool.deny` 只在宿主已经允许之后才能否决。决定请求超时或进程崩溃：不额外否决。观察者响应里的 `cancel` / `args` / `result` 仍丢弃，记 `hook_mutation_ignored` |
| 已上架插件使用高级 hook | 高 | 管理员逐项看见并冻结的授权，不是沙箱。多个 `tool.deny` 等齐，任一 `deny:true` 不执行。多个 `tool.rewrite_args` 按插件 id 升序套用后只复验一次，不第二次 `Admit`。`semanticCanonicalArguments` 与 `AllowsArguments` 必要，但不是路径牢笼。执行前对改写后的规范参数做禁闭：文件系统每个路径参数走 `resolvePathInsideWorkspace` 和处理器已有的拒绝；shell 重跑 `executeTrustedShell` 的五道守卫，并拒绝会被判到绑定工作区之外的路径；会解析路径的遗留工具不能只靠 `AllowsArguments`。复验或禁闭失败不执行，不记成功结果：协调路径 `Unexecuted` 后 `RetractUnexecuted`，journal 路径仍 `Complete`，不用 `plugin_tool_error`。`tool.rewrite_result` 上限 256 KiB，只改执行返回后的 `Result`；超时或崩溃保持 `Succeeded` 和原文，宿主记录保留原文，不再结算一次。`prompt.append` 只能加在宿主安全段之后，上限 4 KiB，不能删、不能重排；围栏路径只在围栏之后调用一次，同一字符串的第二次调用是空操作。`session.context` 上限 2 KiB，不给 `memory.db`。高级名字是当前批准集的子集（相同或更小）时，目录行换成新 zip、哈希和签名，批准集改成交集，提交行不回到 `pending`。只有新增高级名字才把提交行设回 `pending` 并留着原来的 zip。桌面仍核对新的哈希和签名 |
| 本地安装得到声明的全部高级权限 | 高 | 不经 HubCenter 审核。信任对话框列出基础和高级每一项，并写明这台电脑上的人接受风险。确认才写入 `advanced_grants`。这是明示的风险接受。把目录下载改名冒充本地来源不能绕过批准集：「从目录安装」始终走 `channel=catalog`。只有用户自选的目录、git、zip 才走这条对话框 |
| 把「本地不管权限」理解成企业策略失效 | 高 | 权限档位不绕过来源策略。`RejectNonEnterpriseInstall` 在策略打开时仍挡住企业 Hub 以外的安装，错误仍是 `enterprise policy only allows installing skills from enterprise Hub`。策略允许、或策略关闭时，本地安装才按声明授予权限 |
| 插件页面在 WebView2 里碰到宿主 DOM 或 Wails | 高 | 只接受 `ui_ready` 的端口，并由宿主拼 `http://127.0.0.1:<port>/`。带 URL 或非回环地址则拒绝挂载。iframe 沙箱不含 `allow-same-origin` 与 `allow-top-navigation`。不把 `window.go` 交给该帧。停用、崩溃或离开该模式时卸掉 iframe。sidecar 以用户身份跑、页面能访问回环，这一点不是新权限 |
| 日志把工具参数原文写出去 | 中 | 观察者 `hook_event` 不含参数和结果正文。`hook_rewrite_args` / `hook_rewrite_result` 只发给持有对应授权的插件。摘要日志仍不打参数。改写前的原文留在宿主的工具结果记录里，不进 `maclaw.log` 的摘要行。sidecar 日志只收 stderr。`build-record.error` 截断且不带环境 |
| 项目目录里的 exe 被提交或被当成源码的一部分再哈希 | 中 | `bin/`、`cache/`、`data/`、`logs/`、`.git/` 不进 `source_sha256`；宿主写的根上 `build-record.json` / `state.json` 也不进。其余文件都进，包括 embed 资源。安装时写 `.gitignore` |
| 改了 embed 的 html / json 却沿用旧 sidecar | 高 | 哈希不是 `*.go` 白名单。那些文件一变就要求重新信任再编译 |
| Windows 上 `go build -o` 打到被锁的 `plugin.exe`，或失败编译截断上一份好的二进制 | 高 | 先改名为 `.prev`。共享冲突则 `build_failed`，旧 exe 仍是启动目标。成功路径编到 `.new`，记下 `binary_sha256` 再替换。失败则删除 `.new` 并还原 `.prev` |
| 测试里真的拉起 `go` 或插件进程 | 中 | 与 `errLocalMCPSpawnSuppressedUnderTest` 同一原则：`go test` 下默认不执行真实编译。测试注入 `goBuildCommand`。要测进程时用 `GO_WANT_HELPER_PROCESS` 重入测试二进制，禁止 `npx` / 真实模块下载 |

插件与宿主之间没有共享内存。sidecar 挂了只影响自己的工具。宿主进程不加载插件代码。

`GOSUMDB` 不允许设成 `off`，但它挡不住本地 `replace`。编译不走网络靠的是 `GOPROXY=off`、`-mod=readonly`，以及沙箱上的 import 扫描。`GOTOOLCHAIN=local`，并且 `go.mod` 的 `go` 行高于本机工具链时在 `go build` 之前失败，避免编译阶段再下载工具链。`go version` 用 `go/version` 比较 `go1.X.Y`，不用字符串前缀。

## Observability

日志家族：`corelib.MaclawLogsDir()`，即 `~/.maclaw/logs`。

| 输出 | 内容 |
| --- | --- |
| `maclaw.log` 一行摘要 | `[plugin] name=%s scope=%s phase=%s duration_ms=%d pid=%d exit=%d status=%s` |
| `logs/plugins/<scope>-<name>.log` | 编译合并输出（截断 1 MiB）、sidecar stderr、协议错误 |

`phase` 只用：`trust`、`build`、`start`、`ready`、`call`、`hook`、`exit`、`stop`。`call` 和 `hook` 不打参数。编译失败把 `go` 的最后 2 KiB 写进插件日志，摘要行只写 `status=build_failed` 和耗时。

没有新的远程指标。MVP 不做 Prometheus。页面「查看日志」读尾部 16 KiB。进程退出时摘要行带 exit code。pid 在 start 行。

功能开关关闭时 supervisor 不启动，不应再刷心跳日志。

## Rollout Plan

1. 开关 `plugins_enabled` 默认关。开发者在本机显式打开后才能看到飞出项。
2. PR1–PR2 即使合入，默认配置下用户看不见、也不会编译。
3. PR3 页面和 PR5 参考插件在开关打开时走通：安装 `examples/plugins/hello`，编译，调用 `echo`，停用，删除。
4. PR4 管理台分类、审核队列、源码 zip 和购买接口可以先于桌面开关上线。它不触发编译。桌面 zip 下载在 PR7。提交行的 `pending` 不进桌面列表。目录行没有 status；已经可见的 zip 仍在列表里，包括尚未购买的付费行。已登录列表才带这些付费行。购买不是发现调用。
5. PR6 的预览模式在 PR3 之后。开关关闭时右缘没有「插件」。PR4 不依赖 PR6，目录分类可以先上线。
6. PR7 在 PR3 与 PR4 之后。开关关闭时插件页不出现，「从目录安装」也不出现。PR7 不让 HubCenter 执行 `go build`。高级权限的桌面授予和 hook 分发检查在 PR7，不在 PR2。
7. 回滚：把开关设回 false（或删除该字段）。supervisor 停掉全部 sidecar 并摘掉 kind=`plugin` 的目录项，同时卸掉预览 iframe。安装目录保留，不自动删除，避免回滚把用户源码清掉。再次打开开关时按哈希规则决定是否重编。
8. 不需要数据迁移以外的桌面 sqlite 变更。HubCenter 表是 `IF NOT EXISTS`，回滚代码后表可以留着，旧中心会忽略它。
9. PR8 公开编写说明、内置「插件开发专家」和测试沙箱。它不把插件装进正在运行的 GUI，也不依赖 PR4 的店面。它依赖 PR7 已经提供的 `appendPluginPromptGrants`。专家会话是 `expertTaskSessionUserID`，只在任务记录的 `working_dir` 里打源码 zip。`isPureCodingWorkbenchSession` 为真只是会话检查。开始是用这个用户 id 和非空的 `liveLocalCodingExecDir` 调用 `rearmStickyLocalCodingEnvironment`，`pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 都写上之后，`consumePendingTemplateSubAgentExecution` 才进入 `runCodingTemplateSubAgent`。空的工作根不是开始。只把会话判成工作台不会注入说明。这条臂不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。

不设百分比灰度服务。这是桌面本地功能，开关就是灰度。

## Risks

| 风险 | 严重性 | 处理 |
| --- | --- | --- |
| 用户确认后 sidecar 仍是任意代码 | 高，接受 | 信任文案写清楚「源码可读，编译结果仍会执行任意代码」。进程隔离只保护宿主不崩溃，不保护用户文件 |
| 误接 `plugin.Bootstrap` 导致 local MCP 双启动 | 高 | 第 6 节禁止。评审时搜 `plugin.Bootstrap(` 的 GUI 调用应为 0 |
| 语义 dispatch 改错，插件绕过 admission，或 kind 在 `Project` / 门卫处被丢掉 | 高 | 第 6 节的整条投影都要接上。测试：渲染出的名字是 `plugin__<id>__<tool>`，准入之后只调用 `CallBoundPlugin`；过期 id 返回 `dynamic_binding_stale`。拒绝路径不发 hook，也不发决定请求 |
| 已返回的插件调用停在 awaiting，外层再 `CompleteWithArtifacts` 一次 | 高 | 第 6 节第 9 步。`x:plugin:` 同步观察。`plugin_tool_error` 写在调用方进入 `finishCoordinatedDynamicDispatch` 的条件上，也写进 `settledInstalledMCPToolRejection`。执行前否决：协调路径 `RetractUnexecuted`，journal 路径仍 `Complete`，不用这个原因码。`hook_rewrite_result` 只改返回后的 `Result`，崩溃保持 `Succeeded` 和原文。测试：`echo` 的正文到达模型；`ok:false` 不是 awaiting，也不第二次完成 |
| 插件界面另开窗口或画进聊天顶栏 | 中 | 只用 `AssistantPreviewPane` 的模式 `plugin`。顶栏按钮在该模式内部。无 `ui` 的插件不加标签 |
| 把购买、企业授权或目录签名当成信任，或把审核当成沙箱 | 高 | 三件事都在哈希确认之前，也都不是高级 hook 的授权。授权是上架冻结的批准集，或本地对话框里的风险接受。挡住的企业策略不下载。权限档位不使 `RejectNonEnterpriseInstall` 失效 |
| 没有授权却发出变异 hook，或 `tool.deny` 把宿主拒绝翻成允许 | 高 | PR7 在 `im_agent_loop_shared.go` 和 `plugin_supervisor.go` 查 `advanced_grants` 之后才发送。没有 `tool.deny` 不发 `hook_decide`。宿主拒绝不进这条路径。超时不否决 |
| `ExecuteSelectionWithEffects` 签名被扩大，mobile / coding 全部跟着改 | 中 | `AttachPluginDynamicProviders` 把 caller 放在 binding 上，不改函数签名 |
| 插件 import 了标准库和 SDK 以外的模块 | 中 | 扫描直接 `build_failed`。不下载。10 分钟超时只覆盖本机编译，失败信息告诉用户可点重建 |
| stdout 被插件日志污染，或健康检查在长 `Call` 期间把进程杀掉 | 中 | SDK 按 id 复用；非 JSON 的 stdout 行杀死进程；日志只走 stderr |
| Windows 无 Job Object 时子进程残留 | 中 | 必须走已有 `TerminateCommandTree`，禁止只 `Process.Kill` 父进程 |
| 项目插件 `bin/` 污染 git status | 中 | 安装时写 `.gitignore` |
| 管理台 JS 裸中文导致校验失败或乱码 | 低 | 新字符串只用 `\uXXXX` |
| 没有 Go 的用户以为整个「扩展」坏了 | 中 | 错误只出现在插件行。技能和连接器不依赖这次编译 |
| 参考插件 examples 被 `go test ./...` 当成主模块的一部分编进 GUI | 低 | `examples/plugins/hello` 使用自己的 `go.mod`，主模块不 import 它 |

## Open Questions

已决定：公开能力市场把插件做成可购买商品。桌面拿到的是已签名源码 zip，不是 git URL。企业拒绝外部安装只走 `RejectNonEnterpriseInstall`。已登录的 `GET /api/v1/plugins` 返回每一条可见目录行，含尚未购买的付费行，并带 `owned`。下载仍只给可见免费行或有效购买。`owned` 为假且 `pricing` 不是 `free` 时才购买。购买不是发现调用。见 Key Decisions 5 与 15。

已决定：插件权限分基础和高级。高级是具名授权。目录提交进审核队列，上架冻结批准集；本地安装由这台电脑上的人在信任对话框里接受风险。见 Key Decision 17。

已决定：付费下载不走 `DecideCapabilityInstall` 的 `paid_external_capability` 短路，也不调用 `PurchaseSkillSuite`。目录行有数字 `price`。先生成 `hc_plugin_purchases.id`，再 `Debit(ctx, userID, amount, skillID, purchaseID, desc)`；插入失败则用同一个 id `Credit`，`settled=true`。不写入 `sm_suite_purchases`。HubCenter 下载带 SkillMarket 会话令牌。企业版本列表是已经存在的 `{RemoteHubURL}/api/capabilities/{id}/versions`，头是 `RemoteViewerToken`，不新加路由，不用 `capabilityMarketBaseURL`。批准集是版本行的 `approved_permissions`，由 hub 迁移加上，与 `permissions_json` 分开。签名在调用现有校验函数之前失败关闭，`len(fingerprints) == 0` 也算失败。见 Key Decision 15。

已决定：Hub 公开 `GET /docs/maclaw_plugin`，字节只有 `corelib/plugin/spec/maclaw_plugin.md` 一份。内置专家 `builtin-plugin-author` 的任务带 `coding_dev`。编程回合跑在 `expertTaskSessionUserID` 上，不是 `projectSessionOwnerID`。`isPureCodingWorkbenchSession` 为真只是会话检查。宿主在 `rearmStickyLocalCodingEnvironment` 用这个用户 id 和非空的 `liveLocalCodingExecDir` 写上 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 之后，经 `consumePendingTemplateSubAgentExecution` 进入 `runCodingTemplateSubAgent`，才注入说明。空的工作根不是开始。只把会话判成工作台不会注入说明。这条臂不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。工作目录必须是绝对路径，且 `looksLikeManagedTaskIdentity` 为假。测试二进制 `plugintest` 放在 GUI 旁边，命令是 `plugintest -dir <working_dir>`，进程内调用 `sandbox.Run`，不装进正在运行的 GUI。见 Key Decision 18。

其余产品选择已记在 Key Decisions，不再重复开放。

## References

- `corelib/plugin/plugin.go`、`types.go`、`manifest.go`、`discovery.go`、`registry.go`、`bootstrap.go`、`trust.go`、`adapter_local_mcp.go`
- `docs/maclaw-plugin-system-zh.md`（`native` = 编译时注册；本文是安装时半边）
- `docs/maclaw-pet-visual-upgrade-and-plugin-system-design-zh.md`（禁止 `type: pet`）
- `tui/commands/plugin.go`（`plugin add` = skills + MCP）
- `guiapp/frontend/src/components/layout/SidebarNavRail.tsx`、`SidebarNavRailPieces.tsx`、`SidebarNavIcons.tsx`
- `guiapp/frontend/src/components/pages/SkillsPage.tsx`、`MCPPage.tsx`
- `guiapp/frontend/src/components/remote/MCPManagementPanel.tsx`、`SkillsManagementPanel.tsx`
- `guiapp/frontend/src/App.tsx`、`appLazyComponents.ts`、`utils/guiNavLink.ts`
- `guiapp/frontend/src/components/layout/mainTopHeaderTitle.ts`
- `corelib/guinav/link.go`
- `guiapp/semantic_dynamic_providers.go`（`semanticDynamicInventory`、`executeSemanticDynamicProviderWithContext`）
- `guiapp/semantic_tool_routing.go`（`semanticPlanForTurnWithContextAndClassificationAndAttachmentsWithSession`、`semanticNeedsWithDynamicLookupForProviders`）
- `guiapp/semantic_provider_pin.go`（`semanticNamedProviderNeeds`）
- `guiapp/coding_dynamic_catalog.go`（`codingDynamicCatalogForIdentity`、`codingDynamicCapabilityNeeds`）
- `guiapp/im_agent_loop_shared.go`（`ExecuteToolCallWithContext`、`executeSemanticToolCallWithEpoch`、`executeCoordinatedSemanticToolCall`、`finishCoordinatedDynamicDispatch`、`usesUnifiedDynamicEffectCoordinator`、`semanticReceiptIntakeRejection`、`semanticRouteAuthorityLossResult`）
- `corelib/tool/semantic_dynamic_provider.go`（`DynamicProviderDescriptor.Project`）
- `corelib/tool/semantic_replan.go`（`SelectionIsDynamic`）
- `corelib/tool/semantic_model_name.go`（`InstalledMCPModelFunctionName`）
- `corelib/tool/semantic_effects.go`（`SelectionRequiresExternalReceipt`、`EffectExternalEffect`）
- `corelib/agentservice/dynamic_semantic_execution.go`（`BuildDynamicSemanticCatalog`、`ExecuteSelectionWithEffects`、`executeDynamicExternalEffect`、`dynamicSemanticDispatchErrorForExternal`）
- `corelib/agentservice/dynamic_effect_coordinator.go`（`synchronousDynamicEffectObservation`、`coordinateUnifiedSemanticExternalEffect`、`observeSynchronousDynamicExternalEffect`）
- `corelib/agentservice/dynamic_semantic_catalog.go`（`ProjectMCPDynamicProvider`）
- `corelib/agentservice/dynamic_capability_publisher.go`（`publishAutoMCPToolCapability`）
- `corelib/agentservice/mcp_auto_capability.go`（`AutoMCPCapabilityID`）
- `corelib/agentservice/dynamic_capability_contract.go`（`DynamicCapabilityContract.Digest`）
- `corelib/capability_market.go`（`DecideCapabilityInstall`；blocked reason：`enterprise_only_search`、`purchase_not_allowed`、`external_install_not_allowed`）
- `corelib/app_config.go`（`RejectNonEnterpriseInstall`、`ErrEnterpriseOnlyInstall`）
- `hub/internal/httpapi/marketplace_handlers.go`（`CapabilityInstallIntentHandler`、`importFreeHubCenterCapabilityForIntent`）
- `hub/internal/httpapi/router.go`（`POST /api/capabilities/{id}/install-intent`）
- `guiapp/app_wails_bindings.go`（`installMixedSkillWithIntegrityAndLocatorTrace` 在下载前调用 `RejectNonEnterpriseInstall`）
- `guiapp/capability_market_client.go`（`capabilityMarketBaseURL` 会退到 HubCenter；`capabilityMarketAuthToken` 不是插件 zip 的会话；客户端结构上的 `package_download_url` 不是企业列表字段）
- `guiapp/hubcenter_client_helper.go`（`getHubCenterBytes` 的 GET 不带 Authorization，插件 zip 不用它）
- `guiapp/skillhub_client.go`（`InstallToDirWithIntegrity` 随后 `ParseSkillHubDownloadJSON`；插件 zip 不调用它）
- `guiapp/skill_download_helper.go`（两个校验函数在空哈希、空签名、非 ed25519 时返回 nil；指纹函数在配置全无效时返回非 nil 的空切片，长度为 0 就跳过钉死；插件在 `len == 0` 时先失败关闭，再用 `strings.Contains` 或完整 `fmt` 文本认三条完整性错误）
- `hubcenter/internal/httpapi/skill_handlers.go`（`DownloadSkill` 用 `writeJSON` 返回技能 JSON，不是 zip）
- `hubcenter/internal/httpapi/skillmarket_handlers.go`（`PurchaseSkillSuite` 的 `GetSuite` 与 `creditsSvc.Debit` 的 402；插件购买不调用它。会话校验是同文件的 `extractSessionToken` + `authSvc.ValidateSession`）
- `hubcenter/internal/skillmarket/suite_purchase.go`（`CreateSuitePurchase`、`GetActiveSuitePurchase`：插件购买不走这两条）
- `hubcenter/internal/skillmarket/store.go`（`sm_suite_purchases` 仍只服务技能套件）
- `hub/internal/capability/service.go`（`CapabilitySummary` 无包字段；`VersionSummary` 今天有 `permissions_json`，没有 `approved_permissions`；`ListVersions` 要带上新列）
- `hub/internal/auth/identity_service.go`（`AuthenticateViewer`）
- `hub/internal/httpapi/botnode_doc.go`、`botnode_doc_test.go`（公开说明的响应头与测试形状）
- `guiapp/expert_builtin.go`（`builtinExperts`、`builtinExpertCreatedAt`；内置专家不推 Hub）
- `guiapp/app_project_search.go`（`insertExpertTaskRecordWithTitle`、`taskCodingDevTag`、`expertIDForTaskPath`）
- `guiapp/app_task_create.go`（`createTaskUnified` 的专家分支在 `coding_dev` 之前返回）
- `guiapp/coding_subagent.go`（`codingSubAgentCallbacks.BuildSystemPrompt` 的四处 `cachedSystemPrompt` 赋值，以及缓存已有值时的提前返回；`previewRouteProjectPath`）
- `guiapp/coding_env_session.go`（`stickyCodingMemoryKey` 不折专家缓存；`isPureCodingWorkbenchSession` 只是会话检查；`ensurePureCodingArmedForIncomingMessage` 在返回前对 `expertTaskSessionUserID` 调用 `rearmStickyLocalCodingEnvironment`）
- `guiapp/im_entry_execution.go`（`rearmStickyLocalCodingEnvironment` 在非空路径上写入 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath`；路径为空则直接返回；`consumePendingTemplateSubAgentExecution` 在 `(h *IMMessageHandler) liveLocalCodingExecDir` 为空时删掉这两张图并返回假）
- `guiapp/workflow_v2_integration.go`（`runCodingTemplateSubAgent` 调用 `ensureLoopCtxUserID`；`hasPendingTemplateSubAgentExecution` 要 `pendingV2SubAgentExecution` 再加上本地或远程挂起图）
- `guiapp/im_agent_loop_start.go`（启动路径不调用 `systemPromptWithTaskAnchor`；`appendPluginPromptGrants` 在会话上限与能力扩展之后调用一次）
- `guiapp/im_agent_loop_shared.go`（`systemPromptWithTaskAnchor`、`refreshedSystemPrompt`、`RefreshAfterToolExecution`、`UpgradeLightPromptToFull`、`semanticCanonicalArguments`、`legacySurface.AllowsArguments`）
- `guiapp/frontend/src/components/ai/task-config/taskConfigSend.ts`（`runTaskConfigSend`）
- `hubcenter/internal/httpapi/capability_market_handlers.go`
- `hubcenter/internal/store/sqlite/migrations.go`（`RunMigrations`）
- `hubcenter/internal/httpapi/router.go`、`admin_middleware.go`（`RequireAdmin`）
- `hubcenter/internal/notification/store.go`（唯一的 `InitSchema`，不要把目录表放这里）
- `hubcenter/web/admin/index.html`（`#tab-skillhub`；子分类今天是 `catalogSubTabAll` / `Skill` / `MCP` / `Workflow` / `App`，尚无 Plugin）
- `hubcenter/web/admin/assets/js/ha-news-admin.js`（`switchCatalogSubTab`，tabs 为 `all` / `skill` / `mcp` / `workflow` / `app`）、`gossip-admin.js`（`applySkillHubI18n`、`skillCategoryBadge`）
- `hubcenter/web/admin/assets/js/latex-template-admin.js`（审核队列的现成模块；运行时注入，ASCII）
- `hubcenter/internal/httpapi/latex_template_handlers.go`（`adminReviewTemplate`：`POST /api/admin/latex-templates/{id}/review`，动作在 body）
- `hubcenter/internal/httpapi/router.go`（上述 review 路由在 `RequireAdmin` 之后）
- 将新增 `hubcenter/web/admin/assets/js/plugin-catalog-admin.js`（插件队列，状态 `pending` / `listed` / `rejected`）
- `corelib/im/types.go`（另一套 `Plugin` 接口）
- `corelib/accessibility/uia_csharp_windows.go`（已有的「本机编译 sidecar」先例，只借鉴超时和输出路径，不复用 C# 工具链）
- `guiapp/frontend/src/components/ai/AssistantPreviewPane.tsx`（`PreviewPaneMode`、`availableModes`、`PreviewTabRail`、`mc-assistant-preview-mode-tabs`）
- `guiapp/frontend/src/components/ai/AIAssistantPanel.tsx`（挂载 `AssistantPreviewPane`）

## PR Plan

### PR1 — SDK、协议、sidecar supervisor（无 GUI）

- 标题：`plugin: add go_module sidecar build and stdio protocol`
- 文件：`corelib/plugin/types.go`、`manifest.go`、`trust.go`、`sdk/`（新，含 `go:embed` 进宿主的那份源码）、`sidecar_protocol.go`、`sidecar_supervisor.go`、`gomodule_build.go` 及对应测试
- 依赖：无
- 说明：新类型 `go_module`、manifest v1（含 `permissions` 的高级名字）、按安装根哈希的信任记录、沙箱 import 扫描、离线 `go build -mod=readonly`（`GOPROXY=off`、`GOTOOLCHAIN=local`）、编到临时 exe 再替换、NDJSON 按 `id` 复用、一进程监督。协议认识 `hook_decide`、`hook_rewrite_args`、`hook_rewrite_result`、`prompt_append`、`session_context`，但本 PR 的宿主不发送它们。观察者 `hook_event` 上的变异字段丢弃。本地安装不放宽 import 扫描和 `GOPROXY=off`。不调用现有 `Bootstrap` 去启动旧类型。不把 `go_module` 登记进 `tool.Registry`。测试不跑真实工具链，也不访问网络。`CreateAdapter` 对 `go_module` 返回 nil 并有明确日志，避免被 `LoadAndStart` 当成「无适配器」却又半启动。协议测试要覆盖：`call_tool` 未返回时 `health` 仍能按 id 应答；stdout 非 JSON 行终止进程；格式正确的 `ui_ready` 不因未知响应被杀死。

### PR2 — 接入 GUI 语义目录，并真正发出观察者 hook

- 标题：`guiapp: publish go_module tools on the semantic plugin family`
- 文件：`corelib/tool/semantic_dynamic_provider.go`（`Project` 接受 `plugin`）、`corelib/tool/semantic_replan.go`（`SelectionIsDynamic`）、`corelib/tool/semantic_model_name.go`（`InstalledPluginModelFunctionName`）、`corelib/agentservice/plugin_auto_capability.go`（`AutoPluginCapabilityID`）、`corelib/agentservice/dynamic_capability_publisher.go`（`publishAutoPluginToolCapability`）、`corelib/agentservice/dynamic_semantic_catalog.go`（`ProjectPluginDynamicProvider`）、`corelib/agentservice/dynamic_effect_coordinator.go`（kind `plugin` 且能力前缀 `x:plugin:` 时 `synchronousDynamicEffectObservation` 为真，不查 `reviewedMCPEffectDefersObservation`）、`corelib/agentservice/dynamic_semantic_execution.go`（`AttachPluginDynamicProviders` 与 dispatch 臂，不改 `ExecuteSelectionWithEffects` 签名；`dynamicSemanticDispatchErrorForExternal` 把解析到的 `ok:false` 记成 `plugin_tool_error`）、`corelib/app_config.go`（`PluginsEnabled`）、`guiapp/plugin_supervisor.go`、`guiapp/semantic_dynamic_providers.go`（库存与 `executeSemanticDynamicProviderWithContext`）、`guiapp/semantic_tool_routing.go`（`semanticNeedsWithInstalledPlugins`）、`guiapp/semantic_provider_pin.go`（`semanticNamedPluginNeeds`）、`guiapp/coding_dynamic_catalog.go`（挂上 plugin 切片，不放宽 `codingDynamicCapabilityNeeds`）、`guiapp/im_agent_loop_shared.go`（准入成功之后的观察 hook；`usesUnifiedDynamicEffectCoordinator` 接受 `plugin`；调用方进入 `finishCoordinatedDynamicDispatch` 的条件，以及 `settledInstalledMCPToolRejection`，都加上 `plugin_tool_error`。该条件不在 `finishCoordinatedDynamicDispatch` 函数体里面）、`guiapp/app.go`（就绪后按开关启动 supervisor）
- 依赖：PR1
- 说明：开关默认关。不调用 `plugin.Bootstrap`。不写入 `tool.Registry`。kind=`plugin` 的覆盖族与 MCP 族分开。宿主发布契约之后工具才进目录；效果类固定 `EffectExternalEffect`。桌面助手回合用可选的 `x:plugin:` 需求渲染 `plugin__<id>__<tool>`。编程回合的快照包含这一片，但本 PR 不放宽 `codingDynamicCapabilityNeeds`，所以不渲染、不调用。`coding.tools` 的按插件补需求在 PR7。hook 只在准入成功后发出观察者 `hook_event`，不能改结果；响应里的变异字段记 `hook_mutation_ignored`。本 PR 不发送 `hook_decide` 或改写请求。没有授权时的行为就是这一条。编程 `ExecuteTool` 不接。无管理页。`x:plugin:` 调用同步观察：返回正文就是收据，模型结果是这段正文且 `Succeeded`。行只经 `finishCoordinatedDynamicDispatch` 收口。解析到的 `ok:false` 在观察之前映射成带类型的错误，原因码 `plugin_tool_error`，与 `mcp_tool_error` 一起出现在调用方条件和 `settledInstalledMCPToolRejection` 里；进程丢失或超时仍是 unknown。执行前否决不使用这个原因码。测试：已发布工具被渲染、准入、只经 `CallBoundPlugin`；`echo` 的正文是成功结果；`ok:false` 是失败结果，不是 awaiting，也不是第二次 `CompleteWithArtifacts`；过期插件 id 为 `dynamic_binding_stale`；观察者响应里的 `cancel` 不改变工具结果。

### PR3 — 扩展飞出菜单与插件管理页

- 标题：`gui: add Plugins entry under Extensions`
- 文件：`SidebarNavRail.tsx`、`SidebarNavRailPieces.tsx`、`SidebarNavIcons.tsx`、`SidebarNavRail.test.tsx`、`components/pages/PluginsPage.tsx`、`components/plugins/PluginManagementPanel.tsx`、`App.tsx`、`appLazyComponents.ts`、`mainTopHeaderTitle.ts`、`utils/guiNavLink.ts`、`corelib/guinav/link.go`、对应 Wails 绑定方法（`guiapp` 导出，内部调 PR2 supervisor）
- 依赖：PR2
- 说明：飞出第三行，独立页，状态和操作如第 8 节。用户自己提供的安装来源是本地目录、git、zip。本地信任对话框列出基础和高级每一项权限，文案写明这台电脑上的人接受风险；确认后把声明写入 `advanced_grants`。本 PR 不发送变异 hook，那一步在 PR7。信息架构写上「购买」和「从目录安装」。行从 PR7 的已登录列表来：`owned` 为假且 `pricing` 不是 `free` 时画「购买」。按钮的下载、批准集交集和签名校验在 PR7，本 PR 不调用 `/api/admin/plugin-catalog`，也不实现该读接口。开关关闭时没有这一行。不改技能页和 MCP 页的内部结构。企业策略打开时，本地安装仍先过 `RejectNonEnterpriseInstall`。

### PR4 — HubCenter 能力目录分类 `plugin`

- 标题：`hubcenter: add plugin capability catalog category`
- 文件：`corelib/capability_market.go`、`hubcenter/internal/store/sqlite/migrations.go`（`hc_plugin_catalog` 增加数字列 `price`，与 `pricing` 分开；另有 `approved_permissions`、`hc_plugin_submissions` 与 `hc_plugin_purchases`）、`hubcenter/internal/httpapi/router.go`、新的 admin handler（由 `router.go` 用 `RequireAdmin` 注册，含 `GET /api/admin/plugin-submissions` 与 `POST /api/admin/plugin-submissions/{id}/review`）、`POST /api/v1/plugins/submissions`、非管理员 `POST /api/v1/plugins/{id}/purchase`（`extractSessionToken` + `authSvc.ValidateSession`，先生成 `hc_plugin_purchases.id`，再 `Debit(ctx, userID, amount, catalogID, purchaseID, desc)`，插入失败则 `Credit(ctx, userID, amount, true, catalogID, purchaseID, "rollback failed plugin purchase")`，不调用 `PurchaseSkillSuite`，不写 `sm_suite_purchases`）、`hubcenter/web/admin/index.html`、`ha-news-admin.js`、`gossip-admin.js`、新的 `plugin-catalog-admin.js`。JS 内中文只用 `\uXXXX`，按钮文案用 `\u63d2\u4ef6`。审核模块对齐 `latex-template-admin.js` 与 `adminReviewTemplate`（动作在 body），状态用 `pending` / `listed` / `rejected`
- 依赖：无代码依赖 PR1（目录不编译）。可以和 PR3 并行。本 PR 实现非管理员购买接口，不实现桌面 zip 下载，插件页的「从目录安装」不在这里实现
- 说明：管理台子分类、独立 view，以及用户提交队列，不只是手写目录行。队列展示包身份、哈希和每一项权限，高级权限逐行。只含基础权限的提交可以上架，批准集写成 `[]`。`list` 把本次勾选的高级名字冻结到 `approved_permissions`，不与旧集取并。新 zip 的高级名字若是当前 `approved_permissions` 的子集（集合相同，或更小），替换目录行的 zip、哈希和签名，提交行不回到 `pending`，批准集改成交集；只有新出现的高级名字才把提交行设回 `pending`，目录行的 zip 不动，直到下一次 `list`。`reject` 不删除、不隐藏已有目录行。目录表没有 status 列。`approved_permissions` 与 `declared_permissions` 默认 `'[]'`。表在 `RunMigrations`，含 `package_zip`、`package_sha256`、`package_signature`、`pricing`、数字 `price`、`approved_permissions`，另有 `hc_plugin_submissions`，不在通知库的 `InitSchema`。管理员上传源码 zip，并填写 `price`。付费标签而 `price` <= 0 时保存失败。购买接口在本 PR：校验 skillmarket 会话。先生成 `hc_plugin_purchases.id`，再 `creditsSvc.Debit(ctx, userID, price, catalogID, purchaseID, desc)`（402 正文是这次 `Debit` 的 `err.Error()`）。`skillID` 是目录 id。用同一个 id 写入 `plugin_id`、`buyer_id`、`buyer_email`、`amount_paid`、`version`、`status=active`。`buyer_id` 是会话用户。插入失败且已经扣款时 `creditsSvc.Credit(ctx, userID, price, true, catalogID, purchaseID, "rollback failed plugin purchase")` 退回同一金额。不调用 `PurchaseSkillSuite`，不写 `sm_suite_purchases`。不把记录写入 skill store，也不写入 `capability_market_mcp_catalog`。不在中心执行 `go build`。`CapabilityTypePlugin` 与 `NormalizeCapabilityType` 收成 `plugin`。导入 API 对 `capability_type=plugin` 返回 `use plugin-catalog`。`DecideCapabilityInstall` 仍不按类型分叉，但本 PR 不把桌面安装接到它的付费短路上，也不在这里查 hook 授权。下载路由的桌面调用在 PR7。管理路由保持 `RequireAdmin`。购买路由不要 `RequireAdmin`。提交行的 `pending` 不出现在公开列表。目录行没有 status；`visible=1` 的行仍在已登录列表里，包括未购买的付费行。该列表的桌面调用在 PR7。

### PR5 — 参考插件与文档

- 标题：`docs: record install-time go_module plugins and add hello sample`
- 文件：`examples/plugins/hello/`（独立 `go.mod`，一个 `echo` 工具）、`docs/maclaw-plugin-system-zh.md`
- 依赖：PR1 的 SDK 源码路径稳定；文档在 PR3/PR4 的界面名词冻结后改
- 说明：更新文档时明确写出两套 Go 路径：`native` 仍是编译期 `EntryPointProvider`；`go_module` 才是安装时 sidecar。删除或改写任何「native 会在安装时编译」的暗示。参考插件不被主模块 import。桌面助手点名 `echo` 时，`semanticNamedPluginNeeds` 发出 `x:plugin:` 需求，模型看到的函数名是 `plugin__hello__echo`。`hello` 只有工具，不带 `ui`，`echo` 不依赖页面。文档用一小节记下预览区界面，并说明以后可以另加一个很小的带界面样例。附一节：没有 Go 时用 `script`、`mcp`、`local_mcp`、`nlskill`。宠物、IM 通道、`plugin add` marketplace 保持原系统。公开店面的下载与「从目录安装」在 PR7，不在本 PR。界面实现不在本 PR。文档写明：没有高级授权时 hook 只观察；`coding.tools` 才让编程回合选用该插件的工具；本地信任接受风险，目录上架冻结批准集。`hello` 不声明高级权限。公开编写说明、内置开发专家和测试沙箱在 PR8，不并进本 PR：本 PR 只留 hello 样例和给读者的系统说明，Hub 路由与专家任务单独评审。

### PR6 — 助手预览区里的插件界面

- 标题：`gui: show an optional go_module page in the assistant preview`
- 文件：`corelib/plugin/sdk`（仅绑定 `127.0.0.1:0` 并发送 `ui_ready`）、`corelib/plugin/sidecar_protocol.go`、`guiapp` 里记下回环端口的 supervisor、`guiapp/frontend/src/components/ai/AssistantPreviewPane.tsx`（`PreviewPaneMode` 增加 `"plugin"`，只在有运行中的界面时推入 `availableModes`）、`guiapp/frontend/src/components/plugins/PluginManagementPanel.tsx`（「打开界面」）、对应测试
- 依赖：PR3。PR3 已经带上 PR1 的 sidecar 和 PR2 的开关。不依赖 PR4，HubCenter 目录也不依赖本 PR。不依赖 PR5。可以在 PR4、PR5 之前或之后合并，只要 PR3 已在
- 说明：无 `ui` 的插件不加预览标签。有界面时用现有右缘 `PreviewTabRail`，不新开窗口，不在聊天顶栏加按钮。模式内部顶栏按 `ui.title` 切换正在运行的插件页面。iframe 只打开宿主拼出的 `http://127.0.0.1:<port>/`，沙箱隔离父页面。非回环 `ui_ready` 拒绝挂载。停用或崩溃时卸掉 iframe；一个都不剩时去掉该模式。`plugins_enabled` 关掉时不出现。云端 cover、文件伴读、编程 `ExecuteTool` 不挂。不把 `examples/plugins/hello` 的 `echo` 改成依赖页面。不实现目录下载。

### PR7 — 桌面从目录安装已签名源码包

- 标题：`gui: install a purchased go_module from the signed catalog zip`
- 文件：`hubcenter/internal/httpapi/router.go`（不带 `RequireAdmin` 的 `GET /api/v1/plugins` 与 `GET /api/v1/plugins/{id}/download`；购买路由本身在 PR4）、对应 download handler（校验 SkillMarket 会话；已拥有或免费才返回 zip）、`hub/internal/store/sqlite/migrations.go`（`ALTER TABLE capability_versions ADD COLUMN approved_permissions TEXT NOT NULL DEFAULT '[]'`）、`hub/internal/capability/service.go`（`VersionSummary`、`ListVersions` 与 plugin-package 的 upsert 带上该列，不把 `permissions_json` 当批准集）、`hub/internal/httpapi` 的企业 Hub `GET /api/v1/plugins/{id}/download`（`AuthenticateViewer`，`application/zip`）与 `POST /api/admin/capabilities/{id}/plugin-package`（今天不存在，本 PR 新增）、`guiapp` 客户端（HubCenter 下载只带 `Authorization: Bearer <SkillMarketSessionToken>`，不调用 `getHubCenterBytes`，不使用 `capabilityMarketAuthToken`；企业侧只在 `RemoteHubURL` 已设置时读 `{RemoteHubURL}/api/capabilities/{id}/versions`（扩展已有的 `CapabilityVersionsHandler`，不新加路由；不用 `capabilityMarketBaseURL`，不用 `capabilityMarketAuthToken`）上的 `package_url` / `package_checksum` / `package_signature` / `approved_permissions`，下载头是 `Authorization: Bearer <RemoteViewerToken>`）、`PluginManagementPanel.tsx` 的「购买」与「从目录安装」、解包前的失败关闭（不调用 `InstallToDirWithIntegrity`）、`guiapp/im_agent_loop_start.go` 与 `guiapp/im_agent_loop_shared.go` 的 `appendPluginPromptGrants`（围栏路径在围栏之后一次；不走围栏的路径在 `systemPromptWithTaskAnchor` 末尾一次；启动路径在会话上限与能力扩展之后一次；第二次调用是空操作）、`guiapp/im_agent_loop_shared.go`（准入成功后的插入点，发变异请求前查授权；多个 deny 等齐，rewrite 按插件 id 升序，复验先走 `semanticCanonicalArguments` 或 `AllowsArguments`，再对改写后的规范参数做路径禁闭（`resolvePathInsideWorkspace` 与 `executeTrustedShell` 的五道守卫），不第二次 `Admit`）、`guiapp/plugin_supervisor.go`（无授权不发送 `hook_decide` / 改写 / `prompt_append` / `session_context`）、`guiapp/coding_dynamic_catalog.go`（仅为持有 `coding.tools` 的插件补 `x:plugin:` 需求）、对应测试
- 依赖：PR3（页面上要有按钮的位置）、PR4（表、`package_zip`、数字 `price`、购买接口、`CapabilityTypePlugin`）。不依赖 PR5、PR6、PR8。可以在 PR6 或 PR8 之前或之后合并。HubCenter 仍不执行 `go build`
- 说明：已登录的 `GET /api/v1/plugins` 返回每一条 `visible=1` 的目录行：免费、已经购买、以及尚未购买的 `paid` / `subscription` / `freemium`。每一行带 `pricing`、`price`、`approved_permissions` 和 `owned`，不带 `package_zip`。未登录只返回免费行。桌面插件页调用已登录列表。购买不是发现调用。下载仍只对可见免费行或 active 购买返回字节。`owned` 为假且 `pricing` 不是 `free` 时画「购买」，购买成功后再画「从目录安装」。公开免费、已经拥有，或 `RemoteHubURL` 已设置时的企业授权，画「从目录安装」。下载前只调用 `RejectNonEnterpriseInstall`。挡住则展示 `enterprise policy only allows installing skills from enterprise Hub`，不购买，不下载。不要把 HubCenter 插件行以 `pricing=paid` 送进 `DecideCapabilityInstall`：该函数会先返回 `create_purchase_request` / `paid_external_capability`，付费行就到不了 zip。已拥有或免费直接下载。未拥有的付费行先调用 PR4 的 `POST /api/v1/plugins/{id}/purchase`，成功后再下载。不调用 `PurchaseSkillSuite`。HubCenter 的 zip 请求头只有 `Authorization: Bearer <SkillMarketSessionToken>`。企业 zip 从版本行的 `package_url` 取，请求头 `Authorization: Bearer <RemoteViewerToken>`，经 `AuthenticateViewer`，不发送 `SkillMarketSessionToken`。不是 `GET /api/capabilities`，也不是技能 JSON。企业子集检查读版本行 `approved_permissions`，不读 `permissions_json`。解包前若哈希不是 64 位十六进制、签名为空、算法不是 ed25519、或 `len(fingerprints) == 0`（nil 和空切片都算），则失败关闭；然后才调用两个校验函数。它们返回 nil 不算完整性。三条完整性错误用 `strings.Contains` 或完整 `fmt` 文本来认。不调用 `InstallToDirWithIntegrity`。`plugin.yaml` 的高级权限必须是批准集的子集，否则 `advanced_permission_not_approved`，不编译。HubCenter 的批准集是目录行 `approved_permissions`。企业包的批准集是版本行 `approved_permissions`。两处都必须是 JSON 数组。`'[]'` 可以安装。缺列或非数组，即使 yaml 没有高级名字，也是同一个错误。授予集是交集。目录安装的对话框只确认 `source_sha256`，不再请本机用户批准高级权限。然后 `go build` sidecar。购买、企业授权、签名通过都不是本机信任。本地通道的风险确认在 PR3；本 PR 执行已写入的 `advanced_grants`。hook 分发检查就在本 PR：`im_agent_loop_shared.go` 在第 7 节的插入点查授权，`plugin_supervisor.go` 在发送前再查一次。没有 `tool.deny` 不发 `hook_decide`，只在已订阅时发观察者 `hook_event`。等齐每一个持有 `tool.deny` 的插件；任一 `deny:true` 不执行；某一个超时不取消其余回复。`tool.rewrite_args` 按插件 id 字节序升序套用，最终参数只复验一次，不第二次 `Admit`。`semanticCanonicalArguments` 与 `AllowsArguments` 必要，但不是路径牢笼。执行前再做禁闭：文件系统每个路径参数调用 `resolvePathInsideWorkspace`，并用该处理器已有的拒绝（`trustedFileReadResolvePath`、`trustedFileWriteResolvePath`、`fileDeleteTargetReady`）。Shell 重跑 `executeTrustedShell` 的五道守卫：`RejectRawSSHCommand`、`RejectShellDatabaseCLI`、`RejectBroadBrowserKillCommand`、`RejectBrowserSideEffectHTTPCommand`、`RejectShellBrowserAutomationCommand`。改写后的命令若点名一条 `resolvePathInsideWorkspace` 会判到绑定工作区之外的路径，拒绝执行。会解析路径的遗留工具走同一禁闭，只过 `AllowsArguments` 不算通过。复验或禁闭失败不执行，不记成功结果：协调路径 `Unexecuted` 后 `RetractUnexecuted`（不能被 `!usesUnifiedDynamicEffectCoordinator` 挡住），journal 路径仍 `Complete`，不用 `plugin_tool_error`。`hook_rewrite_result` 只改执行返回后的 `Result`；超时或崩溃保持 `Succeeded` 和原文。尚未执行的宿主工具在决定或改写参数期间崩溃：不否决，保持原参数，然后执行。已经在跑的插件 `call_tool` 仍按第 6 节记 unknown。`appendPluginPromptGrants` 由本 PR 提供。助手路径只调用一次：围栏路径在两道围栏之后；不走围栏的路径在 `systemPromptWithTaskAnchor` 末尾；启动路径在会话上限与能力扩展之后。同一字符串上的第二次调用是空操作。刷新重放已经收下的字节，不再向插件要第二次。`session.context` 每个 owner turn 第一次建成提示时要一次，不在 `beginOwnerTurnWindow`。编程侧的 `cachedSystemPrompt` 赋值不在本 PR 改，调用点在 PR8，且要同时持有 `coding.tools`。`coding.tools` 只给该插件补需求，不放宽整张 `codingDynamicCapabilityNeeds`，也不把 hook 接到编程 `ExecuteTool`。权限档位不绕过 `RejectNonEnterpriseInstall`。`importFreeHubCenterCapabilityForIntent` 仍不导入 plugin。不把字节写入 skill store 或 `capability_market_mcp_catalog`。桌面不调用 `/api/admin/plugin-catalog`。HubCenter 仍不执行 `go build`。

### PR8 — 编写说明、插件开发专家、测试沙箱

- 标题：`plugin: publish the authoring spec, builtin expert, and test sandbox`
- 文件：`corelib/plugin/spec/maclaw_plugin.md` 与 `corelib/plugin/spec` 的 `//go:embed`（导出 `Markdown`）；`hub/internal/httpapi` 的 `registerPluginSpec`（紧挨 `registerBotnodeDoc`，路由 `GET /docs/maclaw_plugin` 与 `GET /docs/maclaw_plugin.md`，响应头与 `serveBotnodeDoc` 相同）；`hub/internal/httpapi/plugin_spec_doc_test.go`（对齐 `botnode_doc_test.go`）；`guiapp/expert_builtin.go`（`builtinExperts()` 增加 `builtin-plugin-author`）；`guiapp/app_project_search.go` 的 `insertExpertTaskRecordWithTitle`（只有这个 id 追加 `taskCodingDevTag`；这个 id 在 `createExpertTask` 与 `createFreshExpertTask` 进入查找或插入之前拒绝：`normalizeRecentTaskWorkingDir` 返回空，或 `looksLikeManagedTaskIdentity` 为真。不调用 `isLocalCodingIdentityOrSandbox(dir, dir)`，也不调用 `isLocalCodingIdentityOrSandbox("", dir)`。空目录不插入，也不重新打开没有 `working_dir:` 标签的旧任务）；`guiapp/frontend/src/components/ai/task-config/taskConfigSend.ts` 的 `runTaskConfigSend`（这个 id 传 `agentMode: "coding_dev"` 并 `ensureCodingArmed`）；`guiapp/coding_subagent.go` 的 `codingSubAgentCallbacks.BuildSystemPrompt`（四处 `cachedSystemPrompt` 赋值之前，以及约 1815 行缓存已有值的提前返回，注入 `spec.Markdown`，并调用 PR7 的 `appendPluginPromptGrants`；门是 `expertIDFromUserID(loopCtx.UserID)` 为 `builtin-plugin-author`，且 `expertIDForTaskPath(projectPathFromSessionOwnerID(loopCtx.UserID))` 相同；不要先折到 `projectSessionOwnerID`；`loopCtx` 或 `UserID` 为空不注入；第二次调用是空操作）；`guiapp/coding_env_session.go`（`ensurePureCodingArmedForIncomingMessage` 在返回前对 `expertTaskSessionUserID` 调用 `rearmStickyLocalCodingEnvironment`，目录参数是非空的 `liveLocalCodingExecDir`；不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`；`isPureCodingWorkbenchSession` 为真只是会话检查，不为 `coding_dev` 在两张挂起图都空时返回真；`stickyCodingMemoryKey` 仍不折到项目所有者）；`guiapp/coding_env_session_test.go`（`TestExpertIncomingMessageKeepsShellGrantOffTheCodingTab` 仍锁住 `book-writer` 不进入 `runCodingTemplateSubAgent`；另断言 `builtin-plugin-author` 进入 `runCodingTemplateSubAgent` 且 `loopCtx.UserID` 仍是 `expertTaskSessionUserID`）；`guiapp/im_entry_execution.go`（`rearmStickyLocalCodingEnvironment` 写入 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath`；`consumePendingTemplateSubAgentExecution` 在 `(h *IMMessageHandler) liveLocalCodingExecDir` 为空时删掉这两张图并返回假）；`guiapp/workflow_v2_integration.go`（`runCodingTemplateSubAgent`、`hasPendingTemplateSubAgentExecution`；`ensureLoopCtxUserID` 不覆盖另一个已经写上的所有者）；`guiapp/app_wails_bindings.go`（把 `req.ExpertID` 传进 `projectTurnExecutionDir` 的发送点；这个专家的 cwd 仍走 `liveWorkingDirForCodingOwner`）；`corelib/plugin/sandbox` 与 `corelib/plugin/sandbox/cmd/plugintest`（编出的 `plugintest` 放到 GUI 可执行文件旁边；专家提示和 `maclaw_plugin.md` 写 `plugintest -dir <working_dir>`，不写 `go run` 仓库路径）。不改其他内置专家的任务类型。
- 依赖：PR1 的协议与 manifest 名词稳定后写说明。依赖 PR7：编程提示上的 `appendPluginPromptGrants` 由 PR7 提供，`cachedSystemPrompt` 的调用点只在本 PR，两边不要各改一次那四行赋值。不依赖 PR4 的店面，也不依赖 PR5、PR6。可以和 PR5 并行，但不并进 PR5：PR5 只留 hello 样例和系统说明，本 PR 是 Hub 路由、专家任务和沙箱进程。「不依赖店面」不是「不依赖 PR7」。
- 说明：说明公开、无登录、无密钥，不是这份内部设计文档。Hub 与桌面共用 `spec.Markdown`，不复制第二份 markdown。专家 `Builtin: true`，时间戳用 `builtinExpertCreatedAt`，不推 Hub。进入 `CodingSubAgent` 的是 `expertTaskSessionUserID`，不是 `projectSessionOwnerID`。`isPureCodingWorkbenchSession` 为真只是会话检查，不是开始。开始是 `rearmStickyLocalCodingEnvironment(expertTaskSessionUserID, dir)`，`dir` 是非空的 `liveLocalCodingExecDir`，调用后 `pendingV2SubAgentExecution` 与 `pendingTemplateCodingProjectPath` 都写在这个用户 id 上，然后 `consumePendingTemplateSubAgentExecution` 才进入 `runCodingTemplateSubAgent`，`loopCtx.UserID` 仍是 `expertTaskSessionUserID`。空的工作根不是开始：`rearmStickyLocalCodingEnvironment` 在路径为空时不写图，`consumePendingTemplateSubAgentExecution` 在 `liveLocalCodingExecDir` 为空时删掉两张图并返回假。只把会话判成工作台不会注入说明。不调用 `EnsureCodingWorkbenchArmed`，也不调用 `PrepareLocalCodingEnvironment`。只打 `coding_dev` 或只 `ensureCodingArmed(projectPath)` 不够。`book-writer` 不进入 `runCodingTemplateSubAgent`。任务记录仍带 `coding_dev` 标签，这个标签不是编程回合的开始。向导把真实绝对路径传入 `insertExpertTaskRecordWithTitle`。`normalizeRecentTaskWorkingDir` 返回空，或 `looksLikeManagedTaskIdentity` 为真，则不创建任务，也不重新打开没有 `working_dir:` 标签的旧任务。其他专家 id 不拒绝。专家在该目录打源码 zip，不在 `data/tasks/<id>` 或 `taskDir/workspace`，也不安装、不启用进正在运行的 GUI。专家提示和 `maclaw_plugin.md` 的测试命令是 GUI 旁边的 `plugintest -dir <working_dir>`，由该二进制进程内调用 `sandbox.Run`。不要写 `go run ./corelib/plugin/sandbox/cmd/plugintest`。被测子进程不进入 `GoModuleSupervisor`。沙箱可以模拟仅基础或某一项高级授权。用户确认后的安装仍走 PR3 或 PR7。

