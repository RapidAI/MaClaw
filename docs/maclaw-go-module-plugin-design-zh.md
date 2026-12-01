# MaClaw 插件机制：安装后自动编译的 Go 源码插件

| 项 | 值 |
| --- | --- |
| 文档标题 | MaClaw 插件机制（`go_module` sidecar） |
| 作者 | MaClaw design |
| 日期 | 2026-12-01 |
| 状态 | Draft，待用户确认后再开发 |
| 范围 | 桌面安装与运行、窄 SDK、管理页、HubCenter 能力目录分类 |
| 不在本文 | 不写实现代码。本文确认前不开工 |

## Overview

MaClaw 今天有一套**未接入生产启动路径**的能力插件库（`corelib/plugin`），以及三套已经在桌面里跑起来的扩展：技能（`SkillExecutor`）、连接器 / MCP（`LocalMCPManager` + 远程 MCP registry）、语义路由目录（`DynamicSemanticCatalog`）。用户要的是第四种、独立的扩展：**用 Go 源码分发，装到这台电脑上之后自动编译，然后作为本机 sidecar 进程提供工具**。

本文把这种插件定成新类型 `go_module`。安装目录里保留源码和 `plugin.yaml`；宿主只在安装和升级时编译，产物先写到临时文件，成功并记下二进制哈希之后才换成 `bin/plugin.exe`（非 Windows 为 `bin/plugin`）。源码哈希覆盖安装根里除拒绝名单和宿主记录以外的每个文件；与已记录的二进制哈希一致时，下次启动**不再编译**。宿主用一条窄的 stdio 协议拉起该进程，协议族与 `local_mcp` 相同（每插件一个子进程、stdio、超时、进程树杀死），但**不是** MCP JSON-RPC，也**不是** Go 的 `plugin.Open`。同一条连接按消息 `id` 复用，健康检查不会把正在执行的工具调用当成失败。插件只能依赖窄 SDK，编译不走网络。工具要等宿主发布契约之后才进入语义目录，不写入 `tool.Registry`。hook 只在准入成功之后观察，不能替换 agent loop、语义准入、权限决定或 owner-turn 窗口。GUI 在左侧「扩展」飞出菜单里增加「插件」，打开独立管理页。安装来源是本地目录、git、zip。HubCenter 管理台「能力目录」增加分类 `plugin`，只保存目录元数据和源码地址，**不在中心编译**，桌面也不从这张表安装。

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
5. HubCenter「能力目录」增加一等分类 `plugin`。中心只存目录元数据和源码地址。
6. 信任发生在编译和执行之前，并绑定源码哈希。
7. 插件代码只依赖窄 SDK。启动环境是擦除后的环境加上 manifest 声明的 settings。
8. hook 在 MVP 是观察者：准入成功且即将执行时发出 `pre_tool_call` 和 `post_tool_call`。hook 不能改变准入结论，也看不见被拒绝的调用。
9. 声明了界面的插件，在桌面助手预览区里打开自己的页面。没有界面的插件不增加预览标签。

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
- 云端 Agent / maclawsrv 节点上的安装编译不是 MVP。能力市场今天把 skill 包和 MCP 端点配置下发到客户端，并不在节点上 `go build`。节点编译单列后续 PR。
- MVP 不在公开页 `hubcenter/web/skillhub` 上架插件店面，不接付费许可。见 Open Questions。
- MVP 的 hook 不覆盖编程子代理的 `ExecuteTool`（`codingSubAgentCallbacks`）和 TUI。只覆盖桌面助手漏斗里准入已经成功的执行点，不覆盖 `executeToolCallWithExecutionContext` 入口上的拒绝。
- 变异型 hook（改参数、改结果、否决调用）不做。
- 插件界面不打开系统原生窗口，不进入云端 cover、文件伴读窗口，也不从编程 `ExecuteTool` 打开。不把插件组件注入宿主 React 树，不把 Wails bridge 交给插件页面。

## Key Decisions

这些决定来自已确认的约束，或与现有技能 / MCP 安装行为对齐。不再当作开放问题。

