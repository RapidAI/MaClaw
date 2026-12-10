# 布宝工作台改进计划 —— 对标 Loomy 2.0「Wow 超级助手」

> 参照物：Loomy 2.0 桌面端的「Wow 超级助手」（第三方宣传稿，文中数字均为作者口径，见 §0.2）。
> 本文所有结论均来自代码勘查，引用格式为 `文件:行号`。
> 口径：**全部以布宝现有能力为基线做增量，不推倒重来**。

---

## 0. 结论摘要

| 主线 | 一句话 | 判定 | 最大杠杆（已存在、只需接线） |
| --- | --- | --- | --- |
| **A. 运行中插需求** | 任务跑着的时候也能加需求、改方向 | **已落地**（2026-12-09） | 复用 `accumulateInjection` + `buildGuideLaunchInjection`，键空间已查实同源 |
| **B. 拆解与多交付** | 一句话拆成几条活，产物链一次给全 | **已落地**（2026-12-09） | 新增拆解层（`guiapp/bubao_breakdown.go`）+ 确认门 + 逐件建任务 |
| **C. 按任务选模型** | 每件活自己挑模型，拿不准自动回落 | **已落地**（2026-12-09） | `BubaoCreateTaskOptions.Provider/Model` 透传 + 布宝层回落并标记 |
| **D. 会话按任务分道** | 回到某件活，聊天直接落到那条线上 | **已落地**（2026-12-09） | 消息带 `taskKey`，落进 SQLite 存档，老库有幂等迁移 |
| **E. 连接器可见** | 交待之前就知道布宝能拿什么去接 | **已落地**（2026-12-09） | 新增 `guiapp/bubao_connectors.go` 清单接口 + 输入区常驻一行 + 命中才点名 |
| **F. 每日主动汇总** | 「每天给我汇总一次」不用再多问一趟 | **已落地**（2026-12-09） | 认得出汇总 → 默认 08:30 → `scheduleAction` 说真实状态 |
| **G. 移动端只读看进度** | 不在电脑前也能看布宝在跑什么 | **已落地**（2026-12-09） | 桌面端推板面摘要 → Hub 存一份并广播 → mobilebot 只读页 |
| **H. 开机画像与提效待办** | 程序一打开，布宝读你的项目，给出「先做哪件活」 | **已落地**（2026-12-10，用户拍板的新增项） | 新增 `guiapp/bubao_profile.go`（画像 + 建议）+ 工作台画像卡 + 点选即交待 |

**已有、明确不动**：多任务并行（布宝已多任务同盯）、主动推送（定时任务已具备）、布宝归家、聊天落盘、自改进循环、失败自动重试。

**最该先做的三件**

1. **M1 运行中插需求** —— 文章里唯一被作者本人点名的差异化，也是布宝现在唯一会让用户"卡住"的地方：任务跑着时发命令被硬拒（`guiapp/mcp_tasks.go:49` 的 `errMCPTaskRunning`）。**已落地**：`guiapp/bubao_steer.go` + 板面「补充需求」入口。
2. **M2 拆解与多交付** —— 文章里"一句提示词出 PPT + 海报 + LED + 视频 + 演讲稿"就是拆解的强形态；布宝今天一句交待只出一个任务。**已落地**：拆解层（`guiapp/bubao_breakdown.go`）+ 确认门 + 逐件建任务 + 板面按交待分组。
3. **M4 会话按任务分道** —— 文章开篇的痛点（"被打个岔，回来就找不到刚才聊到哪了"）在布宝上的对应缺口：聊天是**一条全局流**，板面却已经按任务分组了。**已落地**：消息带 `taskKey` + 线程条 + 板面「只看这条线」。

### 0.1 本计划的假设与待确认项

下面三处是**基于证据的推断，不是你确认过的需求**，开工前请复核。其中 M1 的注入键空间已在本轮查实（见下方链路），余下两处仍需你拍板：

| 项 | 我的解读 | 依据 | 若不对则影响 |
| --- | --- | --- | --- |
| M1 的注入键空间 | **已查实同源**（链路见下） | MCP 轮的 `msg.UserID` = `desktopAIAssistantUserIDForProjectPath(path)` = `desktop-user:<path>`（`guiapp/acp_ai_assistant_backend.go:248` → `guiapp/app_wails_bindings.go:3056` → `guiapp/app_project_search.go:196`）→ `runAgentLoop(loopCtx, msg.UserID, …)`（`guiapp/im_entry_execution.go:663`）→ `agentLoopMainIterationsOptions{UserID: userID}`（`guiapp/im_agent_loop_dispatcher.go:221`）→ `prepareAgentLoopIteration(ctx, opts.UserID, …)`（`guiapp/im_agent_loop_round_prep.go:196`）→ `appendPendingSteerInjections(userID, …)`（`guiapp/im_agent_loop_iteration.go:41`）→ `h.pendingInjection.LoadAndDelete(userID)`（同文件 `:78`） | **已消解**，不再是风险项 |
| "拆解"要不要用户确认 | 默认先给清单再逐条建 | 布宝现状对花钱/部署/删除/密钥都有确认门，拆解只是排活，风险低一档 | M2 的门设计 |
| 手机端做到哪一步 | 只读摘要，不做会话宿主 | Pocket 文档自述"不是会话宿主，是启动器"（`docs/06-pocket-entry-app.md` §2） | M5 范围（**已按此落地**：只读页 + 角标，手机端不插需求、不停任务） |