1. **新类型 id 是 `go_module`，不是复用 `native`。** `native` 继续表示「编译进仓库的 `EntryPointProvider`」。`CreateAdapter` 对 `native` 仍返回 nil。`go_module` 由新的 sidecar supervisor 处理，不走 `CreateAdapter` 的进程内适配器。
2. **分发物是源码。** 一个目录：`go.mod` + `plugin.yaml` + 实现。渠道与技能安装对齐，MVP 三种都做：本地目录、git URL（浅克隆）、zip。都是**复制进安装目录**后再编译。删除插件不删除用户原来的文件夹。
3. **谁编译、谁运行。** 只有安装该插件的桌面进程（`guiapp`）执行 `go build` 并拉起 sidecar。HubCenter 不编译。WebView 不编译。maclawsrv / 云端 Agent 不在 MVP 编译。
4. **安装位置沿用发现层，不把项目插件搬到用户目录。** 用户级：`<MaclawBaseDir()>/plugins/<id>/`。项目级：`<project>/.maclaw/plugins/<id>/`。优先级仍是项目覆盖同名用户插件（`DiscoverAll` 的 `seen` 规则）。编译产物留在该安装目录的 `bin/`，并写 `.gitignore`，避免把 exe 和模块缓存提交进项目仓库。
5. **HubCenter MVP 只是管理台目录。** 分类 id `plugin`。记录显示名、说明、源码 git URL、版本、可见性、信任展示等级、`sdk_api`、平台。表在 `hubcenter/internal/store/sqlite/migrations.go` 的 `RunMigrations`，路由在 `hubcenter/internal/httpapi/router.go`，一律 `RequireAdmin`。中心不保存二进制，不执行 `go`，不进 skill store，也不进 `capability_market_mcp_catalog`。桌面没有管理台 cookie，MVP 不提供机器鉴权或用户鉴权的目录读接口，插件页也不做「从目录安装」。桌面安装仍只有本地目录、git、zip。
6. **GUI 不调用 `plugin.Bootstrap`。** 那个函数会启动全部旧类型。GUI 只启动 `GoModuleSupervisor`，并且只处理 `type: go_module`。
7. **工具进入语义目录的新 kind `plugin`，不伪装成 MCP，也不登记成 `hostOwnedRuntimeBinding`，也不写入 `tool.Registry`。** `list_tools` 的 JSON Schema 单独不够：`BuildDynamicSemanticCatalog` 会把没有可信 `DynamicCapabilityContract` 的条目隔离掉。宿主用与 `publishAutoMCPToolCapability` 同一类发布器，为每个工具发布自己的契约：能力 id `x:plugin:<pluginID>:<tool>`（`AutoPluginCapabilityID`），效果类固定 `EffectExternalEffect`（不信 `read_only`），`Contract.Digest()`，稳定模型名 `plugin__<id>__<tool>`（`InstalledPluginModelFunctionName`，走 `DynamicProviderDescriptor.Project` 里与 `InstalledMCPModelFunctionName` 相同的那条渲染）。`Project`、`SelectionIsDynamic`、`executeSemanticDynamicProviderWithContext` 都要接受 `plugin`。dispatch 仍在 schema 校验之后，只调用 `CallBoundPlugin`。不改 `ExecuteSelectionWithEffects` 的函数签名。编程回合的目录快照带上这一片，但 `codingDynamicCapabilityNeeds` 不放宽，所以 MVP 的编程回合不渲染、不调用插件工具。插件调用是请求/响应，与 `x:mcp:` 工具同一形状：能力前缀 `x:plugin:` 让 `synchronousDynamicEffectObservation` 为真，且不查 `reviewedMCPEffectDefersObservation`。返回正文就是收据，模型结果是这段正文且 `Succeeded`。`usesUnifiedDynamicEffectCoordinator` 在其余协调器检查通过时对 kind `plugin` 返回真，这一行只经 `finishCoordinatedDynamicDispatch` 收口。解析到的 `ok:false` 是已完成失败，原因码 `plugin_tool_error`，与 `mcp_tool_error` 并列写在该收口条件上，不记成 `dynamic_effect_execution_unknown`。只有进程丢失或超时保持 unknown。
8. **信任绑定源码哈希，且在编译之前。** 扩展 `TrustStore`，不只存名字。安装对话框的确认就是这一次哈希的信任授予。未经安装对话框、从磁盘扫到的项目插件，仍走确认回调。哈希变化必须重新确认，旧信任不沿用。
9. **编译失效规则：** 仅安装与升级强制重编。启动时若 `state.json` 为启用，且 `build-record.json` 的 `source_sha256` 等于当前源码哈希，且 `bin/plugin(.exe)` 存在且 `binary_sha256` 匹配，则直接拉起，不调用 `go`。哈希覆盖安装根下除拒绝名单和宿主记录以外的每一个文件，所以 `//go:embed` 的 html、json、sql、静态资源也算。哈希变化必须先重新信任，然后才编译。Windows 上不把 `go build -o` 打到正在使用的 `bin/plugin.exe`：先挪走旧文件，编到 `bin/plugin.exe.new`，成功并记下 `binary_sha256` 之后才替换；失败则删掉临时文件并还原旧 exe。
10. **SDK 由宿主注入，插件的 `replace` 一律拒绝，编译不走网络。** 插件只能 import 标准库和 `github.com/RapidAI/maclaw-plugin-sdk/plugin`。SDK 源码在 `corelib/plugin/sdk`，打进宿主（`go:embed`）。每次构建把这份嵌入副本解到一个新的临时目录，只在沙箱 `go.mod` 上 replace 这一份，用完即删。不保留一份长期共享的 SDK 树。禁止 `import "C"`。`go build -mod=readonly`，`GOPROXY=off`，`GOTOOLCHAIN=local`。manifest 不能改代理。`go.mod` 的 `go` 行高于本机工具链时，在调用 `go build` 之前失败，状态 `build_failed`，不去下载工具链。
11. **功能开关默认关。** `AppConfig.PluginsEnabled *bool`，`nil` 和 `false` 都是关。这和 `ShowWorkflowEntry` 的「nil 即开」相反，必须分开实现。关 = 不显示飞出项、不编译、不拉起 sidecar、预览区也不出现 `plugin` 模式。已安装源码保留。
12. **hook MVP 只观察，且只在准入已经成功之后。** 超时 2s。超时或返回错误只记日志，不改 `ToolExecutionResult`，不取消已经做出的准入。`pre_tool_call` 不放在 `executeToolCallWithExecutionContext` 入口。grant、intake、收据边界拒绝，以及 `semanticRouteAuthorityLossResult`，都不发 hook。编程子代理的 `ExecuteTool` 不接。SDK 事件没有 `rejected`。
13. **一插件一进程，stdio 按 id 复用。** 工具调用默认超时 30s，manifest 可声明但上限 120s。健康检查和 `hook_event` 在 `Call` 进行中也要能得到应答：SDK 用单独的 goroutine 读 stdin，按 `id` 分发。宿主按 `id` 对上响应。stdout 上出现非 JSON 行就杀死进程。SDK 独占 stdout，插件日志只写 stderr。单行消息上限 1 MiB。返回给模型的工具结果截断到 256 KiB 并带截断标记。编译全局同时只跑一个，超时 10 分钟，进程树杀死。子进程 `GOMAXPROCS=1`。
14. **协议是 NDJSON，不是 MCP。** 方法：`list_tools`、`call_tool`、`health`、`hook_event`、`shutdown`，外加 sidecar 主动发出的 `ui_ready`（只带端口）。不复用 `LocalMCPPluginAdapter` 的 `initialize` / `tools/list` / `tools/call`。同一条连接上可以同时有未完成的 `call_tool` 和 `health` / `hook_event`。不把「忙」记成健康检查失败。
15. **公开 SkillHub 前台与付费不在 MVP。** 管理台分类要做。终端用户店面和 `DecideCapabilityInstall` 的付费分支另议。
16. **有界面的插件用现有助手预览区，不新开窗口。** 没有 `ui` 的插件保持只出工具。manifest 可选 `ui.enabled` 与短 `ui.title`。已信任、已启用、正在运行且 `ui.enabled` 的插件，才让 `AssistantPreviewPane` 的 `PreviewPaneMode` 多一个 `"plugin"`，并在右侧 `PreviewTabRail`（`mc-assistant-preview-mode-tabs`）里与浏览器、源码同一族出现。没有这样的插件时不放这个模式。用户说的「顶上按钮」是该模式内部的顶栏：每个正在运行且声明了界面的插件一颗按钮，文案用 `ui.title`，缺省用插件名。只有一个时顶栏只显示标题。页面是 sidecar 在 `127.0.0.1:0` 上监听后，用 `ui_ready` 上报端口，宿主拼 `http://127.0.0.1:<port>/` 放进沙箱 iframe。不打开系统窗口，不把 Wails bridge 或宿主 React 树交给插件。管理页「打开界面」只是聚焦这个预览模式并选中该插件。开关关掉时这个模式不出现。范围只限桌面本地/项目助手预览。云端 cover、文件伴读、编程 `ExecuteTool` 不挂。此项不作为开放问题。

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
  Loop -->|"准入成功后 hook_event"| SDK
  Page -->|"打开界面"| Prev
  Sup -->|"核对回环端口后挂上"| Prev