**M1 的键空间已查实**（不再是推断）：从 MCP 轮次到注入消费点，**userID 一路未变** —— `msg.UserID`（`desktop-user:<projectPath>`，`guiapp/acp_ai_assistant_backend.go:248`）→ `runAgentLoop(loopCtx, msg.UserID, …)`（`guiapp/im_entry_execution.go:663`）→ `agentLoopMainIterationsOptions{UserID: userID}`（`guiapp/im_agent_loop_dispatcher.go:221`）→ `prepareAgentLoopIteration(ctx, opts.UserID, …)`（`guiapp/im_agent_loop_round_prep.go:196`）→ `appendPendingSteerInjections(userID, …)`（`guiapp/im_agent_loop_iteration.go:41`）→ `h.pendingInjection.LoadAndDelete(userID)`（同文件 `:78`）。**注入不会静默丢弃**，这是 M1 能复用的根据。

仍待实测的只剩两点：**注入落在哪一次迭代**（消费点是迭代边界上的 `appendPendingSteerInjections`，要确认一轮长任务在边界前能读到它）与**run id 不变**（不能把"插需求"做成"打断重开"）。这两点开工第一步用一条端到端用例钉死。

### 0.2 关于参照物的口径

原文是带返利链接的宣传稿。**"100+ 连接器""5000 积分""24 分钟""更快的速度"等均为作者口径**，本计划不把它们当事实引用，只采信其中可对照的**行为描述**（三栏布局、任务进行中可加需求、多模型按需选、连接器扩容、手机看进度、主动推送、授权按目录隔离），并逐条到布宝代码里找对应物。

---

## 1. 现状基线

### 1.1 布宝今天是什么

一句话：**一个会话级的管家**。用户说一句话 → 布宝判断意图 → 派一个任务出去 → 后端 watcher 盯着 → 跑完主动汇报 → 结果不达标自己改一遍。

工作台形态是 AI 助手面板上的一个"盖子"（`BubaoWorkbench`）。**未最大化时它只盖住面板、不盖任务栏**（`position:absolute; inset:0`，见 AGENTS.md「盖子只认页签身份变化」一节），所以实际已经是一个三栏形态：

```
左侧任务栏（SidebarTaskManagement） │ 中间聊天（bubao-chat） │ 右侧板面（BubaoBoardPanel）
```

最大化时整窗压上去（`.bubao-cover[data-maximized='true']`，`frontend/src/styles/partials/110-mc-app-shell.css:943`）。

能力清单（每条带证据）：

| 能力 | 位置 |
| --- | --- |
| 意图判断 14 种（create_task / schedule / pause / resume / improve / command / status_query / status_census / status_list / manage_local / manage_cloud / manage_mbot / delete / config） | `frontend/src/components/layout/bubaoSteward.ts` 的 `StewardKind` |
| 路由：本地 / 云端 Agent / 远控设备 / MBot | `guiapp/bubao_route.go`、`guiapp/bubao_tasks.go` |
| 后端守护：10s 轮询，最多 64 件同盯，单轮并发 8 | `guiapp/bubao_watch.go:38`、`:57`、`:59` |
| 自我改进：尺子=用户当初的要求，裁判=布宝自己的模型，上限 2 轮 | `guiapp/bubao_improve.go` |
| 失败/停滞静默重试，用完请用户接管 | `guiapp/bubao_retry.go` |
| 状态问句查 MCP 任务真实视图；清单问句现读任务清单 | `guiapp/bubao_status.go`、`frontend/.../bubaoTaskCensus.ts` |
| 聊天存档落 SQLite（`bubao_chat_state.db`），活窗口 40 条 + 归档 200 条 | `guiapp/bubao_chat_state_sqlite.go`；`frontend/.../bubaoChat.ts:72`（`BUBAO_CHAT_HOT_MESSAGES = 40`、`:74` `BUBAO_CHAT_ARCHIVED_CAP = 200`） |
| 板面：进行中 / 待处理 / 已结束三段 + 任务记录段 + 定时任务段；结论、完整回答、产出物清单在汇报卡 | `frontend/.../BubaoBoardPanel.tsx`、`BubaoReportCard.tsx` |
| 模型：布宝自己的 pin，默认官方 auto，不可用自动回落并标 `fell_back` | `guiapp/bubao_model.go` |
| 布宝归家、未读角标、宠物工作态、语音播报 | `frontend/.../bubaoReturn.ts`、`bubaoUnread.ts` |