```

桌面是唯一的编译器和唯一的 sidecar 父进程。HubCenter 的目录只在管理台里，桌面不读它。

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
    P->>U: 确认对话框 路径与哈希前缀
    U->>T: 确认后写入 trusted 记录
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

下次启动：哈希匹配则跳过 `go build`，从 `list_tools` 开始。`list_tools` 本身不进目录，要等宿主契约。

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
  hooks: ["pre_tool_call", "post_tool_call"]
# ui 整段可省略。省略或 enabled: false = 只有工具，预览区不加标签
ui:
  enabled: true
  title: "Hello"                          # 顶栏文案。空则用 name
```

`min_host_build` 对比的是 GUI 的单调 build number（版本 `8.5.1.<n>` 的第 4 段，与 `main.serviceVersion` 同源），不是日期字符串。

工具列表**不**写死在 yaml 里当运行时真相。运行时以 sidecar `list_tools` 的返回为准。yaml 不复制一份 schema，避免两处漂移。编译前静态检查只看 module、entry、sdk、platforms、hooks 名字是否在 MVP 允许集里。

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
    Event string // "pre_tool_call" | "post_tool_call"
    // 观察。返回 error 只会被宿主记日志。
    Observe func(ctx context.Context, ev Event) error
}

type Event struct {
    Name    string
    Phase   string // "pre" | "post"
    Tool    string
    Outcome string // 仅 post，且只有 "ok" | "error"。没有 "rejected"
    // 不含密钥、不含完整环境、不含其他插件的 data 目录
}

type Config struct {
    DataDir  string
    Settings map[string]string
}

func Serve(cfg Config, tools []Tool, hooks []Hook) // 另起 goroutine 读 stdin，直到 shutdown 或 stdin 关闭
```

插件拿不到 `guiapp.App`，拿不到 `tool.Registry`，拿不到 Hub token。`Serve` 是唯一的 `main` 入口辅助函数。

协议：stdin/stdout 各一行一个 JSON 对象（NDJSON）。stderr 只写日志，不参与协议。宿主是客户端，sidecar 是服务端。最大一行 1 MiB，超出则杀死进程并记 `unhealthy`。

同一条连接要复用，不能做成「同时只有一个未完成请求」：

- SDK 用专门的 goroutine 读 stdin。读循环只解码和分发，不在 `Tool.Call` 里面阻塞。
- `call_tool` 在另一条 goroutine 里跑 `Call`。`health` 和 `hook_event` 由读循环直接应答，所以 120s 的工具调用期间，大约 60s 一次的健康检查（2s 超时、连续 3 次失败才杀进程）不会把正在跑的调用算成失败。
- 宿主按 `id` 匹配响应。每个请求一个新 id。重复 id，或响应对不上未完成请求，都是协议错误，杀死进程。
- stdout 由 SDK 独占，写响应时加锁，一行一个对象。插件自己的日志、`fmt.Println`、进度，只许写 stderr。stdout 上读到非 JSON 行：杀死进程，状态 `unhealthy`，不把这一行当成功结果。
- 不采用「有未完成 `call_tool` 时暂停 health / hook」的做法。那会让观察者 hook 在长调用期间消失，也和「按 id 复用」矛盾。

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
```

`ui_ready` 由 sidecar 在监听成功后主动发出，不是宿主请求的响应。宿主没有发过这个 `id`。分流时按 `method` 收下，不要把它当成「响应对不上未完成请求」而杀死进程。消息里只有端口，不接受插件自选的 URL 或主机名。宿主永远自己拼 `http://127.0.0.1:<port>/`。带了 `url` / `addr`，或端口不在 1–65535，就拒绝挂载，记一条协议错误，工具进程继续跑。监听只许 `127.0.0.1:0`，由 SDK 绑定，插件作者不选地址。没有 `ui.enabled` 的插件不发这条消息。

`ok:false` 时带 `error` 字符串，截断到 4 KiB。`call_tool` 的 `text` 宿主再截断到 256 KiB 后才进入模型结果。`ok:true` 的 `text` 就是收据，也是模型看到的成功结果。解析到的 `ok:false` 是已完成的失败，原因码 `plugin_tool_error`。进程丢失或这次调用超时仍是 unknown，不记成 `plugin_tool_error`。收口规则在第 6 节。

超时：

| 调用 | 时间 | 超时后 |
| --- | --- | --- |
| 握手 + 首次 `list_tools` | 10s | 杀进程，status=`unhealthy`，不发布工具 |
| `call_tool` | manifest，默认 30s，最大 120s | 杀进程。这次调用记 `dynamic_effect_execution_unknown`。不把半截 stdout 当成功，也不记成 `plugin_tool_error` |
| `health` | 2s | 记 unhealthy。连续 3 次失败后停进程并摘工具 |
| `hook_event` | 2s | 放弃这次观察，**不**杀进程（避免一个慢 hook 打掉工具进程），记日志 |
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

1. 解析来源。本地目录：复制树，跳过 `.git`、`bin/`、`cache/`。git：`git clone --depth 1` 到临时目录再复制；不允许 `file://` 以外我们不执行的传输，git 只接受 `https://` 和 `ssh://` / `git@`。zip：解到临时目录，拒绝 zip slip（路径清理后必须仍在目标根下）。
2. 读 `plugin.yaml`。类型必须是 `go_module`。同 scope 同名视为升级，见下。
3. 计算 `source_sha256`。未信任则返回 `trust_required`，**停在这里，不调用 go**。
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
8. **编程回合看得到这一片，但 MVP 不选用。** `codingDynamicCatalogForIdentity`（`guiapp/coding_dynamic_catalog.go`）今天调用 `semanticDynamicInventoryForPrincipal` 后只把 `mcpEntries` 和 `skillEntries` 交给 `BuildDynamicSemanticCatalog`。它必须同样调用 `AttachPluginDynamicProviders`，否则共享库存里的插件条目会在这一层被丢掉。`codingDynamicCapabilityNeeds` 仍只来自 `semanticCodingCapabilityRule`，不加入 `x:plugin:`。`BuildDynamicSemanticCatalog` 的注释写明：没有需求的能力不会渲染。因此编程回合的快照里有这些提供者，规划器不会选中它们，模型也看不到 `plugin__…`。编程子代理的 `ExecuteTool` 不发 hook，见第 7 节。以后若要在编程回合调用插件，必须改这份已审核的静态需求，而不是靠工具名匹配。
9. **一次收口：返回正文就是收据。** `synchronousDynamicEffectObservation`（`corelib/agentservice/dynamic_effect_coordinator.go`）今天只对 kind `mcp` 或 `skill` 继续看能力，并且会先调用 `reviewedMCPEffectDefersObservation`。kind `plugin` 在读前缀之前就返回假。于是 `coordinateUnifiedSemanticExternalEffect` 把已经返回的调用记成 `SemanticExternalEffectAwaitingReceipt`，原因 `dynamic_effect_awaiting_receipt`。`executeDynamicExternalEffect`（`corelib/agentservice/dynamic_semantic_execution.go`）再用 `[system rejected] dynamic_effect_awaiting_receipt` 换掉 sidecar 正文。插件没有后续收据生产者，这一行会停在 awaiting。桌面循环接着再完成一次：`usesUnifiedDynamicEffectCoordinator`（`guiapp/im_agent_loop_shared.go`）只接受 `mcp` 和 `skill`，`executeCoordinatedSemanticToolCall` 因此跳过 `finishCoordinatedDynamicDispatch`，落到 `CompleteWithArtifacts` / `CompleteWithArtifactPayloads`。该分支的注释写明，内层协调器已经提交了这次 host call，再完成一次会破坏单向状态，或把 awaiting 收成假成功。

   改法按现有函数插入，不新造协调器类型：

   - `synchronousDynamicEffectObservation`：kind 为 `plugin` 且 `FitProof.MatchedCapability` 具有 `x:plugin:` 前缀时直接返回真。这个前缀就是 `AutoPluginCapabilityID` 的前缀，不复用 `autoMCPCapabilityPrefix`（`x:mcp:`）。不要为插件调用 `reviewedMCPEffectDefersObservation`。那张表只有已审核 MCP 契约。`ok:true` 的正文走已有的 `observeSynchronousDynamicExternalEffect`：先把 dispatch 记成 awaiting（`SettleExternalEffectReceipt` 只接受这个状态），再结成 `SemanticExternalEffectSucceeded`，收据摘要是这段正文的 `SchemaDigest`。`executeDynamicExternalEffect` 在 `DynamicEffectReceiptAccepted` 且未对账时返回 `dispatchedResult`，`Succeeded` 为真，原因码 `dynamic_effect_observed`。模型结果就是 sidecar 的 `text`。
   - `usesUnifiedDynamicEffectCoordinator`：在其余检查都通过时，kind `plugin` 也返回真。其余检查是：`semanticSelectionIsDynamic`、`semanticDynamicSelectionRequiresReceipt`、协调器实现 `UnifiedSemanticEffectCoordinator` 且 `UsesSemanticExecutionCoordinator()`。桌面插件调用走这条统一协调器（`SemanticCoordinator != nil`，从而进入 `coordinateUnifiedSemanticExternalEffect`）。`CoordinateDynamicExternalEffect` 里没有 `SemanticCoordinator` 的遗留账本分支不会调用 `observeSynchronousDynamicExternalEffect`，插件不走那条分支。
   - 因此 `executeCoordinatedSemanticToolCall` 对插件结果只调用 `finishCoordinatedDynamicDispatch`。成功且非 awaiting、非 unknown 时，该函数推进工具面，模型看到正文。不要再调用 `CompleteWithArtifacts` 或 `CompleteWithArtifactPayloads`。
   - 解析到的 `ok:false`（带 `error`）是已完成的失败，与 MCP `*mcphttp.ToolCallError` 同类，不是还在等收据的变更。`CallBoundPlugin` 对这种响应返回带类型的错误；只有 `ok:true` 才返回 `(text, nil)`。不要把失败正文当成 nil 错误的字符串交回去，否则 `completedDynamicToolResultFailure` 今天对 kind `plugin` 返回假，同步观察会把这段失败收成成功。`dynamicSemanticDispatchErrorForExternal` 为 kind `plugin` 的这个错误返回原因码 `plugin_tool_error`（新常量，放在 `dynamicMCPToolErrorReason` 即 `"mcp_tool_error"` 旁边，不复用 MCP 的原因码），结果文本是 `Error: ` 加上截断后的 `error`。`coordinateUnifiedSemanticExternalEffect` 把它记成 `SemanticExternalEffectFailed`。`executeDynamicExternalEffect` 在 `dispatchedErr != nil` 时走这条确定性结果，不落到 `dynamic_effect_execution_unknown`。`executeCoordinatedSemanticToolCall` 进入 `finishCoordinatedDynamicDispatch` 的条件在 `result.ReasonCode == "mcp_tool_error"` 旁边加上 `plugin_tool_error`。`settledInstalledMCPToolRejection` 仍只认 `mcp_tool_error`。插件失败由 `finishCoordinatedDynamicDispatch` 收口，把这段 `Error:` 文本交给模型，不第二次完成 admission。
   - 进程丢失，或 `call_tool` 超时，仍是 unknown（`dynamic_effect_execution_unknown`）。这与 `guiapp/local_mcp_client.go` 里 `CallTool` 的划分相同：解析到的工具拒绝记具名失败，超时或进程已死保持未知。这两种错误不要映射成 `plugin_tool_error`。`usesUnifiedDynamicEffectCoordinator` 为真时，`result.Unknown` 已经在收口条件里，unknown 同样只经 `finishCoordinatedDynamicDispatch`，并且保持 retire-only。
   - 能力前缀不是 `x:plugin:` 的插件选择不走同步观察。

测试（PR2）：发布过契约的插件工具被 `CatalogRenderer` 渲染成 `plugin__<id>__<tool>`，准入通过后只经过 `CallBoundPlugin`，且发生在 schema 校验之后。`echo` 返回的 `text` 就是成功的工具结果：`Succeeded` 为真，原因码 `dynamic_effect_observed`，不是 `dynamic_effect_awaiting_receipt`。解析到的 `ok:false` 正文是失败的工具结果，原因码 `plugin_tool_error`，不是 awaiting，也不是第二次 `CompleteWithArtifacts`（admission 只经 `finishCoordinatedDynamicDispatch` 收口）。把选择里的插件 id 改成目录中没有的值，得到 `dynamic_binding_stale`，sidecar 不被调用。没有契约、只有 `list_tools` schema 的条目不出现在 `Providers` 里。

一方 `EntryPointProvider` / `native` 保持现状：没有生产调用者，本文不补注册，也不把它们编成 sidecar。

### 7. Hooks

MVP 事件只有两个，而且都在准入已经成功、工具即将真正执行的时候才发。拒绝不是观察对象。

| 事件 | 何时 | 载荷 |
| --- | --- | --- |
| `pre_tool_call` | 下面写明的「即将执行」点 | `tool` 名、`phase=pre`。不含参数原文 |
| `post_tool_call` | 从同一点 `defer`，拿到本次执行结果之后 | `tool`、`phase=post`、`outcome`（只有 ok / error）。不含结果正文 |

不要把 `pre_tool_call` 放在 `executeToolCallWithExecutionContext` 的入口或开头。`stale_surface` 在 `ExecuteToolCallWithContext` 里就返回了，根本不会进那个函数。grant 和 intake 也不在那个函数的前半段：`selection_not_authorized`、`semanticIntakeRejectReason`、`semanticReceiptIntakeRejection` 都在 `executeSemanticToolCallWithEpoch` 内部返回。协调路径上，`executeCoordinatedSemanticToolCall` 的 `coordinator.Admit` 失败会走 `semanticRouteAuthorityLossResult`。这些都先于工具执行。