### 1.2 文章描述的能力 → 布宝现状对照

| # | 文章描述 | 布宝现状 | 判定 |
| --- | --- | --- | --- |
| 1 | 三栏：左任务区+项目目录 / 中对话 / 右结果与历史 | 未最大化时已是三栏（任务栏 + 聊天 + 板面） | **已有**，但聊天不分道（M4） |
| 2 | 任务进行中随时加需求、改方向 | 运行中的任务发命令被硬拒：`errMCPTaskRunning`「任务还在运行，先停止或等这轮结束再发命令」（`guiapp/mcp_tasks.go:49`、`:1665`）；只有 `__scope_approval__` / `__resolve_critical_confirm__` 两类能续跑当前轮（`guiapp/mcp_tasks.go:2099`） | **缺 → M1** |
| 3 | 任务丢给它，它自己往下拆、往下派 | 一句交待 = 一个任务（`guiapp/bubao_tasks.go` 的 `bubaoCreateTaskWithGoal`） | **缺 → M2** |
| 4 | 多模型按需选，拿不准就自动 | 全局**一个** pin（`cfg.MaclawLLMProfiles.Bubao`），默认官方 auto | 半有 → M3 |
| 5 | 连接器 100+，能力边界扩展 | 能力市场 + 本地 MCP 都在（`guiapp/capability_market_client.go`、`frontend/.../MCPMarketplacePanel.tsx`），但布宝工作台里看不出"布宝能接什么" | 半有 → M6 |
| 6 | 手机遥控，不在电脑前看进度、盯它干活 | 远控设备路线有；PWA Pocket 自述是启动器、明确不是会话宿主（`docs/06-pocket-entry-app.md`） | **已落地 → M5**（只读摘要，手机端仍是启动器，不是会话宿主） |
| 7 | Loomy Daily：日常关注、主动留意推送 | 定时任务已具备（`CreateScheduledTask` + 板面定时任务段） | **已有 → M7 小补** |
| 8 | 一句提示词出 PPT + 海报 + LED + 视频 + 演讲稿 | 无拆解 = 无多交付 | M2 的强形态 |

作者自己提醒的三条（→ §4 边界）：授权别贪全选（按目录隔离）；文件留在本机但读/理解/写仍要过模型服务商；操作时别和它抢键鼠。

---

## 2. 改进项

### M1 运行中插需求（最高优先）

**目标**：任务跑着的时候，用户补一句新要求或改方向，当前轮接着干，**不重启、不换 run**。

**现状**：布宝的 `command` 意图会走 `BubaoSendTaskCommand` → `mcpSendCommand`，而运行中的任务在这一步直接被拒（`guiapp/mcp_tasks.go:1665`），错误原文「任务还在运行，先停止或等这轮结束再发命令」会冒到用户面前 —— 这正是文章说 workbuddy 类工具"插不进新要求、只能排队"的同一个墙。

**已有的两块基础设施**

- 注入通道：`IMMessageHandler.accumulateInjection(userID, text)`（`guiapp/im_loop_control.go:934`）—— 单写路径；消费点是迭代边界上的 `appendPendingSteerInjections`（`guiapp/im_agent_loop_iteration.go:78`），它把排队的补充作为**用户角色**消息拼进当前对话（`buildLiveSteerUserMessage`，同文件 `:181`）—— 正是"不改目标、只追加"的语义。
- 投递范式：`chatTaskRegistry.deliverSteer`（`guiapp/chat_task.go:525`）—— 已有"给运行中的活插话"的成熟写法（`"[用户补充] "` 前缀、`TryRequestReplan` 排队、远端 watch 唤醒）。

**做法**

1. 新增 `App.BubaoSteerTask(projectPath, text)`：查注册表 → 不在 running 就明确返回"这件活不在跑"（让上层退回排队/新开，而不是含糊）；在 running 就走注入路径。
2. 注入路径：**键空间已查实**（MCP 轮的 userID 与 `pendingInjection` 的消费键同为 `desktop-user:<projectPath>`），所以首选直接复用 `pendingInjection` —— 补充会作为用户角色消息落在该轮的下一次迭代边界。
   - 要点：补充要**按用户角色**注入而不是 system 角色，否则模型可能把它当背景而不是指令 —— 用 `buildGuideLaunchInjection(text)` 包一层（`guiapp/im_loop_control.go:841`），它会带上 `guideLaunchReferenceMarker`（同文件 `:798`）与引导指令（`:808`），`isGuideLaunchReferenceInjection`（`:849`）据此认出来，消费端再由 `buildLiveSteerUserMessage`（`guiapp/im_agent_loop_iteration.go:181`）转成用户角色消息。**必须走这条包装**：裸文本会被当成 system 角色补充，语义退化成背景。
   - 兜底：若实测发现该轮在迭代边界前就结束、补充读不到，则扩展 `mcpCommandContinuesLiveRound`（`guiapp/mcp_tasks.go:2099`）放出第三类 `__steer__`，让命令在运行轮里排队而不是新开一轮。
   - 两条路都要能证明：**当前轮不重启、run id 不变** —— 这是"插需求"和"打断重开"的分界线。
   - 轮次结束时若补充还没被消费，用 `pendingSteerInjectionNote`（`guiapp/im_agent_loop_iteration.go:142`，只看不取）把它取回来告诉用户"这句没插进去"，而不是静默丢弃。