桌面语义工具的插入点：

- 协调路径：`Admit` 成功，并且 `HostCallAcquireTerminal` 没有把这次调用当成已结束的重放之后，在 `ExecuteAdmitted` 的闭包里、调用 `executeBoundSemanticSelectionCanonicalWithContext` 之前发 `pre_tool_call`，`defer` 发 `post_tool_call`。`Admit` 之前的参数拒绝、`pauseUnconfirmedMCPServerWrite`、以及 `semanticRouteAuthorityLossResult`，都不发。
- 非协调的 journal 路径：`MarkAdmitted` 成功且规范参数已经通过之后，调用 `executeSemanticToolWithCanonical` 之前发 `pre`，从那里 `defer` 发 `post`。规范参数错误是拒绝，不发。

`executeToolCallWithExecutionContext` 里其他**即将执行工具**的分支（文件伴读宿主工具、遗留工具、客户端工具等）在真正调用前发 `pre`，返回后发 `post`。这些分支上的拒绝不发：`terminalDocumentToolDenial`、`sessionTurnDeniesTools`、伴读工具被关掉、`rejectManagedInstalledMCPSpent`，以及函数后半段里直接返回拒绝文本、没有执行适配器的路径。

明确不发 hook 的结果：`stale_surface`、`selection_not_authorized`、`semanticIntakeRejectReason`、`semanticReceiptIntakeRejection`（含 `external_effect_receipt_boundary_missing`）、`semanticRouteAuthorityLossResult`。SDK 的 `Event.Outcome` 没有 `rejected`。拒绝路径不让插件看见这次调用，避免观察者把拒绝翻案。

分发：supervisor 对所有 `hooks` 订阅了该事件且进程 healthy 的插件并行发 `hook_event`，等最多 2s。任一失败不影响工具结果。hook 响应体若包含 `cancel`、`args`、`result` 字段，宿主丢弃并打日志 `hook_mutation_ignored`。不实现变异。协议层按第 3 节复用，慢的 `Call` 不挡住这条 `hook_event`。

不在 MVP 发 `on_message`。`HookDefinition` 里的其他名字解析时拒绝，避免插件以为自己订阅成功。

编程子代理的 `emitToolStartedEvent` / `ExecuteTool` 不接。文档和代码注释写明，避免测试只覆盖桌面漏斗却声称全局生效。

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

- 顶栏：标题「插件」，主按钮「安装」，次按钮「打开用户插件目录」
- 空态：短句「还没有插件。」加安装按钮。不要嵌进技能空态
- 列表行：名称、版本、scope（用户 / 项目）、状态徽章、工具个数、最后错误一行
- 详情：描述、module、entry、sdk_api、源码哈希前缀、pid、编译耗时、已订阅 hook、日志尾部
- 行操作：启用、停用、重建、删除、打开源码目录、查看日志。行上有已运行的界面时再加「打开界面」，它只聚焦预览区的 `plugin` 模式并选中该插件。安装、启用、停用仍留在这一页。预览区只是运行时页面
- 安装对话框：来源三选一（本地目录 / git URL / zip 文件）。没有「从目录安装」。scope 二选一（用户 / 当前项目；没有项目时项目选项禁用），确认按钮文案写明「将编译并运行这份源码」
- 信任未授予：行状态「未信任」，按钮「查看并信任」。确认框用现有 `useDialog().showConfirm`（技能危险安装同一套），不用 `window.confirm`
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

MVP 数据：

- 新表 `hc_plugin_catalog`。HubCenter 没有一份总的 `InitSchema` 可以挂这张表：现有的 `InitSchema` 只在 `hubcenter/internal/notification/store.go`，服务的是 `hc_notifications`。管理库的表在 `hubcenter/internal/store/sqlite/migrations.go` 的 `RunMigrations` 里，和 `admin_users`、`system_settings`、`hub_instances` 放在同一个 `stmts` 切片，用 `CREATE TABLE IF NOT EXISTS`。不要把这张表加进通知库。MCP 目录是系统设置键 `capability_market_mcp_catalog`，不是表；插件行也不要写进那个 blob，更不要写进 skill store。技能导入器会把 Go 树当成 skill 包解开。
- 分类 id：`plugin`
- 管理 API：
  - `GET /api/admin/plugin-catalog`
  - `POST /api/admin/plugin-catalog` 体：`name`、`display_name`、`description`、`source_url`（https git）、`version`、`sdk_api`、`platforms`、`visible`
  - `POST /api/admin/plugin-catalog/visibility` 与 skillhub 的可见性同样式
- 路由注册在 `hubcenter/internal/httpapi/router.go`，处理函数用 `RequireAdmin(adminService, ...)` 包起来，和旁边的 `POST /api/admin/capability-market/mcp` 一样。不注册不带 `RequireAdmin` 的读接口。
- 不提供「在中心构建」接口。`source_url` 只是字符串。校验：必须是 https git URL，拒绝 `file:`。中心不下载。桌面安装时才 fetch，而且只 fetch 用户自己在插件页填的 git URL，不读这张表。

UI：

- `index.html` 增加按钮 `id="catalogSubTabPlugin"`，初始英文 `Plugin`，由 JS 改写
- `switchCatalogSubTab` 的 tabs 数组加上 `plugin`
- `tab === 'plugin'` 时显示新的 `#catalogSubViewPlugin`，隐藏 skill 视图和 MCP 视图。不要复用 `#catalogSubViewSkill` 的导入框（那个导入会进 skill store）
- `gossip-admin.js` 的 `applySkillHubI18n` 给按钮设文本。中文用 `\u63d2\u4ef6`，不要在 JS 源文件里写裸汉字
- `skillCategoryBadge` 增加 `plugin`，徽章文本 `PLUGIN`，避免和 SKILL / MCP 混淆
- `corelib.NormalizeCapabilityType` 今天只把 skill 与 mcp 归一，其他字符串原样返回。增加 `plugin` 别名（`plugins`、`go_module` → `plugin`）。`AdminCapabilityMarketImportHandler` 仍只接受 skill 与 mcp；对 `plugin` 返回明确错误 `use plugin-catalog`，不要进 suite 导入

ASCII 约束：`hubcenter/web/admin/assets/js/llm-service-tab.js` 文件头写明 admin JS 只许 ASCII，中文用 `\uXXXX` 或 `data-i18n`。新增字符串放在 `ha-news-admin.js`、`gossip-admin.js`、以及若改 `admin-core.js` 的 i18n 表时，全部用转义。`admin-core.js` 里已有少量裸中文（`skillhubTitle`），不要借机扩散，也不要在本 PR「顺手改写」那一行。Go、SQL、YAML 可以用中文。hub 的 `hub/web/admin` 若没有插件 UI，就不要改；若共享了校验脚本，新文件仍保持 ASCII。