3. 前端：工作台输入框在有活在跑时给出"插进哪件活"的目标选择；板面每行给"补充需求"入口。
4. 汇报：插进去之后布宝要说一句话（走布宝自己的回话守门：点名那件活、不许模板），板面状态行加一条；**不弹系统托盘气泡**（与既有汇报通道不重复敲两次门）。

**边界与红线**

- 插需求**不得改模型**（既有约束"续跑当前轮不能同时改模型"，`guiapp/mcp_tasks.go:1569` 的 `mcpCommandChangesModel` 分支）。
- 插需求**只追加、不换目标**。
- 安全门照旧要人过：删除 / 密钥 / 部署 / 花钱四道门不因"是插进去的"而绕过（AGENTS.md：「布宝替用户省掉的是盯着的功夫，不是安全门」）。
- 插不进去必须明说"没插进去"，不能假装已接受。

**验收**

- 运行中的任务收到补充后，run id 与轮次不变，结果体现新要求。
- 插失败时用户看到明确原因，任务不受影响。
- 插进去的补充在板面与聊天里各留一句。

**测试落点**：`guiapp/bubao_steer_test.go`（Go：run id 不变 / 注入进下一迭代 / 非 running 时的明确错误）、`frontend/src/components/layout/__tests__/bubaoSteer.test.ts`（目标选择、两套话术）、回归 `guiapp/bubao_watch_test.go`（插需求引发的重跑仍按 run id 去重汇报，不刷屏）。

---

### M2 拆解与多交付

**已落地（2026-12-09）**：`guiapp/bubao_breakdown.go`（拆解层：宿主先判要不要拆 → 模型只管怎么拆 → 2–5 件）+ 工作台确认门 + 逐件建任务 + 板面按交待分组（`buildCards` 认 `groupName`）。宿主句点名那件交待与那几件（`stewardBreakdownReply` / `stewardBreakdownQuestion`）。

一行上现在可能同时挂着**产出物 chip**（M2）与**模型 chip**（M3），窄栏里它们会把行名压没（曾压成「演…」）。规矩：板面卡片行允许折行、行名有 `min-width` 下限、模型名过长先省略（`bubao-task__model-name`）—— 挤不下就折成两行，不许把名字省略成一个字；这条只作用于板面卡片行，记录列表保持原样。

视觉自检走开发预览页：`cd guiapp/frontend; npx.cmd --no-install vite --port 5178 --strictPort` 后打开 `/bubao-workbench-preview.html?breakdown=1`（预览已带服务商清单、拆解结果与带模型的板面行种子）。

**目标**：一句交待拆成 2–5 条子活，各自建任务、各自报状态；一次交付多种产物（PPT / 海报 / 视频 / 演讲稿）时，共享同一份事实。

**现状**：布宝一句交待 = 一个任务。板面已按 path 分组（`frontend/.../bubaoBoard.ts` 的 `buildCards`），任务已能并行同盯（`bubaoWatchMaxTasks = 64`），缺的正是"拆"这一步 —— 而文章里最惊艳的正是这一步。

**做法**

1. 在 `create_task` 之前加一层"拆解"：布宝先产出 2–5 条子任务（每条：名字 + 目标 + 是否并行 + 产出物类型），走确认门给用户看；认可后逐条建任务；一句"别拆"直接跳过拆解。
2. 多交付物：子任务可带产出物类型（PPT / 海报 / 视频 / 演讲稿 / 文档）。**由任务自己用工具产出，布宝只负责盯与汇报** —— 共享同一份事实这件事交给任务，不让布宝自己拼素材。
3. 拆解结果与执行进度在板面分组呈现，子任务各自有状态行。

**边界与红线**（2026-12-07 串任务事故的教训）

- 子任务**复用云端 Agent 只在用户点名时**；不点名 = 每条子任务各自新建实例（AGENTS.md：「目标只由操作者自己的话决定」）。
- 状态问句 / 清单问句 / 件数问句**不拆也不建任务**（`status_query` / `status_census` / `status_list` 三类照旧直接回答）。
- 每条子任务独立汇报，不合并成一条。
- 拆解不绕过花钱 / 部署 / 删除 / 密钥四道门。

**验收**

- 一句"把附件扩写并出 PPT、海报、LED、视频、演讲稿"→ 板面出现 ≥4 条子任务，各自独立状态与汇报。
- "别拆"能取消拆解，且不留垃圾任务行（呼应「问句被当新活开出来」的历史事故）。

**测试落点**：`guiapp/bubao_plan_test.go`、`frontend/.../__tests__/bubaoPlan.test.ts`；回归 `guiapp/bubao_route_test.go`（问句仍不开任务）。

---

### M3 按任务选模型

**已落地（2026-12-09）**：`BubaoCreateTaskOptions.Provider/Model` 透传（`guiapp/bubao_tasks.go`）+ 工作台输入区上方的模型选择器（挑只对下一件活生效）+ 板面行显示**实际生效**的模型（回落带 `model_fell_back` 标记，不静默）。回落由布宝这一层做（`bubaoResolveTaskModelFrom`），MCP 层找不到服务商会直接报错、不能兜底。

**目标**：每件活可以自己挑模型；挑不动、不可用时自动回落且**说清楚**。

**现状**：`ResolveBubaoAssistantModel`（`guiapp/bubao_model.go:95`）解析**唯一**的布宝 pin（`cfg.MaclawLLMProfiles.Bubao`），默认官方 auto；非官方服务商不可用时回落官方 auto 并标 `fell_back=true`。回落语义已经有了，缺的是"每任务"这个维度。

**做法**

1. `BubaoCreateTaskOptions` 增加 `Provider` / `Model`（`mcpCreateArgs` 已有这两个字段）。
2. 工作台建任务时给模型选择器：默认"跟随布宝设置"，可按这件活改。
3. 板面每行显示**实际生效**的模型（`view.ProviderEffective` / `view.ModelEffective`），回落时明确标"已回落到官方 auto"，**不静默**。

**边界**：改模型只对不在运行的轮次生效（既有约束：续跑当前轮不能同时改模型）。

**验收**：选定服务商后板面行显示它；把该服务商置为不可用后新建任务自动回落并标记。

**测试落点**：新增 `guiapp/bubao_model_task_test.go`；既有模型用例不回归。

---

### M4 会话按任务分道

**目标**：回到某件活，聊天直接落到那条线上 —— 治文章开篇那个"回来找不到刚才聊到哪了"。

**现状**：布宝聊天是**一条全局流**（`frontend/.../bubaoChat.ts:72` 起的模块级 `messages` / `archived`，落 `bubao_chat_state.db`）。汇报气泡带 `projectPath`（`BubaoChatReport.projectPath`），**普通用户行不带任务身份**。板面却已经按 path 分组了 —— 于是"任务分得清、对话分不清"。

**做法**

1. 每条消息加 `taskKey`：本地用规范化后的 project path，云端用实例 + 任务键（与 `bubaoCloudAgentInstanceId` 的 `cloud-agent/<实例>/<任务>` 口径一致 —— 注意云端是**按任务**而不是按项目）。
2. 聊天区加按任务过滤：板面点一行 → 聊天只显示那件活的消息线，顶部可切回"全部"。
3. 存档结构加 `taskKey` 字段，向后兼容（旧记录为空 = 全局，归入"全部"）。

**边界与红线**

- **贴底逻辑不能被过滤破坏**：`bubaoChat.ts` 的贴底是粘滞位（由 `scroll` 事件维持），过滤后仍要能落到那条线的最后一条 —— 不要退回成"渲染后重算 `atBottom`"（那是 2026-12-08 把汇报藏在折叠线以下的根因）。
- 清屏语义不变：只清对话与归档，不碰板面（`bubaoChat.ts` 既有约定）。
- 消息 id 单调递增、语音播报指针依赖它 —— 加字段不改 id 语义。

**验收**：板面点"游戏开发"→ 聊天滚到那条线最后一条；新任务的消息不出现在别的任务线上。

**测试落点**：`frontend/.../__tests__/bubaoChatThreads.test.ts`；回归 `bubaoWorkbench.test.tsx`（贴底与「下面有更新的内容」角标）。

---

### M5 移动端只读看进度

**已落地（2026-12-09）**：桌面端 watcher 把布宝**观察名单**里那几件活汇成一份板面摘要（`guiapp/bubao_mobile_status.go`：running / waiting / settled 各几件 + 每件一句话阶段），经机器 WebSocket 的 `machine.bubao_status` 推给 Hub；Hub 按账号存一份、拉与推**同源**（`GET /api/mobile/bubao/status`），并复用既有的 `mobileRealtimeBroadcast` 广播 `bubao_status`；手机端（mobilebot）加一个**只读**的「布宝进度」页与状态页角标。云端活点进去是 Hub 侧那场会话（`/cloud/task`），本地活在电脑上跑、手机上没有会话可跳，页面直说。手机端**不插需求、不停任务**。

**目标**：不在电脑前也能知道布宝在跑什么、跑到哪了。

**现状**：远控设备路线有（`mcpLocationRemoteDevice`），remote watch 有（`guiapp/chat_task.go:110`），但那是"远端没登记的任务由宿主轮询"，不是"用手机看布宝"。PWA Pocket 明确自述是启动器、"不是会话宿主"（`docs/06-pocket-entry-app.md` §2）。

**做法（先只读，不做交互）**