桌面和目录的关系：MVP 不做「从目录安装」。桌面会话没有管理台 cookie，本设计也不加机器鉴权或用户鉴权的目录读 API，所以插件页不能调用 `/api/admin/plugin-catalog`。中心不知道这台电脑有没有编译成功。目录只给管理员在 HubCenter 里查看和编辑。

`CapabilityType` 常量加 `CapabilityTypePlugin = "plugin"`（`corelib/capability_market.go`）。`NormalizeCapabilityType` 把 `plugins`、`go_module` 收成 `plugin`。`AdminCapabilityMarketImportHandler` 仍只接受 skill 与 mcp；对 `plugin` 返回明确错误 `use plugin-catalog`，不要进 suite 导入。不把 plugin 放进 `DecideCapabilityInstall` 的付费分支。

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
GET  /api/admin/plugin-catalog
POST /api/admin/plugin-catalog
POST /api/admin/plugin-catalog/visibility
```

`NormalizeCapabilityType("plugin") == "plugin"`。导入 API 拒绝该类型。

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
      "granted_at": "2026-12-01T00:00:00Z"
    }
  ]
}
```

旧的名字列表只对**非** `go_module` 保持「按名字信任」的现有语义（项目插件确认）。`go_module` 只认 `records` 里 scope + name + 哈希三者。读到旧文件时不把名字自动升级成「任意源码都信任」。

### 桌面安装目录

见第 1 节。没有新的 sqlite。列表以扫目录为准，`state.json` 为辅。扫到没有 `state.json` 的 `go_module` 目录视为 `untrusted` 或 `disabled`（若也没有信任记录，就是 `untrusted`）。

### HubCenter

```sql
CREATE TABLE IF NOT EXISTS hc_plugin_catalog (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  display_name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  sdk_api TEXT NOT NULL DEFAULT 'v1',
  platforms TEXT NOT NULL DEFAULT '',
  visible INTEGER NOT NULL DEFAULT 1,
  trust_level TEXT NOT NULL DEFAULT 'community',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
```

这条 `CREATE TABLE` 写在 `hubcenter/internal/store/sqlite/migrations.go` 的 `RunMigrations`，不写进 `hubcenter/internal/notification/store.go` 的 `InitSchema`。

`trust_level` 只是管理台徽章（与 skillhub 的 trusted / official / community 同类），**不是**桌面 `TrustStore`。MVP 的桌面不读这张表，所以徽章不能变成免确认编译。不把中心的信任等级当成编译授权。

无二进制列，无源码 blob。不写入 skill store，也不写入 `capability_market_mcp_catalog`。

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

威胁：用户或目录把任意 Go 源码送进桌面，编译出的 exe 与源码一样能读文件、开网络。信任不能消除这一点，只能保证**编译前有一次明确确认**，并且确认绑定的是这一份字节。

| 威胁 | 严重性 | 缓解 |
| --- | --- | --- |
| 未确认就编译执行 | 高 | 哈希不在 `TrustStore` 就不调用 `go`，不启动 exe |
| `replace` 把 SDK 或宿主 module 换成本地恶意副本 | 高 | 插件 `go.mod` 出现任何 `replace` 即拒绝。唯一 replace 由宿主写在沙箱副本上，指向本次从嵌入 SDK 解压出的新目录。不保留一份长期共享、可被同一用户的 sidecar 改写的 SDK 树。解压后哈希与嵌入副本不一致，或沙箱哈希在 `go build` 前变化，都中止 |
| import `guiapp` / `corelib` 或其他模块 | 高 | 在沙箱副本上用 `go/parser` 扫每一个非测试 `*.go`，不看构建标签，不调用 `go list`。只允许标准库和 SDK 模块。拒绝 `C`。随后 `go build -mod=readonly`，`GOPROXY=off`，`CGO_ENABLED=0`。编译不访问网络 |
| 继承宿主环境里的 token | 高 | 不使用 `os.Environ()`。白名单见第 3 节。日志红掉 `Authorization`、`Bearer`、`api_key`、`token`、`password`、`secret` |
| 编译或工具调用把机器打满 | 中 | 同时只允许一个 `go build`；10 分钟超时；子进程树杀死（`PrepareCommandForTreeKill` / `TerminateCommandTree`，与 local MCP 相同）；`GOMAXPROCS=1`；工具超时；结果 256 KiB |
| 崩溃循环 | 中 | 10 分钟最多 3 次重启，然后 `unhealthy` |
| 中心把 `trust_level=official` 当成客户端免确认 | 高 | 中心等级只是徽章。桌面始终用本机 `TrustStore` |
| zip slip / git 检出写到安装根之外 | 高 | 复制和 unzip 做路径清洗 |
| 插件 hook 改准入 | 高 | 观察者协议。hook 只在准入成功且即将执行时发出。`stale_surface`、grant / intake / 收据边界拒绝、`semanticRouteAuthorityLossResult` 都不发。响应里的取消字段丢弃。没有 `rejected` 结果 |
| 插件页面在 WebView2 里碰到宿主 DOM 或 Wails | 高 | 只接受 `ui_ready` 的端口，并由宿主拼 `http://127.0.0.1:<port>/`。带 URL 或非回环地址则拒绝挂载。iframe 沙箱不含 `allow-same-origin` 与 `allow-top-navigation`。不把 `window.go` 交给该帧。停用、崩溃或离开该模式时卸掉 iframe。sidecar 以用户身份跑、页面能访问回环，这一点不是新权限 |
| 日志把工具参数原文写出去 | 中 | hook 载荷不含参数和结果正文。sidecar 日志只收 stderr。`build-record.error` 截断且不带环境 |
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
4. PR4 目录分类可以先于桌面开关上线。它只改 HubCenter 管理台，不触发编译，桌面插件页也没有「从目录安装」。
5. PR6 的预览模式在 PR3 之后。开关关闭时右缘没有「插件」。PR4 不依赖 PR6，目录分类可以先上线。
6. 回滚：把开关设回 false（或删除该字段）。supervisor 停掉全部 sidecar 并摘掉 kind=`plugin` 的目录项，同时卸掉预览 iframe。安装目录保留，不自动删除，避免回滚把用户源码清掉。再次打开开关时按哈希规则决定是否重编。
7. 不需要数据迁移以外的桌面 sqlite 变更。HubCenter 表是 `IF NOT EXISTS`，回滚代码后表可以留着，旧中心会忽略它。

不设百分比灰度服务。这是桌面本地功能，开关就是灰度。

## Risks