1. 后端暴露布宝状态摘要：运行中 / 待处理 / 已结束各几件，每件一句话阶段（板面已有的 `standing` 字段直接用）。通道：**Hub 现有的是 mobile job 的 realtime 广播**（`hub/internal/httpapi/mobile_agent_jobs.go:457` 的 `mobileRealtimeBroadcast`）—— 布宝板面还没有对应的 payload，**需要新增一份布宝状态负载**（复用同一广播机制，不新造通道）。
2. Pocket / PWA 加一个只读列表页 + 状态角标，点进去跳 hub 侧会话深链。
3. **不做**手机端会话宿主、**不做**手机端插需求（那是 M1 在桌面端的完整形态，手机端先看）。

**验收**：手机上能看见"3 件在跑、1 件等人"，点进去是 hub 侧会话。

**测试落点**：hub 侧 httpapi 用例；PWA 侧若在 mobilebot 仓库，另行记录。

---

### M6 连接器可见

**目标**：交待一件事之前，用户就知道布宝能拿什么去接。

**已落地（2026-12-09）**：后端 `guiapp/bubao_connectors.go` 的 `BubaoConnectors` 给的是**本机 MCP 注册表的两类**：端点型（`MCPRegistry.ListServers`）与本地 stdio 型（`ListLocalMCPServers`，能力市场装上的能力就落在这一份里）—— 市场那 100+ 个没人装的条目不进清单；工作台输入区常驻一行「能接：A · B · C」，一个都没装也直说「还没装连接器」；用户的话里点了名（「查一下京东价格」）才在回话里补一句「这件事我能用「京东 MCP」接」，没点名不报。布宝只**报**，不代选连接器。

**现状**：能力市场（`guiapp/capability_market_client.go`）与本地 MCP 都在，但布宝工作台里完全看不到"布宝能接什么"。

**做法**：布宝接一件事时，报一句"这件事我能用 X / Y 接"—— 来源是能力市场**已安装**项 + 本地 MCP server 清单。不复述全部 100+，不新增安装流程（安装仍走能力市场自己的界面）。

**验收**：交待"查一下京东价格"时，布宝在回话里点得出可用连接器，或明确说没有。

---

### M7 每日主动汇总（小补）

**已落地（2026-12-09）**：「每天 + 汇总」两句都在才认作汇总（「每天整理周报」不是）；没给点子就用默认时段 08:30（`STEWARD_DIGEST_DEFAULT_HOUR/MINUTE`），用户自己说了点子（含中文数字「九点」）就不许被默认盖住；排期跑起来做什么由 `scheduleAction` 说清 —— 按真实状态汇总「我交待过的活」，没在跑的活就直说没有。排期仍走既有通道，不新增推送。

**现状**：定时任务已具备（`CreateScheduledTask` + `bubaoSchedules.ts` + 板面定时任务段），"每天白送一次汇总"只差一个默认排期。

**做法**：给"每天一次"一个默认汇总排期模板；汇总话术仍走既有两层守门（不许模板、点名那件事）；**不新增推送通道**。

**验收**：默认排期建好后，汇总条说的是实际状态而不是模板话。

---

### M8 开机画像与提效待办

**已落地（2026-12-10）**：`guiapp/bubao_profile.go` 在启动时读一遍用户现有项目
（名字、类型、标签、产出、活跃度），拼成一张**画像**（主线、反复出现的主题、冷掉
的项目、**工作习惯**、**办事倾向**），再从画像里挑出几件**能省下以后时间的活**，
摆成一张卡（`BubaoProfileCard.tsx`）推给工作台。模型优先、规则兜底；每条建议都
要点名画像里的项目，「依据」（why）也必须指着画像里真有的东西，接不上就丢。

**同一轮补的（2026-12-10，真机看到的问题）**：卡里露出过 `manual_task`、
`recent_task` 这些系统簿记标签（操作者从没手写过一个字），而且同一句话说三遍。
改成**每个项目只归一类**（`bubaoProfileWorkTypes`）：簿记标签先翻成人话
（「自己手动起的小活儿」「写代码的活儿」），没有就用用户自己写的标签，再没有
才看活儿类型；**漏出机器词的建议或开场白整条丢**（`bubaoProfileLeaksInternals`）；
接地改按归类后的说法判定（模型写「你反复在手动发起这样的小活儿」接得上）。
卡上的话另有**版本号**（`bubaoProfileTextVersion`）：文案变了旧卡不重用、重做一张，
前端拿新卡**原地换掉**早上那张（`bubaoBriefingWithSpent` / `bubaoBriefingIsNewer`），聊天里不会堆两张画像卡，
用户做过的决定不因换文案丢掉。

用户点一条 → 那句话直接当作交待开出任务（强制 `create_task`、强制本机、指定
`working_dir` 落在建议点名的那个项目里）；点「自己写一句」走同一条路；点「跳过」
这张卡就作废。

**目标**：普通用户打开 Maclaw GUI 容易茫然，不知道先做哪件活。这张卡回答的就是
「先做哪件活」，而且答案从他自己手头的项目里长出来。

**现状（落地前）**：布宝只被动接活 —— 用户不开口，布宝不说话。MBot 那类
onboarding 建议（读一遍环境，给几件可做的事）是文章里没写、但对「不会用」的用户
最有用的一层。

**边界与红线**

- 画像只读**现有项目**（名字、标签、产物、活跃度），**不掺任务历史**（用户拍板）——
  画像要说的是「这个人怎么干活」，不是「这个人说过什么」。
- 建议只是建议：删除 / 密钥 / 部署 / 花钱四道门照旧要人过。
- 一天一张卡（键 = 日期 + 项目集合哈希）：不重复调模型，也不让建议在脚下来回变。
- 布宝的话不能是模板：卡上的开场、建议、依据都要点名用户自己的项目；空壳
  （「根据您的项目」「优化代码」「提升效率」）一律丢掉。
- 用过了就是用过了：接下 / 跳过都随聊天存档落盘，重启后那张卡不会让人点第二次。

**验收**：程序刚打开，工作台里出现一张卡：画像摘要 + 工作习惯 + 办事倾向 +
编号建议（每条带「依据」）；点一条 → 任务开在建议点名的那个项目里。

**测试落点**：`guiapp/bubao_profile_test.go`、`frontend/.../__tests__/bubaoProfile.test.ts`、
`bubaoProfileCard.test.tsx`、`bubaoProfileBriefing.test.ts`；视觉自检走
`bubao-workbench-preview.html?profile=1`。

**后续改进（方案已写、未开工）**：落地之后还差四件事（倾向约束建议、用过按条记、同一天跟着事实走、手写标签优先），写在 `docs/bubao-profile-improvement-plan-zh.md`。确认之前不改代码。M8 本身仍是已落地。

---

## 3. 里程碑与顺序

| 批次 | 内容 | 为什么是这个顺序 |
| --- | --- | --- |
| **第一批** ✅ | M1 运行中插需求 + M4 会话按任务分道 | 都已落地（2026-12-09）。都是"同一件活的可控性"，互相支撑：分道之后插需求才知道插进哪条线 |
| **第二批** ✅ | M2 拆解与多交付 + M3 按任务选模型 | 都已落地（2026-12-09）。规模化前提：拆解出来的子任务各自选模型才合理 |
| **第三批** ✅ | M6 连接器可见 + M7 每日主动汇总 | 都已落地（2026-12-09）。都是增量小补，不动主干 |
| **第四批** ✅ | M5 移动端只读看进度 | 跨端 + Hub，最重，放最后（2026-12-09 已落地） |
| **第五批** ✅ | 验收缺口闭合：能自动化钉住的先钉住 | 插需求端到端（真循环 + 假模型）、Hub 三端接线用例、watcher→推送接线用例、手机侧读得懂 Hub 的写法与三种状态、真机验收清单（2026-12-09）。**不冒充真机**：真机那几项仍在 §5 的「真机项」里 |
| **第六批** ✅ | 交付后的自查与修复 | 独立评审 + 自查：观众不能改写板面（角色校验）、没发出去的板面不记成推过了、Hub 收口键名与云端键、手机端补「还有 N 件没列出来」与板面新鲜度（2026-12-09） |
| **第七批** ✅ | M8 开机画像与提效待办 | 用户拍板的新增项：程序一打开就回答「先做哪件活」，答案从现有项目里长出来（2026-12-10） |
| **第八批** ✅ | M8 画像卡不露机器词 | 真机截图看到卡里是 `manual_task` 这类系统簿记标签、同一句话说三遍（2026-12-10）。归一化「这类活」、机器词整条丢、卡上加文案版本号并原地换卡 |
| **第九批** ✅ | M8 事实表与一天的卡 | 复查上一批的改动：事实表里还留着 `coding_dev`（模型照抄就丢建议）、任务模式压过了用户自己的词、一天里项目变了就摆第二张卡（2026-12-10）。事实表只摆人话、归类顺序让用户自己的词优先、一天只留一张卡（重做的原地换掉；存档里同一天的几张卡也合成一张，留最新的那张） |

**M1 与 M2 的先后**：文章把"任务进行中加需求"列为最值钱的一条，而它同时也是拆解的前置 —— 先能插，才谈得上"任务跑着的时候改方向"。M1 的键空间已查实（§0.1），所以 **M1 第一步是写一条端到端用例钉住"run id 不变"，不是写代码** —— 用例红了再动实现。

---

## 4. 边界与红线（沿用 AGENTS.md 既有规矩，不在本次放宽）