| 风险 | 严重性 | 处理 |
| --- | --- | --- |
| 用户确认后 sidecar 仍是任意代码 | 高，接受 | 信任文案写清楚「源码可读，编译结果仍会执行任意代码」。进程隔离只保护宿主不崩溃，不保护用户文件 |
| 误接 `plugin.Bootstrap` 导致 local MCP 双启动 | 高 | 第 6 节禁止。评审时搜 `plugin.Bootstrap(` 的 GUI 调用应为 0 |
| 语义 dispatch 改错，插件绕过 admission，或 kind 在 `Project` / 门卫处被丢掉 | 高 | 第 6 节的整条投影都要接上。测试：渲染出的名字是 `plugin__<id>__<tool>`，准入之后只调用 `CallBoundPlugin`；过期 id 返回 `dynamic_binding_stale`。拒绝路径不发 hook |
| 已返回的插件调用停在 awaiting，外层再 `CompleteWithArtifacts` 一次 | 高 | 第 6 节第 9 步。`x:plugin:` 同步观察；`plugin_tool_error` 与 `mcp_tool_error` 同列收口条件。测试：`echo` 的正文到达模型；`ok:false` 不是 awaiting，也不第二次完成 |
| 插件界面另开窗口或画进聊天顶栏 | 中 | 只用 `AssistantPreviewPane` 的模式 `plugin`。顶栏按钮在该模式内部。无 `ui` 的插件不加标签 |
| `ExecuteSelectionWithEffects` 签名被扩大，mobile / coding 全部跟着改 | 中 | `AttachPluginDynamicProviders` 把 caller 放在 binding 上，不改函数签名 |
| 插件 import 了标准库和 SDK 以外的模块 | 中 | 扫描直接 `build_failed`。不下载。10 分钟超时只覆盖本机编译，失败信息告诉用户可点重建 |
| stdout 被插件日志污染，或健康检查在长 `Call` 期间把进程杀掉 | 中 | SDK 按 id 复用；非 JSON 的 stdout 行杀死进程；日志只走 stderr |
| Windows 无 Job Object 时子进程残留 | 中 | 必须走已有 `TerminateCommandTree`，禁止只 `Process.Kill` 父进程 |
| 项目插件 `bin/` 污染 git status | 中 | 安装时写 `.gitignore` |
| 管理台 JS 裸中文导致校验失败或乱码 | 低 | 新字符串只用 `\uXXXX` |
| 没有 Go 的用户以为整个「扩展」坏了 | 中 | 错误只出现在插件行。技能和连接器不依赖这次编译 |
| 参考插件 examples 被 `go test ./...` 当成主模块的一部分编进 GUI | 低 | `examples/plugins/hello` 使用自己的 `go.mod`，主模块不 import 它 |

## Open Questions

1. 公开能力市场（`hubcenter/web/skillhub`，以及 `DecideCapabilityInstall` 的付费 / 企业仅安装策略）要不要把 `plugin` 当成可购买商品？MVP 明确不做。若要做，需要单独确认：桌面购买后拿到的是源码 URL 还是已签名源码包，以及企业策略拒绝外部安装时，插件是否与 skill 一样被挡在 Hub 之外。在那之前，目录只在 HubCenter 管理台可见，桌面安装不走计费。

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
- `corelib/capability_market.go`、`hubcenter/internal/httpapi/capability_market_handlers.go`
- `hubcenter/internal/store/sqlite/migrations.go`（`RunMigrations`）
- `hubcenter/internal/httpapi/router.go`、`admin_middleware.go`（`RequireAdmin`）
- `hubcenter/internal/notification/store.go`（唯一的 `InitSchema`，不要把目录表放这里）
- `hubcenter/web/admin/index.html`（`#tab-skillhub` 子分类）
- `hubcenter/web/admin/assets/js/ha-news-admin.js`、`gossip-admin.js`
- `corelib/im/types.go`（另一套 `Plugin` 接口）
- `corelib/accessibility/uia_csharp_windows.go`（已有的「本机编译 sidecar」先例，只借鉴超时和输出路径，不复用 C# 工具链）
- `guiapp/frontend/src/components/ai/AssistantPreviewPane.tsx`（`PreviewPaneMode`、`availableModes`、`PreviewTabRail`、`mc-assistant-preview-mode-tabs`）
- `guiapp/frontend/src/components/ai/AIAssistantPanel.tsx`（挂载 `AssistantPreviewPane`）

## PR Plan

### PR1 — SDK、协议、sidecar supervisor（无 GUI）

- 标题：`plugin: add go_module sidecar build and stdio protocol`
- 文件：`corelib/plugin/types.go`、`manifest.go`、`trust.go`、`sdk/`（新，含 `go:embed` 进宿主的那份源码）、`sidecar_protocol.go`、`sidecar_supervisor.go`、`gomodule_build.go` 及对应测试
- 依赖：无
- 说明：新类型 `go_module`、manifest v1、按安装根哈希的信任记录、沙箱 import 扫描、离线 `go build -mod=readonly`（`GOPROXY=off`、`GOTOOLCHAIN=local`）、编到临时 exe 再替换、NDJSON 按 `id` 复用、一进程监督。不调用现有 `Bootstrap` 去启动旧类型。不把 `go_module` 登记进 `tool.Registry`。测试不跑真实工具链，也不访问网络。`CreateAdapter` 对 `go_module` 返回 nil 并有明确日志，避免被 `LoadAndStart` 当成「无适配器」却又半启动。协议测试要覆盖：`call_tool` 未返回时 `health` 仍能按 id 应答；stdout 非 JSON 行终止进程。

### PR2 — 接入 GUI 语义目录，并真正发出观察者 hook

- 标题：`guiapp: publish go_module tools on the semantic plugin family`
- 文件：`corelib/tool/semantic_dynamic_provider.go`（`Project` 接受 `plugin`）、`corelib/tool/semantic_replan.go`（`SelectionIsDynamic`）、`corelib/tool/semantic_model_name.go`（`InstalledPluginModelFunctionName`）、`corelib/agentservice/plugin_auto_capability.go`（`AutoPluginCapabilityID`）、`corelib/agentservice/dynamic_capability_publisher.go`（`publishAutoPluginToolCapability`）、`corelib/agentservice/dynamic_semantic_catalog.go`（`ProjectPluginDynamicProvider`）、`corelib/agentservice/dynamic_effect_coordinator.go`（kind `plugin` 且能力前缀 `x:plugin:` 时 `synchronousDynamicEffectObservation` 为真，不查 `reviewedMCPEffectDefersObservation`）、`corelib/agentservice/dynamic_semantic_execution.go`（`AttachPluginDynamicProviders` 与 dispatch 臂，不改 `ExecuteSelectionWithEffects` 签名；`dynamicSemanticDispatchErrorForExternal` 把解析到的 `ok:false` 记成 `plugin_tool_error`）、`corelib/app_config.go`（`PluginsEnabled`）、`guiapp/plugin_supervisor.go`、`guiapp/semantic_dynamic_providers.go`（库存与 `executeSemanticDynamicProviderWithContext`）、`guiapp/semantic_tool_routing.go`（`semanticNeedsWithInstalledPlugins`）、`guiapp/semantic_provider_pin.go`（`semanticNamedPluginNeeds`）、`guiapp/coding_dynamic_catalog.go`（挂上 plugin 切片，不放宽 `codingDynamicCapabilityNeeds`）、`guiapp/im_agent_loop_shared.go`（准入成功之后的观察 hook；`usesUnifiedDynamicEffectCoordinator` 接受 `plugin`；`finishCoordinatedDynamicDispatch` 的条件加上 `plugin_tool_error`）、`guiapp/app.go`（就绪后按开关启动 supervisor）
- 依赖：PR1
- 说明：开关默认关。不调用 `plugin.Bootstrap`。不写入 `tool.Registry`。kind=`plugin` 的覆盖族与 MCP 族分开。宿主发布契约之后工具才进目录；效果类固定 `EffectExternalEffect`。桌面助手回合用可选的 `x:plugin:` 需求渲染 `plugin__<id>__<tool>`。编程回合的快照包含这一片，但静态需求不点名它，所以不渲染、不调用。hook 只在准入成功后发出，不能改结果。编程 `ExecuteTool` 不接。无管理页。`x:plugin:` 调用同步观察：返回正文就是收据，模型结果是这段正文且 `Succeeded`。行只经 `finishCoordinatedDynamicDispatch` 收口。解析到的 `ok:false` 用 `plugin_tool_error`，与 `mcp_tool_error` 并列；进程丢失或超时仍是 unknown。测试：已发布工具被渲染、准入、只经 `CallBoundPlugin`；`echo` 的正文是成功结果；`ok:false` 是失败结果，不是 awaiting，也不是第二次 `CompleteWithArtifacts`；过期插件 id 为 `dynamic_binding_stale`。

### PR3 — 扩展飞出菜单与插件管理页

- 标题：`gui: add Plugins entry under Extensions`
- 文件：`SidebarNavRail.tsx`、`SidebarNavRailPieces.tsx`、`SidebarNavIcons.tsx`、`SidebarNavRail.test.tsx`、`components/pages/PluginsPage.tsx`、`components/plugins/PluginManagementPanel.tsx`、`App.tsx`、`appLazyComponents.ts`、`mainTopHeaderTitle.ts`、`utils/guiNavLink.ts`、`corelib/guinav/link.go`、对应 Wails 绑定方法（`guiapp` 导出，内部调 PR2 supervisor）
- 依赖：PR2
- 说明：飞出第三行，独立页，状态和操作如第 8 节。安装来源只有本地目录、git、zip。开关关闭时没有这一行。不改技能页和 MCP 页的内部结构。不调用 HubCenter 管理 API。

### PR4 — HubCenter 能力目录分类 `plugin`

- 标题：`hubcenter: add plugin capability catalog category`
- 文件：`corelib/capability_market.go`、`hubcenter/internal/store/sqlite/migrations.go`、`hubcenter/internal/httpapi/router.go`、新的 admin handler（由 `router.go` 用 `RequireAdmin` 注册）、`hubcenter/web/admin/index.html`、`ha-news-admin.js`、`gossip-admin.js`。JS 内中文只用 `\uXXXX`，按钮文案用 `\u63d2\u4ef6`
- 依赖：无代码依赖 PR1（目录不编译）。可以和 PR3 并行。桌面不从这张表安装
- 说明：管理台子分类和独立 view。表在 `RunMigrations`，不在通知库的 `InitSchema`。不把记录写入 skill store，也不写入 `capability_market_mcp_catalog`。不在中心执行 `go build`。导入 API 对 `capability_type=plugin` 返回 `use plugin-catalog`。没有给桌面的读接口，插件页不加「从目录安装」。

### PR5 — 参考插件与文档

- 标题：`docs: record install-time go_module plugins and add hello sample`
- 文件：`examples/plugins/hello/`（独立 `go.mod`，一个 `echo` 工具）、`docs/maclaw-plugin-system-zh.md`
- 依赖：PR1 的 SDK 源码路径稳定；文档在 PR3/PR4 的界面名词冻结后改
- 说明：更新文档时明确写出两套 Go 路径：`native` 仍是编译期 `EntryPointProvider`；`go_module` 才是安装时 sidecar。删除或改写任何「native 会在安装时编译」的暗示。参考插件不被主模块 import。桌面助手点名 `echo` 时，`semanticNamedPluginNeeds` 发出 `x:plugin:` 需求，模型看到的函数名是 `plugin__hello__echo`。`hello` 只有工具，不带 `ui`，`echo` 不依赖页面。文档用一小节记下预览区界面，并说明以后可以另加一个很小的带界面样例。附一节：没有 Go 时用 `script`、`mcp`、`local_mcp`、`nlskill`。宠物、IM 通道、`plugin add` marketplace 保持原系统。公开店面不在本 PR。界面实现不在本 PR。

### PR6 — 助手预览区里的插件界面

- 标题：`gui: show an optional go_module page in the assistant preview`
- 文件：`corelib/plugin/sdk`（仅绑定 `127.0.0.1:0` 并发送 `ui_ready`）、`corelib/plugin/sidecar_protocol.go`、`guiapp` 里记下回环端口的 supervisor、`guiapp/frontend/src/components/ai/AssistantPreviewPane.tsx`（`PreviewPaneMode` 增加 `"plugin"`，只在有运行中的界面时推入 `availableModes`）、`guiapp/frontend/src/components/plugins/PluginManagementPanel.tsx`（「打开界面」）、对应测试
- 依赖：PR3。PR3 已经带上 PR1 的 sidecar 和 PR2 的开关。不依赖 PR4，HubCenter 目录也不依赖本 PR。不依赖 PR5。可以在 PR4、PR5 之前或之后合并，只要 PR3 已在
- 说明：无 `ui` 的插件不加预览标签。有界面时用现有右缘 `PreviewTabRail`，不新开窗口，不在聊天顶栏加按钮。模式内部顶栏按 `ui.title` 切换正在运行的插件页面。iframe 只打开宿主拼出的 `http://127.0.0.1:<port>/`，沙箱隔离父页面。非回环 `ui_ready` 拒绝挂载。停用或崩溃时卸掉 iframe；一个都不剩时去掉该模式。`plugins_enabled` 关掉时不出现。云端 cover、文件伴读、编程 `ExecuteTool` 不挂。不把 `examples/plugins/hello` 的 `echo` 改成依赖页面。