- **布宝的话不能是模板**：宿主句点名用户交待的那件事；改写提示词里不许留可照抄的句式；守门可重试一次（AGENTS.md「布宝的回话：不能是模板」）。本计划新增的所有布宝 utterance 都走这一套。
- **目标只由操作者自己的话决定**：不点名就不复用现成的云端 Agent / 远控机器 / MBot（2026-12-07 串任务事故）。
- **管理问句不建任务**：状态问句、件数问句、清单问句照旧直接回答，拆解功能不得把它们卷进来。
- **安全门不代劳**：删除 / 密钥 / 部署 / 花钱四道门照旧要人过；布宝自批的仍然只有编程计划确认门（`plan`），`plan_review` / `plan_dialogue` / 询问 / 提交确认 / scope / critical / 恢复 / 远控设备一律不自动批。
- **汇报不重复敲两次门**：汇报通道是布宝自己的（板面状态行 + 工作台聊天气泡 + `bubao:task-status` 事件）；**不弹系统托盘气泡**；事件名必须双侧同步（`guiapp/events.go` 与 `frontend/src/constants/events.ts`）。
- **watcher 在后端**：与工作台盖子开无关；汇报积压留在模块级 store，盖子关着也要能收。
- **板面口径与侧边栏一致**：状态词走同一套（`taskStatusBucketFor`），布宝报一个状态、界面显示另一个状态时用户先信界面。
- **本地不等于离线**：布宝的改进裁判与回话改写都要过模型服务商（`bubao_improve.go` 的 `bubaoReplyLLMConfig` → `doSimpleLLMRequest`，不可用时回落官方 auto），这一点在设置页要说清楚。

---

## 5. 验收清单

| 项 | 怎么验 |
| --- | --- |
| M1 插需求 ✅ | 运行中的任务收下补充后 run id 与轮次不变、结果体现新要求；插失败有明确原因 |
| M2 拆解 ✅ | 一句多产物要求 → 2–5 条子任务，各自带状态与汇报；"别拆"能取消且不留垃圾行 |
| M3 选模型 ✅ | 板面行显示实际生效模型；不可用时回落且标记，不静默 |
| M4 分道 ✅ | 板面点一行 → 聊天落到那条线最后一条；贴底与"下面有更新的内容"角标不回归 |
| M5 手机 ✅ | 手机上看到各状态件数（在跑 / 等人 / 已结束），点进去是 hub 侧会话（云端活）；本地活手机上没有会话可跳，页面直说 |
| M6 连接器 ✅ | 交待一件事时布宝点得出可用连接器；没装也直说没装 |
| M7 汇总 ✅ | 默认排期建成，汇总条说的是实际状态 |
| M8 画像 ✅ | 开机后工作台里出现一张卡：画像摘要 + 工作习惯 + 办事倾向 + 编号建议（每条带「依据」）；点一条 → 任务开在建议点名的项目里；同一天不重复摆；接下 / 跳过之后那张卡不再能点；**卡里不出现系统簿记标签（`manual_task` 之类），说的是「这类活」**；**改了文案后重做的那张卡原地换掉旧的，聊天里只有一张画像卡**；**一天里项目变了也不摆第二张卡** |
| 全局 | 布宝归家、未读角标、定时任务段、汇报去重不回归；`bubaoWatch*` / `bubaoRoute*` / `bubaoImprove*` 既有用例全绿 |
| 真机项 ⬜ | 桌面端 → 真 Hub → 真机手机、模型照补充改做法、手机页面长什么样 —— 照 `docs/bubao-device-verification-checklist-zh.md` 跑；那份清单 §3 列了哪几件已经被自动化钉住 |

---

## 6. 不在本次范围

- **积分 / 额度体系**：Loomy 的"每天 5000 积分"是它的商业设计，MaClaw 侧不引入。
- **操作电脑 / 真实键鼠**：远控设备路线已覆盖，不在布宝工作台里另做一套。
- **生图生视频能力本体**：布宝不自己生图生视频，任务用工具做，布宝只盯只报（`frontend/.../bubaoBoard.ts` 的产出物清单已经能列交付文件）。
- **Loomy Daily 的资讯流**：不做泛资讯推荐，只做"我自己交待的那些活"的汇总。
- **手机端插需求 / 手机端会话**：M5 明确只读。

---

## 7. 落地后要同步的文档

每条改进项落地时，同批更新：

- `AGENTS.md` 的布宝章节（现有 665–1166 行的约定段）—— 新增该能力的行为约定与测试锚点，措辞沿用既有的"规则 + 为什么 + 测试"三段式。
- 本文档的 §0 进度摘要与 §5 验收清单，逐项标"已落地 / 进行中 / 未开始"。
- 涉及事件名的改动，双侧同步 `guiapp/events.go` 与 `frontend/src/constants/events.ts`。
- 开机画像的后续改进见 `docs/bubao-profile-improvement-plan-zh.md`。那份方案确认并落地时，同批改 AGENTS.md「布宝开机画像」里被方案点名改写的两条（整卡用过、簿记先于手写标签）。

**测试总入口**（AGENTS.md 既有）：`MACLAW_TEST_MODELS=off scripts\goheavy.cmd go test -short -timeout 20m ./...`；前端 vitest 必须从 `guiapp/frontend/` 跑（cwd 问题见 AGENTS.md「已知测试quirks」）。
